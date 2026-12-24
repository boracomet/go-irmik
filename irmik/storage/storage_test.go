package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestLocalRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Put(ctx, "a/b.txt", bytes.NewReader([]byte("hi")), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if obj.Size != 2 || obj.ContentType != "text/plain" {
		t.Fatalf("obj = %+v", obj)
	}
	rc, got, err := s.Get(ctx, "a/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	data, _ := io.ReadAll(rc)
	if string(data) != "hi" || got.ContentType != "text/plain" {
		t.Fatalf("get = %q %+v", data, got)
	}
	if err := s.Delete(ctx, "a/b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "a/b.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stat after delete: %v", err)
	}
}

func TestLocalRejectsTraversal(t *testing.T) {
	s, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Put(context.Background(), "../x", bytes.NewReader([]byte("x")), "")
	if err == nil {
		t.Fatal("expected error")
	}
}

// A link inside the store must not lead out of it.
func TestLocalDoesNotFollowLinksOut(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	s, err := OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if rc, _, err := s.Get(t.Context(), "link/secret"); err == nil {
		_ = rc.Close()
		t.Error("read a file outside the store")
	}
	if _, err := s.Put(t.Context(), "link/new", strings.NewReader("x"), ""); err == nil {
		t.Error("wrote a file outside the store")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("file exists outside the store")
	}
}

func TestLocalFailedPutKeepsOldObject(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(t.Context(), "a", strings.NewReader("old"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	broken := io.MultiReader(strings.NewReader("new"), iotest.ErrReader(errors.New("connection lost")))
	if _, err := s.Put(t.Context(), "a", broken, "text/plain"); err == nil {
		t.Fatal("Put reported success")
	}
	rc, obj, err := s.Get(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	if b, _ := io.ReadAll(rc); string(b) != "old" || obj.Size != 3 {
		t.Errorf("object = %q (%d bytes), want the old one", b, obj.Size)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".tmp-*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
