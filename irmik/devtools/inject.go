package devtools

import (
	"bufio"
	"bytes"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const maxInjectBytes = 4 << 20

// bodyWriter holds the response back so Inject can add the overlay to HTML.
// Once skipped is set the response goes straight to the client: the body was
// too large, the handler flushed (a stream), or the connection was hijacked.
type bodyWriter struct {
	gin.ResponseWriter
	buf         bytes.Buffer
	status      int
	wroteHeader bool
	skipped     bool
}

func (w *bodyWriter) WriteHeader(code int) {
	w.status = code
	w.wroteHeader = true
}

func (w *bodyWriter) Write(data []byte) (int, error) {
	if !w.skipped && w.buf.Len()+len(data) > maxInjectBytes {
		if err := w.passThrough(); err != nil {
			return 0, err
		}
	}
	if w.skipped {
		return w.ResponseWriter.Write(data)
	}
	return w.buf.Write(data)
}

// passThrough sends what is buffered and stops buffering.
func (w *bodyWriter) passThrough() error {
	if w.skipped {
		return nil
	}
	w.skipped = true
	w.flushHeader()
	_, err := w.ResponseWriter.Write(w.buf.Bytes())
	w.buf = bytes.Buffer{}
	return err
}

// WriteHeaderNow is called by gin's AbortWithStatus. The header must wait with
// the body, or the client gets the default 200 instead of the recorded status.
func (w *bodyWriter) WriteHeaderNow() {
	if w.skipped {
		w.ResponseWriter.WriteHeaderNow()
		return
	}
	w.wroteHeader = true
}

// Flush means the handler is streaming, so buffering would hold events back.
func (w *bodyWriter) Flush() {
	_ = w.passThrough()
	w.ResponseWriter.Flush()
}

// Hijack hands the connection over (WebSocket); nothing may be written after it.
func (w *bodyWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := w.ResponseWriter.Hijack()
	if err == nil {
		w.skipped = true
	}
	return conn, rw, err
}

// Unwrap lets http.ResponseController reach the connection.
func (w *bodyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *bodyWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *bodyWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *bodyWriter) Size() int {
	if w.skipped {
		return w.ResponseWriter.Size()
	}
	return w.buf.Len()
}

func (w *bodyWriter) Written() bool {
	return w.wroteHeader || w.buf.Len() > 0 || w.skipped
}

func (w *bodyWriter) flushHeader() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(w.status)
	w.wroteHeader = true
}

// Inject wraps HTML responses and inserts the overlay script. HTMX requests are
// left alone: they fetch parts of a page that has the overlay already.
func (d *Dev) Inject() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodHead || c.GetHeader("HX-Request") == "true" {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/_irmik/dev") {
			c.Next()
			return
		}
		bw := &bodyWriter{ResponseWriter: c.Writer, status: http.StatusOK}
		c.Writer = bw
		c.Next()

		if bw.skipped {
			return
		}
		status := bw.Status()
		ct := bw.Header().Get("Content-Type")
		body := bw.buf.Bytes()

		htmlish := strings.Contains(ct, "text/html") ||
			(status >= 400 && strings.Contains(ct, "text/plain") && wantsHTML(c))
		if !htmlish || bytes.Contains(body, []byte("/_irmik/dev/overlay.js")) {
			_ = bw.passThrough()
			return
		}

		if strings.Contains(ct, "text/plain") {
			body = []byte(wrapPlainError(string(body)))
			bw.Header().Set("Content-Type", "text/html; charset=utf-8")
		}

		out := injectHTML(body)
		bw.Header().Del("Content-Length")
		bw.ResponseWriter.WriteHeader(status)
		_, _ = bw.ResponseWriter.Write(out)
	}
}

func wantsHTML(c *gin.Context) bool {
	return strings.Contains(c.GetHeader("Accept"), "text/html")
}

func injectHTML(body []byte) []byte {
	tag := []byte(snippet())
	lower := bytes.ToLower(body)
	if i := bytes.LastIndex(lower, []byte("</body>")); i >= 0 {
		out := make([]byte, 0, len(body)+len(tag))
		out = append(out, body[:i]...)
		out = append(out, tag...)
		out = append(out, body[i:]...)
		return out
	}
	out := make([]byte, 0, len(body)+len(tag))
	out = append(out, body...)
	out = append(out, tag...)
	return out
}
