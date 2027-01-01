package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

// SQLiteStore implements Store backed by a SQLite database.
type SQLiteStore struct {
	conn *sql.DB
}

// NewSQLite opens (or creates) a SQLite database at path and applies all
// pending migrations from the embedded migrations/ directory.
func NewSQLite(path string) (*SQLiteStore, error) {
	// PRAGMAs must be passed via the DSN so modernc.org/sqlite applies them
	// to every connection the pool opens — PRAGMAs run via conn.Exec() only
	// affect the single connection they ran on, which causes pooled
	// connections to silently drop the busy_timeout and immediately return
	// SQLITE_BUSY instead of waiting.
	pragmas := "_pragma=foreign_keys(1)&_pragma=journal_mode(wal)&_pragma=busy_timeout(15000)"

	// For in-memory databases, use shared cache so multiple connections
	// see the same data (required when MaxOpenConns > 1).  Each caller
	// gets a unique name to avoid cross-contamination in tests.
	var dsn string
	if path == ":memory:" {
		dsn = fmt.Sprintf("file:memdb_%d?mode=memory&cache=shared&%s", time.Now().UnixNano(), pragmas)
	} else {
		dsn = fmt.Sprintf("file:%s?%s", path, pragmas)
	}
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// WAL mode supports concurrent readers alongside a single writer, so
	// we can safely allow multiple connections. This prevents user-facing
	// read queries from queuing behind long-running sync writes.
	conn.SetMaxOpenConns(8)
	if err := runMigrations(conn); err != nil {
		return nil, err
	}
	return &SQLiteStore{conn: conn}, nil
}

// Close releases the underlying database connection.
func (s *SQLiteStore) Close() error {
	return s.conn.Close()
}

// --- Directories ---

func (s *SQLiteStore) GetDirectory(ctx context.Context, id int64) (Directory, error) {
	row := s.conn.QueryRowContext(ctx, `SELECT id, path FROM directories WHERE id = ?`, id)
	var d Directory
	if err := row.Scan(&d.ID, &d.Path); err != nil {
		return Directory{}, err
	}
	return d, nil
}

func (s *SQLiteStore) AddDirectory(ctx context.Context, path string) (Directory, error) {
	var d Directory
	err := s.conn.QueryRowContext(ctx,
		`INSERT INTO directories (path) VALUES (?) RETURNING id, path`, path,
	).Scan(&d.ID, &d.Path)
	return d, err
}

func (s *SQLiteStore) ListDirectories(ctx context.Context) ([]Directory, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT id, path FROM directories ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dirs []Directory
	for rows.Next() {
		var d Directory
		if err := rows.Scan(&d.ID, &d.Path); err != nil {
			return nil, err
		}
		dirs = append(dirs, d)
	}
	return dirs, rows.Err()
}

func (s *SQLiteStore) DeleteDirectory(ctx context.Context, id int64) error {
	_, err := s.conn.ExecContext(ctx, `DELETE FROM directories WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) DeleteDirectoryAndVideos(ctx context.Context, id int64) ([]string, error) {
	// Collect file paths before deletion so the caller can remove them from disk.
	rows, err := s.conn.QueryContext(ctx,
		`SELECT directory_path, filename FROM videos WHERE directory_id = ?`, id)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var dir, file string
		if err := rows.Scan(&dir, &file); err != nil {
			rows.Close()
			return nil, err
		}
		paths = append(paths, filepath.Join(dir, file))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM videos WHERE directory_id = ?`, id); err != nil {
		tx.Rollback() //nolint:errcheck
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM directories WHERE id = ?`, id); err != nil {
		tx.Rollback() //nolint:errcheck
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return paths, nil
}

func (s *SQLiteStore) RenameDirectory(ctx context.Context, id int64, newPath string) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Get old path.
	var oldPath string
	if err := tx.QueryRowContext(ctx, `SELECT path FROM directories WHERE id = ?`, id).Scan(&oldPath); err != nil {
		tx.Rollback() //nolint:errcheck
		return err
	}
	// Update directory row.
	if _, err := tx.ExecContext(ctx, `UPDATE directories SET path = ? WHERE id = ?`, newPath, id); err != nil {
		tx.Rollback() //nolint:errcheck
		return err
	}
	// Update video directory_path: replace old path prefix with new path.
	// This handles both exact matches (videos in the root) and subfolders,
	// which Windows separates with a backslash.
	if _, err := tx.ExecContext(ctx,
		`UPDATE videos SET directory_path = ? || SUBSTR(directory_path, LENGTH(?) + 1)
		 WHERE directory_id = ? AND (directory_path = ? OR SUBSTR(directory_path, 1, LENGTH(?) + 1) IN (? || '/', ? || '\'))`,
		newPath, oldPath, id, oldPath, oldPath, oldPath, oldPath); err != nil {
		tx.Rollback() //nolint:errcheck
		return err
	}
	// Update thumbnail paths that fall under the old directory.
	if _, err := tx.ExecContext(ctx,
		`UPDATE videos SET thumbnail_path = ? || SUBSTR(thumbnail_path, LENGTH(?) + 1)
		 WHERE directory_id = ? AND SUBSTR(thumbnail_path, 1, LENGTH(?) + 1) IN (? || '/', ? || '\')`,
		newPath, oldPath, id, oldPath, oldPath, oldPath); err != nil {
		tx.Rollback() //nolint:errcheck
		return err
	}
	return tx.Commit()
}

// --- Videos (raw SQL — directory_id is nullable, so no sqlc JOIN queries) ---

// videoCols is the SELECT column list shared by every query that returns full
// Video rows, including the eight correlated tag subqueries. The subqueries
// alias video_tags as vtx so the block also works in queries whose outer FROM
// joins video_tags (as vt). Queries using it must provide `FROM videos v` and
// `LEFT JOIN watch_history wh`.
const videoCols = `v.id, v.filename, v.directory_id, v.directory_path,
	       COALESCE((SELECT d.path FROM directories d WHERE d.id=v.directory_id), '') AS root_path,
	       v.display_name,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'show:%' LIMIT 1) AS show_name,
	       v.rating, v.original_filename,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'genre:%' LIMIT 1) AS genre,
	       v.season_number,
	       v.episode_number,
	       v.episode_title,
	       (SELECT GROUP_CONCAT(SUBSTR(t.name, INSTR(t.name,':')+1), ', ')
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'actor:%') AS actors,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'studio:%' LIMIT 1) AS studio,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'channel:%' LIMIT 1) AS channel,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'type:%' LIMIT 1) AS video_type,
	       (SELECT SUBSTR(t.name, INSTR(t.name,':')+1)
	        FROM tags t JOIN video_tags vtx ON t.id=vtx.tag_id
	        WHERE vtx.video_id=v.id AND t.name LIKE 'color:%' LIMIT 1) AS color_label,
	       v.thumbnail_path, v.duration_s, v.air_date,
	       wh.watched_at, v.watched`

func (s *SQLiteStore) UpsertVideo(ctx context.Context, dirID int64, dirPath string, filename string) (Video, error) {
	// RETURNING can't reuse videoCols (no v./wh. aliases are available in
	// that context), so fetch the full row with GetVideo. Upserts only happen
	// on the rare new-file path, where one extra query is cheap.
	var id int64
	if err := s.conn.QueryRowContext(ctx, `
		INSERT INTO videos (filename, directory_id, directory_path, original_filename)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (filename, directory_path)
			DO UPDATE SET directory_id = excluded.directory_id
		RETURNING id
	`, filename, dirID, dirPath, filename).Scan(&id); err != nil {
		return Video{}, err
	}
	return s.GetVideo(ctx, id)
}

func (s *SQLiteStore) ListVideos(ctx context.Context) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		ORDER BY v.directory_path ASC, COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

func (s *SQLiteStore) ListVideosByTag(ctx context.Context, tagID int64) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		JOIN video_tags vt ON v.id = vt.video_id
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE vt.tag_id = ?
		ORDER BY v.directory_path ASC, COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`, tagID)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

func (s *SQLiteStore) ListVideosByDirectory(ctx context.Context, dirID int64) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE v.directory_id = ?
		ORDER BY v.filename ASC
	`, dirID)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

func (s *SQLiteStore) GetVideo(ctx context.Context, id int64) (Video, error) {
	row := s.conn.QueryRowContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE v.id = ?
	`, id)
	return scanVideoRow(row)
}

func (s *SQLiteStore) SetVideoRating(ctx context.Context, id int64, rating int) error {
	_, err := s.conn.ExecContext(ctx, `UPDATE videos SET rating = ? WHERE id = ?`, rating, id)
	return err
}

func (s *SQLiteStore) ListVideosByRating(ctx context.Context) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		ORDER BY v.rating DESC, COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

func (s *SQLiteStore) ListVideosByShow(ctx context.Context, showName string) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		JOIN video_tags vt ON vt.video_id = v.id
		JOIN tags t ON t.id = vt.tag_id
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE t.name = 'show:' || ?
		ORDER BY v.season_number ASC, v.episode_number ASC, COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`, showName)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

// GetNextUnwatchedLite returns only the id and title of the next unwatched
// video, avoiding the expensive correlated subqueries used by GetNextUnwatched.
func (s *SQLiteStore) GetNextUnwatchedLite(ctx context.Context, tagID int64) (int64, string, error) {
	var id int64
	var title string
	var row *sql.Row
	if tagID > 0 {
		row = s.conn.QueryRowContext(ctx, `
			SELECT v.id, COALESCE(NULLIF(v.display_name,''), v.filename)
			FROM videos v
			JOIN video_tags vt ON v.id = vt.video_id
			WHERE vt.tag_id = ? AND v.watched = 0
			ORDER BY COALESCE(NULLIF(v.display_name,''), v.filename)
			LIMIT 1
		`, tagID)
	} else {
		row = s.conn.QueryRowContext(ctx, `
			SELECT v.id, COALESCE(NULLIF(v.display_name,''), v.filename)
			FROM videos v
			WHERE v.watched = 0
			ORDER BY COALESCE(NULLIF(v.display_name,''), v.filename)
			LIMIT 1
		`)
	}
	err := row.Scan(&id, &title)
	return id, title, err
}

// GetNextUnwatchedFromSearchLite returns the id and title of the first
// unwatched video matching the search query.
func (s *SQLiteStore) GetNextUnwatchedFromSearchLite(ctx context.Context, query string, tagID int64) (int64, string, error) {
	if query == "" {
		return s.GetNextUnwatchedLite(ctx, tagID)
	}
	videos, err := s.SearchVideos(ctx, query)
	if err != nil {
		return 0, "", err
	}
	for _, v := range videos {
		if !v.Watched {
			return v.ID, v.Title(), nil
		}
	}
	return 0, "", sql.ErrNoRows
}

func (s *SQLiteStore) GetRandomVideo(ctx context.Context) (Video, error) {
	// Use OFFSET instead of ORDER BY RANDOM() to avoid a full-table sort.
	// MAX(1, …) prevents modulo-by-zero when the table is empty; the query
	// still returns no rows because there are none to offset into.
	row := s.conn.QueryRowContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		LIMIT 1 OFFSET ABS(RANDOM()) % MAX(1, (SELECT COUNT(*) FROM videos))
	`)
	return scanVideoRow(row)
}

func (s *SQLiteStore) ListRecentlyWatched(ctx context.Context, limit int) ([]WatchedVideo, error) {
	// watched_at has 1-second resolution; wh.id breaks ties by insert order.
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`, wh.position
		FROM videos v
		JOIN watch_history wh ON v.id = wh.video_id
		ORDER BY wh.watched_at DESC, wh.id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var watched []WatchedVideo
	for rows.Next() {
		var wv WatchedVideo
		v, err := scanVideoRow(rows, &wv.Position)
		if err != nil {
			return nil, err
		}
		wv.Video = v
		watched = append(watched, wv)
	}
	return watched, rows.Err()
}

func (s *SQLiteStore) ListShowSummaries(ctx context.Context) ([]ShowSummary, error) {
	// Genre/channel/thumbnail come from an arbitrary video of the show via
	// correlated subqueries; the old code took the first video in list order,
	// which was equally arbitrary.
	rows, err := s.conn.QueryContext(ctx, `
		SELECT SUBSTR(t.name, INSTR(t.name,':')+1) AS title,
		       COUNT(DISTINCT CASE WHEN v.season_number > 0 THEN v.season_number END) AS season_count,
		       COUNT(v.id) AS episode_count,
		       COALESCE((SELECT SUBSTR(tg.name, INSTR(tg.name,':')+1)
		        FROM video_tags vts JOIN video_tags vtg ON vtg.video_id = vts.video_id
		        JOIN tags tg ON tg.id = vtg.tag_id
		        WHERE vts.tag_id = t.id AND tg.name LIKE 'genre:%' LIMIT 1), '') AS genre,
		       COALESCE((SELECT SUBSTR(tc.name, INSTR(tc.name,':')+1)
		        FROM video_tags vts JOIN video_tags vtc ON vtc.video_id = vts.video_id
		        JOIN tags tc ON tc.id = vtc.tag_id
		        WHERE vts.tag_id = t.id AND tc.name LIKE 'channel:%' LIMIT 1), '') AS channel,
		       COALESCE((SELECT v2.id FROM videos v2
		        JOIN video_tags vt2 ON vt2.video_id = v2.id
		        WHERE vt2.tag_id = t.id AND v2.thumbnail_path != '' LIMIT 1), 0) AS thumb_video_id
		FROM tags t
		JOIN video_tags vt ON vt.tag_id = t.id
		JOIN videos v ON v.id = vt.video_id
		WHERE t.name LIKE 'show:%'
		GROUP BY t.id
		ORDER BY title COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var shows []ShowSummary
	for rows.Next() {
		var sh ShowSummary
		if err := rows.Scan(&sh.Title, &sh.SeasonCount, &sh.EpisodeCount,
			&sh.Genre, &sh.Channel, &sh.ThumbVideoID); err != nil {
			return nil, err
		}
		shows = append(shows, sh)
	}
	return shows, rows.Err()
}

func (s *SQLiteStore) UpdateVideoName(ctx context.Context, id int64, name string) error {
	_, err := s.conn.ExecContext(ctx, `UPDATE videos SET display_name = ? WHERE id = ?`, name, id)
	return err
}

func (s *SQLiteStore) UpdateVideoShowName(ctx context.Context, id int64, showName string) error {
	return s.SetExclusiveSystemTag(ctx, id, "show", showName)
}

func (s *SQLiteStore) UpdateVideoType(ctx context.Context, id int64, videoType string) error {
	return s.SetExclusiveSystemTag(ctx, id, "type", videoType)
}

func (s *SQLiteStore) ListVideosByType(ctx context.Context, videoType string) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		JOIN video_tags vt ON vt.video_id = v.id
		JOIN tags t ON t.id = vt.tag_id
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE t.name = 'type:' || ?
		ORDER BY v.directory_path ASC, COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`, videoType)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

func (s *SQLiteStore) UpdateVideoThumbnail(ctx context.Context, videoID int64, thumbnailPath string) error {
	_, err := s.conn.ExecContext(ctx, `UPDATE videos SET thumbnail_path = ? WHERE id = ?`, thumbnailPath, videoID)
	return err
}

func (s *SQLiteStore) UpdateVideoDuration(ctx context.Context, videoID int64, duration float64) error {
	_, err := s.conn.ExecContext(ctx, `UPDATE videos SET duration_s = ? WHERE id = ?`, duration, videoID)
	return err
}

func (s *SQLiteStore) DeleteVideo(ctx context.Context, id int64) error {
	_, err := s.conn.ExecContext(ctx, "DELETE FROM videos WHERE id = ?", id)
	return err
}

func (s *SQLiteStore) UpdateVideoPath(ctx context.Context, id, dirID int64, dirPath, filename string) error {
	_, err := s.conn.ExecContext(ctx,
		`UPDATE videos SET directory_id=?, directory_path=?, filename=? WHERE id=?`,
		dirID, dirPath, filename, id)
	return err
}

func (s *SQLiteStore) UpdateVideoFields(ctx context.Context, id int64, f VideoFields) error {
	// Structured numeric fields stay as column updates.
	if _, err := s.conn.ExecContext(ctx,
		`UPDATE videos SET season_number=?, episode_number=?, episode_title=?, air_date=? WHERE id=?`,
		f.SeasonNumber, f.EpisodeNumber, f.EpisodeTitle, f.AirDate, id); err != nil {
		return err
	}
	// season: tag mirrors the season_number column for sidebar filtering.
	seasonVal := ""
	if f.SeasonNumber > 0 {
		seasonVal = strconv.Itoa(f.SeasonNumber)
	}
	if err := s.SetExclusiveSystemTag(ctx, id, "season", seasonVal); err != nil {
		return err
	}
	if err := s.SetExclusiveSystemTag(ctx, id, "genre", f.Genre); err != nil {
		return err
	}
	if err := s.SetExclusiveSystemTag(ctx, id, "studio", f.Studio); err != nil {
		return err
	}
	if err := s.SetExclusiveSystemTag(ctx, id, "channel", f.Channel); err != nil {
		return err
	}
	// Actors: split on comma, one tag per actor.
	actors := splitActors(f.Actors)
	return s.SetMultiSystemTag(ctx, id, "actor", actors)
}

func splitActors(actors string) []string {
	var result []string
	for a := range strings.SplitSeq(actors, ",") {
		if s := strings.TrimSpace(a); s != "" {
			result = append(result, s)
		}
	}
	return result
}

// SearchVideos returns videos where every word of query appears in the title,
// file name, folder or a tag. Punctuation is ignored, so "dark knight" finds
// "The.Dark.Knight.mkv".
func (s *SQLiteStore) SearchVideos(ctx context.Context, query string) ([]Video, error) {
	matches := searchMatcher(query)
	rows, err := s.conn.QueryContext(ctx, `
		SELECT v.id, v.display_name, v.filename, v.directory_path,
		       COALESCE((SELECT d.path FROM directories d WHERE d.id=v.directory_id), ''),
		       COALESCE((SELECT GROUP_CONCAT(t.name, ' ')
		                 FROM tags t JOIN video_tags vt ON t.id=vt.tag_id
		                 WHERE vt.video_id=v.id), '')
		FROM videos v`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var v Video
		var tags string
		if err := rows.Scan(&v.ID, &v.DisplayName, &v.Filename, &v.DirectoryPath, &v.RootPath, &tags); err != nil {
			return nil, err
		}
		if matches(strings.Join([]string{v.DisplayName, v.Filename, v.Folder(), tags}, " ")) {
			ids = append(ids, v.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	idList, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	full, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		WHERE v.id IN (SELECT value FROM json_each(?))
		ORDER BY COALESCE(NULLIF(v.display_name, ''), v.filename) ASC
	`, string(idList))
	if err != nil {
		return nil, err
	}
	return scanVideos(full)
}

var (
	dropApostrophes = strings.NewReplacer("'", "", "\u2019", "")
	dropHyphens     = strings.NewReplacer("-", "")
)

// searchMatcher returns a function reporting whether text matches query.
func searchMatcher(query string) func(text string) bool {
	normalize := func(s string) string { return dropApostrophes.Replace(strings.ToLower(s)) }
	words := strings.FieldsFunc(normalize(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
	if len(words) == 0 {
		// Nothing but punctuation: look for it literally.
		words = []string{strings.ToLower(query)}
		normalize = strings.ToLower
	}
	return func(text string) bool {
		text = normalize(text)
		joined := dropHyphens.Replace(text) // "spiderman" finds "Spider-Man"
		for _, w := range words {
			if !strings.Contains(text, w) && !strings.Contains(joined, w) {
				return false
			}
		}
		return true
	}
}

// --- Tags ---

func (s *SQLiteStore) UpsertTag(ctx context.Context, name string) (Tag, error) {
	var t Tag
	err := s.conn.QueryRowContext(ctx,
		`INSERT INTO tags (name) VALUES (?) ON CONFLICT (name) DO UPDATE SET name = excluded.name RETURNING id, name`,
		name,
	).Scan(&t.ID, &t.Name)
	return t, err
}

// ListTagsByUsage returns tags ordered by how many videos carry them,
// most-used first, with name as the tiebreaker so the order is stable.
func (s *SQLiteStore) ListTagsByUsage(ctx context.Context) ([]Tag, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT t.id, t.name FROM tags t
		LEFT JOIN video_tags vt ON vt.tag_id = t.id
		GROUP BY t.id
		ORDER BY COUNT(vt.video_id) DESC, t.name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

func (s *SQLiteStore) ListTags(ctx context.Context) ([]Tag, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT id, name FROM tags ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

func (s *SQLiteStore) TagVideo(ctx context.Context, videoID, tagID int64) error {
	_, err := s.conn.ExecContext(ctx, `INSERT OR IGNORE INTO video_tags (video_id, tag_id) VALUES (?, ?)`, videoID, tagID)
	return err
}

func (s *SQLiteStore) UntagVideo(ctx context.Context, videoID, tagID int64) error {
	_, err := s.conn.ExecContext(ctx, `DELETE FROM video_tags WHERE video_id = ? AND tag_id = ?`, videoID, tagID)
	return err
}

func (s *SQLiteStore) PruneOrphanTags(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx,
		`DELETE FROM tags WHERE id NOT IN (SELECT DISTINCT tag_id FROM video_tags)`)
	return err
}

func (s *SQLiteStore) ListTagsByVideo(ctx context.Context, videoID int64) ([]Tag, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT t.id, t.name FROM tags t
		JOIN video_tags vt ON t.id = vt.tag_id
		WHERE vt.video_id = ?
		ORDER BY t.name
	`, videoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// SetExclusiveSystemTag removes all tags with prefix "namespace:" from the video
// and upserts "namespace:value". Empty value just removes existing tags.
func (s *SQLiteStore) SetExclusiveSystemTag(ctx context.Context, videoID int64, namespace, value string) error {
	// Remove existing tags for this namespace from this video.
	if _, err := s.conn.ExecContext(ctx, `
		DELETE FROM video_tags WHERE video_id = ? AND tag_id IN (
			SELECT id FROM tags WHERE name LIKE ?
		)`, videoID, namespace+":%"); err != nil {
		return err
	}
	if value == "" {
		return nil
	}
	name := namespace + ":" + value
	if _, err := s.conn.ExecContext(ctx,
		`INSERT OR IGNORE INTO tags (name) VALUES (?)`, name); err != nil {
		return err
	}
	_, err := s.conn.ExecContext(ctx,
		`INSERT OR IGNORE INTO video_tags (video_id, tag_id)
		 SELECT ?, id FROM tags WHERE name = ?`, videoID, name)
	return err
}

// SetMultiSystemTag removes all tags with prefix "namespace:" then adds one tag
// per value in values (empty strings skipped).
func (s *SQLiteStore) SetMultiSystemTag(ctx context.Context, videoID int64, namespace string, values []string) error {
	// Remove all existing tags for this namespace from this video.
	if _, err := s.conn.ExecContext(ctx, `
		DELETE FROM video_tags WHERE video_id = ? AND tag_id IN (
			SELECT id FROM tags WHERE name LIKE ?
		)`, videoID, namespace+":%"); err != nil {
		return err
	}
	for _, value := range values {
		if value == "" {
			continue
		}
		name := namespace + ":" + value
		if _, err := s.conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO tags (name) VALUES (?)`, name); err != nil {
			return err
		}
		if _, err := s.conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO video_tags (video_id, tag_id)
			 SELECT ?, id FROM tags WHERE name = ?`, videoID, name); err != nil {
			return err
		}
	}
	return nil
}

// --- scan helpers ---

func (s *SQLiteStore) ListRecentlyAdded(ctx context.Context, limit int) ([]Video, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT `+videoCols+`
		FROM videos v
		LEFT JOIN watch_history wh ON v.id = wh.video_id
		ORDER BY v.id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	return scanVideos(rows)
}

// rowScanner abstracts *sql.Row and *sql.Rows so one scan body serves both.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanVideoRow scans one videoCols row. extra receives any columns the query
// selects after the videoCols block.
func scanVideoRow(row rowScanner, extra ...any) (Video, error) {
	var v Video
	var dirID sql.NullInt64
	var showName, genre, actors, studio, channel, videoType, colorLabel, thumbnailPath, watchedAt, airDate sql.NullString
	var watched int
	dest := []any{
		&v.ID, &v.Filename, &dirID, &v.DirectoryPath, &v.RootPath, &v.DisplayName, &showName, &v.Rating, &v.OriginalFilename,
		&genre, &v.SeasonNumber, &v.EpisodeNumber, &v.EpisodeTitle, &actors, &studio, &channel, &videoType,
		&colorLabel,
		&thumbnailPath, &v.DurationS, &airDate,
		&watchedAt, &watched,
	}
	dest = append(dest, extra...)
	if err := row.Scan(dest...); err != nil {
		return Video{}, err
	}
	if dirID.Valid {
		v.DirectoryID = dirID.Int64
	}
	v.ShowName = showName.String
	v.Genre = genre.String
	v.Actors = actors.String
	v.Studio = studio.String
	v.Channel = channel.String
	v.VideoType = videoType.String
	v.ColorLabel = colorLabel.String
	v.ThumbnailPath = thumbnailPath.String
	v.AirDate = airDate.String
	if watchedAt.Valid {
		v.WatchedAt = watchedAt.String
	}
	v.Watched = watched != 0
	return v, nil
}

func scanVideos(rows *sql.Rows) ([]Video, error) {
	defer rows.Close()
	var videos []Video
	for rows.Next() {
		v, err := scanVideoRow(rows)
		if err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
}

// --- Settings ---

func (s *SQLiteStore) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.conn.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}

func (s *SQLiteStore) SaveSettings(ctx context.Context, pairs map[string]string) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for k, v := range pairs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value) VALUES (?, ?)
			 ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
			k, v); err != nil {
			tx.Rollback() //nolint:errcheck
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) ListSettingsWithPrefix(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT key, value FROM settings WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		result[k] = v
	}
	return result, rows.Err()
}

// --- Sessions ---

func (s *SQLiteStore) SaveSession(ctx context.Context, token string, expiry time.Time) error {
	_, err := s.conn.ExecContext(ctx,
		`INSERT INTO sessions (token, expires_at) VALUES (?, ?)
		 ON CONFLICT (token) DO UPDATE SET expires_at = excluded.expires_at`,
		token, expiry.Unix())
	return err
}

func (s *SQLiteStore) DeleteSession(ctx context.Context, token string) error {
	_, err := s.conn.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
	return err
}

func (s *SQLiteStore) LoadSessions(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.conn.QueryContext(ctx,
		`SELECT token, expires_at FROM sessions WHERE expires_at > ?`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]time.Time)
	for rows.Next() {
		var token string
		var ts int64
		if err := rows.Scan(&token, &ts); err != nil {
			return nil, err
		}
		m[token] = time.Unix(ts, 0)
	}
	return m, rows.Err()
}

func (s *SQLiteStore) PruneExpiredSessions(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix())
	return err
}

// --- Watch history ---

// RecordWatch saves the resume position. Reaching the credits also marks the
// video watched; starting it doesn't, and rewatching doesn't unmark it.
func (s *SQLiteStore) RecordWatch(ctx context.Context, videoID int64, position float64) error {
	return s.BatchRecordWatch(ctx, []ProgressItem{{ID: videoID, Position: position}})
}

func (s *SQLiteStore) BatchRecordWatch(ctx context.Context, items []ProgressItem) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	for _, item := range items {
		if err := savePosition(ctx, tx, item); err != nil {
			return err
		}
		if err := flagWatched(ctx, tx, item.ID, `duration_s > 0 AND ? >= duration_s * ?`, item.Position, FinishedAtShare); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkWatched marks a video watched whatever its position, and makes it start
// from the beginning next time.
func (s *SQLiteStore) MarkWatched(ctx context.Context, videoID int64) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := savePosition(ctx, tx, ProgressItem{ID: videoID, Position: 1}); err != nil {
		return err
	}
	if err := flagWatched(ctx, tx, videoID, `1`); err != nil {
		return err
	}
	return tx.Commit()
}

func savePosition(ctx context.Context, tx *sql.Tx, item ProgressItem) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO watch_history (video_id, position, watched_at)
		VALUES (?, ?, datetime('now'))
		ON CONFLICT (video_id) DO UPDATE SET
			position   = excluded.position,
			watched_at = excluded.watched_at
	`, item.ID, item.Position)
	return err
}

// flagWatched marks an unwatched video watched if cond holds, and logs it once.
func flagWatched(ctx context.Context, tx *sql.Tx, videoID int64, cond string, args ...any) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE videos SET watched = 1 WHERE id = ? AND watched = 0 AND `+cond,
		append([]any{videoID}, args...)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO watch_events (video_id) VALUES (?)`, videoID)
	}
	return err
}

func (s *SQLiteStore) ClearWatch(ctx context.Context, videoID int64) error {
	if _, err := s.conn.ExecContext(ctx,
		`UPDATE videos SET watched = 0 WHERE id = ?`, videoID); err != nil {
		return err
	}
	_, err := s.conn.ExecContext(ctx,
		`DELETE FROM watch_history WHERE video_id = ?`, videoID)
	return err
}

func (s *SQLiteStore) GetWatch(ctx context.Context, videoID int64) (WatchRecord, error) {
	row := s.conn.QueryRowContext(ctx, `
		SELECT video_id, position, watched_at
		FROM watch_history WHERE video_id = ?
	`, videoID)
	var w WatchRecord
	if err := row.Scan(&w.VideoID, &w.Position, &w.WatchedAt); err != nil {
		return WatchRecord{}, err
	}
	return w, nil
}

func (s *SQLiteStore) ListWatchHistory(ctx context.Context) (map[int64]WatchRecord, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT video_id, position, watched_at FROM watch_history`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[int64]WatchRecord)
	for rows.Next() {
		var w WatchRecord
		if err := rows.Scan(&w.VideoID, &w.Position, &w.WatchedAt); err != nil {
			return nil, err
		}
		m[w.VideoID] = w
	}
	return m, rows.Err()
}
