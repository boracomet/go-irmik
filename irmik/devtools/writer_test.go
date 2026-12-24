package devtools_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/devtools"
)

// AbortWithStatus calls WriteHeaderNow. The overlay used to let that through to
// the real writer, so a 403 in development reached the browser as a 200.
func TestInjectKeepsAbortStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(devtools.New(devtools.Options{}).Inject())
	r.GET("/no", func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })

	srv := httptest.NewServer(r)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/no")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
}

func TestInjectSkipsHTMXPartials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(devtools.New(devtools.Options{}).Inject())
	r.GET("/", func(c *gin.Context) { c.Data(http.StatusOK, "text/html", []byte("<p>hi</p>")) })

	for _, hx := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if hx {
			req.Header.Set("HX-Request", "true")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if got := strings.Contains(w.Body.String(), "overlay.js"); got == hx {
			t.Errorf("HX-Request %v: overlay in body = %v", hx, got)
		}
	}
}
