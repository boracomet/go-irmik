package hmr

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchNewDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan string, 16)
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, Options{
			Dirs: []string{dir, filepath.Join(dir, "missing")}, Extensions: []string{".html"}, Debounce: 20 * time.Millisecond,
		}, func(ev Event) { events <- ev.Path })
	}()

	write := func(name string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// expect rewrites the file until the watcher, which starts in the
	// background, reports it.
	expect := func(name string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			write(name)
			select {
			case got := <-events:
				if got == filepath.Join(dir, name) {
					return
				}
				t.Fatalf("event for %s, want %s", got, name)
			case <-time.After(300 * time.Millisecond):
			case <-deadline:
				t.Fatalf("no event for %s", name)
			}
		}
	}
	expect("page.html")
	expect("blog/post/page.html") // two levels that did not exist when Watch began

	write("notes.txt")
	write("node_modules/x.html")
	select {
	case got := <-events:
		t.Errorf("unexpected event for %s", got)
	case <-time.After(200 * time.Millisecond):
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Watch = %v", err)
	}
}
