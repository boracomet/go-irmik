# Dev overlay

When `cfg.IsDev()`, `irmik.New` injects a bottom-left badge into HTML responses.
Click it for:

- Template / window / unhandled-promise errors
- Discovered file routes
- Listen address and environment

In development the app watches `app/`, `templates/` and `public/` itself, so
`go run .` reloads the browser too. A template parse error does not refresh; it
appears in the panel instead.

`irmik dev` also rebuilds and restarts the app when Go files, new pages,
`irmik.yaml` or `.env` change, then reloads open tabs. If the new version does
not compile, the running one stays up and the error is in the terminal. When the
project has Vite installed, `irmik dev` starts it as well.

Island (Vite) compile errors use Vite’s own overlay. Production
(`env: production` / `irmik start`) does not mount `/_irmik/dev/*`.
