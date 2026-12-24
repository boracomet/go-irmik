package irmik_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boracomet/go-irmik/irmik"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/router"
)

// `irmik build` used to render pages without the app's loaders and wrote empty
// headings. It now runs the app itself with IRMIK_EXPORT=1.
func TestExportUsesLoaders(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, body := range map[string]string{
		"app/page.html":              `<h1>{{ .Data.Title }}</h1>`,
		"app/_meta.yaml":             "mode: ssg\nsitemap: true\n",
		"app/p/[id]/page.html":       `{{ .Params.id }}={{ .Data }}`,
		"app/p/[id]/_meta.yaml":      "mode: isr\nrevalidate: 1m\nsitemap: true\n",
		"app/live/page.html":         `ssr`,
		"public/robots-extra/a.txt":  `static`,
		"public/.well-known/version": `1`,
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("IRMIK_EXPORT", "1")

	app, err := irmik.New(config.Default()) // no JWT secret: an export signs nothing
	if err != nil {
		t.Fatal(err)
	}
	if app.Config.IsDev() {
		t.Error("export runs in development mode")
	}
	err = app.MountPages(irmik.MountOptions{
		Loaders: map[string]router.Loader{
			"/":      irmik.AdaptLoader(func(*irmik.Context) (any, error) { return map[string]string{"Title": "Merhaba"}, nil }),
			"/p/:id": irmik.AdaptLoader(func(c *irmik.Context) (any, error) { return "item " + c.Param("id"), nil }),
		},
		Paths: func(rt router.Route) ([]map[string]string, error) {
			return []map[string]string{{"id": "1"}, {"id": "2"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Run(t.Context()); err != nil { // writes the files and returns
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"out/index.html":          "<h1>Merhaba</h1>",
		"out/p/2/index.html":      "2=item 2",
		"out/robots-extra/a.txt":  "static",
		"out/.well-known/version": "1",
	} {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat("out/live/index.html"); err == nil {
		t.Error("an SSR page was exported")
	}
	sitemap, err := os.ReadFile("out/sitemap.xml")
	if err != nil || !strings.Contains(string(sitemap), "/p/1") {
		t.Errorf("sitemap: %v\n%s", err, sitemap)
	}
}
