//go:build windows

/*
 * @file metrics_windows.go
 * @description Pengumpul metrik Windows via kernel32.dll GlobalMemoryStatusEx (tanpa CGO & tanpa spawn PowerShell).
 * @functions detectDistro, readSystemMemoryMB, readSystemCPUPercent, readCPUTempC
 * @dependencies syscall, unsafe
 */

package util

import (
	"syscall"
	"unsafe"
)

type memoryStatusEx struct {
	dwLength                uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStat = kernel32.NewProc("GlobalMemoryStatusEx")
)

func detectDistro() string {
	return "Windows"
}

func readSystemMemoryMB() (totalMB, freeMB int64) {
	var mem memoryStatusEx
	mem.dwLength = uint32(unsafe.Sizeof(mem))
	ret, _, _ := procGlobalMemoryStat.Call(uintptr(unsafe.Pointer(&mem)))
	if ret == 0 {
		return 0, 0
	}
	return int64(mem.ullTotalPhys / (1024 * 1024)), int64(mem.ullAvailPhys / (1024 * 1024))
}

func readSystemCPUPercent() *float64 {
	return nil
}

func readCPUTempC() *float64 {
	return nil
}

