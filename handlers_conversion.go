// handlers_conversion.go – ffmpeg-based conversion, USB export, and trim handlers.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/maxgarvey/video_manger/metadata"
	"github.com/maxgarvey/video_manger/store"
	"github.com/maxgarvey/video_manger/transcode"
)

// ── Convert ───────────────────────────────────────────────────────────────────

func (s *server) handleConvertStart(w http.ResponseWriter, r *http.Request) {
	// Validate inputs first so bad requests get proper 4xx responses even
	// when ffmpeg is not installed on the current system.
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}

	formatKey := r.FormValue("format")
	quality := r.FormValue("quality")

	f, fok := transcode.Formats[formatKey]
	if !fok {
		http.Error(w, "unknown format", http.StatusBadRequest)
		return
	}

	src := video.FilePath()
	dir := filepath.Dir(src)
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))

	// Reject if the output name would collide with the source (e.g. mkv→mkv).
	if stem+f.Ext == filepath.Base(src) {
		http.Error(w, "output would overwrite source — choose a different format", http.StatusBadRequest)
		return
	}

	if _, err := exec.LookPath("ffmpeg"); err != nil {
		http.Error(w, "ffmpeg is not installed — conversion is unavailable", http.StatusServiceUnavailable)
		return
	}

	outName := freeOutputName(dir, stem, "", f.Ext)
	dst := filepath.Join(dir, outName)

	dirID := video.DirectoryID
	jobID := s.startFFmpegJob(func(send func(string)) (string, error) {
		totalSecs := metadata.ReadDuration(src)
		if err := transcode.ConvertProgress(context.Background(), src, dst, f, quality, totalSecs, send); err != nil {
			if rmErr := os.Remove(dst); rmErr != nil && !os.IsNotExist(rmErr) {
				slog.Warn("convert: remove failed output", "path", dst, "err", rmErr)
			}
			return "", err
		}
		if d, err := s.store.GetDirectory(context.Background(), dirID); err == nil {
			s.startSyncDir(d)
		}
		return outName, nil
	})

	render(w, "convert_progress.html", convertProgressView{jobID, video.ID, outName})
}

// convertProgressView is the template data for convert_progress.html, which
// subscribes to /videos/{VideoID}/convert/events/{JobID} via SSE.
type convertProgressView struct {
	JobID   string
	VideoID int64
	OutName string
}

// startFFmpegJob registers a convertJob and runs work in a background
// goroutine after acquiring a convert slot. work streams progress lines via
// send and returns the output name announced in the SSE "done" event. The
// returned jobID is consumed by handleConvertEvents.
func (s *server) startFFmpegJob(work func(send func(string)) (string, error)) string {
	jobID := newToken()
	// 65536 lines: ffmpeg emits roughly one progress line per frame; a 2-hour
	// film at 24 fps produces ~170 000 lines.  When the buffer is full the
	// non-blocking send silently drops lines so the conversion still completes,
	// but the SSE client may see gaps.  65536 covers most single-pass converts
	// at no more than ~6 MB of heap (a few hundred bytes per string).
	job := &convertJob{ch: make(chan string, 65536)}
	s.convertJobsMu.Lock()
	s.convertJobs[jobID] = job
	s.convertJobsMu.Unlock()

	go func() {
		defer scheduleJobCleanup(job.ch, func() {
			s.convertJobsMu.Lock()
			delete(s.convertJobs, jobID)
			s.convertJobsMu.Unlock()
		})

		send := func(line string) {
			select {
			case job.ch <- line:
			default:
			}
		}

		send("[queue] Waiting for convert slot…")
		s.convertSem <- struct{}{}
		defer func() { <-s.convertSem }()

		outName, err := work(send)
		if err != nil {
			job.err = err
			return
		}
		job.outName = outName
	}()
	return jobID
}

// handleConvertEvents streams ffmpeg conversion progress for a background job
// as Server-Sent Events. Sends a "done" event with the output filename on
// success, or an "error" event with the error message on failure.
func (s *server) handleConvertEvents(w http.ResponseWriter, r *http.Request) {
	jobID := chi.URLParam(r, "jobID")
	s.convertJobsMu.Lock()
	job, ok := s.convertJobs[jobID]
	s.convertJobsMu.Unlock()
	if !ok {
		http.Error(w, "job not found", http.StatusNotFound)
		return
	}

	sse, ok := newSSEWriter(w)
	if !ok {
		return
	}

	ctx := r.Context()
loop:
	for {
		select {
		case line, open := <-job.ch:
			if !open {
				break loop
			}
			sse.Data(line)
		case <-ctx.Done():
			return
		}
	}

	if job.err != nil {
		sse.Event("error", job.err.Error())
	} else {
		sse.Event("done", job.outName)
	}
}

// ── USB export ────────────────────────────────────────────────────────────────

// handleExportUSB re-encodes the video as H.264+AAC MP4 optimised for USB
// playback. The output is written to the same directory as the source with a
// "_usb" suffix. The re-encode runs as a background job; progress streams to
// the client over SSE (same flow as convert).
func (s *server) handleExportUSB(w http.ResponseWriter, r *http.Request) {
	// Validate video ID before binary check so unknown IDs get 404, not 503.
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		http.Error(w, "ffmpeg is not installed — export is unavailable", http.StatusServiceUnavailable)
		return
	}

	src := video.FilePath()
	dir := filepath.Dir(src)
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	dstName := freeOutputName(dir, stem, "_usb", ".mp4")
	dst := filepath.Join(dir, dstName)

	dirID := video.DirectoryID
	jobID := s.startFFmpegJob(func(send func(string)) (string, error) {
		totalSecs := metadata.ReadDuration(src)
		if err := transcode.ExportUSBProgress(context.Background(), src, dst, totalSecs, send); err != nil {
			if rmErr := os.Remove(dst); rmErr != nil && !os.IsNotExist(rmErr) {
				slog.Warn("export usb: remove failed output", "path", dst, "err", rmErr)
			}
			return "", err
		}
		if d, err := s.store.GetDirectory(context.Background(), dirID); err == nil {
			s.startSyncDir(d)
		}
		return dstName, nil
	})

	render(w, "convert_progress.html", convertProgressView{jobID, video.ID, dstName})
}

// ── Shared helpers ────────────────────────────────────────────────────────────

// copyVideoMetadata copies structured fields, display name, show name, video
// type, and user-applied tags from src to dstID. nameSuffix is appended to
// the display name when it is non-empty (e.g. " (trim)", " (delogo)").
func (s *server) copyVideoMetadata(ctx context.Context, src store.Video, dstID int64, nameSuffix string) {
	fields := store.VideoFields{
		Genre:         src.Genre,
		SeasonNumber:  src.SeasonNumber,
		EpisodeNumber: src.EpisodeNumber,
		EpisodeTitle:  src.EpisodeTitle,
		Actors:        src.Actors,
		Studio:        src.Studio,
		Channel:       src.Channel,
		AirDate:       src.AirDate,
	}
	_ = s.store.UpdateVideoFields(ctx, dstID, fields)
	if src.DisplayName != "" {
		_ = s.store.UpdateVideoName(ctx, dstID, src.DisplayName+nameSuffix)
	}
	if src.ShowName != "" {
		_ = s.store.UpdateVideoShowName(ctx, dstID, src.ShowName)
	}
	if src.VideoType != "" {
		_ = s.store.UpdateVideoType(ctx, dstID, src.VideoType)
	}
	if tags, err := s.store.ListTagsByVideo(ctx, src.ID); err == nil {
		for _, t := range tags {
			// System tags (namespace:value) are managed via UpdateVideoFields.
			if !strings.Contains(t.Name, ":") {
				if tagRec, err := s.store.UpsertTag(ctx, t.Name); err == nil {
					_ = s.store.TagVideo(ctx, dstID, tagRec.ID)
				}
			}
		}
	}
}

// ── Trim ──────────────────────────────────────────────────────────────────────

func (s *server) handleTrim(w http.ResponseWriter, r *http.Request) {
	// Validate video ID before binary check so unknown IDs get 404, not 503.
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		http.Error(w, "ffmpeg is not installed — trimming is unavailable", http.StatusServiceUnavailable)
		return
	}

	start := strings.TrimSpace(r.FormValue("start"))
	end := strings.TrimSpace(r.FormValue("end"))
	if start == "" {
		start = "0"
	}

	keepOriginal := r.FormValue("keep_original") != "0"

	src := video.FilePath()
	dir := filepath.Dir(src)
	ext := filepath.Ext(src)
	stem := strings.TrimSuffix(filepath.Base(src), ext)

	var dst, dstName string
	if keepOriginal {
		dstName = freeOutputName(dir, stem, "_trim", ext)
		dst = filepath.Join(dir, dstName)
	} else {
		dst = src + ".trimtmp"
	}

	if err := transcode.Trim(r.Context(), s.convertSem, src, dst, start, end); err != nil {
		http.Error(w, "trim failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var newVid store.Video
	if keepOriginal {
		// Upsert the new file synchronously so the client can open it immediately.
		if upserted, err := s.store.UpsertVideo(r.Context(), video.DirectoryID, dir, dstName); err == nil {
			s.copyVideoMetadata(r.Context(), video, upserted.ID, " (trim)")
			newVid = upserted
		}
	} else {
		if err := os.Rename(dst, src); err != nil {
			os.Remove(dst)
			http.Error(w, "replace failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		newVid = video // same DB record, file at src is now the trimmed content
	}

	titleJSON, _ := json.Marshal(newVid.DisplayName)
	if newVid.DisplayName == "" {
		if keepOriginal {
			titleJSON, _ = json.Marshal(dstName)
		} else {
			titleJSON, _ = json.Marshal(filepath.Base(src))
		}
	}
	w.Header().Set("HX-Trigger", fmt.Sprintf(`{"trimComplete":{"videoId":%d,"title":%s}}`, newVid.ID, titleJSON))

	if d, err := s.store.GetDirectory(r.Context(), video.DirectoryID); err == nil {
		s.startSyncDir(d)
	}
	s.serveVideoList(w, r)
}

// ── Delogo ────────────────────────────────────────────────────────────────────

func (s *server) handleDelogo(w http.ResponseWriter, r *http.Request) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		http.Error(w, "ffmpeg is not installed — delogo is unavailable", http.StatusServiceUnavailable)
		return
	}

	parseIntParam := func(name string) (int, bool) {
		val := strings.TrimSpace(r.FormValue(name))
		var n int
		if _, err := fmt.Sscan(val, &n); err != nil || n < 0 {
			http.Error(w, "invalid parameter: "+name, http.StatusBadRequest)
			return 0, false
		}
		return n, true
	}

	x, ok := parseIntParam("x")
	if !ok {
		return
	}
	y, ok := parseIntParam("y")
	if !ok {
		return
	}
	wPx, ok := parseIntParam("w")
	if !ok {
		return
	}
	hPx, ok := parseIntParam("h")
	if !ok {
		return
	}
	if wPx == 0 || hPx == 0 {
		http.Error(w, "w and h must be greater than 0", http.StatusBadRequest)
		return
	}

	color := strings.TrimSpace(r.FormValue("color"))
	colorRe := `^0x[0-9A-Fa-f]{6}$`
	matched, _ := regexp.MatchString(colorRe, color)
	if !matched {
		http.Error(w, "invalid color: must be 0xRRGGBB", http.StatusBadRequest)
		return
	}

	keepOriginal := r.FormValue("keep_original") != "0"

	src := video.FilePath()
	dir := filepath.Dir(src)
	ext := filepath.Ext(src)
	stem := strings.TrimSuffix(filepath.Base(src), ext)

	var dst, dstName string
	if keepOriginal {
		dstName = freeOutputName(dir, stem, "_delogo", ext)
		dst = filepath.Join(dir, dstName)
	} else {
		// ffmpeg picks the format from the extension, so it has to come last.
		dst = filepath.Join(dir, tempPrefix+"delogo_"+stem+ext)
	}

	// The re-encode runs as a background job; progress streams to the client
	// over SSE (same flow as convert). Post-processing (upsert/rename) happens
	// in the job so the request returns immediately.
	outName := dstName
	if !keepOriginal {
		outName = filepath.Base(src)
	}
	jobID := s.startFFmpegJob(func(send func(string)) (string, error) {
		ctx := context.Background()
		totalSecs := metadata.ReadDuration(src)
		if err := transcode.DelogoProgress(ctx, src, dst, x, y, wPx, hPx, color, totalSecs, send); err != nil {
			if rmErr := os.Remove(dst); rmErr != nil && !os.IsNotExist(rmErr) {
				slog.Warn("delogo: remove failed output", "path", dst, "err", rmErr)
			}
			return "", err
		}
		if keepOriginal {
			if upserted, err := s.store.UpsertVideo(ctx, video.DirectoryID, dir, dstName); err == nil {
				s.copyVideoMetadata(ctx, video, upserted.ID, " (delogo)")
			}
		} else if err := os.Rename(dst, src); err != nil {
			os.Remove(dst)
			return "", fmt.Errorf("replace failed: %w", err)
		}
		if d, err := s.store.GetDirectory(ctx, video.DirectoryID); err == nil {
			s.startSyncDir(d)
		}
		return outName, nil
	})

	render(w, "convert_progress.html", convertProgressView{jobID, video.ID, outName})
}
