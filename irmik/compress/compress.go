// Package compress provides Gin middleware for response compression.
// Gzip uses the standard library. For Brotli, import irmik/compress/brotlix.
package compress

import (
	"compress/gzip"
	"io"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/internal/httpx"
)

var gzipPool = sync.Pool{
	New: func() any { return gzip.NewWriter(io.Discard) },
}

// Gzip returns middleware that gzip-compresses responses when the client
// accepts gzip and the response is worth compressing. HEAD, 204, 304, partial
// content, event streams, already-encoded bodies and binary media types pass
// through unchanged.
//
// Mount Brotli (brotlix) after Gzip to prefer it: the inner middleware decides
// first, and Gzip leaves encoded responses alone.
func Gzip() gin.HandlerFunc {
	return httpx.Compress("gzip", &gzipPool)
}
