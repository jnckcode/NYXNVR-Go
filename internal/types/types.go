/*
 * @file types.go
 * @description Definisi DTO dan struktur domain inti NYX NVR Go (Camera, Recording, Event, Settings, Detection, ModelProfile).
 * @functions Camera, Recording, Event, Detection, ModelProfile, ModelFamily, ModelPrecision
 * @dependencies time
 */

package types

import "time"

// ModelFamily identifies the supported YOLO architecture family.
type ModelFamily string

const (
	ModelFamilyYOLOv8  ModelFamily = "yolov8n"
	ModelFamilyYOLO26  ModelFamily = "yolo26n"
	ModelFamilyUnknown ModelFamily = "unknown"
)

// ModelPrecision identifies Original (FP32) vs Quantized (INT8/QUInt8/QInt8) weights.
type ModelPrecision string

const (
	PrecisionFP32 ModelPrecision = "fp32"
	PrecisionINT8 ModelPrecision = "int8"
)

// OutputLayout describes the ONNX output tensor contract for auto-detection.
type OutputLayout string

const (
	// LayoutEnd2End represents YOLO26n NMS-free output [1, 300, 6] => [x1, y1, x2, y2, conf, class_id].
	LayoutEnd2End OutputLayout = "end2end_xyxy_conf_cls"
	// LayoutRawHead represents YOLOv8n / YOLO26n(end2end=False) output [1, 84, 8400] => [cx, cy, w, h, cls...].
	LayoutRawHead OutputLayout = "raw_cxcywh_scores"
)

// ModelProfile describes a discovered or loaded ONNX model file in models/.
type ModelProfile struct {
	Name      string         `json:"name"`
	Path      string         `json:"path"`
	SizeBytes int64          `json:"size_bytes"`
	Family    ModelFamily    `json:"family"`
	Precision ModelPrecision `json:"precision"`
	Layout    OutputLayout   `json:"layout"`
}

// Detection represents a normalized bounding box (0.0..1.0) returned to the frontend canvas overlay.
type Detection struct {
	ClassID    int     `json:"class_id"`
	Label      string  `json:"label"`
	Confidence float32 `json:"confidence"`
	X          float32 `json:"x"` // normalized top-left X [0..1]
	Y          float32 `json:"y"` // normalized top-left Y [0..1]
	W          float32 `json:"w"` // normalized width [0..1]
	H          float32 `json:"h"` // normalized height [0..1]
}

// Camera mirrors the SQLite `cameras` table schema from NYX NVR v1.2.0.
type Camera struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	RTSPURL   string    `json:"rtsp_url"`
	Enabled   bool      `json:"enabled"`
	AIEnabled bool      `json:"ai_enabled"`
	ROIConfig string    `json:"roi_config,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Recording mirrors the SQLite `recordings` table schema.
type Recording struct {
	ID        string    `json:"id"`
	CameraID  string    `json:"camera_id"`
	FilePath  string    `json:"file_path"`
	FileSize  int64     `json:"file_size"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
}

// Event mirrors the SQLite `events` table schema.
type Event struct {
	ID           string    `json:"id"`
	CameraID     string    `json:"camera_id"`
	Label        string    `json:"label"`
	Confidence   float32   `json:"confidence"`
	SnapshotPath string    `json:"snapshot_path"`
	Timestamp    time.Time `json:"timestamp"`
}

