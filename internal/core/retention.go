/*
 * @file retention.go
 * @description RetentionWorker periodik untuk auto-delete rekaman MP4 dan snapshot berdasarkan retention_hours & trigger manual purge.
 * @functions NewRetentionWorker, Start, ExecuteCycle, Status
 * @dependencies context, fmt, log, os, strconv, sync, time, internal/core/settings.go, internal/db
 */

package core

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/db"
)

// PurgeResult summarizes one retention cleanup execution.
type PurgeResult struct {
	PurgedRecordings int    `json:"purgedByAge"`
	PurgedSnapshots  int    `json:"purgedSnapshots"`
	FreedBytes       int64  `json:"freedBytes"`
	FreedHuman       string `json:"freedHuman"`
	ExecutedAt       string `json:"executedAt"`
}

// RetentionStatus reports active policy and last cleanup result.
type RetentionStatus struct {
	AutoDeleteEnabled    bool        `json:"autoDeleteEnabled"`
	AutoDeleteSnapshots  bool        `json:"autoDeleteSnapshots"`
	RetentionHours       int         `json:"retentionHours"`
	DiskThresholdPercent int         `json:"diskThresholdPercent"`
	OldestRecording      string      `json:"oldestRecording,omitempty"`
	LastRun              PurgeResult `json:"lastRun"`
}

// RetentionWorker removes expired recordings and snapshots on a 5-minute schedule.
type RetentionWorker struct {
	recRepo  *db.RecordingRepo
	evtRepo  *db.EventRepo
	settings *SettingsService
	mu       sync.RWMutex
	lastRun  PurgeResult
}

func NewRetentionWorker(recRepo *db.RecordingRepo, evtRepo *db.EventRepo, settings *SettingsService) *RetentionWorker {
	return &RetentionWorker{
		recRepo:  recRepo,
		evtRepo:  evtRepo,
		settings: settings,
	}
}

// Start runs the background cleanup ticker until ctx is cancelled.
func (w *RetentionWorker) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = w.ExecuteCycle(ctx, false)
			}
		}
	}()
}

// ExecuteCycle purges recordings older than retention_hours (and snapshots if enabled).
func (w *RetentionWorker) ExecuteCycle(ctx context.Context, force bool) (PurgeResult, error) {
	res := PurgeResult{ExecutedAt: time.Now().UTC().Format(time.RFC3339)}

	enabledStr, _ := w.settings.Get(ctx, "auto_delete_enabled")
	if !force && enabledStr == "0" {
		res.FreedHuman = humanBytes(0)
		return res, nil
	}

	retHours := 168
	if v, err := w.settings.Get(ctx, "retention_hours"); err == nil {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			retHours = n
		}
	}
	cutoff := time.Now().UTC().Add(-time.Duration(retHours) * time.Hour)

	expired, err := w.recRepo.ListOlderThan(ctx, cutoff, 200)
	if err != nil {
		return res, err
	}
	for _, rec := range expired {
		if rmErr := os.Remove(rec.FilePath); rmErr == nil || os.IsNotExist(rmErr) {
			res.FreedBytes += rec.FileSize
		}
		if delErr := w.recRepo.DeleteByID(ctx, rec.ID); delErr == nil {
			res.PurgedRecordings++
		}
	}

	snapEnabled, _ := w.settings.Get(ctx, "auto_delete_snapshots")
	if snapEnabled != "0" {
		oldEvents, err := w.evtRepo.ListOlderThan(ctx, cutoff, 200)
		if err == nil {
			for _, ev := range oldEvents {
				if ev.SnapshotPath != "" {
					if info, statErr := os.Stat(ev.SnapshotPath); statErr == nil {
						res.FreedBytes += info.Size()
					}
					_ = os.Remove(ev.SnapshotPath)
				}
				if delErr := w.evtRepo.DeleteByID(ctx, ev.ID); delErr == nil {
					res.PurgedSnapshots++
				}
			}
		}
	}

	res.FreedHuman = humanBytes(res.FreedBytes)
	w.mu.Lock()
	w.lastRun = res
	w.mu.Unlock()

	if res.PurgedRecordings > 0 || res.PurgedSnapshots > 0 {
		log.Printf("[Retention] Purged %d recording(s), %d snapshot(s) (%s freed)",
			res.PurgedRecordings, res.PurgedSnapshots, res.FreedHuman)
	}
	return res, nil
}

// Status returns the current retention policy and last cleanup summary.
func (w *RetentionWorker) Status(ctx context.Context) RetentionStatus {
	enabledStr, _ := w.settings.Get(ctx, "auto_delete_enabled")
	snapStr, _ := w.settings.Get(ctx, "auto_delete_snapshots")
	retHours, _ := strconv.Atoi(mustGet(w.settings, ctx, "retention_hours", "168"))
	diskPct, _ := strconv.Atoi(mustGet(w.settings, ctx, "disk_threshold_percent", "85"))
	oldest := w.recRepo.OldestStartTime(ctx)

	w.mu.RLock()
	last := w.lastRun
	w.mu.RUnlock()

	return RetentionStatus{
		AutoDeleteEnabled:    enabledStr != "0",
		AutoDeleteSnapshots:  snapStr != "0",
		RetentionHours:       retHours,
		DiskThresholdPercent: diskPct,
		OldestRecording:      oldest,
		LastRun:              last,
	}
}

func mustGet(s *SettingsService, ctx context.Context, key, fallback string) string {
	v, err := s.Get(ctx, key)
	if err != nil || v == "" {
		return fallback
	}
	return v
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

