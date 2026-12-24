// Package storage defines a small object-storage interface with a local filesystem
// implementation. For S3-compatible backends, go get the nested module
// github.com/boracomet/go-irmik/irmik/storage/s3x so the AWS SDK is not part of
// a root `go get`.
package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotFound indicates the object does not exist.
var ErrNotFound = errors.New("storage: not found")

// Object holds metadata returned by Stat / Put.
type Object struct {
	Key         string
	Size        int64
	ContentType string
}

// Store is a minimal blob store.
type Store interface {
	Put(ctx context.Context, key string, r io.Reader, contentType string) (Object, error)
	Get(ctx context.Context, key string) (io.ReadCloser, Object, error)
	Delete(ctx context.Context, key string) error
	Stat(ctx context.Context, key string) (Object, error)
}

// Local is a filesystem-backed Store under Root.
type Local struct {
	Root string
}

// OpenLocal creates a Local store, ensuring Root exists.
func OpenLocal(root string) (*Local, error) {
	if root == "" {
		return nil, fmt.Errorf("storage: root is required")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &Local{Root: root}, nil
}

// typeSuffix marks the sidecar file that holds an object's content type.
const typeSuffix = ".ctype"

const defaultType = "application/octet-stream"

// open returns the store's root directory and key as a path inside it. os.Root
// refuses to leave the directory, also through symbolic links.
func (l *Local) open(ctx context.Context, key string) (*os.Root, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	name := filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(key), "/"))
	if !filepath.IsLocal(name) || name == "." || strings.HasSuffix(name, typeSuffix) || strings.HasSuffix(key, "/") {
		return nil, "", fmt.Errorf("storage: invalid key %q", key)
	}
	root, err := os.OpenRoot(l.Root)
	return root, filepath.Clean(name), err
}

// Put stores r under key. The object appears only once it is complete, so a
// reader never sees half of it and a failed Put keeps the old content.
func (l *Local) Put(ctx context.Context, key string, r io.Reader, contentType string) (Object, error) {
	root, name, err := l.open(ctx, key)
	if err != nil {
		return Object{}, err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return Object{}, err
	}
	if contentType == "" {
		contentType = defaultType
	}

	tmp := filepath.Join(filepath.Dir(name), ".tmp-"+rand.Text())
	n, err := writeFile(root, tmp, r)
	if err == nil {
		_, err = writeFile(root, name+typeSuffix, strings.NewReader(contentType))
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return Object{}, err
	}
	return Object{Key: key, Size: n, ContentType: contentType}, nil
}

func writeFile(root *os.Root, name string, r io.Reader) (int64, error) {
	f, err := root.Create(name)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	return n, errors.Join(err, f.Close())
}

// Get opens the object. The caller closes the reader.
func (l *Local) Get(ctx context.Context, key string) (io.ReadCloser, Object, error) {
	root, name, err := l.open(ctx, key)
	if err != nil {
		return nil, Object{}, err
	}
	defer func() { _ = root.Close() }()
	obj, err := stat(root, name, key)
	if err != nil {
		return nil, Object{}, err
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, Object{}, notFound(err)
	}
	return f, obj, nil
}

// Delete removes the object. It returns ErrNotFound when there is none.
func (l *Local) Delete(ctx context.Context, key string) error {
	root, name, err := l.open(ctx, key)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(name); err != nil {
		return notFound(err)
	}
	_ = root.Remove(name + typeSuffix)
	return nil
}

// Stat returns the object's metadata, or ErrNotFound.
func (l *Local) Stat(ctx context.Context, key string) (Object, error) {
	root, name, err := l.open(ctx, key)
	if err != nil {
		return Object{}, err
	}
	defer func() { _ = root.Close() }()
	return stat(root, name, key)
}

func stat(root *os.Root, name, key string) (Object, error) {
	info, err := root.Stat(name)
	if err != nil {
		return Object{}, notFound(err)
	}
	if info.IsDir() {
		return Object{}, ErrNotFound
	}
	ct := defaultType
	if b, err := root.ReadFile(name + typeSuffix); err == nil {
		ct = string(b)
	}
	return Object{Key: key, Size: info.Size(), ContentType: ct}, nil
}

func notFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return err
}
