package cache

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Key builds an ISR/page cache key from method, path, and locale.
// HEAD shares the GET key so a HEAD after GET is a cache hit.
// Example: GET|/blog/hello|en
func Key(method, path, locale string) string {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" || method == http.MethodHead {
		method = "GET"
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = "en"
	}
	return fmt.Sprintf("%s|%s|%s", method, path, locale)
}

// PageKey is Key with the request's query string folded into the path, so
// /blog?page=2 does not share an entry with /blog?page=1. Parameters are
// sorted, so ?a=1&b=2 and ?b=2&a=1 share one entry. With an empty query it
// returns exactly Key(method, path, locale), which keeps keys seeded by
// `irmik build` valid.
func PageKey(method, path, rawQuery, locale string) string {
	q := canonicalQuery(rawQuery)
	if q == "" {
		return Key(method, path, locale)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/"
	}
	return Key(method, path+"?"+q, locale)
}

func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		// Malformed escapes: keep the raw form so it still gets its own entry.
		return raw
	}
	return vals.Encode()
}

func unixNano(n int64) time.Time {
	return time.Unix(0, n)
}
