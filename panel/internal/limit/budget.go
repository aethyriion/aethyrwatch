package limit

import (
	"sync"
	"time"
)

// Rate allows Most at once, and one more after each Every.
type Rate struct {
	Most  float64
	Every time.Duration
}

// Budget counts what one sender used of a rate. The zero value is unused.
type Budget struct {
	mu   sync.Mutex
	used float64
	at   time.Time
}

// Take uses n, and returns 0. When there is not enough left it uses nothing, and returns how long until there is. n must not be
// more than the rate's Most.
func (b *Budget) Take(n float64, r Rate) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.used, b.at = max(0, b.used-float64(now.Sub(b.at))/float64(r.Every)), now
	if over := b.used + n - r.Most; over > 0 {
		return time.Duration(over*float64(r.Every)) + 1
	}
	b.used += n
	return 0
}

// Give gives back n that was taken for nothing.
func (b *Budget) Give(n float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used = max(0, b.used-n)
}
