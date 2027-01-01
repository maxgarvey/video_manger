package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
)

// staticHandler serves /static/. Browsers keep the files but check each time
// that they still match, so that a page never runs scripts of an older version.
func staticHandler() http.Handler {
	etags := map[string]string{}
	fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error { //nolint:errcheck // embedded
		if err != nil || d.IsDir() {
			return err
		}
		data, err := staticFS.ReadFile(p)
		sum := sha256.Sum256(data)
		etags["/"+p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return err
	})
	files := http.FileServer(http.FS(staticFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tag, ok := etags[r.URL.Path]; ok {
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "no-cache")
			// Set here because Windows takes types from the registry, where
			// other programs may have changed them.
			switch path.Ext(r.URL.Path) {
			case ".js":
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			case ".css":
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
			}
		}
		files.ServeHTTP(w, r)
	})
}
