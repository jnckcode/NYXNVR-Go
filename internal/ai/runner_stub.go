//go:build !onnx

/*
 * @file runner_stub.go
 * @description Fallback graceful RunnerFactory saat binary dibangun tanpa tag onnx (CGO_ENABLED=0). Sistem tetap berjalan aman dalam mode pure_nvr.
 * @functions DefaultRunnerFactory
 * @dependencies errors, os
 */

package ai

import (
	"errors"
	"os"
)

// ErrONNXUnavailable indicates that this binary was built without the `onnx` CGO runtime tag.
var ErrONNXUnavailable = errors.New("ONNX runtime not linked in this build; running in graceful pure_nvr fallback")

// DefaultRunnerFactory verifies the model file exists and reports graceful fallback when built without CGO/onnx.
func DefaultRunnerFactory(modelPath string) (InferenceRunner, error) {
	if _, err := os.Stat(modelPath); err != nil {
		return nil, err
	}
	return nil, ErrONNXUnavailable
}

