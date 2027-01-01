package images

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func digestOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(h[:])
}

func TestRegistry(t *testing.T) {
	config := `{"config":{"Labels":{"gg.aethyrwatch.release":"the label"}}}`
	manifest := fmt.Sprintf(`{"config":{"digest":%q,"size":10},"layers":[{"size":100},{"size":200}]}`, digestOf(config))
	served := map[string]string{"/manifests/" + digestOf(manifest): manifest, "/blobs/" + digestOf(config): config}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("scope") != "repository:owner/image:pull" || r.Header.Get("Authorization") != "" {
				t.Error("the token request is not anonymous, or not for this image")
			}
			fmt.Fprint(w, `{"token":"anonymous"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer anonymous" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/v2/owner/image")
		if path == "/manifests/current" && r.Method == http.MethodHead {
			w.Header().Set("Docker-Content-Digest", digestOf(manifest))
			return
		}
		body, ok := served[path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	reg := &Registry{HTTP: srv.Client(), base: srv.URL, name: "owner/image"}
	digest, err := reg.Current(t.Context())
	if err != nil || digest != digestOf(manifest) {
		t.Fatal(digest, err)
	}
	size, label, err := reg.Read(t.Context(), digest)
	if err != nil || size != 310 || label != "the label" {
		t.Fatal(size, label, err)
	}
	// Catches: a registry, or whoever sits between, that answers a digest with something else.
	served["/blobs/"+digestOf(config)] = `{"config":{"Labels":{"gg.aethyrwatch.release":"forged"}}}`
	if _, _, err := reg.Read(t.Context(), digest); err == nil {
		t.Error("content that does not fit its digest was taken")
	}
	if _, _, err := reg.Read(t.Context(), "sha256:../../x"); err == nil {
		t.Error("something that is no digest was asked for")
	}
	for _, bad := range []string{"", "ghcr.io", "ghcr.io/a@sha256:x", "ghcr.io/a:tag"} {
		if _, err := NewRegistry(bad, "", ""); err == nil {
			t.Errorf("the repository %q was taken", bad)
		}
	}
}

// Catches: an image that is not public and is not found or not explained, and a credential that goes anywhere but to the token address.
func TestPrivateImage(t *testing.T) {
	config := `{"config":{"Labels":{"gg.aethyrwatch.release":"the label"}}}`
	manifest := fmt.Sprintf(`{"config":{"digest":%q,"size":10}}`, digestOf(config))
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the store of the files got an authorization")
		}
		fmt.Fprint(w, config)
	}))
	defer storage.Close()
	elsewhere := ""
	published := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, basic := r.BasicAuth()
		if basic != (r.URL.Path == "/token") && password != "" {
			t.Error("the credential went to", r.URL.Path)
		}
		switch {
		case r.URL.Path == "/token" && elsewhere != "":
			http.Redirect(w, r, elsewhere, http.StatusTemporaryRedirect)
		case r.URL.Path == "/token" && (user != "reader" || password != "secret-pat"):
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/token":
			fmt.Fprint(w, `{"token":"pull"}`)
		case r.Header.Get("Authorization") != "Bearer pull":
			w.WriteHeader(http.StatusUnauthorized)
		case !published:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead:
			w.Header().Set("Docker-Content-Digest", digestOf(manifest))
		case strings.Contains(r.URL.Path, "/manifests/"):
			fmt.Fprint(w, manifest)
		default:
			http.Redirect(w, r, storage.URL+"/file?signature=x", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	registry := func(user, token string) *Registry {
		r, err := NewRegistry("ghcr.io/owner/image", user, token)
		if err != nil {
			t.Fatal(err)
		}
		r.base = srv.URL
		return r
	}
	good := registry("reader", "secret-pat")
	digest, err := good.Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, label, err := good.Read(t.Context(), digest); err != nil || label != "the label" {
		t.Error(label, err)
	}
	says := func(r *Registry, want string) {
		t.Helper()
		_, err := r.Current(t.Context())
		if p, ok := errors.AsType[Problem](err); !ok || !strings.Contains(string(p), want) || strings.Contains(string(p), "secret-pat") {
			t.Errorf("the problem is %v, without %q", err, want)
		}
	}
	says(registry("", ""), "the panel has no credential for it")
	says(registry("reader", "expired"), "refuses the panel’s credential")
	published = false
	says(good, "shows no image owner/image with the tag current")
	published = true

	// A redirect of the token address is not followed, to this host or another.
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the credential's request was followed elsewhere") }))
	defer trap.Close()
	elsewhere = trap.URL
	if _, err := good.Current(t.Context()); err == nil || strings.Contains(err.Error(), "secret-pat") {
		t.Error("a redirected token request went well, or shows the credential:", err)
	}
	if _, err := NewRegistry("registry.example/owner/image", "reader", "secret-pat"); err == nil || strings.Contains(err.Error(), "secret-pat") {
		t.Error("the credential would go to another registry:", err)
	}
	if _, err := NewRegistry("registry.example/owner/image", "", ""); err != nil {
		t.Error("another registry without a credential:", err)
	}
}

// Catches: Go's own rule, which keeps the authorization for a host below the registry's.
func TestRedirect(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://ghcr.io/v2/x", nil)
	for to, keeps := range map[string]bool{"https://ghcr.io/other": true, "https://files.ghcr.io/x": false, "https://evil.example/x": false} {
		next, _ := http.NewRequest(http.MethodGet, to, nil)
		first.Header.Set("Authorization", "Bearer pull")
		next.Header.Set("Authorization", "Bearer pull")
		if err := redirect(next, []*http.Request{first}); err != nil || (next.Header.Get("Authorization") != "") != keeps {
			t.Errorf("%s: %v, %q", to, err, next.Header.Get("Authorization"))
		}
	}
	plain, _ := http.NewRequest(http.MethodGet, "http://ghcr.io/x", nil)
	if err := redirect(plain, []*http.Request{first}); err == nil {
		t.Error("a redirect to http was followed")
	}
}

func TestOlder(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"v1.0.8", "v1.0.10", true}, {"v1.0.10", "v1.0.8", false}, {"v1.0.8", "v1.0.8", false}, {"v0.9.9", "v1.0.0", true}, {"", "v1.0.0", false}, {"v1.0", "v1.0.1", false}} {
		if older(tc.a, tc.b) != tc.want {
			t.Errorf("%q, %q", tc.a, tc.b)
		}
	}
}

// Catches: a server that names made-up images, and so keeps another one's from being read or the registry busy.
func TestMadeUpImages(t *testing.T) {
	w := NewWatcher(nil, nil, slog.New(slog.DiscardHandler), func() {})
	made := func(i int) string { return fmt.Sprintf("sha256:%064x", i) }
	w.Get("honest", made(0))
	for i := range 1000 {
		w.Get("hostile", made(i+1))
	}
	w.Get("hostile", "sha256:../../x")
	if list := w.wanted["hostile"]; len(list) != mostWanted || list[mostWanted-1] != made(1000) {
		t.Error(list)
	}
	if !slices.Equal(w.wanted["honest"], []string{made(0)}) {
		t.Error("the honest server's image was pushed out")
	}
}
