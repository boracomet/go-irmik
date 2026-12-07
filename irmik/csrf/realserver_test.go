package csrf_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/csrf"
	"github.com/boracomet/go-irmik/irmik/session"
)

// A first-time visitor must receive the session cookie with the page that
// carries the CSRF token, or the first form post always fails. This runs on a
// real server: httptest.ResponseRecorder shows headers added after the body
// and would hide the bug.
func TestFirstVisitFormPostOnRealServer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mgr, err := session.NewManager(session.Options{
		Name: "s", MaxAge: time.Hour, Path: "/", HTTPOnly: true, Store: session.NewMemory(),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(mgr.Middleware(), csrf.Middleware(csrf.Options{}))
	r.GET("/form", func(c *gin.Context) {
		c.String(http.StatusOK, csrf.Token(c))
	})
	r.POST("/form", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	srv := httptest.NewServer(r)
	defer srv.Close()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	resp, err := client.Get(srv.URL + "/form")
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.Header.Get("Set-Cookie") == "" {
		t.Fatal("first GET did not send the session cookie")
	}

	resp, err = client.PostForm(srv.URL+"/form", url.Values{"_csrf": {string(tok)}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("form post with token: want 200, got %d", resp.StatusCode)
	}
}
