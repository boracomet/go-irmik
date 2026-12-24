// Package build pre-renders SSG / ISR / Static / CSR routes into out/.
package build

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/boracomet/go-irmik/irmik/cache"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/content"
	"github.com/boracomet/go-irmik/irmik/fsutil"
	"github.com/boracomet/go-irmik/irmik/meta"
	"github.com/boracomet/go-irmik/irmik/plugin"
	"github.com/boracomet/go-irmik/irmik/router"
	"github.com/boracomet/go-irmik/irmik/seo"
)

// PathParamsFunc returns concrete param sets for dynamic routes at build time.
// Example: for "/blog/:slug" return []{{"slug": "hello"}, {"slug": "world"}}.
type PathParamsFunc func(rt router.Route) ([]map[string]string, error)

// Options configures a static/ISR export.
type Options struct {
	Config config.Config
	// Router supplies the routes and renders them with the app's own loaders.
	Router *router.Router
	Cache  cache.Store // optional: seed ISR entries
	// Paths resolves dynamic segments. When nil and ContentDir is set,
	// ContentPaths is used.
	Paths PathParamsFunc
	// ContentDir enables automatic :slug expansion from Markdown collections.
	ContentDir string
	// Plugins run before_build / after_build when non-nil.
	Plugins *plugin.Registry
}

// Result summarizes the export.
type Result struct {
	Wrote   []string
	Skipped []string
}

// Export writes pre-rendered HTML for SSG/ISR/Static/CSR routes.
func Export(ctx context.Context, opts Options) (Result, error) {
	cfg := opts.Config
	if opts.Router == nil {
		return Result{}, errors.New("no pages mounted")
	}
	if cfg.Build.OutDir == "" {
		cfg.Build.OutDir = "out"
	}
	if opts.ContentDir == "" {
		opts.ContentDir = cfg.Content.Dir
	}

	pc := plugin.NewContext(ctx)
	if opts.Plugins != nil {
		if err := opts.Plugins.Run(plugin.HookBeforeBuild, pc); err != nil {
			return Result{}, fmt.Errorf("before_build: %w", err)
		}
	}
	if err := fsutil.EnsureDir(cfg.Build.OutDir); err != nil {
		return Result{}, err
	}

	// Copy public/ into out/ when present.
	if cfg.Build.PublicDir != "" {
		if err := copyDir(cfg.Build.PublicDir, cfg.Build.OutDir); err != nil && !os.IsNotExist(err) {
			return Result{}, fmt.Errorf("copy public: %w", err)
		}
	}

	pathsFn := opts.Paths
	if pathsFn == nil && opts.ContentDir != "" {
		pathsFn = ContentPaths(opts.ContentDir)
	}

	var res Result
	var sitemapEntries []seo.URLEntry
	for _, rt := range opts.Router.Routes() {
		switch rt.Meta.Mode {
		case meta.ModeSSG, meta.ModeISR, meta.ModeStatic, meta.ModeCSR:
			// export
		case meta.ModeSSR:
			res.Skipped = append(res.Skipped, rt.URLPath+" (ssr)")
			if rt.Meta.Sitemap && !rt.Meta.NoIndex && !isDynamic(rt) {
				sitemapEntries = append(sitemapEntries, seo.URLEntry{Loc: rt.URLPath})
			}
			continue
		default:
			res.Skipped = append(res.Skipped, rt.URLPath+" ("+string(rt.Meta.Mode)+")")
			continue
		}

		paramSets, err := expandParams(rt, pathsFn)
		if err != nil {
			return res, err
		}
		if paramSets == nil {
			res.Skipped = append(res.Skipped, rt.URLPath+" (dynamic: no Paths provider)")
			continue
		}
		for _, params := range paramSets {
			outPath, reqPath := outPaths(cfg.Build.OutDir, rt, params)
			body, err := opts.Router.RenderPath(ctx, rt, reqPath, params)
			if err != nil {
				return res, fmt.Errorf("render %s: %w", reqPath, err)
			}
			if err := fsutil.EnsureDir(filepath.Dir(outPath)); err != nil {
				return res, err
			}
			if err := os.WriteFile(outPath, body, 0o644); err != nil {
				return res, err
			}
			res.Wrote = append(res.Wrote, outPath)

			if rt.Meta.Sitemap && !rt.Meta.NoIndex {
				sitemapEntries = append(sitemapEntries, seo.URLEntry{Loc: (&url.URL{Path: reqPath}).EscapedPath()})
			}

			// Seed ISR cache for runtime stale-while-revalidate.
			if rt.Meta.Mode == meta.ModeISR && opts.Cache != nil {
				revalidate := rt.Meta.Revalidate
				if revalidate <= 0 {
					revalidate = cfg.Cache.TTL
				}
				if revalidate <= 0 {
					revalidate = 60 * time.Second
				}
				now := time.Now()
				locale := cfg.I18n.DefaultLocale
				if locale == "" {
					locale = "en"
				}
				key := cache.Key("GET", reqPath, locale)
				if err := opts.Cache.Set(ctx, key, cache.Entry{
					Body:        body,
					ContentType: "text/html; charset=utf-8",
					StaleAt:     now.Add(revalidate),
					ExpiresAt:   now.Add(revalidate * 2),
				}); err != nil {
					return res, fmt.Errorf("seed cache for %s: %w", reqPath, err)
				}
			}
		}
	}

	if cfg.SEO.GenerateSitemap {
		if err := DefaultSitemap(cfg.Build.OutDir, cfg, sitemapEntries); err != nil {
			return res, fmt.Errorf("sitemap: %w", err)
		}
		res.Wrote = append(res.Wrote,
			filepath.Join(cfg.Build.OutDir, "sitemap.xml"),
			filepath.Join(cfg.Build.OutDir, "robots.txt"),
		)
	}

	if opts.Plugins != nil {
		if err := opts.Plugins.Run(plugin.HookAfterBuild, pc); err != nil {
			return res, fmt.Errorf("after_build: %w", err)
		}
	}
	return res, nil
}

// ContentPaths returns a PathParamsFunc that expands :slug (and similar) from
// Markdown collections under contentDir. Heuristic: /blog/:slug → posts collection;
// otherwise uses the first path segment as the collection name.
func ContentPaths(contentDir string) PathParamsFunc {
	var store *content.Store
	var loadErr error
	ensure := func() (*content.Store, error) {
		if store != nil || loadErr != nil {
			return store, loadErr
		}
		store, loadErr = content.Load(contentDir)
		return store, loadErr
	}
	return func(rt router.Route) ([]map[string]string, error) {
		s, err := ensure()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		param := dynamicParam(rt.URLPath)
		if param == "" {
			return []map[string]string{{}}, nil
		}
		collection := guessCollection(rt.URLPath)
		entries, err := s.List(collection)
		if err != nil {
			// Try "posts" as a blog fallback.
			if collection != "posts" {
				entries, err = s.List("posts")
			}
			if err != nil {
				return nil, nil // skip rather than fail the whole build
			}
		}
		out := make([]map[string]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, map[string]string{param: e.Slug})
		}
		return out, nil
	}
}

func guessCollection(urlPath string) string {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) == 0 {
		return "posts"
	}
	seg := parts[0]
	switch seg {
	case "blog", "posts", "articles":
		return "posts"
	default:
		return seg
	}
}

func dynamicParam(urlPath string) string {
	for p := range strings.SplitSeq(urlPath, "/") {
		if after, ok := strings.CutPrefix(p, ":"); ok {
			return after
		}
		if after, ok := strings.CutPrefix(p, "*"); ok {
			return after
		}
	}
	return ""
}

// DefaultSitemap writes sitemap.xml and robots.txt using the seo package.
func DefaultSitemap(outDir string, cfg config.Config, entries []seo.URLEntry) error {
	xml, err := seo.SitemapXML(cfg.App.BaseURL, entries)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "sitemap.xml"), xml, 0o644); err != nil {
		return err
	}
	robots := seo.RobotsTxt(cfg.App.BaseURL, cfg.SEO.GenerateSitemap)
	return os.WriteFile(filepath.Join(outDir, "robots.txt"), []byte(robots), 0o644)
}

func isDynamic(rt router.Route) bool { return strings.ContainsAny(rt.URLPath, ":*") }

func expandParams(rt router.Route, paths PathParamsFunc) ([]map[string]string, error) {
	if !isDynamic(rt) {
		return []map[string]string{{}}, nil
	}
	if paths == nil {
		return nil, nil // skip dynamic without param provider
	}
	return paths(rt)
}

func outPaths(outDir string, rt router.Route, params map[string]string) (filePath, reqPath string) {
	reqPath = materializePath(rt.URLPath, params)
	if reqPath == "/" {
		return filepath.Join(outDir, "index.html"), "/"
	}
	// /about → out/about/index.html — path segments are already URL-safe;
	// use SafeFileName only for the final segment when it could contain odd chars.
	rel := strings.TrimPrefix(reqPath, "/")
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = fsutil.SafeFileName(p)
	}
	safeRel := strings.Join(parts, string(filepath.Separator))
	return filepath.Join(outDir, safeRel, "index.html"), reqPath
}

func materializePath(pattern string, params map[string]string) string {
	if pattern == "/" {
		return "/"
	}
	parts := strings.Split(strings.Trim(pattern, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if after, ok := strings.CutPrefix(p, ":"); ok {
			key := after
			out = append(out, params[key])
			continue
		}
		if after, ok := strings.CutPrefix(p, "*"); ok {
			key := after
			out = append(out, params[key])
			continue
		}
		out = append(out, p)
	}
	return "/" + strings.Join(out, "/")
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
