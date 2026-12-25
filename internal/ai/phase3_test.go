/*
 * @file phase3_test.go
 * @description Unit test Phase 3: MotionFilter + ROI mask, Letterbox preprocessor, LoadGovernor tiers, dan AI Engine (pure_nvr bypass, hot-reload, YOLO26n NMS-free & YOLOv8n NMS).
 * @functions TestMotionFilterWithROI, TestLetterboxPreprocess, TestLoadGovernorTiers, TestEngineRuntimeToggleAndHotReload
 * @dependencies context, sync/atomic, testing, time, internal/ai, internal/types
 */

package ai

import (
	"context"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

func TestMotionFilterWithROI(t *testing.T) {
	mf := NewMotionFilter(40, 20)
	const w, h = 80, 40
	base := make([]byte, w*h*3)

	// First frame initializes baseline.
	if moved, _ := mf.Detect("c1", base, w, h, nil); moved {
		t.Fatal("first frame must not trigger motion")
	}

	// Identical frame has no motion.
	if moved, _ := mf.Detect("c1", base, w, h, nil); moved {
		t.Fatal("static frame must not trigger motion")
	}

	// Paint left half bright white, leaving right half unchanged.
	changed := make([]byte, len(base))
	for y := 0; y < h; y++ {
		for x := 0; x < w/2; x++ {
			off := (y*w + x) * 3
			changed[off], changed[off+1], changed[off+2] = 255, 255, 255
		}
	}

	// ROI on right half ONLY must ignore left-half motion.
	rightROI := []Point{{0.6, 0.0}, {1.0, 0.0}, {1.0, 1.0}, {0.6, 1.0}}
	if moved, _ := mf.Detect("c1", changed, w, h, rightROI); moved {
		t.Fatal("motion outside ROI must be ignored")
	}

	// Full-frame check against previous (which was painted) vs blank triggers motion.
	if moved, ratio := mf.Detect("c1", base, w, h, nil); !moved || ratio < 0.4 {
		t.Fatalf("expected motion >= 0.4, got moved=%v ratio=%f", moved, ratio)
	}
}

func TestLetterboxPreprocess(t *testing.T) {
	lb := NewLetterboxBuffer(640, 640)
	rgb := make([]byte, 640*360*3)
	for i := 0; i < len(rgb); i += 3 {
		rgb[i] = 255 // pure red
	}
	meta := lb.Preprocess(rgb, 640, 360)
	if meta.NewW != 640 || meta.NewH != 360 {
		t.Fatalf("unexpected letterbox dims: %+v", meta)
	}
	if meta.PadX != 0 || meta.PadY != 140 {
		t.Fatalf("expected vertical padY=140, got %+v", meta)
	}
	// Top row (padding) should be gray ~114/255.
	if lb.Data[0] < 0.44 || lb.Data[0] > 0.46 {
		t.Fatalf("expected gray padding ~0.447, got %f", lb.Data[0])
	}
	// Center row (image area) red channel should be 1.0.
	center := 320*640 + 320
	if lb.Data[center] != 1.0 {
		t.Fatalf("expected red channel 1.0 at center, got %f", lb.Data[center])
	}
}

func TestLoadGovernorTiers(t *testing.T) {
	g := NewLoadGovernor()
	g.holdDuration = 0 // bypass hold time for deterministic unit test

	g.RecordInference(300*time.Millisecond, 50)
	if got := g.Metrics().Tier; got != TierEco {
		t.Fatalf("expected ECO tier for 300ms latency, got %s", got)
	}

	g.RecordInference(50*time.Millisecond, 85)
	if got := g.Metrics().Tier; got != TierEmergencyCooling {
		t.Fatalf("expected EMERGENCY_COOLING at 85C, got %s", got)
	}
}

type mockRunner struct {
	profile types.ModelProfile
	output  []float32
	shape   []int64
	closed  atomic.Bool
}

func (m *mockRunner) Run(_ []float32, _, _ int) ([]float32, []int64, error) {
	return m.output, m.shape, nil
}
func (m *mockRunner) Profile() types.ModelProfile { return m.profile }
func (m *mockRunner) Close() error                { m.closed.Store(true); return nil }

func TestEngineRuntimeToggleAndHotReload(t *testing.T) {
	detected := make(chan types.OutputLayout, 1)
	var firstRunner *mockRunner

	factory := func(modelPath string) (InferenceRunner, error) {
		p := InferModelProfile(modelPath, 1024)
		r := &mockRunner{
			profile: p,
			// YOLO26n end2end [1, 1, 6]: person in middle of 640x360 letterboxed frame
			output: []float32{200, 180, 440, 460, 0.92, 0},
			shape:  []int64{1, 1, 6},
		}
		if firstRunner == nil {
			firstRunner = r
		}
		return r, nil
	}

	eng := NewEngine(EngineConfig{
		Mode:          "pure_nvr",
		ModelPath:     "models/yolo26n_int8.onnx",
		ConfThreshold: 0.45,
		IoUThreshold:  0.45,
		InputSize:     640,
	}, factory, func(_ string, dets []types.Detection, layout types.OutputLayout, _ time.Duration) {
		if len(dets) == 1 && dets[0].Label == "person" {
			detected <- layout
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.Start(ctx)
	defer eng.Stop()

	if eng.Status().ModelLoaded {
		t.Fatal("model must NOT be loaded in pure_nvr mode")
	}

	// Switch to AI mode dynamically without rebuild.
	eng.Configure(EngineConfig{
		Mode:          "ai",
		ModelPath:     "models/yolo26n_int8.onnx",
		ConfThreshold: 0.45,
		IoUThreshold:  0.45,
	})
	if !eng.Status().ModelLoaded {
		t.Fatal("expected model to lazy-load after switching to ai mode")
	}

	// Prime motion baseline + trigger motion.
	blank := make([]byte, 640*360*3)
	bright := make([]byte, 640*360*3)
	for i := range bright {
		bright[i] = 255
	}
	eng.SubmitFrame("cam1", blank, 640, 360)
	eng.SubmitFrame("cam1", bright, 640, 360)

	select {
	case layout := <-detected:
		if layout != types.LayoutEnd2End {
			t.Fatalf("expected YOLO26n LayoutEnd2End, got %s", layout)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for AI detection")
	}

	// Switch back to pure_nvr -> runner must be closed and unloaded.
	eng.Configure(EngineConfig{Mode: "pure_nvr", ModelPath: "models/yolo26n_int8.onnx"})
	if eng.Status().ModelLoaded {
		t.Fatal("model must be unloaded after switching back to pure_nvr")
	}
	if firstRunner != nil && !firstRunner.closed.Load() {
		t.Fatal("expected runner Close() to be called on unload")
	}
}

func TestSaveRGB24JPEG(t *testing.T) {
	const w, h = 64, 36
	rgb := make([]byte, w*h*3)
	for i := 0; i < len(rgb); i += 3 {
		rgb[i] = 249   // safety orange R
		rgb[i+1] = 115 // G
		rgb[i+2] = 22  // B
	}
	dst := filepath.Join(t.TempDir(), "snap.jpg")
	if err := SaveRGB24JPEG(dst, rgb, w, h, 80); err != nil {
		t.Fatalf("SaveRGB24JPEG failed: %v", err)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatalf("open snapshot failed: %v", err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("decode JPEG failed: %v", err)
	}
	if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("unexpected decoded bounds: %v", img.Bounds())
	}
}

func TestEngineFairRoundRobinMultiCamera(t *testing.T) {
	seen := make(chan string, 4)
	factory := func(modelPath string) (InferenceRunner, error) {
		return &mockRunner{
			profile: InferModelProfile(modelPath, 1024),
			output:  []float32{200, 180, 440, 460, 0.90, 14}, // class 14 = bird
			shape:   []int64{1, 1, 6},
		}, nil
	}

	eng := NewEngine(EngineConfig{
		Mode:           "ai",
		ContinuousMode: true,
		ModelPath:      "models/yolo26n_int8.onnx",
		ConfThreshold:  0.30,
		InputSize:      640,
	}, factory, func(camID string, dets []types.Detection, _ types.OutputLayout, _ time.Duration) {
		if len(dets) == 1 && dets[0].Label == "bird" {
			seen <- camID
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.Start(ctx)
	defer eng.Stop()

	frame := make([]byte, 640*360*3)
	// Submit both cameras back-to-back; neither must starve the other.
	eng.SubmitFrame("cam1", frame, 640, 360)
	eng.SubmitFrame("cam2", frame, 640, 360)

	got := map[string]bool{}
	timeout := time.After(2 * time.Second)
	for len(got) < 2 {
		select {
		case id := <-seen:
			got[id] = true
		case <-timeout:
			t.Fatalf("camera starvation! only processed: %v", got)
		}
	}
}

