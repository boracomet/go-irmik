package cli

import (
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) error {
	t.Helper()
	cmd := Root()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.ExecuteContext(t.Context())
}

func readFile(t *testing.T, elem ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewWritesProject(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := runCLI(t, "new", "apps/hello", "--no-tidy", "--module", "example.com/hello"); err != nil {
		t.Fatal(err)
	}
	mod := readFile(t, "apps/hello/go.mod")
	for _, want := range []string{"module example.com/hello\n", "\ngo 1.26.0\n", modulePath + " " + Version} {
		if !strings.Contains(mod, want) {
			t.Errorf("go.mod misses %q:\n%s", want, mod)
		}
	}
	if strings.Contains(mod, "replace") {
		t.Errorf("go.mod must not point at a local checkout:\n%s", mod)
	}
	for _, f := range []string{".gitignore", ".env.example", "app/page.html", "app/about/_meta.yaml", "public/style.css"} {
		if body := readFile(t, "apps/hello", f); strings.Contains(body, "__NAME__") {
			t.Errorf("%s still has a placeholder", f)
		}
	}
	if _, err := os.Stat("apps/hello/admin.go"); err == nil {
		t.Error("admin.go written without --admin")
	}
}

func TestNewRefuses(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"..", "a b", "x:y", "-rf"} {
		if err := runCLI(t, "new", "--no-tidy", "--", name); err == nil {
			t.Errorf("accepted project name %q", name)
		}
	}
	if err := os.MkdirAll("used", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("used/keep.txt", []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t, "new", "used", "--no-tidy"); err == nil {
		t.Error("wrote into a directory that has files")
	}
}

// The README quick start: the generated project must compile, be gofmt'd, and
// pass vet against this checkout. It did not before v0.4.0.
func TestNewProjectBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"--admin"}} {
		t.Run(strings.Join(append([]string{"new"}, args...), " "), func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := runCLI(t, append([]string{"new", "hello", "--no-tidy"}, args...)...); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"main.go", "admin.go"} {
				src, err := os.ReadFile(filepath.Join("hello", f))
				if err != nil {
					continue
				}
				if out, err := format.Source(src); err != nil || string(out) != string(src) {
					t.Errorf("%s is not gofmt'd (err %v)", f, err)
				}
			}
			for _, step := range [][]string{
				{"mod", "edit", "-replace", modulePath + "=" + root},
				{"mod", "tidy"},
				{"vet", "./..."},
			} {
				cmd := exec.CommandContext(t.Context(), "go", step...)
				cmd.Dir = "hello"
				cmd.Env = append(os.Environ(), "GOWORK=off")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go %s: %v\n%s", strings.Join(step, " "), err, out)
				}
			}
		})
	}
}

func TestNeedsRestart(t *testing.T) {
	known := map[string]bool{filepath.FromSlash("app/page.html"): true}
	for _, tt := range []struct {
		path string
		want bool
	}{
		{"main.go", true},
		{"./store/items.go", true},
		{"main_test.go", false},
		{"irmik.yaml", true},
		{"app/page.html", false}, // editors replace the file on save: still the same route
		{"app/new/page.html", true},
		{"templates/page.html", false},
		{"app/_meta.yaml", false},
	} {
		if got := needsRestart(filepath.FromSlash(tt.path), "app", known); got != tt.want {
			t.Errorf("needsRestart(%q) = %v", tt.path, got)
		}
	}
}

func TestLacksExport(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.3.1": true, "v0.2.0": true,
		"v0.4.0": false, "v1.0.0": false, "local": false,
		"v0.3.2-0.20261224000000-abcdefabcdef": false,
	} {
		if got := lacksExport(v); got != want {
			t.Errorf("lacksExport(%q) = %v", v, got)
		}
	}
}
