/*
 * @file recording_repo.go
 * @description Repository segmen rekaman MP4 dengan deduplikasi indeks unik file_path.
 * @functions NewRecordingRepo, List, InsertIgnore, DeleteByID
 * @dependencies context, database/sql, strings, time, internal/types
 */

package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

// RecordingFilter controls query filtering and pagination for recordings.
type RecordingFilter struct {
	CameraID  string
	StartDate string
	EndDate   string
	Limit     int
	Offset    int
}

// RecordingRepo handles persistence for the `recordings` table.
type RecordingRepo struct {
	db *sql.DB
}

func NewRecordingRepo(db *DB) *RecordingRepo {
	return &RecordingRepo{db: db.SQL}
}

func (r *RecordingRepo) List(ctx context.Context, f RecordingFilter) ([]types.Recording, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 5)
	if f.CameraID != "" {
		where = append(where, "camera_id = ?")
		args = append(args, f.CameraID)
	}
	if f.StartDate != "" {
		where = append(where, "start_time >= ?")
		args = append(args, f.StartDate)
	}
	if f.EndDate != "" {
		where = append(where, "end_time <= ?")
		args = append(args, f.EndDate)
	}

	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)

	query := `
		SELECT id, camera_id, file_path, file_size, start_time, end_time
		FROM recordings
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY start_time DESC
		LIMIT ? OFFSET ?
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]types.Recording, 0, limit)
	for rows.Next() {
		var rec types.Recording
		var startRaw, endRaw string
		if err := rows.Scan(&rec.ID, &rec.CameraID, &rec.FilePath, &rec.FileSize, &startRaw, &endRaw); err != nil {
			return nil, err
		}
		rec.StartTime = parseSQLiteTime(startRaw)
		rec.EndTime = parseSQLiteTime(endRaw)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// InsertIgnore inserts a recording segment idempotently (enforced by UNIQUE INDEX idx_recordings_filepath).
func (r *RecordingRepo) InsertIgnore(ctx context.Context, cameraID, filePath string, fileSize int64, start, end time.Time) (string, error) {
	id := newID("rec")
	_, err := r.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO recordings (id, camera_id, file_path, file_size, start_time, end_time)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, cameraID, filePath, fileSize, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	return id, err
}

// UpdateByPath refreshes final file size and end_time when a segment closes.
func (r *RecordingRepo) UpdateByPath(ctx context.Context, filePath string, fileSize int64, end time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE recordings SET file_size = ?, end_time = ? WHERE file_path = ?
	`, fileSize, end.UTC().Format(time.RFC3339), filePath)
	return err
}

func (r *RecordingRepo) GetByID(ctx context.Context, id string) (*types.Recording, error) {
	var rec types.Recording
	var startRaw, endRaw string
	err := r.db.QueryRowContext(ctx, `
		SELECT id, camera_id, file_path, file_size, start_time, end_time
		FROM recordings WHERE id = ?
	`, id).Scan(&rec.ID, &rec.CameraID, &rec.FilePath, &rec.FileSize, &startRaw, &endRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rec.StartTime = parseSQLiteTime(startRaw)
	rec.EndTime = parseSQLiteTime(endRaw)
	return &rec, nil
}

func (r *RecordingRepo) DeleteByID(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, id)
	return err
}

func (r *RecordingRepo) ListOlderThan(ctx context.Context, cutoff time.Time, limit int) ([]types.Recording, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, camera_id, file_path, file_size, start_time, end_time
		FROM recordings
		WHERE start_time < ?
		ORDER BY start_time ASC
		LIMIT ?
	`, cutoff.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]types.Recording, 0, limit)
	for rows.Next() {
		var rec types.Recording
		var startRaw, endRaw string
		if err := rows.Scan(&rec.ID, &rec.CameraID, &rec.FilePath, &rec.FileSize, &startRaw, &endRaw); err != nil {
			return nil, err
		}
		rec.StartTime = parseSQLiteTime(startRaw)
		rec.EndTime = parseSQLiteTime(endRaw)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *RecordingRepo) OldestStartTime(ctx context.Context) string {
	var raw sql.NullString
	if err := r.db.QueryRowContext(ctx, `SELECT MIN(start_time) FROM recordings`).Scan(&raw); err != nil || !raw.Valid {
		return ""
	}
	return raw.String
}

