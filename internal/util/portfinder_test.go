/*
 * @file portfinder_test.go
 * @description Unit test FindAvailablePort untuk memastikan auto-shift port bekerja saat port konflik.
 * @functions TestFindAvailablePortAutoShift
 * @dependencies net, testing, internal/util
 */

package util

import (
	"net"
	"testing"
)

func TestFindAvailablePortAutoShift(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve test port: %v", err)
	}
	defer ln.Close()

	busyPort := ln.Addr().(*net.TCPAddr).Port
	got, shifted, err := FindAvailablePort("127.0.0.1", busyPort, 10)
	if err != nil {
		t.Fatalf("FindAvailablePort failed: %v", err)
	}
	if !shifted || got == busyPort {
		t.Fatalf("expected shifted port != %d, got %d (shifted=%v)", busyPort, got, shifted)
	}
}

