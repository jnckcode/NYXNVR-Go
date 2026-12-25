//go:build !linux && !windows

/*
 * @file metrics_other.go
 * @description Fallback pengumpul metrik untuk OS non-Linux/Windows (macOS/BSD).
 * @functions detectDistro, readSystemMemoryMB, readSystemCPUPercent, readCPUTempC
 * @dependencies runtime
 */

package util

import "runtime"

func detectDistro() string {
	return runtime.GOOS
}

func readSystemMemoryMB() (totalMB, freeMB int64) {
	return 0, 0
}

func readSystemCPUPercent() *float64 {
	return nil
}

func readCPUTempC() *float64 {
	return nil
}

