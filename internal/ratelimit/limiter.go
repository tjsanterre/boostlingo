package ratelimit

import (
	"math"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

// spec names one bucket and its limit.
type spec struct {
	key string
	lim Limit
}

type Limiter struct {
	mu      sync.Mutex
	now     func() time.Time
	buckets map[string]*bucket // shortcut: idle buckets are never evicted, memory grows with distinct anonymous IPs; add TTL eviction before real use
}

func NewLimiter(now func() time.Time) *Limiter {
	return &Limiter{now: now, buckets: map[string]*bucket{}}
}

// take refills the bucket and reports its tokens.
func (l *Limiter) take(s spec, now time.Time) *bucket {
	b, ok := l.buckets[s.key]
	if !ok {
		b = &bucket{tokens: float64(*s.lim.Burst), last: now}
		l.buckets[s.key] = b
	}
	rate := *s.lim.RatePerMin / 60
	b.tokens = math.Min(float64(*s.lim.Burst), b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	return b
}

func wait(b *bucket, s spec) int {
	secs := math.Ceil((1 - b.tokens) / (*s.lim.RatePerMin / 60))
	return int(math.Max(1, secs))
}

// Allow consumes one token from each bucket only if both have one; ep may be nil.
// On rejection it returns the scope ("endpoint" or "org") with the longer wait.
func (l *Limiter) Allow(org spec, ep *spec) (ok bool, scope string, retryAfter int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	ob := l.take(org, now)
	var eb *bucket
	if ep != nil {
		eb = l.take(*ep, now)
	}
	orgEmpty, epEmpty := ob.tokens < 1, eb != nil && eb.tokens < 1
	if !orgEmpty && !epEmpty {
		ob.tokens--
		if eb != nil {
			eb.tokens--
		}
		return true, "", 0
	}
	ow, ew := 0, 0
	if orgEmpty {
		ow = wait(ob, org)
	}
	if epEmpty {
		ew = wait(eb, *ep)
	}
	if ew >= ow {
		return false, "endpoint", ew
	}
	return false, "org", ow
}
