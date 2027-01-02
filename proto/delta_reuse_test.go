package proto

import (
	"bytes"
	"testing"
)

func TestDeltaBuffer(t *testing.T) {
	var wire []byte
	for _, n := range []int{2, 120, 0, 9} {
		d := FrameDelta{Seq: 1, TileCount: uint16(n), Tiles: make([]Tile, n)}
		for i := range d.Tiles {
			d.Tiles[i] = Tile{TX: uint16(i), Codec: CodecJPEG, DataLen: 3, Data: []byte{4, 5, 6}}
		}
		wire = MarshalDelta(wire, &d)
		if !bytes.Equal(wire, MarshalMessage(MsgFrameDelta, EncodeFrameDelta(&d))) {
			t.Fatal(n)
		}
	}
}
func BenchmarkDeltaBuffer(b *testing.B) {
	d := FrameDelta{TileCount: 135, Tiles: make([]Tile, 135)}
	for i := range d.Tiles {
		d.Tiles[i] = Tile{DataLen: 1024, Data: make([]byte, 1024)}
	}
	for _, reuse := range []bool{false, true} {
		b.Run(map[bool]string{true: "reuse", false: "old"}[reuse], func(b *testing.B) {
			var buf []byte
			for range b.N {
				if reuse {
					buf = MarshalDelta(buf, &d)
				} else {
					buf = MarshalMessage(MsgFrameDelta, EncodeFrameDelta(&d))
				}
			}
		})
	}
}
