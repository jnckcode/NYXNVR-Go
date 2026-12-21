/*
 * @file config.go
 * @description Konfigurasi runtime default NYX NVR Go backend dengan dukungan path monorepo bersama (data/, models/, storage/).
 * @functions DefaultConfig, LoadFromEnv
 * @dependencies os, path/filepath, strconv
 */

package config

import (
	"os"
	"path/filepath"
	"strconv"
)

// Config holds runtime configuration for the Go NVR backend.
// All operational settings (cameras, retention, thresholds) live in SQLite (Zero-Config UI).
type Config struct {
	AppName             string
	AppVersion          string
	Host                string
	Port                int
	RootDir             string
	DBPath              string
	RecordingPath       string
	SnapshotPath        string
	ModelsDir           string
	DefaultModelPath    string
	StaticDir           string
	SegmentDurationSec  int
	RetentionHours      int
	DiskThresholdPct    int
	Stage1Width         int
	Stage1Height        int
	DefaultAIInputSize  int
	DefaultConfThresh   float32
	DefaultIoUThresh    float32
}

// DefaultConfig resolves monorepo-relative paths cleanly whether started from repo root or apps/go-nvr.
func DefaultConfig() Config {
	rootDir := detectMonorepoRoot()

	return Config{
		AppName:            "NYX NVR (Go)",
		AppVersion:         "2.0.0-alpha",
		Host:               envOrDefault("NYX_HOST", "0.0.0.0"),
		Port:               envIntOrDefault("NYX_PORT", 3000),
		RootDir:            rootDir,
		DBPath:             envOrDefault("NYX_DB_PATH", filepath.Join(rootDir, "data", "nyx_nvr.db")),
		RecordingPath:      envOrDefault("NYX_RECORDING_PATH", filepath.Join(rootDir, "storage", "recordings")),
		SnapshotPath:       envOrDefault("NYX_SNAPSHOT_PATH", filepath.Join(rootDir, "storage", "snapshots")),
		ModelsDir:          envOrDefault("NYX_MODELS_DIR", filepath.Join(rootDir, "models")),
		DefaultModelPath:   envOrDefault("NYX_MODEL_PATH", filepath.Join(rootDir, "models", "yolov8n_int8.onnx")),
		StaticDir:          envOrDefault("NYX_STATIC_DIR", filepath.Join(rootDir, "src", "public")),
		SegmentDurationSec: 60,
		RetentionHours:     168, // 7 days
		DiskThresholdPct:   85,
		Stage1Width:        640,
		Stage1Height:       360,
		DefaultAIInputSize: 640,
		DefaultConfThresh:  0.45,
		DefaultIoUThresh:   0.45,
	}
}

func detectMonorepoRoot() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	// If launched from apps/go-nvr, step up two directories to reach monorepo root.
	base := filepath.Base(cwd)
	parent := filepath.Base(filepath.Dir(cwd))
	if base == "go-nvr" && parent == "apps" {
		return filepath.Clean(filepath.Join(cwd, "..", ".."))
	}
	return cwd
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

