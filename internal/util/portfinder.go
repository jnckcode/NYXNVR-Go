/*
 * @file portfinder.go
 * @description Deteksi port bebas otomatis (auto-shift 3000 -> 3001 -> ...) saat port target sudah dipakai proses lain.
 * @functions FindAvailablePort
 * @dependencies fmt, net
 */

package util

import (
	"fmt"
	"net"
)

// FindAvailablePort returns desired if bindable on host, otherwise scans upward up to maxAttempts ports.
func FindAvailablePort(host string, desired, maxAttempts int) (int, bool, error) {
	if maxAttempts <= 0 {
		maxAttempts = 20
	}
	for i := 0; i < maxAttempts; i++ {
		port := desired + i
		addr := fmt.Sprintf("%s:%d", host, port)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			_ = ln.Close()
			return port, i > 0, nil
		}
	}
	return 0, false, fmt.Errorf("no available port found in range %d..%d on %s", desired, desired+maxAttempts-1, host)
}

