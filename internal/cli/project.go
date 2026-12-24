package cli

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/boracomet/go-irmik/internal/hmr"
	"github.com/boracomet/go-irmik/irmik"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/router"
)

const modulePath = "github.com/boracomet/go-irmik"

// Loaders and template functions live in the app's own Go code, so dev, build
// and start run that program. Only a project without Go files, just templates
// and irmik.yaml, is served by this binary.

func addMainFlag(c *cobra.Command) *string {
	return c.Flags().String("main", ".", "directory of the app's main package")
}

// hasMain reports whether dir holds a main package.
func hasMain(dir string) bool {
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		if ast, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.PackageClauseOnly); err == nil {
			return ast.Name.Name == "main"
		}
	}
	return false
}

func packageArg(dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return "." + string(filepath.Separator) + filepath.Clean(dir)
}

func cmdBuild() *cobra.Command {
	c := &cobra.Command{
		Use:   "build",
		Short: "Pre-render SSG/ISR/static/CSR routes into out/",
		Args:  cobra.NoArgs,
	}
	mainDir := addMainFlag(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		cfg, err := loadCfg(cmd)
		if err != nil {
			return err
		}
		ctx, out := cmd.Context(), cmd.OutOrStdout()
		// Islands first: pages link the hashed file names from the manifest.
		if cfg.Islands.Enabled {
			if err := runIslandsBuild(ctx, out, cfg); err != nil {
				return err
			}
		}
		env := []string{"IRMIK_EXPORT=1", "IRMIK_ENV=production"}
		if !hasMain(*mainDir) {
			return withEnv(env, func() error { return runTemplatesOnly(ctx, cfg) })
		}
		if err := checkExportSupport(ctx, *mainDir); err != nil {
			return err
		}
		return withBinary(ctx, *mainDir, func(bin string) error {
			return appCommand(ctx, bin, out, cmd.ErrOrStderr(), env...).Run()
		})
	}
	return c
}

// checkExportSupport stops early when the app is pinned to a go-irmik that
// ignores IRMIK_EXPORT: it would start serving instead of exporting.
func checkExportSupport(ctx context.Context, dir string) error {
	list := exec.CommandContext(ctx, "go", "list", "-m", "-f",
		"{{if or .Main .Replace}}local{{else}}{{.Version}}{{end}}", modulePath)
	list.Dir = dir
	b, err := list.Output()
	if err != nil {
		return nil // the build reports module errors better
	}
	if v := strings.TrimSpace(string(b)); lacksExport(v) {
		return fmt.Errorf("irmik build needs %s v0.4.0 or newer, but go.mod has %s; run: go get %s@latest", modulePath, v, modulePath)
	}
	return nil
}

func lacksExport(version string) bool {
	for _, old := range []string{"v0.1.", "v0.2.", "v0.3."} {
		if strings.HasPrefix(version, old) && !strings.Contains(version, "-0.") {
			return true
		}
	}
	return false
}

func runIslandsBuild(ctx context.Context, w io.Writer, cfg config.Config) error {
	if _, err := os.Stat("package.json"); err != nil {
		return nil
	}
	_, _ = fmt.Fprintln(w, "islands: npm run build")
	cmd := exec.CommandContext(ctx, "npm", "run", "build", "--if-present")
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Run(); err != nil {
		hint := ""
		if _, statErr := os.Stat("node_modules"); statErr != nil {
			hint = " (no node_modules: run `npm install` first)"
		}
		return fmt.Errorf("islands: npm run build: %w%s", err, hint)
	}
	_, _ = fmt.Fprintf(w, "islands: built → %s\n", cfg.Islands.OutDir)
	return nil
}

func cmdStart() *cobra.Command {
	c := &cobra.Command{
		Use:   "start",
		Short: "Run the app in production mode (built pages + SSR/ISR)",
		Args:  cobra.NoArgs,
	}
	mainDir := addMainFlag(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		env := []string{"IRMIK_ENV=production"}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if hasMain(*mainDir) {
			return withBinary(ctx, *mainDir, func(bin string) error {
				return interrupted(ctx, appCommand(ctx, bin, cmd.OutOrStdout(), cmd.ErrOrStderr(), env...).Run())
			})
		}
		return withEnv(env, func() error {
			cfg, err := loadCfg(cmd)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "irmik start: http://%s\n", cfg.Addr())
			return runTemplatesOnly(ctx, cfg)
		})
	}
	return c
}

func cmdDev() *cobra.Command {
	c := &cobra.Command{
		Use:   "dev",
		Short: "Run the app and restart it when Go files change",
		Long: "Run the app in development mode. Templates and content reload in place;\n" +
			"changed Go files, new pages, irmik.yaml and .env rebuild and restart it.\n" +
			"Starts the Vite dev server too when the project has one installed.",
		Args: cobra.NoArgs,
	}
	mainDir := addMainFlag(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		cfg, err := loadCfg(cmd)
		if err != nil {
			return err
		}
		out, errw := cmd.OutOrStdout(), cmd.ErrOrStderr()
		if cfg.Islands.Enabled {
			if wait := startVite(ctx, out, errw, cfg); wait != nil {
				defer func() { stop(); wait() }()
			}
		}
		env := []string{"IRMIK_ENV=development"}
		if hasMain(*mainDir) {
			return superviseApp(ctx, *mainDir, cfg.Build.AppDir, out, errw, env)
		}
		return withEnv(env, func() error {
			cfg.App.Env = "development"
			_, _ = fmt.Fprintf(out, "irmik dev: http://%s\n", cfg.Addr())
			return runTemplatesOnly(ctx, cfg)
		})
	}
	return c
}

// runTemplatesOnly serves (or, with IRMIK_EXPORT, exports) a project that has
// no Go program of its own.
func runTemplatesOnly(ctx context.Context, cfg config.Config) error {
	if v := os.Getenv("IRMIK_ENV"); v != "" {
		cfg.App.Env = v
	}
	app, err := irmik.New(cfg)
	if err != nil {
		return err
	}
	if err := app.MountPages(irmik.MountOptions{}); err != nil {
		return err
	}
	return app.Run(ctx)
}

// withEnv runs fn with extra environment variables and restores the old ones.
func withEnv(env []string, fn func() error) error {
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if old, had := os.LookupEnv(k); had {
			defer func() { _ = os.Setenv(k, old) }()
		} else {
			defer func() { _ = os.Unsetenv(k) }()
		}
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	return fn()
}

// withBinary compiles dir to a temporary file. Running the binary itself,
// instead of `go run`, lets signals reach the app.
func withBinary(ctx context.Context, dir string, fn func(bin string) error) error {
	tmp, err := os.MkdirTemp("", "irmik-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	bin := binaryPath(tmp, 0)
	if err := compile(ctx, dir, bin, os.Stderr); err != nil {
		return err
	}
	return fn(bin)
}

func binaryPath(dir string, n int) string {
	name := fmt.Sprintf("app-%d", n)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name)
}

func compile(ctx context.Context, dir, bin string, errw io.Writer) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, packageArg(dir))
	cmd.Stdout = errw
	cmd.Stderr = errw
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}
	return nil
}

// appCommand runs the app in the current directory. When ctx ends the app gets
// an interrupt and ten seconds to shut down.
func appCommand(ctx context.Context, bin string, out, errw io.Writer, env ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = out
	cmd.Stderr = errw
	stopGently(cmd)
	return cmd
}

func stopGently(cmd *exec.Cmd) {
	cmd.WaitDelay = 10 * time.Second
	if runtime.GOOS != "windows" { // Windows cannot send os.Interrupt
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
}

// interrupted drops the error of an app that ended because ctx did.
func interrupted(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// superviseApp builds and runs the app and replaces it after a change that
// needs new code or routes. While a change does not compile, the last working
// version keeps running.
func superviseApp(ctx context.Context, dir, appDir string, out, errw io.Writer, env []string) error {
	tmp, err := os.MkdirTemp("", "irmik-dev-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	var (
		n     int
		pages map[string]bool // page files the running app knows
		stop  = func() {}
	)
	appDir = filepath.Clean(appDir)
	restart := func() {
		n++
		pages = pageFiles(appDir)
		bin := binaryPath(tmp, n)
		if err := compile(ctx, dir, bin, errw); err != nil {
			if ctx.Err() == nil {
				_, _ = fmt.Fprintf(errw, "irmik dev: %v; waiting for changes\n", err)
			}
			return
		}
		stop()
		runCtx, cancel := context.WithCancel(ctx)
		app := appCommand(runCtx, bin, out, errw, env...)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := interrupted(runCtx, app.Run()); err != nil {
				_, _ = fmt.Fprintf(errw, "irmik dev: app stopped (%v); waiting for changes\n", err)
			}
		}()
		stop = func() { cancel(); <-done; _ = os.Remove(bin) }
	}
	restart()
	defer func() { stop() }()

	return hmr.Watch(ctx, hmr.Options{
		Dirs:     []string{"."},
		Debounce: 250 * time.Millisecond,
		Match: func(path string, _ bool) bool {
			return needsRestart(path, appDir, pages)
		},
	}, func(ev hmr.Event) {
		_, _ = fmt.Fprintf(out, "irmik dev: %s changed, restarting\n", ev.Path)
		restart()
	})
}

// needsRestart reports whether a change cannot be picked up by the running
// app, which reloads templates and content on its own.
func needsRestart(path, appDir string, pages map[string]bool) bool {
	path = filepath.Clean(path)
	switch base := filepath.Base(path); {
	case strings.HasSuffix(base, "_test.go"):
		return false
	case filepath.Ext(base) == ".go", base == "go.mod", base == "irmik.yaml", base == ".env":
		return true
	case base == "page.html": // gin cannot add a route while serving
		return strings.HasPrefix(path, appDir+string(filepath.Separator)) && !pages[path]
	}
	return false
}

func pageFiles(appDir string) map[string]bool {
	pages := map[string]bool{}
	routes, err := router.Discover(appDir)
	if err != nil {
		return pages // the app reports it
	}
	for _, rt := range routes {
		pages[filepath.Clean(rt.PageFile)] = true
	}
	return pages
}

// startVite runs the project's own Vite dev server. The returned func waits
// for it to exit after ctx ends; it is nil when Vite was not started.
func startVite(ctx context.Context, out, errw io.Writer, cfg config.Config) func() {
	if _, err := os.Stat("package.json"); err != nil {
		return nil
	}
	bin := filepath.Join("node_modules", ".bin", "vite")
	if _, err := os.Stat(bin); err != nil {
		_, _ = fmt.Fprintln(out, "vite: not installed, islands stay static; run `npm install`")
		return nil
	}
	args := []string{"--strictPort"}
	if u, err := url.Parse(cfg.Islands.DevServer); err == nil && u.Port() != "" {
		args = append(args, "--port", u.Port())
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = out
	cmd.Stderr = errw
	stopGently(cmd)
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(errw, "vite: %v\n", err)
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var exit *exec.ExitError
		if err := cmd.Wait(); ctx.Err() == nil && errors.As(err, &exit) {
			_, _ = fmt.Fprintf(errw, "vite: stopped (%v)\n", err)
		}
	}()
	return func() { <-done }
}
