package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestStatic_RevalidatedByContent(t *testing.T) {
	h := newTestServer(t).routes()
	get := func(path, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	first := get("/static/css/app.css", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "no-cache" || !strings.HasPrefix(first.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("%d %v", first.Code, first.Header())
	}
	if again := get("/static/css/app.css", tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("unchanged file: %d, %d bytes", again.Code, again.Body.Len())
	}
	if other := get("/static/js/app.js", tag); other.Code != 200 || !strings.HasPrefix(other.Header().Get("Content-Type"), "text/javascript") {
		t.Errorf("another file with that tag: %d %v", other.Code, other.Header())
	}
	if missing := get("/static/js/none.js", ""); missing.Code != 404 {
		t.Errorf("missing file: %d", missing.Code)
	}
}

// The scripts can't contain template actions, so settings reach them as
// attributes of the page's body.
func TestIndex_PassesSettingsToScripts(t *testing.T) {
	srv := newTestServer(t)
	page := func() string { return do(srv, "GET", "/", fromPC, nil).Body.String() }
	if body := page(); strings.Contains(body, "data-roku-enabled") || strings.Contains(body, "data-autoplay-random") {
		t.Error("on by default")
	}
	enableRoku(t, srv)
	if body := page(); !strings.Contains(body, `data-roku-enabled="true"`) {
		t.Error("Roku setting missing")
	}
	for _, m := range regexp.MustCompile(`(?:src|href)="(/static/[^"]+)"`).FindAllStringSubmatch(page(), -1) {
		if code := do(srv, "GET", m[1], fromPC, nil).Code; code != 200 {
			t.Errorf("%s: %d", m[1], code)
		}
	}
}
