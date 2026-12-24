<p align="center"><img src="site/img/irmik-640.webp" alt="Irmik" width="320" /></p>

# Irmik

[![CI](https://github.com/boracomet/go-irmik/actions/workflows/ci.yml/badge.svg)](https://github.com/boracomet/go-irmik/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/boracomet/go-irmik.svg)](https://pkg.go.dev/github.com/boracomet/go-irmik)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Keep Gin. Stop rebuilding the application layer.**

`app.Engine` is still `*gin.Engine`. Irmik is the application layer (file
routes, SSR/SSG/ISR, opt-in session/CSRF/RBAC/HTMX admin) so you stop
reproducing it. JSON-only APIs stay on Gin. The thin core is true
because heavy catalog (GORM, S3, OTel, gRPC, asynq) lives in nested modules —
this is not a megakit.

It is for:
- Admin and internal tools that need sessions, CSRF, RBAC, and HTMX.
- Server-rendered sites with file-based routes.

Requires Go 1.26 or newer. What changed lately: [changelog](CHANGELOG.md).

## Quick start

```sh
go install github.com/boracomet/go-irmik/cmd/irmik@latest
irmik new hello          # add --admin for an /admin with login, CSRF and rate limits
cd hello
irmik dev                # http://127.0.0.1:8080
```

`irmik dev` reloads templates in the browser and restarts the app when Go files
change. `irmik build` writes the prerendered pages to `out/`, and `irmik start`
runs the app in production mode. All three run your own `main.go`, so loaders,
template functions and middleware behave the same everywhere. `go run .` works too.

A page is a folder in `app/`. A loader gives it data, and everything you already
have in Gin stays on `app.Engine`:

```go
cfg, err := config.Load("irmik.yaml")
if err != nil {
	log.Fatal(err)
}
app, err := irmik.New(cfg)
if err != nil {
	log.Fatal(err)
}
app.Engine.GET("/api/posts", listPosts) // plain Gin

err = app.MountPages(irmik.MountOptions{
	Loaders: map[string]router.Loader{
		"/blog/:slug": irmik.AdaptLoader(post), // app/blog/[slug]/page.html
	},
})
if err != nil {
	log.Fatal(err)
}
if err := app.Run(context.Background()); err != nil {
	log.Fatal(err)
}
```

A loader that returns `router.ErrNotFound` answers 404 with `app/not-found.html`.
See [examples/admin](examples/admin) for a complete admin and API app.

For production, set `IRMIK_JWT_SECRET` to a strong random value if you use
`EnableAuth`. Outside development the app does not start with an empty, short or
demo secret. Do not store access tokens in `localStorage`; use an httpOnly BFF
cookie or a server session.

Core lives in the root module:

```sh
go get github.com/boracomet/go-irmik
```

That does **not** download AWS, GORM, the OpenTelemetry SDK, gRPC, or asynq.
SQL drivers, Redis, migrate, and similar opt-in packages that still live in
the root module are downloaded with it; they are linked only if you import them.

Heavy catalog backends are **nested modules**. Import paths are unchanged;
`go get` the nested path when you need one:

```sh
go get github.com/boracomet/go-irmik/irmik/db/gormx
go get github.com/boracomet/go-irmik/irmik/storage/s3x
go get github.com/boracomet/go-irmik/irmik/observe/otelx
go get github.com/boracomet/go-irmik/irmik/grpcx
go get github.com/boracomet/go-irmik/irmik/queue/asynqx
```

Nested modules have their own version tags, such as `irmik/db/gormx/v0.2.1`.
See [catalog](docs/catalog.md).

Links: [catalog](docs/catalog.md) · [auth](docs/auth.md) ·
[security](docs/security.md) · [devtools](docs/devtools.md) ·
[comparison](docs/compare.md) · [changelog](CHANGELOG.md) ·
[examples](examples)

## License

[MIT](LICENSE)
