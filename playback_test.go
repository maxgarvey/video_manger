package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/maxgarvey/video_manger/hls"
	"github.com/maxgarvey/video_manger/metadata"
	"github.com/maxgarvey/video_manger/store"
)

func do(srv *server, method, path, remote string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = remote
	req.Host = "192.168.1.5:8080"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	return rec
}

const (
	fromPC   = "127.0.0.1:5000"
	fromRoku = "192.168.1.9:5000"
	fromWAN  = "203.0.113.9:5000"
)

func addTestVideo(t *testing.T, srv *server, path string) store.Video {
	t.Helper()
	var d store.Directory
	dirs, err := srv.store.ListDirectories(context.Background())
	for _, x := range dirs {
		if x.Path == filepath.Dir(path) {
			d = x
		}
	}
	if d.ID == 0 {
		d, err = srv.store.AddDirectory(context.Background(), filepath.Dir(path))
	}
	if err != nil {
		t.Fatal(err)
	}
	v, err := srv.store.UpsertVideo(context.Background(), d.ID, filepath.Dir(path), filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ff(t *testing.T, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
		t.Skipf("cannot build sample: %v %s", err, out)
	}
}

func TestLANAccess(t *testing.T) {
	srv := newTestServer(t)
	srv.restrictLAN = true
	p := filepath.Join(t.TempDir(), "a.mp4")
	os.WriteFile(p, []byte("x"), 0o644) //nolint:errcheck
	id := strconv.FormatInt(addTestVideo(t, srv, p).ID, 10)

	cases := []struct {
		method, path, from string
		hdr                map[string]string
		forbidden          bool
	}{
		{"GET", "/api/videos", fromRoku, nil, false},
		{"POST", "/videos/" + id + "/rating", fromRoku, nil, false},
		{"GET", "/fs", fromRoku, nil, true},
		{"GET", "/settings", fromRoku, nil, true},
		{"POST", "/directories", fromRoku, nil, true},
		{"DELETE", "/videos/" + id + "/file", fromRoku, nil, true},
		{"GET", "/settings", fromPC, nil, false},
		{"POST", "/settings", fromPC, map[string]string{"Origin": "http://evil.example"}, true},
		{"POST", "/settings", fromPC, map[string]string{"Origin": "http://192.168.1.5:8080"}, false},
	}
	for _, c := range cases {
		if got := do(srv, c.method, c.path, c.from, c.hdr).Code; (got == http.StatusForbidden) != c.forbidden {
			t.Errorf("%s %s from %s: status %d, want forbidden=%v", c.method, c.path, c.from, got, c.forbidden)
		}
	}
	if _, err := os.Stat(p); err != nil {
		t.Error("file was deleted by a LAN client")
	}
	if trustedHost("evil.example:8080") || !trustedHost("downstairs:8080") || !trustedHost("[::1]:8080") {
		t.Error("trustedHost misjudged a host")
	}
}

func TestRokuWorksWithPassword(t *testing.T) {
	srv := newTestServerWithAuth(t, "pw")
	srv.restrictLAN = true
	if got := do(srv, "GET", "/api/videos", fromRoku, nil).Code; got != http.StatusFound {
		t.Errorf("Roku support off: got %d, want login redirect", got)
	}
	srv.store.SaveSettings(context.Background(), map[string]string{"roku_enabled": "true"}) //nolint:errcheck
	for path, want := range map[string]int{"/api/videos": 200, "/": 302, "/settings": 302, "/directories": 302} {
		if got := do(srv, "GET", path, fromRoku, nil).Code; got != want {
			t.Errorf("GET %s: got %d, want %d", path, got, want)
		}
	}
	if got := do(srv, "GET", "/api/videos", fromWAN, nil).Code; got != http.StatusFound {
		t.Errorf("non-local client: got %d, want login redirect", got)
	}
}

// Unplugging the USB drive must not wipe the library.
func TestSyncDir_KeepsLibraryWhenDriveMissing(t *testing.T) {
	srv := newTestServer(t)
	root := filepath.Join(t.TempDir(), "usb")
	os.Mkdir(root, 0o755) //nolint:errcheck
	for i := 0; i < massPruneMin; i++ {
		os.WriteFile(filepath.Join(root, strconv.Itoa(i)+".mp4"), nil, 0o644) //nolint:errcheck
	}
	d, _ := srv.store.AddDirectory(context.Background(), root)
	count := func() int {
		vs, _ := srv.store.ListVideos(context.Background())
		return len(vs)
	}
	srv.syncDir(d)
	if count() != massPruneMin {
		t.Fatalf("setup: %d videos", count())
	}
	os.Rename(root, root+"-gone") //nolint:errcheck
	srv.syncDir(d)
	if count() != massPruneMin {
		t.Errorf("drive unplugged: %d videos left", count())
	}
	os.Mkdir(root, 0o755) //nolint:errcheck
	srv.syncDir(d)
	if count() != massPruneMin {
		t.Errorf("different drive at same path: %d videos left", count())
	}
}

func TestDirectFormat(t *testing.T) {
	mk := func(vc, pix string, w int, ac string, ch int) mediaInfo {
		return mediaInfo{Streams: []mediaStream{
			{Type: "video", Codec: vc, PixFmt: pix, Width: w, Height: w * 9 / 16},
			{Type: "audio", Codec: ac, Channels: ch}}}
	}
	roku := parseCaps("hevc,ac3,eac3")
	cases := []struct {
		path string
		info mediaInfo
		want string
	}{
		{"a.mp4", mk("h264", "yuv420p", 1920, "aac", 2), "mp4"},
		{"a.MKV", mk("h264", "yuv420p", 1920, "ac3", 6), "mkv"},
		{"a.mkv", mk("hevc", "yuv420p10le", 3840, "eac3", 6), "mkv"},
		{"a.mkv", mk("h264", "yuv420p", 1920, "dts", 6), ""},
		{"a.mkv", mk("h264", "yuv420p10le", 1920, "aac", 2), ""},
		{"a.mp4", mk("h264", "yuv420p", 1920, "aac", 6), ""},
		{"a.avi", mk("mpeg4", "yuv420p", 640, "mp3", 2), ""},
	}
	for _, c := range cases {
		if got, why := directFormat(c.path, c.info, roku); got != c.want {
			t.Errorf("%s %+v: got %q (%s), want %q", c.path, c.info.Streams, got, why, c.want)
		}
	}
}

func TestFindSidecars(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"Movie.mkv", "Movie.srt", "Movie.en.forced.srt", "Movie 2.srt", "._Movie.srt", "Subs/2_Spanish.srt"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755) //nolint:errcheck
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644) //nolint:errcheck
	}
	var got []string
	for _, s := range findSidecars(filepath.Join(dir, "Movie.mkv")) {
		got = append(got, s.Label)
	}
	if want := "English (forced)|Subtitles|Spanish"; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}

func TestCleanSRT(t *testing.T) {
	got := cleanSRT([]byte("1\r\n00:00:01,000 --> 00:00:02,000\r\n<i>caf\xe9\x94</i> {\\an8}hi\r\n"))
	if want := "1\n00:00:01,000 --> 00:00:02,000\ncafé” hi\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPlaybackEndToEnd(t *testing.T) {
	dir := t.TempDir()
	srt := filepath.Join(dir, "x.txt")
	os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:03,000\nHello there\n\n"), 0o644) //nolint:errcheck
	in := []string{"-f", "lavfi", "-i", "testsrc=s=640x360:r=24:d=20", "-f", "lavfi", "-i", "sine=d=20"}
	mkv, avi := filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.avi")
	ff(t, append(append([]string{}, in...), "-f", "srt", "-i", srt, "-map", "0", "-map", "1", "-map", "1", "-map", "2", "-metadata:s:s:0", "language=eng",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-c:s", "srt", mkv)...)
	ff(t, append(append([]string{}, in...), "-c:v", "mpeg4", "-c:a", "mp3", avi)...)

	srv := newTestServer(t)
	srv.restrictLAN = true
	srv.cacheDir = t.TempDir()
	mgr, err := hls.NewManager(filepath.Join(srv.cacheDir, "hls"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	srv.hls = mgr
	plan := func(p string) apiPlayback {
		var pb apiPlayback
		v := addTestVideo(t, srv, p)
		rec := do(srv, "GET", "/api/videos/"+strconv.FormatInt(v.ID, 10)+"/playback?caps=ac3", fromRoku, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &pb); err != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return pb
	}

	pb := plan(mkv)
	if pb.Mode != "direct" || pb.Format != "mkv" || len(pb.Subtitles) != 1 || pb.Subtitles[0].Label != "English" {
		t.Fatalf("mkv plan: %+v", pb)
	}
	if rec := do(srv, "GET", pb.Subtitles[0].URL, fromRoku, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Hello there") {
		t.Errorf("subtitles: %d %q", rec.Code, rec.Body)
	}

	pb = plan(avi)
	if pb.Mode != "hls" {
		t.Fatalf("avi plan: %+v", pb)
	}
	if rec := do(srv, "GET", pb.URL, fromRoku, nil); !strings.Contains(rec.Body.String(), "#EXTINF") {
		t.Errorf("playlist: %d %q", rec.Code, rec.Body)
	}
	if rec := do(srv, "GET", strings.Replace(pb.URL, "index.m3u8", "2.ts", 1), fromRoku, nil); rec.Code != 200 || rec.Body.Len() < 1000 {
		t.Errorf("segment: %d, %d bytes", rec.Code, rec.Body.Len())
	}

	// Editing metadata must keep every track.
	title := "New"
	if err := metadata.Write(mkv, metadata.Updates{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if st, _ := metadata.ReadStreams(mkv); len(st) != 4 {
		t.Errorf("metadata.Write left %d streams, want 4", len(st))
	}

	os.RemoveAll(dir) //nolint:errcheck
	if pb = plan(avi); !strings.Contains(pb.Error, "drive") {
		t.Errorf("missing drive: %+v", pb)
	}
}
