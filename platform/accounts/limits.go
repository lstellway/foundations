package accounts

import (
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/lstellway/foundations/platform/errs"
)

// How many sign-in attempts are allowed: a burst, then one more every so
// often. Attempts on one email are limited however many addresses they
// come from; attempts from one address however many emails they try.
var (
	emailLimit  = limit{every: time.Minute, burst: 10}
	clientLimit = limit{every: 6 * time.Second, burst: 30}
)

type limit struct {
	every time.Duration
	burst int
}

// maxBuckets is how many buckets limiter keeps before it drops full ones.
const maxBuckets = 10_000

// limiter counts attempts per key, such as an email or an address. It
// lives in memory, so a restart forgives every attempt.
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*rate.Limiter
}

func newLimiter() *limiter {
	return &limiter{buckets: map[string]*rate.Limiter{}}
}

// allow counts an attempt against key under l, and fails if key has used
// up its attempts.
func (lim *limiter) allow(now time.Time, l limit, key string) error {
	lim.mu.Lock()
	defer lim.mu.Unlock()
	b := lim.buckets[key]
	if b == nil {
		if len(lim.buckets) >= maxBuckets {
			lim.prune(now)
		}
		b = rate.NewLimiter(rate.Every(l.every), l.burst)
		lim.buckets[key] = b
	}
	if !b.AllowN(now, 1) {
		return errs.New(errs.ResourceExhausted, "too many attempts; wait a minute and try again")
	}
	return nil
}

// prune drops the buckets that have refilled: a new one would be the same.
func (lim *limiter) prune(now time.Time) {
	for key, b := range lim.buckets {
		if b.TokensAt(now) >= float64(b.Burst()) {
			delete(lim.buckets, key)
		}
	}
}
