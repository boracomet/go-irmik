package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// closeNotifyRecorder satisfies http.CloseNotifier so httputil.ReverseProxy
// works under Gin in tests (httptest.ResponseRecorder alone does not).
type closeNotifyRecorder struct {
	*httptest.ResponseRecorder
	closed chan bool
}

func (r *closeNotifyRecorder) CloseNotify() <-chan bool {
	return r.closed
}

func TestHandlerRewrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/x" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	h, err := Handler(Options{Target: upstream.URL, StripPrefix: "/proxy"})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Any("/proxy/*path", h)
	rec := &closeNotifyRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		closed:           make(chan bool, 1),
	}
	req := httptest.NewRequest(http.MethodGet, "/proxy/api/v1/x", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestHandlerTargetPathHostAndForwarded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type seen struct{ path, host, xff, hook string }
	got := make(chan seen, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.URL.Path, r.Host, r.Header.Get("X-Forwarded-For"), r.Header.Get("X-Hook")}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	h, err := Handler(Options{
		Target:      upstream.URL + "/base",
		StripPrefix: "/proxy",
		Director:    func(req *http.Request) { req.Header.Set("X-Hook", "ran") },
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Any("/proxy/*path", h)
	front := httptest.NewServer(r)
	defer front.Close()

	req, _ := http.NewRequest(http.MethodGet, front.URL+"/proxy/api/x", nil)
	req.Header.Set("X-Forwarded-For", "6.6.6.6")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	s := <-got
	upstreamHost := strings.TrimPrefix(upstream.URL, "http://")
	if s.path != "/base/api/x" {
		t.Errorf("path=%q, want /base/api/x", s.path)
	}
	if s.host != upstreamHost {
		t.Errorf("host=%q, want %q", s.host, upstreamHost)
	}
	if strings.Contains(s.xff, "6.6.6.6") || s.xff == "" {
		t.Errorf("X-Forwarded-For=%q, want only the client IP", s.xff)
	}
	if s.hook != "ran" {
		t.Errorf("Director hook did not run")
	}
}
