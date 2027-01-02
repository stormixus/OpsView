package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"github.com/klauspost/compress/zstd"
	"github.com/opsview/opsview/proto"
	"image"
	"image/draw"
	"image/jpeg"
)

// OVP desktop tiles are incremental. Composite even when the camera tab
// is active, but only transfer pixels while the desktop is visible.
type desktop struct {
	frame []byte
	w, h  int
	z     *zstd.Decoder
}

func (d *desktop) close() {
	if d.z != nil {
		d.z.Close()
	}
}
func (d *desktop) apply(b []byte, full bool) error {
	f, err := proto.DecodeFrameDelta(b)
	if err != nil {
		return err
	}
	w, h, size := int(f.Width), int(f.Height), int(f.TileSize)
	if w < 1 || h < 1 || size < 1 || size > 4096 || w*h > 4096*2160 {
		return errors.New("invalid desktop dimensions")
	}
	if full || w != d.w || h != d.h {
		d.w, d.h = w, h
		d.frame = make([]byte, 8+4*w*h)
		d.frame[0] = 254
		binary.BigEndian.PutUint32(d.frame[2:], uint32(4*w*h))
		binary.BigEndian.PutUint16(d.frame[6:], f.Width)
	}
	img := &image.RGBA{Pix: d.frame[8:], Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	for _, t := range f.Tiles {
		x, y := int(t.TX)*size, int(t.TY)*size
		if x >= w || y >= h {
			continue
		}
		tw, th := min(size, w-x), min(size, h-y)
		switch t.Codec {
		case proto.CodecJPEG:
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(t.Data))
			if err != nil || cfg.Width != tw || cfg.Height != th {
				continue
			}
			tile, err := jpeg.Decode(bytes.NewReader(t.Data))
			if err != nil {
				continue
			}
			draw.Draw(img, image.Rect(x, y, x+tw, y+th), tile, image.Point{}, draw.Src)
		case proto.CodecZstdRawBGRA:
			if d.z == nil {
				d.z, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20), zstd.WithDecodeAllCapLimit(true))
				if err != nil {
					return err
				}
			}
			raw, err := d.z.DecodeAll(t.Data, make([]byte, 0, tw*th*4))
			if err != nil || len(raw) != tw*th*4 {
				continue
			}
			for j := 0; j < th; j++ {
				row := img.Pix[((y+j)*w+x)*4:]
				for i := 0; i < 4*tw; i += 4 {
					k := j*tw*4 + i
					row[i], row[i+1], row[i+2], row[i+3] = raw[k+2], raw[k+1], raw[k], 255
				}
			}
		}
	}
	return nil
}
