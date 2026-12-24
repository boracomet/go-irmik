package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/boracomet/go-irmik/irmik/fsutil"
)

type diskStore struct {
	dir   string
	max   int
	mu    sync.Mutex
	count int // entry files on disk, kept in step by Set/Delete/Clear
}

type diskEntry struct {
	Body        []byte `json:"body"`
	ContentType string `json:"contentType"`
	ExpiresAt   int64  `json:"expiresAt"` // unix nano; 0 = none
	StaleAt     int64  `json:"staleAt"`
}

// NewDisk returns a filesystem-backed Store under dir (default .irmik/cache)
// holding at most DefaultMaxEntries.
func NewDisk(dir string) (Store, error) {
	return NewDiskWithLimit(dir, DefaultMaxEntries)
}

// NewDiskWithLimit is NewDisk with an entry cap. When a Set would go over it,
// expired entries are removed first, then the oldest-written ones, down to 90%
// of the cap. maxEntries <= 0 means DefaultMaxEntries.
func NewDiskWithLimit(dir string, maxEntries int) (Store, error) {
	if dir == "" {
		dir = ".irmik/cache"
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("cache disk mkdir: %w", err)
	}
	s := &diskStore{dir: dir, max: maxEntries}
	files, err := s.entryFiles()
	if err != nil {
		return nil, fmt.Errorf("cache disk read: %w", err)
	}
	s.count = len(files)
	return s, nil
}

// entryFiles lists the store's entry files (not temp files or directories).
func (s *diskStore) entryFiles() ([]os.DirEntry, error) {
	all, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, e := range all {
		if !e.IsDir() && entryName.MatchString(e.Name()) && !strings.HasSuffix(e.Name(), ".tmp") {
			out = append(out, e)
		}
	}
	return out, nil
}

// pruneLocked brings the store down to 90% of max: expired entries first,
// then the oldest by modification time.
func (s *diskStore) pruneLocked() {
	files, err := s.entryFiles()
	if err != nil {
		return
	}
	type fileAge struct {
		name string
		mod  time.Time
	}
	live := make([]fileAge, 0, len(files))
	for _, f := range files {
		p := filepath.Join(s.dir, f.Name())
		if data, err := os.ReadFile(p); err == nil {
			var de diskEntry
			if json.Unmarshal(data, &de) == nil && entryFromDisk(de).Expired() {
				_ = os.Remove(p)
				continue
			}
		}
		info, err := f.Info()
		if err != nil {
			continue
		}
		live = append(live, fileAge{name: f.Name(), mod: info.ModTime()})
	}
	target := s.max * 9 / 10
	if len(live) > target {
		sort.Slice(live, func(i, j int) bool { return live[i].mod.Before(live[j].mod) })
		for _, f := range live[:len(live)-target] {
			_ = os.Remove(filepath.Join(s.dir, f.name))
		}
		live = live[len(live)-target:]
	}
	s.count = len(live)
}

func (s *diskStore) path(key string) string {
	// Human-readable SafeFileName + short hash suffix to avoid collisions.
	sum := sha256.Sum256([]byte(key))
	short := hex.EncodeToString(sum[:8])
	safe := fsutil.SafeFileName(key)
	if len(safe) > 80 {
		safe = safe[:80]
	}
	return filepath.Join(s.dir, safe+"_"+short+".json")
}

func (s *diskStore) Get(_ context.Context, key string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path(key))
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, ErrMiss
		}
		return Entry{}, err
	}

	var de diskEntry
	if err := json.Unmarshal(data, &de); err != nil {
		return Entry{}, err
	}
	e := entryFromDisk(de)
	if e.Expired() {
		if os.Remove(s.path(key)) == nil {
			s.count--
		}
		return Entry{}, ErrMiss
	}
	return e, nil
}

func (s *diskStore) Set(_ context.Context, key string, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	de := diskFromEntry(entry)
	data, err := json.Marshal(de)
	if err != nil {
		return err
	}
	_, statErr := os.Stat(s.path(key))
	isNew := os.IsNotExist(statErr)
	if isNew && s.count >= s.max {
		s.pruneLocked()
	}
	tmp := s.path(key) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path(key)); err != nil {
		return err
	}
	if isNew {
		s.count++
	}
	return nil
}

func (s *diskStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(s.path(key))
	if err == nil {
		s.count--
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *diskStore) Clear(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() || !entryName.MatchString(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	files, err := s.entryFiles()
	s.count = len(files)
	return errors.Join(append(errs, err)...)
}

// entryName matches the files path creates. Nothing else in the directory is
// touched, so a wrong cache.diskDir does not cost the user their files.
var entryName = regexp.MustCompile(`_[0-9a-f]{16}\.json(\.tmp)?$`)

func (s *diskStore) Close() error { return nil }

func diskFromEntry(e Entry) diskEntry {
	de := diskEntry{
		Body:        e.Body,
		ContentType: e.ContentType,
	}
	if !e.ExpiresAt.IsZero() {
		de.ExpiresAt = e.ExpiresAt.UnixNano()
	}
	if !e.StaleAt.IsZero() {
		de.StaleAt = e.StaleAt.UnixNano()
	}
	return de
}

func entryFromDisk(de diskEntry) Entry {
	e := Entry{
		Body:        de.Body,
		ContentType: de.ContentType,
	}
	if de.ExpiresAt != 0 {
		e.ExpiresAt = unixNano(de.ExpiresAt)
	}
	if de.StaleAt != 0 {
		e.StaleAt = unixNano(de.StaleAt)
	}
	return e
}
