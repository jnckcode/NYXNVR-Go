/*
 * @file discovery.go
 * @description Auto-discovery kamera IP lokal: ONVIF WS-Discovery (UDP multicast 239.255.255.250:3702 per LAN NIC) + RTSP subnet scanner (554/8554, pool max 16 goroutine).
 * @functions DiscoverCameras, DiscoverWithMeta, DiscoveredDevice, DiscoveryResult, IsPrivateLANIPv4
 * @dependencies context, fmt, math/rand, net, net/url, regexp, sort, strings, sync, time
 */

package core

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiscoveredDevice matches the exact JSON shape expected by src/public/js/app.js.
type DiscoveredDevice struct {
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"` // "ONVIF" | "RTSP"
	Name     string `json:"name,omitempty"`
	RTSPURL  string `json:"rtspUrl"`
	XAddr    string `json:"xaddr,omitempty"`
}

// DiscoveryResult matches DiscoveryScanResult in the shared Web UI frontend.
type DiscoveryResult struct {
	ScanDurationMs int64              `json:"scanDurationMs"`
	DevicesFound   int                `json:"devicesFound"`
	Cameras        []DiscoveredDevice `json:"cameras"`
}

type lanNIC struct {
	name   string
	ip     net.IP
	prefix string // e.g. "192.168.1"
}

var (
	xaddrsRe    = regexp.MustCompile(`(?is)<(?:[a-z0-9_]+:)?XAddrs[^>]*>(.*?)</(?:[a-z0-9_]+:)?XAddrs>`)
	onvifNameRe = regexp.MustCompile(`(?i)onvif://www\.onvif\.org/name/([^\s<]+)`)
	httpHostRe  = regexp.MustCompile(`(?i)https?://([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)(?::([0-9]+))?`)
)

// DiscoverCameras returns discovered devices using both ONVIF WS-Discovery and RTSP port scan.
func DiscoverCameras(ctx context.Context, timeout time.Duration) []DiscoveredDevice {
	return DiscoverWithMeta(ctx, timeout).Cameras
}

// DiscoverWithMeta runs ONVIF WS-Discovery (UDP 3702) and LAN-only RTSP scan (554/8554) in parallel.
func DiscoverWithMeta(ctx context.Context, timeout time.Duration) DiscoveryResult {
	start := time.Now()
	if timeout <= 0 {
		timeout = 3500 * time.Millisecond
	}
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
	}
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	nics := detectLANInterfaces()
	found := make(map[string]DiscoveredDevice)
	var mu sync.Mutex
	var wg sync.WaitGroup

	// 1. ONVIF WS-Discovery UDP multicast bound to each eligible LAN NIC
	wg.Add(1)
	go func() {
		defer wg.Done()
		onvifDevices := probeONVIF(scanCtx, nics)
		mu.Lock()
		for _, d := range onvifDevices {
			key := fmt.Sprintf("%s:%d", d.IP, d.Port)
			found[key] = d
		}
		mu.Unlock()
	}()

	// 2. LAN-only RTSP TCP port scan (554, 8554)
	wg.Add(1)
	go func() {
		defer wg.Done()
		rtspDevices := scanLANRTSP(scanCtx, nics)
		mu.Lock()
		for _, d := range rtspDevices {
			key := fmt.Sprintf("%s:%d", d.IP, d.Port)
			// Keep ONVIF metadata if already discovered on the same ip:port
			if _, exists := found[key]; !exists {
				found[key] = d
			}
		}
		mu.Unlock()
	}()

	wg.Wait()

	cameras := make([]DiscoveredDevice, 0, len(found))
	for _, d := range found {
		cameras = append(cameras, d)
	}
	sort.Slice(cameras, func(i, j int) bool {
		if cameras[i].IP == cameras[j].IP {
			return cameras[i].Port < cameras[j].Port
		}
		return cameras[i].IP < cameras[j].IP
	})

	return DiscoveryResult{
		ScanDurationMs: time.Since(start).Milliseconds(),
		DevicesFound:   len(cameras),
		Cameras:        cameras,
	}
}

// probeONVIF sends WS-Discovery Probe packets to 239.255.255.250:3702 bound per physical LAN interface
// so multi-homed hosts (Windows WSL/Hyper-V/VPN or Linux bridges) actually transmit on the LAN.
func probeONVIF(ctx context.Context, nics []lanNIC) []DiscoveredDevice {
	mcastAddr, err := net.ResolveUDPAddr("udp4", "239.255.255.250:3702")
	if err != nil {
		return nil
	}

	// Send both strict NetworkVideoTransmitter probe and generic probe (for ODM/V380 cameras).
	probes := [][]byte{
		buildWSProbe("dn:NetworkVideoTransmitter"),
		buildWSProbe(""),
	}

	var (
		mu   sync.Mutex
		seen = make(map[string]DiscoveredDevice)
		wg   sync.WaitGroup
	)

	// If no NIC list was resolved, still try wildcard UDP bind as fallback.
	bindIPs := make([]net.IP, 0, len(nics)+1)
	for _, nic := range nics {
		bindIPs = append(bindIPs, nic.ip)
	}
	if len(bindIPs) == 0 {
		bindIPs = append(bindIPs, net.IPv4zero)
	}

	for _, localIP := range bindIPs {
		wg.Add(1)
		go func(bindIP net.IP) {
			defer wg.Done()
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: bindIP, Port: 0})
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()

			if dl, ok := ctx.Deadline(); ok {
				_ = conn.SetDeadline(dl)
			}

			// Send initial WS-Discovery burst immediately, then retry twice to survive Wi-Fi multicast loss.
			sendBurst := func() {
				for _, payload := range probes {
					_, _ = conn.WriteToUDP(payload, mcastAddr)
				}
			}
			sendBurst()
			stopRetry := make(chan struct{})
			retryDone := make(chan struct{})
			go func() {
				defer close(retryDone)
				for i := 0; i < 2; i++ {
					select {
					case <-ctx.Done():
						return
					case <-stopRetry:
						return
					case <-time.After(500 * time.Millisecond):
						sendBurst()
					}
				}
			}()
			defer func() {
				close(stopRetry)
				<-retryDone
			}()

			buf := make([]byte, 8192)
			for {
				if ctx.Err() != nil {
					return
				}
				n, raddr, readErr := conn.ReadFromUDP(buf)
				if readErr != nil {
					return
				}
				if n <= 0 || raddr == nil {
					continue
				}
				dev, ok := parseONVIFResponse(string(buf[:n]), raddr.IP.String())
				if !ok {
					continue
				}
				key := fmt.Sprintf("%s:%d", dev.IP, dev.Port)
				mu.Lock()
				if prev, exists := seen[key]; !exists || (prev.XAddr == "" && dev.XAddr != "") {
					seen[key] = dev
				}
				mu.Unlock()
			}
		}(localIP)
	}
	wg.Wait()

	out := make([]DiscoveredDevice, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	return out
}

func buildWSProbe(types string) []byte {
	msgID := fmt.Sprintf("uuid:%08x-%04x-%04x-%04x-%012x",
		rand.Uint32(), rand.Intn(0xffff), 0x4000|rand.Intn(0x0fff),
		0x8000|rand.Intn(0x3fff), rand.Int63n(0xffffffffffff))
	typesTag := ""
	if types != "" {
		typesTag = fmt.Sprintf("<d:Types>%s</d:Types>", types)
	}
	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"
            xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"
            xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"
            xmlns:dn="http://www.onvif.org/ver10/network/wsdl">
  <e:Header>
    <w:MessageID>%s</w:MessageID>
    <w:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>
    <w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action>
  </e:Header>
  <e:Body>
    <d:Probe>%s</d:Probe>
  </e:Body>
</e:Envelope>`, msgID, typesTag)
	return []byte(xml)
}

func parseONVIFResponse(xmlText, fallbackIP string) (DiscoveredDevice, bool) {
	// Ignore our own echoed Probe requests if multicast loopback happens.
	if strings.Contains(xmlText, ":Probe>") || strings.Contains(xmlText, "<Probe>") {
		if !strings.Contains(xmlText, "ProbeMatch") {
			return DiscoveredDevice{}, false
		}
	}

	ip := fallbackIP
	xaddr := ""
	if m := xaddrsRe.FindStringSubmatch(xmlText); len(m) == 2 {
		parts := strings.Fields(strings.TrimSpace(m[1]))
		if len(parts) > 0 {
			xaddr = parts[0]
		}
	}
	if xaddr != "" {
		if hm := httpHostRe.FindStringSubmatch(xaddr); len(hm) >= 2 && hm[1] != "" {
			ip = hm[1]
		}
	}

	name := fmt.Sprintf("ONVIF Camera (%s)", ip)
	if nm := onvifNameRe.FindStringSubmatch(xmlText); len(nm) == 2 {
		if decoded, err := url.PathUnescape(nm[1]); err == nil && decoded != "" {
			name = decoded
		}
	}

	port := 554
	return DiscoveredDevice{
		IP:       ip,
		Port:     port,
		Protocol: "ONVIF",
		Name:     name,
		RTSPURL:  fmt.Sprintf("rtsp://%s:%d/live/ch00_0", ip, port),
		XAddr:    xaddr,
	}, true
}

func scanLANRTSP(ctx context.Context, nics []lanNIC) []DiscoveredDevice {
	if len(nics) == 0 {
		return nil
	}

	type target struct {
		ip   string
		port int
	}

	// Deduplicate subnets while skipping our own IP addresses.
	seenPrefix := make(map[string]bool)
	selfIPs := make(map[string]bool)
	for _, nic := range nics {
		selfIPs[nic.ip.String()] = true
	}

	jobsList := make([]target, 0, 512)
	for _, nic := range nics {
		if seenPrefix[nic.prefix] {
			continue
		}
		seenPrefix[nic.prefix] = true
		for host := 1; host <= 254; host++ {
			ip := fmt.Sprintf("%s.%d", nic.prefix, host)
			if selfIPs[ip] {
				continue
			}
			jobsList = append(jobsList, target{ip: ip, port: 554})
			jobsList = append(jobsList, target{ip: ip, port: 8554})
		}
	}

	jobs := make(chan target, len(jobsList))
	for _, j := range jobsList {
		jobs <- j
	}
	close(jobs)

	var (
		mu      sync.Mutex
		seen    = make(map[string]bool)
		results = make([]DiscoveredDevice, 0, 8)
		wg      sync.WaitGroup
		dialer  = net.Dialer{Timeout: 250 * time.Millisecond}
	)

	// 48 workers * 250ms covers all 508 /24 RTSP targets (554 & 8554) in ~2.6s worst case.
	const workers = 48
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					return
				}
				addr := fmt.Sprintf("%s:%d", job.ip, job.port)
				conn, err := dialer.DialContext(ctx, "tcp", addr)
				if err != nil {
					continue
				}
				_ = conn.Close()

				mu.Lock()
				if !seen[addr] {
					seen[addr] = true
					results = append(results, DiscoveredDevice{
						IP:       job.ip,
						Port:     job.port,
						Protocol: "RTSP",
						Name:     fmt.Sprintf("IP Camera (%s:%d)", job.ip, job.port),
						RTSPURL:  fmt.Sprintf("rtsp://%s:%d/live/ch00_0", job.ip, job.port),
					})
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return results
}

func detectLANInterfaces() []lanNIC {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]lanNIC, 0, 2)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !IsPrivateLANIPv4(ip4) {
				continue
			}
			out = append(out, lanNIC{
				name:   iface.Name,
				ip:     ip4,
				prefix: fmt.Sprintf("%d.%d.%d", ip4[0], ip4[1], ip4[2]),
			})
		}
	}
	return out
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, skip := range []string{
		"vethernet", "virtual", "wsl", "hyper-v", "docker",
		"vbox", "vmware", "tailscale", "zerotier", "loopback",
		"tun", "tap", "br-", "veth",
	} {
		if strings.Contains(lower, skip) {
			return true
		}
	}
	return false
}

// IsPrivateLANIPv4 returns true for RFC 1918 LAN addresses (192.168.x.x, 10.x.x.x, 172.16-31.x.x).
func IsPrivateLANIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 192 && ip4[1] == 168 ||
		ip4[0] == 10 ||
		(ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31)
}
