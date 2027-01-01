// thumbnails.go keeps the thumbnails this program makes in one folder beside
// the database.
//
// videos.thumbnail_path holds just a file name, like "12.jpg", for those, so
// that the library's folder can be moved. A full path is a *_thumb.jpg beside
// its video: older versions made these, and people can supply their own.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/maxgarvey/video_manger/store"
	"github.com/maxgarvey/video_manger/transcode"
)

// ownThumb matches the names of thumbnails in thumbDir; the number is the video's id.
var ownThumb = regexp.MustCompile(`^(\d+)\.jpg$`)

// thumbnailDir is the folder for the library at dbPath. It is named after the
// database because several can share a folder.
func thumbnailDir(dbPath string) string {
	base := filepath.Base(dbPath)
	return filepath.Join(filepath.Dir(dbPath), strings.TrimSuffix(base, filepath.Ext(base))+"_thumbnails")
}

// thumbFile returns where v's thumbnail is, or "" if it has none.
func (s *server) thumbFile(v store.Video) string {
	if ownThumb.MatchString(v.ThumbnailPath) {
		return filepath.Join(s.thumbDir, v.ThumbnailPath)
	}
	return v.ThumbnailPath
}

// makeThumbnail saves the frame at position (0–1) as v's thumbnail. One beside
// the video is left alone, but no longer used.
func (s *server) makeThumbnail(ctx context.Context, v store.Video, position float64) error {
	if err := os.MkdirAll(s.thumbDir, 0o755); err != nil {
		return err
	}
	name := strconv.FormatInt(v.ID, 10) + ".jpg"
	if err := transcode.GenerateThumbnail(v.FilePath(), filepath.Join(s.thumbDir, name), position); err != nil {
		return err
	}
	return retryBusy(func() error { return s.store.UpdateVideoThumbnail(ctx, v.ID, name) })
}

// fillThumbnail gives v a thumbnail: the one beside the video if there is one.
func (s *server) fillThumbnail(v store.Video) {
	ctx := context.Background()
	path := v.FilePath()
	beside := strings.TrimSuffix(path, filepath.Ext(path)) + "_thumb.jpg"
	var err error
	if _, statErr := os.Stat(beside); statErr == nil {
		err = retryBusy(func() error { return s.store.UpdateVideoThumbnail(ctx, v.ID, beside) })
	} else {
		err = s.makeThumbnail(ctx, v, randomPosition())
	}
	if err != nil {
		slog.Debug("no thumbnail", "path", path, "err", err)
	}
}

// randomPosition avoids the very start and end, which are often black.
func randomPosition() float64 { return 0.1 + rand.Float64()*0.8 }

// removeThumbnail deletes the thumbnail made for a video that is being deleted.
func (s *server) removeThumbnail(id int64) {
	err := os.Remove(filepath.Join(s.thumbDir, strconv.FormatInt(id, 10)+".jpg"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("delete thumbnail", "videoID", id, "err", err)
	}
}

// pruneThumbnails deletes thumbnails of videos that have left the library, for
// example with their whole directory. Run it before anything can add videos.
func (s *server) pruneThumbnails(ctx context.Context) {
	files, err := os.ReadDir(s.thumbDir)
	if err != nil {
		return // no thumbnails yet
	}
	for _, f := range files {
		m := ownThumb.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		id, _ := strconv.ParseInt(m[1], 10, 64)
		if _, err := s.store.GetVideo(ctx, id); errors.Is(err, sql.ErrNoRows) {
			s.removeThumbnail(id)
		}
	}
}

func (s *server) handleGenerateThumbnail(w http.ResponseWriter, r *http.Request) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	position := randomPosition()
	if p, err := strconv.ParseFloat(r.URL.Query().Get("position"), 64); err == nil && p >= 0 && p <= 1 {
		position = p
	}
	if err := s.makeThumbnail(r.Context(), video, position); err != nil {
		slog.Warn("generate thumbnail failed", "path", video.FilePath(), "err", err)
		http.Error(w, "failed to generate thumbnail", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *server) handleServeThumbnail(w http.ResponseWriter, r *http.Request) {
	video, ok := s.videoOrError(w, r)
	if !ok {
		return
	}
	file := s.thumbFile(video)
	if file == "" {
		http.Error(w, "no thumbnail", http.StatusNotFound)
		return
	}
	if file != video.ThumbnailPath {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			// The folder was deleted or left behind; the next scan makes a new one.
			if err := s.store.UpdateVideoThumbnail(r.Context(), video.ID, ""); err != nil {
				slog.Warn("forget missing thumbnail", "videoID", video.ID, "err", err)
			}
		}
	}
	http.ServeFile(w, r, file)
}
