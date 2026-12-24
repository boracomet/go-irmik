// Package sse provides Server-Sent Events helpers for Gin handlers.
package sse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/lifecycle"
)

const contentType = "text/event-stream"

// Event is one SSE message (id / event / data / retry).
type Event struct {
	ID    string
	Event string
	Data  string
	Retry time.Duration
}

// Options configures stream headers and optional keepalive.
type Options struct {
	// Heartbeat interval for comment keepalives (": ping\n\n").
	// Zero disables heartbeats.
	Heartbeat time.Duration
	// Headers are extra response headers set before the stream starts.
	Headers map[string]string
}

// Stream writes framed SSE events and cancels when the client disconnects.
type Stream struct {
	w       gin.ResponseWriter
	flusher http.Flusher
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
}

// New prepares the response for SSE on c and returns a Stream.
// Call Write / Event / Comment; Close cancels the stream context.
func New(c *gin.Context, opts Options) (*Stream, error) {
	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("sse: ResponseWriter does not support Flush")
	}

	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	for k, v := range opts.Headers {
		h.Set(k, v)
	}
	// http.Server.WriteTimeout (30s by default) would otherwise kill the stream.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return nil, fmt.Errorf("sse: clear write deadline: %w", err)
	}
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	reqCtx := c.Request.Context()
	ctx, cancel := context.WithCancel(reqCtx)

	s := &Stream{
		w:       w,
		flusher: flusher,
		ctx:     ctx,
		cancel:  cancel,
	}

	go func() {
		select {
		case <-reqCtx.Done():
			s.Close()
		case <-lifecycle.ShuttingDown(reqCtx):
			// Shutdown waits for open requests; a stream would hold it until
			// the timeout. EventSource clients reconnect on their own.
			s.Close()
		case <-ctx.Done():
		}
	}()

	if opts.Heartbeat > 0 {
		go s.heartbeat(opts.Heartbeat)
	}

	return s, nil
}

// Context is cancelled when the client disconnects, the server starts to shut
// down, or Close is called.
func (s *Stream) Context() context.Context { return s.ctx }

// Close cancels the stream context and stops heartbeats.
func (s *Stream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.cancel()
}

// Done is a convenience alias for Context().Done().
func (s *Stream) Done() <-chan struct{} { return s.ctx.Done() }

// Write frames and flushes one SSE event.
func (s *Stream) Write(e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	if err := writeEvent(s.w, e); err != nil {
		s.cancel()
		return err
	}
	s.flusher.Flush()
	return nil
}

// Event writes a named event with string or JSON data.
// Non-string data is JSON-encoded.
func (s *Stream) Event(name string, data any) error {
	payload, err := encodeData(data)
	if err != nil {
		return err
	}
	return s.Write(Event{Event: name, Data: payload})
}

// Data writes a default (unnamed) message event.
func (s *Stream) Data(data any) error {
	payload, err := encodeData(data)
	if err != nil {
		return err
	}
	return s.Write(Event{Data: payload})
}

// Comment writes an SSE comment line (useful for keepalives).
func (s *Stream) Comment(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	if text == "" {
		text = "ping"
	}
	if err := writeLines(s.w, ": ", text); err != nil {
		s.cancel()
		return err
	}
	if _, err := io.WriteString(s.w, "\n"); err != nil {
		s.cancel()
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *Stream) heartbeat(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			if err := s.Comment("keepalive"); err != nil {
				return
			}
		}
	}
}

// Handler returns a Gin handler that opens an SSE stream and runs fn.
// The stream is closed when fn returns or the client disconnects.
func Handler(opts Options, fn func(*Stream) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, err := New(c, opts)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		defer s.Close()
		_ = fn(s)
	}
}

// Format encodes an Event into the wire format without flushing.
func Format(e Event) string {
	var b strings.Builder
	_ = writeEvent(&b, e)
	return b.String()
}

func encodeData(data any) (string, error) {
	switch v := data.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case []byte:
		return string(v), nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
}

func writeEvent(w io.Writer, e Event) error {
	if e.ID != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", sanitizeField(e.ID)); err != nil {
			return err
		}
	}
	if e.Event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", sanitizeField(e.Event)); err != nil {
			return err
		}
	}
	if e.Retry > 0 {
		ms := e.Retry.Milliseconds()
		if _, err := fmt.Fprintf(w, "retry: %s\n", strconv.FormatInt(ms, 10)); err != nil {
			return err
		}
	}
	if err := writeLines(w, "data: ", e.Data); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// lineEnds maps every line terminator of the event-stream format to "\n". A
// bare "\r" also ends a line there, so leaving one in user data would let it
// start a field of its own ("\revent: admin").
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func writeLines(w io.Writer, prefix, text string) error {
	for line := range strings.SplitSeq(lineEnds.Replace(text), "\n") {
		if _, err := io.WriteString(w, prefix+line+"\n"); err != nil {
			return err
		}
	}
	return nil
}

var fieldStrip = strings.NewReplacer("\n", "", "\r", "", "\x00", "")

func sanitizeField(s string) string { return fieldStrip.Replace(s) }
