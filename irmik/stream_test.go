package irmik_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/boracomet/go-irmik/irmik"
	"github.com/boracomet/go-irmik/irmik/compress"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/sse"
)

func prodConfig() config.Config {
	cfg := config.Default()
	cfg.App.Env = "production"
	cfg.Auth.JWTSecret = "0123456789abcdef0123456789abcdef"
	return cfg
}

// tickHandler sends n events, one per interval, then waits for the stream to end.
func tickHandler(n int, every time.Duration) func(*sse.Stream) error {
	return func(s *sse.Stream) error {
		for range n {
			if err := s.Event("tick", "x"); err != nil {
				return err
			}
			select {
			case <-s.Done():
				return nil
			case <-time.After(every):
			}
		}
		<-s.Done()
		return nil
	}
}

// readEvents returns how many "event:" lines arrive before the deadline.
func readEvents(t *testing.T, url string, want int, limit time.Duration) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	got := 0
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event:") {
			if got++; got >= want {
				return got
			}
		}
	}
	return got
}

// The dev overlay buffers HTML responses. Streams must bypass that buffer.
func TestSSEReachesClientInDevelopment(t *testing.T) {
	app, err := irmik.New(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	app.Engine.GET("/sse", sse.Handler(sse.Options{}, tickHandler(3, 20*time.Millisecond)))
	srv := httptest.NewServer(app.Engine)
	defer srv.Close()

	if got := readEvents(t, srv.URL+"/sse", 3, 2*time.Second); got != 3 {
		t.Fatalf("got %d events in development, want 3", got)
	}
}

// Session and gzip middleware wrap the ResponseWriter. sse.New must still be
// able to clear http.Server.WriteTimeout through those wrappers.
func TestSSEOutlivesWriteTimeoutBehindMiddleware(t *testing.T) {
	app, err := irmik.New(prodConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := app.EnableSessions(); err != nil {
		t.Fatal(err)
	}
	app.Engine.Use(compress.Gzip())
	app.Engine.GET("/sse", sse.Handler(sse.Options{}, tickHandler(8, 100*time.Millisecond)))
	srv := httptest.NewUnstartedServer(app.Engine)
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()

	if got := readEvents(t, srv.URL+"/sse", 8, 3*time.Second); got != 8 {
		t.Fatalf("got %d events, want 8: the write timeout cut the stream", got)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// An open stream must not hold graceful shutdown until ShutdownTimeout.
func TestRunShutsDownWithOpenStream(t *testing.T) {
	cfg := prodConfig()
	cfg.Server.Port = freePort(t)
	cfg.Server.ShutdownTimeout = 3 * time.Second
	app, err := irmik.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{})
	app.Engine.GET("/sse", sse.Handler(sse.Options{}, func(s *sse.Stream) error {
		close(opened)
		<-s.Done()
		return nil
	}))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()

	go func() {
		for range 100 {
			resp, err := http.Get("http://" + cfg.Addr() + "/sse") //nolint:noctx // ends with the server
			if err == nil {
				_, _ = bufio.NewReader(resp.Body).ReadString(0)
				_ = resp.Body.Close()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("stream never opened")
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after %v, want a clean shutdown", err, time.Since(start))
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Run did not return")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("shutdown took %v with an open stream", d)
	}
}

// Every open tab holds the live reload stream. It must not delay a restart.
func TestDevToolsStreamEndsOnShutdown(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := config.Default()
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", freePort(t)
	cfg.Server.ShutdownTimeout = 5 * time.Second
	app, err := irmik.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()

	url := "http://" + cfg.Addr() + "/_irmik/dev/events"
	connected := make(chan struct{})
	go func() {
		for t.Context().Err() == nil {
			resp, err := http.Get(url) //nolint:noctx // ends with the server
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			close(connected)
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			return
		}
	}()
	<-connected
	start := time.Now()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("shutdown took %v with an open tab", d)
	}
}
