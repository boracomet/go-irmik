// Package router discovers file-based app/ routes and binds them to Gin
// with SSR / SSG / ISR / Static / CSR handlers.
package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"github.com/boracomet/go-irmik/internal/httpx"
	"github.com/boracomet/go-irmik/irmik/cache"
	"github.com/boracomet/go-irmik/irmik/meta"
	"github.com/boracomet/go-irmik/irmik/middleware"
	"github.com/boracomet/go-irmik/irmik/render"
)

// Loader supplies per-request (or build-time) data for a route.
// Keyed by Gin path pattern (e.g. "/blog/:slug").
//
// ISR background revalidation clones the original GET (path, query, headers,
// params) onto a detached gin.Context and calls the same Loader. Loaders must
// be safe to re-run that way: do not depend on the live ResponseWriter, and
// treat missing session/auth gin keys as anonymous. Per-user ISR is unsupported.
// The build (App.Export) calls loaders the same way.
//
// Return ErrNotFound (or an error that wraps it) to answer 404. Any other error
// is logged and answered with a generic 500.
type Loader func(c *gin.Context) (any, error)

// ErrNotFound makes the router answer 404 when a Loader returns it. Errors of
// other packages work too when they have a "NotFound() bool" method, as
// content.NotFoundError does.
var ErrNotFound error = notFoundError{}

type notFoundError struct{}

func (notFoundError) Error() string  { return "router: not found" }
func (notFoundError) NotFound() bool { return true }

func isNotFound(err error) bool {
	nf, ok := errors.AsType[interface {
		error
		NotFound() bool
	}](err)
	return ok && nf.NotFound()
}

// revalidateTimeout bounds one background ISR render.
const revalidateTimeout = 30 * time.Second

// notFoundPage is the optional template under AppDir for 404 responses.
const notFoundPage = "not-found.html"

// Route is a discovered page route under app/.
type Route struct {
	// URLPath is the Gin route pattern, e.g. /blog/:slug.
	URLPath string
	// RelDir is the directory under app/ ("" for root), using slash separators.
	RelDir string
	// PageFile is the absolute path to page.html.
	PageFile string
	// LayoutFiles are absolute paths to layout.html from root → leaf.
	LayoutFiles []string
	// MetaFile is the absolute path to _meta.yaml if present.
	MetaFile string
	Meta     meta.PageMeta
}

// metaFile is the on-disk YAML shape for _meta.yaml.
type metaFile struct {
	Mode       string `yaml:"mode"`
	Revalidate string `yaml:"revalidate"`
	Canonical  string `yaml:"canonical"`
	Robots     string `yaml:"robots"`
	Sitemap    *bool  `yaml:"sitemap"`
	NoIndex    bool   `yaml:"noIndex"`
}

// FilePathToGin converts an app-relative directory path to a Gin URL pattern.
// Dynamic segments: [slug] → :slug, [...slug] → *slug.
func FilePathToGin(relDir string) string {
	relDir = filepath.ToSlash(strings.Trim(relDir, "/"))
	if relDir == "" || relDir == "." {
		return "/"
	}
	parts := strings.Split(relDir, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		// Skip Next-style private folders and route groups: _foo, (group)
		if strings.HasPrefix(p, "_") {
			continue
		}
		if strings.HasPrefix(p, "(") && strings.HasSuffix(p, ")") {
			continue
		}
		if strings.HasPrefix(p, "[") && strings.HasSuffix(p, "]") {
			inner := p[1 : len(p)-1]
			if after, ok := strings.CutPrefix(inner, "..."); ok {
				out = append(out, "*"+after)
			} else {
				out = append(out, ":"+inner)
			}
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return "/"
	}
	return "/" + strings.Join(out, "/")
}

// Discover walks appDir for page.html files and returns routes.
func Discover(appDir string) ([]Route, error) {
	appDir = filepath.Clean(appDir)
	info, err := os.Stat(appDir)
	if err != nil {
		return nil, fmt.Errorf("router: app dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("router: app dir is not a directory: %s", appDir)
	}

	var routes []Route
	err = filepath.WalkDir(appDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := d.Name()
			if base == "node_modules" || base == ".git" || strings.HasPrefix(base, "_") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != "page.html" {
			return nil
		}
		dir := filepath.Dir(path)
		rel, err := filepath.Rel(appDir, dir)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = ""
		}
		urlPath := FilePathToGin(rel)
		metaPath := filepath.Join(dir, "_meta.yaml")
		pageMeta := meta.Default()
		metaFilePath := ""
		if _, err := os.Stat(metaPath); err == nil {
			m, err := loadMeta(metaPath)
			if err != nil {
				return fmt.Errorf("router: meta %s: %w", metaPath, err)
			}
			pageMeta = m
			metaFilePath = metaPath
		}
		routes = append(routes, Route{
			URLPath:     urlPath,
			RelDir:      filepath.ToSlash(rel),
			PageFile:    path,
			LayoutFiles: collectLayouts(appDir, dir),
			MetaFile:    metaFilePath,
			Meta:        pageMeta,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return routes, nil
}

func loadMeta(path string) (meta.PageMeta, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return meta.PageMeta{}, err
	}
	var mf metaFile
	if err := yaml.Unmarshal(b, &mf); err != nil {
		return meta.PageMeta{}, err
	}
	pageMeta := meta.Default()
	if mf.Mode != "" {
		pageMeta.Mode = meta.Mode(strings.ToLower(strings.TrimSpace(mf.Mode)))
	}
	if mf.Revalidate != "" {
		d, err := time.ParseDuration(mf.Revalidate)
		if err != nil {
			return meta.PageMeta{}, fmt.Errorf("revalidate: %w", err)
		}
		pageMeta.Revalidate = d
	}
	pageMeta.Canonical = mf.Canonical
	pageMeta.Robots = mf.Robots
	pageMeta.NoIndex = mf.NoIndex
	if mf.Sitemap != nil {
		pageMeta.Sitemap = *mf.Sitemap
	}
	return pageMeta, nil
}

// collectLayouts returns layout.html paths from app root down to pageDir (root first).
func collectLayouts(appDir, pageDir string) []string {
	appDir = filepath.Clean(appDir)
	pageDir = filepath.Clean(pageDir)

	var dirs []string
	cur := pageDir
	for {
		dirs = append(dirs, cur)
		if cur == appDir {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	slices.Reverse(dirs) // leaf → root becomes root → leaf

	var layouts []string
	for _, d := range dirs {
		lp := filepath.Join(d, "layout.html")
		if st, err := os.Stat(lp); err == nil && !st.IsDir() {
			layouts = append(layouts, lp)
		}
	}
	return layouts
}

// Options configures router mounting.
type Options struct {
	AppDir    string
	OutDir    string
	PublicDir string
	Locale    string
	Cache     cache.Store
	Renderer  *render.Engine
	Loaders   map[string]Loader
	StaticFS  http.FileSystem // optional override for public/
}

// Router holds discovered routes and serves them.
type Router struct {
	opts   Options
	engine *gin.Engine // set by Mount; background renders need one for their context

	mu       sync.RWMutex // guards routes, opts.Loaders and inflight
	routes   []Route
	inflight map[string]time.Time // ISR key → start of the running revalidation
}

// New discovers routes but does not bind Gin yet.
func New(opts Options) (*Router, error) {
	if opts.AppDir == "" {
		opts.AppDir = "app"
	}
	if opts.Locale == "" {
		opts.Locale = "en"
	}
	loaders := make(map[string]Loader, len(opts.Loaders))
	maps.Copy(loaders, opts.Loaders)
	opts.Loaders = loaders
	routes, err := Discover(opts.AppDir)
	if err != nil {
		return nil, err
	}
	return &Router{
		opts:     opts,
		routes:   routes,
		inflight: map[string]time.Time{},
	}, nil
}

// Routes returns discovered routes.
func (r *Router) Routes() []Route {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.routes)
}

// current returns the latest version of rt. Reload in development replaces the
// route list, so a changed _meta.yaml or a new layout applies without a restart.
func (r *Router) current(rt Route) Route {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, cand := range r.routes {
		if cand.URLPath == rt.URLPath {
			return cand
		}
	}
	return rt
}

func (r *Router) loader(pattern string) Loader {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.opts.Loaders[pattern]
}

// RegisterLoader attaches a data loader for a Gin path pattern.
func (r *Router) RegisterLoader(pattern string, loader Loader) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.opts.Loaders[pattern] = loader
}

// Mount registers GET and HEAD handlers for all discovered routes on engine.
// Files in PublicDir are served under /public and, when no route matches, at
// the site root.
//
// When AppDir has a not-found.html, it also becomes the engine's NoRoute page;
// call engine.NoRoute after Mount to use your own handler.
func (r *Router) Mount(engine *gin.Engine) {
	r.engine = engine
	// Serve public/ and out/ static assets when configured.
	if r.opts.PublicDir != "" {
		if st, err := os.Stat(r.opts.PublicDir); err == nil && st.IsDir() {
			engine.StaticFS("/public", gin.Dir(r.opts.PublicDir, false))
		}
	}

	engine.Use(r.serveRootFile)

	for _, rt := range r.Routes() {
		h := r.handler(rt)
		engine.GET(rt.URLPath, h)
		engine.HEAD(rt.URLPath, h)
	}
	if _, ok := r.notFoundFile(); ok {
		engine.NoRoute(r.serveNotFound)
	}
}

// serveRootFile answers paths that no route matches with a file from PublicDir
// or OutDir: /favicon.ico or /style.css from public/, /sitemap.xml and
// /robots.txt from the build. The build copies public/ to the root of OutDir, so
// the same URLs work when OutDir is hosted without Go.
func (r *Router) serveRootFile(c *gin.Context) {
	m := c.Request.Method
	if c.FullPath() != "" || (m != http.MethodGet && m != http.MethodHead) {
		return
	}
	p := c.Request.URL.Path
	if strings.HasSuffix(p, ".html") || strings.Contains(p, "/.") && !strings.HasPrefix(p, "/.well-known/") {
		return
	}
	for _, dir := range []string{r.opts.PublicDir, r.opts.OutDir} {
		if dir == "" {
			continue
		}
		file, ok := safeJoin(dir, p)
		if !ok {
			return
		}
		if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() {
			c.File(file)
			c.Abort()
			return
		}
	}
}

func (r *Router) notFoundFile() (string, bool) {
	p := filepath.Join(r.opts.AppDir, notFoundPage)
	st, err := os.Stat(p)
	return p, err == nil && !st.IsDir()
}

// serveNotFound writes the 404 page: app/not-found.html inside the root layout
// for browsers, plain text otherwise.
func (r *Router) serveNotFound(c *gin.Context) {
	page, ok := r.notFoundFile()
	if ok && r.opts.Renderer != nil && c.NegotiateFormat(gin.MIMEHTML, gin.MIMEPlain, gin.MIMEJSON) == gin.MIMEHTML {
		body, err := r.opts.Renderer.RenderToBytes(page, collectLayouts(r.opts.AppDir, r.opts.AppDir), render.Data{
			Meta: meta.PageMeta{Mode: meta.ModeSSR, NoIndex: true},
			Path: c.Request.URL.Path,
		})
		if err == nil {
			writeHTML(c, http.StatusNotFound, htmlType, body)
			return
		}
		slog.Error("irmik: render not-found page", "err", err)
	}
	c.String(http.StatusNotFound, "404 page not found")
}

const htmlType = "text/html; charset=utf-8"

func (r *Router) handler(mounted Route) gin.HandlerFunc {
	return func(c *gin.Context) {
		rt := r.current(mounted)
		switch rt.Meta.Mode {
		case meta.ModeStatic:
			r.serveStatic(c, rt)
		case meta.ModeSSG:
			r.serveSSG(c, rt)
		case meta.ModeISR:
			r.serveISR(c, rt)
		default: // SSR, and CSR: its page.html is a thin shell with islands
			r.serveSSR(c, rt)
		}
	}
}

func (r *Router) serveSSR(c *gin.Context, rt Route) {
	body, err := r.renderRoute(c, rt)
	if err != nil {
		r.renderFail(c, err)
		return
	}
	writeHTML(c, http.StatusOK, htmlType, body)
}

func (r *Router) serveStatic(c *gin.Context, rt Route) {
	if r.serveBuilt(c) {
		return
	}
	// Fallback: public mirror or live render.
	if r.opts.PublicDir != "" {
		if cand, ok := safeJoin(r.opts.PublicDir, staticRel(c)); ok {
			if raw, err := os.ReadFile(cand); err == nil {
				writeTaggedHTML(c, raw, htmlType)
				return
			}
		}
	}
	r.serveSSR(c, rt)
}

// serveBuilt answers with the file `irmik build` wrote to OutDir, if any.
func (r *Router) serveBuilt(c *gin.Context) bool {
	file := r.outFileFor(c)
	if file == "" {
		return false
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	writeTaggedHTML(c, raw, htmlType)
	return true
}

func (r *Router) serveSSG(c *gin.Context, rt Route) {
	if r.serveBuilt(c) {
		return
	}
	// Fallback to live render when out/ missing (e.g. before first build).
	r.serveSSR(c, rt)
}

func (r *Router) serveISR(c *gin.Context, rt Route) {
	if r.opts.Cache == nil {
		r.serveSSR(c, rt)
		return
	}
	// The query is part of the key: loaders may read it (?page=2), and a
	// path-only key would serve one query's page for every other query.
	key := cache.PageKey(http.MethodGet, c.Request.URL.Path, c.Request.URL.RawQuery, r.opts.Locale)
	ctx := c.Request.Context()
	entry, err := r.opts.Cache.Get(ctx, key)
	switch {
	case err == nil && !entry.Expired():
		status := "HIT"
		if entry.Stale() {
			status = "STALE"
			r.revalidateAsync(key, rt, c)
		}
		writeCachedHTML(c, entry.Body, contentType(entry), status)
		return
	case err == nil && entry.Expired():
		// Fall through to render; optionally still serve stale briefly.
		if len(entry.Body) > 0 {
			writeCachedHTML(c, entry.Body, contentType(entry), "STALE")
			r.revalidateAsync(key, rt, c)
			return
		}
	case !errors.Is(err, cache.ErrMiss):
		slog.Warn("irmik: isr cache read", "err", err, "path", c.Request.URL.Path)
		r.serveSSR(c, rt)
		return
	}

	body, err := r.renderRoute(c, rt)
	if err != nil {
		r.renderFail(c, err)
		return
	}
	if err := r.opts.Cache.Set(ctx, key, r.isrEntry(body, rt.Meta.Revalidate)); err != nil {
		slog.Warn("irmik: isr cache write", "err", err, "path", c.Request.URL.Path)
	}
	writeCachedHTML(c, body, htmlType, "MISS")
}

// writeCachedHTML is writeTaggedHTML plus the X-Cache status.
func writeCachedHTML(c *gin.Context, body []byte, ct, cacheStatus string) {
	c.Header("X-Cache", cacheStatus)
	writeTaggedHTML(c, body, ct)
}

// writeTaggedHTML sets a weak ETag and honors If-None-Match → 304.
func writeTaggedHTML(c *gin.Context, body []byte, ct string) {
	etag := weakETag(body)
	c.Header("ETag", etag)
	if httpx.ETagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	writeHTML(c, http.StatusOK, ct, body)
}

func writeHTML(c *gin.Context, status int, ct string, body []byte) {
	c.Header("Content-Type", ct)
	c.Header("Content-Length", strconv.Itoa(len(body)))
	if c.Request.Method == http.MethodHead {
		c.Status(status)
		return
	}
	c.Data(status, ct, body)
}

func (r *Router) renderFail(c *gin.Context, err error) {
	if isNotFound(err) {
		r.serveNotFound(c)
		return
	}
	rid := middleware.GetRequestID(c)
	slog.Error("irmik: render error",
		"err", err,
		"path", c.Request.URL.Path,
		"request_id", rid,
	)
	c.Header("Content-Type", "text/plain; charset=utf-8")
	if rid != "" {
		c.Header("X-Request-ID", rid)
	}
	c.String(http.StatusInternalServerError, "internal server error")
}

func weakETag(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf(`W/"%x"`, sum[:8])
}

func (r *Router) isrEntry(body []byte, revalidate time.Duration) cache.Entry {
	if revalidate <= 0 {
		revalidate = 60 * time.Second
	}
	now := time.Now()
	return cache.Entry{
		Body:        bytes.Clone(body),
		ContentType: htmlType,
		StaleAt:     now.Add(revalidate),
		ExpiresAt:   now.Add(revalidate * 2), // soft expiry after 2× TTL
	}
}

// revalidateAsync re-renders a stale page in the background. One render per key
// runs at a time. A render that ignores its context and outlives
// revalidateTimeout no longer blocks the next attempt.
func (r *Router) revalidateAsync(key string, rt Route, src *gin.Context) {
	start := time.Now()
	r.mu.Lock()
	if began, busy := r.inflight[key]; busy && start.Sub(began) < revalidateTimeout {
		r.mu.Unlock()
		return
	}
	r.inflight[key] = start
	r.mu.Unlock()

	// Same URL, query, headers and params as the live GET, without its
	// ResponseWriter or its soon-cancelled context.
	ctx, cancel := context.WithTimeout(context.Background(), revalidateTimeout)
	req := src.Request.Clone(ctx)
	req.Method = http.MethodGet
	params := slices.Clone(src.Params)

	go func() {
		defer cancel()
		defer func() {
			// No recovery middleware here: a loader panic would end the process.
			if p := recover(); p != nil {
				slog.Error("irmik: isr revalidate panic", "panic", p, "path", req.URL.Path, "stack", string(debug.Stack()))
			}
			r.mu.Lock()
			if r.inflight[key].Equal(start) {
				delete(r.inflight, key)
			}
			r.mu.Unlock()
		}()
		body, err := r.renderDetached(req, params, rt)
		switch {
		case isNotFound(err):
			err = r.opts.Cache.Delete(ctx, key) // the page is gone; stop serving it
		case err == nil:
			err = r.opts.Cache.Set(ctx, key, r.isrEntry(body, rt.Meta.Revalidate))
		}
		if err != nil {
			slog.Error("irmik: isr revalidate", "err", err, "path", req.URL.Path)
		}
	}()
}

// renderDetached renders rt for req outside of a live request.
func (r *Router) renderDetached(req *http.Request, params gin.Params, rt Route) ([]byte, error) {
	engine := r.engine
	if engine == nil { // not mounted, as in a build
		engine = gin.New()
	}
	c := gin.CreateTestContextOnly(&discardWriter{}, engine)
	c.Request = req
	c.Params = params
	return r.renderRoute(c, rt)
}

// RenderPath renders rt for a concrete path with its loader, as a GET request
// for that path would. The build uses it to export pages.
func (r *Router) RenderPath(ctx context.Context, rt Route, urlPath string, params map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, (&url.URL{Path: urlPath}).EscapedPath(), nil)
	if err != nil {
		return nil, err
	}
	ps := make(gin.Params, 0, len(params))
	for k, v := range params {
		ps = append(ps, gin.Param{Key: k, Value: v})
	}
	return r.renderDetached(req, ps, rt)
}

// discardWriter is the ResponseWriter of detached renders.
type discardWriter struct{ h http.Header }

func (w *discardWriter) Header() http.Header {
	if w.h == nil {
		w.h = http.Header{}
	}
	return w.h
}
func (*discardWriter) Write(b []byte) (int, error) { return len(b), nil }
func (*discardWriter) WriteHeader(int)             {}

func (r *Router) renderRoute(c *gin.Context, rt Route) ([]byte, error) {
	if r.opts.Renderer == nil {
		return nil, fmt.Errorf("router: renderer is nil")
	}
	var data any
	if loader := r.loader(rt.URLPath); loader != nil {
		var err error
		data, err = loader(c)
		if err != nil {
			return nil, err
		}
	}
	params := map[string]string{}
	for _, p := range c.Params {
		params[p.Key] = p.Value
	}
	return r.opts.Renderer.RenderToBytes(rt.PageFile, rt.LayoutFiles, render.Data{
		Meta:   rt.Meta,
		Data:   data,
		Params: params,
		Path:   c.Request.URL.Path,
	})
}

func (r *Router) outFileFor(c *gin.Context) string {
	if r.opts.OutDir == "" {
		return ""
	}
	rel := staticRel(c)
	// Prefer path/index.html for directories.
	rels := []string{rel}
	if !strings.HasSuffix(rel, ".html") {
		rels = append(rels, rel+"/index.html", rel+".html")
	}
	for _, cr := range rels {
		cand, ok := safeJoin(r.opts.OutDir, cr)
		if !ok {
			return ""
		}
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// safeJoin resolves the URL path rel under root and reports false when the
// result would leave root. The request path is attacker-controlled: catch-all
// routes ([...slug]) match decoded paths such as /docs/../../etc/passwd, and
// filepath.Join alone would happily resolve them outside root.
func safeJoin(root, rel string) (string, bool) {
	if strings.ContainsAny(rel, "\\\x00") {
		return "", false
	}
	cleaned := path.Clean("/" + rel)
	if cleaned == "/" {
		return "", false
	}
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
	back, err := filepath.Rel(root, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}

func staticRel(c *gin.Context) string {
	if p := c.Request.URL.Path; p != "" && p != "/" {
		return p
	}
	return "/index.html"
}

func contentType(e cache.Entry) string {
	if e.ContentType != "" {
		return e.ContentType
	}
	return htmlType
}
