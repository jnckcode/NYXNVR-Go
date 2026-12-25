/*
 * @file decoder_test.go
 * @description Unit test decoder YOLOv8n [1,84,8400] (NMS) dan YOLO26n [1,300,6] (NMS-free) serta deteksi profil FP32/INT8.
 * @functions TestDecodeYOLO26nEnd2End, TestDecodeYOLOv8nRawHeadWithNMS, TestInferModelProfile
 * @dependencies testing, internal/ai, internal/types
 */

package ai

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

func TestDecodeYOLO26nEnd2End(t *testing.T) {
	// Shape [1, 3, 6] simulating YOLO26n end2end NMS-free output
	data := []float32{
		// x1, y1, x2, y2, conf, class_id (person = 0)
		64, 100, 320, 420, 0.87, 0,
		// below threshold -> ignored
		10, 10, 50, 50, 0.15, 2,
		// car = 2
		320, 180, 600, 360, 0.64, 2,
	}

	dets, layout, err := DecodeOutput(data, []int64{1, 3, 6}, DecodeOptions{
		ConfThreshold: 0.45,
		IoUThreshold:  0.45,
		Meta:          LetterboxMeta{InputW: 640, InputH: 640, NewW: 640, NewH: 640},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if layout != types.LayoutEnd2End {
		t.Fatalf("expected layout %s, got %s", types.LayoutEnd2End, layout)
	}
	if len(dets) != 2 {
		t.Fatalf("expected 2 detections, got %d", len(dets))
	}
	if dets[0].Label != "person" || dets[1].Label != "car" {
		t.Fatalf("unexpected labels: %+v", dets)
	}
	if dets[0].X != 0.1 || dets[0].W != 0.4 {
		t.Fatalf("unexpected normalized box: %+v", dets[0])
	}
}

func TestDecodeYOLOv8nRawHeadWithNMS(t *testing.T) {
	// Shape [1, 84, 100] simulating YOLOv8n / YOLO26n(end2end=False) with two overlapping person boxes
	const anchors = 100
	const channels = 84
	data := make([]float32, channels*anchors)

	// Anchor 0: person center (320, 320), size (200, 200), score 0.90
	data[0*anchors+0] = 320
	data[1*anchors+0] = 320
	data[2*anchors+0] = 200
	data[3*anchors+0] = 200
	data[4*anchors+0] = 0.90

	// Anchor 1: overlapping person center (330, 320), size (200, 200), score 0.72 -> should be suppressed by NMS
	data[0*anchors+1] = 330
	data[1*anchors+1] = 320
	data[2*anchors+1] = 200
	data[3*anchors+1] = 200
	data[4*anchors+1] = 0.72

	// Anchor 2: dog (class 16), score 0.80
	data[0*anchors+2] = 100
	data[1*anchors+2] = 500
	data[2*anchors+2] = 80
	data[3*anchors+2] = 80
	data[(4+16)*anchors+2] = 0.80

	dets, layout, err := DecodeOutput(data, []int64{1, channels, anchors}, DecodeOptions{
		ConfThreshold: 0.45,
		IoUThreshold:  0.45,
		Meta:          LetterboxMeta{InputW: 640, InputH: 640, NewW: 640, NewH: 640},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if layout != types.LayoutRawHead {
		t.Fatalf("expected layout %s, got %s", types.LayoutRawHead, layout)
	}
	if len(dets) != 2 {
		t.Fatalf("expected 2 detections after NMS, got %d: %+v", len(dets), dets)
	}
	if dets[0].Label != "person" || dets[1].Label != "dog" {
		t.Fatalf("unexpected labels after NMS: %+v", dets)
	}
}

func TestInferModelProfile(t *testing.T) {
	cases := []struct {
		name      string
		family    types.ModelFamily
		precision types.ModelPrecision
		layout    types.OutputLayout
	}{
		{"yolov8n.onnx", types.ModelFamilyYOLOv8, types.PrecisionFP32, types.LayoutRawHead},
		{"yolov8n_int8.onnx", types.ModelFamilyYOLOv8, types.PrecisionINT8, types.LayoutRawHead},
		{"yolo26n.onnx", types.ModelFamilyYOLO26, types.PrecisionFP32, types.LayoutEnd2End},
		{"yolo26n_int8.onnx", types.ModelFamilyYOLO26, types.PrecisionINT8, types.LayoutEnd2End},
	}
	for _, tc := range cases {
		p := InferModelProfile("models/"+tc.name, 1024)
		if p.Family != tc.family || p.Precision != tc.precision || p.Layout != tc.layout {
			t.Fatalf("%s => got %+v, want family=%s precision=%s layout=%s", tc.name, p, tc.family, tc.precision, tc.layout)
		}
	}
}

func TestResolveModelPathFallback(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"custom.onnx", "yolov8n.onnx", "yolov8n_int8.onnx", "yolo26n_int8.onnx"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("dummy"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Typo path must auto-fallback to yolo26n_int8.onnx (highest priority)
	resolved, fallback, models := ResolveModelPath(dir, filepath.Join(dir, "yolov26n_int8.onnx"))
	if !fallback {
		t.Fatal("expected fallbackUsed=true for missing/typo model path")
	}
	if filepath.Base(resolved) != "yolo26n_int8.onnx" {
		t.Fatalf("expected yolo26n_int8.onnx priority fallback, got %s", resolved)
	}
	if len(models) != 4 {
		t.Fatalf("expected 4 scanned models, got %d", len(models))
	}

	// Exact existing path must be kept without fallback
	exact := filepath.Join(dir, "yolov8n.onnx")
	resolved2, fallback2, _ := ResolveModelPath(dir, exact)
	if fallback2 || resolved2 != exact {
		t.Fatalf("expected exact %s with fallback=false, got %s (fallback=%v)", exact, resolved2, fallback2)
	}
}
