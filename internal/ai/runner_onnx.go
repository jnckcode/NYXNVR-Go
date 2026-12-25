//go:build onnx

/*
 * @file runner_onnx.go
 * @description Implementasi lazy-load ONNX Runtime sungguhan (github.com/yalue/onnxruntime_go) untuk YOLOv8n & YOLO26n (FP32/INT8), single-thread aman untuk STB HG680-P.
 * @functions DefaultRunnerFactory, Run, Profile, Close
 * @dependencies fmt, os, path/filepath, runtime, sync, github.com/yalue/onnxruntime_go, internal/types
 */

package ai

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"
)

var (
	ortInitOnce sync.Once
	ortInitErr  error
)

func initORT() error {
	ortInitOnce.Do(func() {
		libPath := resolveORTSharedLib()
		if libPath == "" {
			ortInitErr = fmt.Errorf("onnxruntime shared library not found beside executable (set NYX_ORT_LIB)")
			return
		}
		ort.SetSharedLibraryPath(libPath)
		ortInitErr = ort.InitializeEnvironment()
	})
	return ortInitErr
}

func resolveORTSharedLib() string {
	if env := os.Getenv("NYX_ORT_LIB"); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env
		}
	}

	names := []string{"libonnxruntime.so", "libonnxruntime.so.1"}
	if runtime.GOOS == "windows" {
		names = []string{"onnxruntime.dll"}
	}

	dirs := []string{"."}
	if exe, err := os.Executable(); err == nil {
		dirs = append([]string{filepath.Dir(exe)}, dirs...)
	}

	for _, d := range dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

type ortRunner struct {
	mu         sync.Mutex
	profile    types.ModelProfile
	session    *ort.DynamicAdvancedSession
	inputName  string
	outputName string
	inputW     int
	inputH     int
}

// InputDims returns the actual model input width/height read from ONNX metadata (implements optional dimsProvider).
func (r *ortRunner) InputDims() (int, int) {
	return r.inputW, r.inputH
}

// DefaultRunnerFactory lazily initializes ONNX Runtime and opens a single-threaded session for modelPath.
// Supports YOLOv8n FP32/INT8 ([1,84,8400]) and YOLO26n FP32/INT8 ([1,300,6] or [1,84,8400]).
func DefaultRunnerFactory(modelPath string) (InferenceRunner, error) {
	info, err := os.Stat(modelPath)
	if err != nil {
		return nil, err
	}
	if err := initORT(); err != nil {
		return nil, err
	}

	inputs, outputs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return nil, fmt.Errorf("inspect onnx metadata: %w", err)
	}
	if len(inputs) == 0 || len(outputs) == 0 {
		return nil, fmt.Errorf("invalid onnx model: missing input or output tensor")
	}

	// Query real [1, 3, H, W] input dimensions from ONNX metadata when static; fall back to filename hint.
	inW, inH := inferInputDims(modelPath)
	if dims := inputs[0].Dimensions; len(dims) == 4 && dims[2] > 0 && dims[3] > 0 {
		inH = int(dims[2])
		inW = int(dims[3])
	}

	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("create session options: %w", err)
	}
	defer func() { _ = opts.Destroy() }()

	// Strict single-thread budget for low-spec ARM Cortex-A53 thermal safety.
	_ = opts.SetIntraOpNumThreads(1)
	_ = opts.SetInterOpNumThreads(1)

	inName := inputs[0].Name
	outName := outputs[0].Name
	sess, err := ort.NewDynamicAdvancedSession(modelPath, []string{inName}, []string{outName}, opts)
	if err != nil {
		return nil, fmt.Errorf("create onnx session: %w", err)
	}

	profile := InferModelProfile(modelPath, info.Size())
	return &ortRunner{
		profile:    profile,
		session:    sess,
		inputName:  inName,
		outputName: outName,
		inputW:     inW,
		inputH:     inH,
	}, nil
}

func (r *ortRunner) Run(tensor []float32, inputW, inputH int) ([]float32, []int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session == nil {
		return nil, nil, fmt.Errorf("onnx session is closed")
	}

	inShape := ort.NewShape(1, 3, int64(inputH), int64(inputW))
	inTensor, err := ort.NewTensor(inShape, tensor)
	if err != nil {
		return nil, nil, fmt.Errorf("create input tensor: %w", err)
	}
	defer func() { _ = inTensor.Destroy() }()

	outputs := []ort.Value{nil}
	if err := r.session.Run([]ort.Value{inTensor}, outputs); err != nil {
		return nil, nil, fmt.Errorf("onnx run failed: %w", err)
	}
	if outputs[0] == nil {
		return nil, nil, fmt.Errorf("onnx returned nil output")
	}
	defer func() { _ = outputs[0].Destroy() }()

	outTensor, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, nil, fmt.Errorf("unexpected output tensor type (expected float32)")
	}
	shape := []int64(outTensor.GetShape())
	raw := outTensor.GetData()
	cp := make([]float32, len(raw))
	copy(cp, raw)
	return cp, shape, nil
}

func (r *ortRunner) Profile() types.ModelProfile {
	return r.profile
}

func (r *ortRunner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session != nil {
		err := r.session.Destroy()
		r.session = nil
		return err
	}
	return nil
}
