// Package brotlix provides optional Brotli Gin middleware.
//
//	r.Use(compress.Gzip(), brotlix.Brotli())
//
// Mounted after Gzip it wins for clients that accept both, and gzip stays the
// fallback for the rest. It costs more CPU than gzip for smaller output, so
// skip it when responses are small or bandwidth is cheap.
package brotlix

import (
	"io"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/internal/httpx"
)

var brotliPool = sync.Pool{
	New: func() any { return brotli.NewWriter(io.Discard) },
}

// Brotli returns middleware that compresses with Brotli when the client accepts
// "br". It skips the same responses as compress.Gzip.
func Brotli() gin.HandlerFunc {
	return httpx.Compress("br", &brotliPool)
}
