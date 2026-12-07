package router_test

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/boracomet/go-irmik/irmik/render"
	"github.com/boracomet/go-irmik/irmik/router"
)

// rawGet sends path verbatim so the client does not clean dot segments.
func rawGet(t *testing.T, srv *httptest.Server, p string) (int, string) {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", p); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestCatchAllStaticDoesNotEscapeRoots(t *testing.T) {
	for _, mode := range []string{"ssg", "static"} {
		t.Run(mode, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			root := t.TempDir()
			appDir := filepath.Join(root, "app")
			pageDir := filepath.Join(appDir, "docs", "[...rest]")
			outDir := filepath.Join(root, "out")
			pubDir := filepath.Join(root, "public")
			for _, d := range []string{pageDir, filepath.Join(outDir, "docs"), pubDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write := func(p, body string) {
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(pageDir, "page.html"), "live")
			write(filepath.Join(pageDir, "_meta.yaml"), "mode: "+mode+"\n")
			write(filepath.Join(outDir, "docs", "intro.html"), "built-intro")
			write(filepath.Join(root, "SECRET.txt"), "TOPSECRET")

			eng, err := render.New(render.Options{AppDir: appDir})
			if err != nil {
				t.Fatal(err)
			}
			rt, err := router.New(router.Options{AppDir: appDir, OutDir: outDir, PublicDir: pubDir, Renderer: eng})
			if err != nil {
				t.Fatal(err)
			}
			e := gin.New()
			rt.Mount(e)
			srv := httptest.NewServer(e)
			defer srv.Close()

			if code, body := rawGet(t, srv, "/docs/intro"); code != 200 || body != "built-intro" {
				t.Fatalf("built page: %d %q", code, body)
			}
			for _, p := range []string{
				"/docs/../SECRET.txt",
				"/docs/%2e%2e/%2e%2e/SECRET.txt",
				"/docs/..%2f..%2fSECRET.txt",
				"/docs/%2e%2e/%2e%2e/%2e%2e/%2e%2e/%2e%2e/%2e%2e/etc/passwd",
				"/docs/..%5c..%5cSECRET.txt",
			} {
				_, body := rawGet(t, srv, p)
				if strings.Contains(body, "TOPSECRET") || strings.Contains(body, "root:") {
					t.Fatalf("%s leaked a file outside out/ or public/: %q", p, body)
				}
			}
		})
	}
}
