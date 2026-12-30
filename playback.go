// playback.go decides how a client should play a video (send the file as is, or
// convert it to HLS) and serves the converted stream.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/maxgarvey/video_manger/hls"
	"github.com/maxgarvey/video_manger/store"
)

// mediaStream is the subset of ffprobe's per-stream output used here.
type mediaStream struct {
	Index         int               `json:"index"`
	Type          string            `json:"codec_type"`
	Codec         string            `json:"codec_name"`
	PixFmt        string            `json:"pix_fmt"`
	Width         int               `json:"width"`
	Height        int               `json:"height"`
	Channels      int               `json:"channels"`
	ColorTransfer string            `json:"color_transfer"`
	Tags          map[string]string `json:"tags"`
	Disposition   map[string]int    `json:"disposition"`
}

type mediaInfo struct {
	Streams  []mediaStream
	Duration float64
}

func (m mediaInfo) first(kind string) *mediaStream {
	for i := range m.Streams {
		st := &m.Streams[i]
		if st.Type == kind && st.Disposition["attached_pic"] == 0 {
			return st
		}
	}
	return nil
}

type cachedProbe struct {
	info mediaInfo
	mod  time.Time
	size int64
}

// mediaCache remembers ffprobe results for unchanged files.
type mediaCache struct {
	mu sync.Mutex
	m  map[string]cachedProbe
}

func (c *mediaCache) get(path string) (mediaInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return mediaInfo{}, err
	}
	c.mu.Lock()
	e, ok := c.m[path]
	c.mu.Unlock()
	if ok && e.mod.Equal(fi.ModTime()) && e.size == fi.Size() {
		return e.info, nil
	}
	out, err := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json", //nolint:gosec
		"-show_streams", "-show_format", path).Output()
	if err != nil {
		return mediaInfo{}, fmt.Errorf("ffprobe: %w", err)
	}
	var raw struct {
		Streams []mediaStream `json:"streams"`
		Format  struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return mediaInfo{}, err
	}
	info := mediaInfo{Streams: raw.Streams}
	info.Duration, _ = strconv.ParseFloat(raw.Format.Duration, 64)
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]cachedProbe{}
	}
	c.m[path] = cachedProbe{info, fi.ModTime(), fi.Size()}
	c.mu.Unlock()
	return info, nil
}

// clientCaps lists the codecs a client says it can decode, e.g.
// "h264,hevc,aac,aac6,ac3". aac6 means multichannel AAC.
type clientCaps map[string]bool

func parseCaps(s string) clientCaps {
	c := clientCaps{"h264": true, "aac": true, "mp3": true}
	for _, k := range strings.Split(strings.ToLower(s), ",") {
		if k = strings.TrimSpace(k); k != "" {
			c[k] = true
		}
	}
	return c
}

// directFormat returns the Roku stream format when the file can be sent as is;
// otherwise format is empty and reason says why conversion is needed.
func directFormat(path string, info mediaInfo, caps clientCaps) (format, reason string) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov":
		format = "mp4"
	case ".mkv":
		format = "mkv"
	default:
		return "", "container " + strings.ToLower(filepath.Ext(path))
	}
	v := info.first("video")
	if v == nil {
		return "", "no video stream"
	}
	switch v.Codec {
	case "h264":
		if v.PixFmt != "yuv420p" && v.PixFmt != "yuvj420p" {
			return "", "h264 " + v.PixFmt
		}
		if v.Width > 1920 || v.Height > 1088 {
			return "", "h264 above 1080p"
		}
	case "hevc":
		if !caps["hevc"] || (v.PixFmt != "yuv420p" && v.PixFmt != "yuv420p10le") {
			return "", "hevc " + v.PixFmt
		}
	default:
		return "", "video codec " + v.Codec
	}
	if a := info.first("audio"); a != nil {
		if !caps[a.Codec] {
			return "", "audio codec " + a.Codec
		}
		if a.Codec == "aac" && a.Channels > 2 && !caps["aac6"] {
			return "", "multichannel aac"
		}
	}
	return format, ""
}

type apiPlayback struct {
	Error     string        `json:"error,omitempty"` // shown to the viewer as is
	Mode      string        `json:"mode,omitempty"`  // "direct" or "hls"
	URL       string        `json:"url,omitempty"`
	Format    string        `json:"stream_format,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	DurationS float64       `json:"duration_s"`
	PositionS float64       `json:"position_s"`
	Subtitles []apiSubtitle `json:"subtitles"`
}

// handleAPIPlayback: GET /api/videos/{id}/playback?caps=…&force=hls&burn=N
//
// Problems the viewer can act on are returned as 200 with "error" set, because
// the Roku HTTP client discards the body of any other status.
func (s *server) handleAPIPlayback(w http.ResponseWriter, r *http.Request) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	s.touchStream()
	path := video.FilePath()
	if _, err := os.Stat(path); err != nil {
		msg := "This file can't be found on the PC. It may have been moved or deleted."
		if _, err := os.Stat(video.DirectoryPath); err != nil {
			msg = "The drive with this movie isn't connected to the PC. Plug it in and try again."
		}
		writeJSON(w, apiPlayback{Error: msg})
		return
	}

	pb := apiPlayback{DurationS: video.DurationS, Subtitles: []apiSubtitle{}}
	if rec, err := s.store.GetWatch(r.Context(), video.ID); err == nil {
		pb.PositionS = rec.Position
	}
	idStr := strconv.FormatInt(video.ID, 10)

	info, err := s.media.get(path)
	if err != nil {
		// Without ffprobe we can only hope the file is playable.
		slog.Warn("playback: probe failed, sending file as is", "path", path, "err", err)
		pb.Mode, pb.URL, pb.Format = "direct", "/video/"+idStr, "mp4"
		if strings.EqualFold(filepath.Ext(path), ".mkv") {
			pb.Format = "mkv"
		}
		writeJSON(w, pb)
		return
	}
	if info.Duration > 0 {
		pb.DurationS = info.Duration
	}
	if pb.DurationS > 0 && pb.PositionS >= pb.DurationS*finishedAtShare {
		pb.PositionS = 0 // finished last time; start over
	}
	pb.Subtitles = s.listSubtitles(video, info)
	s.prepareSubtitlesAsync(video, info)

	burn, burnErr := strconv.Atoi(r.URL.Query().Get("burn"))
	if burnErr != nil {
		burn = -1
	}
	format, reason := directFormat(path, info, parseCaps(r.URL.Query().Get("caps")))
	switch {
	case burn >= 0:
		reason = "drawing subtitles"
	case r.URL.Query().Get("force") == "hls":
		reason = "requested by player"
	case format != "":
		pb.Mode, pb.URL, pb.Format = "direct", "/video/"+idStr, format
		writeJSON(w, pb)
		return
	}
	if pb.DurationS <= 0 || info.first("video") == nil {
		writeJSON(w, apiPlayback{Error: "This file looks damaged and can't be played."})
		return
	}
	if s.hls == nil {
		writeJSON(w, apiPlayback{Error: "This file needs converting, which isn't available on the PC."})
		return
	}
	burnPath := "none"
	if burn >= 0 {
		burnPath = strconv.Itoa(burn)
	}
	pb.Mode, pb.Format, pb.Reason = "hls", "hls", reason
	pb.URL = "/hls/" + idStr + "/" + burnPath + "/index.m3u8"
	writeJSON(w, pb)
}

// hlsSource resolves the {id} and {burn} URL parameters of an HLS request.
func (s *server) hlsSource(w http.ResponseWriter, r *http.Request) (store.Video, hls.Source, bool) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return video, hls.Source{}, false
	}
	if s.hls == nil {
		http.Error(w, "conversion unavailable", http.StatusServiceUnavailable)
		return video, hls.Source{}, false
	}
	info, err := s.media.get(video.FilePath())
	if err != nil {
		http.Error(w, "file unavailable", http.StatusNotFound)
		return video, hls.Source{}, false
	}
	src := hls.Source{Path: video.FilePath(), Duration: info.Duration, HasAudio: info.first("audio") != nil, BurnSub: -1}
	if src.Duration <= 0 {
		src.Duration = video.DurationS
	}
	if v := info.first("video"); v != nil {
		src.HDR = v.ColorTransfer == "smpte2084" || v.ColorTransfer == "arib-std-b67"
	}
	if b := chi.URLParam(r, "burn"); b != "none" {
		n, err := strconv.Atoi(b)
		valid := false
		for _, st := range info.Streams {
			valid = valid || (st.Index == n && st.Type == "subtitle" && !isTextSub(st.Codec))
		}
		if err != nil || !valid {
			http.Error(w, "no such subtitle track", http.StatusNotFound)
			return video, hls.Source{}, false
		}
		src.BurnSub = n
	}
	return video, src, true
}

func (s *server) handleHLSPlaylist(w http.ResponseWriter, r *http.Request) {
	_, src, ok := s.hlsSource(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprint(w, hls.Playlist(src.Duration)) //nolint:errcheck
}

func (s *server) handleHLSSegment(w http.ResponseWriter, r *http.Request) {
	video, src, ok := s.hlsSource(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(chi.URLParam(r, "seg"))
	if err != nil {
		http.Error(w, "bad segment", http.StatusBadRequest)
		return
	}
	s.touchStream()
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	key := fmt.Sprintf("%s/%d/%d", host, video.ID, src.BurnSub)
	path, err := s.hls.Segment(r.Context(), key, src, n)
	if err != nil {
		if errors.Is(err, hls.ErrNoSegment) {
			http.NotFound(w, r)
			return
		}
		if r.Context().Err() == nil {
			slog.Error("hls segment failed", "video", video.ID, "segment", n, "err", err)
		}
		http.Error(w, "conversion failed", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	http.ServeFile(w, r, path)
}

// touchStream records viewer activity so background disk work can stay out of
// the way.
func (s *server) touchStream() { s.lastStream.Store(time.Now().Unix()) }

func (s *server) streamingRecently() bool {
	return time.Since(time.Unix(s.lastStream.Load(), 0)) < 3*time.Minute
}
