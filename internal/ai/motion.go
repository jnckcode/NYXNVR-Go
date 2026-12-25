/*
 * @file motion.go
 * @description Stage 1 MotionFilter ringan: downscale internal RGB24 640x360 ke grayscale 160x90, pixel differencing, dan ROI Polygon Mask.
 * @functions NewMotionFilter, Detect, ParseROIPolygon, PointInPolygon
 * @dependencies encoding/json, sync
 */

package ai

import (
	"encoding/json"
	"sync"
)

// Point represents a normalized ROI vertex in [0..1] coordinate space.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type camMotionState struct {
	prev []byte
	cur  []byte
}

// MotionFilter performs ultra-lightweight pixel differencing on downscaled grayscale frames.
type MotionFilter struct {
	targetW      int
	targetH      int
	pixelDelta   int     // minimum grayscale difference [0..255] to count a pixel as changed
	ratioThresh  float64 // fraction of ROI pixels changed [0..1] to flag motion
	mu           sync.Mutex
	states       map[string]*camMotionState
}

func NewMotionFilter(targetW, targetH int) *MotionFilter {
	if targetW <= 0 {
		targetW = 160
	}
	if targetH <= 0 {
		targetH = 90
	}
	return &MotionFilter{
		targetW:     targetW,
		targetH:     targetH,
		pixelDelta:  18,
		ratioThresh: 0.008, // 0.8% changed pixels catches distant people/objects reliably on 640x360
		states:      make(map[string]*camMotionState),
	}
}

// Detect returns (hasMotion, changedRatio) for a camera's raw RGB24 frame.
// Reuses per-camera grayscale buffers to prevent GC churn on 2GB RAM STBs.
func (f *MotionFilter) Detect(cameraID string, rgb []byte, width, height int, roi []Point) (bool, float64) {
	if width <= 0 || height <= 0 || len(rgb) < width*height*3 {
		return false, 0
	}

	f.mu.Lock()
	st, ok := f.states[cameraID]
	size := f.targetW * f.targetH
	if !ok || len(st.cur) != size {
		st = &camMotionState{
			prev: make([]byte, size),
			cur:  make([]byte, size),
		}
		f.states[cameraID] = st
	}
	f.mu.Unlock()

	// Downscale RGB24 -> grayscale using integer luminance approximation: (77R + 150G + 29B) >> 8
	for ty := 0; ty < f.targetH; ty++ {
		sy := (ty * height) / f.targetH
		rowOff := ty * f.targetW
		srcRowOff := sy * width * 3
		for tx := 0; tx < f.targetW; tx++ {
			sx := (tx * width) / f.targetW
			p := srcRowOff + sx*3
			r := int(rgb[p])
			g := int(rgb[p+1])
			b := int(rgb[p+2])
			st.cur[rowOff+tx] = byte((77*r + 150*g + 29*b) >> 8)
		}
	}

	// First frame initializes baseline without false alarm.
	if !ok {
		copy(st.prev, st.cur)
		return false, 0
	}

	totalChecked := 0
	changed := 0
	hasROI := len(roi) >= 3

	for ty := 0; ty < f.targetH; ty++ {
		ny := (float64(ty) + 0.5) / float64(f.targetH)
		rowOff := ty * f.targetW
		for tx := 0; tx < f.targetW; tx++ {
			if hasROI {
				nx := (float64(tx) + 0.5) / float64(f.targetW)
				if !PointInPolygon(nx, ny, roi) {
					continue
				}
			}
			totalChecked++
			diff := int(st.cur[rowOff+tx]) - int(st.prev[rowOff+tx])
			if diff < 0 {
				diff = -diff
			}
			if diff >= f.pixelDelta {
				changed++
			}
		}
	}

	// Swap prev/cur with zero allocation.
	st.prev, st.cur = st.cur, st.prev

	if totalChecked == 0 {
		return false, 0
	}
	ratio := float64(changed) / float64(totalChecked)
	return ratio >= f.ratioThresh, ratio
}

// Reset drops cached baseline buffers for a removed/restarted camera.
func (f *MotionFilter) Reset(cameraID string) {
	f.mu.Lock()
	delete(f.states, cameraID)
	f.mu.Unlock()
}

// ParseROIPolygon parses either a JSON array of points or legacy { "points": [...] } format.
func ParseROIPolygon(raw string) []Point {
	if raw == "" {
		return nil
	}
	var pts []Point
	if err := json.Unmarshal([]byte(raw), &pts); err == nil && len(pts) >= 3 {
		return pts
	}
	var wrapped struct {
		Points []Point `json:"points"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err == nil && len(wrapped.Points) >= 3 {
		return wrapped.Points
	}
	return nil
}

// PointInPolygon uses ray casting in normalized [0..1] coordinates.
func PointInPolygon(x, y float64, poly []Point) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i].X, poly[i].Y
		xj, yj := poly[j].X, poly[j].Y
		intersect := ((yi > y) != (yj > y)) &&
			(x < (xj-xi)*(y-yi)/(yj-yi+1e-12)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}

