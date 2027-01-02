// SPDX-FileCopyrightText: Copyright (C) 2026 OpenWatch Team
// SPDX-License-Identifier: LicenseRef-OpenWatch-Snapshot-1.0

package cleanpolicy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"openwatch/internal/casc"
	"openwatch/internal/fileutil"
)

const cacheVersion = 1

// CacheEntry records the last verified size, modification time (Unix nanoseconds), and lowercase SHA-256 digest of a file.
type CacheEntry struct {
	Size    int64  `json:"size"`
	MtimeNS int64  `json:"mtime_ns"`
	SHA256  string `json:"sha256"`
}

// Cache memoizes file SHA-256 digests keyed by slash-separated install-relative paths so unchanged large data archives
// do not need to be re-hashed on every launch. Entries are invalidated whenever a file's size or mtime changes.
type Cache struct {
	mu      sync.Mutex
	Version int                   `json:"version"`
	Entries map[string]CacheEntry `json:"entries"`
}

// VerifyError reports one or more differences found between an install directory and a clean-install policy.
type VerifyError struct {
	Diffs []string
}

func (e *VerifyError) Error() string {
	if len(e.Diffs) == 0 {
		return "cleanpolicy: verification failed"
	}
	return fmt.Sprintf("cleanpolicy: install does not match policy (%d differences): %s", len(e.Diffs), strings.Join(e.Diffs, "; "))
}

// PolicySHA256 returns the lowercase 64-hex SHA-256 digest of raw policy bytes.
func PolicySHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// LoadCache reads a persisted hash cache from path. If path does not exist, an empty non-nil Cache and nil error are returned.
func LoadCache(path string) (*Cache, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Cache{Version: cacheVersion, Entries: map[string]CacheEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Cache
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("cleanpolicy: cache %s: %w", path, err)
	}
	if c.Version != 0 && c.Version != cacheVersion {
		return &Cache{Version: cacheVersion, Entries: map[string]CacheEntry{}}, nil
	}
	c.Version = cacheVersion
	if c.Entries == nil {
		c.Entries = map[string]CacheEntry{}
	}
	return &c, nil
}

// Save writes the cache atomically to path with mode 0600, creating parent directories if needed.
func (c *Cache) Save(path string) error {
	if c == nil {
		return errors.New("cleanpolicy: nil cache")
	}
	c.mu.Lock()
	snap := struct {
		Version int                   `json:"version"`
		Entries map[string]CacheEntry `json:"entries"`
	}{
		Version: cacheVersion,
		Entries: make(map[string]CacheEntry, len(c.Entries)),
	}
	for k, v := range c.Entries {
		snap.Entries[k] = v
	}
	c.mu.Unlock()

	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return fileutil.WriteAtomic(path, raw, 0o600)
}

func (c *Cache) get(rel string) (CacheEntry, bool) {
	if c == nil {
		return CacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Entries == nil {
		return CacheEntry{}, false
	}
	e, ok := c.Entries[rel]
	return e, ok
}

func (c *Cache) set(rel string, entry CacheEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Entries == nil {
		c.Entries = map[string]CacheEntry{}
	}
	c.Version = cacheVersion
	c.Entries[rel] = entry
}

func (c *Cache) remove(rel string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.Entries, rel)
}

// hashFileHook is an optional test hook invoked whenever VerifyCached actually hashes a file from disk.
var hashFileHook func(rel string)

// VerifyProgress reports byte and file progress while hashing uncached files.
type VerifyProgress struct {
	DoneBytes  int64
	TotalBytes int64
	DoneFiles  int
	TotalFiles int
}

var progressReportInterval = 150 * time.Millisecond

// VerifyCached checks root against p using cache to skip re-hashing files whose size and modification time have not
// changed. Every required code file, data file, optional file, extra data check, and no_stray_executables rule is still
// verified. When cache is nil, VerifyCached falls back cleanly to hashing all files directly.
func VerifyCached(root string, p Policy, cache *Cache) error {
	return VerifyCachedProgress(context.Background(), root, p, cache, nil)
}

// VerifyCachedProgress checks root against p and calls onProgress while hashing uncached files.
// It stops early when ctx ends and skips onProgress when every file hits cache.
func VerifyCachedProgress(ctx context.Context, root string, p Policy, cache *Cache, onProgress func(VerifyProgress)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	diffs, err := verifyDiffsCached(ctx, root, p, cache, onProgress)
	if err != nil {
		return err
	}
	if len(diffs) > 0 {
		return &VerifyError{Diffs: diffs}
	}
	return nil
}

func verifyDiffsCached(ctx context.Context, root string, p Policy, cache *Cache, onProgress func(VerifyProgress)) ([]string, error) {
	var diffs []string
	if p.Build != "" {
		build, err := casc.BuildVersion(root)
		if err != nil {
			build = "unknown"
		}
		if build != p.Build {
			diffs = append(diffs, fmt.Sprintf("build %s, the policy plays %s", build, p.Build))
		}
	}
	named := map[string]bool{}
	var rels []string
	var want []File
	for _, f := range p.code() {
		named[strings.ToLower(f.Path)] = true
		rels, want = append(rels, f.Path), append(want, f)
	}
	nCode := len(rels)
	byHash := p.Data == DataHash
	var sizeOnly []DataFile
	if p.Data == DataHash || p.Data == DataIndex {
		for _, f := range p.DataFiles {
			named[strings.ToLower(f.Path)] = true
			if byHash {
				rels, want = append(rels, f.Path), append(want, File(f))
			} else {
				sizeOnly = append(sizeOnly, f)
			}
		}
	}
	optional := map[string][]File{}
	var optRels []string
	for _, f := range p.Optional {
		key := strings.ToLower(f.Path)
		if named[key] {
			continue
		}
		if _, ok := optional[key]; !ok {
			optRels = append(optRels, f.Path)
		}
		optional[key] = append(optional[key], f)
	}

	got, err := hashAllCached(ctx, root, append(append([]string{}, rels...), optRels...), cache, onProgress)
	if err != nil {
		return nil, err
	}
	for i, w := range want {
		g := got[i]
		switch {
		case g.Size < 0:
			diffs = append(diffs, "missing: "+w.Path)
		case g.Size != w.Size:
			diffs = append(diffs, fmt.Sprintf("changed: %s (%d bytes, should be %d)", w.Path, g.Size, w.Size))
		case (i < nCode || w.SHA256 != "") && !strings.EqualFold(g.SHA256, w.SHA256):
			diffs = append(diffs, "changed: "+w.Path)
		}
	}
	for _, g := range got[len(rels):] {
		if g.Size < 0 {
			continue // optional files may be absent
		}
		ok := false
		for _, o := range optional[strings.ToLower(g.Path)] {
			ok = ok || (o.Size == g.Size && strings.EqualFold(o.SHA256, g.SHA256))
		}
		if !ok {
			diffs = append(diffs, "changed: "+g.Path+" (an optional file, but not the game's copy)")
		}
	}
	for _, f := range sizeOnly {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(f.Path)))
		if errors.Is(err, fs.ErrNotExist) {
			diffs = append(diffs, "missing: "+f.Path)
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Size() != f.Size {
			diffs = append(diffs, fmt.Sprintf("changed: %s (%d bytes, should be %d)", f.Path, info.Size(), f.Size))
		}
	}
	if p.Data == DataHash || p.Data == DataIndex {
		listed := map[string]bool{}
		for _, f := range p.DataFiles {
			listed[strings.ToLower(f.Path)] = true
		}
		entries, err := os.ReadDir(filepath.Join(root, "data", "casc", "data"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			rel := "data/casc/data/" + e.Name()
			if e.Type().IsRegular() && IsDataFile(e.Name()) && !listed[strings.ToLower(rel)] {
				diffs = append(diffs, "not part of the game (extra data file): "+rel)
			}
		}
	}
	if p.NoStrayExecutables {
		err := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(root, full)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			key := strings.ToLower(rel)
			if !IsExecutable(rel) || named[key] || optional[key] != nil || Allowed(p.AllowExtra, rel) {
				return nil
			}
			diffs = append(diffs, "stray executable, not part of the game: "+rel)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(diffs)
	return diffs, nil
}

type pendingHash struct {
	idx  int
	rel  string
	size int64
}

func hashAllCached(ctx context.Context, root string, rels []string, cache *Cache, onProgress func(VerifyProgress)) ([]File, error) {
	if len(rels) == 0 {
		return nil, nil
	}
	out := make([]File, len(rels))
	errs := make([]error, len(rels))
	var pending []pendingHash
	var totalBytes int64
	for i, rel := range rels {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if errors.Is(err, fs.ErrNotExist) {
			cache.remove(rel)
			out[i] = File{Path: rel, Size: -1}
			continue
		}
		if err != nil {
			out[i] = File{Path: rel}
			errs[i] = err
			continue
		}
		if !info.Mode().IsRegular() {
			out[i] = File{Path: rel}
			errs[i] = fmt.Errorf("cleanpolicy: %s is not a regular file", rel)
			continue
		}
		size := max(info.Size(), int64(0))
		mtime := info.ModTime().UnixNano()
		if cached, ok := cache.get(rel); ok && cached.Size == size && cached.MtimeNS == mtime && validSHA(cached.SHA256) {
			out[i] = File{Path: rel, Size: cached.Size, SHA256: cached.SHA256}
			continue
		}
		pending = append(pending, pendingHash{idx: i, rel: rel, size: size})
		totalBytes += size
	}
	if err := errors.Join(errs...); err != nil {
		return out, err
	}
	if len(pending) == 0 {
		return out, nil
	}

	totalFiles := len(pending)
	var doneBytes atomic.Int64
	var doneFiles atomic.Int32
	var lastReportNS atomic.Int64
	var reportMu sync.Mutex
	emit := func(force bool) {
		if onProgress == nil {
			return
		}
		nowNS := time.Now().UnixNano()
		if !force {
			if last := lastReportNS.Load(); last != 0 && nowNS-last < int64(progressReportInterval) {
				return
			}
		}
		reportMu.Lock()
		defer reportMu.Unlock()
		if !force {
			if last := lastReportNS.Load(); last != 0 && nowNS-last < int64(progressReportInterval) {
				return
			}
		}
		lastReportNS.Store(nowNS)
		onProgress(VerifyProgress{
			DoneBytes:  min(doneBytes.Load(), totalBytes),
			TotalBytes: totalBytes,
			DoneFiles:  int(doneFiles.Load()),
			TotalFiles: totalFiles,
		})
	}
	emit(true)

	next := make(chan pendingHash)
	var wg sync.WaitGroup
	for range min(hashWorkers, len(pending)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, hashBufferSize)
			for job := range next {
				if err := ctx.Err(); err != nil {
					out[job.idx] = File{Path: job.rel}
					errs[job.idx] = err
					continue
				}
				var reported int64
				addBytes := func(n int64) {
					if n <= 0 || onProgress == nil {
						return
					}
					if rem := job.size - reported; rem > 0 {
						delta := min(n, rem)
						reported += delta
						doneBytes.Add(delta)
						emit(false)
					}
				}
				f, err := hashPendingCached(ctx, root, job, buf, cache, addBytes)
				if err == nil {
					if rem := job.size - reported; rem > 0 && onProgress != nil {
						reported += rem
						doneBytes.Add(rem)
					}
					doneFiles.Add(1)
					emit(false)
				}
				f.Path = job.rel
				out[job.idx], errs[job.idx] = f, err
			}
		}()
	}
	for _, job := range pending {
		if ctx.Err() != nil {
			break
		}
		next <- job
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := errors.Join(errs...); err != nil {
		return out, err
	}
	emit(true)
	return out, nil
}

func hashPendingCached(ctx context.Context, root string, job pendingHash, buf []byte, cache *Cache, onBytes func(int64)) (File, error) {
	full := filepath.Join(root, filepath.FromSlash(job.rel))
	if hook := hashFileHook; hook != nil {
		hook(job.rel)
	}
	f, err := os.Open(full)
	if errors.Is(err, fs.ErrNotExist) {
		cache.remove(job.rel)
		return File{Size: -1}, nil
	}
	if err != nil {
		return File{}, err
	}
	before, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return File{}, statErr
	}
	if !before.Mode().IsRegular() {
		_ = f.Close()
		return File{}, fmt.Errorf("cleanpolicy: %s is not a regular file", job.rel)
	}
	got, err := hashOpenFile(ctx, f, buf, onBytes)
	_ = f.Close()
	if err != nil {
		return File{}, err
	}
	if cache != nil {
		// Re-stat the path after reading so a concurrent edit or rename cannot enter the cache.
		if after, afterErr := os.Stat(full); afterErr == nil &&
			after.Size() == before.Size() && after.Size() == got.Size &&
			after.ModTime().Equal(before.ModTime()) && os.SameFile(before, after) {
			cache.set(job.rel, CacheEntry{Size: got.Size, MtimeNS: before.ModTime().UnixNano(), SHA256: got.SHA256})
		}
	}
	return got, nil
}

func hashFileProgress(ctx context.Context, full string, buf []byte, onBytes func(int64)) (File, error) {
	f, err := os.Open(full)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	return hashOpenFile(ctx, f, buf, onBytes)
}

func hashOpenFile(ctx context.Context, f *os.File, buf []byte, onBytes func(int64)) (File, error) {
	h := sha256.New()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return File{}, err
		}
		nr, rerr := f.Read(buf)
		if nr > 0 {
			_, _ = h.Write(buf[:nr])
			total += int64(nr)
			if onBytes != nil {
				onBytes(int64(nr))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return File{}, rerr
		}
	}
	return File{Size: total, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
