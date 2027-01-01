package limit

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestLimiter(t *testing.T) {
	l := &Limiter{PerMinute: 2}
	a := netip.MustParseAddr
	for i, want := range []bool{true, true, false} {
		if l.Allow(a("192.0.2.1")) != want {
			t.Errorf("request %d", i)
		}
	}
	if !l.Allow(a("192.0.2.2")) {
		t.Error("another address must not suffer")
	}
	// One /64 counts as one client, and an IPv4 address in IPv6 form as itself.
	l.Allow(a("2001:db8::1"))
	l.Allow(a("2001:db8::2"))
	if l.Allow(a("2001:db8::3")) || l.Allow(a("::ffff:192.0.2.1")) {
		t.Error("the limit can be walked around")
	}
	if !l.Allow(netip.Addr{}) {
		t.Error("an unknown address must be counted, not crash")
	}
}

func TestClient(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "198.51.100.1:5"
	r.Header.Set("CF-Connecting-IP", "192.0.2.9")
	if got := Client(r, "").String(); got != "198.51.100.1" {
		t.Error("a header was believed without a proxy:", got)
	}
	if got := Client(r, "CF-Connecting-IP").String(); got != "192.0.2.9" {
		t.Error(got)
	}
}
