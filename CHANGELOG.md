# Changelog

## v0.4.0 - unreleased

A pass over the whole repository: security fixes, a CLI that runs your own program, and current Go idioms and dependencies. Still requires Go 1.26 or newer. CI now also tests Go 1.27.

**Security**

- **`auth`: a refresh token no longer works as an access token.** Both were signed the same way, so `RequireJWT` accepted a refresh token as a bearer token, even after `RevokeUser`. Tokens now carry a type and each parser checks it. *Everyone has to log in again after the upgrade,* because older tokens have no type.
- **`auth`: deleted users lose their session.** `RequireAuthSession` let a request through when the `InjectSessionUser` lookup returned no user or an error. It now answers 401.
- **`upload`: the file's content decides its type.** The client's `Content-Type` was trusted, so HTML labelled `image/png` was stored. `image/*` no longer includes SVG; name `image/svg+xml` to accept it. A second upload with the same name gets a new name instead of an error, and `AllowAnyMIME` works.
- **`storage`: local files stay inside the root**, also through symbolic links (`os.Root`). Links that point outside the store stop working.
- **`middleware`: rate limits have bounded memory and count IPv6 clients per /64.** Responses carry `Retry-After`.
- **`imagex`: images over 50 million pixels are refused** with `ErrTooManyPixels` before they are decoded. `Options.MaxPixels` changes the limit for `Transform` and `Variants`.
- **`mail`: headers are encoded**, so a line break in a subject or address cannot add headers. SMTP follows the context and uses STARTTLS when the server offers it.
- `auth.CheckPassword` rejects malformed argon2 hashes, one form of which matched every password.
- The server has a 10 second limit for request headers, also when `readTimeout` is `0s`.
- New `csrf.CrossOrigin(trusted...)`: an origin check without a token or a session, on top of `http.CrossOriginProtection`.

**CLI**

- **`irmik build`, `dev` and `start` run your `main.go`.** They used to mount `app/` on their own, without your loaders, so built pages had empty headings. `--main` names another package directory.
- `irmik dev` restarts the app when Go files, pages, `irmik.yaml` or `.env` change, and keeps the running version when the new one does not compile. It starts Vite when the project has it installed.
- `irmik new` writes a small working project from embedded files and runs `go mod tidy`; `--admin` used to fail with "missing go.sum entry". New flags: `--module`, `--no-tidy`.
- New `App.Export` and `App.Exporting`, and `MountOptions.Paths` for the parameters of dynamic routes at build time.

**Pages**

- Loaders can return `router.ErrNotFound` (or `content.NotFoundError`) for a 404. `app/not-found.html` is the 404 page.
- Files in `public/` are served at the site root when no route matches, except HTML and dotfiles.
- In development, pages from an earlier `irmik build` no longer hide the current templates.
- Cached and prerendered pages answer `If-None-Match` with 304.
- `/ready` turns off as soon as shutdown begins, and `after_start` runs once the port is bound.

**Development mode**

- Error responses keep their status. The overlay turned a 403 into a 200.
- Event streams work. The overlay buffered them, so no event arrived.
- The overlay script is no longer added to HTMX partials.
- Open tabs reload after a restart, and an open tab no longer delays shutdown.
- React islands get the Fast Refresh preamble and keep their state on hot updates.

**Fixes**

- `queue`: a delayed job is no longer dropped when the request that queued it ends. `queue` and `scheduler` log errors and recover from panics.
- `admin.RenderOrRedirect` moves the browser address to the target page for HTMX requests. After a delete it stayed on `/items/3/delete`, which is a 404 on reload.
- `ws`: `Hub.Close` disconnects clients with a close frame.
- `cache`: `Clear` on a disk cache deletes only files the cache wrote.
- `session`: expired in-memory sessions are removed.
- `rbac/store`: MySQL returns `ErrUnsupportedDriver` instead of failing on SQL syntax.
- `cors`: `Vary: Origin` is also set on refused requests.
- `otelx`: `Setup` no longer fails on a schema URL conflict.
- `config`: `Addr()` is correct for IPv6 hosts.

**Behaviour to check when you upgrade**

- An app without `EnableAuth` starts in production without a JWT secret. With `EnableAuth`, the error now comes from `Run` instead of `New`.
- Everyone logs in again if you use JWT, SVG uploads must be named, and links out of a local store stop working (see Security).

**Project**

- Dependencies updated in all six modules, and in the npm files of the blog example and the islands scaffold.
- CI tests every module on Go 1.26 and 1.27 with `-race`, `go mod tidy -diff` and `govulncheck`, always on the newest patch release. Pull requests were failing because CI used a cached Go with known advisories.
- More linters, including `modernize` and `errorlint`.
- `site/`: a landing page in plain HTML and CSS.

## v0.3.1 - 2026-12-08

Bug-fix release on v0.3.0. No API removals. Still requires Go 1.26 or newer.

- **`auth`: revoking a user no longer locks them out.** `RevokeUser` made `Refresh` reject the user for the whole revocation window (7 days by default), including refresh tokens from a new login. Revocation now applies only to tokens issued before it. Custom `RefreshStore`s keep the old blanket check unless they implement the new optional `ScopedRevoker` interface.
- **ISR: the query string is part of the cache key.** `/blog?page=2` used to be served the cached page of `/blog?page=1`. Keys now come from `cache.PageKey`, with parameters sorted. A request without a query keeps the old key, so entries seeded by `irmik build` still hit.
- **Cache: memory and disk stores are bounded.** Both hold at most `cache.DefaultMaxEntries` (10,000) entries, configurable through `cache.maxEntries` / `cache.Options.MaxEntries`. When full, expired entries go first, then the least recently used (memory) or oldest written (disk) ones. Before this, expired entries were removed only when read again.
- Nested catalog modules `gormx`, `s3x`, and `asynqx` now require `github.com/boracomet/go-irmik v0.3.0` (in-repo `replace` unchanged), so consumers outside this repo get the v0.3.0 security fixes.
- `irmik new` pins `github.com/boracomet/go-irmik v0.3.1`.

## v0.3.0 - 2026-12-08

Security and dependency release. **Requires Go 1.26 or newer** (was 1.25): `golang.org/x/net` v0.60.0, which fixes five advisories, needs it.

- **Security: path traversal in SSG/static routes.** Catch-all routes (`[...slug]`) in `ssg` or `static` mode resolved encoded `..` segments outside `out/` and `public/`, so any readable file could be served. Lookups now stay inside those roots.
- **Sessions: cookie sent before the body.** A new or changed session was saved after the handler had written the response, so `Set-Cookie` never reached the client. First-time visitors lost their session and the first CSRF-protected form post always failed. The session is now saved right before headers go out.
- **Dependencies:** `golang.org/x/net` v0.60.0 (GO-2026-6603, -6610, -6611, -6612, -6617); `gorilla/websocket` pinned to the upstream fix commit `d67f41855da4` for GO-2026-6278 (no tagged release yet); OpenTelemetry 1.46.0, gRPC 1.83.2, AWS SDK config 1.32.40 in the nested modules; `x/crypto`, `x/sys`, `x/text`, `x/sync` follow.
- **CI:** Go 1.26.x (the new minimum; golangci-lint v2.11.3 is built with Go 1.26 and cannot read the 1.27 standard library), and `govulncheck` pinned to v1.10.0 instead of `@latest`, which had started to require a newer Go than CI ran.
- **`proxy`:** moved from the deprecated `ReverseProxy.Director` to `Rewrite`. `StripPrefix` now applies before the target base path is joined, so targets with a path (`http://up/base`) work. Inbound `X-Forwarded-*` headers are no longer trusted: `X-Forwarded-For` carries only the direct client IP, and `X-Forwarded-Host`/`-Proto` are now set. `Options.Director` still runs last.
- `irmik new` pins `github.com/boracomet/go-irmik v0.3.0`.
- Nested catalog modules `gormx`, `s3x`, and `asynqx` now require `github.com/boracomet/go-irmik v0.2.0` (in-repo `replace` unchanged).

## v0.2.0 - 2026-08-27

Honesty and correctness pass on v0.1.1. Catalog is frozen; no new packages.

- **Nested catalog modules** — `gormx`, `s3x`, `otelx`, `grpcx`, and `asynqx` are separate Go modules so `go get github.com/boracomet/go-irmik` no longer downloads AWS, GORM, the OTel SDK, gRPC, or asynq. Import paths are unchanged; `go get` the nested path. Repo `go.work` keeps local tests working.
- **WS hub** — `ServeHTTP` starts the event loop if `Start`/`Run` was skipped, so a forgotten `Start()` cannot deadlock the HTTP goroutine. Register/unregister do not hang after `Close`.
- **`EnableSecureHeaders`** replaces the config mounted in `New` instead of stacking a second middleware, so `Skip` flags actually drop defaults.
- **golangci-lint** — explicit small v2 set: govet, errcheck, staticcheck, unused, ineffassign, gofmt, goimports.
- **SSR template cache** — `render.Engine` compiles each page and layout once and reuses the parsed tree. `Reload` (and `SetFuncs` / `SetIslandFunc`) drop the cache so disk edits from `irmik dev` still apply.
- **ISR revalidate** runs the same loader path as the request (cloned GET + params) instead of skipping `*gin.Context` loaders.
- **SSE** clears the per-connection write deadline so `http.Server.WriteTimeout` does not kill streams; `App` sets `IdleTimeout` (default 60s).
- Router **500s** return a generic body and log the error with request id.
- **`irmik new`** pins `github.com/boracomet/go-irmik v0.2.0` (no sibling `replace`) and does not double-register `/health`.
- JWT refresh/revoke uses a `RefreshStore` (default process-local memory with TTL/GC). Not a multi-replica store.
- OAuth `GitHubStub` / `GoogleStub` replace the production-looking providers; `Exchange` always returns `ErrOAuthNotImplemented`.
- `Context.MustUser` panics when no user is present.
- `cache.New` errors on unknown drivers (same as session/queue).
- `queue.Memory` delayed-enqueue vs `Close` no longer panics on a closed channel.
- **HEAD** does not write a body; ISR cache keys are shared with GET.
- Plugin `after_start` / stop hook errors are logged. Production JWT secrets must be ≥32 characters (denylist kept).
- Docs: binary linking is opt-in via import; module download is not.
- Leftover: tiny `go.opentelemetry.io/otel/trace` and `otelhttp` may still appear as **indirect** root deps via golang-migrate; that is not the OTel SDK.

## v0.1.1

Responsive images and a development overlay. Production behavior is unchanged:
the overlay is not mounted outside `development`.

- **`irmik/imagex` pipeline** — opt-in `Pipeline` serves `/_irmik/img` and an
  `{{ img }}` helper that emits `srcset` (375 / 768 / 1440, WebP). Local files
  only; remote URLs and arbitrary widths are rejected. Hero images can set
  `priority` so they are not lazy-loaded.
- **Upload variants** — `Variants` / `WriteVariants` encode allowlisted widths
  at save time (`name-375.webp`, `name-1440.webp`) for admin media.
- **Dev overlay** — in development, HTML pages get a bottom-left Irmik badge.
  The panel lists template and window errors, file routes, and listen address.
  `irmik dev` reloads the browser after `app/` or `templates/` saves. Island
  compile errors stay in the Vite overlay.
- Docs: catalog, architecture, and this changelog.

## v0.1.0

This release establishes the first tagged Irmik baseline. CI now runs race tests,
linting, and vulnerability checks on main. Production applications reject empty
and known demo JWT secrets before they listen. WebSocket, CORS, proxy, upload,
and Markdown defaults now fail closed or require an explicit unsafe option.
JWT access tokens include a `jti`, and the auth package supports rotating
refresh tokens and user-level refresh revocation. `MiddlewareJWT` treats a
present invalid token as unauthorized. The CLI adds `irmik new` for a small
local starter. The admin example includes a Next.js BFF pattern that keeps
tokens out of browser JavaScript. Framework defaults now bind to localhost,
sanitize request IDs, and minimize readiness responses. The README is short,
English-only, and points to focused documentation.
