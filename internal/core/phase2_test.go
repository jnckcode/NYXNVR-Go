/*
 * @file phase2_test.go
 * @description Unit test Phase 2: backoff eksponensial StreamManager, ekstraksi fMP4 initSegment bersih, dan auto-purge RetentionWorker.
 * @functions TestBackoffDuration, TestExtractInitSegment, TestBuildFFmpegArgsConditionalAI
 * @dependencies testing, time, internal/core, internal/ws
 */

package core

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jnckcode/nyxnvr/apps/go-nvr/internal/ws"
)

func TestBackoffDuration(t *testing.T) {
	want := []time.Duration{
		3 * time.Second,
		6 * time.Second,
		11 * time.Second,
		20 * time.Second,
		35 * time.Second,
		60 * time.Second,
		60 * time.Second,
	}
	for i, exp := range want {
		if got := BackoffDuration(i); got != exp {
			t.Fatalf("attempt %d: got %s, want %s", i, got, exp)
		}
	}
}

func TestExtractInitSegment(t *testing.T) {
	fakeInit := []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 1, 2, 3, 4, 'm', 'o', 'o', 'v'}
	fakeMoof := []byte{0, 0, 0, 24, 'm', 'o', 'o', 'f', 9, 9, 9, 9}
	combined := append(append([]byte{}, fakeInit...), fakeMoof...)

	got, ok := ws.ExtractInitSegment(combined)
	if !ok {
		t.Fatal("expected init segment to be found")
	}
	if !bytes.Equal(got, fakeInit) {
		t.Fatalf("got %v, want %v", got, fakeInit)
	}

	if _, ok := ws.ExtractInitSegment(fakeInit); ok {
		t.Fatal("expected false when moof box is absent")
	}
}

func TestBuildFFmpegArgsConditionalAI(t *testing.T) {
	argsNoAI := strings.Join(buildFFmpegArgs("rtsp://192.168.1.7/live/ch00_0", "/rec/%s.mp4", 60, false, "", 640, 360), " ")
	if strings.Contains(argsNoAI, "pipe:3") {
		t.Fatalf("pipe:3 must NOT be attached when AI is disabled: %s", argsNoAI)
	}
	argsAI := strings.Join(buildFFmpegArgs("rtsp://192.168.1.7/live/ch00_0", "/rec/%s.mp4", 60, true, "pipe:3", 640, 360), " ")
	if !strings.Contains(argsAI, "pipe:3") {
		t.Fatalf("pipe:3 MUST be attached when AI is enabled: %s", argsAI)
	}
}

func TestIsPrivateLANIPv4(t *testing.T) {
	if !IsPrivateLANIPv4(net.ParseIP("192.168.1.7")) {
		t.Fatal("expected 192.168.1.7 to be private LAN")
	}
	if !IsPrivateLANIPv4(net.ParseIP("10.0.0.5")) {
		t.Fatal("expected 10.0.0.5 to be private LAN")
	}
	if IsPrivateLANIPv4(net.ParseIP("8.8.8.8")) {
		t.Fatal("expected 8.8.8.8 NOT to be private LAN")
	}
}

func TestParseONVIFResponse(t *testing.T) {
	sample := `<?xml version="1.0" encoding="UTF-8"?>
<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery">
  <env:Body>
    <d:ProbeMatches>
      <d:ProbeMatch>
        <d:Scopes>onvif://www.onvif.org/name/V380%20Pro%20Cam onvif://www.onvif.org/hardware/S1</d:Scopes>
        <d:XAddrs>http://192.168.1.7:8899/onvif/device_service</d:XAddrs>
      </d:ProbeMatch>
    </d:ProbeMatches>
  </env:Body>
</env:Envelope>`

	dev, ok := parseONVIFResponse(sample, "192.168.1.7")
	if !ok {
		t.Fatal("expected valid ONVIF ProbeMatch to parse")
	}
	if dev.Protocol != "ONVIF" || dev.IP != "192.168.1.7" || dev.Name != "V380 Pro Cam" {
		t.Fatalf("unexpected parsed device: %+v", dev)
	}
	if dev.XAddr != "http://192.168.1.7:8899/onvif/device_service" {
		t.Fatalf("unexpected xaddr: %q", dev.XAddr)
	}

	// Self-echoed Probe request must be ignored.
	echo := `<e:Envelope><e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`
	if _, ok := parseONVIFResponse(echo, "192.168.1.10"); ok {
		t.Fatal("echoed Probe request must be ignored")
	}
}

func TestIsVirtualInterface(t *testing.T) {
	if !isVirtualInterface("vEthernet (WSL)") {
		t.Fatal("expected vEthernet (WSL) to be filtered as virtual")
	}
	if !isVirtualInterface("Tailscale") {
		t.Fatal("expected Tailscale to be filtered as virtual")
	}
	if isVirtualInterface("Wi-Fi") || isVirtualInterface("eth0") {
		t.Fatal("physical LAN adapters must not be filtered")
	}
}

