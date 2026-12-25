/*
 * @file metrics.go
 * @description Auto-detect mesin (OS, arch, distro, hostname, CPU cores) dan pengumpul metrik resource lintas platform untuk /api/v1/system/metrics.
 * @functions DetectMachine, CollectMetrics
 * @dependencies os, runtime, time
 */

package util

import (
	"math"
	"os"
	"runtime"
	"time"
)

var processStartTime = time.Now()

// MachineInfo describes the host hardware/OS detected dynamically at runtime.
type MachineInfo struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Distro    string `json:"distro"`
	Hostname  string `json:"hostname"`
	CPUCores  int    `json:"cpuCores"`
	GoVersion string `json:"goVersion"`
}

// ProcessMemory mirrors the frontend processMemory contract.
type ProcessMemory struct {
	RSSMB       int `json:"rssMb"`
	HeapUsedMB  int `json:"heapUsedMb"`
	HeapTotalMB int `json:"heapTotalMb"`
}

// SystemMetrics matches the fields consumed by src/public/js/app.js.
type SystemMetrics struct {
	Machine           MachineInfo   `json:"machine"`
	ProcessCPUPercent float64       `json:"processCpuPercent"`
	CPUUsagePercent   float64       `json:"cpuUsagePercent"`
	SystemCPUPercent  *float64      `json:"systemCpuPercent,omitempty"`
	CPUTemp           *float64      `json:"cpuTemp,omitempty"`
	TotalMemMB        int64         `json:"totalMemMb"`
	UsedMemMB         int64         `json:"usedMemMb"`
	FreeMemMB         int64         `json:"freeMemMb"`
	UptimeSeconds     int64         `json:"uptimeSeconds"`
	Goroutines        int           `json:"goroutines"`
	ProcessMemory     ProcessMemory `json:"processMemory"`
}

// DetectMachine detects OS, architecture, distro/label, hostname, and logical CPU count.
func DetectMachine() MachineInfo {
	host, _ := os.Hostname()
	return MachineInfo{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Distro:    detectDistro(),
		Hostname:  host,
		CPUCores:  runtime.NumCPU(),
		GoVersion: runtime.Version(),
	}
}

// CollectMetrics returns live cross-platform resource statistics for the active host.
func CollectMetrics() SystemMetrics {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	totalMB, freeMB := readSystemMemoryMB()
	usedMB := totalMB - freeMB
	if usedMB < 0 {
		usedMB = 0
	}

	sysCPU := readSystemCPUPercent()
	cpuVal := 0.0
	if sysCPU != nil {
		cpuVal = math.Round(*sysCPU*10) / 10
	}

	return SystemMetrics{
		Machine:           DetectMachine(),
		ProcessCPUPercent: cpuVal,
		CPUUsagePercent:   cpuVal,
		SystemCPUPercent:  sysCPU,
		CPUTemp:           readCPUTempC(),
		TotalMemMB:        totalMB,
		UsedMemMB:         usedMB,
		FreeMemMB:         freeMB,
		UptimeSeconds:     int64(time.Since(processStartTime).Seconds()),
		Goroutines:        runtime.NumGoroutine(),
		ProcessMemory: ProcessMemory{
			RSSMB:       int(math.Round(float64(ms.Sys) / (1024 * 1024))),
			HeapUsedMB:  int(math.Round(float64(ms.HeapAlloc) / (1024 * 1024))),
			HeapTotalMB: int(math.Round(float64(ms.HeapSys) / (1024 * 1024))),
		},
	}
}

