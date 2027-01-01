// Package limit counts requests by address, so that one client cannot keep the panel busy.
package limit

import (
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// maxAddresses keeps the memory small when many addresses come at once.
const maxAddresses = 20000

// Limiter allows each address a number of requests a minute.
type Limiter struct {
	PerMinute int

	mu    sync.Mutex
	until time.Time
	count map[netip.Prefix]int
}

// Allow counts a request and reports whether it may go on.
func (l *Limiter) Allow(addr netip.Addr) bool {
	bits := 32
	if addr = addr.Unmap(); addr.Is6() {
		bits = 64 // one home or machine commonly has a whole /64
	}
	key, _ := addr.Prefix(bits)
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now(); now.After(l.until) {
		l.until, l.count = now.Add(time.Minute), map[netip.Prefix]int{}
	}
	if _, known := l.count[key]; !known && len(l.count) >= maxAddresses {
		return false
	}
	l.count[key]++
	return l.count[key] <= l.PerMinute
}

// Client gives the client's address: from the proxy's header when there is one, else from the connection.
func Client(r *http.Request, header string) netip.Addr {
	if header != "" {
		if a, err := netip.ParseAddr(r.Header.Get(header)); err == nil {
			return a
		}
	}
	a, _ := netip.ParseAddrPort(r.RemoteAddr)
	return a.Addr()
}
