//go:build bloodtile && cgo

package main

import (
	"bytes"
	"github.com/klauspost/compress/zstd"
	"github.com/opsview/opsview/proto"
	"image/jpeg"
	"math/rand"
	"testing"
)

func TestZstdDesktop(t *testing.T) {
	const w, h = 1025, 517
	const pitch = w*4 + 104
	src := make([]byte, (h-1)*pitch+w*4)
	rand.New(rand.NewSource(3)).Read(src)
	var enc tileEncoder
	var tiles []proto.Tile
	for y := 0; y*128 < h; y++ {
		for x := 0; x*128 < w; x++ {
			tiles = append(tiles, proto.Tile{TX: uint16(x), TY: uint16(y)})
		}
	}
	if !enc.encodeBatch(src, pitch, w, h, tiles, false) {
		t.Fatal("encode")
	}
	if enc.encodeBatch(src[:len(src)-1], pitch, w, h, tiles, false) || enc.encodeBatch(src, pitch, w, h, []proto.Tile{{TX: 1000}}, false) {
		t.Fatal("accepted invalid frame")
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20), zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	for _, tile := range tiles {
		x, y := 128*int(tile.TX), 128*int(tile.TY)
		stride, rows := 4*min(128, w-x), min(128, h-y)
		raw, err := dec.DecodeAll(tile.Data, make([]byte, 0, stride*rows))
		if err != nil || len(raw) != stride*rows || tile.Codec != proto.CodecZstdRawBGRA {
			t.Fatal(x, y, err)
		}
		for j := 0; j < rows; j++ {
			at := (y+j)*pitch + x*4
			if !bytes.Equal(src[at:at+stride], raw[j*stride:(j+1)*stride]) {
				t.Fatal(x, y, j)
			}
		}
	}
}

func TestAutoReturnsToLossless(t *testing.T) {
	const pitch = 256 * 4
	src := make([]byte, pitch*128)
	enc := tileEncoder{}
	tiles := []proto.Tile{{TX: 0}, {TX: 1}}
	for _, want := range []proto.TileCodec{proto.CodecZstdRawBGRA, proto.CodecJPEG, proto.CodecZstdRawBGRA} {
		clear(src)
		if want == proto.CodecJPEG {
			rng := rand.New(rand.NewSource(7))
			for j := 0; j < 128; j++ {
				rng.Read(src[j*pitch+512 : (j+1)*pitch])
			}
		}
		if !enc.encodeBatch(src, pitch, 256, 128, tiles, true) || tiles[0].Codec != proto.CodecZstdRawBGRA || tiles[1].Codec != want {
			t.Fatalf("expected %d got %d %d", want, tiles[0].Codec, tiles[1].Codec)
		}
		if want == proto.CodecJPEG {
			im, err := jpeg.Decode(bytes.NewReader(tiles[1].Data))
			if err != nil || im.Bounds().Dx() != 128 {
				t.Fatal(err)
			}
		}
	}
}

func TestCongestedTiles(t *testing.T) {
	const pitch = 256 * 4
	src := make([]byte, pitch*128)
	rng := rand.New(rand.NewSource(7))
	for j := 0; j < 128; j++ {
		rng.Read(src[j*pitch+512 : (j+1)*pitch])
	}
	enc := tileEncoder{}
	var normal, lossless []byte
	for i, slow := range []bool{false, true, false} {
		enc.congested = slow
		tiles := []proto.Tile{{TX: 0}, {TX: 1}}
		if !enc.encodeBatch(src, pitch, 256, 128, tiles, true) || tiles[0].Codec != proto.CodecZstdRawBGRA || tiles[1].Codec != proto.CodecJPEG {
			t.Fatal("adaptive codecs")
		}
		blob := tiles[1].Data
		if _, err := jpeg.Decode(bytes.NewReader(blob)); err != nil {
			t.Fatal(err)
		}
		t.Log("congested", slow, "JPEG", len(blob), "lossless", len(tiles[0].Data))
		if i == 0 {
			normal, lossless = blob, tiles[0].Data
			continue
		}
		if !bytes.Equal(tiles[0].Data, lossless) || slow && len(blob) >= len(normal) || !slow && !bytes.Equal(normal, blob) {
			t.Fatal("quality did not adapt or recover")
		}
	}
}
