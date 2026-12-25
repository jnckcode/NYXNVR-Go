/*
 * @file stream.go
 * @description StreamManager Single Ingestion Multi-Consumer via FFmpeg child process: passthrough MP4 segmenter, fMP4 WebSocket pipe, conditional motion pipe, exponential backoff reconnect, dan zero-sweep segment indexing.
 * @functions NewStreamManager, StartAllEnabled, StartCamera, StopCamera, RestartCamera, UpdateCameraConfig, StatusOf, StopAll, BackoffDuration
 * @dependencies bufio, context, fmt, io, log, os, os/exec, path/filepath, regexp, strings, sync, time, internal/config, internal/core, internal/db, internal/types, internal/ws
 */

package core

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/config"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/db"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ws"
)

var openingSegmentRe = regexp.MustCompile(`Opening '([^']+\.mp4)' for writing`)

// StreamStatus describes the live state of a camera ingestion goroutine.
type StreamStatus string

const (
	StatusStopped      StreamStatus = "stopped"
	StatusConnecting   StreamStatus = "connecting"
	StatusStreaming    StreamStatus = "streaming"
	StatusReconnecting StreamStatus = "reconnecting"
)

// MotionFrameHandler receives raw RGB24 Stage 1 frames when ai_mode == "ai" and camera.AIEnabled == true.
type MotionFrameHandler func(cameraID string, rgb []byte, width, height int)

type managedStream struct {
	mu          sync.RWMutex
	camera      types.Camera
	status      StreamStatus
	attempts    int
	lastFrame   time.Time
	prevSegment string
	prevStart   time.Time
	cancel      context.CancelFunc
}

// StreamManager manages one FFmpeg ingestion process per enabled camera.
type StreamManager struct {
	cfg       config.Config
	camRepo   *db.CameraRepo
	recRepo   *db.RecordingRepo
	settings  *SettingsService
	hub       *ws.Hub
	onMotion  MotionFrameHandler
	mu        sync.Mutex
	streams   map[string]*managedStream
	rootCtx   context.Context
	rootStop  context.CancelFunc
}

func NewStreamManager(cfg config.Config, camRepo *db.CameraRepo, recRepo *db.RecordingRepo, settings *SettingsService, hub *ws.Hub) *StreamManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &StreamManager{
		cfg:      cfg,
		camRepo:  camRepo,
		recRepo:  recRepo,
		settings: settings,
		hub:      hub,
		streams:  make(map[string]*managedStream),
		rootCtx:  ctx,
		rootStop: cancel,
	}
}

// SetMotionHandler attaches the optional Stage 1 motion/AI consumer (Phase 3).
func (m *StreamManager) SetMotionHandler(fn MotionFrameHandler) {
	m.mu.Lock()
	m.onMotion = fn
	m.mu.Unlock()
}

// StartAllEnabled launches FFmpeg ingestion for every enabled camera in SQLite.
func (m *StreamManager) StartAllEnabled(ctx context.Context) error {
	cams, err := m.camRepo.List(ctx)
	if err != nil {
		return err
	}
	for _, cam := range cams {
		if cam.Enabled {
			m.StartCamera(cam)
		}
	}
	return nil
}

// StartCamera starts ingestion for a single camera if not already running.
func (m *StreamManager) StartCamera(cam types.Camera) {
	m.mu.Lock()
	if _, exists := m.streams[cam.ID]; exists {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.rootCtx)
	ms := &managedStream{
		camera: cam,
		status: StatusConnecting,
		cancel: cancel,
	}
	m.streams[cam.ID] = ms
	m.mu.Unlock()

	go m.runLoop(ctx, ms)
}

// StopCamera stops and removes a camera's FFmpeg ingestion goroutine.
func (m *StreamManager) StopCamera(cameraID string) {
	m.mu.Lock()
	ms, ok := m.streams[cameraID]
	if ok {
		delete(m.streams, cameraID)
	}
	m.mu.Unlock()
	if ok {
		ms.cancel()
		m.hub.ResetCameraInit(cameraID)
	}
}

// RestartCamera cleanly restarts a camera's FFmpeg process with fresh configuration.
func (m *StreamManager) RestartCamera(cam types.Camera) {
	m.StopCamera(cam.ID)
	if cam.Enabled {
		m.StartCamera(cam)
	}
}

// UpdateCameraConfig updates in-memory camera flags (e.g., AI toggle/ROI) without stale closure issues.
func (m *StreamManager) UpdateCameraConfig(cam types.Camera) {
	m.mu.Lock()
	ms, ok := m.streams[cam.ID]
	m.mu.Unlock()
	if !ok {
		return
	}
	ms.mu.Lock()
	prevAI := ms.camera.AIEnabled
	ms.camera = cam
	ms.mu.Unlock()

	// If AI toggle changed, restart FFmpeg so conditional pipe:3 is added or removed.
	if prevAI != cam.AIEnabled && cam.Enabled {
		m.RestartCamera(cam)
	}
}

// StatusOf returns the current stream status string for API responses.
func (m *StreamManager) StatusOf(cameraID string) string {
	m.mu.Lock()
	ms, ok := m.streams[cameraID]
	m.mu.Unlock()
	if !ok {
		return string(StatusStopped)
	}
	ms.mu.RLock()
	st := ms.status
	ms.mu.RUnlock()
	return string(st)
}

// StopAll cancels all active ingestion goroutines cleanly on shutdown.
func (m *StreamManager) StopAll() {
	m.rootStop()
	m.mu.Lock()
	m.streams = make(map[string]*managedStream)
	m.mu.Unlock()
}

// BackoffDuration computes exponential reconnect delay: 3s, 6s, 11s, 20s, 35s, capped at 60s.
func BackoffDuration(attempt int) time.Duration {
	steps := []int{3, 6, 11, 20, 35, 60}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(steps) {
		return 60 * time.Second
	}
	return time.Duration(steps[attempt]) * time.Second
}

func (m *StreamManager) runLoop(ctx context.Context, ms *managedStream) {
	for {
		if ctx.Err() != nil {
			return
		}

		ms.mu.Lock()
		cam := ms.camera
		ms.status = StatusConnecting
		ms.mu.Unlock()

		m.hub.ResetCameraInit(cam.ID)
		err := m.runFFmpegOnce(ctx, ms, cam)
		if ctx.Err() != nil {
			return
		}

		ms.mu.Lock()
		delay := BackoffDuration(ms.attempts)
		ms.attempts++
		ms.status = StatusReconnecting
		ms.mu.Unlock()

		log.Printf("[StreamManager] Camera [%s] ended (%v). Reconnecting in %s...", cam.Name, err, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (m *StreamManager) runFFmpegOnce(ctx context.Context, ms *managedStream, cam types.Camera) error {
	recRoot := m.cfg.RecordingPath
	if v, err := m.settings.Get(ctx, "recording_path"); err == nil && v != "" {
		recRoot = v
	}
	recDir := filepath.Join(recRoot, cam.ID)
	if err := os.MkdirAll(recDir, 0o755); err != nil {
		return fmt.Errorf("mkdir recording dir: %w", err)
	}

	aiMode := "pure_nvr"
	if v, err := m.settings.Get(ctx, "ai_mode"); err == nil && v != "" {
		aiMode = v
	}
	enableMotionPipe := aiMode == "ai" && cam.AIEnabled

	segPattern := filepath.ToSlash(filepath.Join(recDir, "%Y-%m-%d_%H-%M-%S.mp4"))

	// On Unix/Linux use zero-overhead fd 3 (pipe:3). On Windows (no ExtraFiles fd 3), use a local TCP loopback stream.
	var (
		motionPipeR  io.ReadCloser
		motionTarget string
		tcpListener  net.Listener
	)
	if enableMotionPipe {
		if runtime.GOOS == "windows" {
			ln, lnErr := net.Listen("tcp", "127.0.0.1:0")
			if lnErr == nil {
				tcpListener = ln
				motionTarget = "tcp://" + ln.Addr().String()
				defer func() { _ = ln.Close() }()
			} else {
				log.Printf("[StreamManager] Failed to open loopback motion pipe [%s]: %v", cam.Name, lnErr)
				enableMotionPipe = false
			}
		} else {
			motionTarget = "pipe:3"
		}
	}

	args := buildFFmpegArgs(cam.RTSPURL, segPattern, m.cfg.SegmentDurationSec, enableMotionPipe, motionTarget, m.cfg.Stage1Width, m.cfg.Stage1Height)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if enableMotionPipe && runtime.GOOS != "windows" && motionTarget == "pipe:3" {
		if pr, pw, pipeErr := os.Pipe(); pipeErr == nil {
			motionPipeR = pr
			cmd.ExtraFiles = []*os.File{pw}
			defer func() { _ = pw.Close() }()
		}
	}

	if err := cmd.Start(); err != nil {
		if motionPipeR != nil {
			_ = motionPipeR.Close()
		}
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	// Read stderr for zero-sweep segment indexing.
	go m.readStderr(ctx, ms, cam.ID, stderr)

	// Optional motion pipe consumer (Unix pipe:3 or Windows 127.0.0.1 loopback TCP).
	if tcpListener != nil {
		go func() {
			conn, accErr := tcpListener.Accept()
			if accErr != nil {
				return
			}
			m.readMotionPipe(ctx, cam.ID, conn)
		}()
	} else if motionPipeR != nil {
		go m.readMotionPipe(ctx, cam.ID, motionPipeR)
	}

	// Read stdout (fMP4 chunks) and broadcast via WebSocket Hub.
	buf := make([]byte, 32*1024)
	for {
		n, readErr := stdout.Read(buf)
		if n > 0 {
			ms.mu.Lock()
			if ms.status != StatusStreaming {
				ms.status = StatusStreaming
				ms.attempts = 0
				log.Printf("[StreamManager] Camera [%s] streaming (AI pipe: %v)", cam.Name, enableMotionPipe)
			}
			ms.lastFrame = time.Now()
			ms.mu.Unlock()

			m.hub.BroadcastVideo(cam.ID, buf[:n])
		}
		if readErr != nil {
			if readErr != io.EOF {
				log.Printf("[StreamManager] stdout read [%s]: %v", cam.Name, readErr)
			}
			break
		}
	}

	waitErr := cmd.Wait()
	// Flush final segment record if any.
	m.flushPreviousSegment(ctx, ms, cam.ID)
	return waitErr
}

func (m *StreamManager) readStderr(ctx context.Context, ms *managedStream, cameraID string, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if matches := openingSegmentRe.FindStringSubmatch(line); len(matches) == 2 {
			newPath := filepath.Clean(matches[1])
			m.flushPreviousSegment(ctx, ms, cameraID)
			now := time.Now().UTC()
			estEnd := now.Add(time.Duration(m.cfg.SegmentDurationSec) * time.Second)
			ms.mu.Lock()
			ms.prevSegment = newPath
			ms.prevStart = now
			ms.mu.Unlock()
			// Index segment immediately on open so fresh AI snapshots can jump to playback right away.
			_, _ = m.recRepo.InsertIgnore(ctx, cameraID, newPath, 0, now, estEnd)
		}
	}
}

func (m *StreamManager) flushPreviousSegment(ctx context.Context, ms *managedStream, cameraID string) {
	ms.mu.Lock()
	path := ms.prevSegment
	start := ms.prevStart
	ms.prevSegment = ""
	ms.mu.Unlock()

	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return
	}
	_ = m.recRepo.UpdateByPath(ctx, path, info.Size(), time.Now().UTC())
	_, _ = m.recRepo.InsertIgnore(ctx, cameraID, path, info.Size(), start, time.Now().UTC())
}

func (m *StreamManager) readMotionPipe(ctx context.Context, cameraID string, r io.ReadCloser) {
	defer func() { _ = r.Close() }()
	frameSize := m.cfg.Stage1Width * m.cfg.Stage1Height * 3
	frame := make([]byte, frameSize)
	for {
		if ctx.Err() != nil {
			return
		}
		if _, err := io.ReadFull(r, frame); err != nil {
			return
		}
		m.mu.Lock()
		handler := m.onMotion
		m.mu.Unlock()
		if handler != nil {
			handler(cameraID, frame, m.cfg.Stage1Width, m.cfg.Stage1Height)
		}
	}
}

func buildFFmpegArgs(rtspURL, segPattern string, segDuration int, enableMotion bool, motionTarget string, w, h int) []string {
	if motionTarget == "" {
		motionTarget = "pipe:3"
	}
	args := []string{"-hide_banner", "-loglevel", "info"}
	if strings.HasPrefix(rtspURL, "rtsp://") || strings.HasPrefix(rtspURL, "rtsps://") {
		args = append(args,
			"-rtsp_transport", "tcp",
			"-timeout", "5000000",
			"-analyzeduration", "2000000",
			"-probesize", "2000000",
		)
	}
	args = append(args,
		"-i", rtspURL,
		// Output 1: Continuous fMP4 segmenter (-c:v copy, immediately playable even while recording)
		"-map", "0:v:0",
		"-c:v", "copy",
		"-an",
		"-f", "segment",
		"-segment_time", fmt.Sprintf("%d", segDuration),
		"-segment_format", "mp4",
		"-segment_format_options", "movflags=+frag_keyframe+empty_moov+default_base_moof",
		"-reset_timestamps", "1",
		"-strftime", "1",
		segPattern,
		// Output 2: Fragmented MP4 to stdout for MSE WebSocket live stream
		"-map", "0:v:0",
		"-c:v", "copy",
		"-an",
		"-f", "mp4",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof+omit_tfhd_offset",
		"-frag_duration", "250000",
		"-flush_packets", "1",
		"pipe:1",
	)
	// Output 3: Conditional Stage 1 RGB pipe (ONLY active when ai_mode == "ai" && camera.AIEnabled)
	if enableMotion {
		args = append(args,
			"-map", "0:v:0",
			"-an",
			"-threads", "1",
			"-filter_threads", "1",
			"-vf", fmt.Sprintf("fps=2,scale=%d:%d", w, h),
			"-f", "rawvideo",
			"-pix_fmt", "rgb24",
			motionTarget,
		)
	}
	return args
}
