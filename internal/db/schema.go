/*
 * @file schema.go
 * @description Definisi skema SQLite (kompatibel penuh dengan data/nyx_nvr.db v1.2.0) dan default settings seed.
 * @functions SchemaSQL, DefaultSettings
 * @dependencies none
 */

package db

// SchemaSQL keeps full backward compatibility with the Node.js v1.2.0 SQLite WAL database.
const SchemaSQL = `
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA synchronous = NORMAL;

CREATE TABLE IF NOT EXISTS cameras (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    rtsp_url TEXT NOT NULL,
    enabled INTEGER DEFAULT 1,
    ai_enabled INTEGER DEFAULT 0,
    roi_config TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS recordings (
    id TEXT PRIMARY KEY,
    camera_id TEXT NOT NULL,
    file_path TEXT NOT NULL,
    file_size INTEGER NOT NULL,
    start_time DATETIME NOT NULL,
    end_time DATETIME NOT NULL,
    FOREIGN KEY(camera_id) REFERENCES cameras(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_recordings_filepath ON recordings(file_path);

CREATE TABLE IF NOT EXISTS events (
    id TEXT PRIMARY KEY,
    camera_id TEXT NOT NULL,
    label TEXT NOT NULL,
    confidence REAL NOT NULL,
    snapshot_path TEXT NOT NULL,
    timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY(camera_id) REFERENCES cameras(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`

// DefaultSettings lists the zero-config seed keys written on first boot.
var DefaultSettings = map[string]string{
	"recording_path":         "./storage/recordings",
	"ai_mode":                "pure_nvr", // pure_nvr | ai (runtime toggle, no rebuild needed)
	"ai_continuous_mode":     "0",        // 0 = motion-triggered | 1 = continuous scan (skip Stage 1 gate)
	"ai_model_path":          "./models/yolov8n_int8.onnx",
	"ai_model_family":        "auto", // auto | yolov8n | yolo26n
	"ai_confidence_thresh":   "0.45",
	"ai_iou_thresh":          "0.45",
	"retention_hours":        "168",
	"disk_threshold_percent": "85",
	"auto_delete_enabled":    "1",
	"auto_delete_snapshots":  "1",
}

