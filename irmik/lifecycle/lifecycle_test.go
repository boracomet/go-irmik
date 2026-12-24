package lifecycle

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServeReportsBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	srv := &http.Server{Addr: ln.Addr().String(), ReadHeaderTimeout: time.Second}
	if err := Serve(t.Context(), srv, time.Second); err == nil {
		t.Fatal("no error for a port in use")
	}
}

// Shutdown must let a running request finish and must tell long-lived handlers.
func TestShutdownWaitsForRequests(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-ShuttingDown(r.Context())
		if r.Context().Err() != nil {
			t.Error("request context ended before the response")
		}
		w.WriteHeader(http.StatusTeapot)
	})}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- ServeListener(ctx, srv, ln, 5*time.Second) }()
	go func() { <-started; cancel() }()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTeapot {
		t.Errorf("status = %d", resp.StatusCode)
	}
	if err := <-served; err != nil {
		t.Errorf("ServeListener = %v", err)
	}
	if ShuttingDown(t.Context()) != nil {
		t.Error("ShuttingDown must be nil outside a served request")
	}
}
