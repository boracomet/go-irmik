package cli

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

//go:embed all:scaffold
var scaffoldFS embed.FS

// projectName keeps the name valid as a module path, a YAML value and a title.
var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// moduleVersion is the go-irmik version to pin in new projects: the one this
// binary was installed as, or Version when it was built from a checkout.
func moduleVersion() string {
	// Only `go install module@version` records a checksum. A local build has a
	// version too, but one that the module proxy may not know.
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Sum != "" {
		return bi.Main.Version
	}
	return Version
}

func cmdNew() *cobra.Command {
	var (
		admin  bool
		module string
		noTidy bool
	)
	c := &cobra.Command{
		Use:   "new <dir>",
		Short: "Create an Irmik project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := filepath.Clean(args[0])
			name := filepath.Base(dir)
			if !projectName.MatchString(name) {
				return fmt.Errorf("invalid project name %q: use letters, digits, '.', '_' and '-'", name)
			}
			if module == "" {
				module = name
			}
			if err := scaffold(dir, name, module, admin); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "created %s\n", dir)
			if !noTidy {
				tidy := exec.CommandContext(cmd.Context(), "go", "mod", "tidy")
				tidy.Dir = dir
				tidy.Stderr = cmd.ErrOrStderr()
				if err := tidy.Run(); err != nil {
					// The files are fine; the network or the toolchain is not.
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "go mod tidy failed (%v); run it again in %s before starting\n", err, dir)
				}
			}
			_, _ = fmt.Fprintf(out, "\n  cd %s\n  go run .\n", dir)
			return nil
		},
	}
	c.Flags().BoolVar(&admin, "admin", false, "add /admin with login, sessions, CSRF and rate limiting")
	c.Flags().StringVar(&module, "module", "", "Go module path (default: the project name)")
	c.Flags().BoolVar(&noTidy, "no-tidy", false, "do not run go mod tidy")
	return c
}

// scaffold writes a new project to dir, which must not exist or be empty.
func scaffold(dir, name, module string, admin bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(scaffoldGoMod(module)), 0o644); err != nil {
		return err
	}
	mount, env := "", ""
	layers := []string{"base"}
	if admin {
		layers = append(layers, "admin")
		mount = "if err := mountAdmin(app); err != nil {\n\t\treturn err\n\t}"
		env = "\n# Password of the /admin user \"admin\". Required in production.\nADMIN_PASSWORD=\n"
	}
	fill := strings.NewReplacer("__NAME__", name, "\t/*admin*/\n", indent(mount), "/*env*/", env)
	for _, layer := range layers {
		if err := copyScaffold(dir, "scaffold/"+layer, fill); err != nil {
			return err
		}
	}
	return nil
}

func indent(code string) string {
	if code == "" {
		return ""
	}
	return "\t" + code + "\n"
}

func copyScaffold(dir, root string, fill *strings.Replacer) error {
	return fs.WalkDir(scaffoldFS, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(path, root)))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := scaffoldFS.ReadFile(path)
		if err != nil {
			return err
		}
		switch d.Name() { // names that would act on this repository
		case "gitignore":
			target = filepath.Join(filepath.Dir(target), ".gitignore")
		case "env.example":
			target = filepath.Join(filepath.Dir(target), ".env.example")
		}
		target = strings.TrimSuffix(target, ".tmpl")
		return os.WriteFile(target, []byte(fill.Replace(string(body))), 0o644)
	})
}

func scaffoldGoMod(module string) string {
	return "module " + module + "\n\ngo 1.26.0\n\nrequire github.com/boracomet/go-irmik " + moduleVersion() + "\n"
}
