package httpx

import (
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// Encoder is a reusable compressing writer (gzip.Writer, brotli.Writer).
type Encoder interface {
	io.WriteCloser
	Flush() error
	Reset(io.Writer)
}

// Compress returns middleware that encodes responses with coding when the
// client accepts it. pool must hold values that implement Encoder.
//
// The decision is made when the response starts, because only then are the
// status and headers known. Bodiless responses (HEAD, 204, 304), byte ranges,
// event streams, content that is already encoded and media types that are
// already compressed are passed through unchanged.
func Compress(coding string, pool *sync.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Upgrade") != "" {
			c.Next()
			return
		}
		AddVary(c.Writer.Header(), "Accept-Encoding")
		if c.Request.Method == http.MethodHead || !AcceptsEncoding(c.GetHeader("Accept-Encoding"), coding) {
			c.Next()
			return
		}

		orig := c.Writer
		w := &compressWriter{ResponseWriter: orig, coding: coding, pool: pool}
		c.Writer = w
		defer func() {
			// Outer middleware (Recovery, for one) may still write. It must not
			// reach an encoder that has gone back to the pool.
			c.Writer = orig
			w.finish()
		}()
		c.Next()
	}
}

type compressWriter struct {
	gin.ResponseWriter
	coding  string
	pool    *sync.Pool
	enc     Encoder // nil until the response is known to be compressible
	started bool
}

// start picks compression or passthrough. sample is the first body chunk.
func (w *compressWriter) start(sample []byte) {
	if w.started {
		return
	}
	w.started = true

	h := w.Header()
	if h.Get("Content-Type") == "" && len(sample) > 0 {
		// net/http does not sniff once Content-Encoding is set.
		h.Set("Content-Type", http.DetectContentType(sample))
	}
	if w.ResponseWriter.Written() || !bodyAllowed(w.Status()) ||
		h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" ||
		!compressible(h.Get("Content-Type")) {
		return
	}
	h.Set("Content-Encoding", w.coding)
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	if tag := h.Get("ETag"); tag != "" && !strings.HasPrefix(tag, "W/") {
		h.Set("ETag", "W/"+tag) // the bytes differ from the identity encoding
	}
	w.enc = w.pool.Get().(Encoder)
	w.enc.Reset(w.ResponseWriter)
}

func (w *compressWriter) finish() {
	if w.enc == nil {
		return
	}
	_ = w.enc.Close()
	w.enc.Reset(io.Discard)
	w.pool.Put(w.enc)
	w.enc = nil
}

func (w *compressWriter) Write(data []byte) (int, error) {
	w.start(data)
	if w.enc != nil {
		return w.enc.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *compressWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *compressWriter) WriteHeaderNow() {
	w.start(nil)
	w.ResponseWriter.WriteHeaderNow()
}

// Written is true once the first body byte is accepted, even while the encoder
// still buffers it.
func (w *compressWriter) Written() bool {
	return w.started || w.ResponseWriter.Written()
}

// Flush sends what has been written so far, including the encoder's buffer.
func (w *compressWriter) Flush() {
	w.start(nil)
	if w.enc != nil {
		_ = w.enc.Flush()
	}
	w.ResponseWriter.Flush()
}

// Unwrap lets http.ResponseController reach the connection.
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func bodyAllowed(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

// compressible reports whether a media type is text-like enough to shrink.
func compressible(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch mt {
	case "text/event-stream":
		return false
	case "application/json", "application/javascript", "application/xml",
		"application/wasm", "application/manifest+json", "application/x-ndjson",
		"application/yaml", "application/graphql", "image/svg+xml", "image/bmp",
		"image/x-icon", "image/vnd.microsoft.icon", "font/ttf", "font/otf",
		"application/vnd.ms-fontobject":
		return true
	}
	return strings.HasPrefix(mt, "text/") || strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}
