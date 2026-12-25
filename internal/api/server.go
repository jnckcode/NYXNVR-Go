/*
 * @file server.go
 * @description HTTP server Go stdlib (Go 1.22+ ServeMux) dengan paritas REST API Phase 1 (cameras, settings, recordings, events, models, health, SPA fallback).
 * @functions NewServer, Deps
 * @dependencies encoding/json, errors, fmt, net/http, os, path/filepath, runtime, strconv, strings, internal/ai, internal/config, internal/core, internal/db
 */

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ai"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/config"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/core"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/db"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/util"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ws"
)

// Deps bundles repositories and services required by Phase 1-3 HTTP/WebSocket handlers.
type Deps struct {
	Config     config.Config
	Cameras    *db.CameraRepo
	Recordings *db.RecordingRepo
	Events     *db.EventRepo
	Settings   *core.SettingsService
	Streams    *core.StreamManager
	Retention  *core.RetentionWorker
	Hub        *ws.Hub
	AI         *ai.Engine
}

// NewServer constructs the HTTP server with full Phase 1 REST parity and shared SPA serving.
func NewServer(d Deps) *http.Server {
	mux := http.NewServeMux()
	cfg := d.Config

	// --- System & Health ---
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		aiMode := "pure_nvr"
		if d.Settings != nil {
			if v, err := d.Settings.Get(r.Context(), "ai_mode"); err == nil && v != "" {
				aiMode = v
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":         "ok",
			"app":            cfg.AppName,
			"version":        cfg.AppVersion,
			"go_version":     runtime.Version(),
			"arch":           runtime.GOARCH,
			"os":             runtime.GOOS,
			"ai_mode":        aiMode,
			"alloc_mb":       float64(m.Alloc) / (1024 * 1024),
			"goroutines":     runtime.NumGoroutine(),
			"db_path":        cfg.DBPath,
			"models_dir":     cfg.ModelsDir,
			"recording_path": cfg.RecordingPath,
		})
	})

	mux.HandleFunc("GET /api/v1/system/metrics", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"metrics": util.CollectMetrics(),
		})
	})

	mux.HandleFunc("GET /api/v1/system/governor", func(w http.ResponseWriter, r *http.Request) {
		if d.AI == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"success":  true,
				"status":   map[string]any{"mode": "pure_nvr", "modelLoaded": false},
				"governor": map[string]any{"tier": "PERFORMANCE", "tierBadge": "PURE NVR", "avgLatencyMs": 0, "samplingFps": 0},
			})
			return
		}
		st := d.AI.Status()
		badge := string(st.Governor.Tier)
		if st.Mode == "pure_nvr" {
			badge = "PURE NVR"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"status":  st,
			"governor": map[string]any{
				"tier":         st.Governor.Tier,
				"tierName":     st.Governor.TierName,
				"tierBadge":    badge,
				"avgLatencyMs": st.Governor.AvgLatencyMs,
				"samplingFps":  st.Governor.SamplingFPS,
				"temperatureC": st.Governor.TemperatureC,
			},
		})
	})

	// --- Models Inventory (supports both /api/v1/models and /api/v1/system/models) ---
	handleListModels := func(w http.ResponseWriter, r *http.Request) {
		requestedPath := cfg.DefaultModelPath
		if d.Settings != nil {
			if v, err := d.Settings.Get(r.Context(), "ai_model_path"); err == nil && v != "" {
				requestedPath = v
			}
		}

		// Rescan models/ fresh on every request and auto-recover from missing/typo paths.
		activePath, fallbackUsed, models := ai.ResolveModelPath(cfg.ModelsDir, requestedPath)
		if fallbackUsed && activePath != "" && d.Settings != nil {
			_, _ = d.Settings.Update(r.Context(), map[string]string{
				"ai_model_path": activePath,
			})
		}

		absActive, _ := filepath.Abs(activePath)
		enriched := make([]map[string]any, 0, len(models))
		for _, m := range models {
			absPath, _ := filepath.Abs(m.Path)
			isActive := absPath == absActive || filepath.Clean(m.Path) == filepath.Clean(activePath) || filepath.Base(m.Path) == filepath.Base(activePath)
			sizeMB := float64(m.SizeBytes) / (1024 * 1024)
			precLabel := strings.ToUpper(string(m.Precision))
			enriched = append(enriched, map[string]any{
				"name":        m.Name,
				"fileName":    m.Name,
				"displayName": fmt.Sprintf("%s (%.2f MB)", m.Name, sizeMB),
				"path":        m.Path,
				"filePath":    m.Path,
				"size_bytes":  m.SizeBytes,
				"sizeBytes":   m.SizeBytes,
				"sizeMB":      fmt.Sprintf("%.2f", sizeMB),
				"family":      m.Family,
				"precision":   precLabel,
				"layout":      m.Layout,
				"isActive":    isActive,
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"success":         true,
			"models_dir":      cfg.ModelsDir,
			"activeModelPath": activePath,
			"fallbackUsed":    fallbackUsed,
			"previousPath":    requestedPath,
			"supported":       []string{"yolov8n (FP32/INT8)", "yolo26n (FP32/INT8)"},
			"models":          enriched,
		})
	}
	mux.HandleFunc("GET /api/v1/system/models", handleListModels)
	mux.HandleFunc("GET /api/v1/models", handleListModels)

	mux.HandleFunc("POST /api/v1/models/select", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ModelPath string `json:"modelPath"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.ModelPath) == "" {
			writeError(w, http.StatusBadRequest, "modelPath is required")
			return
		}
		selectedPath := strings.TrimSpace(body.ModelPath)
		if st, err := os.Stat(selectedPath); err != nil || st.IsDir() {
			// Check bare filename inside modelsDir before rejecting
			candidate := filepath.Join(cfg.ModelsDir, filepath.Base(selectedPath))
			if st2, err2 := os.Stat(candidate); err2 == nil && !st2.IsDir() {
				selectedPath = candidate
			} else {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("model file not found: %s", selectedPath))
				return
			}
		}
		updated, err := d.Settings.Update(r.Context(), map[string]string{
			"ai_model_path": selectedPath,
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		activePath := updated["ai_model_path"]
		if activePath == "" {
			activePath = selectedPath
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":         true,
			"message":         "AI model path updated",
			"activeModelPath": activePath,
			"settings":        updated,
		})
	})

	mux.HandleFunc("POST /api/v1/models/upload", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "failed to parse multipart upload")
			return
		}
		file, header, err := r.FormFile("model")
		if err != nil {
			writeError(w, http.StatusBadRequest, "form field 'model' is required")
			return
		}
		defer file.Close()

		name := filepath.Base(header.Filename)
		if !strings.HasSuffix(strings.ToLower(name), ".onnx") {
			writeError(w, http.StatusBadRequest, "only .onnx model files are allowed")
			return
		}
		if err := os.MkdirAll(cfg.ModelsDir, 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		dstPath := filepath.Join(cfg.ModelsDir, name)
		dst, err := os.Create(dstPath)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		written, copyErr := io.Copy(dst, file)
		_ = dst.Close()
		if copyErr != nil {
			_ = os.Remove(dstPath)
			writeError(w, http.StatusInternalServerError, copyErr.Error())
			return
		}

		// Persist & trigger hot-reload via SettingsService subscriber.
		updated, err := d.Settings.Update(r.Context(), map[string]string{
			"ai_model_path": dstPath,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		profile := ai.InferModelProfile(dstPath, written)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":         true,
			"message":         "Model uploaded and hot-reloaded",
			"activeModelPath": dstPath,
			"model":           profile,
			"settings":        updated,
		})
	})

	// --- Camera Auto-Discovery (ONVIF WS-Discovery UDP 3702 + LAN-only RTSP 554/8554) ---
	handleDiscover := func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
		if ms <= 0 && r.Method == http.MethodPost {
			var body struct {
				Timeout int `json:"timeout"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			ms = body.Timeout
		}
		if ms <= 0 || ms > 15000 {
			ms = 5000
		}
		result := core.DiscoverWithMeta(r.Context(), time.Duration(ms)*time.Millisecond)
		writeJSON(w, http.StatusOK, map[string]any{
			"success":        true,
			"scanDurationMs": result.ScanDurationMs,
			"devicesFound":   result.DevicesFound,
			"cameras":        result.Cameras,
		})
	}
	mux.HandleFunc("GET /api/v1/cameras/discover", handleDiscover)
	mux.HandleFunc("POST /api/v1/cameras/discover", handleDiscover)

	// --- Cameras CRUD ---
	mux.HandleFunc("GET /api/v1/cameras", func(w http.ResponseWriter, r *http.Request) {
		cams, err := d.Cameras.List(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		enriched := make([]map[string]any, 0, len(cams))
		for _, cam := range cams {
			st := "stopped"
			if d.Streams != nil {
				st = d.Streams.StatusOf(cam.ID)
			}
			enriched = append(enriched, map[string]any{
				"id":          cam.ID,
				"name":        cam.Name,
				"rtsp_url":    cam.RTSPURL,
				"enabled":     cam.Enabled,
				"ai_enabled":  cam.AIEnabled,
				"roi_config":  cam.ROIConfig,
				"created_at":  cam.CreatedAt,
				"streamState": st,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"count":   len(enriched),
			"cameras": enriched,
		})
	})

	mux.HandleFunc("GET /api/v1/cameras/{id}", func(w http.ResponseWriter, r *http.Request) {
		cam, err := d.Cameras.GetByID(r.Context(), r.PathValue("id"))
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		st := "stopped"
		if d.Streams != nil {
			st = d.Streams.StatusOf(cam.ID)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"camera": map[string]any{
				"id":          cam.ID,
				"name":        cam.Name,
				"rtsp_url":    cam.RTSPURL,
				"enabled":     cam.Enabled,
				"ai_enabled":  cam.AIEnabled,
				"roi_config":  cam.ROIConfig,
				"created_at":  cam.CreatedAt,
				"streamState": st,
			},
		})
	})

	mux.HandleFunc("POST /api/v1/cameras", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name      string `json:"name"`
			RTSPURL   string `json:"rtsp_url"`
			Enabled   *bool  `json:"enabled"`
			AIEnabled *bool  `json:"ai_enabled"`
			ROIConfig string `json:"roi_config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		rtspURL := strings.TrimSpace(body.RTSPURL)
		if strings.TrimSpace(body.Name) == "" || rtspURL == "" {
			writeError(w, http.StatusBadRequest, "Camera name and RTSP URL are required")
			return
		}
		if err := validateStreamURL(rtspURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		aiEnabled := false
		if body.AIEnabled != nil {
			aiEnabled = *body.AIEnabled
		}
		cam, err := d.Cameras.Create(r.Context(), strings.TrimSpace(body.Name), rtspURL, enabled, aiEnabled, body.ROIConfig)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Settings != nil && cam.Enabled && cam.AIEnabled {
			_, _ = d.Settings.Update(r.Context(), map[string]string{"ai_mode": "ai"})
		}
		if d.Streams != nil && cam.Enabled {
			d.Streams.StartCamera(*cam)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"success": true, "camera": cam})
	})

	mux.HandleFunc("PUT /api/v1/cameras/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in db.CameraInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if in.RTSPURL != nil && strings.TrimSpace(*in.RTSPURL) != "" {
			cleaned := strings.TrimSpace(*in.RTSPURL)
			if err := validateStreamURL(cleaned); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			in.RTSPURL = &cleaned
		}
		cam, err := d.Cameras.Update(r.Context(), r.PathValue("id"), in)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Streams != nil {
			if cam.Enabled {
				d.Streams.RestartCamera(*cam)
			} else {
				d.Streams.StopCamera(cam.ID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "camera": cam})
	})

	mux.HandleFunc("PATCH /api/v1/cameras/{id}/toggle", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		cam, err := d.Cameras.ToggleEnabled(r.Context(), r.PathValue("id"), body.Enabled)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Streams != nil {
			if cam.Enabled {
				d.Streams.StartCamera(*cam)
			} else {
				d.Streams.StopCamera(cam.ID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "camera": cam})
	})

	mux.HandleFunc("PATCH /api/v1/cameras/{id}/toggle-ai", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AIEnabled bool `json:"ai_enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		cam, err := d.Cameras.ToggleAI(r.Context(), r.PathValue("id"), body.AIEnabled)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Settings != nil && cam.AIEnabled {
			// Auto-activate AI mode whenever user enables AI on a camera so zero hidden toggle blocks detection.
			_, _ = d.Settings.Update(r.Context(), map[string]string{"ai_mode": "ai"})
		}
		if d.Streams != nil {
			d.Streams.UpdateCameraConfig(*cam)
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "camera": cam})
	})

	mux.HandleFunc("PUT /api/v1/cameras/{id}/roi", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ROIConfig json.RawMessage `json:"roi_config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		roiStr := strings.TrimSpace(string(body.ROIConfig))
		if roiStr == "null" {
			roiStr = ""
		}
		cam, err := d.Cameras.UpdateROI(r.Context(), r.PathValue("id"), roiStr)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Streams != nil {
			d.Streams.UpdateCameraConfig(*cam)
		}
		if d.AI != nil {
			d.AI.SetCameraROI(cam.ID, cam.ROIConfig)
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "camera": cam})
	})

	mux.HandleFunc("DELETE /api/v1/cameras/{id}", func(w http.ResponseWriter, r *http.Request) {
		camID := r.PathValue("id")
		err := d.Cameras.Delete(r.Context(), camID)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Camera not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if d.Streams != nil {
			d.Streams.StopCamera(camID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Camera deleted"})
	})

	// --- Settings ---
	mux.HandleFunc("GET /api/v1/settings", func(w http.ResponseWriter, r *http.Request) {
		settings, err := d.Settings.GetAll(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":  true,
			"settings": settings,
		})
	})

	mux.HandleFunc("PUT /api/v1/settings", func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		updates := make(map[string]string, len(raw))
		for k, v := range raw {
			if v == nil {
				continue
			}
			updates[k] = fmt.Sprint(v)
		}
		updated, err := d.Settings.Update(r.Context(), updates)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":  true,
			"message":  "Settings updated successfully",
			"settings": updated,
		})
	})

	// --- Recordings & Events ---
	mux.HandleFunc("GET /api/v1/recordings", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		recs, err := d.Recordings.List(r.Context(), db.RecordingFilter{
			CameraID:  q.Get("cameraId"),
			StartDate: q.Get("startDate"),
			EndDate:   q.Get("endDate"),
			Limit:     limit,
			Offset:    offset,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":    true,
			"count":      len(recs),
			"total":      len(recs),
			"recordings": recs,
		})
	})

	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		minConf, _ := strconv.ParseFloat(q.Get("minConfidence"), 64)
		evts, err := d.Events.List(r.Context(), db.EventFilter{
			CameraID:      q.Get("cameraId"),
			Label:         q.Get("label"),
			MinConfidence: minConf,
			StartDate:     q.Get("startDate"),
			EndDate:       q.Get("endDate"),
			Limit:         limit,
			Offset:        offset,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"count":   len(evts),
			"total":   len(evts),
			"events":  evts,
		})
	})

	// Support both UI path (/api/v1/recordings/file/{id}) and API path (/api/v1/recordings/{id}/stream)
	// via a single ServeMux pattern to avoid Go 1.22+ conflict on "/api/v1/recordings/file/stream".
	mux.HandleFunc("GET /api/v1/recordings/{a}/{b}", func(w http.ResponseWriter, r *http.Request) {
		a, b := r.PathValue("a"), r.PathValue("b")
		var id string
		switch {
		case a == "file":
			id = b
		case b == "stream":
			id = a
		default:
			writeError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		rec, err := d.Recordings.GetByID(r.Context(), id)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Recording not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, err := os.Stat(rec.FilePath); err != nil {
			writeError(w, http.StatusNotFound, "Recording file missing on disk")
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeFile(w, r, rec.FilePath)
	})

	mux.HandleFunc("DELETE /api/v1/recordings/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		rec, err := d.Recordings.GetByID(r.Context(), id)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Recording not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = os.Remove(rec.FilePath)
		if err := d.Recordings.DeleteByID(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Recording deleted"})
	})

	mux.HandleFunc("GET /api/v1/snapshots/{filename}", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.PathValue("filename"))
		if name == "" || name == "." || name == ".." {
			writeError(w, http.StatusBadRequest, "invalid snapshot filename")
			return
		}
		fullPath := filepath.Join(cfg.SnapshotPath, name)
		if _, err := os.Stat(fullPath); err != nil {
			writeError(w, http.StatusNotFound, "Snapshot file missing on disk")
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, fullPath)
	})

	mux.HandleFunc("GET /api/v1/events/{id}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		ev, err := d.Events.GetByID(r.Context(), r.PathValue("id"))
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Event not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		fullPath := ev.SnapshotPath
		if !filepath.IsAbs(fullPath) {
			fullPath = filepath.Join(cfg.SnapshotPath, filepath.Base(fullPath))
		}
		if _, err := os.Stat(fullPath); err != nil {
			writeError(w, http.StatusNotFound, "Snapshot file missing on disk")
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		http.ServeFile(w, r, fullPath)
	})

	// --- Storage Retention & WebSockets ---
	if d.Retention != nil {
		mux.HandleFunc("GET /api/v1/storage/retention-status", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"status":  d.Retention.Status(r.Context()),
			})
		})
		mux.HandleFunc("POST /api/v1/storage/purge", func(w http.ResponseWriter, r *http.Request) {
			res, err := d.Retention.ExecuteCycle(r.Context(), true)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"message": fmt.Sprintf("Auto-purge complete: %d recording(s) and %d snapshot(s) purged (%s freed).",
					res.PurgedRecordings, res.PurgedSnapshots, res.FreedHuman),
				"result": res,
			})
		})
	}

	if d.Hub != nil {
		mux.HandleFunc("GET /ws/live/{cameraId}", d.Hub.HandleLive)
		mux.HandleFunc("GET /ws/events", d.Hub.HandleEvents)
	}

	// --- Shared Frontend UI (src/public/) ---
	if info, err := os.Stat(cfg.StaticDir); err == nil && info.IsDir() {
		absStatic, _ := filepath.Abs(cfg.StaticDir)
		fs := http.FileServer(http.Dir(absStatic))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			rel := strings.TrimPrefix(filepath.Clean("/"+r.URL.Path), string(os.PathSeparator))
			reqPath := filepath.Join(absStatic, rel)
			absReq, _ := filepath.Abs(reqPath)
			if strings.HasPrefix(absReq, absStatic+string(os.PathSeparator)) {
				if st, err := os.Stat(absReq); err == nil && !st.IsDir() {
					fs.ServeHTTP(w, r)
					return
				}
			}
			http.ServeFile(w, r, filepath.Join(absStatic, "index.html"))
		})
	}

	return &http.Server{
		Addr:    fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Handler: securityMiddleware(mux),
	}
}

func securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")

		// Cap non-multipart JSON/form request bodies at 1 MiB to prevent memory exhaustion.
		if r.Body != nil && !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		next.ServeHTTP(w, r)
	})
}

func validateStreamURL(raw string) error {
	if strings.HasPrefix(raw, "-") {
		return errors.New("invalid stream URL: must not start with '-'")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("invalid stream URL format")
	}
	switch strings.ToLower(u.Scheme) {
	case "rtsp", "rtsps", "http", "https":
		return nil
	default:
		return fmt.Errorf("unsupported stream URL scheme %q (allowed: rtsp, rtsps, http, https)", u.Scheme)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"success": false,
		"error":   msg,
	})
}
