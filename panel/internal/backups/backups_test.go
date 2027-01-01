package backups

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const name = "chicago-20261231T112000Z.tar.gz.age"

var hash = strings.Repeat("ab", 32)

func bucket(t *testing.T, status int) (*Bucket, *[]string) {
	asked := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return &Bucket{Store: config.BackupStore{Endpoint: srv.URL, Bucket: "backups", KeyID: "AKID", Key: "very secret"}, HTTP: srv.Client(), Now: time.Now}, asked
}

func TestTicket(t *testing.T) {
	b, asked := bucket(t, http.StatusNotFound)
	ticket, err := b.Ticket(t.Context(), "chicago", wire.BackupFile{Name: name, Size: 3100000, SHA256: strings.ToUpper(hash)})
	if err != nil {
		t.Fatal(err)
	}
	if len(*asked) != 1 || (*asked)[0] != "HEAD /backups/servers/chicago/"+name {
		t.Errorf("asked %v", *asked)
	}
	u, err := url.Parse(ticket.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("X-Amz-Expires") != "3600" || q.Get("X-Amz-SignedHeaders") != "content-length;host;if-none-match;x-amz-meta-sha256" || ticket.Headers["x-amz-meta-sha256"] != hash || ticket.Headers["If-None-Match"] != "*" {
		t.Errorf("the ticket allows too much, or the agent does not learn what to send: %v %v", q, ticket.Headers)
	}
	if strings.Contains(ticket.URL, "secret") {
		t.Error("the key is in the address")
	}
}

// Catches: an agent that gets an address for another server's folder, or for a file that exists.
func TestTicketRefuses(t *testing.T) {
	b, asked := bucket(t, http.StatusNotFound)
	for _, bad := range []string{"frankfurt-20261231T112000Z.tar.gz.age", "chicago-x-20261231T112000Z.tar.gz.age", "../chicago-20261231T112000Z.tar.gz.age",
		"chicago-20261231T112000Z.tar.gz.age/../x", "chicago-20261399T112000Z.tar.gz.age", "chicago-20261231T112000Z.tar.gz", ""} {
		if _, err := b.Ticket(t.Context(), "chicago", wire.BackupFile{Name: bad, Size: 1, SHA256: hash}); err == nil {
			t.Errorf("the name %q was taken", bad)
		}
	}
	for _, size := range []int64{0, -1, maxSize + 1} {
		if _, err := b.Ticket(t.Context(), "chicago", wire.BackupFile{Name: name, Size: size, SHA256: hash}); err == nil {
			t.Errorf("the size %d was taken", size)
		}
	}
	for _, sum := range []string{"", "x", hash + "a", hash[2:] + "\n\n"} {
		if _, err := b.Ticket(t.Context(), "chicago", wire.BackupFile{Name: name, Size: 1, SHA256: sum}); err == nil {
			t.Errorf("the hash %q was taken", sum)
		}
	}
	if len(*asked) != 0 {
		t.Error("the store was asked for names that are not valid")
	}
	for _, status := range []int{http.StatusOK, http.StatusForbidden, http.StatusInternalServerError} {
		b, _ := bucket(t, status)
		if _, err := b.Ticket(t.Context(), "chicago", wire.BackupFile{Name: name, Size: 1, SHA256: hash}); err == nil {
			t.Errorf("a ticket although the store answered %d", status)
		}
	}
	if _, err := (&Bucket{}).Ticket(t.Context(), "chicago", wire.BackupFile{Name: name, Size: 1, SHA256: hash}); err == nil {
		t.Error("a ticket without a store")
	}
}

// The example of the AWS documentation ("Authenticating Requests: Using Query Parameters") cannot be used as it is, since it
// has another region. This vector was made with the same steps by an independent program (Python's hmac), see below.
//
//	k = "AWS4"+key → day → "auto" → "s3" → "aws4_request"
func TestSignature(t *testing.T) {
	b := &Bucket{Store: config.BackupStore{Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "backups", KeyID: "AKIDEXAMPLE", Key: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"},
		Now: func() time.Time { return time.Date(2026, 12, 31, 11, 20, 0, 0, time.UTC) }}
	got := b.sign(http.MethodPut, "servers/chicago/"+name, map[string]string{"If-None-Match": "*", "Content-Length": "3100000"}, time.Hour)
	if _, sig, _ := strings.Cut(got, "X-Amz-Signature="); sig != wantSignature {
		t.Errorf("signature %s", sig)
	}
}

const wantSignature = "ca1d1b5c1ffbdc98ee2826373705aa4d6b16bf5113139c06b21df775c6189921"
