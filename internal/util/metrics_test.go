/*
 * @file metrics_test.go
 * @description Unit test auto-detect mesin dan CollectMetrics lintas platform.
 * @functions TestCollectMetricsAndDetectMachine
 * @dependencies testing, internal/util
 */

package util

import "testing"

func TestCollectMetricsAndDetectMachine(t *testing.T) {
	m := CollectMetrics()
	if m.Machine.OS == "" || m.Machine.Arch == "" || m.Machine.Distro == "" {
		t.Fatalf("incomplete machine detection: %+v", m.Machine)
	}
	if m.Machine.CPUCores <= 0 {
		t.Fatalf("expected CPUCores > 0, got %d", m.Machine.CPUCores)
	}
	if m.TotalMemMB < 0 || m.FreeMemMB < 0 || m.UsedMemMB < 0 {
		t.Fatalf("invalid negative memory values: total=%d used=%d free=%d", m.TotalMemMB, m.UsedMemMB, m.FreeMemMB)
	}
	if m.Goroutines <= 0 {
		t.Fatalf("expected Goroutines > 0, got %d", m.Goroutines)
	}
}

