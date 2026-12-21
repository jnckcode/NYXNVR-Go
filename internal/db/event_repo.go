/*
 * @file event_repo.go
 * @description Repository log event deteksi AI dengan filter kamera, label, confidence, dan tanggal.
 * @functions NewEventRepo, List, Insert, DeleteByID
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

// EventFilter controls query filtering and pagination for AI detection events.
type EventFilter struct {
	CameraID      string
	Label         string
	MinConfidence float64
	StartDate     string
	EndDate       string
	Limit         int
	Offset        int
}

// EventRepo handles persistence for the `events` table.
type EventRepo struct {
	db *sql.DB
}

func NewEventRepo(db *DB) *EventRepo {
	return &EventRepo{db: db.SQL}
}

func (r *EventRepo) List(ctx context.Context, f EventFilter) ([]types.Event, error) {
	where := []string{"1=1"}
	args := make([]any, 0, 7)
	if f.CameraID != "" {
		where = append(where, "camera_id = ?")
		args = append(args, f.CameraID)
	}
	if f.Label != "" {
		where = append(where, "label = ?")
		args = append(args, f.Label)
	}
	if f.MinConfidence > 0 {
		where = append(where, "confidence >= ?")
		args = append(args, f.MinConfidence)
	}
	if f.StartDate != "" {
		where = append(where, "timestamp >= ?")
		args = append(args, f.StartDate)
	}
	if f.EndDate != "" {
		where = append(where, "timestamp <= ?")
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
		SELECT id, camera_id, label, confidence, snapshot_path, timestamp
		FROM events
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY timestamp DESC
		LIMIT ? OFFSET ?
	`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]types.Event, 0, limit)
	for rows.Next() {
		var ev types.Event
		var tsRaw string
		var conf float64
		if err := rows.Scan(&ev.ID, &ev.CameraID, &ev.Label, &conf, &ev.SnapshotPath, &tsRaw); err != nil {
			return nil, err
		}
		ev.Confidence = float32(conf)
		ev.Timestamp = parseSQLiteTime(tsRaw)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (r *EventRepo) Insert(ctx context.Context, cameraID, label string, confidence float32, snapshotPath string) (*types.Event, error) {
	id := newID("evt")
	now := time.Now().UTC()
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO events (id, camera_id, label, confidence, snapshot_path, timestamp)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, cameraID, label, confidence, snapshotPath, now.Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	return &types.Event{
		ID:           id,
		CameraID:     cameraID,
		Label:        label,
		Confidence:   confidence,
		SnapshotPath: snapshotPath,
		Timestamp:    now,
	}, nil
}

func (r *EventRepo) GetByID(ctx context.Context, id string) (*types.Event, error) {
	var ev types.Event
	var tsRaw string
	var conf float64
	err := r.db.QueryRowContext(ctx, `
		SELECT id, camera_id, label, confidence, snapshot_path, timestamp
		FROM events WHERE id = ?
	`, id).Scan(&ev.ID, &ev.CameraID, &ev.Label, &conf, &ev.SnapshotPath, &tsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ev.Confidence = float32(conf)
	ev.Timestamp = parseSQLiteTime(tsRaw)
	return &ev, nil
}

func (r *EventRepo) DeleteByID(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM events WHERE id = ?`, id)
	return err
}

func (r *EventRepo) ListOlderThan(ctx context.Context, cutoff time.Time, limit int) ([]types.Event, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, camera_id, label, confidence, snapshot_path, timestamp
		FROM events
		WHERE timestamp < ?
		ORDER BY timestamp ASC
		LIMIT ?
	`, cutoff.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]types.Event, 0, limit)
	for rows.Next() {
		var ev types.Event
		var tsRaw string
		var conf float64
		if err := rows.Scan(&ev.ID, &ev.CameraID, &ev.Label, &conf, &ev.SnapshotPath, &tsRaw); err != nil {
			return nil, err
		}
		ev.Confidence = float32(conf)
		ev.Timestamp = parseSQLiteTime(tsRaw)
		out = append(out, ev)
	}
	return out, rows.Err()
}

