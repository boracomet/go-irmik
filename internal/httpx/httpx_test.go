package httpx

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

var gzipPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

func TestCompressDecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	long := strings.Repeat("irmik ", 200)
	r := gin.New()
	r.Use(Compress("gzip", &gzipPool))
	r.GET("/html", func(c *gin.Context) {
		c.Header("ETag", `"abc"`)
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(long))
	})
	r.HEAD("/html", func(c *gin.Context) { c.Header("Content-Length", "1200"); c.Status(http.StatusOK) })
	r.GET("/png", func(c *gin.Context) { c.Data(http.StatusOK, "image/png", []byte(long)) })
	r.GET("/none", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	r.GET("/cached", func(c *gin.Context) { c.Header("ETag", `W/"x"`); c.Status(http.StatusNotModified) })
	r.GET("/encoded", func(c *gin.Context) {
		c.Header("Content-Encoding", "br")
		c.Data(http.StatusOK, "text/html", []byte("br-bytes"))
	})
	r.GET("/range", func(c *gin.Context) {
		c.Header("Content-Range", "bytes 0-9/1200")
		c.Data(http.StatusPartialContent, "text/plain", []byte(long[:10]))
	})
	r.GET("/sniffed", func(c *gin.Context) { _, _ = c.Writer.WriteString("<html>" + long) })

	for _, tt := range []struct {
		method, path, accept string
		want                 string // Content-Encoding
	}{
		{"GET", "/html", "gzip", "gzip"},
		{"GET", "/html", "br, gzip;q=0.5", "gzip"},
		{"GET", "/html", "gzip;q=0", ""},
		{"GET", "/html", "", ""},
		{"HEAD", "/html", "gzip", ""},
		{"GET", "/png", "gzip", ""},
		{"GET", "/none", "gzip", ""},
		{"GET", "/cached", "gzip", ""},
		{"GET", "/encoded", "gzip", "br"},
		{"GET", "/range", "gzip", ""},
		{"GET", "/sniffed", "gzip", "gzip"},
	} {
		t.Run(tt.method+tt.path+" "+tt.accept, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("Accept-Encoding", tt.accept)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if got := w.Header().Get("Content-Encoding"); got != tt.want {
				t.Fatalf("Content-Encoding = %q, want %q", got, tt.want)
			}
			if w.Header().Get("Vary") != "Accept-Encoding" {
				t.Errorf("Vary = %q", w.Header().Values("Vary"))
			}
			if tt.want != "gzip" {
				if (w.Code == http.StatusNoContent || w.Code == http.StatusNotModified) && w.Body.Len() > 0 {
					t.Errorf("%d answered with a body", w.Code)
				}
				return
			}
			if w.Header().Get("Content-Length") != "" {
				t.Error("Content-Length of the uncompressed body was kept")
			}
			if tag := w.Header().Get("ETag"); tag != "" && !strings.HasPrefix(tag, "W/") {
				t.Errorf("strong ETag %s on an encoded body", tag)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				t.Errorf("Content-Type = %q", w.Header().Get("Content-Type"))
			}
			zr, err := gzip.NewReader(w.Body)
			if err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(zr); err != nil || !strings.HasSuffix(string(body), long) {
				t.Errorf("body does not decode: %v", err)
			}
		})
	}
}

func TestHeaders(t *testing.T) {
	h := http.Header{}
	AddVary(h, "Origin")
	AddVary(h, "Accept-Encoding")
	AddVary(h, "origin")
	if got := h.Values("Vary"); len(got) != 2 {
		t.Errorf("Vary = %q", got)
	}
	for _, tt := range []struct {
		header string
		want   bool
	}{
		{`W/"a"`, true}, {`"a"`, true}, {`"b", W/"a"`, true}, {`*`, true}, {`"b"`, false}, {``, false}, {`"aa"`, false},
	} {
		if got := ETagMatches(tt.header, `W/"a"`); got != tt.want {
			t.Errorf("ETagMatches(%q) = %v", tt.header, got)
		}
	}
}
