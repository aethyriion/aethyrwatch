package backups

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

// Catches: a signature or a header that a real S3 store sees in another way than our stand-ins.
func TestRealStore(t *testing.T) {
	endpoint := os.Getenv("TEST_S3_URL")
	if endpoint == "" {
		t.Skip("test.sh starts the S3 store")
	}
	b := &Bucket{Store: config.BackupStore{Endpoint: endpoint, Bucket: "backups", KeyID: "test", Key: "test-secret"}, HTTP: http.DefaultClient, Now: time.Now}
	send := func(method, url string, body []byte, headers map[string]string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, raw
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		code, raw := send(http.MethodPut, b.sign(http.MethodPut, "", nil, time.Minute), nil, nil) // makes the bucket
		if code == 200 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the store makes no bucket: %d %s", code, raw)
		}
	}
	file := func(name, text string) (wire.BackupFile, []byte) {
		sum := sha256.Sum256([]byte(text))
		return wire.BackupFile{Name: name, Size: int64(len(text)), SHA256: hex.EncodeToString(sum[:])}, []byte(text)
	}
	content := func(name string) string {
		_, raw := send(http.MethodGet, b.sign(http.MethodGet, "servers/chicago/"+name, nil, time.Minute), nil, nil)
		return string(raw)
	}

	first, body := file(name, "the first backup")
	ticket, err := b.Ticket(t.Context(), "chicago", first)
	if err != nil {
		t.Fatal(err)
	}
	// What the ticket does not allow: another hash, no hash, another size, and leaving out the guard against replacing.
	for what, change := range map[string]func(map[string]string) []byte{
		"another hash":    func(h map[string]string) []byte { h[hashHeader] = hash; return body },
		"no hash":         func(h map[string]string) []byte { delete(h, hashHeader); return body },
		"another size":    func(map[string]string) []byte { return append(bytes.Clone(body), 'x') },
		"no guard at all": func(h map[string]string) []byte { delete(h, "If-None-Match"); return body },
	} {
		h := map[string]string{"If-None-Match": ticket.Headers["If-None-Match"], hashHeader: ticket.Headers[hashHeader]}
		if code, _ := send(http.MethodPut, ticket.URL, change(h), h); code != http.StatusForbidden {
			t.Errorf("an upload with %s: %d", what, code)
		}
	}
	if code, raw := send(http.MethodPut, ticket.URL, body, ticket.Headers); code != 200 {
		t.Fatalf("the upload: %d %s", code, raw)
	}

	// The same address again, and a second file under the name: the store itself refuses to replace it.
	if code, _ := send(http.MethodPut, ticket.URL, body, ticket.Headers); code != http.StatusPreconditionFailed {
		t.Error("the same ticket twice:", code)
	}
	// The agent died before it noted the upload, and asks again: the hash is its own file's.
	again, err := b.Ticket(t.Context(), "chicago", first)
	if !errors.Is(err, ErrStored) || again.Stored != first.SHA256 || again.URL != "" {
		t.Errorf("a retry: %+v, %v", again, err)
	}
	// Another file of that name: the hash tells that it is not the agent's.
	other, _ := file(name, "another backup..")
	again, err = b.Ticket(t.Context(), "chicago", other)
	if !errors.Is(err, ErrStored) || again.Stored != first.SHA256 || again.Stored == other.SHA256 || again.URL != "" {
		t.Errorf("another file of the same name: %+v, %v", again, err)
	}
	// A file from before the hash was kept: nothing is claimed about it.
	const old = "chicago-20261230T112000Z.tar.gz.age"
	if code, raw := send(http.MethodPut, b.sign(http.MethodPut, "servers/chicago/"+old, nil, time.Minute), body, nil); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	before, _ := file(old, "the first backup")
	again, err = b.Ticket(t.Context(), "chicago", before)
	if !errors.Is(err, ErrStored) || again.Stored != "" || again.URL != "" {
		t.Errorf("a file without a hash: %+v, %v", again, err)
	}
	for _, n := range []string{name, old} {
		if got := content(n); got != "the first backup" {
			t.Errorf("%s holds %q now", n, got)
		}
	}
}
