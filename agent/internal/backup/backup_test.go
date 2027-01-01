package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func store(t *testing.T) (*Store, *age.X25519Identity) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := &Store{Server: "chicago", Config: filepath.Join(dir, "config"), Dir: filepath.Join(dir, "backups"),
		Rollback: filepath.Join(dir, "rollback.tar"), Recipient: id.Recipient().String(), UploadHost: "store.example", HTTP: http.DefaultClient}
	put(t, s.Config, "local/passwords.json", "verifier-of-alpha")
	put(t, s.Config, "profiles/alpha.json", "profile-of-alpha")
	put(t, s.Config, "local/client_profile.json", "game data")
	put(t, s.Config, "local/admin.json", "token")
	put(t, s.Config, "local/cache/graphs.json.gz", "game data")
	put(t, s.Config, "logs/openwatch.log", "log")
	put(t, dir, "outside", "a file of root's")
	if err := os.Symlink("../../outside", filepath.Join(s.Config, "local", "link")); err != nil {
		t.Fatal(err)
	}
	return s, id
}

func TestBackupIsEncryptedAndHoldsTheAccounts(t *testing.T) {
	s, id := store(t)
	f, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(s.Dir, f.Name))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("alpha")) || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1")) {
		t.Fatal("the backup is not encrypted")
	}
	opened, err := age.Decrypt(bytes.NewReader(raw), id)
	if err != nil {
		t.Fatal(err)
	}
	zip, err := gzip.NewReader(opened)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(zip); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		if h.Typeflag == tar.TypeReg {
			got[h.Name] = string(data)
		}
	}
	if len(got) != 2 || got["local/passwords.json"] != "verifier-of-alpha" || got["profiles/alpha.json"] != "profile-of-alpha" {
		t.Errorf("the backup holds %v", got)
	}
}

func TestPostQuantumKey(t *testing.T) {
	s, _ := store(t)
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	s.Recipient = id.Recipient().String()
	f, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir, f.Name))
	if _, err := age.Decrypt(bytes.NewReader(raw), id); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "age1xyz", id.String(), s.Recipient + "\n" + s.Recipient} {
		if _, err := ParseRecipient(bad); err == nil {
			t.Error("a bad key was taken")
		}
	}
}

func TestEmptyStateIsRefused(t *testing.T) {
	s, _ := store(t)
	s.Config = t.TempDir()
	if _, err := s.Create(); err == nil {
		t.Error("a backup of an empty folder passed for one")
	}
}

type ticket Ticket

func (k ticket) Ticket(context.Context, File) (Ticket, error) { return Ticket(k), nil }

func TestUpload(t *testing.T) {
	s, _ := store(t)
	var body []byte
	status := http.StatusForbidden
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := srv.Client()
	tr := client.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		if dial != nil {
			return dial(ctx, network, base.Host)
		}
		return new(net.Dialer).DialContext(ctx, network, base.Host)
	}
	s.HTTP = &http.Client{Transport: tr}
	f, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://a.store.example/x", "https://store.example.evil.test/x", "https://evilstore.example/x", "https://u:p@a.store.example/"} {
		if s.Upload(t.Context(), f, ticket{URL: bad}) == nil {
			t.Errorf("uploaded to %s", bad)
		}
	}
	good := ticket{URL: "https://a.store.example/x?X-Amz-Signature=secret"}
	if err := s.Upload(t.Context(), f, good); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a refused upload gave %v", err)
	}
	if _, pending := s.Pending(); !pending {
		t.Error("a refused upload is not pending")
	}
	status = http.StatusOK
	if err := s.Upload(t.Context(), f, good); err != nil {
		t.Fatal(err)
	}
	if int64(len(body)) != f.Size {
		t.Errorf("%d bytes arrived of %d", len(body), f.Size)
	}
	if _, pending := s.Pending(); pending {
		t.Error("still pending")
	}
	if made, stored := s.Newest(); made.Size != f.Size || !made.Created.Equal(stored) {
		t.Errorf("made %v, stored %v", made, stored)
	}
}

// The agent died after R2 had taken the backup and before it noted that. The panel then has no address, but the file's hash.
func TestStoredAlready(t *testing.T) {
	s, _ := store(t)
	s.HTTP = nil // nothing may be sent
	if _, err := s.Create(); err != nil {
		t.Fatal(err)
	}
	f, pending := s.Pending() // as at the next start
	if !pending {
		t.Fatal("not pending")
	}
	if err := s.Upload(t.Context(), f, ticket{Stored: strings.Repeat("0", 64)}); err == nil {
		t.Error("another file of that name passed for this backup")
	}
	if _, stored := s.Newest(); !stored.IsZero() {
		t.Error("noted as stored, though the bucket has another file")
	}
	if err := s.Upload(t.Context(), f, ticket{Stored: f.SHA256}); err != nil {
		t.Fatal(err)
	}
	if _, stored := s.Newest(); !stored.Equal(f.Created) {
		t.Errorf("stored %v, want %v", stored, f.Created)
	}
	if _, pending := s.Pending(); pending {
		t.Error("still pending")
	}
}

func TestBackupsInOneSecond(t *testing.T) {
	s, _ := store(t)
	kept := map[string]string{}
	for range 4 {
		f, err := s.Create()
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := kept[f.Name]; twice {
			t.Fatalf("two backups are named %s", f.Name)
		}
		kept[f.Name] = f.SHA256
	}
	for name, want := range kept {
		raw, err := os.ReadFile(filepath.Join(s.Dir, name))
		if sum := sha256.Sum256(raw); err != nil || hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s was changed: %v", name, err)
		}
	}
	now := time.Now()
	first := s.unused(now)
	put(t, s.Dir, first.Name, "taken")
	if next := s.unused(now); next.Name == first.Name || next.Created.Sub(first.Created) != time.Second {
		t.Errorf("after %s comes %s", first.Name, next.Name)
	}
}

func TestSnapshotAndRestore(t *testing.T) {
	s, _ := store(t)
	if err := s.Snapshot(); err != nil {
		t.Fatal(err)
	}
	put(t, s.Config, "local/passwords.json", "changed by the new version")
	put(t, s.Config, "local/new.json", "made by the new version")
	for range 2 { // again, as after a crash
		if err := s.Restore(); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(s.Config, "local/passwords.json"))
	if string(raw) != "verifier-of-alpha" {
		t.Errorf("the accounts are %q", raw)
	}
	if _, err := os.Stat(filepath.Join(s.Config, "local/new.json")); err == nil {
		t.Error("the new version's file stayed")
	}
	if _, err := os.Stat(filepath.Join(s.Config, "local/client_profile.json")); err != nil {
		t.Error("a skipped file went")
	}
}

func TestPrune(t *testing.T) {
	s, _ := store(t)
	for i := range keepLocal + 3 {
		put(t, s.Dir, "chicago-"+time.Unix(int64(i)*86400, 0).UTC().Format(stamp)+suffix, "x")
	}
	if _, err := s.Create(); err != nil {
		t.Fatal(err)
	}
	if files, _ := s.list(); len(files) != keepLocal {
		t.Errorf("%d files stayed", len(files))
	}
}

// A file is streamed: the copy holds as much as it had at the start, however it grows, and little of it is in memory.
func TestLargeAndGrowingFiles(t *testing.T) {
	dir := t.TempDir()
	const size = 64 << 20
	path := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	grow, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer grow.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	count := &counter{each: func() { _, _ = grow.WriteString("one more line\n") }}
	if err := writeTar(dir, count, nil); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > size/8 {
		t.Errorf("%d MB were put in memory", used>>20)
	}
	if count.n < size || count.n > size+10240 {
		t.Errorf("the copy has %d bytes", count.n)
	}
}

// A server in other hands must not stop the backups and the updates with one file.
func TestTooLargeFileIsLeftOut(t *testing.T) {
	s, _ := store(t)
	var said strings.Builder
	s.Log = slog.New(slog.NewTextHandler(&said, nil))
	put(t, s.Config, "local/accounts.json", "before")
	put(t, s.Config, "local/large", "")
	large := filepath.Join(s.Config, "local/large")
	if err := os.Truncate(large, maxFile+1); err != nil { // sparse
		t.Fatal(err)
	}
	if _, err := s.Create(); err != nil {
		t.Error(err)
	}
	if err := s.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if strings.Count(said.String(), "file=local/large") != 2 {
		t.Errorf("it was not reported: %q", said.String())
	}
	put(t, s.Config, "local/accounts.json", "after")
	if err := s.Restore(); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(s.Config, "local/accounts.json")); string(raw) != "before" {
		t.Errorf("the accounts are %q", raw)
	}
	if info, err := os.Stat(large); err != nil || info.Size() != maxFile+1 {
		t.Error("a rollback deleted a file that its copy does not have")
	}
}

type counter struct {
	n    int
	each func()
}

func (c *counter) Write(p []byte) (int, error) { c.n += len(p); c.each(); return len(p), nil }
