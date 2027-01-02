//go:build bloodtile && cgo

package main

/*
#include "ops_tile.h"
*/
import "C"
import (
	"encoding/binary"
	"github.com/opsview/opsview/proto"
)

func (e *tileEncoder) encode(src []byte, pitch, w, h int) ([]byte, error) {
	if e.scratch == nil {
		e.scratch = make([]byte, 65536)
	}
	if len(src) > 0 {
		n := int(C.ops_tile_jpeg((*C.uint8_t)(&e.scratch[0]), C.size_t(len(e.scratch)), (*C.uint8_t)(&src[0]), C.size_t(len(src)), C.uint64_t(pitch), C.uint32_t(w), C.uint32_t(h)))
		if n > 0 && n <= len(e.scratch) {
			return append([]byte(nil), e.scratch[:n]...), nil
		}
	}
	e.fallbacks++
	return e.goJPEG(src, pitch, w, h)
}

// A single caller owns the reusable output buffer. Copy each compressed frame
// before the next call so queued tiles never alias the work area.
func (e *tileEncoder) encodeBatch(src []byte, pitch, w, h int, tiles []proto.Tile, adaptive bool) bool {
	if len(tiles) == 0 || w < 1 || h < 1 || w > 65535 || h > 65535 || pitch < 4*w || pitch > 1<<20 || len(src) < (h-1)*pitch+4*w {
		return false
	}
	var mode C.uint32_t
	if adaptive {
		mode = 1
		if e.congested {
			mode = 2
		}
	}
	const batch = 32
	var coords [batch * 4]byte
	for len(tiles) > 0 {
		n := min(batch, len(tiles))
		for i, t := range tiles[:n] {
			binary.LittleEndian.PutUint16(coords[i*4:], t.TX)
			binary.LittleEndian.PutUint16(coords[i*4+2:], t.TY)
		}
		need := n * (65536 + 128)
		if len(e.scratch) < need {
			e.scratch = make([]byte, need)
		}
		size := int(C.ops_tiles_encode((*C.uint8_t)(&e.scratch[0]), C.size_t(len(e.scratch)), (*C.uint8_t)(&src[0]), C.size_t(len(src)), (*C.uint8_t)(&coords[0]), C.size_t(n*4), C.uint64_t(pitch), C.uint32_t(w), C.uint32_t(h), mode))
		if size <= 0 || size > len(e.scratch) {
			return false
		}
		buf := e.scratch[:size]
		for i := range tiles[:n] {
			if len(buf) < 4 {
				return false
			}
			header := binary.LittleEndian.Uint32(buf)
			length := int(header & 0x7fffffff)
			buf = buf[4:]
			if length < 1 || length > len(buf) {
				return false
			}
			tiles[i].Codec = proto.CodecZstdRawBGRA
			if header>>31 != 0 {
				if !adaptive {
					return false
				}
				tiles[i].Codec = proto.CodecJPEG
			}
			tiles[i].DataLen = uint32(length)
			tiles[i].Data = append([]byte(nil), buf[:length]...)
			buf = buf[length:]
		}
		if len(buf) != 0 {
			return false
		}
		tiles = tiles[n:]
	}
	return true
}

const bloodTiles = true
