/*
 * @file runner.go
 * @description Kontrak interface InferenceRunner dan RunnerFactory untuk lazy-load & hot-reload model ONNX (YOLOv8n / YOLO26n, FP32 / INT8).
 * @functions InferenceRunner, RunnerFactory
 * @dependencies internal/types
 */

package ai

import "github.com/jnckcode/nyxnvr/apps/go-nvr/internal/types"

// InferenceRunner executes one forward pass on a preprocessed NCHW float32 tensor [1,3,H,W].
type InferenceRunner interface {
	Run(tensor []float32, inputW, inputH int) (output []float32, shape []int64, err error)
	Profile() types.ModelProfile
	Close() error
}

// RunnerFactory lazily opens an ONNX model session (called only when ai_mode == "ai").
type RunnerFactory func(modelPath string) (InferenceRunner, error)

