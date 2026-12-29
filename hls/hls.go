// Package hls converts videos to HLS on demand so clients with limited codec
// support (the Roku channel) can play and freely seek any file.
//
// The playlist is a complete VOD listing written up front from the file's
// duration. Segments are produced lazily: a request for a segment that does not
// exist yet starts ffmpeg at that point in the file. ffmpeg is stopped once it
// is comfortably ahead of the viewer, so a film is never fully written to disk.
package hls

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// SegmentSeconds is the nominal length of every segment.
	SegmentSeconds = 6

	waitAhead   = 6  // wait for a running encoder if the segment is this close
	prefetchLow = 8  // resume encoding when fewer than this many are buffered
	maxAhead    = 25 // stop encoding once this far ahead of the viewer
	keepBehind  = 30 // segments kept behind the viewer for short rewinds

	idleStop       = 2 * time.Minute  // stop ffmpeg when the client goes quiet
	idleForget     = 30 * time.Minute // delete segments after this long unused
	segmentTimeout = 45 * time.Second
)

// ErrNoSegment means the segment lies outside the actual video.
var ErrNoSegment = errors.New("hls: no such segment")

// Source describes what to convert.
type Source struct {
	Path     string
	Duration float64 // seconds
	HDR      bool    // tone-map to SDR
	HasAudio bool
	BurnSub  int // absolute stream index of an image subtitle to draw, or -1
}

// Manager owns all conversion sessions.
type Manager struct {
	root     string
	mu       sync.Mutex
	sessions map[string]*session
	closed   bool
	stop     chan struct{}

	encOnce sync.Once
	encoder string
}

// NewManager stores temporary segments under root, which it empties first.
func NewManager(root string) (*Manager, error) {
	if err := os.RemoveAll(root); err != nil {
		slog.Warn("hls: could not clear old segments", "err", err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{root: root, sessions: map[string]*session{}, stop: make(chan struct{})}
	go m.reap()
	return m, nil
}

// Close stops every encoder and deletes the temporary segments.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.stop)
	sessions := m.sessions
	m.sessions = map[string]*session{}
	m.mu.Unlock()
	for _, s := range sessions {
		s.stopAndWait()
	}
	os.RemoveAll(m.root) //nolint:errcheck
}

func (m *Manager) reap() {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		m.mu.Lock()
		var drop []*session
		for k, s := range m.sessions {
			s.mu.Lock()
			idle := time.Since(s.lastUsed)
			if idle > idleStop && s.run != nil {
				s.run.cancel()
			}
			s.mu.Unlock()
			if idle > idleForget {
				delete(m.sessions, k)
				drop = append(drop, s)
			}
		}
		m.mu.Unlock()
		for _, s := range drop {
			s.stopAndWait()
			os.RemoveAll(s.dir) //nolint:errcheck
		}
	}
}

// SegmentCount returns how many segments a video of the given length has.
func SegmentCount(duration float64) int {
	n := int(duration / SegmentSeconds)
	if duration-float64(n*SegmentSeconds) >= 0.5 || n == 0 {
		n++
	}
	return n
}

// Playlist renders the complete VOD playlist for a video of the given length.
func Playlist(duration float64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n", SegmentSeconds+1)
	n := SegmentCount(duration)
	for i := 0; i < n; i++ {
		d := float64(SegmentSeconds)
		if i == n-1 {
			d = math.Max(duration-float64(i*SegmentSeconds), 0.1)
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%d.ts\n", d, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// Segment returns the path of segment n, converting it if necessary. key
// identifies one viewer of one source.
func (m *Manager) Segment(ctx context.Context, key string, src Source, n int) (string, error) {
	if n < 0 || n >= SegmentCount(src.Duration) {
		return "", ErrNoSegment
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", errors.New("hls: shutting down")
	}
	s := m.sessions[key]
	if s == nil {
		dir, err := os.MkdirTemp(m.root, "s")
		if err != nil {
			m.mu.Unlock()
			return "", err
		}
		s = &session{m: m, src: src, dir: dir, count: SegmentCount(src.Duration)}
		m.sessions[key] = s
	}
	s.mu.Lock()
	s.lastUsed = time.Now()
	s.mu.Unlock()
	m.mu.Unlock()
	return s.segment(ctx, n)
}

type session struct {
	m     *Manager
	src   Source
	dir   string
	count int

	mu       sync.Mutex
	run      *run
	runs     []string // directories, oldest first
	lastUsed time.Time
	lastReq  int
	software bool // hardware path failed for this file
}

// run is one ffmpeg process.
type run struct {
	dir    string
	start  int
	cancel context.CancelFunc
	done   chan struct{}
	err    error // valid after done; nil when stopped on purpose
}

func (s *session) stopAndWait() {
	s.mu.Lock()
	r := s.run
	s.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
}

func segName(n int) string { return fmt.Sprintf("%06d.ts", n) }

// find returns the finished file for segment n. Callers hold s.mu.
func (s *session) find(n int) string {
	for i := len(s.runs) - 1; i >= 0; i-- {
		p := filepath.Join(s.runs[i], segName(n))
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func (r *run) alive() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// produced returns the first segment at or after r.start not yet written.
func (r *run) produced(from int) int {
	n := max(from, r.start)
	for {
		if _, err := os.Stat(filepath.Join(r.dir, segName(n))); err != nil {
			return n
		}
		n++
	}
}

func (s *session) segment(ctx context.Context, n int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, segmentTimeout)
	defer cancel()

	s.mu.Lock()
	s.lastReq = n
	p := s.find(n)
	if p != "" {
		// Resume encoding before the viewer drains the buffer.
		if s.run == nil || !s.run.alive() {
			for k := n + 1; k <= n+prefetchLow && k < s.count; k++ {
				if s.find(k) == "" {
					if s.run == nil || s.run.err == nil {
						s.startLocked(k)
					}
					break
				}
			}
		}
		s.mu.Unlock()
		return p, nil
	}
	if r := s.run; r == nil || !r.alive() || n < r.start || n > r.produced(n-waitAhead)+waitAhead {
		s.startLocked(n)
	}
	r := s.run
	s.mu.Unlock()

	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		// Read "finished" before looking for the file, so that a segment
		// written just before exit is never missed.
		finished := !r.alive()
		s.mu.Lock()
		p := s.find(n)
		if p != "" {
			s.mu.Unlock()
			return p, nil
		}
		if finished {
			switch {
			case s.run != r && s.run != nil && n >= s.run.start:
				r = s.run // replaced by a run that also covers n
			case s.run != r:
				s.mu.Unlock()
				return "", errors.New("hls: superseded by a seek")
			case r.err == nil:
				s.mu.Unlock()
				return "", ErrNoSegment
			case !s.software:
				slog.Warn("hls: conversion failed, retrying in software", "path", s.src.Path, "err", r.err)
				s.software = true
				s.startLocked(n)
				r = s.run
			default:
				s.mu.Unlock()
				return "", r.err
			}
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
	}
}

// startLocked replaces the current ffmpeg process with one starting at n.
func (s *session) startLocked(n int) {
	if s.run != nil {
		s.run.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{start: n, cancel: cancel, done: make(chan struct{})}
	s.run = r
	dir, err := os.MkdirTemp(s.dir, "r")
	if err != nil {
		r.err = err
		cancel()
		close(r.done)
		return
	}
	r.dir = dir
	s.runs = append(s.runs, dir)
	software := s.software
	go func() {
		defer close(r.done)
		defer cancel()
		enc := "libx264"
		if !software {
			enc = s.m.Encoder()
		}
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "ffmpeg", args(s.src, dir, n, enc, !software)...) //nolint:gosec
		cmd.Stderr = &stderr
		slog.Info("hls: converting", "path", s.src.Path, "from", n*SegmentSeconds, "encoder", enc)
		err := cmd.Run()
		if ctx.Err() != nil {
			return // stopped on purpose
		}
		if err != nil {
			msg := stderr.String()
			if len(msg) > 600 {
				msg = msg[len(msg)-600:]
			}
			r.err = fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(msg))
		}
	}()
	go s.throttle(r)
}

// throttle stops r when it is far enough ahead and trims old segments.
func (s *session) throttle(r *run) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	next := r.start
	for {
		select {
		case <-r.done:
			return
		case <-t.C:
		}
		next = r.produced(next)
		s.mu.Lock()
		last := s.lastReq
		for _, d := range s.runs {
			for k := last - keepBehind; k > last-keepBehind-10 && k >= 0; k-- {
				os.Remove(filepath.Join(d, segName(k))) //nolint:errcheck
			}
		}
		s.mu.Unlock()
		if next > last+maxAhead {
			r.cancel()
			return
		}
	}
}

// Encoder returns the best H.264 encoder that really works on this machine.
// Being listed by ffmpeg is not enough: it also needs the GPU and its driver.
func (m *Manager) Encoder() string {
	m.encOnce.Do(func() {
		m.encoder = "libx264"
		for _, e := range []string{"h264_nvenc", "h264_qsv", "h264_amf", "h264_videotoolbox"} {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := exec.CommandContext(ctx, "ffmpeg", append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", //nolint:gosec
				"-f", "lavfi", "-i", "color=black:s=640x360:r=24:d=0.5",
				"-vf", "format=yuv420p"}, append(encoderArgs(e), "-f", "null", "-")...)...).Run()
			cancel()
			if err == nil {
				m.encoder = e
				break
			}
		}
		slog.Info("hls: video encoder selected", "encoder", m.encoder)
	})
	return m.encoder
}

func encoderArgs(encoder string) []string {
	a := []string{"-c:v", encoder}
	switch encoder {
	case "h264_nvenc":
		a = append(a, "-preset", "p4", "-rc", "vbr", "-cq", "21", "-b:v", "0", "-forced-idr", "1")
	case "h264_qsv":
		a = append(a, "-preset", "faster", "-b:v", "8M", "-forced_idr", "1")
	case "libx264":
		a = append(a, "-preset", "veryfast", "-crf", "21")
	default:
		a = append(a, "-b:v", "8M")
	}
	return append(a, "-maxrate", "12M", "-bufsize", "24M")
}

func args(src Source, dir string, n int, encoder string, hwDecode bool) []string {
	start := n * SegmentSeconds
	a := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}
	if hwDecode {
		a = append(a, "-hwaccel", "auto")
	}
	a = append(a, "-ss", strconv.Itoa(start), "-i", src.Path)

	// Square the pixels (DVD rips), then fit within 1080p.
	filters := "yadif=deint=interlaced,scale=w='trunc(iw*sar/2)*2':h=ih,setsar=1," +
		"scale=w='min(1920,iw)':h='min(1080,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2"
	if src.HDR {
		filters += ",zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709," +
			"tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv"
	}
	filters += ",format=yuv420p"
	if src.BurnSub >= 0 {
		// Bottom-align: discs author subtitles on a full frame, but rips often
		// crop the black bars off the picture.
		a = append(a, "-filter_complex", fmt.Sprintf(
			"[0:v:0][0:%d]overlay=x=(W-w)/2:y=H-h:eof_action=pass,%s[v]", src.BurnSub, filters), "-map", "[v]")
	} else {
		a = append(a, "-map", "0:v:0", "-vf", filters)
	}

	a = append(a, encoderArgs(encoder)...)
	a = append(a,
		"-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", SegmentSeconds))
	if src.HasAudio {
		a = append(a, "-map", "0:a:0", "-c:a", "aac", "-ac", "2", "-ar", "48000", "-b:a", "192k")
	}
	return append(a, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1",
		"-max_muxing_queue_size", "2048",
		"-output_ts_offset", strconv.Itoa(start), "-muxdelay", "0", "-muxpreload", "0",
		"-f", "hls", "-hls_time", strconv.Itoa(SegmentSeconds), "-hls_list_size", "0",
		"-hls_segment_type", "mpegts", "-hls_flags", "temp_file",
		"-start_number", strconv.Itoa(n),
		"-hls_segment_filename", filepath.Join(dir, "%06d.ts"),
		filepath.Join(dir, "out.m3u8"))
}
