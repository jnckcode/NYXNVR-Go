/*
 * @file decoder.go
 * @description Decoder output tensor ONNX terpadu (pure Go, zero CGO) untuk YOLOv8n [1,84,8400] (NMS) dan YOLO26n [1,300,6] (NMS-free), baik FP32 maupun INT8.
 * @functions DetectLayout, DecodeOutput, ScanModelsDir, InferModelProfile, COCOClasses
 * @dependencies os, path/filepath, sort, strings, math, internal/types
 */

package ai

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

// LetterboxMeta carries scale/padding parameters to map model coordinates back to normalized [0..1] frame space.
type LetterboxMeta struct {
	InputW float32 // e.g. 640
	InputH float32 // e.g. 640
	PadX   float32 // horizontal padding in input pixels
	PadY   float32 // vertical padding in input pixels
	NewW   float32 // resized image width inside letterbox
	NewH   float32 // resized image height inside letterbox
}

// DecodeOptions controls post-processing thresholds and optional class filtering.
type DecodeOptions struct {
	ConfThreshold float32
	IoUThreshold  float32
	AllowedLabels map[string]bool // nil or empty means allow all 80 COCO classes
	Meta          LetterboxMeta
}

// DetectLayout inspects ONNX output tensor dimensions to choose the right decoder automatically.
// - [1, N, 6]      => LayoutEnd2End (YOLO26n default end2end=True, NMS-free)
// - [1, 4+C, Anch] => LayoutRawHead (YOLOv8n or YOLO26n with end2end=False, requires NMS)
func DetectLayout(shape []int64) (types.OutputLayout, error) {
	if len(shape) != 3 || shape[0] != 1 {
		return "", fmt.Errorf("unsupported output tensor shape: %v", shape)
	}
	if shape[2] == 6 {
		return types.LayoutEnd2End, nil
	}
	if shape[1] >= 5 && shape[2] > shape[1] {
		return types.LayoutRawHead, nil
	}
	return "", fmt.Errorf("unrecognized YOLO output layout: %v", shape)
}

// DecodeOutput dispatches to the NMS-free YOLO26n decoder or the raw YOLOv8n/YOLO26n NMS decoder.
// Works identically for FP32 original and INT8 dynamically quantized ONNX models because ORT outputs float32 tensors.
func DecodeOutput(data []float32, shape []int64, opts DecodeOptions) ([]types.Detection, types.OutputLayout, error) {
	layout, err := DetectLayout(shape)
	if err != nil {
		return nil, "", err
	}

	switch layout {
	case types.LayoutEnd2End:
		return decodeEnd2End(data, int(shape[1]), opts), layout, nil
	case types.LayoutRawHead:
		return decodeRawHead(data, int(shape[1]), int(shape[2]), opts), layout, nil
	default:
		return nil, "", fmt.Errorf("unsupported layout: %s", layout)
	}
}

// decodeEnd2End decodes YOLO26n [1, 300, 6] rows: [x1, y1, x2, y2, confidence, class_id].
// No external NMS is executed (significant CPU saving on ARM Cortex-A53).
func decodeEnd2End(data []float32, maxDetections int, opts DecodeOptions) []types.Detection {
	results := make([]types.Detection, 0, 16)
	for i := 0; i < maxDetections; i++ {
		off := i * 6
		if off+5 >= len(data) {
			break
		}
		conf := data[off+4]
		if conf < opts.ConfThreshold {
			continue
		}
		classID := int(math.Round(float64(data[off+5])))
		if classID < 0 || classID >= len(COCOClasses) {
			continue
		}
		label := COCOClasses[classID]
		if len(opts.AllowedLabels) > 0 && !opts.AllowedLabels[label] {
			continue
		}
		x, y, w, h := normalizeXYXY(data[off], data[off+1], data[off+2], data[off+3], opts.Meta)
		if w <= 0 || h <= 0 {
			continue
		}
		results = append(results, types.Detection{
			ClassID:    classID,
			Label:      label,
			Confidence: conf,
			X:          x,
			Y:          y,
			W:          w,
			H:          h,
		})
	}
	return results
}

// decodeRawHead decodes YOLOv8n / YOLO26n(end2end=False) [1, 4+numClasses, numAnchors] with NMS.
func decodeRawHead(data []float32, channels, numAnchors int, opts DecodeOptions) []types.Detection {
	numClasses := channels - 4
	if numClasses <= 0 {
		return nil
	}

	candidates := make([]types.Detection, 0, 32)
	for a := 0; a < numAnchors; a++ {
		bestClass := -1
		bestScore := opts.ConfThreshold
		for c := 0; c < numClasses; c++ {
			score := data[(4+c)*numAnchors+a]
			if score > bestScore {
				bestScore = score
				bestClass = c
			}
		}
		if bestClass < 0 || bestClass >= len(COCOClasses) {
			continue
		}
		label := COCOClasses[bestClass]
		if len(opts.AllowedLabels) > 0 && !opts.AllowedLabels[label] {
			continue
		}

		cx := data[0*numAnchors+a]
		cy := data[1*numAnchors+a]
		bw := data[2*numAnchors+a]
		bh := data[3*numAnchors+a]

		x, y, w, h := normalizeXYXY(cx-bw/2, cy-bh/2, cx+bw/2, cy+bh/2, opts.Meta)
		if w <= 0 || h <= 0 {
			continue
		}
		candidates = append(candidates, types.Detection{
			ClassID:    bestClass,
			Label:      label,
			Confidence: bestScore,
			X:          x,
			Y:          y,
			W:          w,
			H:          h,
		})
	}
	return applyNMS(candidates, opts.IoUThreshold)
}

func normalizeXYXY(x1, y1, x2, y2 float32, meta LetterboxMeta) (float32, float32, float32, float32) {
	newW := meta.NewW
	newH := meta.NewH
	if newW <= 0 {
		newW = meta.InputW
	}
	if newH <= 0 {
		newH = meta.InputH
	}
	if newW <= 0 || newH <= 0 {
		return 0, 0, 0, 0
	}

	nx1 := clamp01((x1 - meta.PadX) / newW)
	ny1 := clamp01((y1 - meta.PadY) / newH)
	nx2 := clamp01((x2 - meta.PadX) / newW)
	ny2 := clamp01((y2 - meta.PadY) / newH)

	if nx2 <= nx1 || ny2 <= ny1 {
		return 0, 0, 0, 0
	}
	return nx1, ny1, nx2 - nx1, ny2 - ny1
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func applyNMS(boxes []types.Detection, iouThreshold float32) []types.Detection {
	if len(boxes) <= 1 {
		return boxes
	}
	sort.Slice(boxes, func(i, j int) bool {
		return boxes[i].Confidence > boxes[j].Confidence
	})

	kept := make([]types.Detection, 0, len(boxes))
	suppressed := make([]bool, len(boxes))
	for i := range boxes {
		if suppressed[i] {
			continue
		}
		kept = append(kept, boxes[i])
		for j := i + 1; j < len(boxes); j++ {
			if suppressed[j] || boxes[i].ClassID != boxes[j].ClassID {
				continue
			}
			if iou(boxes[i], boxes[j]) > iouThreshold {
				suppressed[j] = true
			}
		}
	}
	return kept
}

func iou(a, b types.Detection) float32 {
	ax2, ay2 := a.X+a.W, a.Y+a.H
	bx2, by2 := b.X+b.W, b.Y+b.H

	ix1 := max(a.X, b.X)
	iy1 := max(a.Y, b.Y)
	ix2 := min(ax2, bx2)
	iy2 := min(ay2, by2)

	iw := ix2 - ix1
	ih := iy2 - iy1
	if iw <= 0 || ih <= 0 {
		return 0
	}
	inter := iw * ih
	union := a.W*a.H + b.W*b.H - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}

// InferModelProfile derives model family, precision (FP32 vs INT8), and expected layout from filename metadata.
// Runtime tensor shape inspection in DecodeOutput always acts as the authoritative source of truth.
func InferModelProfile(path string, sizeBytes int64) types.ModelProfile {
	name := filepath.Base(path)
	lower := strings.ToLower(name)

	family := types.ModelFamilyUnknown
	layout := types.LayoutRawHead
	switch {
	case strings.Contains(lower, "yolo26"), strings.Contains(lower, "yolov26"):
		family = types.ModelFamilyYOLO26
		layout = types.LayoutEnd2End
	case strings.Contains(lower, "yolov8"), strings.Contains(lower, "yolo8"):
		family = types.ModelFamilyYOLOv8
		layout = types.LayoutRawHead
	}

	precision := types.PrecisionFP32
	if strings.Contains(lower, "int8") || strings.Contains(lower, "quint8") || strings.Contains(lower, "qint8") {
		precision = types.PrecisionINT8
	}

	return types.ModelProfile{
		Name:      name,
		Path:      path,
		SizeBytes: sizeBytes,
		Family:    family,
		Precision: precision,
		Layout:    layout,
	}
}

// ScanModelsDir lists all .onnx files inside the shared models/ directory.
func ScanModelsDir(dir string) ([]types.ModelProfile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	models := make([]types.ModelProfile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".onnx") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		models = append(models, InferModelProfile(fullPath, info.Size()))
	}
	sort.Slice(models, func(i, j int) bool {
		return models[i].Name < models[j].Name
	})
	return models, nil
}

// ResolveModelPath checks whether requestedPath exists on disk (or matches a filename inside modelsDir).
// If missing or typo'd, it automatically selects the best available .onnx model in modelsDir
// using priority: yolo26n_int8 -> yolov8n_int8 -> yolo26n -> yolov8n -> first .onnx alphabetically.
func ResolveModelPath(modelsDir, requestedPath string) (resolved string, fallbackUsed bool, models []types.ModelProfile) {
	models, _ = ScanModelsDir(modelsDir)

	req := strings.TrimSpace(requestedPath)
	if req != "" {
		if st, err := os.Stat(req); err == nil && !st.IsDir() {
			return req, false, models
		}
		// Try resolving bare filename against modelsDir
		candidate := filepath.Join(modelsDir, filepath.Base(req))
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, filepath.Clean(candidate) != filepath.Clean(req), models
		}
	}

	if len(models) == 0 {
		return req, false, models
	}

	best := models[0]
	bestRank := modelPriority(best)
	for _, m := range models[1:] {
		if r := modelPriority(m); r < bestRank {
			best = m
			bestRank = r
		}
	}
	return best.Path, true, models
}

func modelPriority(m types.ModelProfile) int {
	switch {
	case m.Family == types.ModelFamilyYOLO26 && m.Precision == types.PrecisionINT8:
		return 1
	case m.Family == types.ModelFamilyYOLOv8 && m.Precision == types.PrecisionINT8:
		return 2
	case m.Family == types.ModelFamilyYOLO26:
		return 3
	case m.Family == types.ModelFamilyYOLOv8:
		return 4
	default:
		return 5
	}
}

// COCOClasses contains the standard 80 COCO object detection class labels.
var COCOClasses = []string{
	"person", "bicycle", "car", "motorcycle", "airplane", "bus", "train", "truck", "boat", "traffic light",
	"fire hydrant", "stop sign", "parking meter", "bench", "bird", "cat", "dog", "horse", "sheep", "cow",
	"elephant", "bear", "zebra", "giraffe", "backpack", "umbrella", "handbag", "tie", "suitcase", "frisbee",
	"skis", "snowboard", "sports ball", "kite", "baseball bat", "baseball glove", "skateboard", "surfboard",
	"tennis racket", "bottle", "wine glass", "cup", "fork", "knife", "spoon", "bowl", "banana", "apple",
	"sandwich", "orange", "broccoli", "carrot", "hot dog", "pizza", "donut", "cake", "chair", "couch",
	"potted plant", "bed", "dining table", "toilet", "tv", "laptop", "mouse", "remote", "keyboard", "cell phone",
	"microwave", "oven", "toaster", "sink", "refrigerator", "book", "clock", "vase", "scissors", "teddy bear",
	"hair drier", "toothbrush",
}

