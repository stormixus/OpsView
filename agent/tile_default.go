//go:build !bloodtile || !cgo

package main

import "github.com/opsview/opsview/proto"

const bloodTiles = false

func (e *tileEncoder) encodeBatch([]byte, int, int, int, []proto.Tile, bool) bool { return false }

func (e *tileEncoder) encode(src []byte, pitch, w, h int) ([]byte, error) {
	return e.goJPEG(src, pitch, w, h)
}
