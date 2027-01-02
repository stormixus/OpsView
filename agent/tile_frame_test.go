//go:build bloodtile && cgo

package main

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/opsview/opsview/proto"
)

func TestDesktopFrame(t *testing.T) {
	file := os.Getenv("OPSVIEW_TEST_BGRA")
	if file == "" {
		t.Skip("run native/bench/frame.py")
	}
	const pitch = 1920 * 4
	src, err := os.ReadFile(file)
	if err != nil || len(src) != pitch*1080 {
		t.Fatal(err, len(src))
	}
	var enc tileEncoder
	encode := enc.encode
	switch os.Getenv("OPSVIEW_TEST_CODEC") {
	case "legacy":
		encode = legacyTile
	case "reuse":
		encode = enc.goJPEG
	case "blood":
	default:
		t.Fatal("unknown codec")
	}
	count, err := strconv.Atoi(os.Getenv("OPSVIEW_TEST_DIRTY"))
	if err != nil || count < 1 || count > 135 {
		t.Fatal(count)
	}
	samples := make([]int64, 100)
	var size int
	for round := -5; round < len(samples); round++ {
		start := time.Now()
		tiles := make([]proto.Tile, 0, count)
		for i := 0; i < count; i++ {
			idx := (round + 5 + i*37) % 135
			x, y := idx%15, idx/15
			h := min(128, 1080-y*128)
			off := y*128*pitch + x*512
			data, err := encode(src[off:off+(h-1)*pitch+512], pitch, 128, h)
			if err != nil {
				t.Fatal(err)
			}
			tiles = append(tiles, proto.Tile{TX: uint16(x), TY: uint16(y), Codec: proto.CodecJPEG, DataLen: uint32(len(data)), Data: data})
		}
		fd := proto.FrameDelta{Seq: uint32(round + 6), Profile: 1080, Width: 1920, Height: 1080, TileSize: 128, TileCount: uint16(count), Tiles: tiles}
		msg := proto.MarshalMessage(proto.MsgFrameDelta, proto.EncodeFrameDelta(&fd))
		if round >= 0 {
			samples[round] = time.Since(start).Nanoseconds()
			size += len(msg)
		}
		if round == -5 {
			decoded, err := proto.DecodeFrameDelta(msg[proto.HeaderSize:])
			if err != nil || len(decoded.Tiles) != count {
				t.Fatal(err)
			}
			for _, tile := range decoded.Tiles {
				im, err := jpeg.Decode(bytes.NewReader(tile.Data))
				if err != nil || im.Bounds().Dx() != 128 || im.Bounds().Dy() != min(128, 1080-int(tile.TY)*128) {
					t.Fatal("tile decode", err)
				}
			}
		}
	}
	if enc.fallbacks != 0 {
		t.Fatal("fallbacks", enc.fallbacks)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	fmt.Printf("RESULT median_ms=%.3f p95_ms=%.3f bytes=%d fallbacks=%d\n", float64(samples[49])/1e6, float64(samples[94])/1e6, size/len(samples), enc.fallbacks)
}
