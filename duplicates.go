// duplicates.go finds copies of the same video, whatever they are called.
package main

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"

	"github.com/maxgarvey/video_manger/store"
)

const (
	dupSamples    = 16
	dupSampleSize = 64 << 10
)

// dupGroup is a set of files with the same contents.
type dupGroup struct {
	SizeMB string
	Videos []store.Video
}

func (s *server) handleListDuplicates(w http.ResponseWriter, r *http.Request) {
	videos, err := s.store.ListVideos(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, "duplicates.html", findDuplicates(videos))
}

// findDuplicates returns groups of copies, largest files first. Only files of
// equal size are opened.
func findDuplicates(videos []store.Video) []dupGroup {
	type file struct {
		video store.Video
		info  os.FileInfo
	}
	bySize := map[int64][]file{}
	for _, v := range videos {
		info, err := os.Stat(v.FilePath())
		if err != nil || info.Size() == 0 {
			continue
		}
		size := info.Size()
		// Two entries can lead to one file, through a link or differences in
		// case. Deleting one of them would delete the only copy.
		if !slices.ContainsFunc(bySize[size], func(f file) bool { return os.SameFile(f.info, info) }) {
			bySize[size] = append(bySize[size], file{v, info})
		}
	}

	type found struct {
		size  int64
		group dupGroup
	}
	var all []found
	for size, files := range bySize {
		if len(files) < 2 {
			continue
		}
		byContent := map[[sha256.Size]byte][]store.Video{}
		for _, f := range files {
			sum, err := sampleHash(f.video.FilePath(), size)
			if err != nil {
				slog.Warn("compare for duplicates", "path", f.video.FilePath(), "err", err)
				continue
			}
			byContent[sum] = append(byContent[sum], f.video)
		}
		for _, vs := range byContent {
			if len(vs) > 1 {
				all = append(all, found{size, dupGroup{SizeMB: fmt.Sprintf("%.1f MB", float64(size)/(1<<20)), Videos: vs}})
			}
		}
	}
	slices.SortFunc(all, func(a, b found) int {
		return cmp.Or(cmp.Compare(b.size, a.size), cmp.Compare(a.group.Videos[0].ID, b.group.Videos[0].ID))
	})
	groups := make([]dupGroup, len(all))
	for i, f := range all {
		groups[i] = f.group
	}
	return groups
}

// sampleHash hashes pieces spread evenly over a file, including both ends, as
// reading whole movies would take minutes. Small files are read completely.
func sampleHash(path string, size int64) (sum [sha256.Size]byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close() //nolint:errcheck
	h := sha256.New()
	if size <= dupSamples*dupSampleSize {
		_, err = io.Copy(h, f)
	} else {
		for i := int64(0); i < dupSamples && err == nil; i++ {
			at := (size - dupSampleSize) / (dupSamples - 1) * i
			if i == dupSamples-1 {
				at = size - dupSampleSize
			}
			_, err = io.Copy(h, io.NewSectionReader(f, at, dupSampleSize))
		}
	}
	copy(sum[:], h.Sum(nil))
	return sum, err
}
