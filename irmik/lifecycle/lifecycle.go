// Package lifecycle runs an http.Server until its context ends and shuts it
// down gracefully.
package lifecycle

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

type shutdownKey struct{}

// Signals returns a context that cancels on SIGINT/SIGTERM.
// The returned stop function restores the default signal behavior.
func Signals(parent context.Context) (ctx context.Context, stop context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// ShuttingDown returns a channel that is closed when the server handling ctx's
// request starts a graceful shutdown. Long-lived handlers should select on it
// and return: the request context itself stays open during shutdown so normal
// requests can finish. It is nil, and so blocks forever, for requests that are
// not served by this package.
func ShuttingDown(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(shutdownKey{}).(chan struct{})
	return ch
}

// Serve listens on srv.Addr and serves until ctx is cancelled, then shuts down
// gracefully. shutdownTimeout bounds the Shutdown call; zero uses 10s.
func Serve(ctx context.Context, srv *http.Server, shutdownTimeout time.Duration) error {
	addr := srv.Addr
	if addr == "" {
		addr = ":http"
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	return ServeListener(ctx, srv, ln, shutdownTimeout)
}

// ServeListener is Serve on a listener that is already open. It closes ln.
func ServeListener(ctx context.Context, srv *http.Server, ln net.Listener, shutdownTimeout time.Duration) error {
	if shutdownTimeout <= 0 {
		shutdownTimeout = 10 * time.Second
	}

	down := make(chan struct{})
	base := srv.BaseContext
	srv.BaseContext = func(l net.Listener) context.Context {
		parent := context.Background()
		if base != nil {
			parent = base(l)
		}
		return context.WithValue(parent, shutdownKey{}, down)
	}
	srv.RegisterOnShutdown(sync.OnceFunc(func() { close(down) }))

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case err := <-errCh:
		return ignoreClosed(err)
	case <-ctx.Done():
	}

	shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		_ = srv.Close()
		return err
	}
	return ignoreClosed(<-errCh)
}

func ignoreClosed(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
