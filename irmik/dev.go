package irmik

import (
	"context"
	"log/slog"

	"github.com/boracomet/go-irmik/internal/hmr"
)

// watchTemplates reloads pages and templates when they change on disk and
// tells open browser tabs to refresh.
func (a *App) watchTemplates(ctx context.Context) {
	err := hmr.Watch(ctx, hmr.Options{
		Dirs:       []string{a.Config.Build.AppDir, a.Config.Build.Templates, a.Config.Content.Dir, a.Config.Build.PublicDir},
		Extensions: []string{".html", ".yaml", ".yml", ".md", ".css", ".js"},
	}, func(ev hmr.Event) {
		if err := a.RemountPages(); err != nil {
			slog.Error("irmik: reload", "file", ev.Path, "err", err)
			if a.Devtools != nil {
				a.Devtools.Report("template", err.Error())
			}
			return
		}
		slog.Info("irmik: reloaded", "file", ev.Path)
		if a.Devtools != nil {
			a.Devtools.Reload(ev.Path)
		}
	})
	if err != nil {
		slog.Warn("irmik: live reload is off", "err", err)
	}
}
