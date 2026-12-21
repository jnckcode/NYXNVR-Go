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
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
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

	aiCfg := loadEngineConfig(appCtx, settingsSvc, cfg)
	aiEngine := ai.NewEngine(aiCfg, nil, func(cameraID string, dets []types.Detection, layout types.OutputLayout, latency time.Duration) {
		hub.BroadcastEvent(map[string]any{
			"type":       "detections",
			"cameraId":   cameraID,
			"layout":     layout,
			"latencyMs":  float64(latency.Microseconds()) / 1000.0,
			"detections": dets,
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
		})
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
					changed["ai_model_path"] != "" ||
					changed["ai_confidence_thresh"] != "" ||
					changed["ai_iou_thresh"] != "" {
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
	modelPath, _ := s.Get(ctx, "ai_model_path")
	if modelPath == "" {
		modelPath = cfg.DefaultModelPath
	}
	conf := cfg.DefaultConfThresh
	if v, err := s.Get(ctx, "ai_confidence_thresh"); err == nil {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 && f < 1 {
			conf = float32(f)
		}
	}
	iou := cfg.DefaultIoUThresh
	if v, err := s.Get(ctx, "ai_iou_thresh"); err == nil {
		if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 && f < 1 {
			iou = float32(f)
		}
	}
	return ai.EngineConfig{
		Mode:          mode,
		ModelPath:     modelPath,
		ConfThreshold: conf,
		IoUThreshold:  iou,
		InputSize:     cfg.DefaultAIInputSize,
	}
}
