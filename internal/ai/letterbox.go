/*
 * @file letterbox.go
 * @description Preprocessor letterbox RGB24 -> NCHW float32 [1,3,H,W] dengan buffer arena reusable untuk mencegah GC churn pada STB RAM 2GB.
 * @functions NewLetterboxBuffer, Preprocess
 * @dependencies internal/ai/decoder.go
 */

package ai

// LetterboxBuffer holds a reusable float32 NCHW tensor buffer (e.g., 3*640*640 = ~4.9 MB).
type LetterboxBuffer struct {
	TargetW int
	TargetH int
	Data    []float32
}

func NewLetterboxBuffer(targetW, targetH int) *LetterboxBuffer {
	if targetW <= 0 {
		targetW = 640
	}
	if targetH <= 0 {
		targetH = 640
	}
	return &LetterboxBuffer{
		TargetW: targetW,
		TargetH: targetH,
		Data:    make([]float32, 3*targetW*targetH),
	}
}

// Preprocess resizes an RGB24 frame with aspect-ratio preserving letterboxing (114/255 gray padding)
// into NCHW float32 [0..1] layout inside the pre-allocated Data slice.
func (b *LetterboxBuffer) Preprocess(rgb []byte, srcW, srcH int) LetterboxMeta {
	tw, th := b.TargetW, b.TargetH
	planeSize := tw * th

	// Fill with standard YOLO letterbox gray padding (114 / 255.0).
	const padVal float32 = 114.0 / 255.0
	for i := range b.Data {
		b.Data[i] = padVal
	}

	if srcW <= 0 || srcH <= 0 || len(rgb) < srcW*srcH*3 {
		return LetterboxMeta{InputW: float32(tw), InputH: float32(th), NewW: float32(tw), NewH: float32(th)}
	}

	scaleW := float32(tw) / float32(srcW)
	scaleH := float32(th) / float32(srcH)
	scale := scaleW
	if scaleH < scale {
		scale = scaleH
	}

	newW := int(float32(srcW) * scale)
	newH := int(float32(srcH) * scale)
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	padX := (tw - newW) / 2
	padY := (th - newH) / 2

	const inv255 float32 = 1.0 / 255.0
	for dy := 0; dy < newH; dy++ {
		sy := (dy * srcH) / newH
		dstRow := (padY + dy) * tw
		srcRow := sy * srcW * 3
		for dx := 0; dx < newW; dx++ {
			sx := (dx * srcW) / newW
			p := srcRow + sx*3
			di := dstRow + padX + dx
			b.Data[di] = float32(rgb[p]) * inv255
			b.Data[planeSize+di] = float32(rgb[p+1]) * inv255
			b.Data[2*planeSize+di] = float32(rgb[p+2]) * inv255
		}
	}

	return LetterboxMeta{
		InputW: float32(tw),
		InputH: float32(th),
		PadX:   float32(padX),
		PadY:   float32(padY),
		NewW:   float32(newW),
		NewH:   float32(newH),
	}
}

