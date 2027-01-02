package main

import (
	"bytes"
	"image"
	"image/jpeg"
)

const jpegQuality = 85

// One scratch image per capturer, serialized by CaptureFrame. The JPEG bytes
// belong to the returned tile and must survive subsequent calls.
type tileEncoder struct {
	rgba      image.RGBA
	scratch   []byte
	fallbacks int
	congested bool
}

func (e *tileEncoder) goJPEG(src []byte, pitch, w, h int) ([]byte, error) {
	img := &e.rgba
	size := w * h * 4
	if cap(img.Pix) < size {
		img.Pix = make([]byte, size)
	}
	img.Pix = img.Pix[:size]
	img.Stride = w * 4
	img.Rect = image.Rect(0, 0, w, h)
	for y := 0; y < h; y++ {
		row := src[y*pitch : y*pitch+w*4]
		dst := img.Pix[y*img.Stride : (y+1)*img.Stride]
		for i := 0; i < len(row); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = row[i+2], row[i+1], row[i], 255
		}
	}
	quality := jpegQuality
	if e.congested {
		quality = 68
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
