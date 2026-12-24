// Package httpx holds HTTP helpers shared by the middleware packages.
package httpx

import (
	"net/http"
	"strconv"
	"strings"
)

// AddVary adds name to the Vary header and keeps the values already there.
// Header.Set would drop what another middleware added, and a shared cache could
// then serve one client's variant to another.
func AddVary(h http.Header, name string) {
	for _, line := range h.Values("Vary") {
		for v := range strings.SplitSeq(line, ",") {
			if v = strings.TrimSpace(v); v == "*" || strings.EqualFold(v, name) {
				return
			}
		}
	}
	h.Add("Vary", name)
}

// AcceptsEncoding reports whether an Accept-Encoding header allows coding.
// It honors q=0 ("gzip;q=0" means "not gzip") and the "*" wildcard.
func AcceptsEncoding(header, coding string) bool {
	wildcard := false
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		name = strings.TrimSpace(name)
		switch {
		case strings.EqualFold(name, coding):
			return qualityAboveZero(params)
		case name == "*":
			wildcard = qualityAboveZero(params)
		}
	}
	return wildcard
}

func qualityAboveZero(params string) bool {
	key, val, ok := strings.Cut(strings.TrimSpace(params), "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
		return true
	}
	q, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
	return err == nil && q > 0
}

// ETagMatches reports whether an If-None-Match header matches etag, using the
// weak comparison RFC 9110 requires for that header. The header may be "*" or a
// list of tags.
func ETagMatches(ifNoneMatch, etag string) bool {
	if strings.TrimSpace(ifNoneMatch) == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for tag := range strings.SplitSeq(ifNoneMatch, ",") {
		if strings.TrimPrefix(strings.TrimSpace(tag), "W/") == want {
			return true
		}
	}
	return false
}
