package images

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpstream(t *testing.T) {
	status, body := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("head") != "owner:import/openwatch" || q.Get("state") != "open" || r.Header.Get("Authorization") != "" {
			t.Errorf("it asked for %s", r.URL)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	u, err := NewUpstream("owner/name")
	if err != nil {
		t.Fatal(err)
	}
	u.url = srv.URL + "/?" + strings.SplitN(u.url, "?", 2)[1]
	for _, step := range []struct {
		status     int
		body, want string
		fails      bool
	}{
		{200, `[{"title":"chore(server): import OpenWatch v1.0.25"}]`, "v1.0.25", false},
		{403, `{"message":"rate limit"}`, "v1.0.25", true}, // what it knew stays
		{200, `[{"title":"something else"}]`, "", false},
		{200, `[{"title":"import OpenWatch v1.0.26"}]`, "v1.0.26", false},
		{200, `[]`, "", false},
	} {
		status, body = step.status, step.body
		if err := u.Look(t.Context()); (err != nil) != step.fails || u.Version() != step.want {
			t.Errorf("%s: %v, %q", step.body, err, u.Version())
		}
	}
	for _, bad := range []string{"name", "a/b/c", "a/b?x"} {
		if _, err := NewUpstream(bad); err == nil {
			t.Errorf("%q is taken", bad)
		}
	}
	if none, err := NewUpstream(""); err != nil || none.Version() != "" {
		t.Error("nothing set is not nothing known")
	}
}
