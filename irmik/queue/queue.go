// Package queue provides a small job-queue interface and an in-memory implementation
// with a worker Run loop.
//
// Redis/asynq is a nested module (irmik/queue/asynqx) so a root `go get` does
// not download hibiken/asynq:
//
//	go get github.com/boracomet/go-irmik/irmik/queue/asynqx
//	import _ "github.com/boracomet/go-irmik/irmik/queue/asynqx" // registers "asynq"
//	q, err := queue.New(queue.Options{Driver: "asynq", RedisURL: "redis://localhost:6379/0"})
//
// Or open explicitly without blank-import:
//
//	q, err := asynqx.Open(asynqx.Options{RedisURL: "redis://localhost:6379/0"})
package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// ErrClosed is returned when enqueueing on a closed queue.
var ErrClosed = errors.New("queue: closed")

// Job is a unit of work.
type Job struct {
	Name    string
	Payload []byte
	// At, when non-zero, delays availability until that time (best-effort for Memory).
	At time.Time
}

// Handler processes a job. asynq retries a job whose handler returns an error;
// Memory logs the error and moves on.
type Handler func(ctx context.Context, job Job) error

// Queue enqueues jobs and runs workers.
type Queue interface {
	Enqueue(ctx context.Context, job Job) error
	// Run blocks, invoking h for each job until ctx is cancelled or Close.
	Run(ctx context.Context, h Handler) error
	Close() error
}

// Options configures queue.New.
type Options struct {
	// Driver selects the backend: "memory" (default) or a registered name such as "asynq".
	Driver string
	// Buffer is the in-memory channel size (memory driver only; default 64).
	Buffer int
	// RedisURL is passed to registered Redis-backed drivers (e.g. asynq).
	RedisURL string
	// Concurrency is worker concurrency for backends that support it (default backend-specific).
	Concurrency int
	// QueueName is the named queue for backends that support multiple queues (asynq default "default").
	QueueName string
}

// DriverFunc constructs a Queue from Options.
type DriverFunc func(opts Options) (Queue, error)

var (
	driversMu sync.RWMutex
	drivers   = map[string]DriverFunc{}
)

// Register adds a named queue driver (e.g. "asynq" via irmik/queue/asynqx).
// Later registrations for the same name replace the previous factory.
func Register(name string, fn DriverFunc) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || fn == nil {
		return
	}
	driversMu.Lock()
	drivers[name] = fn
	driversMu.Unlock()
}

// New creates a Queue from Options.
// Built-in: memory (default). Asynq requires the nested module
// github.com/boracomet/go-irmik/irmik/queue/asynqx (blank-import or asynqx.Open).
func New(opts Options) (Queue, error) {
	switch d := strings.ToLower(strings.TrimSpace(opts.Driver)); d {
	case "", "memory":
		return NewMemory(opts.Buffer), nil
	default:
		driversMu.RLock()
		fn, ok := drivers[d]
		driversMu.RUnlock()
		if ok {
			return fn(opts)
		}
		if d == "asynq" || d == "redis" {
			return nil, fmt.Errorf("queue: %s driver not registered; blank-import github.com/boracomet/go-irmik/irmik/queue/asynqx", d)
		}
		return nil, fmt.Errorf("queue: unknown driver %q", d)
	}
}

// Memory is a buffered in-process queue. Jobs that have not run yet are lost
// when the process stops. Call Run from several goroutines for concurrency.
type Memory struct {
	ch     chan Job
	quit   chan struct{}
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// NewMemory creates an in-memory queue with the given buffer size (default 64).
func NewMemory(buffer int) *Memory {
	if buffer <= 0 {
		buffer = 64
	}
	return &Memory{ch: make(chan Job, buffer), quit: make(chan struct{})}
}

// Enqueue adds a job. Delayed jobs (Job.At in the future) sleep in a goroutine
// before entering the channel; ctx does not cancel them, so a job enqueued from
// a request still runs after the response is sent.
func (m *Memory) Enqueue(ctx context.Context, job Job) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}
	if !job.At.IsZero() && time.Until(job.At) > 0 {
		delay := time.Until(job.At)
		m.wg.Add(1)
		m.mu.Unlock()
		go m.enqueueDelayed(job, delay)
		return nil
	}
	m.mu.Unlock()
	return m.send(ctx, job)
}

func (m *Memory) enqueueDelayed(job Job, delay time.Duration) {
	defer m.wg.Done()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-m.quit:
		return
	case <-timer.C:
	}
	_ = m.send(context.Background(), job) // fails only when the queue closes
}

func (m *Memory) send(ctx context.Context, job Job) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.quit:
		return ErrClosed
	case m.ch <- job:
		return nil
	}
}

// Run consumes jobs until ctx is done or Close.
func (m *Memory) Run(ctx context.Context, h Handler) error {
	if h == nil {
		return errors.New("queue: nil handler")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.quit:
			return nil
		case job, ok := <-m.ch:
			if !ok {
				return nil
			}
			if err := handle(ctx, h, job); err != nil {
				slog.Error("queue: job failed", "job", job.Name, "err", err)
			}
		}
	}
}

// handle turns a handler panic into an error, so that one bad job does not end
// the process.
func handle(ctx context.Context, h Handler, job Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return h(ctx, job)
}

// Close stops accepting jobs and waits for delayed enqueue goroutines.
// The job channel is left open so a racing delayed send cannot panic.
func (m *Memory) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.quit)
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}
