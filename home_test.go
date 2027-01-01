package main

import (
	"context"
	"strings"
	"testing"
)

func TestTidyName(t *testing.T) {
	for in, want := range map[string]string{
		"10.To.Midnight.1983.1080p.BluRay.x264.AAC-[YTS.MX].mp4": "10 To Midnight (1983)",
		"Iron Man (2008) [1080p].mkv":                            "Iron Man (2008)",
		"2001.A.Space.Odyssey.1968.mkv":                          "2001 A Space Odyssey (1968)",
		"1917.2019.1080p.mkv":                                    "1917 (2019)",
		"Show.S01E02.The.Pilot.720p.WEB-DL.mkv":                  "Show S01E02 The Pilot",
		"Mr. Bean.avi":                                           "Mr. Bean",
		"Blade.Runner.2049.2017.1080p.BluRay.mkv":                "Blade Runner 2049 (2017)",
		"Blade Runner 2049 [1080p].mkv":                          "Blade Runner 2049",
		"Wonder.Woman.1984.2020.1080p.mkv":                       "Wonder Woman 1984 (2020)",
		"1984.mp4":                                               "1984",
		"home_video.mov":                                         "home video",
	} {
		if got := tidyName(in); got != want {
			t.Errorf("tidyName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHome(t *testing.T) {
	srv := newTestServer(t)
	srv.restrictLAN = true
	if body := do(srv, "GET", "/home", fromPC, nil).Body.String(); !strings.Contains(body, "Nothing here yet") {
		t.Errorf("empty library: %s", body)
	}
	ctx := context.Background()
	dir := t.TempDir()
	for name, pos := range map[string]float64{"Half.mp4": 3000, "Done.mp4": 5900, "Peeked.mp4": 5, "Unseen.mp4": 0} {
		v := addTestVideo(t, srv, dir+"/"+name)
		if err := srv.store.UpdateVideoDuration(ctx, v.ID, 6000); err != nil {
			t.Fatal(err)
		}
		if pos > 0 {
			srv.store.RecordWatch(ctx, v.ID, pos) //nolint:errcheck
		}
	}
	body := do(srv, "GET", "/home", fromPC, nil).Body.String()
	resume, rest, ok1 := strings.Cut(body, "Recently watched")
	recent, added, ok2 := strings.Cut(rest, "Recently added")
	if !ok1 || !ok2 {
		t.Fatalf("shelves missing: %s", body)
	}
	if !strings.Contains(resume, "Half") || !strings.Contains(resume, "width:50%") || !strings.Contains(resume, "51 min left") {
		t.Errorf("continue watching: %s", resume)
	}
	if strings.Contains(resume, "Done") || strings.Contains(resume, "Peeked") {
		t.Error("finished or barely started videos offered to continue")
	}
	if !strings.Contains(recent, "Done") || !strings.Contains(recent, "Peeked") || strings.Contains(recent, "Unseen") {
		t.Errorf("recently watched: %s", recent)
	}
	if !strings.Contains(added, "Unseen") {
		t.Error("recently added lacks a new video")
	}
	if !strings.Contains(body, "card-remove") || strings.Contains(do(srv, "GET", "/home", fromRoku, nil).Body.String(), "card-remove") {
		t.Error("only this computer should be offered removal from history")
	}
}

func TestAutoplayOnlyWhenChosen(t *testing.T) {
	srv := newTestServer(t)
	const start = `data-autoplay-random="true"`
	script, _ := staticFS.ReadFile("static/js/app.js")
	if !strings.Contains(string(script), "if (document.body.dataset.autoplayRandom) {") {
		t.Error("the page's script doesn't read the setting")
	}
	if strings.Contains(do(srv, "GET", "/", fromPC, nil).Body.String(), start) {
		t.Error("a new library should open on the home screen")
	}
	srv.store.SaveSettings(context.Background(), map[string]string{"autoplay_random": "true"}) //nolint:errcheck
	if !strings.Contains(do(srv, "GET", "/", fromPC, nil).Body.String(), start) {
		t.Error("autoplay setting ignored")
	}
}
