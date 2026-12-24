package cache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryStoreLRULimit(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryWithLimit(3)
	for _, k := range []string{"a", "b", "c"} {
		if err := s.Set(ctx, k, Entry{Body: []byte(k)}); err != nil {
			t.Fatal(err)
		}
	}
	// Touch "a" so "b" becomes the least recently used.
	if _, err := s.Get(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "d", Entry{Body: []byte("d")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "b"); !errors.Is(err, ErrMiss) {
		t.Fatalf("least recently used entry should be evicted, got %v", err)
	}
	for _, k := range []string{"a", "c", "d"} {
		if _, err := s.Get(ctx, k); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	// Overwriting an existing key never evicts.
	if err := s.Set(ctx, "a", Entry{Body: []byte("a2")}); err != nil {
		t.Fatal(err)
	}
	if got := len(s.(*memoryStore).items); got != 3 {
		t.Fatalf("len=%d want 3", got)
	}
}

func TestMemoryStoreEvictsExpiredFirst(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryWithLimit(2)
	_ = s.Set(ctx, "old", Entry{Body: []byte("x"), ExpiresAt: time.Now().Add(-time.Second)})
	_ = s.Set(ctx, "live", Entry{Body: []byte("y")})
	_ = s.Set(ctx, "new", Entry{Body: []byte("z")})
	if _, err := s.Get(ctx, "live"); err != nil {
		t.Fatalf("live entry evicted while an expired one was present: %v", err)
	}
}

func TestMemoryStoreBoundedUnderManyKeys(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryWithLimit(100)
	for i := range 5000 {
		_ = s.Set(ctx, fmt.Sprintf("GET|/blog?x=%d|en", i), Entry{Body: []byte("p")})
	}
	if got := len(s.(*memoryStore).items); got != 100 {
		t.Fatalf("len=%d want 100", got)
	}
}

func TestDiskStoreLimit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewDiskWithLimit(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := s.Set(ctx, fmt.Sprintf("k%d", i), Entry{Body: []byte("v")}); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := os.ReadDir(dir)
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".json") {
			n++
		}
	}
	if n > 10 {
		t.Fatalf("disk store holds %d entries, cap is 10", n)
	}
	// The newest entry survives pruning.
	if _, err := s.Get(ctx, "k49"); err != nil {
		t.Fatalf("newest entry: %v", err)
	}
	// Reopening counts existing files, so the cap holds across restarts.
	s2, err := NewDiskWithLimit(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.(*diskStore).count; got != n {
		t.Fatalf("reopened count=%d want %d", got, n)
	}
}

func TestPageKey(t *testing.T) {
	if got, want := PageKey("GET", "/blog", "", "en"), Key("GET", "/blog", "en"); got != want {
		t.Fatalf("empty query: %q want %q", got, want)
	}
	if PageKey("GET", "/blog", "page=1", "en") == PageKey("GET", "/blog", "page=2", "en") {
		t.Fatal("different queries share a key")
	}
	if PageKey("GET", "/blog", "a=1&b=2", "en") != PageKey("HEAD", "/blog", "b=2&a=1", "en") {
		t.Fatal("parameter order or HEAD changed the key")
	}
	if PageKey("GET", "/blog", "q=%zz", "en") == PageKey("GET", "/blog", "", "en") {
		t.Fatal("malformed query collapsed into the bare path key")
	}
}

// cache.diskDir may point at a directory that holds other files.
func TestDiskClearKeepsForeignFiles(t *testing.T) {
	dir := t.TempDir()
	s, err := NewDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(t.Context(), "page:/a", Entry{Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.txt", "package.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 {
		t.Fatalf("left after Clear: %v, want the two foreign files", left)
	}
}
