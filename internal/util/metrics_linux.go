//go:build linux

/*
 * @file metrics_linux.go
 * @description Pengumpul metrik Linux/Armbian (/etc/os-release, /proc/meminfo, /proc/stat, thermal_zone0/temp) tanpa dependency eksternal.
 * @functions detectDistro, readSystemMemoryMB, readSystemCPUPercent, readCPUTempC
 * @dependencies bufio, math, os, strconv, strings, sync
 */

package util

import (
	"bufio"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
)

var (
	cpuMu     sync.Mutex
	prevTotal uint64
	prevIdle  uint64
)

func detectDistro() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return "Linux"
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			val := strings.TrimPrefix(line, "PRETTY_NAME=")
			return strings.Trim(val, `"`)
		}
	}
	return "Linux"
}

func readSystemMemoryMB() (totalMB, freeMB int64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	var totalKB, availKB, freeKB int64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		case "MemFree:":
			freeKB = v
		}
	}
	if availKB == 0 {
		availKB = freeKB
	}
	return totalKB / 1024, availKB / 1024
}

func readSystemCPUPercent() *float64 {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil
	}
	lines := strings.SplitN(string(raw), "\n", 2)
	if len(lines) == 0 {
		return nil
	}
	fields := strings.Fields(lines[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return nil
	}

	var total, idle uint64
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}

	cpuMu.Lock()
	defer cpuMu.Unlock()
	if prevTotal == 0 || total <= prevTotal {
		prevTotal, prevIdle = total, idle
		z := 0.0
		return &z
	}
	dt := float64(total - prevTotal)
	di := float64(idle - prevIdle)
	prevTotal, prevIdle = total, idle

	pct := math.Round(((dt-di)/dt)*1000) / 10
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return &pct
}

func readCPUTempC() *float64 {
	for _, p := range []string{
		"/sys/class/thermal/thermal_zone0/temp",
		"/sys/class/thermal/thermal_zone1/temp",
	} {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || v <= 0 {
			continue
		}
		if v > 200 { // millidegrees Celsius
			v = v / 1000.0
		}
		t := math.Round(v*10) / 10
		return &t
	}
	return nil
}

