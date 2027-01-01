// home.go builds the home screen: what to carry on with, what was watched
// lately and what is new in the library.
package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/maxgarvey/video_manger/store"
)

const (
	shelfSize       = 12
	resumeAfterS    = 30 // less than this isn't worth resuming
	finishedAtShare = store.FinishedAtShare
)

type homeCard struct {
	ID        int64
	Name      string // tidied for reading
	Title     string // as in the library
	Detail    string
	Location  string
	HasThumb  bool
	Percent   int  // how far in, 0 when not part-way
	InHistory bool // can be removed from the shelf
}

type homeShelf struct {
	Name  string
	Cards []homeCard
}

func (s *server) handleHome(w http.ResponseWriter, r *http.Request) {
	// Look further back than one shelf: finished and unfinished are mixed.
	watched, err := s.store.ListRecentlyWatched(r.Context(), 100)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	added, err := s.store.ListRecentlyAdded(r.Context(), shelfSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var resume, recent, fresh []homeCard
	for _, wv := range watched {
		c := newHomeCard(wv.Video)
		c.InHistory = true
		if partWatched(wv.Position, wv.DurationS) {
			c.Percent, c.Detail = howFar(wv.Position, wv.DurationS)
			resume = append(resume, c)
		} else {
			c.Detail = reltime(wv.WatchedAt)
			recent = append(recent, c)
		}
	}
	for _, v := range added {
		fresh = append(fresh, newHomeCard(v))
	}

	var shelves []homeShelf
	for _, sh := range []homeShelf{{"Continue watching", resume}, {"Recently watched", recent}, {"Recently added", fresh}} {
		if len(sh.Cards) > 0 {
			sh.Cards = sh.Cards[:min(len(sh.Cards), shelfSize)]
			shelves = append(shelves, sh)
		}
	}
	render(w, "home.html", struct {
		Shelves   []homeShelf
		CanManage bool
	}{shelves, s.canManage(r)})
}

func newHomeCard(v store.Video) homeCard {
	c := homeCard{
		ID:       v.ID,
		Name:     displayTitle(v),
		Title:    v.Title(),
		Location: displayPath(v.RootPath, v.Folder(), v.Filename),
		HasThumb: v.ThumbnailPath != "",
	}
	return c
}

// displayTitle is the name to show people: the one they gave the video, or else
// its tidied file name.
func displayTitle(v store.Video) string {
	if v.DisplayName == "" || v.DisplayName == v.Filename {
		return tidyName(v.Filename)
	}
	return v.DisplayName
}

func partWatched(position, duration float64) bool {
	return position >= resumeAfterS && (duration <= 0 || position < duration*finishedAtShare)
}

// howFar describes a part-watched video; zero values if its length is unknown.
func howFar(position, duration float64) (percent int, left string) {
	if duration <= 0 {
		return 0, ""
	}
	return max(1, int(100*position/duration)), timeLeft(duration - position)
}

func timeLeft(seconds float64) string {
	m := int(seconds/60) + 1
	if m < 60 {
		return fmt.Sprintf("%d min left", m)
	}
	return fmt.Sprintf("%d hr %d min left", m/60, m%60)
}

var (
	nameYear    = regexp.MustCompile(`[ (\[](?:19|20)\d\d\b`)
	nameEpisode = regexp.MustCompile(`(?i)\bS\d{1,2} ?E\d{1,3}\b`)
	nameJunk    = regexp.MustCompile(`(?i)[ (\[]+(?:480p|720p|1080p|2160p|4k|bluray|blu-ray|brrip|bdrip|dvdrip|web-?dl|web-?rip|hdtv|x26[45]|h ?26[45]|hevc)\b.*$`)
)

// tidyName turns a release-style file name into something readable:
// "10.To.Midnight.1983.1080p.BluRay.mp4" → "10 To Midnight (1983)".
func tidyName(filename string) string {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	name := base
	if !strings.Contains(name, " ") {
		name = strings.NewReplacer(".", " ", "_", " ").Replace(name)
	}
	name = nameJunk.ReplaceAllString(name, "")
	if !nameEpisode.MatchString(name) {
		// The last believable year is the release: "Blade Runner 2049 2017".
		years := nameYear.FindAllStringIndex(name, -1)
		for i := len(years) - 1; i >= 0; i-- {
			start, end := years[i][0], years[i][1]
			title, year := strings.TrimRight(name[:start], " (["), name[start+1:end]
			if n, _ := strconv.Atoi(year); title != "" && n <= time.Now().Year()+1 {
				name = title + " (" + year + ")"
				break
			}
		}
	}
	if name = strings.TrimSpace(name); name == "" {
		return base
	}
	return name
}
