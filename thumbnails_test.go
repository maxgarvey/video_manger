package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestThumbnailDir_OnePerDatabase(t *testing.T) {
	a, b := thumbnailDir(filepath.Join("lib", "movies.db")), thumbnailDir(filepath.Join("lib", "shows.db"))
	if a != filepath.Join("lib", "movies_thumbnails") || a == b {
		t.Errorf("%q and %q", a, b)
	}
}

func TestOwnThumbnails(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()
	dir := t.TempDir()
	v := addTestVideo(t, srv, filepath.Join(dir, "a.mp4"))
	keep := addTestVideo(t, srv, filepath.Join(dir, "b.mp4"))
	own := func(id int64) string { return filepath.Join(srv.thumbDir, itoa(id)+".jpg") }
	get := func(id int64) int { return do(srv, "GET", "/videos/"+itoa(id)+"/thumbnail", fromRoku, nil).Code }
	for _, id := range []int64{v.ID, keep.ID, 999} {
		writeFile(t, own(id), "jpeg")
		srv.store.UpdateVideoThumbnail(ctx, id, itoa(id)+".jpg") //nolint:errcheck
	}
	writeFile(t, filepath.Join(srv.thumbDir, "holiday.jpg"), "not ours")
	if got := get(v.ID); got != http.StatusOK {
		t.Errorf("serve: %d", got)
	}

	// Moving the video must not touch it.
	v, _ = srv.store.GetVideo(ctx, v.ID)
	srv.moveVideoThumbnail(ctx, v, t.TempDir())
	if got := get(v.ID); got != http.StatusOK {
		t.Errorf("after moving the video: %d", got)
	}

	srv.pruneThumbnails(ctx)
	for path, want := range map[string]bool{own(v.ID): true, own(keep.ID): true, own(999): false, filepath.Join(srv.thumbDir, "holiday.jpg"): true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("after pruning, %s exists: %v", filepath.Base(path), err == nil)
		}
	}

	do(srv, "DELETE", "/videos/"+itoa(v.ID), fromPC, nil)
	if _, err := os.Stat(own(v.ID)); !os.IsNotExist(err) {
		t.Error("thumbnail left behind by a deleted video")
	}

	// A missing one is forgotten, so that the next scan replaces it.
	os.Remove(own(keep.ID)) //nolint:errcheck
	if got := get(keep.ID); got != http.StatusNotFound {
		t.Errorf("missing: %d", got)
	}
	if got, _ := srv.store.GetVideo(ctx, keep.ID); got.ThumbnailPath != "" {
		t.Errorf("still %q", got.ThumbnailPath)
	}
}

// Thumbnails from older versions, or supplied by the user, are kept and used.
func TestFillThumbnail_UsesOneBesideVideo(t *testing.T) {
	srv := newTestServer(t)
	dir := t.TempDir()
	v := addTestVideo(t, srv, filepath.Join(dir, "a.mp4"))
	beside := filepath.Join(dir, "a_thumb.jpg")
	writeFile(t, beside, "mine")
	srv.fillThumbnail(v)
	if got, _ := srv.store.GetVideo(context.Background(), v.ID); got.ThumbnailPath != beside {
		t.Errorf("thumbnail %q", got.ThumbnailPath)
	}
	if _, err := os.Stat(srv.thumbDir); !os.IsNotExist(err) {
		t.Error("made another one")
	}
}

func TestMakeThumbnail(t *testing.T) {
	srv := newTestServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mp4")
	ff(t, "-f", "lavfi", "-i", "testsrc=s=160x120:r=10:d=2", path)
	v := addTestVideo(t, srv, path)
	beside := filepath.Join(dir, "a_thumb.jpg")
	writeFile(t, beside, "mine")
	srv.fillThumbnail(v)

	if code := do(srv, "POST", "/videos/"+itoa(v.ID)+"/thumbnail", fromPC, nil).Code; code != http.StatusOK {
		t.Fatalf("regenerate: %d", code)
	}
	rec := do(srv, "GET", "/videos/"+itoa(v.ID)+"/thumbnail", fromRoku, nil)
	if !strings.HasPrefix(rec.Body.String(), "\xff\xd8") {
		t.Error("not served the new picture")
	}
	if data, _ := os.ReadFile(beside); string(data) != "mine" {
		t.Error("the file beside the video was changed")
	}
}
