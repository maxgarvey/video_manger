package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func browse(t *testing.T, srv *server, q url.Values) apiListing {
	t.Helper()
	rec := do(srv, "GET", "/api/browse?"+q.Encode(), fromRoku, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("browse %v: status %d", q, rec.Code)
	}
	var l apiListing
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

// addTree registers a directory holding the given empty files and scans it.
func addTree(t *testing.T, srv *server, name string, files ...string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, err := srv.store.AddDirectory(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	srv.syncDir(d)
}

func TestBrowse(t *testing.T) {
	srv := newTestServer(t)
	srv.restrictLAN = true
	addTree(t, srv, "Movies",
		"Loose.mp4",
		"Solo/Solo.mkv", // one video: shown as itself
		"Marvel/Iron Man.mkv", "Marvel/Phase 2/Thor.mkv", "Marvel/Phase 2/Ant.mkv",
		"Show/Season 1/e1.mkv", "Show/Season 1/e2.mkv", // nothing to choose at "Show"
		"Marvelous/a.mkv", "Marvelous/b.mkv")

	top := browse(t, srv, nil)
	if len(top.Folders) != 3 || len(top.Videos) != 2 {
		t.Fatalf("top: %+v", top)
	}
	m := top.Folders[0]
	if m.Name != "Marvel" || m.Count != 3 || top.Folders[2].Name != "Show / Season 1" {
		t.Errorf("folders: %+v", top.Folders)
	}
	if got := top.Videos[1].Location; got != "Movies / Solo / Solo.mkv" {
		t.Errorf("location %q", got)
	}
	in := browse(t, srv, url.Values{"dir": {strconv.FormatInt(m.DirID, 10)}, "path": {m.Path}})
	if len(in.Videos) != 1 || len(in.Folders) != 1 || in.Folders[0].Name != "Phase 2" || in.Folders[0].Path != "Marvel/Phase 2" {
		t.Errorf("Marvel: %+v", in)
	}

	// With two registered directories the top level tells them apart.
	addTree(t, srv, "Kids", "x.mp4", "y.mp4")
	top = browse(t, srv, nil)
	if len(top.Folders) != 2 || top.Folders[0].Name != "Kids" || top.Folders[1].Count != 9 {
		t.Errorf("two directories: %+v", top.Folders)
	}
	if got := do(srv, "GET", "/api/browse?dir=x", fromRoku, nil).Code; got != http.StatusBadRequest {
		t.Errorf("bad dir: status %d", got)
	}
}

func TestBrowse_Order(t *testing.T) {
	srv := newTestServer(t)
	srv.restrictLAN = true
	addTree(t, srv, "Movies", "B.mp4", "Old/a.mkv", "Old/b.mkv")
	ctx := context.Background()
	all, _ := srv.store.ListVideos(ctx)
	root, dir := all[0].RootPath, all[0].DirectoryID
	for _, f := range []string{"New/c.mkv", "New/d.mkv", "Z.mp4", "A.mp4"} { // added later, in this order
		p := filepath.Join(root, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755) //nolint:errcheck
		if _, err := srv.store.UpsertVideo(ctx, dir, filepath.Dir(p), filepath.Base(p)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(order, want string) {
		t.Helper()
		l := browse(t, srv, url.Values{"order": {order}})
		got := l.Order + ":"
		for _, f := range l.Folders {
			got += " " + f.Name + "/"
		}
		for _, v := range l.Videos {
			got += " " + v.Title
		}
		if got != want {
			t.Errorf("order %q: got %q, want %q", order, got, want)
		}
	}
	check("", "title: New/ Old/ A.mp4 B.mp4 Z.mp4")
	check("added", "added: New/ Old/ A.mp4 Z.mp4 B.mp4")
	check("bogus", "title: New/ Old/ A.mp4 B.mp4 Z.mp4")

	// Finished videos go, part-watched ones stay, and a folder with one video
	// left gives way to it.
	all, _ = srv.store.ListVideos(ctx)
	for _, v := range all {
		switch v.Filename {
		case "Z.mp4", "a.mkv":
			srv.store.MarkWatched(ctx, v.ID) //nolint:errcheck
		case "A.mp4":
			srv.store.UpdateVideoDuration(ctx, v.ID, 6000) //nolint:errcheck
			srv.store.RecordWatch(ctx, v.ID, 3000)         //nolint:errcheck
		}
	}
	check("unwatched", "unwatched: New/ A.mp4 B.mp4 b.mkv")
}

func TestSearch_IgnoresPunctuation(t *testing.T) {
	srv := newTestServer(t)
	addTree(t, srv, "Movies", "The.Dark.Knight.2008.mkv", "Spider-Man_2.avi", "Schindler's List.mp4", "Trilogy/Part One.mkv")
	for q, want := range map[string]int{
		"dark knight": 1, "knight dark": 1, "The.Dark": 1, "spiderman": 1, "spider man 2": 1,
		"schindlers list": 1, "trilogy": 1, "dark spider": 0, "2": 2,
	} {
		vs, err := srv.store.SearchVideos(context.Background(), q)
		if err != nil || len(vs) != want {
			t.Errorf("%q: %d results (err %v), want %d", q, len(vs), err, want)
		}
	}
}

// Every movie must be listed before the slow thumbnail work begins.
func TestSyncDir_ListsBeforeDetails(t *testing.T) {
	srv := newTestServer(t)
	root := t.TempDir()
	ff(t, "-f", "lavfi", "-i", "testsrc=s=320x180:d=20", filepath.Join(root, "a.mp4"))
	os.WriteFile(filepath.Join(root, "z.mp4"), nil, 0o644) //nolint:errcheck
	d, _ := srv.store.AddDirectory(context.Background(), root)
	done := make(chan struct{})
	go func() { srv.syncDir(d); close(done) }()
	for {
		vs, _ := srv.store.ListVideos(context.Background())
		if len(vs) > 0 && vs[0].ThumbnailPath != "" && len(vs) != 2 {
			t.Fatal("thumbnail made before the listing finished")
		}
		select {
		case <-done:
			vs, _ = srv.store.ListVideos(context.Background())
			if len(vs) != 2 || vs[0].ThumbnailPath == "" || vs[0].DurationS < 19 {
				t.Fatalf("after scan: %+v", vs)
			}
			return
		default:
		}
	}
}

func TestAPIVideoDisplayFields(t *testing.T) {
	srv := newTestServer(t)
	addTree(t, srv, "Movies", "Marvel/Iron.Man.2008.1080p.mkv", "Marvel/Thor.mkv")
	v := browse(t, srv, url.Values{}).Videos
	if len(v) == 0 {
		f := browse(t, srv, url.Values{}).Folders[0]
		v = browse(t, srv, url.Values{"dir": {strconv.FormatInt(f.DirID, 10)}, "path": {f.Path}}).Videos
	}
	if len(v) != 2 {
		t.Fatalf("videos: %+v", v)
	}
	if v[0].DisplayTitle != "Iron Man (2008)" || v[0].Title != "Iron.Man.2008.1080p.mkv" || v[0].Folder != "Movies / Marvel" {
		t.Errorf("got %q, %q in %q", v[0].DisplayTitle, v[0].Title, v[0].Folder)
	}
}
