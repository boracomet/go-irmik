package router_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/cache"
	"github.com/boracomet/go-irmik/irmik/content"
	"github.com/boracomet/go-irmik/irmik/render"
	"github.com/boracomet/go-irmik/irmik/router"
)

// site writes files into a temporary directory and mounts dir/app.
func site(t *testing.T, files map[string]string, loaders map[string]router.Loader) (*gin.Engine, *router.Router, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app := filepath.Join(dir, "app")
	eng, err := render.New(render.Options{AppDir: app})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := router.New(router.Options{
		AppDir: app, OutDir: filepath.Join(dir, "out"), PublicDir: filepath.Join(dir, "public"),
		Cache: cache.NewMemory(), Renderer: eng, Loaders: loaders,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := gin.New()
	rt.Mount(e)
	return e, rt, dir
}

func get(e http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	return w
}

func TestNotFound(t *testing.T) {
	loaders := map[string]router.Loader{
		"/p/:id": func(c *gin.Context) (any, error) {
			switch c.Param("id") {
			case "ours":
				return nil, fmt.Errorf("product: %w", router.ErrNotFound)
			case "content":
				return nil, &content.NotFoundError{Collection: "posts", Slug: "x"}
			case "broken":
				return nil, errors.New("db password is hunter2")
			}
			return "ok", nil
		},
	}
	files := map[string]string{
		"app/layout.html":        `<main>{{ .Content }}</main>`,
		"app/p/[id]/page.html":   `{{ .Data }}`,
		"app/p/[id]/layout.html": `<b>product</b>{{ .Content }}`,
	}

	e, _, _ := site(t, files, loaders)
	if w := get(e, "/p/ours"); w.Code != http.StatusNotFound || w.Body.String() != "404 page not found" {
		t.Errorf("without a page: %d %q", w.Code, w.Body)
	}

	files["app/not-found.html"] = `gone: {{ .Path }}`
	e, _, _ = site(t, files, loaders)
	for _, path := range []string{"/p/ours", "/p/content", "/nope"} {
		w := get(e, path, "Accept", "text/html")
		if want := "<main>gone: " + path + "</main>"; w.Code != http.StatusNotFound || w.Body.String() != want {
			t.Errorf("%s = %d %q, want 404 %q", path, w.Code, w.Body, want)
		}
	}
	if w := get(e, "/nope", "Accept", "application/json"); strings.Contains(w.Body.String(), "<main>") {
		t.Errorf("HTML sent to a JSON client: %q", w.Body)
	}
	if w := get(e, "/p/broken"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("/p/broken = %d %q", w.Code, w.Body)
	}
	if w := get(e, "/p/1"); w.Code != http.StatusOK {
		t.Errorf("/p/1 = %d", w.Code)
	}
}

func TestRootFiles(t *testing.T) {
	e, _, _ := site(t, map[string]string{
		"app/page.html":               `home`,
		"public/style.css":            `new`,
		"out/style.css":               `old`,
		"out/sitemap.xml":             `<urlset/>`,
		"out/about/index.html":        `built`,
		"public/.env":                 `SECRET=1`,
		"public/.well-known/security": `contact`,
		"secret.txt":                  `outside`,
	}, nil)
	for path, want := range map[string]string{
		"/style.css":            "new",
		"/sitemap.xml":          "<urlset/>",
		"/.well-known/security": "contact",
		"/":                     "home",
	} {
		if w := get(e, path); w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("%s = %d %q, want %q", path, w.Code, w.Body, want)
		}
	}
	for _, path := range []string{"/.env", "/about/index.html", "/../secret.txt", "/%2e%2e/secret.txt", "/about"} {
		if w := get(e, path); w.Code != http.StatusNotFound {
			t.Errorf("%s = %d %q, want 404", path, w.Code, w.Body)
		}
	}
}

func TestBuiltPageHasETag(t *testing.T) {
	e, _, _ := site(t, map[string]string{
		"app/about/page.html":  `live`,
		"app/about/_meta.yaml": "mode: ssg\n",
		"out/about/index.html": `built`,
	}, nil)
	w := get(e, "/about")
	if w.Body.String() != "built" || w.Header().Get("ETag") == "" {
		t.Fatalf("body %q, ETag %q", w.Body, w.Header().Get("ETag"))
	}
	if w := get(e, "/about", "If-None-Match", `"other", `+w.Header().Get("ETag")); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Fatalf("conditional = %d, %d bytes", w.Code, w.Body.Len())
	}
}

const isrMeta = "mode: isr\nrevalidate: 20ms\n"

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timeout: " + what)
}

// A panic in a background render has no recovery middleware above it. It used
// to end the process.
func TestISRSurvivesLoaderPanic(t *testing.T) {
	var calls atomic.Int32
	e, _, _ := site(t, map[string]string{"app/page.html": `v{{ .Data }}`, "app/_meta.yaml": isrMeta},
		map[string]router.Loader{"/": func(*gin.Context) (any, error) {
			n := calls.Add(1)
			if n == 2 {
				panic("loader")
			}
			return n, nil
		}})
	if got := get(e, "/").Body.String(); got != "v1" {
		t.Fatalf("first = %q", got)
	}
	waitFor(t, "page after the panic", func() bool { return get(e, "/").Body.String() == "v3" })
}

func TestISRDropsDeletedPage(t *testing.T) {
	var gone atomic.Bool
	e, _, _ := site(t, map[string]string{"app/page.html": `here`, "app/_meta.yaml": isrMeta},
		map[string]router.Loader{"/": func(*gin.Context) (any, error) {
			if gone.Load() {
				return nil, router.ErrNotFound
			}
			return nil, nil
		}})
	if w := get(e, "/"); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	gone.Store(true)
	waitFor(t, "404 for the deleted page", func() bool { return get(e, "/").Code == http.StatusNotFound })
}

// Reload swaps routes while requests read them. Run with -race.
func TestReloadWhileServing(t *testing.T) {
	e, rt, dir := site(t, map[string]string{"app/page.html": `x`, "app/_meta.yaml": isrMeta}, nil)
	reload := func() {
		t.Helper()
		routes, err := router.Discover(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		rt.SetRoutes(routes)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				get(e, "/")
			}
		})
	}
	for range 20 {
		reload()
		rt.RegisterLoader("/other", nil)
	}
	wg.Wait()

	if err := os.WriteFile(filepath.Join(dir, "app", "layout.html"), []byte(`<i>{{ .Content }}</i>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "_meta.yaml"), []byte("mode: ssr\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reload()
	if got := get(e, "/").Body.String(); got != "<i>x</i>" {
		t.Errorf("after reload = %q: new layout or mode not applied", got)
	}
}
