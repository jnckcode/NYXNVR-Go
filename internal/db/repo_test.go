/*
 * @file repo_test.go
 * @description Integration test untuk SQLite WAL database, CRUD kamera, deduplikasi rekaman, event log, dan validasi settings.
 * @functions TestRepositoriesAndWAL
 * @dependencies context, path/filepath, testing, time, internal/db
 */

package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRepositoriesAndWAL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test_nvr.db")

	d, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer d.Close()

	// Verify WAL mode is active
	var journalMode string
	if err := d.SQL.QueryRowContext(ctx, `PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("pragma journal_mode failed: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected wal journal mode, got %q", journalMode)
	}

	// Verify default seed settings including ai_mode
	settingsRepo := NewSettingsRepo(d)
	aiMode, ok, err := settingsRepo.Get(ctx, "ai_mode")
	if err != nil || !ok || aiMode != "pure_nvr" {
		t.Fatalf("expected default ai_mode=pure_nvr, got %q (ok=%v err=%v)", aiMode, ok, err)
	}

	// Camera CRUD + toggles + ROI
	camRepo := NewCameraRepo(d)
	cam, err := camRepo.Create(ctx, "Gerbang", "rtsp://192.168.1.7/live/ch00_0", true, false, "")
	if err != nil {
		t.Fatalf("Create camera failed: %v", err)
	}
	cam, err = camRepo.ToggleAI(ctx, cam.ID, true)
	if err != nil || !cam.AIEnabled {
		t.Fatalf("ToggleAI failed: cam=%+v err=%v", cam, err)
	}
	cam, err = camRepo.UpdateROI(ctx, cam.ID, `[{"x":0.1,"y":0.1}]`)
	if err != nil || cam.ROIConfig == "" {
		t.Fatalf("UpdateROI failed: cam=%+v err=%v", cam, err)
	}

	// Recording deduplication via unique file_path index
	recRepo := NewRecordingRepo(d)
	now := time.Now().UTC()
	if _, err := recRepo.InsertIgnore(ctx, cam.ID, "/storage/a.mp4", 1024, now, now.Add(time.Minute)); err != nil {
		t.Fatalf("InsertIgnore #1 failed: %v", err)
	}
	if _, err := recRepo.InsertIgnore(ctx, cam.ID, "/storage/a.mp4", 1024, now, now.Add(time.Minute)); err != nil {
		t.Fatalf("InsertIgnore #2 failed: %v", err)
	}
	recs, err := recRepo.List(ctx, RecordingFilter{CameraID: cam.ID})
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 deduplicated recording, got %d (err=%v)", len(recs), err)
	}

	// Events insert & filter
	evtRepo := NewEventRepo(d)
	if _, err := evtRepo.Insert(ctx, cam.ID, "person", 0.91, "/storage/snap1.jpg"); err != nil {
		t.Fatalf("Insert event failed: %v", err)
	}
	evts, err := evtRepo.List(ctx, EventFilter{CameraID: cam.ID, Label: "person", MinConfidence: 0.8})
	if err != nil || len(evts) != 1 {
		t.Fatalf("expected 1 event, got %d (err=%v)", len(evts), err)
	}

	// Delete camera cascades cleanly
	if err := camRepo.Delete(ctx, cam.ID); err != nil {
		t.Fatalf("Delete camera failed: %v", err)
	}
	cams, err := camRepo.List(ctx)
	if err != nil || len(cams) != 0 {
		t.Fatalf("expected 0 cameras after delete, got %d", len(cams))
	}
}

