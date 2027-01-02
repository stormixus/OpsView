package main

import (
	"bytes"
	"github.com/opsview/opsview/proto"
	"image/jpeg"
)

// Test the linked codecs before Setup commits the update. Never open real
// capture devices, settings, credentials, or network connections in this mode.
func verifyInstallCodecs() bool {
	const n = 128
	var enc tileEncoder
	frame := make([]byte, n*n*4)
	b, err := enc.encode(frame, n*4, n, n)
	if err != nil || enc.fallbacks != 0 {
		return false
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil || img.Bounds().Dx() != n || img.Bounds().Dy() != n {
		return false
	}
	if !bloodTiles {
		return true
	}
	tiles := []proto.Tile{{}}
	return enc.encodeBatch(frame, n*4, n, n, tiles, true) && tiles[0].Codec == proto.CodecZstdRawBGRA && len(tiles[0].Data) > 0
}
