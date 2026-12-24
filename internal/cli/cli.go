// Package cli implements the irmik command-line interface.
package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/boracomet/go-irmik/irmik/cache"
	"github.com/boracomet/go-irmik/irmik/config"
	"github.com/boracomet/go-irmik/irmik/router"

	// CLI links optional drivers so cache clear / migrate work without app blank-imports.
	_ "github.com/boracomet/go-irmik/irmik/cache/redisx"
	_ "github.com/boracomet/go-irmik/irmik/db/mysql"
	_ "github.com/boracomet/go-irmik/irmik/db/postgres"
	_ "github.com/boracomet/go-irmik/irmik/db/sqlite"
	_ "github.com/boracomet/go-irmik/irmik/session/redisx"
)

// Version is the release this source tree belongs to.
const Version = "v0.4.0"

// Execute runs the root command.
func Execute() error {
	return Root().Execute()
}

// Root builds the cobra command tree.
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:           "irmik",
		Short:         "Irmik — Gin meta-framework CLI",
		Version:       moduleVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringP("config", "c", "irmik.yaml", "path to irmik.yaml")
	root.AddCommand(cmdNew(), cmdGenerate(), cmdDev(), cmdBuild(), cmdStart(), cmdCache(), cmdMigrate())
	return root
}

func loadCfg(cmd *cobra.Command) (config.Config, error) {
	path, _ := cmd.Flags().GetString("config")
	return config.Load(path)
}

func cmdGenerate() *cobra.Command {
	var (
		appDir  string
		outFile string
		pkg     string
	)
	c := &cobra.Command{
		Use:   "generate",
		Short: "Scan app/ and write zz_routes_gen.go",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadCfg(cmd)
			if err != nil {
				return err
			}
			if appDir == "" {
				appDir = cfg.Build.AppDir
			}
			if outFile == "" {
				outFile = "zz_routes_gen.go"
			}
			if err := router.Generate(router.GenerateOptions{
				AppDir:      appDir,
				OutFile:     outFile,
				PackageName: pkg,
			}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", outFile)
			return nil
		},
	}
	c.Flags().StringVar(&appDir, "app", "", "app directory (default from config)")
	c.Flags().StringVar(&outFile, "out", "", "output Go file (default zz_routes_gen.go)")
	c.Flags().StringVar(&pkg, "package", "main", "Go package name for generated file")
	return c
}

func cmdCache() *cobra.Command {
	c := &cobra.Command{
		Use:   "cache",
		Short: "Cache utilities",
	}
	clear := &cobra.Command{
		Use:   "clear",
		Short: "Clear the configured cache store (memory/disk/redis)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadCfg(cmd)
			if err != nil {
				return err
			}
			store, err := cache.New(cache.Options{
				Driver:     cfg.Cache.Driver,
				TTL:        cfg.Cache.TTL,
				DiskDir:    cfg.Cache.DiskDir,
				RedisURL:   cfg.Cache.RedisURL,
				MaxEntries: cfg.Cache.MaxEntries,
			})
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if err := store.Clear(ctx); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "cache cleared (driver=%s)\n", cfg.CacheDriver())
			return nil
		},
	}
	c.AddCommand(clear)
	return c
}
