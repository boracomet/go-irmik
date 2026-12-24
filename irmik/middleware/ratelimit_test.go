package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTokenLimiterRefills(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newTokenLimiter(2, 2)
		for range 2 {
			if ok, _ := l.Allow("a"); !ok {
				t.Fatal("burst refused")
			}
		}
		ok, wait := l.Allow("a")
		if ok || wait != 500*time.Millisecond {
			t.Fatalf("Allow = %v, wait %v; want refusal for 500ms", ok, wait)
		}
		time.Sleep(wait)
		if ok, _ := l.Allow("a"); !ok {
			t.Fatal("refused after the announced wait")
		}
	})
}

func TestTokenLimiterForgetsIdleClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newTokenLimiter(10, 10)
		for i := range 1000 {
			l.Allow(strconv.Itoa(i))
		}
		time.Sleep(sweepInterval)
		l.Allow("new")
		if len(l.m) != 1 {
			t.Fatalf("%d buckets kept, want 1", len(l.m))
		}
	})
}

func TestTokenLimiterIsBounded(t *testing.T) {
	l := newTokenLimiter(0.001, 1)
	l.max = 100
	for i := range 10_000 {
		l.Allow(strconv.Itoa(i))
		if len(l.m) > l.max {
			t.Fatalf("%d buckets, limit %d", len(l.m), l.max)
		}
	}
}

func TestRateLimitGroupsIPv6AndSetsRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RateLimit(RateLimitConfig{RPS: 0.1, Burst: 1}))
	r.GET("/", func(c *gin.Context) { c.Status(http.StatusOK) })
	get := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "[" + ip + "]:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := get("2001:db8:1:2::1"); w.Code != http.StatusOK {
		t.Fatalf("first request = %d", w.Code)
	}
	w := get("2001:db8:1:2:ffff::9")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("other address of the same /64 = %d, want 429", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "10" {
		t.Errorf("Retry-After = %q, want 10", got)
	}
	if w := get("2001:db8:1:3::1"); w.Code != http.StatusOK {
		t.Errorf("another /64 = %d", w.Code)
	}
}
