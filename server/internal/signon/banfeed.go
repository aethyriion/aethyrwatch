// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"openwatch/internal/deviceid"
	"openwatch/internal/logx"
)

// Constants governing Ed25519-signed federated ban feeds (bans.json).
const (
	FeedModeBlock           = "block"
	FeedModeFlag            = "flag"
	DefaultFeedPollInterval = 15 * time.Minute
	MaxBanFeedBytes         = 4 << 20 // 4 MiB
	MaxBanFeedEntries       = 10000
	MaxSubscribedFeeds      = 32
	maxFeedFieldLen         = 128
)

// SignedBanFeed is the Ed25519-signed envelope written to bans.json,
// mirroring internal/selfupdate's signed manifest envelope pattern.
type SignedBanFeed struct {
	Feed      []byte `json:"feed"`
	Signature []byte `json:"signature"`
}

// BanFeed is the signed payload inside SignedBanFeed.Feed.
type BanFeed struct {
	Publisher string         `json:"publisher"`
	RealmID   string         `json:"realm_id"`
	Seq       uint64         `json:"seq"`
	UpdatedAt time.Time      `json:"updated_at"`
	Entries   []BanFeedEntry `json:"entries"`
}

// BanFeedEntry is one anonymized, realm-scoped device ban entry published in bans.json.
// Buckets maps bucket index (0..3) to hex(SHA256("ow-ban-v1:" + localToken)).
type BanFeedEntry struct {
	ID        string         `json:"id"`
	Buckets   map[int]string `json:"buckets"`
	Reason    string         `json:"reason,omitempty"`
	Tier      string         `json:"tier,omitempty"`
	ExpiresAt time.Time      `json:"expires_at"`
}

// FeedSpec configures one subscribed federated ban feed.
type FeedSpec struct {
	URL    string            // http(s) URL serving bans.json (optional for offline LoadSignedFeed)
	PubKey ed25519.PublicKey // publisher's Ed25519 public key
	Mode   string            // "block" or "flag" (defaults to "flag")
}

// BanFeedHit describes a verified constant-time match against a subscribed federated ban feed.
type BanFeedHit struct {
	Publisher      string
	RealmID        string
	EntryID        string
	Reason         string
	Tier           string
	Mode           string
	MatchedBuckets int
	TPMMatch       bool
}

// ParseBanFeedPublicKey decodes an Ed25519 public key from base64 (standard or raw) or 64-char hex.
func ParseBanFeedPublicKey(encoded string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(encoded)
	if s == "" {
		return nil, errors.New("signon: empty ban feed public key")
	}
	if len(s) == ed25519.PublicKeySize*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	return nil, errors.New("signon: invalid Ed25519 ban feed public key")
}

func validateBanFeed(feed *BanFeed) error {
	pub := strings.TrimSpace(feed.Publisher)
	if pub == "" || len(pub) > maxFeedFieldLen || hasControlRune(pub) {
		return errors.New("signon: ban feed publisher is invalid")
	}
	feed.Publisher = pub

	realm := strings.ToLower(strings.TrimSpace(feed.RealmID))
	if !validHexSHA256(realm) {
		return errors.New("signon: ban feed realm_id must be 64-char hex")
	}
	feed.RealmID = realm

	if len(feed.Entries) > MaxBanFeedEntries {
		return fmt.Errorf("signon: ban feed has %d entries, max %d", len(feed.Entries), MaxBanFeedEntries)
	}
	for i := range feed.Entries {
		e := &feed.Entries[i]
		id := strings.TrimSpace(e.ID)
		if id == "" || len(id) > maxFeedFieldLen || hasControlRune(id) {
			return fmt.Errorf("signon: ban feed entry[%d] id is invalid", i)
		}
		e.ID = id
		if len(e.Buckets) == 0 || len(e.Buckets) > deviceid.NumBuckets {
			return fmt.Errorf("signon: ban feed entry[%d] has invalid bucket count %d", i, len(e.Buckets))
		}
		normBuckets := make(map[int]string, len(e.Buckets))
		for b, fp := range e.Buckets {
			if !deviceid.ValidBucket(b) {
				return fmt.Errorf("signon: ban feed entry[%d] has invalid bucket %d", i, b)
			}
			normFP := strings.ToLower(strings.TrimSpace(fp))
			if !validHexSHA256(normFP) {
				return fmt.Errorf("signon: ban feed entry[%d] bucket %d fingerprint is invalid", i, b)
			}
			normBuckets[b] = normFP
		}
		e.Buckets = normBuckets
	}
	return nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// SignBanFeed canonicalizes, validates, and signs feed with priv, returning the JSON-encoded
// SignedBanFeed envelope suitable for publishing as bans.json.
func SignBanFeed(priv ed25519.PrivateKey, feed BanFeed) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("signon: invalid Ed25519 private key")
	}
	// Clone entries so normalization does not mutate caller slices/maps.
	cp := feed
	if len(feed.Entries) > 0 {
		cp.Entries = make([]BanFeedEntry, len(feed.Entries))
		for i, e := range feed.Entries {
			e.Buckets = maps.Clone(e.Buckets)
			cp.Entries[i] = e
		}
	}
	if err := validateBanFeed(&cp); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, raw)
	return json.Marshal(SignedBanFeed{Feed: raw, Signature: sig})
}

// VerifyBanFeed verifies an Ed25519-signed bans.json envelope against pub and returns
// the parsed and validated BanFeed.
func VerifyBanFeed(pub ed25519.PublicKey, raw []byte) (*BanFeed, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("signon: invalid Ed25519 public key")
	}
	if len(raw) == 0 || len(raw) > MaxBanFeedBytes {
		return nil, errors.New("signon: ban feed size out of range")
	}
	var env SignedBanFeed
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("signon: ban feed envelope unreadable: %w", err)
	}
	if len(env.Feed) == 0 || len(env.Signature) != ed25519.SignatureSize {
		return nil, errors.New("signon: ban feed signature missing or malformed")
	}
	if !ed25519.Verify(pub, env.Feed, env.Signature) {
		return nil, errors.New("signon: ban feed signature verification failed")
	}
	var feed BanFeed
	if err := json.Unmarshal(env.Feed, &feed); err != nil {
		return nil, fmt.Errorf("signon: ban feed payload unreadable: %w", err)
	}
	if err := validateBanFeed(&feed); err != nil {
		return nil, err
	}
	return &feed, nil
}

// BanFeedOption configures a BanFeedStore.
type BanFeedOption func(*BanFeedStore)

// WithFeedNow overrides the clock used for ban entry expiry checks.
func WithFeedNow(now func() time.Time) BanFeedOption {
	return func(s *BanFeedStore) {
		if now != nil {
			s.now = now
		}
	}
}

// WithFeedHTTPClient overrides the HTTP client used to poll subscribed feeds.
func WithFeedHTTPClient(c *http.Client) BanFeedOption {
	return func(s *BanFeedStore) {
		if c != nil {
			s.client = c
		}
	}
}

// WithFeedPollInterval overrides the background polling cadence used by Start.
func WithFeedPollInterval(d time.Duration) BanFeedOption {
	return func(s *BanFeedStore) {
		if d > 0 {
			s.pollInterval = d
		}
	}
}

// WithFeedLogger attaches a logger for feed poll errors and updates.
func WithFeedLogger(l logx.Logger) BanFeedOption {
	return func(s *BanFeedStore) {
		if l != nil {
			s.log = l
		}
	}
}

type loadedFeed struct {
	spec FeedSpec
	feed *BanFeed
}

// BanFeedStore holds verified subscribed federated ban feeds, polls them in the background,
// and checks per-login nonce-blinded peer proofs in constant time.
type BanFeedStore struct {
	now          func() time.Time
	client       *http.Client
	pollInterval time.Duration
	log          logx.Logger

	mu             sync.RWMutex
	specs          []FeedSpec
	loaded         map[string]*loadedFeed // keyed by hex(PubKey) + "|" + URL
	gen            atomic.Uint64          // monotonically incremented on every successful LoadSignedFeed
	peerCheckCalls atomic.Uint64          // test visibility counter for CheckPeerProofs invocations
	started        bool
	wg             sync.WaitGroup
}

func defaultFeedHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("refusing HTTPS downgrade redirect")
			}
			return nil
		},
	}
}

func validateFeedSpec(spec FeedSpec) (FeedSpec, error) {
	if len(spec.PubKey) != ed25519.PublicKeySize {
		return FeedSpec{}, errors.New("signon: feed spec requires a valid Ed25519 public key")
	}
	spec.PubKey = slices.Clone(spec.PubKey)
	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode == "" {
		mode = FeedModeFlag
	}
	if mode != FeedModeBlock && mode != FeedModeFlag {
		return FeedSpec{}, fmt.Errorf("signon: unsupported ban feed mode %q", spec.Mode)
	}
	spec.Mode = mode
	rawURL := strings.TrimSpace(spec.URL)
	if rawURL != "" {
		u, err := url.Parse(rawURL)
		if err != nil || u.Host == "" || u.User != nil {
			return FeedSpec{}, fmt.Errorf("signon: invalid ban feed URL %q", spec.URL)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return FeedSpec{}, fmt.Errorf("signon: unsupported ban feed URL scheme %q", u.Scheme)
		}
		spec.URL = u.String()
	}
	return spec, nil
}

func feedSpecKey(spec FeedSpec) string {
	return hex.EncodeToString(spec.PubKey) + "|" + spec.URL
}

// NewBanFeedStore validates specs and returns a new BanFeedStore.
func NewBanFeedStore(specs []FeedSpec, opts ...BanFeedOption) (*BanFeedStore, error) {
	if len(specs) > MaxSubscribedFeeds {
		return nil, fmt.Errorf("signon: %d ban feeds exceeds maximum %d", len(specs), MaxSubscribedFeeds)
	}
	s := &BanFeedStore{
		now:          time.Now,
		client:       defaultFeedHTTPClient(),
		pollInterval: DefaultFeedPollInterval,
		log:          discard{},
		loaded:       map[string]*loadedFeed{},
	}
	s.gen.Store(1)
	for _, opt := range opts {
		opt(s)
	}
	for _, spec := range specs {
		v, err := validateFeedSpec(spec)
		if err != nil {
			return nil, err
		}
		s.specs = append(s.specs, v)
	}
	return s, nil
}

// LoadSignedFeed verifies raw against spec.PubKey and installs it into the store,
// rejecting sequence rollbacks when a higher Seq was previously loaded for the same spec.
func (s *BanFeedStore) LoadSignedFeed(spec FeedSpec, raw []byte) (*BanFeed, error) {
	v, err := validateFeedSpec(spec)
	if err != nil {
		return nil, err
	}
	feed, err := VerifyBanFeed(v.PubKey, raw)
	if err != nil {
		return nil, err
	}
	key := feedSpecKey(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.loaded[key]; ok && feed.Seq < prev.feed.Seq {
		return nil, fmt.Errorf("signon: ban feed rollback rejected (seq %d < %d)", feed.Seq, prev.feed.Seq)
	}
	s.loaded[key] = &loadedFeed{spec: v, feed: feed}
	s.gen.Add(1)
	return feed, nil
}

// Generation returns the store's monotonic feed generation counter, which starts at 1
// and increments on every successful LoadSignedFeed.
func (s *BanFeedStore) Generation() uint64 {
	return s.gen.Load()
}

// PollOnce fetches and verifies every configured FeedSpec with a non-empty URL.
func (s *BanFeedStore) PollOnce(ctx context.Context) error {
	s.mu.RLock()
	specs := slices.Clone(s.specs)
	s.mu.RUnlock()

	var errs []error
	for _, spec := range specs {
		if spec.URL == "" {
			continue
		}
		if err := s.pollSpec(ctx, spec); err != nil {
			s.log.Warnf("[signon] ban feed poll failed (%s): %v", spec.URL, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *BanFeedStore) pollSpec(ctx context.Context, spec FeedSpec) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("signon: ban feed HTTP %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBanFeedBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > MaxBanFeedBytes {
		return errors.New("signon: ban feed exceeds maximum size")
	}
	feed, err := s.LoadSignedFeed(spec, raw)
	if err != nil {
		return err
	}
	s.log.Infof("[signon] ban feed updated: publisher=%q seq=%d entries=%d mode=%s", feed.Publisher, feed.Seq, len(feed.Entries), spec.Mode)
	return nil
}

// Start launches background polling of all configured feeds until ctx is cancelled.
// Calling Start more than once is a no-op.
func (s *BanFeedStore) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		_ = s.PollOnce(ctx)
		ticker := time.NewTicker(s.pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.PollOnce(ctx)
			}
		}
	}()
}

// Wait blocks until the background polling goroutine started by Start exits.
func (s *BanFeedStore) Wait() {
	s.wg.Wait()
}

// FeedCount returns how many verified feeds are currently loaded.
func (s *BanFeedStore) FeedCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.loaded)
}

// PeerRealms returns the sorted, deduplicated list of 64-char hex realm IDs from all
// currently loaded verified ban feeds.
func (s *BanFeedStore) PeerRealms() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.loaded) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(s.loaded))
	out := make([]string, 0, len(s.loaded))
	for _, lf := range s.loaded {
		if _, dup := seen[lf.feed.RealmID]; dup {
			continue
		}
		seen[lf.feed.RealmID] = struct{}{}
		out = append(out, lf.feed.RealmID)
	}
	slices.Sort(out)
	return out
}

// BlockPeerRealms returns the sorted, deduplicated list of 64-char hex realm IDs from all
// currently loaded verified ban feeds configured with Mode == FeedModeBlock.
func (s *BanFeedStore) BlockPeerRealms() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.loaded) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(s.loaded))
	out := make([]string, 0, len(s.loaded))
	for _, lf := range s.loaded {
		if lf.spec.Mode != FeedModeBlock {
			continue
		}
		if _, dup := seen[lf.feed.RealmID]; dup {
			continue
		}
		seen[lf.feed.RealmID] = struct{}{}
		out = append(out, lf.feed.RealmID)
	}
	slices.Sort(out)
	return out
}

// CheckPeerProofs checks a player's per-login nonce-blinded peer proofs against all
// currently loaded verified ban feeds in constant time.
//
// Matching rule per ban entry: BucketTPM (0) matches OR >= 2 buckets match.
// If any matching feed has Mode == "block", returns (hit, true). If only "flag"-mode
// feeds match, returns (hit, false). Otherwise returns (nil, false).
func (s *BanFeedStore) CheckPeerProofs(loginNonce []byte, proofs map[string]map[int]string) (hit *BanFeedHit, block bool) {
	s.peerCheckCalls.Add(1)
	if len(loginNonce) == 0 || len(proofs) == 0 {
		return nil, false
	}
	decoded := make(map[string]map[int][sha256.Size]byte, len(proofs))
	for realmHex, buckets := range proofs {
		normRealm := strings.ToLower(strings.TrimSpace(realmHex))
		if !validHexSHA256(normRealm) || len(buckets) == 0 {
			continue
		}
		m := make(map[int][sha256.Size]byte, len(buckets))
		for b, proofHex := range buckets {
			if !deviceid.ValidBucket(b) {
				continue
			}
			pb, err := hex.DecodeString(strings.TrimSpace(proofHex))
			if err != nil || len(pb) != sha256.Size {
				continue
			}
			var arr [sha256.Size]byte
			copy(arr[:], pb)
			m[b] = arr
		}
		if len(m) > 0 {
			decoded[normRealm] = m
		}
	}
	if len(decoded) == 0 {
		return nil, false
	}

	// Snapshot feed pointers under read lock so HMAC verification never contends with polling.
	s.mu.RLock()
	feeds := make([]*loadedFeed, 0, len(s.loaded))
	for _, lf := range s.loaded {
		if _, wanted := decoded[lf.feed.RealmID]; wanted {
			feeds = append(feeds, lf)
		}
	}
	s.mu.RUnlock()
	if len(feeds) == 0 {
		return nil, false
	}

	now := s.now()
	mac := hmac.New(sha256.New, loginNonce)
	var expectedBuf [sha256.Size]byte
	var flagHit *BanFeedHit

	for _, lf := range feeds {
		realmProofs := decoded[lf.feed.RealmID]
		for _, entry := range lf.feed.Entries {
			if !entry.ExpiresAt.IsZero() && !now.Before(entry.ExpiresAt) {
				continue
			}
			matches := 0
			tpmMatch := false
			for b, banFPHex := range entry.Buckets {
				gotProof, ok := realmProofs[b]
				if !ok {
					continue
				}
				mac.Reset()
				mac.Write([]byte(banFPHex))
				want := mac.Sum(expectedBuf[:0])
				if hmac.Equal(gotProof[:], want) {
					matches++
					if b == deviceid.BucketTPM {
						tpmMatch = true
					}
				}
			}
			if tpmMatch || matches >= 2 {
				h := &BanFeedHit{
					Publisher:      lf.feed.Publisher,
					RealmID:        lf.feed.RealmID,
					EntryID:        entry.ID,
					Reason:         entry.Reason,
					Tier:           entry.Tier,
					Mode:           lf.spec.Mode,
					MatchedBuckets: matches,
					TPMMatch:       tpmMatch,
				}
				if lf.spec.Mode == FeedModeBlock {
					return h, true
				}
				if flagHit == nil {
					flagHit = h
				}
			}
		}
	}
	return flagHit, false
}
