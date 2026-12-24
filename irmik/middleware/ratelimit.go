package middleware

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// RateLimitConfig configures an in-memory token-bucket limiter.
type RateLimitConfig struct {
	// RPS is tokens added per second (default: 50).
	RPS float64
	// Burst is the maximum bucket size (default: max(1, 2*RPS)).
	Burst float64
	// KeyFunc extracts the client key. The default is ClientIP (trusted-proxy
	// aware via Gin), with IPv6 addresses grouped by /64.
	KeyFunc func(*gin.Context) string
	// Skip when true, request is not limited.
	Skip func(*gin.Context) bool
}

// DefaultRateLimit is a global baseline suitable for public sites.
func DefaultRateLimit() RateLimitConfig {
	return RateLimitConfig{RPS: 50, Burst: 100}
}

// DefaultLoginRateLimit is a stricter bucket for auth endpoints.
func DefaultLoginRateLimit() RateLimitConfig {
	return RateLimitConfig{RPS: 5.0 / 60.0, Burst: 5} // ~5/min
}

// RateLimit returns Gin middleware that limits by client key (default: ClientIP).
func RateLimit(cfg RateLimitConfig) gin.HandlerFunc {
	if cfg.RPS <= 0 {
		cfg.RPS = 50
	}
	if cfg.Burst <= 0 {
		cfg.Burst = cfg.RPS * 2
		if cfg.Burst < 1 {
			cfg.Burst = 1
		}
	}
	keyFn := cfg.KeyFunc
	if keyFn == nil {
		keyFn = clientKey
	}

	lim := newTokenLimiter(cfg.RPS, cfg.Burst)
	return func(c *gin.Context) {
		if cfg.Skip != nil && cfg.Skip(c) {
			c.Next()
			return
		}
		if ok, wait := lim.Allow(keyFn(c)); !ok {
			writeTooManyRequests(c, wait)
			return
		}
		c.Next()
	}
}

// LoginRateLimit is RateLimit with DefaultLoginRateLimit unless opts override RPS/Burst.
func LoginRateLimit(opts ...RateLimitConfig) gin.HandlerFunc {
	cfg := DefaultLoginRateLimit()
	if len(opts) > 0 {
		o := opts[0]
		if o.RPS > 0 {
			cfg.RPS = o.RPS
		}
		if o.Burst > 0 {
			cfg.Burst = o.Burst
		}
		if o.KeyFunc != nil {
			cfg.KeyFunc = o.KeyFunc
		}
		if o.Skip != nil {
			cfg.Skip = o.Skip
		}
	}
	return RateLimit(cfg)
}

const (
	sweepInterval = time.Minute
	// maxBuckets bounds the limiter's memory at roughly 10 MB.
	maxBuckets = 100_000
)

type tokenLimiter struct {
	rps       float64
	burst     float64
	max       int
	mu        sync.Mutex
	m         map[string]*tokenBucket
	nextSweep time.Time
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

func newTokenLimiter(rps, burst float64) *tokenLimiter {
	return &tokenLimiter{
		rps:   rps,
		burst: burst,
		max:   maxBuckets,
		m:     make(map[string]*tokenBucket),
	}
}

// Allow takes a token for key. When there is none, it returns how long to wait
// for the next one.
func (l *tokenLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if !now.Before(l.nextSweep) {
		l.nextSweep = now.Add(sweepInterval)
		l.sweepLocked(now)
	}
	b, ok := l.m[key]
	if !ok {
		if len(l.m) >= l.max {
			l.evictLocked()
		}
		b = &tokenBucket{tokens: l.burst}
		l.m[key] = b
	} else {
		b.tokens = l.refilled(b, now)
	}
	b.last = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) / l.rps * float64(time.Second))
	}
	b.tokens--
	return true, 0
}

func (l *tokenLimiter) refilled(b *tokenBucket, now time.Time) float64 {
	return min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rps)
}

// sweepLocked drops full buckets. A new bucket starts full too, so forgetting
// them changes nothing for the client.
func (l *tokenLimiter) sweepLocked(now time.Time) {
	maps.DeleteFunc(l.m, func(_ string, b *tokenBucket) bool {
		return l.refilled(b, now) >= l.burst
	})
}

// evictLocked makes room when more clients are active than max. Which buckets
// go is arbitrary; those clients start over with a full one.
func (l *tokenLimiter) evictLocked() {
	n := l.max/10 + 1
	for k := range l.m {
		delete(l.m, k)
		if n--; n == 0 {
			return
		}
	}
}

// clientKey is the client IP, with IPv6 addresses cut to their /64. One
// customer usually gets a whole /64, so limiting single addresses would let
// them switch to a new one for every request.
func clientKey(c *gin.Context) string {
	ip := c.ClientIP()
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		if ip == "" {
			return "unknown"
		}
		return ip
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

// ParseTrustedProxies validates CIDR/IP strings for gin.Engine.SetTrustedProxies.
func ParseTrustedProxies(proxies []string) ([]string, error) {
	out := make([]string, 0, len(proxies))
	for _, p := range proxies {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(p); err == nil {
			out = append(out, p)
			continue
		}
		if ip := net.ParseIP(p); ip != nil {
			out = append(out, p)
			continue
		}
		return nil, fmt.Errorf("invalid trusted proxy %q (want IP or CIDR)", p)
	}
	return out, nil
}
