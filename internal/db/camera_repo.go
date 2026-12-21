/*
 * @file camera_repo.go
 * @description Repository CRUD kamera menggunakan parameterized SQLite queries (kompatibel penuh dengan skema v1.2.0).
 * @functions NewCameraRepo, List, GetByID, Create, Update, ToggleEnabled, ToggleAI, UpdateROI, Delete
 * @dependencies context, crypto/rand, database/sql, encoding/hex, fmt, time, internal/types
 */

package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

// ErrNotFound is returned when a requested entity does not exist.
var ErrNotFound = errors.New("not found")

// CameraInput holds fields for creating or updating a camera.
type CameraInput struct {
	Name      *string `json:"name"`
	RTSPURL   *string `json:"rtsp_url"`
	Enabled   *bool   `json:"enabled"`
	AIEnabled *bool   `json:"ai_enabled"`
	ROIConfig *string `json:"roi_config"`
}

// CameraRepo handles persistence for the `cameras` table.
type CameraRepo struct {
	db *sql.DB
}

func NewCameraRepo(db *DB) *CameraRepo {
	return &CameraRepo{db: db.SQL}
}

func (r *CameraRepo) List(ctx context.Context) ([]types.Camera, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, rtsp_url, enabled, ai_enabled, COALESCE(roi_config, ''), created_at
		FROM cameras
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]types.Camera, 0, 8)
	for rows.Next() {
		c, err := scanCamera(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *CameraRepo) GetByID(ctx context.Context, id string) (*types.Camera, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, name, rtsp_url, enabled, ai_enabled, COALESCE(roi_config, ''), created_at
		FROM cameras WHERE id = ?
	`, id)
	c, err := scanCamera(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *CameraRepo) Create(ctx context.Context, name, rtspURL string, enabled, aiEnabled bool, roiConfig string) (*types.Camera, error) {
	id := newID("cam")
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO cameras (id, name, rtsp_url, enabled, ai_enabled, roi_config)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, ''))
	`, id, name, rtspURL, boolToInt(enabled), boolToInt(aiEnabled), roiConfig)
	if err != nil {
		return nil, err
	}
	return r.GetByID(ctx, id)
}

func (r *CameraRepo) Update(ctx context.Context, id string, in CameraInput) (*types.Camera, error) {
	cur, err := r.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != nil && *in.Name != "" {
		cur.Name = *in.Name
	}
	if in.RTSPURL != nil && *in.RTSPURL != "" {
		cur.RTSPURL = *in.RTSPURL
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.AIEnabled != nil {
		cur.AIEnabled = *in.AIEnabled
	}
	if in.ROIConfig != nil {
		cur.ROIConfig = *in.ROIConfig
	}

	_, err = r.db.ExecContext(ctx, `
		UPDATE cameras
		SET name = ?, rtsp_url = ?, enabled = ?, ai_enabled = ?, roi_config = NULLIF(?, '')
		WHERE id = ?
	`, cur.Name, cur.RTSPURL, boolToInt(cur.Enabled), boolToInt(cur.AIEnabled), cur.ROIConfig, id)
	if err != nil {
		return nil, err
	}
	return r.GetByID(ctx, id)
}

func (r *CameraRepo) ToggleEnabled(ctx context.Context, id string, enabled bool) (*types.Camera, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE cameras SET enabled = ? WHERE id = ?`, boolToInt(enabled), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return r.GetByID(ctx, id)
}

func (r *CameraRepo) ToggleAI(ctx context.Context, id string, aiEnabled bool) (*types.Camera, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE cameras SET ai_enabled = ? WHERE id = ?`, boolToInt(aiEnabled), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return r.GetByID(ctx, id)
}

func (r *CameraRepo) UpdateROI(ctx context.Context, id string, roiJSON string) (*types.Camera, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE cameras SET roi_config = NULLIF(?, '') WHERE id = ?`, roiJSON, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return r.GetByID(ctx, id)
}

func (r *CameraRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM cameras WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanCamera(s scanner) (types.Camera, error) {
	var c types.Camera
	var enabled, aiEnabled int
	var createdRaw string
	if err := s.Scan(&c.ID, &c.Name, &c.RTSPURL, &enabled, &aiEnabled, &c.ROIConfig, &createdRaw); err != nil {
		return c, err
	}
	c.Enabled = enabled == 1
	c.AIEnabled = aiEnabled == 1
	c.CreatedAt = parseSQLiteTime(createdRaw)
	return c, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

func parseSQLiteTime(raw string) time.Time {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

