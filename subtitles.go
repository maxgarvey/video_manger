// subtitles.go finds subtitle tracks (files next to the movie and tracks inside
// it) and serves them as clean UTF-8 SRT.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/maxgarvey/video_manger/store"
)

type apiSubtitle struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Language string `json:"language"`      // ISO 639-2, "und" if unknown
	URL      string `json:"url,omitempty"` // text tracks
	Burn     int    `json:"burn"`          // stream to draw into the picture, or -1
}

// Languages people commonly have subtitles in: 639-2, 639-1, English name.
var subLanguages = [][3]string{
	{"eng", "en", "English"}, {"spa", "es", "Spanish"}, {"fre", "fr", "French"},
	{"ger", "de", "German"}, {"ita", "it", "Italian"}, {"por", "pt", "Portuguese"},
	{"dut", "nl", "Dutch"}, {"swe", "sv", "Swedish"}, {"nor", "no", "Norwegian"},
	{"dan", "da", "Danish"}, {"fin", "fi", "Finnish"}, {"pol", "pl", "Polish"},
	{"cze", "cs", "Czech"}, {"hun", "hu", "Hungarian"}, {"rum", "ro", "Romanian"},
	{"gre", "el", "Greek"}, {"tur", "tr", "Turkish"}, {"rus", "ru", "Russian"},
	{"ukr", "uk", "Ukrainian"}, {"ara", "ar", "Arabic"}, {"heb", "he", "Hebrew"},
	{"hin", "hi", "Hindi"}, {"chi", "zh", "Chinese"}, {"jpn", "ja", "Japanese"},
	{"kor", "ko", "Korean"}, {"vie", "vi", "Vietnamese"}, {"tha", "th", "Thai"},
	{"ind", "id", "Indonesian"},
}

func lookupLanguage(s string) (code, name string) {
	s = strings.ToLower(s)
	switch s { // terminology variants of the codes above
	case "fra":
		s = "fre"
	case "deu":
		s = "ger"
	case "nld":
		s = "dut"
	case "zho":
		s = "chi"
	case "ces":
		s = "cze"
	case "ron":
		s = "rum"
	case "ell":
		s = "gre"
	}
	for _, l := range subLanguages {
		if s == l[0] || s == l[1] || s == strings.ToLower(l[2]) {
			return l[0], l[2]
		}
	}
	return "und", ""
}

func isTextSub(codec string) bool {
	switch codec {
	case "subrip", "srt", "ass", "ssa", "mov_text", "webvtt", "text":
		return true
	}
	return false
}

func isImageSub(codec string) bool {
	return codec == "hdmv_pgs_subtitle" || codec == "dvd_subtitle" || codec == "dvb_subtitle"
}

func isSubFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".srt", ".ass", ".ssa", ".vtt":
		return !strings.HasPrefix(name, "._")
	}
	return false
}

type sidecarSub struct {
	Path, Label, Language string
}

// describeSidecar works out a label from the part of the filename that is not
// the movie's name, e.g. "en.forced", "2_English" or "SDH.eng".
func describeSidecar(path, extra string) sidecarSub {
	sub := sidecarSub{Path: path, Language: "und"}
	name, note := "", ""
	for _, w := range strings.FieldsFunc(extra, func(r rune) bool { return strings.ContainsRune("._- ()[]", r) }) {
		switch lw := strings.ToLower(w); lw {
		case "forced":
			note = " (forced)"
		case "sdh", "cc", "hi":
			note = " (SDH)"
		default:
			if c, n := lookupLanguage(lw); n != "" && name == "" {
				sub.Language, name = c, n
			}
		}
	}
	if name == "" {
		name = "Subtitles"
	}
	sub.Label = name + note
	return sub
}

// findSidecars returns subtitle files belonging to the video: Movie.srt,
// Movie.en.srt, Subs/Movie/2_English.srt and, when the folder holds a single
// movie, Subs/2_English.srt.
func findSidecars(videoPath string) []sidecarSub {
	dir := filepath.Dir(videoPath)
	stem := strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath))
	lowStem := strings.ToLower(stem)
	var subs []sidecarSub

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	videos := 0
	var subDirs []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if l := strings.ToLower(name); l == "subs" || l == "subtitles" {
				subDirs = append(subDirs, filepath.Join(dir, name))
			}
			continue
		}
		if isVideoFile(name) {
			videos++
		}
		if !isSubFile(name) {
			continue
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		if len(base) < len(stem) || strings.ToLower(base[:len(stem)]) != lowStem {
			continue
		}
		extra := base[len(stem):]
		// "Movie 2.srt" belongs to "Movie 2.mkv", not to "Movie.mkv".
		if extra != "" && !strings.ContainsRune("._-", rune(extra[0])) {
			continue
		}
		subs = append(subs, describeSidecar(filepath.Join(dir, name), extra))
	}
	for _, sd := range subDirs {
		look := []string{filepath.Join(sd, stem)}
		if videos == 1 {
			look = append(look, sd)
		}
		for _, d := range look {
			files, _ := os.ReadDir(d)
			for _, f := range files {
				if !f.IsDir() && isSubFile(f.Name()) {
					subs = append(subs, describeSidecar(filepath.Join(d, f.Name()), strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))))
				}
			}
		}
	}
	sort.SliceStable(subs, func(i, j int) bool { return subs[i].Path < subs[j].Path })
	return subs
}

func (s *server) listSubtitles(video store.Video, info mediaInfo) []apiSubtitle {
	out := []apiSubtitle{}
	prefix := "/videos/" + strconv.FormatInt(video.ID, 10) + "/subs/"
	for i, sc := range findSidecars(video.FilePath()) {
		id := "f" + strconv.Itoa(i)
		out = append(out, apiSubtitle{ID: id, Label: sc.Label, Language: sc.Language, URL: prefix + id + ".srt", Burn: -1})
	}
	for _, st := range info.Streams {
		if st.Type != "subtitle" || (!isTextSub(st.Codec) && !isImageSub(st.Codec)) {
			continue
		}
		code, name := lookupLanguage(st.Tags["language"])
		title := st.Tags["title"]
		label := name
		switch {
		case label == "" && title != "":
			label = title
		case label == "":
			label = "Subtitles"
		case title != "" && !strings.EqualFold(title, name):
			label += " (" + title + ")"
		case st.Disposition["forced"] == 1:
			label += " (forced)"
		case st.Disposition["hearing_impaired"] == 1:
			label += " (SDH)"
		}
		t := apiSubtitle{ID: "e" + strconv.Itoa(st.Index), Label: label, Language: code, Burn: -1}
		if isTextSub(st.Codec) {
			t.URL = prefix + t.ID + ".srt"
		} else {
			t.Burn = st.Index
		}
		out = append(out, t)
	}
	// Tell identically named tracks apart.
	seen := map[string]int{}
	for i := range out {
		seen[out[i].Label]++
		if n := seen[out[i].Label]; n > 1 {
			out[i].Label += " " + strconv.Itoa(n)
		}
	}
	return out
}

// ── Serving ──────────────────────────────────────────────────────────────────

func (s *server) handleSubtitleTrack(w http.ResponseWriter, r *http.Request) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	track := chi.URLParam(r, "track")
	if len(track) < 2 {
		http.NotFound(w, r)
		return
	}
	n, err := strconv.Atoi(track[1:])
	if err != nil || n < 0 {
		http.NotFound(w, r)
		return
	}
	var path string
	switch track[0] {
	case 'f':
		subs := findSidecars(video.FilePath())
		if n >= len(subs) {
			http.NotFound(w, r)
			return
		}
		path = subs[n].Path
	case 'e':
		info, err := s.media.get(video.FilePath())
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if err := s.extractSubtitles(r.Context(), video, info); err != nil {
			slog.Warn("subtitle extraction failed", "video", video.ID, "err", err)
			http.Error(w, "subtitles unavailable", http.StatusServiceUnavailable)
			return
		}
		path = s.subCachePath(video, n)
	default:
		http.NotFound(w, r)
		return
	}
	var data []byte
	if strings.EqualFold(filepath.Ext(path), ".srt") {
		data, err = os.ReadFile(path)
	} else {
		data, err = exec.CommandContext(r.Context(), "ffmpeg", "-v", "error", "-nostdin", //nolint:gosec
			"-i", path, "-f", "srt", "-").Output()
	}
	if err != nil {
		slog.Warn("read subtitles failed", "path", path, "err", err)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
	w.Write([]byte(cleanSRT(data))) //nolint:errcheck
}

// windows1252 maps bytes 0x80–0x9F, where the code page differs from Latin-1.
var windows1252 = []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")

var subMarkup = regexp.MustCompile(`<[^<>\n]*>|\{\\[^}\n]*\}`)

// cleanSRT converts to UTF-8 with \n line endings and drops styling codes that
// the Roku would print literally.
func cleanSRT(b []byte) string {
	var text string
	if utf8.Valid(b) {
		text = strings.TrimPrefix(string(b), "\ufeff")
	} else {
		var sb strings.Builder
		for _, c := range b {
			if c >= 0x80 && c <= 0x9f {
				sb.WriteRune(windows1252[c-0x80])
			} else {
				sb.WriteRune(rune(c))
			}
		}
		text = sb.String()
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return subMarkup.ReplaceAllString(text, "")
}

// ── Extraction from inside the movie file ────────────────────────────────────
//
// Reading a track out of an MKV means reading the entire file, so results are
// cached and prepared ahead of time by startSubtitlePreparer.

func (s *server) subCachePath(v store.Video, stream int) string {
	stamp := int64(0)
	if fi, err := os.Stat(v.FilePath()); err == nil {
		stamp = fi.ModTime().Unix() ^ fi.Size()
	}
	return filepath.Join(s.cacheDir, "subs", fmt.Sprintf("%d-%x-%d.srt", v.ID, stamp, stream))
}

func (s *server) missingSubs(v store.Video, info mediaInfo) []int {
	var missing []int
	for _, st := range info.Streams {
		if st.Type == "subtitle" && isTextSub(st.Codec) {
			if _, err := os.Stat(s.subCachePath(v, st.Index)); err != nil {
				missing = append(missing, st.Index)
			}
		}
	}
	return missing
}

func (s *server) prepareSubtitlesAsync(v store.Video, info mediaInfo) {
	if s.cacheDir == "" || len(s.missingSubs(v, info)) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		if err := s.extractSubtitles(ctx, v, info); err != nil {
			slog.Warn("subtitle extraction failed", "video", v.ID, "err", err)
		}
	}()
}

// extractSubtitles writes every embedded text track to the cache in one pass.
func (s *server) extractSubtitles(ctx context.Context, v store.Video, info mediaInfo) error {
	if s.cacheDir == "" {
		return fmt.Errorf("no cache directory")
	}
	// One extraction per video at a time; latecomers wait, then find it cached.
	muAny, _ := s.subLocks.LoadOrStore(v.ID, make(chan struct{}, 1))
	lock := muAny.(chan struct{})
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		return ctx.Err()
	}
	missing := s.missingSubs(v, info)
	if len(missing) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(s.cacheDir, "subs"), 0o755); err != nil {
		return err
	}
	args := []string{"-v", "error", "-nostdin", "-y", "-i", v.FilePath()}
	for _, idx := range missing {
		args = append(args, "-map", "0:"+strconv.Itoa(idx), "-c:s", "srt", "-f", "srt", s.subCachePath(v, idx)+".part")
	}
	out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput() //nolint:gosec
	if err != nil {
		for _, idx := range missing {
			os.Remove(s.subCachePath(v, idx) + ".part") //nolint:errcheck
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for _, idx := range missing {
		p := s.subCachePath(v, idx)
		if err := os.Rename(p+".part", p); err != nil {
			return err
		}
	}
	return nil
}

// startSubtitlePreparer extracts embedded subtitles for the whole library in
// the background, pausing whenever something is being watched.
func (s *server) startSubtitlePreparer(ctx context.Context) {
	failed := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		videos, err := s.store.ListVideos(ctx)
		if err != nil {
			continue
		}
		for _, v := range videos {
			if ctx.Err() != nil || s.streamingRecently() {
				break
			}
			if failed[v.FilePath()] {
				continue
			}
			info, err := s.media.get(v.FilePath())
			if err != nil || len(s.missingSubs(v, info)) == 0 {
				continue
			}
			jobCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
			go func() { // give the disk back as soon as someone presses play
				for {
					select {
					case <-jobCtx.Done():
						return
					case <-time.After(time.Second):
						if s.streamingRecently() {
							cancel()
						}
					}
				}
			}()
			err = s.extractSubtitles(jobCtx, v, info)
			interrupted := jobCtx.Err() != nil
			cancel()
			if err != nil && !interrupted {
				failed[v.FilePath()] = true
				slog.Warn("subtitle extraction failed", "path", v.FilePath(), "err", err)
			}
		}
	}
}
