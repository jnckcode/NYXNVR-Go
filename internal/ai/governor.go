/*
 * @file governor.go
 * @description Dynamic Adaptive Load Governor 4-tier (PERFORMANCE, BALANCED, ECO, EMERGENCY_COOLING) dengan hysteresis anti-flapping untuk STB HG680-P.
 * @functions NewLoadGovernor, RecordInference, Metrics, SamplingInterval
 * @dependencies sync, time
 */

package ai

import (
	"sync"
	"time"
)

// GovernorTier matches the 4 operational tiers from NYX NVR v1.2.0.
type GovernorTier string

const (
	TierPerformance      GovernorTier = "PERFORMANCE"
	TierBalanced         GovernorTier = "BALANCED"
	TierEco              GovernorTier = "ECO"
	TierEmergencyCooling GovernorTier = "EMERGENCY_COOLING"
)

// GovernorMetrics reports real-time AI pacing and thermal tier state.
type GovernorMetrics struct {
	Tier              GovernorTier `json:"tier"`
	TierName          string       `json:"tierName"`
	AvgLatencyMs      float64      `json:"avgLatencyMs"`
	SamplingFPS       float64      `json:"samplingFps"`
	SamplingInterval  int64        `json:"samplingIntervalMs"`
	TemperatureC      float64      `json:"temperatureC"`
	TotalInferences   int64        `json:"totalInferences"`
}

// LoadGovernor adapts AI sampling cadence based on rolling inference latency and optional CPU temp.
type LoadGovernor struct {
	mu            sync.RWMutex
	tier          GovernorTier
	samples       []float64
	sampleIdx     int
	sampleCount   int
	lastSwitch    time.Time
	holdDuration  time.Duration
	tempC         float64
	totalInferred int64
}

func NewLoadGovernor() *LoadGovernor {
	return &LoadGovernor{
		tier:         TierPerformance,
		samples:      make([]float64, 10),
		lastSwitch:   time.Now().Add(-10 * time.Second),
		holdDuration: 5 * time.Second,
	}
}

// RecordInference records one Stage 2 inference duration and re-evaluates tier with hysteresis.
func (g *LoadGovernor) RecordInference(dur time.Duration, tempC float64) {
	ms := float64(dur.Microseconds()) / 1000.0
	g.mu.Lock()
	defer g.mu.Unlock()

	g.samples[g.sampleIdx] = ms
	g.sampleIdx = (g.sampleIdx + 1) % len(g.samples)
	if g.sampleCount < len(g.samples) {
		g.sampleCount++
	}
	g.totalInferred++
	if tempC > 0 {
		g.tempC = tempC
	}

	avg := g.avgLocked()
	next := g.targetTierLocked(avg)
	if next != g.tier && time.Since(g.lastSwitch) >= g.holdDuration {
		g.tier = next
		g.lastSwitch = time.Now()
	}
}

// Metrics returns a snapshot of current governor state.
func (g *LoadGovernor) Metrics() GovernorMetrics {
	g.mu.RLock()
	defer g.mu.RUnlock()

	avg := g.avgLocked()
	fps, intervalMs, name := tierParams(g.tier)
	return GovernorMetrics{
		Tier:             g.tier,
		TierName:         name,
		AvgLatencyMs:     avg,
		SamplingFPS:      fps,
		SamplingInterval: intervalMs,
		TemperatureC:     g.tempC,
		TotalInferences:  g.totalInferred,
	}
}

// SamplingInterval returns the minimum delay between Stage 2 inferences.
func (g *LoadGovernor) SamplingInterval() time.Duration {
	m := g.Metrics()
	return time.Duration(m.SamplingInterval) * time.Millisecond
}

func (g *LoadGovernor) avgLocked() float64 {
	if g.sampleCount == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < g.sampleCount; i++ {
		sum += g.samples[i]
	}
	return sum / float64(g.sampleCount)
}

func (g *LoadGovernor) targetTierLocked(avgMs float64) GovernorTier {
	if g.tempC >= 80 {
		return TierEmergencyCooling
	}
	switch {
	case avgMs > 250:
		return TierEco
	case avgMs >= 120:
		return TierBalanced
	default:
		return TierPerformance
	}
}

func tierParams(t GovernorTier) (fps float64, intervalMs int64, name string) {
	switch t {
	case TierEmergencyCooling:
		return 0.25, 4000, "Emergency Cooling"
	case TierEco:
		return 1.0, 1000, "Eco / Potato"
	case TierBalanced:
		return 1.5, 667, "Balanced"
	default:
		return 2.0, 500, "Performance"
	}
}

