package upload

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func request(t *testing.T, name, contentType string, body []byte) *http.Request {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`},
		"Content-Type":        {contentType},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", &b)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

func save(t *testing.T, r *http.Request, opts Options) (*File, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = r
	return Save(c, opts)
}

func TestContentDecidesType(t *testing.T) {
	const (
		png  = "\x89PNG\r\n\x1a\n0000"
		html = "<html><script>alert(1)</script>"
		svg  = `<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`
	)
	for _, tt := range []struct {
		name, declared, body string
		opts                 Options
		want                 string // "" means rejected
	}{
		{"real png", "image/png", png, Options{}, "image/png"},
		{"html labelled png", "image/png", html, Options{}, ""},
		{"svg is not in image/*", "image/svg+xml", svg, Options{AllowedMIME: []string{"image/*"}}, ""},
		{"svg when named", "image/svg+xml", svg, Options{AllowedMIME: []string{"image/svg+xml"}}, "image/svg+xml"},
		{"csv", "text/csv", "a,b\n1,2\n", Options{AllowedMIME: []string{"text/csv"}}, "text/csv"},
		{"html labelled csv", "text/csv", html, Options{AllowedMIME: []string{"text/csv"}}, ""},
		{"any", "application/x-foo", "\x01\x02\x03", Options{AllowAnyMIME: true}, "application/x-foo"},
		{"any reports real type", "image/png", html, Options{AllowAnyMIME: true}, "text/html"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.DestDir = t.TempDir()
			f, err := save(t, request(t, "x", tt.declared, []byte(tt.body)), tt.opts)
			if tt.want == "" {
				if !errors.Is(err, ErrMIMERejected) {
					t.Fatalf("err = %v, want ErrMIMERejected", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.ContentType != tt.want {
				t.Fatalf("type = %q, want %q", f.ContentType, tt.want)
			}
		})
	}
}

func TestSaveKeepsBothFilesOfOneName(t *testing.T) {
	opts := Options{DestDir: t.TempDir(), AllowAnyMIME: true}
	var paths []string
	for _, body := range []string{"first", "second"} {
		f, err := save(t, request(t, "report.txt", "text/plain", []byte(body)), opts)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(f.Path); err != nil || string(got) != body {
			t.Fatalf("%s = %q, %v; want %q", f.Path, got, err, body)
		}
		if filepath.Ext(f.Filename) != ".txt" {
			t.Errorf("filename %q lost its extension", f.Filename)
		}
		paths = append(paths, f.Path)
	}
	if paths[0] == paths[1] {
		t.Error("second upload replaced the first")
	}
}

func TestSafeNameCases(t *testing.T) {
	for in, want := range map[string]string{
		"photo.jpg":        "photo.jpg",
		"../../etc/passwd": "passwd",
		`C:\temp\a.txt`:    "a.txt",
		".htaccess":        "htaccess",
		"a\x00b\n.txt":     "ab.txt",
		"..":               "upload.bin",
		"resmim ş.png":     "resmim ş.png",
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
	long := safeName(strings.Repeat("ş", 300) + ".png")
	if len(long) > maxNameLen || filepath.Ext(long) != ".png" {
		t.Errorf("long name: %d bytes, ext %q", len(long), filepath.Ext(long))
	}
}

func TestHandlerStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		opts Options
		req  *http.Request
		want int
	}{
		{"too large", Options{DestDir: t.TempDir(), AllowAnyMIME: true, MaxBytes: 10}, request(t, "a", "text/plain", make([]byte, 4096)), http.StatusRequestEntityTooLarge},
		{"not a form", Options{DestDir: t.TempDir()}, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("x")), http.StatusBadRequest},
		{"disk error", Options{DestDir: notADir, AllowAnyMIME: true}, request(t, "a", "text/plain", []byte("x")), http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.POST("/", Handler(tt.opts))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, tt.req)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.want, w.Body)
			}
			if strings.Contains(w.Body.String(), notADir) {
				t.Errorf("response shows a server path: %s", w.Body)
			}
		})
	}
}
