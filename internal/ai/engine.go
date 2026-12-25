/*
 * @file engine.go
 * @description Koordinator AIAnalyticsEngine v2.0: runtime ai_mode toggle (pure_nvr|ai), Stage 1 MotionFilter -> Stage 2 lazy-load ONNX -> DecodeOutput (YOLOv8n/YOLO26n FP32/INT8), hot-reload model, dan non-blocking backpressure.
 * @functions NewEngine, Start, Stop, SubmitFrame, Configure, SetModel, Status
 * @dependencies context, log, sync, sync/atomic, time, internal/ai, internal/types
 */

package ai

import (
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

// DetectionCallback receives normalized detections [0..1] after Stage 2 inference completes.
type DetectionCallback func(cameraID string, detections []types.Detection, layout types.OutputLayout, latency time.Duration)

// FrameDetectionCallback receives normalized detections along with the raw RGB24 frame for JPEG snapshot persistence.
type FrameDetectionCallback func(cameraID string, rgb []byte, width, height int, detections []types.Detection, layout types.OutputLayout, latency time.Duration)

type frameJob struct {
	cameraID string
	rgb      []byte
	width    int
	height   int
}

// EngineConfig represents live runtime tuning controlled from Web UI Settings.
type EngineConfig struct {
	Mode           string  `json:"ai_mode"`         // "pure_nvr" | "ai"
	ContinuousMode bool    `json:"ai_continuous_mode"`
	ModelPath      string  `json:"ai_model_path"`
	ConfThreshold  float32 `json:"confidence_thresh"`
	IoUThreshold   float32 `json:"iou_thresh"`
	AllowedLabels  map[string]bool
	InputSize      int
}

// EngineStatus summarizes active AI runtime state for /api/v1/system/governor & /health.
type EngineStatus struct {
	Mode           string          `json:"mode"`
	ActiveModel    string          `json:"activeModel,omitempty"`
	ModelLoaded    bool            `json:"modelLoaded"`
	FallbackReason string          `json:"fallbackReason,omitempty"`
	Governor       GovernorMetrics `json:"governor"`
}

// Engine orchestrates Stage 1 motion pre-filtering and lazy-loaded Stage 2 inference.
type Engine struct {
	motion    *MotionFilter
	governor  *LoadGovernor
	letterbox *LetterboxBuffer
	factory   RunnerFactory
	onDetect  DetectionCallback
	onFrame   FrameDetectionCallback

	mu             sync.RWMutex
	cfg            EngineConfig
	roiCache       map[string][]Point
	lastInferByCam map[string]time.Time
	fallbackReason string

	// Fair round-robin per-camera pending slots so one busy camera never starves another.
	queueMu sync.Mutex
	pending map[string]frameJob
	order   []string
	notify  chan struct{}

	runner atomic.Pointer[InferenceRunner]
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewEngine(cfg EngineConfig, factory RunnerFactory, onDetect DetectionCallback) *Engine {
	if factory == nil {
		factory = DefaultRunnerFactory
	}
	if cfg.InputSize <= 0 {
		cfg.InputSize = 640
	}
	if cfg.ConfThreshold <= 0 {
		cfg.ConfThreshold = 0.45
	}
	if cfg.IoUThreshold <= 0 {
		cfg.IoUThreshold = 0.45
	}
	if cfg.Mode != "ai" {
		cfg.Mode = "pure_nvr"
	}
	return &Engine{
		motion:         NewMotionFilter(160, 90),
		governor:       NewLoadGovernor(),
		letterbox:      NewLetterboxBuffer(cfg.InputSize, cfg.InputSize),
		factory:        factory,
		onDetect:       onDetect,
		cfg:            cfg,
		roiCache:       make(map[string][]Point),
		lastInferByCam: make(map[string]time.Time),
		pending:        make(map[string]frameJob),
		notify:         make(chan struct{}, 1),
	}
}

// Start launches the single Stage 2 worker goroutine (prevents CPU thread contention on ARM64).
func (e *Engine) Start(ctx context.Context) {
	wctx, cancel := context.WithCancel(ctx)
	e.cancel = cancel
	e.wg.Add(1)
	go e.workerLoop(wctx)

	// If started directly in "ai" mode, lazy-load model immediately (with graceful fallback).
	e.mu.RLock()
	shouldLoad := e.cfg.Mode == "ai" && e.cfg.ModelPath != ""
	modelPath := e.cfg.ModelPath
	e.mu.RUnlock()
	if shouldLoad {
		e.ReloadModel(modelPath)
	}
}

// Stop terminates the worker goroutine and releases any loaded ONNX session.
func (e *Engine) Stop() {
	if e.cancel != nil {
		e.cancel()
	}
	e.wg.Wait()
	e.unloadRunner()
}

// Configure updates runtime AI settings dynamically (hot-switch pure_nvr <-> ai without rebuild).
func (e *Engine) Configure(next EngineConfig) {
	if next.Mode != "ai" {
		next.Mode = "pure_nvr"
	}
	if next.ConfThreshold <= 0 {
		next.ConfThreshold = 0.45
	}
	if next.IoUThreshold <= 0 {
		next.IoUThreshold = 0.45
	}

	e.mu.Lock()
	prevMode := e.cfg.Mode
	prevPath := e.cfg.ModelPath
	if next.InputSize <= 0 {
		next.InputSize = e.cfg.InputSize
	}
	e.cfg = next
	e.mu.Unlock()

	if next.Mode == "pure_nvr" {
		if prevMode == "ai" {
			log.Printf("[AIEngine] Switching to pure_nvr mode — unloading inference runner (0 MB ONNX RAM)")
		}
		e.unloadRunner()
		e.setFallback("")
		return
	}

	// Entering "ai" mode or changing model path -> lazy-load / hot-reload.
	if prevMode != "ai" || prevPath != next.ModelPath || e.runner.Load() == nil {
		e.ReloadModel(next.ModelPath)
	}
}

// SetFrameDetectionCallback registers a handler receiving raw RGB24 frames alongside detections for snapshot saving.
func (e *Engine) SetFrameDetectionCallback(fn FrameDetectionCallback) {
	e.mu.Lock()
	e.onFrame = fn
	e.mu.Unlock()
}

// SetCameraROI updates the cached ROI polygon for a camera.
func (e *Engine) SetCameraROI(cameraID, rawJSON string) {
	pts := ParseROIPolygon(rawJSON)
	e.mu.Lock()
	if len(pts) >= 3 {
		e.roiCache[cameraID] = pts
	} else {
		delete(e.roiCache, cameraID)
	}
	e.mu.Unlock()
}

// ReloadModel hot-swaps the active InferenceRunner without restarting RTSP streams.
func (e *Engine) ReloadModel(modelPath string) {
	if modelPath == "" {
		e.unloadRunner()
		e.setFallback("no model path configured")
		return
	}

	next, err := e.factory(modelPath)
	if err != nil {
		log.Printf("[AIEngine] Model load failed (%s): %v — graceful fallback to pure_nvr", modelPath, err)
		e.unloadRunner()
		e.setFallback(err.Error())
		return
	}

	oldPtr := e.runner.Swap(&next)
	if oldPtr != nil && *oldPtr != nil {
		_ = (*oldPtr).Close()
	}

	// Prefer real ONNX metadata input dimensions (when runner implements InputDims), else filename hint.
	targetW, targetH := inferInputDims(modelPath)
	if dp, ok := next.(interface{ InputDims() (int, int) }); ok {
		if dw, dh := dp.InputDims(); dw > 0 && dh > 0 {
			targetW, targetH = dw, dh
		}
	}
	e.mu.Lock()
	if e.letterbox.TargetW != targetW || e.letterbox.TargetH != targetH {
		e.letterbox = NewLetterboxBuffer(targetW, targetH)
	}
	e.mu.Unlock()

	e.setFallback("")
	log.Printf("[AIEngine] Hot-loaded model: %s (%s / %s, input=%dx%d)",
		next.Profile().Name, next.Profile().Family, next.Profile().Precision, targetW, targetH)
}

func inferInputDims(modelPath string) (int, int) {
	lower := strings.ToLower(modelPath)
	switch {
	case strings.Contains(lower, "416x256"), strings.Contains(lower, "416_256"):
		return 416, 256
	case strings.Contains(lower, "320"):
		return 320, 320
	default:
		return 640, 640
	}
}

// SubmitFrame feeds a Stage 1 RGB24 frame into that camera's dedicated pending slot (round-robin fairness).
func (e *Engine) SubmitFrame(cameraID string, rgb []byte, width, height int) {
	e.mu.RLock()
	mode := e.cfg.Mode
	continuous := e.cfg.ContinuousMode
	roi := e.roiCache[cameraID]
	last := e.lastInferByCam[cameraID]
	e.mu.RUnlock()

	if mode != "ai" || e.runner.Load() == nil {
		return
	}

	// Stage 1: ultra-lightweight pixel diff + ROI mask (bypassed when Continuous AI Mode is ON).
	if !continuous {
		hasMotion, _ := e.motion.Detect(cameraID, rgb, width, height, roi)
		if !hasMotion {
			return
		}
	}

	// Respect LoadGovernor pacing PER CAMERA (one camera never blocks another camera).
	if !last.IsZero() && time.Since(last) < e.governor.SamplingInterval() {
		return
	}

	// Copy frame slice because caller reuses its pipe read buffer.
	cp := make([]byte, len(rgb))
	copy(cp, rgb)

	e.queueMu.Lock()
	if _, exists := e.pending[cameraID]; !exists {
		e.order = append(e.order, cameraID)
	}
	// Replace only this camera's stale slot so the latest frame is inferred next round.
	e.pending[cameraID] = frameJob{cameraID: cameraID, rgb: cp, width: width, height: height}
	e.queueMu.Unlock()

	select {
	case e.notify <- struct{}{}:
	default:
	}
}

// Status returns current AI mode, loaded model state, and governor metrics.
func (e *Engine) Status() EngineStatus {
	e.mu.RLock()
	mode := e.cfg.Mode
	fb := e.fallbackReason
	e.mu.RUnlock()

	var modelName string
	loaded := false
	if ptr := e.runner.Load(); ptr != nil && *ptr != nil {
		modelName = (*ptr).Profile().Name
		loaded = true
	}

	return EngineStatus{
		Mode:           mode,
		ActiveModel:    modelName,
		ModelLoaded:    loaded,
		FallbackReason: fb,
		Governor:       e.governor.Metrics(),
	}
}

// Governor returns the underlying LoadGovernor for direct telemetry queries.
func (e *Engine) Governor() *LoadGovernor {
	return e.governor
}

func (e *Engine) popNextJob() (frameJob, bool) {
	e.queueMu.Lock()
	defer e.queueMu.Unlock()
	for len(e.order) > 0 {
		camID := e.order[0]
		e.order = e.order[1:]
		if job, ok := e.pending[camID]; ok {
			delete(e.pending, camID)
			return job, true
		}
	}
	return frameJob{}, false
}

func (e *Engine) workerLoop(ctx context.Context) {
	defer e.wg.Done()
	for {
		for {
			if ctx.Err() != nil {
				return
			}
			job, ok := e.popNextJob()
			if !ok {
				break
			}
			e.runOne(job)
		}
		select {
		case <-ctx.Done():
			return
		case <-e.notify:
		}
	}
}

func (e *Engine) runOne(job frameJob) {
	ptr := e.runner.Load()
	if ptr == nil || *ptr == nil {
		return
	}
	runner := *ptr

	e.mu.RLock()
	conf := e.cfg.ConfThreshold
	iou := e.cfg.IoUThreshold
	allowed := e.cfg.AllowedLabels
	e.mu.RUnlock()

	start := time.Now()
	meta := e.letterbox.Preprocess(job.rgb, job.width, job.height)
	out, shape, err := runner.Run(e.letterbox.Data, e.letterbox.TargetW, e.letterbox.TargetH)
	dur := time.Since(start)

	e.mu.Lock()
	e.lastInferByCam[job.cameraID] = time.Now()
	e.mu.Unlock()
	e.governor.RecordInference(dur, 0)

	if err != nil {
		log.Printf("[AIEngine] Inference error [%s]: %v", job.cameraID, err)
		return
	}

	dets, layout, err := DecodeOutput(out, shape, DecodeOptions{
		ConfThreshold: conf,
		IoUThreshold:  iou,
		AllowedLabels: allowed,
		Meta:          meta,
	})
	if err != nil {
		log.Printf("[AIEngine] Decode error [%s]: %v", job.cameraID, err)
		return
	}

	if len(dets) > 0 {
		e.mu.RLock()
		frameCb := e.onFrame
		e.mu.RUnlock()
		if frameCb != nil {
			frameCb(job.cameraID, job.rgb, job.width, job.height, dets, layout, dur)
		} else if e.onDetect != nil {
			e.onDetect(job.cameraID, dets, layout, dur)
		}
	}
}

func (e *Engine) unloadRunner() {
	oldPtr := e.runner.Swap(nil)
	if oldPtr != nil && *oldPtr != nil {
		_ = (*oldPtr).Close()
	}
}

func (e *Engine) setFallback(reason string) {
	e.mu.Lock()
	e.fallbackReason = reason
	e.mu.Unlock()
}

