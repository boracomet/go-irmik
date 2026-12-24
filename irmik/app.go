package irmik

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/auth"
	"github.com/boracomet/go-irmik/irmik/cache"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/devtools"
	"github.com/boracomet/go-irmik/irmik/health"
	"github.com/boracomet/go-irmik/irmik/island"
	"github.com/boracomet/go-irmik/irmik/lifecycle"
	"github.com/boracomet/go-irmik/irmik/middleware"
	"github.com/boracomet/go-irmik/irmik/plugin"
	"github.com/boracomet/go-irmik/irmik/render"
	"github.com/boracomet/go-irmik/irmik/router"
	"github.com/boracomet/go-irmik/irmik/session"
	"github.com/boracomet/go-irmik/irmik/tmplfunc"
)

// App is the Irmik application root: Gin engine, cache, and plugin registry.
type App struct {
	Config   config.Config
	Engine   *gin.Engine
	Cache    cache.Store
	Plugins  *plugin.Registry
	Router   *router.Router
	Renderer *render.Engine
	Islands  *island.Manager
	// Sessions is optional cookie session manager (EnableSessions).
	Sessions *session.Manager
	// Auth is optional authenticator (EnableAuth); JWT + session helpers.
	Auth *auth.Authenticator
	// Devtools is the development overlay (nil outside development).
	Devtools *devtools.Dev

	paths         func(router.Route) ([]map[string]string, error)
	ready         atomic.Bool
	readyChecks   *health.Registry
	srv           atomic.Pointer[http.Server]
	secureHeaders atomic.Pointer[middleware.SecureHeadersConfig]
}

// MountOptions configures file-based page mounting.
type MountOptions struct {
	Loaders map[string]router.Loader
	// Funcs are extra template helpers (SEO, etc.).
	Funcs template.FuncMap
	// SkipIslands disables automatic island.FromConfig wiring.
	SkipIslands bool
	// Paths lists the parameter sets of a dynamic route for the build, for
	// example {{"slug": "a"}, {"slug": "b"}} for /blog/:slug. Nil expands routes
	// from the Markdown collections in Content.Dir.
	Paths func(rt router.Route) ([]map[string]string, error)
}

// New constructs an App from cfg: Gin engine, default middleware, health
// routes, cache store, and an empty plugin registry.
func New(cfg config.Config) (*App, error) {
	if exporting() {
		// A build renders pages and exits. It signs nothing, so CI does not need
		// the production secret.
		cfg.App.Env = "production"
	} else if !cfg.IsDev() && cfg.Auth.JWTSecret != "" && weakSecret(cfg.Auth.JWTSecret) {
		return nil, errWeakSecret
	}
	if cfg.IsDev() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	store, err := cache.New(cache.Options{
		Driver:     cfg.Cache.Driver,
		TTL:        cfg.Cache.TTL,
		DiskDir:    cfg.Cache.DiskDir,
		RedisURL:   cfg.Cache.RedisURL,
		MaxEntries: cfg.Cache.MaxEntries,
	})
	if err != nil {
		return nil, fmt.Errorf("irmik: cache: %w", err)
	}

	engine := gin.New()
	app := &App{
		Config:      cfg,
		Engine:      engine,
		Cache:       store,
		Plugins:     plugin.NewRegistry(),
		readyChecks: health.New(),
	}

	if cfg.IsDev() {
		app.Devtools = devtools.New(devtools.Options{
			Info: func() devtools.Snapshot { return devSnapshot(app) },
		})
		engine.Use(app.Devtools.Inject())
	}

	engine.Use(middleware.Recovery(), middleware.RequestID())

	// Cheap baseline headers are on by default; rate limit stays opt-in.
	sec := middleware.DefaultSecureHeaders()
	if !cfg.IsDev() {
		sec.HSTSMaxAge = 31536000
		sec.HSTSIncludeSubdomains = true
		sec.FrameAncestors = "'none'"
	}
	app.secureHeaders.Store(&sec)
	engine.Use(middleware.SecureHeadersFunc(func() middleware.SecureHeadersConfig {
		if p := app.secureHeaders.Load(); p != nil {
			return *p
		}
		return middleware.DefaultSecureHeaders()
	}))

	if len(cfg.Server.TrustedProxies) > 0 {
		if err := engine.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
			return nil, fmt.Errorf("irmik: trustedProxies: %w", err)
		}
	} else if !cfg.IsDev() {
		if err := engine.SetTrustedProxies(nil); err != nil {
			return nil, fmt.Errorf("irmik: disable trusted proxies: %w", err)
		}
	}

	if app.Devtools != nil {
		app.Devtools.Mount(engine)
	}

	middleware.HealthWith(engine, middleware.HealthConfig{
		Ready:  app.lifecycleReady,
		Checks: app.readyChecks,
	})
	return app, nil
}

const minJWTSecretLen = 32

var errWeakSecret = errors.New("irmik: auth.jwtSecret must be at least 32 characters and not a demo value outside development")

func weakSecret(secret string) bool {
	s := strings.TrimSpace(secret)
	switch s {
	case "", "dev-only-change-me-jwt-secret-32b", "change-me", "secret", "password123":
		return true
	}
	return len(s) < minJWTSecretLen
}

// EnableSecureDefaults turns on admin-oriented protections beyond baseline headers:
// global in-memory rate limiting. Pair with csrf.Middleware for browser form/admin UIs.
// Headers are already applied in New; production also gets HSTS.
func (a *App) EnableSecureDefaults() {
	a.EnableRateLimit(middleware.DefaultRateLimit())
}

// EnableRateLimit mounts an in-memory token-bucket limiter (per ClientIP by default).
// For login/auth routes, prefer middleware.LoginRateLimit on those routes instead of
// (or in addition to) a loose global limit.
func (a *App) EnableRateLimit(cfg middleware.RateLimitConfig) {
	a.Engine.Use(middleware.RateLimit(cfg))
}

// EnableSecureHeaders replaces the security-header config mounted in New.
// It does not stack another middleware: Skip flags and custom CSP/frame
// values take effect, and stale defaults from New are not kept.
func (a *App) EnableSecureHeaders(cfg middleware.SecureHeadersConfig) {
	c := cfg
	a.secureHeaders.Store(&c)
}

// UseRequestLog mounts structured slog request logging (method, path, status,
// latency, request-id). Opt-in; uses slog.Default() when logger is nil.
func (a *App) UseRequestLog() {
	a.UseRequestLogWith(nil)
}

// UseRequestLogWith is UseRequestLog with an explicit logger.
func (a *App) UseRequestLogWith(logger *slog.Logger) {
	a.Engine.Use(middleware.RequestLog(logger))
}

// RegisterReadyCheck adds a required dependency probe for /ready.
// /health remains liveness-only. Example:
//
//	app.RegisterReadyCheck("db", health.PingDB(db))
func (a *App) RegisterReadyCheck(name string, fn health.CheckFunc) {
	if a.readyChecks == nil {
		a.readyChecks = health.New()
	}
	a.readyChecks.Register(name, fn)
}

// RegisterOptionalReadyCheck adds a probe reported on /ready but ignored for readiness.
func (a *App) RegisterOptionalReadyCheck(name string, fn health.CheckFunc) {
	if a.readyChecks == nil {
		a.readyChecks = health.New()
	}
	a.readyChecks.RegisterOptional(name, fn)
}

// ReadyChecks returns the readiness registry (may be empty, never nil after New).
func (a *App) ReadyChecks() *health.Registry {
	if a.readyChecks == nil {
		a.readyChecks = health.New()
	}
	return a.readyChecks
}

// EnableSessions constructs a session.Manager from cfg.Session and mounts
// its middleware on the Gin engine. Safe to call once after New.
func (a *App) EnableSessions() error {
	if a.Sessions != nil {
		return nil
	}
	sc := a.Config.Session
	mgr, err := session.NewManager(session.Options{
		Name:     sc.Name,
		Secret:   sc.Secret,
		MaxAge:   sc.MaxAge,
		Path:     sc.Path,
		Domain:   sc.Domain,
		Secure:   a.Config.SessionSecure(),
		HTTPOnly: a.Config.SessionHTTPOnly(),
		SameSite: sc.SameSite,
		Driver:   sc.Driver,
		RedisURL: sc.RedisURL,
	})
	if err != nil {
		return fmt.Errorf("irmik: sessions: %w", err)
	}
	a.Sessions = mgr
	a.Engine.Use(mgr.Middleware())
	return nil
}

// EnableAuth constructs an auth.Authenticator from cfg.Auth.
// Refresh tokens use a process-local MemoryRefreshStore by default (not multi-replica).
// Does not mount middleware; call Auth.InjectSessionUser / MiddlewareJWT as needed.
// Outside development, Run then refuses to start without a strong auth.jwtSecret.
func (a *App) EnableAuth() *auth.Authenticator {
	if a.Auth != nil {
		return a.Auth
	}
	ac := a.Config.Auth
	a.Auth = auth.New(auth.Config{
		JWTSecret: ac.JWTSecret,
		JWTIssuer: ac.JWTIssuer,
		AccessTTL: ac.AccessTTL,
	})
	return a.Auth
}

// MountPages creates the renderer (if needed), discovers app/ routes, and binds Gin handlers.
func (a *App) MountPages(opts MountOptions) error {
	cfg := a.Config
	a.paths = opts.Paths

	funcs := tmplfunc.Map()
	maps.Copy(funcs, opts.Funcs)

	var islandMgr *island.Manager
	if !opts.SkipIslands && cfg.Islands.Enabled {
		iopts := island.OptionsFromConfig(cfg.Islands, cfg.IsDev())
		iopts.AllowMissingManifest = true
		mgr, err := island.New(iopts)
		if err != nil {
			return fmt.Errorf("irmik: islands: %w", err)
		}
		if !cfg.IsDev() && mgr.Manifest() == nil && dirExists(cfg.Islands.Dir) {
			slog.Error("irmik: islands are not built, so they will not hydrate; run `npm run build`", "outDir", cfg.Islands.OutDir)
		}
		islandMgr = mgr
		a.Islands = mgr
		for k, v := range mgr.FuncMap() {
			if k == "island" {
				continue // wired via SetIslandFunc below
			}
			funcs[k] = v
		}
	}

	if a.Renderer == nil {
		eng, err := render.New(render.Options{
			AppDir:       cfg.Build.AppDir,
			TemplatesDir: cfg.Build.Templates,
			Funcs:        funcs,
		})
		if err != nil {
			return fmt.Errorf("irmik: renderer: %w", err)
		}
		a.Renderer = eng
	} else {
		a.Renderer.SetFuncs(funcs)
	}

	if islandMgr != nil {
		a.Renderer.SetIslandFunc(islandMgr.Render)
	}

	// Serve built island assets at /islands/* (public/ is mounted by the router).
	if cfg.Islands.OutDir != "" {
		if dirExists(cfg.Islands.OutDir) {
			a.Engine.Static("/islands", cfg.Islands.OutDir)
		}
	}

	locale := cfg.I18n.DefaultLocale
	if locale == "" {
		locale = "en"
	}
	outDir := cfg.Build.OutDir
	if cfg.IsDev() {
		outDir = "" // pages of an earlier build would hide the current templates
	}
	rt, err := router.New(router.Options{
		AppDir:    cfg.Build.AppDir,
		OutDir:    outDir,
		PublicDir: cfg.Build.PublicDir,
		Locale:    locale,
		Cache:     a.Cache,
		Renderer:  a.Renderer,
		Loaders:   opts.Loaders,
	})
	if err != nil {
		return fmt.Errorf("irmik: router: %w", err)
	}
	a.Router = rt
	rt.Mount(a.Engine)
	return nil
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// RemountPages reloads templates and rediscovers routes in memory. Changed
// metadata and layouts of mounted routes apply at once. Gin cannot add routes
// while serving, so a new page needs a restart; `irmik dev` does that for you.
func (a *App) RemountPages() error {
	if a.Renderer != nil {
		if err := a.Renderer.Reload(); err != nil {
			return err
		}
	}
	if a.Islands != nil {
		_ = a.Islands.ReloadManifest()
	}
	if a.Router == nil {
		return a.MountPages(MountOptions{})
	}
	routes, err := router.Discover(a.Config.Build.AppDir)
	if err != nil {
		return err
	}
	a.Router.SetRoutes(routes)
	return nil
}

// lifecycleReady is the process gate used by /ready (startup finished).
func (a *App) lifecycleReady() bool {
	return a.ready.Load()
}

// Ready reports whether the app has finished starting and required dependency
// checks pass. Used by callers; /ready also runs Checks via HealthWith.
func (a *App) Ready() bool {
	if !a.ready.Load() {
		return false
	}
	if a.readyChecks == nil {
		return true
	}
	return a.readyChecks.Ready(context.Background())
}

// Use registers a plugin on the app registry.
func (a *App) Use(p plugin.Plugin) error {
	return a.Plugins.Use(p)
}

// Run listens on cfg.Server address until ctx is cancelled (or SIGINT/SIGTERM),
// then shuts down gracefully using Server.ShutdownTimeout.
// Plugin hooks: before_start → after_start → (serve) → before_stop → after_stop.
// after_start and /ready wait until the port is bound; /ready turns off as soon
// as shutdown begins, so a load balancer stops sending traffic.
//
// In development it also watches app/ and templates/ and reloads them. When
// started by `irmik build` it exports the pages (see Export) and returns.
func (a *App) Run(ctx context.Context) error {
	if exporting() {
		return a.runExport(ctx)
	}
	if a.Auth != nil && !a.Config.IsDev() && weakSecret(a.Config.Auth.JWTSecret) {
		return errWeakSecret
	}
	pc := plugin.NewContext(ctx)
	if err := a.Plugins.Run(plugin.HookBeforeStart, pc); err != nil {
		return fmt.Errorf("irmik: before_start: %w", err)
	}

	runCtx, stop := lifecycle.Signals(ctx)
	defer stop()

	err := a.serve(runCtx)

	a.ready.Store(false)
	stopPC := plugin.NewContext(context.WithoutCancel(ctx))
	if err := a.Plugins.Run(plugin.HookBeforeStop, stopPC); err != nil {
		slog.Error("irmik: before_stop", "err", err)
	}
	a.closeStores()
	if err := a.Plugins.Run(plugin.HookAfterStop, stopPC); err != nil {
		slog.Error("irmik: after_stop", "err", err)
	}

	if err != nil {
		return fmt.Errorf("irmik: serve: %w", err)
	}
	return nil
}

// headerTimeout bounds reading the request headers even when ReadTimeout is
// off, as it is for apps that stream. Without it idle half-open requests
// (Slowloris) can use up all connections.
const headerTimeout = 10 * time.Second

func (a *App) serve(ctx context.Context) error {
	sc := a.Config.Server
	srv := &http.Server{
		Addr:              a.Config.Addr(),
		Handler:           a.Engine,
		ReadTimeout:       sc.ReadTimeout,
		ReadHeaderTimeout: headerTimeout,
		WriteTimeout:      sc.WriteTimeout,
		IdleTimeout:       sc.IdleTimeout,
	}
	if sc.ReadTimeout > 0 {
		srv.ReadHeaderTimeout = min(headerTimeout, sc.ReadTimeout)
	}
	a.srv.Store(srv)

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return err
	}

	slog.Info("irmik: listening", "url", "http://"+ln.Addr().String(), "env", a.Config.App.Env)
	a.ready.Store(true)
	defer context.AfterFunc(ctx, func() { a.ready.Store(false) })()
	if err := a.Plugins.Run(plugin.HookAfterStart, plugin.NewContext(ctx)); err != nil {
		slog.Error("irmik: after_start", "err", err)
	}
	if a.Config.IsDev() && a.Router != nil {
		go a.watchTemplates(ctx)
	}
	return lifecycle.ServeListener(ctx, srv, ln, sc.ShutdownTimeout)
}

func (a *App) closeStores() {
	if a.Cache != nil {
		if err := a.Cache.Close(); err != nil {
			slog.Error("irmik: close cache", "err", err)
		}
	}
	if a.Sessions != nil {
		if err := a.Sessions.Close(); err != nil {
			slog.Error("irmik: close sessions", "err", err)
		}
	}
}

// AdaptLoader converts an Irmik Context loader into a router.Loader.
func AdaptLoader(fn func(*Context) (any, error)) router.Loader {
	return func(c *gin.Context) (any, error) {
		return fn(FromGin(c))
	}
}

// HTTPServer returns the underlying http.Server after Run has started it, or nil.
func (a *App) HTTPServer() *http.Server {
	return a.srv.Load()
}

func devSnapshot(a *App) devtools.Snapshot {
	s := devtools.Snapshot{
		Env:        a.Config.App.Env,
		Addr:       a.Config.Addr(),
		LiveReload: true,
		Routes:     []devtools.RouteInfo{},
	}
	if a.Router == nil {
		return s
	}
	for _, rt := range a.Router.Routes() {
		mode := string(rt.Meta.Mode)
		if mode == "" {
			mode = "ssr"
		}
		s.Routes = append(s.Routes, devtools.RouteInfo{Path: rt.URLPath, Mode: mode})
	}
	return s
}
