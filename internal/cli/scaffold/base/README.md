# __NAME__

```sh
go run .          # http://127.0.0.1:8080, reloads templates on save
```

With the `irmik` command:

```sh
irmik dev         # also restarts when Go files change
irmik build       # writes the ssg/isr pages to out/
irmik start       # production mode
```

| Path | What |
|------|------|
| `app/page.html` | `/`, rendered on each request with data from `main.go` |
| `app/about/page.html` | `/about`, prerendered (`mode: ssg` in `_meta.yaml`) |
| `app/layout.html` | wraps every page |
| `app/not-found.html` | the 404 page |
| `public/` | static files, served at the site root |
| `irmik.yaml` | configuration; `.env` and the environment override it |
