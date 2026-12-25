/*
 * @file snapshot.go
 * @description Encoder JPEG pure-Go (stdlib image/jpeg) untuk menyimpan frame RGB24 hasil deteksi AI ke storage/snapshots/ tanpa dependency eksternal.
 * @functions SaveRGB24JPEG
 * @dependencies fmt, image, image/jpeg, os, path/filepath
 */

package ai

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
)

// SaveRGB24JPEG encodes a packed RGB24 buffer (width*height*3 bytes) as a JPEG file.
func SaveRGB24JPEG(dstPath string, rgb []byte, width, height, quality int) error {
	if width <= 0 || height <= 0 || len(rgb) < width*height*3 {
		return fmt.Errorf("invalid RGB24 frame: %dx%d len=%d", width, height, len(rgb))
	}
	if quality <= 0 || quality > 100 {
		quality = 80
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	src := 0
	for y := 0; y < height; y++ {
		row := y * img.Stride
		for x := 0; x < width; x++ {
			off := row + x*4
			img.Pix[off] = rgb[src]
			img.Pix[off+1] = rgb[src+1]
			img.Pix[off+2] = rgb[src+2]
			img.Pix[off+3] = 255
			src += 3
		}
	}

	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: quality}); err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return f.Close()
}

