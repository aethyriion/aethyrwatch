// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"openwatch/internal/deviceid"
	"openwatch/internal/logx"
	"openwatch/internal/selfupdate"
)

// localDeviceBucketCollector optionally overrides local hardware bucket hash computation in tests.
// When nil, checkLocalBanList uses defaultLocalDeviceBuckets strictly in RAM (zero upload).
var localDeviceBucketCollector func(salt string) (map[int]string, error)

// defaultLocalDeviceBuckets collects anonymized hardware signals from this PC and derives
// salted ban-feed fingerprints strictly in RAM (matching signon.BanFeed / deviceid.ComputeBanFingerprint).
func defaultLocalDeviceBuckets(stateDir, salt string) (map[int]string, error) {
	signals := deviceid.Collect(stateDir)
	if len(signals) == 0 {
		return nil, nil
	}
	key := []byte(salt)
	trimmed := strings.TrimSpace(salt)
	if len(trimmed) == 64 {
		if raw, err := hex.DecodeString(trimmed); err == nil && len(raw) == 32 {
			key = raw
		}
	}
	tokens := deviceid.ComputeLocalTokens(key, signals)
	if len(tokens) == 0 {
		return nil, nil
	}
	out := make(map[int]string, len(tokens))
	for b, tok := range tokens {
		if fp := deviceid.ComputeBanFingerprint(tok); fp != "" {
			out[b] = fp
		}
	}
	return out, nil
}

// localBanListOptions configures checkLocalBanList. Zero fields default to the built-in selfupdate feed settings
// and localDeviceBucketCollector hook.
type localBanListOptions struct {
	FeedURL    string
	BanListURL string
	PublicKey  ed25519.PublicKey
	StateDir   string
	Client     *http.Client
	Now        func() time.Time
	Collect    func(salt string) (map[int]string, error)
}

const localBanListFetchTimeout = 2500 * time.Millisecond

// checkLocalBanList fetches (or loads from signature-verified synced-banlist.json) the signed feed ban list and
// checks locally computed hardware bucket hashes strictly in RAM with zero bytes uploaded.
// When the feed is unconfigured, no bucket collector is wired, or the optional ban list is unavailable with no
// cached copy, it returns (false, "", nil) so legitimate launches are never blocked.
func checkLocalBanList(ctx context.Context, opts localBanListOptions, log logx.Logger) (blocked bool, reason string, err error) {
	collect := opts.Collect
	if collect == nil {
		collect = localDeviceBucketCollector
	}
	if collect == nil {
		collect = func(salt string) (map[int]string, error) {
			return defaultLocalDeviceBuckets(opts.StateDir, salt)
		}
	}

	pubKey := opts.PublicKey
	if len(pubKey) == 0 && selfupdate.Key != "" {
		parsed, kErr := selfupdate.ParsePublicKey(selfupdate.Key)
		if kErr != nil {
			if log != nil {
				log.Warnf("[banlist] Ignoring local ban list check: %v", kErr)
			}
			return false, "", nil
		}
		pubKey = parsed
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return false, "", nil
	}

	feedURL := opts.FeedURL
	banListURL := opts.BanListURL
	if feedURL == "" {
		var effectiveBanURL string
		if len(opts.PublicKey) == ed25519.PublicKeySize {
			feedURL, effectiveBanURL = selfupdate.EffectiveFeedWithKey(opts.StateDir, selfupdate.URL, pubKey)
		} else {
			feedURL, effectiveBanURL = selfupdate.EffectiveFeed(opts.StateDir, selfupdate.URL)
		}
		if banListURL == "" {
			banListURL = effectiveBanURL
		}
	} else if banListURL == "" {
		var effectiveBanURL string
		feedURL, effectiveBanURL = selfupdate.EffectiveFeedWithKey(opts.StateDir, feedURL, pubKey)
		banListURL = effectiveBanURL
	}
	if feedURL == "" {
		return false, "", nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, localBanListFetchTimeout)
	defer cancel()
	list, fetchErr := selfupdate.FetchBanListFreshOrCached(fetchCtx, opts.Client, feedURL, pubKey, banListURL, opts.StateDir, selfupdate.DefaultBanListCacheTTL)
	if fetchErr != nil || list == nil {
		return false, "", nil
	}

	hashes, cErr := collect(list.Salt)
	if cErr != nil {
		if log != nil {
			log.Warnf("[banlist] Could not collect local hardware buckets: %v", cErr)
		}
		return false, "", cErr
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now()
	}
	blocked, reason = selfupdate.CheckLocalBuckets(list, hashes, now)
	return blocked, reason, nil
}
