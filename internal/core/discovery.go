/*
 * @file discovery.go
 * @description Auto-discovery kamera IP lokal: LAN-only RTSP port scanner (554/8554, pool max 16 goroutine) untuk menghindari overload adapter virtual Windows/Linux.
 * @functions DiscoverCameras, DiscoveredDevice, IsPrivateLANIPv4
 * @dependencies context, fmt, net, sort, strings, sync, time
 */

package core

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiscoveredDevice represents an IP camera candidate found on the local LAN.
type DiscoveredDevice struct {
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Source      string `json:"source"`
	SuggestedURL string `json:"suggested_rtsp_url"`
}

// DiscoverCameras scans the primary private /24 LAN subnet for open RTSP ports (554, 8554)
// using a bounded pool of 16 goroutines.
func DiscoverCameras(ctx context.Context, timeout time.Duration) []DiscoveredDevice {
	if timeout <= 0 {
		timeout = 3500 * time.Millisecond
	}
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	subnet := detectPrimaryLANPrefix()
	if subnet == "" {
		return []DiscoveredDevice{}
	}

	type target struct {
		ip   string
		port int
	}
	jobs := make(chan target, 512)
	for host := 1; host <= 254; host++ {
		ip := fmt.Sprintf("%s.%d", subnet, host)
		jobs <- target{ip: ip, port: 554}
		jobs <- target{ip: ip, port: 8554}
	}
	close(jobs)

	var (
		mu      sync.Mutex
		seen    = make(map[string]bool)
		results = make([]DiscoveredDevice, 0, 8)
		wg      sync.WaitGroup
		dialer  = net.Dialer{Timeout: 350 * time.Millisecond}
	)

	const workers = 16
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if scanCtx.Err() != nil {
					return
				}
				addr := fmt.Sprintf("%s:%d", job.ip, job.port)
				conn, err := dialer.DialContext(scanCtx, "tcp", addr)
				if err != nil {
					continue
				}
				_ = conn.Close()

				mu.Lock()
				if !seen[addr] {
					seen[addr] = true
					rtspURL := fmt.Sprintf("rtsp://%s/live/ch00_0", job.ip)
					if job.port != 554 {
						rtspURL = fmt.Sprintf("rtsp://%s:%d/live/ch00_0", job.ip, job.port)
					}
					results = append(results, DiscoveredDevice{
						IP:           job.ip,
						Port:         job.port,
						Source:       "rtsp-scan",
						SuggestedURL: rtspURL,
					})
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		if results[i].IP == results[j].IP {
			return results[i].Port < results[j].Port
		}
		return results[i].IP < results[j].IP
	})
	return results
}

func detectPrimaryLANPrefix() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		lowerName := strings.ToLower(iface.Name)
		// Skip common virtual adapters that cause useless socket storms.
		if strings.Contains(lowerName, "wsl") ||
			strings.Contains(lowerName, "hyper-v") ||
			strings.Contains(lowerName, "vethernet") ||
			strings.Contains(lowerName, "docker") ||
			strings.Contains(lowerName, "virtualbox") {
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
			return fmt.Sprintf("%d.%d.%d", ip4[0], ip4[1], ip4[2])
		}
	}
	return ""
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

