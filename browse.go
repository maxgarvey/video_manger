// browse.go – folder view of the library for the Roku channel.
package main

import (
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/maxgarvey/video_manger/store"
)

// apiFolder is a folder holding at least two videos, at any depth.
type apiFolder struct {
	Name         string `json:"name"`
	DirID        int64  `json:"dir"`  // registered directory
	Path         string `json:"path"` // within that directory, slash-separated
	Count        int    `json:"video_count"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
	Location     string `json:"location"`
}

type apiListing struct {
	Folders []apiFolder `json:"folders"`
	Videos  []apiVideo  `json:"videos"`
}

// displayPath formats a location for people, e.g. "Movies / Marvel / a.mkv".
func displayPath(root, folder, file string) string {
	var parts []string
	if root != "" {
		parts = append(parts, folderLabel(root))
	}
	if folder != "" {
		parts = append(parts, strings.Split(folder, "/")...)
	}
	if file != "" {
		parts = append(parts, file)
	}
	return strings.Join(parts, " / ")
}

// GET /api/browse
// Lists one folder. Folders containing a single video are replaced by that
// video, so opening a folder always offers a choice.
//
//	dir=<id>          registered directory; omit for the top of the library
//	path=<a/b>        folder within dir
//	type=<TV|Movie…>  only videos of this type
func (s *server) handleAPIBrowse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var dirID int64
	if d := q.Get("dir"); d != "" {
		var err error
		if dirID, err = strconv.ParseInt(d, 10, 64); err != nil {
			http.Error(w, "invalid dir", http.StatusBadRequest)
			return
		}
	}
	var (
		videos []store.Video
		err    error
	)
	if t := q.Get("type"); t != "" {
		videos, err = s.store.ListVideosByType(r.Context(), t)
	} else {
		videos, err = s.store.ListVideos(r.Context())
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, listFolder(videos, dirID, strings.Trim(q.Get("path"), "/")))
}

func listFolder(videos []store.Video, dirID int64, folder string) apiListing {
	// With a single registered directory, start inside it.
	if dirID == 0 && len(videos) > 0 {
		dirID = videos[0].DirectoryID
		for _, v := range videos {
			if v.DirectoryID != dirID {
				dirID = 0
				break
			}
		}
	}

	type key struct {
		dir  int64
		name string
	}
	var files []store.Video
	groups := map[key][]store.Video{}
	for _, v := range videos {
		if v.RootPath == "" && dirID == 0 {
			files = append(files, v) // its directory was unregistered
			continue
		}
		if dirID == 0 {
			k := key{dir: v.DirectoryID}
			groups[k] = append(groups[k], v)
			continue
		}
		if v.DirectoryID != dirID {
			continue
		}
		rest := v.Folder()
		if folder != "" {
			if rest != folder && !strings.HasPrefix(rest, folder+"/") {
				continue
			}
			rest = strings.TrimPrefix(rest[len(folder):], "/")
		}
		if rest == "" {
			files = append(files, v)
			continue
		}
		name, _, _ := strings.Cut(rest, "/")
		k := key{dirID, name}
		groups[k] = append(groups[k], v)
	}

	out := apiListing{Folders: []apiFolder{}, Videos: []apiVideo{}}
	for k, vs := range groups {
		if len(vs) == 1 {
			files = append(files, vs[0])
			continue
		}
		f := apiFolder{DirID: k.dir, Count: len(vs)}
		if k.name == "" {
			f.Name = folderLabel(vs[0].RootPath)
		} else {
			// Go straight to the first folder that offers a choice.
			f.Path = commonFolder(vs)
			f.Name = strings.ReplaceAll(strings.TrimPrefix(f.Path[len(folder):], "/"), "/", " / ")
		}
		f.Location = displayPath(vs[0].RootPath, f.Path, "")
		for _, v := range vs {
			if v.ThumbnailPath != "" {
				f.ThumbnailURL = videoToAPI(v).ThumbnailURL
				break
			}
		}
		out.Folders = append(out.Folders, f)
	}
	sort.Slice(out.Folders, func(i, j int) bool {
		a, b := out.Folders[i], out.Folders[j]
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		return a.Location < b.Location
	})
	for _, v := range files {
		out.Videos = append(out.Videos, videoToAPI(v))
	}
	sort.SliceStable(out.Videos, func(i, j int) bool {
		return strings.ToLower(out.Videos[i].DisplayTitle) < strings.ToLower(out.Videos[j].DisplayTitle)
	})
	return out
}

// commonFolder returns the deepest folder containing all of videos.
func commonFolder(videos []store.Video) string {
	common := videos[0].Folder()
	for _, v := range videos[1:] {
		f := v.Folder()
		for common != "" && f != common && !strings.HasPrefix(f, common+"/") {
			if common = path.Dir(common); common == "." {
				common = ""
			}
		}
	}
	return common
}
