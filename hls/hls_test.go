package hls

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSegmentCount(t *testing.T) {
	for d, want := range map[float64]int{0: 1, 3: 1, 6: 1, 6.2: 1, 6.6: 2, 60: 10, 61: 11} {
		if got := SegmentCount(d); got != want {
			t.Errorf("SegmentCount(%v) = %d, want %d", d, got, want)
		}
	}
}

func TestPlaylist(t *testing.T) {
	p := Playlist(15)
	if strings.Count(p, "#EXTINF") != 3 || !strings.Contains(p, "#EXTINF:3.000,\n2.ts") || !strings.HasSuffix(p, "#EXT-X-ENDLIST\n") {
		t.Errorf("unexpected playlist:\n%s", p)
	}
}

func firstPTS(t *testing.T, path, stream string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream,
		"-show_entries", "stream=start_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	v, err := strconv.ParseFloat(strings.Trim(strings.Fields(string(out))[0], ","), 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Segments must sit at their nominal time however they were reached, or seeking
// and subtitles drift.
func TestSegmentTimingAcrossSeeks(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "in.avi")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:r=24000/1001:d=100",
		"-f", "lavfi", "-i", "sine=d=100", "-c:v", "mpeg4", "-c:a", "mp3", src).CombinedOutput(); err != nil {
		t.Skipf("cannot build sample: %v %s", err, out)
	}
	m, err := NewManager(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := Source{Path: src, Duration: 100, HasAudio: true, BurnSub: -1}
	for _, n := range []int{0, 1, 12, 13, 5, 16} {
		p, err := m.Segment(context.Background(), "k", s, n)
		if err != nil {
			t.Fatalf("segment %d: %v", n, err)
		}
		for _, st := range []string{"v:0", "a:0"} {
			if got := firstPTS(t, p, st); math.Abs(got-float64(n*SegmentSeconds)) > 0.15 {
				t.Errorf("segment %d stream %s starts at %.3f, want about %d", n, st, got, n*SegmentSeconds)
			}
		}
	}
	if _, err := m.Segment(context.Background(), "k", s, 17); err != ErrNoSegment {
		t.Errorf("past end: got %v", err)
	}
}

func TestUnreadableFileReportsError(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	m, err := NewManager(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := m.Segment(context.Background(), "k", Source{Path: "missing.avi", Duration: 60, BurnSub: -1}, 0); err == nil {
		t.Error("expected an error")
	}
}
