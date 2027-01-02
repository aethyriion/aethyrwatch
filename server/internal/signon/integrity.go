// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package signon

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"openwatch/internal/deviceid"
)

// A signed-in launcher whose welcome carries an active IntegrityDisclosure submits explicit consent on a connection of
// its own (kind 9) before opening any Battle.net channel:
//
//	integrity consent, launcher: session id (16), payload length (2 BE), JSON IntegrityConsent, MAC (32)
//	integrity consent, server: status (1 byte: 0 accepted, 1 refused)
//
// The MAC is HMAC-SHA256 under an HKDF-SHA256 key derived from the SRP session key and transcript with the domain
// "openwatch signon v3 integrity consent", binding the session id, payload length and exact JSON payload.
const (
	kindIntegrityConsent byte = 9
	// IntegrityDisclosureVersion is the current schema version for IntegrityDisclosure.
	IntegrityDisclosureVersion = 1
	// MaxIntegrityConsent is the maximum JSON size accepted for an IntegrityConsent payload.
	MaxIntegrityConsent = 16384
	// DefaultConsentsPerSession bounds how many consent submissions one session may send.
	DefaultConsentsPerSession = 8
	integrityConsentDomain    = "openwatch signon v3 integrity consent"
)

// ErrIntegrityConsentRequired is returned when a channel is refused because the session has not consented to the
// server's active integrity policy.
var ErrIntegrityConsentRequired = errors.New("integrity consent required for current server policy")

// ErrIntegrityConsentRefused is returned when the server refuses a consent submission.
var ErrIntegrityConsentRefused = errors.New("signon: integrity consent refused")

// IntegrityConsent is the launcher's signed consent message submitted over kindIntegrityConsent.
type IntegrityConsent struct {
	Digest          string                    `json:"digest"`
	CleanPolicyHash string                    `json:"clean_policy_hash,omitempty"`
	CleanInstallOK  bool                      `json:"clean_install_ok,omitempty"`
	LauncherCommit  string                    `json:"launcher_commit,omitempty"`
	OwnDLLSHA256    string                    `json:"own_dll_sha256,omitempty"`
	DeviceTokens    map[int]string            `json:"device_tokens,omitempty"`
	PeerProofs      map[string]map[int]string `json:"peer_proofs,omitempty"`
}

// AttachDeviceIdentity populates c.DeviceTokens and c.PeerProofs from raw locally collected
// signals (deviceid.Collect) using the server's Welcome.RealmID, Welcome.LoginNonce, and
// Welcome.PeerRealms. It is a no-op when signals is empty or Welcome omits those fields.
func (s *Session) AttachDeviceIdentity(c *IntegrityConsent, signals map[int]string) {
	if s == nil || c == nil || len(signals) == 0 {
		return
	}
	if realmHex := strings.ToLower(strings.TrimSpace(s.Welcome.RealmID)); validHexSHA256(realmHex) {
		if realmBytes, err := hex.DecodeString(realmHex); err == nil && len(realmBytes) == 32 {
			c.DeviceTokens = deviceid.ComputeLocalTokens(realmBytes, signals)
		}
	}
	if nonceHex := strings.ToLower(strings.TrimSpace(s.Welcome.LoginNonce)); validHexSHA256(nonceHex) && len(s.Welcome.PeerRealms) > 0 {
		if nonceBytes, err := hex.DecodeString(nonceHex); err == nil && len(nonceBytes) == 32 {
			peers := make(map[string][]byte, len(s.Welcome.PeerRealms))
			for _, pr := range s.Welcome.PeerRealms {
				norm := strings.ToLower(strings.TrimSpace(pr))
				if !validHexSHA256(norm) {
					continue
				}
				if b, err := hex.DecodeString(norm); err == nil && len(b) == 32 {
					peers[norm] = b
				}
			}
			if len(peers) > 0 {
				c.PeerProofs = deviceid.ComputePeerProofs(nonceBytes, peers, signals)
			}
		}
	}
}

func integrityConsentMAC(key, transcript []byte, id [idLen]byte, payload []byte) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, key, transcript, integrityConsentDomain, 32)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, k)
	m.Write(id[:])
	m.Write(appendU16(nil, uint16(len(payload))))
	m.Write(payload)
	return m.Sum(nil), nil
}

func normalizeDisclosure(d *IntegrityDisclosure) *IntegrityDisclosure {
	if d == nil || d.Mode == "" || d.Mode == "off" {
		return nil
	}
	cp := *d
	if cp.Version == 0 {
		cp.Version = IntegrityDisclosureVersion
	}
	if cp.Digest == "" {
		cp.Digest = cp.ComputeDigest()
	}
	return &cp
}

func validHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// SetIntegrity sets or clears the active IntegrityDisclosure advertised in welcomes and enforced on channel opens.
func (s *Server) SetIntegrity(d *IntegrityDisclosure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.integrity = normalizeDisclosure(d)
}

// SetIntegrityPolicyHash updates PolicyHash on the active disclosure without altering Digest.
func (s *Server) SetIntegrityPolicyHash(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.integrity != nil {
		s.integrity.PolicyHash = hash
	}
}

// Integrity returns a copy of the active IntegrityDisclosure, or nil when integrity checks are off.
func (s *Server) Integrity() *IntegrityDisclosure {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.integrity == nil {
		return nil
	}
	cp := *s.integrity
	return &cp
}

func (s *Server) requiresIntegrityConsentLocked() bool {
	return s.integrity != nil && s.integrity.Mode != "" && s.integrity.Mode != "off"
}

// requiresDeviceIdentityMissingLocked reports whether RequireDeviceTokens is enabled and
// sess lacks required device tokens or peer proofs for active block-mode ban feeds; s.mu is held.
func (s *Server) requiresDeviceIdentityMissingLocked(sess *session) bool {
	if !s.cfg.RequireDeviceTokens {
		return false
	}
	if (s.devices != nil || s.banFeeds == nil) && len(sess.deviceTokens) == 0 {
		return true
	}
	if s.banFeeds != nil {
		for _, realm := range s.banFeeds.BlockPeerRealms() {
			if len(sess.peerProofs[realm]) == 0 {
				return true
			}
		}
	}
	return false
}

// IntegrityConsent returns the verified consent digest and optional own-DLL SHA-256 of account's newest live consented session.
func (s *Server) IntegrityConsent(account string) (digest, ownDLLSHA256 string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.requiresIntegrityConsentLocked() {
		return "", "", false
	}
	wantDigest := s.integrity.Digest
	now := s.cfg.Now()
	var best *session
	for _, sess := range s.sessions {
		if sess.ended || sess.account != account || now.Sub(sess.created) >= s.cfg.SessionLife || sess.consentedDigest == "" || sess.consentedDigest != wantDigest {
			continue
		}
		if best == nil || sess.created.After(best.created) {
			best = sess
		}
	}
	if best == nil {
		return "", "", false
	}
	return best.consentedDigest, best.ownDLLSHA256, true
}

// HasSession reports whether account currently holds any live sign-in session.
func (s *Server) HasSession(account string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	for _, sess := range s.sessions {
		if !sess.ended && sess.account == account && now.Sub(sess.created) < s.cfg.SessionLife {
			return true
		}
	}
	return false
}

func (s *Server) serveIntegrityConsent(conn net.Conn) {
	source := sourceOf(conn)
	head, err := readFull(conn, idLen+2)
	if err != nil {
		return
	}
	var id [idLen]byte
	copy(id[:], head[:idLen])
	n := int(binary.BigEndian.Uint16(head[idLen:]))
	if n == 0 || n > MaxIntegrityConsent {
		_, _ = conn.Write([]byte{statusRefuse})
		return
	}
	rest, err := readFull(conn, n+proofLen)
	if err != nil {
		return
	}
	payload := rest[:n]
	tag := rest[n:]

	refuse := func(key, reason string) {
		s.limited(key, "[signon] %s integrity consent refused: %s", source, reason)
		_, _ = conn.Write([]byte{statusRefuse})
	}

	var c IntegrityConsent
	if err := json.Unmarshal(payload, &c); err != nil {
		refuse("consent json "+source, "malformed JSON")
		return
	}
	ownHash := strings.ToLower(strings.TrimSpace(c.OwnDLLSHA256))
	if ownHash != "" && !validHexSHA256(ownHash) {
		refuse("consent hash "+source, "invalid own_dll_sha256")
		return
	}
	deviceTokens, okTokens := normalizeDeviceTokens(c.DeviceTokens)
	if !okTokens {
		refuse("consent device tokens "+source, "invalid device_tokens")
		return
	}
	peerProofs, okProofs := normalizePeerProofs(c.PeerProofs)
	if !okProofs {
		refuse("consent peer proofs "+source, "invalid peer_proofs")
		return
	}

	s.mu.Lock()
	sess, ok := s.sessions[id]
	live := ok && !sess.ended && s.cfg.Now().Sub(sess.created) < s.cfg.SessionLife && sess.consents < s.cfg.ConsentsPerSession
	active := s.requiresIntegrityConsentLocked()
	deviceOnlyOK := !active && (s.devices != nil || s.banFeeds != nil) && c.Digest == "" && (len(deviceTokens) > 0 || len(peerProofs) > 0)
	wantDigest := ""
	if active {
		wantDigest = s.integrity.Digest
	}
	var account string
	var loginNonce []byte
	var banFeeds *BanFeedStore
	if live && (active || deviceOnlyOK) {
		wantMAC, macErr := integrityConsentMAC(sess.key, sess.transcript, id, payload)
		if macErr != nil || !hmac.Equal(wantMAC, tag) {
			s.mu.Unlock()
			refuse("consent mac "+source, "invalid MAC")
			return
		}
		if active && (c.Digest == "" || c.Digest != wantDigest) {
			s.mu.Unlock()
			refuse("consent digest "+source, "digest does not match current server policy")
			return
		}
		if s.cfg.RequireDeviceTokens {
			if (s.devices != nil || s.banFeeds == nil) && len(deviceTokens) == 0 {
				s.mu.Unlock()
				refuse("consent device tokens required "+source, "device tokens required")
				return
			}
			if s.banFeeds != nil {
				for _, realm := range s.banFeeds.BlockPeerRealms() {
					if len(peerProofs[realm]) == 0 {
						s.mu.Unlock()
						refuse("consent peer proofs required "+source, "peer proofs required for active block ban feed")
						return
					}
				}
			}
		}
		sess.consents++
		consentSeq := sess.consents
		if active {
			sess.consentedDigest = c.Digest
		}
		sess.ownDLLSHA256 = ownHash
		if len(deviceTokens) > 0 {
			sess.deviceTokens = deviceTokens
		}
		if len(peerProofs) > 0 {
			sess.peerProofs = peerProofs
			sess.peerCheckedStore = nil
			sess.peerCheckedGen = 0
			sess.peerCheckBlocked = false
		}
		account = sess.account
		loginNonce = append([]byte(nil), sess.loginNonce...)
		banFeeds = s.banFeeds
		s.mu.Unlock()

		peerChecked, peerGen, peerBlocked := s.recordAndEvaluateDevice(account, source, loginNonce, deviceTokens, peerProofs, banFeeds)
		if peerChecked {
			s.mu.Lock()
			if cur := s.sessions[id]; cur == sess && !cur.ended && cur.consents == consentSeq {
				cur.peerCheckedStore = banFeeds
				cur.peerCheckedGen = peerGen
				cur.peerCheckBlocked = peerBlocked
			}
			s.mu.Unlock()
		}

		if active {
			short := c.Digest
			if len(short) > 12 {
				short = short[:12]
			}
			s.cfg.Log.Infof("[signon] %s recorded integrity consent for %q (digest %s)", source, account, short)
		} else {
			s.cfg.Log.Infof("[signon] %s recorded device identity for %q", source, account)
		}
		_, _ = conn.Write([]byte{statusGo})
		return
	}
	s.mu.Unlock()
	if !active && !deviceOnlyOK {
		refuse("consent inactive "+source, "integrity consent is not active")
		return
	}
	refuse("consent session "+source, "no live session or over limit")
}

// SendIntegrityConsent submits authenticated player consent for the server's active IntegrityDisclosure.
func (s *Session) SendIntegrityConsent(ctx context.Context, c IntegrityConsent) error {
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > MaxIntegrityConsent {
		return fmt.Errorf("%w: consent payload length %d", errProtocol, len(payload))
	}
	mac, err := integrityConsentMAC(s.key, s.transcript, s.id, payload)
	if err != nil {
		return err
	}
	dialer := net.Dialer{Timeout: DefaultDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(DefaultChannelTimeout)); err != nil {
		return err
	}
	req := append([]byte(magic), kindIntegrityConsent)
	req = append(req, s.id[:]...)
	req = appendU16(req, uint16(len(payload)))
	req = append(req, payload...)
	req = append(req, mac...)
	if _, err := conn.Write(req); err != nil {
		return err
	}
	status, err := readByte(conn)
	if err != nil {
		if closedByPeer(err) {
			return ErrIntegrityConsentRefused
		}
		return err
	}
	if status != statusGo {
		return ErrIntegrityConsentRefused
	}
	s.setConsentedDigest(c.Digest)
	return nil
}
