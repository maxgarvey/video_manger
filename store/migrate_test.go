package store

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestRunMigrations_Fresh(t *testing.T) {
	conn := openTestDB(t)
	if err := runMigrations(conn); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	// All expected tables should exist.
	for _, table := range []string{
		"directories", "tags", "videos", "video_tags",
		"watch_history", "settings", "schema_migrations",
	} {
		var count int
		conn.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table,
		).Scan(&count)
		if count != 1 {
			t.Errorf("expected table %q to exist after migration", table)
		}
	}

	// The `rating` column should exist on the videos table (added by 003_likes).
	var ratingExists int
	conn.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('videos') WHERE name='rating'`,
	).Scan(&ratingExists)
	if ratingExists != 1 {
		t.Error("expected 'rating' column to exist in videos table after migration")
	}
}

func TestRunMigrations_Idempotent(t *testing.T) {
	conn := openTestDB(t)
	if err := runMigrations(conn); err != nil {
		t.Fatalf("first runMigrations: %v", err)
	}
	versions1, err := ListMigrations(conn)
	if err != nil {
		t.Fatalf("ListMigrations after first run: %v", err)
	}

	if err := runMigrations(conn); err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	versions2, err := ListMigrations(conn)
	if err != nil {
		t.Fatalf("ListMigrations after second run: %v", err)
	}

	// Running twice should not add more migrations.
	if len(versions1) != len(versions2) {
		t.Errorf("expected same migration count after double run: first=%v second=%v", versions1, versions2)
	}
	// First migration should always be 001_initial.
	if len(versions1) == 0 || versions1[0] != "001_initial" {
		t.Errorf("expected first migration 001_initial, got %v", versions1)
	}
}

func TestMigration022KeepsOnlyFinished(t *testing.T) {
	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if err := runMigrations(conn); err != nil {
		t.Fatal(err)
	}
	// Recreate a library from before 022, then apply it.
	if _, err := conn.Exec(`
		DELETE FROM schema_migrations WHERE version = '022_watched_means_finished';
		INSERT INTO directories (id, path) VALUES (1, '/v');
		INSERT INTO videos (id, directory_id, filename, duration_s, watched) VALUES
			(1, 1, 'partway', 1000, 1), (2, 1, 'finished', 1000, 1),
			(3, 1, 'marked', 1000, 1), (4, 1, 'unknown length', 0, 1);
		INSERT INTO watch_history (video_id, position) VALUES (1, 400), (2, 990), (3, 1), (4, 400);
	`); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(conn); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]bool{1: false, 2: true, 3: true, 4: true} {
		var got bool
		if err := conn.QueryRow(`SELECT watched FROM videos WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("video %d: watched = %v, want %v", id, got, want)
		}
	}
}
