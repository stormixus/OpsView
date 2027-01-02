package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math/rand"
	"os"
	"testing"
	"time"
)

func encodeTileJPEG(bgra []byte, w, h int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h)) // stride = 4*w, matches the packed tile
	dst := img.Pix
	n := w * h * 4
	if n > len(bgra) {
		n = len(bgra)
	}
	for i := 0; i+3 < n; i += 4 {
		dst[i+0] = bgra[i+2] // R <- B-position (DXGI is BGRA)
		dst[i+1] = bgra[i+1] // G
		dst[i+2] = bgra[i+0] // B <- R-position
		dst[i+3] = 0xFF      // opaque (JPEG ignores alpha)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func legacyTile(src []byte, pitch, w, h int) ([]byte, error) {
	raw := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		copy(raw[y*w*4:(y+1)*w*4], src[y*pitch:y*pitch+w*4])
	}
	return encodeTileJPEG(raw, w, h)
}
func TestTileEquivalence(t *testing.T) {
	var enc tileEncoder
	src := make([]byte, 576*128)
	rand.New(rand.NewSource(18)).Read(src)
	var prev, ref []byte
	for _, size := range [][2]int{{128, 128}, {33, 1}, {128, 56}, {1, 128}, {1, 1}, {128, 128}} {
		w, h := size[0], size[1]
		want, err := legacyTile(src, 576, w, h)
		if err != nil {
			t.Fatal(err)
		}
		got, err := enc.goJPEG(src[:(h-1)*576+w*4], 576, w, h)
		if err != nil || !bytes.Equal(got, want) || !bytes.Equal(prev, ref) {
			t.Fatal(size, err)
		}
		prev, ref = got, want
	}
}
func BenchmarkTile128(b *testing.B) {
	src := make([]byte, 576*128)
	rand.New(rand.NewSource(18)).Read(src)
	for _, style := range []string{"legacy", "reuse"} {
		b.Run(style, func(b *testing.B) {
			var enc tileEncoder
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if style == "legacy" {
					_, err = legacyTile(src, 576, 128, 128)
				} else {
					_, err = enc.goJPEG(src, 576, 128, 128)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

var tileMode = flag.String("tile-mode", "", "compare legacy or reuse with the native encoder")

func TestTileProbe(t *testing.T) {
	if *tileMode == "" {
		t.Skip("run native/bench/compare.py")
	}
	src, err := io.ReadAll(io.LimitReader(os.Stdin, 73729))
	if len(src) != 73728 || err != nil {
		t.Fatal(len(src), err)
	}
	var enc tileEncoder
	var last []byte
	for round := 0; round < 6; round++ {
		start := time.Now()
		total := 0
		for i := 0; i < 600; i++ {
			if *tileMode == "legacy" {
				last, err = legacyTile(src, 576, 128, 128)
			} else {
				last, err = enc.goJPEG(src, 576, 128, 128)
			}
			if err != nil {
				t.Fatal(err)
			}
			total += len(last)
		}
		ns := time.Since(start).Nanoseconds() / 600
		if round > 0 {
			fmt.Fprintln(os.Stderr, ns, total/600)
		}
	}
	if _, err := os.Stdout.Write(last); err != nil {
		t.Fatal(err)
	}
}
