package store

import (
	"context"
	"testing"
)

func TestRenameDirectory_MovesSubfolders(t *testing.T) {
	for _, c := range []struct{ old, new, sep string }{{`E:\my_movies`, `E:\films`, `\`}, {"/mnt/my_movies", "/mnt/films", "/"}} {
		s, err := NewSQLite(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		d, _ := s.AddDirectory(ctx, c.old)
		top, _ := s.UpsertVideo(ctx, d.ID, c.old, "a.mp4")
		sub, _ := s.UpsertVideo(ctx, d.ID, c.old+c.sep+"Marvel", "b.mp4")
		lookalike, _ := s.UpsertVideo(ctx, d.ID, c.old+"2", "c.mp4")
		s.UpdateVideoThumbnail(ctx, sub.ID, c.old+c.sep+"Marvel"+c.sep+"b.jpg") //nolint:errcheck
		if err := s.RenameDirectory(ctx, d.ID, c.new); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[int64]string{top.ID: c.new, sub.ID: c.new + c.sep + "Marvel", lookalike.ID: c.old + "2"} {
			if v, _ := s.GetVideo(ctx, id); v.DirectoryPath != want {
				t.Errorf("got %q, want %q", v.DirectoryPath, want)
			}
		}
		if v, _ := s.GetVideo(ctx, sub.ID); v.ThumbnailPath != c.new+c.sep+"Marvel"+c.sep+"b.jpg" {
			t.Errorf("thumbnail left at %q", v.ThumbnailPath)
		}
		s.Close() //nolint:errcheck
	}
}
