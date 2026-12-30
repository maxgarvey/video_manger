package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxgarvey/video_manger/metadata"
)

// A file first seen half-copied must get its duration once it is complete.
func TestSyncDir_ReadsFileAgainOnceCopied(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "movie.mp4")
	ff(t, "-f", "lavfi", "-i", "testsrc=s=160x120:r=10:d=3", p)
	full, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, full[:len(full)/2], 0o644) //nolint:errcheck
	srv := newTestServer(t)
	d, _ := srv.store.AddDirectory(context.Background(), dir)
	srv.syncDir(d)
	os.WriteFile(p, full, 0o644) //nolint:errcheck
	srv.syncDir(d)
	videos, _ := srv.store.ListVideos(context.Background())
	if len(videos) != 1 || videos[0].DurationS < 2 {
		t.Errorf("duration not read after the copy finished: %+v", videos)
	}
}

func TestDelogo_ReplacesOriginalKeepingTracks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "movie.mkv")
	srt := filepath.Join(t.TempDir(), "s.srt")
	os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o644) //nolint:errcheck
	ff(t, "-f", "lavfi", "-i", "testsrc=s=160x120:r=10:d=2", "-f", "lavfi", "-i", "sine=d=2", "-f", "lavfi", "-i", "sine=f=800:d=2", "-i", srt,
		"-map", "0", "-map", "1", "-map", "2", "-map", "3", "-c:v", "libx264", "-c:a", "aac", "-c:s", "srt", p)
	before, _ := os.ReadFile(p)
	srv := newTestServer(t)
	v := addTestVideo(t, srv, p)

	form := url.Values{"x": {"0"}, "y": {"0"}, "w": {"40"}, "h": {"40"}, "color": {"0x000000"}, "keep_original": {"0"}}
	req := httptest.NewRequest(http.MethodPost, "/videos/"+itoa(v.ID)+"/delogo", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	srv.convertJobsMu.Lock()
	var job *convertJob
	for _, j := range srv.convertJobs {
		job = j
	}
	srv.convertJobsMu.Unlock()
	timeout := time.After(60 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-job.ch:
		case <-timeout:
			t.Fatal("job did not finish")
		}
	}
	if job.err != nil {
		t.Fatal(job.err)
	}
	if after, _ := os.ReadFile(p); string(after) == string(before) || metadata.ReadDuration(p) < 1.5 {
		t.Error("original was not replaced by a playable file")
	}
	info, err := srv.media.get(p)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, st := range info.Streams {
		kinds[st.Type]++
	}
	if kinds["audio"] != 2 || kinds["subtitle"] != 1 {
		t.Errorf("tracks lost: %v", kinds)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, tempPrefix+"*")); len(entries) != 0 {
		t.Errorf("temporary files left: %v", entries)
	}
	if isVideoFile(tempPrefix + "delogo_movie.mkv") {
		t.Error("a scan would add the unfinished file to the library")
	}
}
