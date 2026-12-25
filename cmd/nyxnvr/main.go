/*
 * @file main.go
 * @description Bootstrap entrypoint NYX NVR Go backend (Phase 3: SQLite WAL, SettingsService, WebSocket Hub, StreamManager, RetentionWorker, AI Engine runtime toggle + LoadGovernor).
 * @functions main, loadEngineConfig
 * @dependencies context, errors, log, net/http, os, os/signal, strconv, syscall, time, internal/ai, internal/api, internal/config, internal/core, internal/db, internal/types, internal/ws
 */

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ai"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/api"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/config"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/core"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/db"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/util"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ws"
)

func main() {
	cfg := config.DefaultConfig()
	if port, shifted, err := util.FindAvailablePort(cfg.Host, cfg.Port, 20); err == nil {
		if shifted {
			log.Printf("[PortFinder] Desired port %d busy — auto-shifted to %d", cfg.Port, port)
		}
		cfg.Port = port
	}
	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("[Fatal] Failed to initialize SQLite database (%s): %v", cfg.DBPath, err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			log.Printf("[Shutdown] Database close error: %v", err)
		}
	}()

	cameraRepo := db.NewCameraRepo(database)
	recordingRepo := db.NewRecordingRepo(database)
	eventRepo := db.NewEventRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	settingsSvc := core.NewSettingsService(settingsRepo)

	hub := ws.NewHub()

	// Auto-enable AI mode on startup if any enabled camera already has ai_enabled=true.
	if cams, err := cameraRepo.List(appCtx); err == nil {
		for _, c := range cams {
			if c.Enabled && c.AIEnabled {
				_, _ = settingsSvc.Update(appCtx, map[string]string{"ai_mode": "ai"})
				break
			}
		}
	}

	aiCfg := loadEngineConfig(appCtx, settingsSvc, cfg)
	aiEngine := ai.NewEngine(aiCfg, nil, nil)

	var (
		lastSavedMu sync.Mutex
		lastSaved   = make(map[string]time.Time)
	)
	const eventCooldown = 15 * time.Second

	aiEngine.SetFrameDetectionCallback(func(cameraID string, rgb []byte, width, height int, dets []types.Detection, layout types.OutputLayout, latency time.Duration) {
		// Map to exact JSON format expected by drawDetectionOverlay() in src/public/js/app.js
		boxes := make([]map[string]any, 0, len(dets))
		best := dets[0]
		for _, d := range dets {
			if d.Confidence > best.Confidence {
				best = d
			}
			boxes = append(boxes, map[string]any{
				"x":          d.X,
				"y":          d.Y,
				"width":      d.W,
				"height":     d.H,
				"label":      d.Label,
				"confidence": d.Confidence,
				"class_id":   d.ClassID,
			})
		}

		// Persist event + JPEG snapshot at most once per cooldown window per camera to avoid spamming SQLite/disk.
		var persistedEvent map[string]any
		now := time.Now().UTC()
		lastSavedMu.Lock()
		shouldSave := now.Sub(lastSaved[cameraID]) >= eventCooldown
		if shouldSave {
			lastSaved[cameraID] = now
		}
		lastSavedMu.Unlock()

		if shouldSave {
			snapFile := fmt.Sprintf("%s_%d.jpg", cameraID, now.Unix())
			snapFull := filepath.Join(cfg.SnapshotPath, snapFile)
			if err := ai.SaveRGB24JPEG(snapFull, rgb, width, height, 80); err != nil {
				log.Printf("[Events] Snapshot save failed [%s]: %v", cameraID, err)
			} else if ev, err := eventRepo.Insert(appCtx, cameraID, best.Label, best.Confidence, snapFile); err != nil {
				log.Printf("[Events] SQLite insert failed [%s]: %v", cameraID, err)
			} else {
				persistedEvent = map[string]any{
					"id":            ev.ID,
					"camera_id":     ev.CameraID,
					"label":         ev.Label,
					"confidence":    ev.Confidence,
					"snapshot_path": ev.SnapshotPath,
					"timestamp":     ev.Timestamp.Format(time.RFC3339),
				}
			}
		}

		msg := map[string]any{
			"type":      "DETECTION_EVENT",
			"cameraId":  cameraID,
			"layout":    layout,
			"latencyMs": float64(latency.Microseconds()) / 1000.0,
			"boxes":     boxes,
		}
		if persistedEvent != nil {
			msg["event"] = persistedEvent
		}
		hub.BroadcastEvent(msg)
	})
	aiEngine.Start(appCtx)

	// Load existing camera ROI polygons into AI engine cache.
	if cams, err := cameraRepo.List(appCtx); err == nil {
		for _, c := range cams {
			aiEngine.SetCameraROI(c.ID, c.ROIConfig)
		}
	}

	// Subscribe to Settings changes for runtime hot-switch (pure_nvr <-> ai) and model hot-reload.
	settingsCh := settingsSvc.Subscribe()
	go func() {
		for {
			select {
			case <-appCtx.Done():
				return
			case changed := <-settingsCh:
				if _, ok := changed["ai_mode"]; ok ||
					changed["ai_continuous_mode"] != "" ||
					changed["ai_model_path"] != "" ||
					changed["ai_confidence_thresh"] != "" ||
					changed["ai_confidence_threshold"] != "" ||
					changed["ai_iou_thresh"] != "" ||
					changed["ai_iou_threshold"] != "" {
					aiEngine.Configure(loadEngineConfig(appCtx, settingsSvc, cfg))
				}
			}
		}
	}()

	streamMgr := core.NewStreamManager(cfg, cameraRepo, recordingRepo, settingsSvc, hub)
	streamMgr.SetMotionHandler(aiEngine.SubmitFrame)
	retention := core.NewRetentionWorker(recordingRepo, eventRepo, settingsSvc)

	if err := streamMgr.StartAllEnabled(appCtx); err != nil {
		log.Printf("[Warn] Failed to start enabled camera streams: %v", err)
	}
	retention.Start(appCtx, 5*time.Minute)

	srv := api.NewServer(api.Deps{
		Config:     cfg,
		Cameras:    cameraRepo,
		Recordings: recordingRepo,
		Events:     eventRepo,
		Settings:   settingsSvc,
		Streams:    streamMgr,
		Retention:  retention,
		Hub:        hub,
		AI:         aiEngine,
	})

	aiStatus := aiEngine.Status()
	log.Printf("====================================================")
	log.Printf("  %s v%s INITIALIZING", cfg.AppName, cfg.AppVersion)
	log.Printf("  Listen    : http://%s", srv.Addr)
	log.Printf("  DB Path   : %s (WAL mode)", cfg.DBPath)
	log.Printf("  AI Mode   : %s (modelLoaded=%v)", aiStatus.Mode, aiStatus.ModelLoaded)
	log.Printf("  Models Dir: %s", cfg.ModelsDir)
	log.Printf("  Static UI : %s", cfg.StaticDir)
	log.Printf("====================================================")

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("[Shutdown] Received signal %s, closing gracefully...", sig)
	case err := <-errCh:
		log.Fatalf("[Fatal] HTTP server failed: %v", err)
	}

	appCancel()
	streamMgr.StopAll()
	aiEngine.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[Shutdown] Forced close error: %v", err)
	}
	log.Printf("[Shutdown] Complete.")
}

func loadEngineConfig(ctx context.Context, s *core.SettingsService, cfg config.Config) ai.EngineConfig {
	mode, _ := s.Get(ctx, "ai_mode")
	requestedPath, _ := s.Get(ctx, "ai_model_path")
	if requestedPath == "" {
		requestedPath = cfg.DefaultModelPath
	}

	// Auto-resolve missing/typo model paths against the actual models/ directory and self-heal SQLite.
	modelPath, fallbackUsed, _ := ai.ResolveModelPath(cfg.ModelsDir, requestedPath)
	if fallbackUsed && modelPath != "" && modelPath != requestedPath {
		log.Printf("[Models] Configured model %q not found — auto-selected %q from %s", requestedPath, modelPath, cfg.ModelsDir)
		_, _ = s.Update(ctx, map[string]string{"ai_model_path": modelPath})
	}
	conf := cfg.DefaultConfThresh
	for _, key := range []string{"ai_confidence_threshold", "ai_confidence_thresh"} {
		if v, err := s.Get(ctx, key); err == nil && v != "" {
			if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 && f < 1 {
				conf = float32(f)
				break
			}
		}
	}
	iou := cfg.DefaultIoUThresh
	for _, key := range []string{"ai_iou_threshold", "ai_iou_thresh"} {
		if v, err := s.Get(ctx, key); err == nil && v != "" {
			if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 && f < 1 {
				iou = float32(f)
				break
			}
		}
	}
	continuous := false
	if v, err := s.Get(ctx, "ai_continuous_mode"); err == nil && (v == "1" || v == "true") {
		continuous = true
	}
	return ai.EngineConfig{
		Mode:           mode,
		ContinuousMode: continuous,
		ModelPath:      modelPath,
		ConfThreshold:  conf,
		IoUThreshold:   iou,
		InputSize:      cfg.DefaultAIInputSize,
	}
}
