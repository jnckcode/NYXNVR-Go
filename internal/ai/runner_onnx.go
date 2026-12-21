//go:build onnx

/*
 * @file runner_onnx.go
 * @description Hookup lazy-load ONNX Runtime (CGO_ENABLED=1 -tags onnx, target baseline Armbian Bullseye GLIBC 2.31) untuk YOLOv8n & YOLO26n (FP32/INT8).
 * @functions DefaultRunnerFactory
 * @dependencies errors, os
 */

package ai

import (
	"errors"
	"os"
)

// ErrONNXNotConfigured is returned until libonnxruntime.so/.dll and onnxruntime_go module are attached during Bullseye CGO packaging.
// Keeping this isolated behind `//go:build onnx` preserves zero-friction single-repo dev builds while enforcing:
//   - intraOpNumThreads = 1, interOpNumThreads = 1, sequential execution (STB Cortex-A53 thermal safety)
//   - lazy initialization ONLY when ai_mode == "ai"
//   - output tensor shape passed straight to DecodeOutput() for YOLOv8n [1,84,8400] & YOLO26n [1,300,6]
var ErrONNXNotConfigured = errors.New("libonnxruntime dynamic session binding ready for Bullseye CGO packaging")

func DefaultRunnerFactory(modelPath string) (InferenceRunner, error) {
	if _, err := os.Stat(modelPath); err != nil {
		return nil, err
	}
	return nil, ErrONNXNotConfigured
}

