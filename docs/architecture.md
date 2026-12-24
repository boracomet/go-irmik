# Architecture

Irmik is a Gin meta-framework. The public SDK lives under `irmik/`; CLI and build tooling under `cmd/` and `internal/`. The core promise is file-based routes, render modes, and security-minded admin helpers. Root `go get` is the core module; AWS/GORM/OTel/gRPC/asynq are nested modules (see [catalog.md](catalog.md)).

## Request path (SSR / ISR)

1. Gin matches a file-based route from `app/` discovery.
2. Optional **loader** returns view data (`MountOptions.Loaders`). `router.ErrNotFound` ends the request with a 404 and `app/not-found.html`.
3. **render.Engine** compiles `page.html` and each **layout.html** once (Clone of shared partials so `{{define}}`/`{{block}}` stay per-page), then wraps the layout chain (root → leaf). Disk edits are visible after `Reload`.
4. Template helpers: `tmplfunc` (`dict`, `slugify`, …) + **island** FuncMap (`island`, `islandRuntime`).
5. **ISR:** look up `cache.Key("GET", path, locale)` (HEAD shares the GET key); on HIT/STALE serve body with weak `ETag` and `X-Cache`; revalidate in background when stale using the same loader path as the request; on MISS render and `Set`.
6. **Development only:** `devtools` injects the overlay script into HTML and serves `/_irmik/dev/*` (badge, errors, live reload).
7. When no route matches, a file of that name in `public/` or `out/` is served from the site root (`/robots.txt`, `/favicon.ico`).

## Build path (SSG / ISR seed)

`irmik build` runs your own `main.go` with `IRMIK_EXPORT=1`. `App.Run` then calls `App.Export` and returns instead of listening, so pages are built with your loaders and template functions. Use `App.Exporting()` to skip setup a build does not need.

1. Optional Vite `npm run build` for islands → `public/islands`.
2. Discover routes; skip pure SSR.
3. Expand dynamic segments via `MountOptions.Paths` or **content collections** (`ContentPaths`).
4. Write `out/**/index.html`, seed ISR cache entries (disk and Redis; a memory cache ends with the build process).
5. Emit `sitemap.xml` + `robots.txt` through `irmik/seo`.

## Layer diagram

```mermaid
flowchart TB
  CLI["cmd/irmik"] --> App["irmik.App"]
  App --> Engine["gin.Engine"]
  App --> Router["irmik/router"]
  App --> Render["irmik/render"]
  App --> Cache["irmik/cache"]
  App --> Content["irmik/content"]
  App --> SEO["irmik/seo"]
  Router --> Modes["SSR · SSG · ISR · Static · CSR"]
  Render --> Islands["irmik/island + Vite"]
  subgraph optin [Opt-in — import only]
    Auth["auth · session · csrf · rbac"]
    Data["db · migrate · gormx"]
    RT["sse · ws"]
    AdminAPI["admin · api · paginate · htmx"]
    Catalog["upload · queue · mail · …"]
  end
  optin -.-> Engine
```

## Packages

### Core (used by a typical `irmik.New` app)

| Package | Role |
|---------|------|
| `irmik` | `App`, lifecycle, `AdaptLoader` |
| `irmik/router` | Discover + Gin handlers per mode |
| `irmik/render` | `html/template` engine |
| `irmik/island` | Vite manifest / dev URLs |
| `irmik/content` | Markdown + frontmatter |
| `irmik/seo` | Head tags, sitemap, robots |
| `irmik/cache` | memory / disk; Redis via `cache/redisx` |
| `irmik/middleware` | Recovery, request ID, health, secure headers, rate limit |
| `irmik/config` | `irmik.yaml` + env |
| `irmik/plugin` | before/after start/build/stop hooks |
| `irmik/tmplfunc`, `slug`, `fsutil`, `meta`, `lifecycle` | shared helpers |
| `internal/cli`, `internal/build`, `internal/hmr` | CLI plumbing |

### Major opt-in (import to link; nested modules need their own `go get`)

| Package | Role | Docs |
|---------|------|------|
| `irmik/session`, `session/redisx`, `csrf` | Cookie sessions + CSRF | [auth.md](auth.md) |
| `irmik/auth`, `irmik/rbac`, `rbac/store` | Login/JWT/passwords/OAuth stubs + RBAC | [auth.md](auth.md), [rbac.md](rbac.md) |
| `irmik/db`, `db/sqlite\|postgres\|mysql`, `migrate` | SQL + migrations (root module) | [database.md](database.md) |
| `irmik/db/gormx` | Optional GORM (nested module) | [database.md](database.md) |
| `irmik/sse`, `irmik/ws` | SSE + WebSocket hubs | [realtime.md](realtime.md) |
| `irmik/admin`, `api`, `paginate`, `htmx` | Admin UI + REST `/api/v1` | [admin.md](admin.md), [api.md](api.md) |
| `irmik/validate`, `forms`, `cors`, `audit`, `health`, … | Platform helpers | [catalog.md](catalog.md) |

Full module map: **[catalog.md](catalog.md)**.

## Config surface

Primary file: `irmik.yaml` (`app`, `server`, `cache`, `database`, `session`, `auth`, `build`, `content`, `seo`, `islands`, `i18n`, `realtime`). Env overrides: `IRMIK_ENV`, `IRMIK_BASE_URL`, `IRMIK_PORT`, `IRMIK_CACHE_DRIVER`, `REDIS_URL`, `DATABASE_URL`, `IRMIK_JWT_SECRET`, `IRMIK_SESSION_DRIVER`, …

## Non-goals (core)

Full i18n URL maps, minify-on-serve, a DI container, GraphQL-in-core, and a mandatory CMS/admin generator are out of scope for the core. Opt-in platform packages live beside it — see [catalog.md](catalog.md) and [roadmap.md](roadmap.md).

Related: [auth.md](auth.md) · [rbac.md](rbac.md) · [database.md](database.md) · [realtime.md](realtime.md) · [admin.md](admin.md) · [api.md](api.md) · [security.md](security.md) · [devtools.md](devtools.md)
