// Package proxy provides a small reverse-proxy helper for Gin using httputil.
package proxy

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// Options configures the reverse proxy.
type Options struct {
	// Target is the upstream base URL (e.g. http://127.0.0.1:9000).
	Target string
	// StripPrefix removes this prefix from the request path before forwarding.
	StripPrefix string
	// Director optionally customizes the outgoing request after the default
	// rewrite (target URL, Host, X-Forwarded-*).
	Director func(req *http.Request)
}

// Handler returns a Gin handler that reverse-proxies to Target.
func Handler(opts Options) (gin.HandlerFunc, error) {
	if opts.Target == "" {
		return nil, fmt.Errorf("proxy: Target is required")
	}
	u, err := url.Parse(opts.Target)
	if err != nil {
		return nil, fmt.Errorf("proxy: parse target: %w", err)
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			if opts.StripPrefix != "" {
				p := strings.TrimPrefix(pr.Out.URL.Path, opts.StripPrefix)
				if p == "" {
					p = "/"
				}
				pr.Out.URL.Path = p
				pr.Out.URL.RawPath = ""
			}
			// SetURL joins the target path and sets the outbound Host to the target.
			pr.SetURL(u)
			// X-Forwarded-For carries only the direct client IP; spoofed inbound
			// X-Forwarded-* headers are dropped by Rewrite.
			pr.SetXForwarded()
			if opts.Director != nil {
				opts.Director(pr.Out)
			}
		},
	}
	return func(c *gin.Context) {
		rp.ServeHTTP(c.Writer, c.Request)
	}, nil
}

// MustHandler is Handler that panics on configuration error.
func MustHandler(opts Options) gin.HandlerFunc {
	h, err := Handler(opts)
	if err != nil {
		panic(err)
	}
	return h
}
