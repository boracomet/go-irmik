package irmik

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/boracomet/go-irmik/internal/build"
)

// exportEnv is set by `irmik build`, which runs the app's own program so that
// its loaders and template functions are used for the pages.
const exportEnv = "IRMIK_EXPORT"

func exporting() bool { return os.Getenv(exportEnv) == "1" }

// Exporting reports whether `irmik build` runs the app: Run then writes the
// pages and returns instead of serving. Skip what only a server needs, such as
// production credentials or queue workers.
func (a *App) Exporting() bool { return exporting() }

// ExportResult lists what Export did.
type ExportResult struct {
	// Wrote holds the written files.
	Wrote []string
	// Skipped holds the routes that were not exported, with the reason.
	Skipped []string
}

// Export renders every SSG, ISR, static and CSR route into Build.OutDir with
// the loaders passed to MountPages, copies Build.PublicDir there, and writes
// sitemap.xml and robots.txt. ISR pages also seed the cache.
//
// `irmik build` calls it through Run. Call it yourself for a custom build step.
func (a *App) Export(ctx context.Context) (ExportResult, error) {
	if a.Router == nil {
		return ExportResult{}, errors.New("irmik: export: call MountPages first")
	}
	res, err := build.Export(ctx, build.Options{
		Config:     a.Config,
		Router:     a.Router,
		Cache:      a.Cache,
		Paths:      a.paths,
		ContentDir: a.Config.Content.Dir,
		Plugins:    a.Plugins,
	})
	if err != nil {
		err = fmt.Errorf("irmik: export: %w", err)
	}
	return ExportResult(res), err
}

func (a *App) runExport(ctx context.Context) error {
	defer a.closeStores()
	res, err := a.Export(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("build: wrote %d file(s)\n", len(res.Wrote))
	for _, f := range res.Wrote {
		fmt.Println("  " + f)
	}
	for _, s := range res.Skipped {
		fmt.Println("  skip " + s)
	}
	return nil
}
