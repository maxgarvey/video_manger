package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/maxgarvey/video_manger/store"
)

func getJSON(t *testing.T, srv *server, path string, out any) {
	t.Helper()
	rec := do(srv, "GET", path, fromRoku, nil)
	if rec.Code != 200 {
		t.Fatalf("%s: status %d", path, rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func TestAPIHome(t *testing.T) {
	srv := newTestServer(t)
	srv.restrictLAN = true
	type home struct {
		Shelves []struct {
			Name   string
			Videos []struct {
				ID      int64
				Percent int
				Detail  string
			}
		}
	}
	var h home
	getJSON(t, srv, "/api/home", &h)
	if h.Shelves == nil || len(h.Shelves) != 0 {
		t.Errorf("empty library: %+v", h)
	}
	ctx := context.Background()
	dir := t.TempDir()
	half := addTestVideo(t, srv, dir+"/Half.mp4")
	done := addTestVideo(t, srv, dir+"/Done.mp4")
	for id, pos := range map[int64]float64{half.ID: 3000, done.ID: 5900} {
		srv.store.UpdateVideoDuration(ctx, id, 6000) //nolint:errcheck
		srv.store.RecordWatch(ctx, id, pos)          //nolint:errcheck
	}
	h = home{}
	getJSON(t, srv, "/api/home", &h)
	if len(h.Shelves) != 2 || len(h.Shelves[0].Videos) != 1 || len(h.Shelves[1].Videos) != 2 {
		t.Fatalf("shelves: %+v", h)
	}
	if v := h.Shelves[0].Videos[0]; v.ID != half.ID || v.Percent != 50 || v.Detail != "51 min left" {
		t.Errorf("continue watching: %+v", v)
	}
}

func TestNextEpisode(t *testing.T) {
	ep := func(id int64, season, episode int) store.Video {
		return store.Video{ID: id, SeasonNumber: season, EpisodeNumber: episode}
	}
	eps := []store.Video{ep(1, 1, 1), ep(2, 1, 2), ep(3, 1, 2), ep(4, 2, 1)}
	for id, want := range map[int64]int64{1: 2, 2: 4, 3: 4, 4: 0, 99: 0} {
		var got int64
		if n := nextEpisode(eps, id); n != nil {
			got = n.ID
		}
		if got != want {
			t.Errorf("after %d: got %d, want %d", id, got, want)
		}
	}
	srv := newTestServer(t)
	v := addTestVideo(t, srv, t.TempDir()+"/Film.mp4")
	var out struct{ Video *apiVideo }
	getJSON(t, srv, "/api/videos/"+itoa(v.ID)+"/next", &out)
	if out.Video != nil {
		t.Errorf("a film has no next episode, got %+v", out.Video)
	}
}

func TestLibraryIdentity(t *testing.T) {
	type info struct{ ID, Name string }
	srv, other := newTestServer(t), newTestServer(t)
	srv.store.AddDirectory(context.Background(), "/media/Movies") //nolint:errcheck
	var a, again, b info
	getJSON(t, srv, "/info", &a)
	getJSON(t, srv, "/info", &again)
	getJSON(t, other, "/info", &b)
	if a.ID == "" || a.ID != again.ID || a.ID == b.ID {
		t.Errorf("ids: %q, then %q, other %q", a.ID, again.ID, b.ID)
	}
	if a.Name != "Movies" {
		t.Errorf("name = %q", a.Name)
	}
}

func TestSeveralServersCanBeDiscovered(t *testing.T) {
	a, err := listenDiscovery()
	if err != nil {
		t.Skip("no discovery port free:", err)
	}
	defer a.Close() //nolint:errcheck
	b, err := listenDiscovery()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close() //nolint:errcheck
	if a.LocalAddr().String() == b.LocalAddr().String() {
		t.Error("two servers share a discovery port")
	}
}
