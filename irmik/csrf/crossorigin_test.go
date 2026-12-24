package csrf_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/csrf"
)

func TestCrossOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw, err := csrf.CrossOrigin("https://app.example.com")
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(mw)
	r.Any("/", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, tt := range []struct {
		name, method, site, origin string
		want                       int
	}{
		{"same origin", "POST", "same-origin", "http://example.com", 200},
		{"cross site", "POST", "cross-site", "https://evil.example", 403},
		{"sibling subdomain", "POST", "same-site", "https://blog.example.com", 403},
		{"trusted origin", "POST", "cross-site", "https://app.example.com", 200},
		{"safe method", "GET", "cross-site", "https://evil.example", 200},
		{"curl", "POST", "", "", 200},
		{"old browser", "POST", "", "https://evil.example", 403},
	} {
		req := httptest.NewRequest(tt.method, "http://example.com/", nil)
		if tt.site != "" {
			req.Header.Set("Sec-Fetch-Site", tt.site)
		}
		if tt.origin != "" {
			req.Header.Set("Origin", tt.origin)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tt.want {
			t.Errorf("%s = %d, want %d", tt.name, w.Code, tt.want)
		}
	}
	if _, err := csrf.CrossOrigin("example.com/path"); err == nil {
		t.Error("accepted an invalid origin")
	}
}
