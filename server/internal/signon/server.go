// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"

	"openwatch/internal/logx"
	"openwatch/internal/securechan"
	"openwatch/internal/srp"
	"openwatch/internal/tasks"
	"openwatch/internal/version"
)

// Defaults of a Config's zero fields.
const (
	DefaultExchangeTimeout     = 10 * time.Second // the whole sign-in, from its first byte
	DefaultChannelTimeout      = 10 * time.Second // a channel's opening and its first frame
	DefaultWindow              = time.Minute
	DefaultStartsPerSource     = 10
	DefaultStartsPerAccount    = 10
	DefaultInProgressPerSource = 4
	DefaultFailuresToLock      = 5
	DefaultLockout             = 5 * time.Minute
	DefaultSessionLife         = 24 * time.Hour
	DefaultMaxSessions         = 16384 // as signin.DefaultMax: a busy evening signs in 600 times an hour, and a player whose session ends for room loses its host
	DefaultSessionsPerAccount  = 4
	DefaultChannelsPerSession  = 8    // open at once
	DefaultIndexesPerSession   = 1024 // ever opened
	DefaultMaxConns            = 256
	DefaultConnsPerSource      = 8
)

// Records gives the record a sign-in answers an identity's first message with: the account's own, banned or not, or the
// fake one of an unknown name (passwords.Store has it).
type Records interface {
	FirstReply(name string) (srp.Verifier, error)
}

// Config is what a Server needs. Records, Welcome and Channel are required; other zero fields take the defaults.
type Config struct {
	Records Records
	// Welcome is what a launcher that signed in as account is told. joinHost is the host that launcher dialed
	// (no port), empty when the client sent none.
	Welcome func(account, joinHost string) Welcome
	// Channel takes an opened channel of a signed-in account. It owns the connection, runs in the channel's own
	// goroutine and may block until the channel ends.
	Channel func(account string, conn *Channel)
	// LobbyPort is the public lobby port. Zero disables discovery.
	LobbyPort uint16
	// ServerVersion, ServerCommit, and ServerProtocol override the build identity reported in
	// kindServerInfo and sign-in welcomes. Zero values default to version.Release, version.Commit,
	// and CurrentServerProtocol.
	ServerVersion  string
	ServerCommit   string
	ServerProtocol int
	// SignUps makes the accounts of joining launchers while the host takes sign-ups (signup.go); nil takes none.
	SignUps SignUps
	// Policy is the clean-install policy (JSON) a signed-in account is sent when it asks (policy.go); nil offers none,
	// and the welcome then says so.
	Policy func(account string) ([]byte, error)
	// Integrity is the server's active integrity disclosure advertised in welcomes and required before channel opens
	// when Mode is "log" or "enforce"; nil or Mode "off" disables consent gating.
	Integrity *IntegrityDisclosure
	// Fallback is the SSH server launchers go through when their connection to this server freezes (fallback.go); a
	// zero one offers none.
	Fallback Fallback
	// Relays are the relays the operator trusts, read at each connection: IP addresses, separated by commas or spaces;
	// nil or "" names none. A tunnel brings every remote player in from its one address, so a relay's sign-ins are
	// limited per account and in all, not per source (counted).
	Relays func() string
	// Banned reports whether an account is banned; nil: none is. A banned account's addresses are barred (barred.go), and
	// BarredPath is the file that keeps them, "" for none.
	Banned     func(account string) bool
	BarredPath string
	// DeviceStateDir holds realm_id, device_pepper, and barred_devices.json when non-empty.
	// DeviceStore, if provided directly, overrides DeviceStateDir.
	DeviceStateDir string
	DeviceStore    *DeviceStore
	// BanFeeds subscribes the server to Ed25519-signed federated ban feeds checked via nonce-blinded peer proofs.
	BanFeeds *BanFeedStore
	// RequireDeviceTokens refuses integrity consent without anonymized device tokens (and peer proofs for active block-mode feeds).
	RequireDeviceTokens bool
	// OnDeviceBlock and OnDeviceFlag are optional audit hooks invoked when incoming device tokens or peer proofs
	// match a local or federated ban entry for a non-banned account.
	OnDeviceBlock func(account, matchedAccount, source, reason string)
	OnDeviceFlag  func(account, matchedAccount, source, reason string)
	Log           logx.Logger
	Rand          io.Reader        // crypto/rand when nil
	Now           func() time.Time // the system's clock when nil

	ExchangeTimeout         time.Duration
	ChannelTimeout          time.Duration
	Window                  time.Duration // for the counts of starts and failures
	StartsPerSource         int
	StartsPerAccount        int
	InProgressPerSource     int
	FailuresToLock          int
	Lockout                 time.Duration
	SessionLife             time.Duration
	MaxSessions             int
	SessionsPerAccount      int
	ChannelsPerSession      int // channels open at once
	IndexesPerSession       int // channels ever opened, each index once
	PoliciesPerSession      int
	PolicyPollsPerSession   int
	ProbesPerSession        int
	ConsentsPerSession      int
	LoopbackGamesPerSession int
	MaxConns                int // connections being read at once, sign-ins and channel openings together
	ConnsPerSource          int // of those, from one source
}

func (c Config) withDefaults() Config {
	durations := []struct {
		v *time.Duration
		d time.Duration
	}{
		{&c.ExchangeTimeout, DefaultExchangeTimeout}, {&c.ChannelTimeout, DefaultChannelTimeout},
		{&c.Window, DefaultWindow}, {&c.Lockout, DefaultLockout}, {&c.SessionLife, DefaultSessionLife},
	}
	for _, d := range durations {
		if *d.v <= 0 {
			*d.v = d.d
		}
	}
	ints := []struct {
		v *int
		d int
	}{
		{&c.StartsPerSource, DefaultStartsPerSource}, {&c.StartsPerAccount, DefaultStartsPerAccount},
		{&c.InProgressPerSource, DefaultInProgressPerSource}, {&c.FailuresToLock, DefaultFailuresToLock},
		{&c.MaxSessions, DefaultMaxSessions}, {&c.SessionsPerAccount, DefaultSessionsPerAccount},
		{&c.ChannelsPerSession, DefaultChannelsPerSession}, {&c.IndexesPerSession, DefaultIndexesPerSession}, {&c.PoliciesPerSession, DefaultPoliciesPerSession},
		{&c.PolicyPollsPerSession, DefaultPolicyPollsPerSession},
		{&c.ProbesPerSession, DefaultProbesPerSession},
		{&c.ConsentsPerSession, DefaultConsentsPerSession},
		{&c.LoopbackGamesPerSession, DefaultLoopbackGamesPerSession},
		{&c.MaxConns, DefaultMaxConns},
		{&c.ConnsPerSource, DefaultConnsPerSource},
	}
	for _, i := range ints {
		if *i.v <= 0 {
			*i.v = i.d
		}
	}
	if c.Rand == nil {
		c.Rand = rand.Reader
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = discard{}
	}
	return c
}

type discard struct{}

func (discard) Infof(string, ...any) {}
func (discard) Warnf(string, ...any) {}

// Server is the sign-in service.
type Server struct {
	cfg       Config
	limits    *limits
	quiet     logx.Limiter
	infoReply []byte

	mu        sync.Mutex
	integrity *IntegrityDisclosure
	sessions  map[[idLen]byte]*session
	conns     map[net.Conn]string   // being read, sign-ins and channel openings, with their sources
	reading   map[string]int        // how many of those each source has
	channels  map[*Channel]struct{} // opened, handed to Channel
	ended     map[string]time.Time  // when End last ended each account's sessions, for the exchanges under way then
	stopped   bool
	bars      *bars
	devices   *DeviceStore
	banFeeds  *BanFeedStore
	used      map[string]map[string]time.Time // the addresses each account signed in from within usedFor, and when last (Bar)
	wg        sync.WaitGroup
}

// session is a signed-in launcher's: the keys its channels are derived from, and what they have used.
type session struct {
	id               [idLen]byte
	account          string
	joinHost         string // host the launcher dialed for sign-in (no port)
	gameHost         string // the game server's host for its matches when not joinHost (LoopbackGame)
	key              []byte
	transcript       []byte
	created          time.Time
	indexes          map[uint32]bool
	channels         map[*Channel]struct{}
	policies         int // policy requests answered
	policyPolls      int // pending policy replies answered
	probes           int // freeze probes answered
	consents         int // integrity consent submissions accepted
	loopbackGames    int // loopback game requests accepted
	consentedDigest  string
	ownDLLSHA256     string
	loginNonce       []byte                    // per-login 32-byte nonce for blinded federated peer proofs
	deviceTokens     map[int]string            // RAM-only realm-scoped tokens from kind 9
	peerProofs       map[string]map[int]string // RAM-only nonce-blinded peer proofs from kind 9
	peerCheckedStore *BanFeedStore             // BanFeedStore instance for peerCheckedGen
	peerCheckedGen   uint64                    // BanFeedStore.Generation() last checked (0 = unchecked)
	peerCheckBlocked bool                      // cached result of CheckPeerProofs at peerCheckedGen
	ended            bool
}

// Channel is an opened channel: the sealed connection of one of the game's Battle.net streams, and the account whose
// sign-in it belongs to.
type Channel struct {
	*securechan.Conn
	account       string
	joinHost      string
	packageID     [sha256.Size]byte
	consentDigest string
	ownDLLSHA256  string
}

// Account is the account the channel's sign-in proved.
func (c *Channel) Account() string { return c.account }

// JoinHost is the host the launcher dialed for password sign-in (no port), empty when unset.
func (c *Channel) JoinHost() string { return c.joinHost }

// ConsentDigest is the verified integrity disclosure digest this channel's session consented to, or empty.
func (c *Channel) ConsentDigest() string { return c.consentDigest }

// OwnDLLSHA256 is the client DLL SHA-256 submitted with this session's integrity consent, or empty.
func (c *Channel) OwnDLLSHA256() string { return c.ownDLLSHA256 }

// JoinHost is the host the newest live sign-in of account dialed (no port), or empty.
func (s *Server) JoinHost(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if best := s.newestJoin(account); best != nil {
		return best.joinHost
	}
	return ""
}

// GameHost is the game server's host for the matches of account's newest live sign-in: 127.0.0.1 when its launcher
// carries the game's datagrams (LoopbackGame), else the welcome's game host, or the host it dialed; empty for none.
func (s *Server) GameHost(account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	best := s.newestJoin(account)
	switch {
	case best == nil:
		return ""
	case best.gameHost != "":
		return best.gameHost
	}
	return best.joinHost
}

// gameAt keeps the host of the welcome's game address for the session: a relay of the game's own (#709) is not the host
// the launcher dialed, and the lobby has to name it too when the launcher does not carry the game's datagrams.
func (s *Server) gameAt(id [idLen]byte, game string) {
	host, _, err := net.SplitHostPort(game)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[id]; sess != nil && host != sess.joinHost {
		sess.gameHost = host
	}
}

// usedFrom keeps an address account signed in from (Server.used).
func (s *Server) usedFrom(account, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remember(account, source)
}

// newestJoin is account's newest live sign-in that dialed a host, or nil; s.mu is held.
func (s *Server) newestJoin(account string) *session {
	var best *session
	for _, sess := range s.sessions {
		if sess.ended || sess.account != account || sess.joinHost == "" {
			continue
		}
		if best == nil || sess.created.After(best.created) {
			best = sess
		}
	}
	return best
}

// PackageID is the applied storage package reported inside the channel's first
// authenticated frame. Zero reports no package; the server checks compatibility.
func (c *Channel) PackageID() [sha256.Size]byte { return c.packageID }

// NewServer checks a configuration and returns a Server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Records == nil || cfg.Welcome == nil || cfg.Channel == nil {
		return nil, errors.New("signon: Records, Welcome and Channel are required")
	}
	cfg = cfg.withDefaults()
	bars, err := openBars(cfg.BarredPath)
	if err != nil {
		return nil, err
	}
	devices := cfg.DeviceStore
	if devices == nil && cfg.DeviceStateDir != "" {
		devices, err = OpenDeviceStore(cfg.DeviceStateDir, cfg.Now)
		if err != nil {
			return nil, err
		}
	}
	s := &Server{
		cfg: cfg, integrity: normalizeDisclosure(cfg.Integrity), bars: bars, devices: devices, banFeeds: cfg.BanFeeds,
		limits: newLimits(cfg), sessions: map[[idLen]byte]*session{}, conns: map[net.Conn]string{},
		reading: map[string]int{}, channels: map[*Channel]struct{}{}, ended: map[string]time.Time{}, used: map[string]map[string]time.Time{},
	}
	s.infoReply = s.serverInfoPayload()
	return s, nil
}

// DeviceStore returns the server's device-barring store, or nil when disabled.
func (s *Server) DeviceStore() *DeviceStore { return s.devices }

// RealmID returns the server's public 32-byte hex realm ID, or empty when device barring is disabled.
func (s *Server) RealmID() string {
	if s.devices == nil {
		return ""
	}
	return s.devices.RealmIDHex()
}

// BanFeeds returns the server's subscribed federated ban feed store, or nil.
func (s *Server) BanFeeds() *BanFeedStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.banFeeds
}

// SetBanFeeds sets or clears the server's subscribed federated ban feed store.
func (s *Server) SetBanFeeds(store *BanFeedStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.banFeeds = store
}

// BarDevice bars all recently seen anonymized device tokens for a banned account, persists
// peppered tokens to barred_devices.json, and returns the bucket count and publishable ban_fp[b].
func (s *Server) BarDevice(account, reason, tier string) (bucketsBarred int, banFPs map[int]string, err error) {
	if s.devices == nil {
		return 0, nil, nil
	}
	return s.devices.BarDevice(account, reason, tier)
}

// UnbarDevice removes all barred device entries for account and marks their IDs removed for bans.json.
func (s *Server) UnbarDevice(account string) (int, error) {
	if s.devices == nil {
		return 0, nil
	}
	return s.devices.UnbarDevice(account)
}

func (s *Server) recordAndEvaluateDevice(account, source string, loginNonce []byte, deviceTokens map[int]string, peerProofs map[string]map[int]string, banFeeds *BanFeedStore) (peerChecked bool, peerGen uint64, peerBlocked bool) {
	if s.devices != nil && len(deviceTokens) > 0 {
		s.devices.RecordSeen(account, deviceTokens)
		if s.banned(account) && s.devices.Follows(account) {
			if n, _, err := s.devices.BarDeviceTokens(account, "followed banned account", "", deviceTokens); err != nil {
				s.cfg.Log.Warnf("[signon] %s device could not be barred for banned account %q: %v", source, account, err)
			} else if n > 0 {
				s.cfg.Log.Infof("[signon] %s barred %d device buckets for banned account %q", source, n, account)
			}
		}
	}
	if s.banned(account) {
		return false, 0, false
	}
	if s.devices != nil && len(deviceTokens) > 0 {
		if matched, hardBlock, softFlag := s.devices.CheckDevice(deviceTokens); hardBlock {
			s.limited("device bar "+source+" "+account, "[signon] %s device of %q hard-blocked (matches barred %q)", source, account, matched)
			if s.cfg.OnDeviceBlock != nil {
				s.cfg.OnDeviceBlock(account, matched, source, "local barred device match")
			}
			return false, 0, false
		} else if softFlag {
			s.limited("device flag "+source+" "+account, "[signon] %s device of %q soft-flagged (1-bucket match with barred %q)", source, account, matched)
			if s.cfg.OnDeviceFlag != nil {
				s.cfg.OnDeviceFlag(account, matched, source, "local 1-bucket device match")
			}
		}
	}
	if banFeeds != nil && len(peerProofs) > 0 && len(loginNonce) > 0 {
		gen := banFeeds.Generation()
		hit, block := banFeeds.CheckPeerProofs(loginNonce, peerProofs)
		blocked := block && hit != nil
		if hit != nil {
			reason := fmt.Sprintf("federated feed %q entry %s", hit.Publisher, hit.EntryID)
			if block {
				s.limited("feed bar "+source+" "+account, "[signon] %s device of %q hard-blocked by %s", source, account, reason)
				if s.cfg.OnDeviceBlock != nil {
					s.cfg.OnDeviceBlock(account, hit.EntryID, source, reason)
				}
			} else {
				s.limited("feed flag "+source+" "+account, "[signon] %s device of %q soft-flagged by %s", source, account, reason)
				if s.cfg.OnDeviceFlag != nil {
					s.cfg.OnDeviceFlag(account, hit.EntryID, source, reason)
				}
			}
		}
		return true, gen, blocked
	}
	return false, 0, false
}

func (s *Server) checkChannelDeviceBarred(account, source string, loginNonce []byte, deviceTokens map[int]string, peerProofs map[string]map[int]string, banFeeds *BanFeedStore, peerChecked, peerBlocked bool) (barred, computedPeer, computedBlocked bool) {
	if s.banned(account) {
		return false, false, false
	}
	if s.devices != nil && len(deviceTokens) > 0 {
		if matched, hardBlock, _ := s.devices.CheckDevice(deviceTokens); hardBlock {
			s.limited("barred device channel "+source+" "+account, "[signon] %s channel of %q refused: device matches barred account %q", source, account, matched)
			return true, false, false
		}
	}
	if banFeeds != nil {
		if peerChecked {
			if peerBlocked {
				s.limited("feed barred channel "+source+" "+account, "[signon] %s channel of %q refused: federated ban feed match", source, account)
				return true, false, false
			}
			return false, false, false
		}
		if len(peerProofs) > 0 && len(loginNonce) > 0 {
			hit, block := banFeeds.CheckPeerProofs(loginNonce, peerProofs)
			blocked := block && hit != nil
			if blocked {
				s.limited("feed barred channel "+source+" "+account, "[signon] %s channel of %q refused: federated ban feed %q entry %s", source, account, hit.Publisher, hit.EntryID)
			}
			return blocked, true, blocked
		}
	}
	return false, false, false
}

// Serve answers the connections of l until ctx ends, then closes them and the channels it opened and returns once they
// are done: nil when ctx ended, else the listener's error.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	closeAll := func() {
		cancelServe()
		l.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stopped = true
		for conn := range s.conns {
			conn.Close()
		}
		for ch := range s.channels {
			ch.Close()
		}
	}
	stop := context.AfterFunc(ctx, closeAll)
	defer stop()
	if s.devices != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-serveCtx.Done():
					return
				case <-ticker.C:
					if _, err := s.devices.PruneExpired(); err != nil {
						s.cfg.Log.Warnf("[signon] pruning expired barred devices failed: %v", err)
					}
				}
			}
		}()
	}
	s.cfg.Log.Infof("[signon] sign-in listening on %s", l.Addr())
	for {
		conn, err := l.Accept()
		if err != nil {
			closeAll()
			s.wg.Wait()
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("signon: %w", err)
		}
		if !s.track(conn) {
			continue
		}
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

// track takes a connection to be read, before a byte of it is, unless the server reads as many as it may, in all or
// from the connection's source.
func (s *Server) track(conn net.Conn) bool {
	source := sourceOf(conn)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stopped:
	case len(s.conns) >= s.cfg.MaxConns:
		if n := s.quiet.Hit("full"); n > 0 {
			s.cfg.Log.Warnf("[signon] %s refused: %d connections are being read already (x%d)", conn.RemoteAddr(), len(s.conns), n)
		}
	case s.reading[source] >= s.cfg.ConnsPerSource && !s.relay(source):
		if n := s.quiet.Hit("source " + source); n > 0 {
			s.cfg.Log.Warnf("[signon] %s refused: %d connections of its source are being read already (x%d)", source, s.reading[source], n)
		}
	default:
		s.conns[conn] = source
		s.reading[source]++
		return true
	}
	conn.Close()
	return false
}

// release stops tracking a connection being read; with keep, the connection stays open for its channel.
func (s *Server) release(conn net.Conn, keep bool) {
	s.mu.Lock()
	if source, ok := s.conns[conn]; ok {
		delete(s.conns, conn)
		if s.reading[source]--; s.reading[source] <= 0 {
			delete(s.reading, source)
		}
	}
	s.mu.Unlock()
	if !keep {
		conn.Close()
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer s.release(conn, false)
	defer func() {
		if v := recover(); v != nil {
			s.cfg.Log.Warnf("[signon] %s dropped after a %v\n%s", conn.RemoteAddr(), &tasks.Panic{Value: v}, tasks.Stack())
		}
	}()
	// A sign-in has ExchangeTimeout and a channel's opening ChannelTimeout, each from its connection's start.
	accepted := time.Now()
	if err := conn.SetDeadline(accepted.Add(min(s.cfg.ExchangeTimeout, s.cfg.ChannelTimeout))); err != nil {
		return
	}
	head, err := readFull(conn, len(magic)+1)
	if err != nil || string(head[:len(magic)]) != magic {
		return
	}
	switch head[len(magic)] {
	case kindSignIn:
		s.signIn(conn, accepted)
	case kindSignUp:
		s.signUp(conn, accepted)
	case kindPolicy:
		if err := conn.SetDeadline(accepted.Add(s.cfg.ChannelTimeout)); err != nil {
			return
		}
		s.servePolicy(conn)
	case kindProbe:
		if err := conn.SetDeadline(accepted.Add(s.cfg.ChannelTimeout)); err != nil {
			return
		}
		s.serveProbe(conn)
	case kindLobbyPort:
		s.writeLobbyPort(conn)
	case kindServerInfo:
		s.writeServerInfo(conn)
	case kindLoopbackGame:
		if err := conn.SetDeadline(accepted.Add(s.cfg.ChannelTimeout)); err != nil {
			return
		}
		s.serveLoopbackGame(conn)
	case kindIntegrityConsent:
		if err := conn.SetDeadline(accepted.Add(s.cfg.ChannelTimeout)); err != nil {
			return
		}
		s.serveIntegrityConsent(conn)
	case kindChannel:
		if err := conn.SetDeadline(accepted.Add(s.cfg.ChannelTimeout)); err != nil {
			return
		}
		if ch, ok := s.openChannel(conn); ok {
			s.release(conn, true) // no longer an opening being read: its channel holds it
			s.runChannel(ch)
		}
	}
}

func sourceOf(conn net.Conn) string {
	return sourceKey(conn.RemoteAddr().String())
}

// sourceKey is the source a peer's address counts as: its IP address, or for an IPv6 address other than the loopback
// its /48 prefix so a single residential IPv6 allocation cannot multiply rate-limit buckets.
func sourceKey(address string) string {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return address
	}
	addr := ap.Addr().Unmap()
	if addr.Is6() && !addr.IsLoopback() {
		return netip.PrefixFrom(addr, 48).Masked().String()
	}
	return addr.String()
}

// relay reports whether source is one of the relays the operator named (Config.Relays). A name that is no IP address
// names no relay.
func (s *Server) relay(source string) bool {
	if s.cfg.Relays == nil {
		return false
	}
	for _, field := range strings.FieldsFunc(s.cfg.Relays(), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if a, err := netip.ParseAddr(field); err == nil && sourceKey(netip.AddrPortFrom(a, 0).String()) == source {
			return true
		}
	}
	return false
}

// counted is the source the limits count a sign-in of identity from. A relay's (Config.Relays) is the relay and the
// identity: each account behind it has the limits of a source of its own, and the account's own limits still hold.
// Sign-ups keep the relay's own source, so a guess of the sign-up code, one secret for every name, stays limited.
func (s *Server) counted(source, identity string) string {
	if s.relay(source) {
		return source + " " + identity
	}
	return source
}

// limited logs a line a peer can repeat: the first time, then at each power of two of its key.
func (s *Server) limited(key, format string, args ...any) {
	if n := s.quiet.Hit(key); n > 0 {
		s.cfg.Log.Warnf(format+" (x%d)", append(args, n)...)
	}
}

func (s *Server) signIn(conn net.Conn, accepted time.Time) {
	if err := conn.SetDeadline(accepted.Add(s.cfg.ExchangeTimeout)); err != nil {
		return
	}
	source := sourceOf(conn)
	r := bufio.NewReader(conn)
	n, err := readByte(r)
	if err != nil || n == 0 {
		return
	}
	identityBytes, err := readFull(r, int(n))
	if err != nil {
		return
	}
	identity := string(identityBytes)
	A, err := readFull(r, groupLen)
	if err != nil {
		return
	}
	hostLen, err := readByte(r)
	if err != nil {
		return
	}
	var joinHost string
	if hostLen > 0 {
		if hostLen > maxJoinHost {
			return
		}
		hostBytes, hostErr := readFull(r, int(hostLen))
		if hostErr != nil {
			return
		}
		joinHost = string(hostBytes)
		if !validJoinHost(joinHost) {
			return
		}
	}
	refuse := func() { _, _ = conn.Write([]byte{statusRefuse}) }
	counted := s.counted(source, identity)
	ok, why := s.limits.start(counted, identity)
	if !ok {
		s.limited("limit "+counted+" "+why, "[signon] %s sign-in of %q refused: %s", source, identity, why)
		refuse()
		return
	}
	defer s.limits.done(counted)
	if s.barred(source, identity) {
		s.limited("barred "+source, "[signon] %s sign-in of %q refused: a banned account used this address", source, identity)
		refuse()
		return
	}
	if s.kickedLately(identity) {
		s.limited("kicked "+source, "[signon] %s sign-in of %q refused: its sessions were ended less than %v ago", source, identity, kickHold)
		refuse()
		return
	}
	began := time.Now() // before the record is read: an End after it may come with a record that replaced it
	record, err := s.cfg.Records.FirstReply(identity)
	if err != nil {
		s.limited("record "+source, "[signon] %s sign-in of %q refused: %v", source, identity, err)
		refuse()
		return
	}
	server, B, err := srp.NewServer(s.cfg.Rand, identity, record)
	if err != nil {
		s.limited("start "+source, "[signon] %s sign-in of %q refused: %v", source, identity, err)
		refuse()
		return
	}
	challenge := append([]byte{statusGo, byte(len(record.Salt))}, record.Salt...)
	challenge = append(appendU32(challenge, record.Iterations), B...)
	if _, err := conn.Write(challenge); err != nil {
		return
	}
	m1, err := readFull(r, proofLen)
	if err != nil {
		return
	}
	failed := func(why string) {
		failures := s.limits.failed(counted, identity)
		s.limited("proof "+source+" "+identity, "[signon] %s sign-in of %q refused: %s", source, identity, why)
		time.Sleep(failureDelay(failures)) // the exchange's deadline still holds
		refuse()
	}
	m2, sess, err := server.Finish(A, m1)
	if err != nil {
		failed("the proof failed")
		return
	}
	id, err := s.newSession(identity, joinHost, sess.Key(), sess.Transcript(), began)
	if errors.Is(err, errEndedSince) {
		failed("its account's sessions were ended while it was under way")
		return
	}
	if err != nil {
		s.cfg.Log.Warnf("[signon] %s sign-in of %q refused: %v", source, identity, err)
		refuse()
		return
	}
	s.limits.succeeded(identity)
	s.usedFrom(identity, source)
	if s.banned(identity) && s.bars.follows(identity) && !s.shared(source) {
		if n, err := s.bars.add(identity, source); err != nil {
			s.cfg.Log.Warnf("[signon] %s could not be barred for the banned account %q: %v", source, identity, err)
		} else if n > 0 {
			s.cfg.Log.Infof("[signon] %s is barred: the banned account %q signed in from it", source, identity)
		}
	}
	w := s.cfg.Welcome(identity, joinHost)
	w.Policy = 0
	if s.cfg.Policy != nil {
		w.Policy = PolicyVersion
	}
	s.gameAt(id, w.Game)
	w.Fallback = s.cfg.Fallback.Address
	if w.Integrity == nil {
		w.Integrity = s.Integrity()
	}
	if w.ServerVersion == "" {
		w.ServerVersion = sanitizeInfoText(s.cfg.ServerVersion)
		if w.ServerVersion == "" {
			w.ServerVersion = sanitizeInfoText(version.Release)
		}
	}
	if w.ServerCommit == "" {
		w.ServerCommit = sanitizeInfoText(s.cfg.ServerCommit)
		if w.ServerCommit == "" {
			w.ServerCommit = sanitizeInfoText(version.Commit)
		}
	}
	if w.ServerProtocol == 0 {
		if s.cfg.ServerProtocol > 0 {
			w.ServerProtocol = s.cfg.ServerProtocol
		} else {
			w.ServerProtocol = CurrentServerProtocol
		}
	}
	if w.RealmID == "" && s.devices != nil {
		w.RealmID = s.devices.RealmIDHex()
	}
	if bf := s.BanFeeds(); len(w.PeerRealms) == 0 && bf != nil {
		w.PeerRealms = bf.PeerRealms()
	}
	if w.LoginNonce == "" && (w.RealmID != "" || len(w.PeerRealms) > 0) {
		if nonce := s.sessionLoginNonce(id); len(nonce) > 0 {
			w.LoginNonce = hex.EncodeToString(nonce)
		}
	}
	welcome, err := w.Bytes()
	if err != nil {
		s.EndSession(id)
		refuse()
		return
	}
	reply := append([]byte{statusGo}, m2...)
	reply = append(reply, id[:]...)
	reply = append(appendU16(reply, uint16(len(welcome))), welcome...)
	reply = append(reply, welcomeMAC(sess.Key(), sess.Transcript(), id[:], welcome)...)
	if _, err := conn.Write(reply); err != nil {
		s.EndSession(id)
		return
	}
	s.cfg.Log.Infof("[signon] %s signed in as %q", source, identity)
}

// kickHold is how long an account whose sessions End ended may not sign in. The game dials again at once when its stream
// ends; the hold makes a kicked game stop at its login screen, and LOGIN signs it in again (D45).
const kickHold = 10 * time.Second

func (s *Server) kickedLately(account string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.ended[account]
	return ok && time.Since(at) < kickHold // End stamps time.Now, as the exchanges compare
}

// errEndedSince is a sign-in's whose account had its sessions ended after the exchange began.
var errEndedSince = errors.New("the account's sessions were ended while the exchange was under way")

// newSession keeps a signed-in launcher's session and returns its id. An account holds at most SessionsPerAccount
// sessions (its oldest ends). The server holds at most MaxSessions: at the limit the oldest session with no open
// channel ends, as a closed launcher leaves its session behind, and a new one is refused when all have one (#702). An
// exchange that began before End last ended the account's sessions gets none, as its record may be one a new password replaced.
func (s *Server) newSession(account, joinHost string, key, transcript []byte, began time.Time) ([idLen]byte, error) {
	var id [idLen]byte
	if _, err := io.ReadFull(s.cfg.Rand, id[:]); err != nil {
		return id, fmt.Errorf("no random session id: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, ok := s.ended[account]; ok && !at.Before(began) {
		return id, errEndedSince
	}
	now := s.cfg.Now()
	var oldest, idle *session
	mine := 0
	for sid, sess := range s.sessions {
		if sess.ended || now.Sub(sess.created) >= s.cfg.SessionLife {
			s.endLocked(sess)
			delete(s.sessions, sid)
			continue
		}
		if sess.account == account {
			mine++
			if oldest == nil || sess.created.Before(oldest.created) {
				oldest = sess
			}
		}
		if len(sess.channels) == 0 && (idle == nil || sess.created.Before(idle.created)) {
			idle = sess
		}
	}
	if mine >= s.cfg.SessionsPerAccount && oldest != nil {
		s.endLocked(oldest)
		delete(s.sessions, oldest.id)
	}
	if len(s.sessions) >= s.cfg.MaxSessions && idle != nil {
		s.endLocked(idle)
		delete(s.sessions, idle.id)
	}
	if len(s.sessions) >= s.cfg.MaxSessions {
		return id, errors.New("the server holds as many sessions as it may")
	}
	if _, taken := s.sessions[id]; taken {
		return id, errors.New("a session id came up twice")
	}
	var loginNonce []byte
	if s.devices != nil || s.banFeeds != nil {
		loginNonce = make([]byte, 32)
		if _, err := rand.Read(loginNonce); err != nil {
			return id, fmt.Errorf("no random login nonce: %w", err)
		}
	}
	s.sessions[id] = &session{id: id, account: account, joinHost: joinHost, key: key, transcript: transcript, created: now,
		indexes: map[uint32]bool{}, channels: map[*Channel]struct{}{}, loginNonce: loginNonce}
	return id, nil
}

func (s *Server) sessionLoginNonce(id [idLen]byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	if sess == nil {
		return nil
	}
	if len(sess.loginNonce) == 0 {
		nonce := make([]byte, 32)
		if _, err := rand.Read(nonce); err == nil {
			sess.loginNonce = nonce
		}
	}
	return append([]byte(nil), sess.loginNonce...)
}

// validJoinHost is a host name or IPv4 for lobby/game dials: no port, slash, or spaces.
func validJoinHost(host string) bool {
	if host == "" || len(host) > maxJoinHost {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c == ':' || c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			return false
		}
	}
	return true
}

// endLocked marks a session ended and closes its channels; s.mu is held.
func (s *Server) endLocked(sess *session) {
	sess.ended = true
	for ch := range sess.channels {
		ch.Close()
	}
}

// EndSession ends one session and closes its channels.
func (s *Server) EndSession(id [idLen]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[id]; ok {
		s.endLocked(sess)
		delete(s.sessions, id)
	}
}

// End ends every session of an account and closes their channels, as a kick or a ban does, and returns how many
// sessions there were. An exchange of the account under way at the time gets no session either.
func (s *Server) End(account string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for a, at := range s.ended {
		if now.Sub(at) > max(s.cfg.ExchangeTimeout, kickHold) { // no exchange under way then is under way still, nor held
			delete(s.ended, a)
		}
	}
	s.ended[account] = now
	n := 0
	for id, sess := range s.sessions {
		if sess.account == account {
			s.endLocked(sess)
			delete(s.sessions, id)
			n++
		}
	}
	return n
}

// Sessions is how many sessions are live.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// openChannel reads a channel's preamble, opens it and proves it by its first frame; false when it is refused. A
// channel counts against its session's limits only once its first frame has proved it.
func (s *Server) openChannel(conn net.Conn) (*Channel, bool) {
	source := sourceOf(conn)
	pre, err := readFull(conn, idLen+4)
	if err != nil {
		return nil, false
	}
	var id [idLen]byte
	copy(id[:], pre)
	index := binary.BigEndian.Uint32(pre[idLen:])
	s.mu.Lock()
	sess, ok := s.sessions[id]
	live := ok && !sess.ended && s.cfg.Now().Sub(sess.created) < s.cfg.SessionLife && s.roomLocked(sess, index)
	var key, transcript []byte
	var account, joinHost, consentDigest, ownDLL string
	missingConsent := false
	if live {
		account, joinHost = sess.account, sess.joinHost
		consentDigest, ownDLL = sess.consentedDigest, sess.ownDLLSHA256
		if (s.requiresIntegrityConsentLocked() && sess.consentedDigest != s.integrity.Digest) || s.requiresDeviceIdentityMissingLocked(sess) {
			missingConsent = true
			live = false
		} else {
			key, transcript = sess.key, sess.transcript
		}
	}
	s.mu.Unlock()
	if missingConsent {
		s.limited("channel consent "+source, "[signon] %s channel of %q refused: %v", source, account, ErrIntegrityConsentRequired)
		return nil, false
	}
	if !live {
		s.limited("channel "+source, "[signon] %s a channel of no live session, or one over its limits, refused", source)
		return nil, false
	}
	if s.barred(source, account) {
		s.limited("barred channel "+source, "[signon] %s a channel of %q refused: a banned account used this address", source, account)
		return nil, false
	}
	keys, err := securechan.DeriveKeys(key, transcript, index)
	if err != nil {
		return nil, false
	}
	sealed, err := securechan.Server(conn, keys)
	if err != nil {
		return nil, false
	}
	first := make([]byte, 16384)
	n, err := sealed.Read(first)
	if err != nil || n != sha256.Size {
		s.limited("channel proof "+source, "[signon] %s a channel that did not prove its session was closed", source)
		return nil, false
	}
	ch := &Channel{Conn: sealed, account: account, joinHost: joinHost, consentDigest: consentDigest, ownDLLSHA256: ownDLL}
	copy(ch.packageID[:], first[:n])

	s.mu.Lock()
	if sess.ended || !s.roomLocked(sess, index) || s.stopped ||
		(s.requiresIntegrityConsentLocked() && sess.consentedDigest != s.integrity.Digest) ||
		s.requiresDeviceIdentityMissingLocked(sess) {
		s.mu.Unlock()
		return nil, false
	}
	// Consume index once the session proof succeeded so a barred or malicious session
	// cannot replay the same index=0 in an infinite loop.
	sess.indexes[index] = true
	loginNonce := append([]byte(nil), sess.loginNonce...)
	deviceTokens := maps.Clone(sess.deviceTokens)
	banFeeds := s.banFeeds
	var peerGen uint64
	var peerChecked, peerBlocked bool
	var peerProofs map[string]map[int]string
	if banFeeds != nil {
		peerGen = banFeeds.Generation()
		if sess.peerCheckedStore == banFeeds && sess.peerCheckedGen == peerGen {
			peerChecked = true
			peerBlocked = sess.peerCheckBlocked
		} else if len(sess.peerProofs) > 0 && len(loginNonce) > 0 {
			peerProofs = make(map[string]map[int]string, len(sess.peerProofs))
			for r, m := range sess.peerProofs {
				peerProofs[r] = maps.Clone(m)
			}
		}
	}
	consentSeq := sess.consents
	s.mu.Unlock()

	barred, computedPeer, computedBlocked := s.checkChannelDeviceBarred(account, source, loginNonce, deviceTokens, peerProofs, banFeeds, peerChecked, peerBlocked)
	if computedPeer {
		s.mu.Lock()
		if cur := s.sessions[id]; cur == sess && !cur.ended && cur.consents == consentSeq {
			cur.peerCheckedStore = banFeeds
			cur.peerCheckedGen = peerGen
			cur.peerCheckBlocked = computedBlocked
		}
		s.mu.Unlock()
	}
	if barred {
		return nil, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.ended || s.stopped || len(sess.channels) >= s.cfg.ChannelsPerSession ||
		(s.requiresIntegrityConsentLocked() && sess.consentedDigest != s.integrity.Digest) ||
		s.requiresDeviceIdentityMissingLocked(sess) {
		return nil, false
	}
	ch.consentDigest = sess.consentedDigest
	ch.ownDLLSHA256 = sess.ownDLLSHA256
	s.remember(sess.account, source)
	sess.channels[ch] = struct{}{}
	s.channels[ch] = struct{}{}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		delete(sess.channels, ch)
		delete(s.channels, ch)
		return nil, false
	}
	s.cfg.Log.Infof("[signon] %s channel %d of %q opened", source, index, sess.account)
	return ch, true
}

// roomLocked says whether sess may open a channel of index: each index once, and a cap on open channels only (D45).
func (s *Server) roomLocked(sess *session, index uint32) bool {
	return !sess.indexes[index] && len(sess.indexes) < s.cfg.IndexesPerSession && len(sess.channels) < s.cfg.ChannelsPerSession
}

func (s *Server) runChannel(ch *Channel) {
	defer func() {
		ch.Close()
		s.mu.Lock()
		delete(s.channels, ch)
		for _, sess := range s.sessions {
			delete(sess.channels, ch)
		}
		s.mu.Unlock()
	}()
	s.cfg.Channel(ch.account, ch)
}
