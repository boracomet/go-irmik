// Package hmr watches the filesystem and notifies on template/route changes.
package hmr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Event is a simplified change notification.
type Event struct {
	Path string
	Op   string
}

// Options configures the watcher.
type Options struct {
	Dirs       []string
	Extensions []string // e.g. .html .yaml .go — empty = all
	// Match, when set, replaces Extensions. created reports a new file.
	Match    func(path string, created bool) bool
	Debounce time.Duration // default 150ms
}

func (o Options) match(path string, created bool) bool {
	if o.Match != nil {
		return o.Match(path, created)
	}
	return matchExt(path, o.Extensions)
}

const watchedOps = fsnotify.Create | fsnotify.Write | fsnotify.Remove | fsnotify.Rename

// Watch reports changes under opts.Dirs until ctx is cancelled. Directories
// created later are watched too, and missing ones are skipped.
//
// onChange runs on Watch's own goroutine, once per burst of changes, with the
// last event of the burst.
func Watch(ctx context.Context, opts Options, onChange func(Event)) error {
	if opts.Debounce <= 0 {
		opts.Debounce = 150 * time.Millisecond
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()

	for _, dir := range opts.Dirs {
		if dir == "" {
			continue
		}
		if _, err := addRecursive(w, dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("hmr: watch %s: %w", dir, err)
		}
	}

	var pending Event
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	notify := func(ev Event) {
		pending = ev
		timer.Reset(opts.Debounce)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			onChange(pending)
		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			// Usually a dropped event. Watching goes on.
			slog.Warn("hmr: watch", "err", err)
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if ev.Op&watchedOps == 0 {
				continue
			}
			created := ev.Has(fsnotify.Create)
			if created {
				if st, err := os.Stat(ev.Name); err == nil && st.IsDir() {
					// Files written before the watch started send no event.
					files, err := addRecursive(w, ev.Name)
					if err != nil {
						slog.Warn("hmr: watch new directory", "dir", ev.Name, "err", err)
					}
					for _, f := range files {
						if opts.match(f, true) {
							notify(Event{Path: f, Op: ev.Op.String()})
						}
					}
					continue
				}
			}
			if opts.match(ev.Name, created) {
				notify(Event{Path: ev.Name, Op: ev.Op.String()})
			}
		}
	}
}

func matchExt(name string, exts []string) bool {
	if len(exts) == 0 {
		return true
	}
	lower := strings.ToLower(name)
	for _, e := range exts {
		if strings.HasSuffix(lower, "."+strings.TrimPrefix(strings.ToLower(e), ".")) {
			return true
		}
	}
	return false
}

// skipDir reports directories that never hold watched sources.
func skipDir(name string) bool {
	switch name {
	case "node_modules", "vendor", "out":
		return true
	}
	return len(name) > 1 && name[0] == '.' && name != ".."
}

// addRecursive watches root and its subdirectories and returns the files in them.
func addRecursive(w *fsnotify.Watcher, root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, path)
			return nil
		}
		if path != root && skipDir(d.Name()) {
			return filepath.SkipDir
		}
		return w.Add(path)
	})
	return files, err
}
