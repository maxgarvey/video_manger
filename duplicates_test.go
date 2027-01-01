package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindDuplicates(t *testing.T) {
	srv := newTestServer(t)
	dir := t.TempDir()
	big := strings.Repeat("x", dupSamples*dupSampleSize+5000)
	add := func(name, data string) {
		writeFile(t, filepath.Join(dir, name), data)
		addTestVideo(t, srv, filepath.Join(dir, name))
	}
	add("film.mp4", big)
	add("renamed.mp4", big)
	add("sub/other.mp4", big[:len(big)-1]+"y") // same size, different ending
	add("short1.mp4", "data")
	add("short2.mp4", "data")
	add("short3.mp4", "tada")
	add("empty1.mp4", "")
	add("empty2.mp4", "")
	if err := os.Link(filepath.Join(dir, "sub/other.mp4"), filepath.Join(dir, "link.mp4")); err == nil {
		addTestVideo(t, srv, filepath.Join(dir, "link.mp4"))
	}

	videos, _ := srv.store.ListVideos(context.Background())
	var got []string
	for _, g := range findDuplicates(videos) {
		names := []string{}
		for _, v := range g.Videos {
			names = append(names, v.Filename)
		}
		got = append(got, strings.Join(names, "+"))
	}
	if want := "film.mp4+renamed.mp4 short1.mp4+short2.mp4"; strings.Join(got, " ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
