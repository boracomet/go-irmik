# Irmik Blog example

Reference app for file-based routes, Markdown content, ISR, and a React/Vite island.

## Routes

| Path | Mode | Notes |
|------|------|-------|
| `/` | SSR | Home + Counter island |
| `/about` | SSG | Pre-rendered at build |
| `/blog` | SSR | Lists `content/posts` |
| `/blog/:slug` | ISR | Revalidate every 60s |

## Run (dev)

From this directory:

```bash
npm install                      # once, for the React island
go run ../../cmd/irmik dev       # app on :8080 and Vite on :5173
```

`go run .` works too. Then start Vite yourself with `npm run dev`.

## Build

```bash
npm run build                    # islands → public/islands
go run ../../cmd/irmik build     # pages → out/
go run ../../cmd/irmik start     # production mode
```

SSG/ISR HTML lands in `out/` with `sitemap.xml` and `robots.txt`. Content-driven paths expand `/blog/:slug` from `content/posts`.

## Layout

```text
app/                 # pages + _meta.yaml
content/posts/       # Markdown + frontmatter
islands/Counter.tsx  # React island
public/style.css
irmik.yaml
main.go              # loaders + seoHead helper
```
