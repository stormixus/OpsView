package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/klauspost/compress/zstd"
	"github.com/opsview/opsview/proto"
)

func TestDesktopDelta(t *testing.T) {
	var screen desktop
	defer screen.close()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, img, nil); err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	send := func(x uint16, codec proto.TileCodec, payload []byte) {
		tile := proto.Tile{TX: x, Codec: codec, DataLen: uint32(len(payload)), Data: payload}
		b := proto.EncodeFrameDelta(&proto.FrameDelta{Width: 3, Height: 2, TileSize: 2, TileCount: 1, Tiles: []proto.Tile{tile}})
		if err := screen.apply(b, false); err != nil {
			t.Fatal(err)
		}
	}
	send(0, proto.CodecJPEG, jpegData.Bytes())
	send(1, proto.CodecZstdRawBGRA, z.EncodeAll([]byte{55, 22, 11, 0, 99, 88, 77, 0}, nil))
	if screen.frame[8] < 245 || screen.frame[11] != 255 || !bytes.Equal(screen.frame[16:20], []byte{11, 22, 55, 255}) || screen.frame[28] != 77 {
		t.Fatal(screen.frame)
	}
	if screen.apply([]byte{1, 2}, true) == nil {
		t.Fatal("accepted truncated header")
	}
}

func TestWatchEndpoint(t *testing.T) {
	for _, raw := range []string{"ws://", "ws://name:pass@relay", "ws://server/path", "https://host?pin=secret", "file:///test"} {
		if _, err := watchURL(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for raw, want := range map[string]string{"https://relay": "wss://relay/watch", "ws://127.0.0.1:8080": "ws://127.0.0.1:8080/watch", "relay.net": "wss://relay.net/watch"} {
		u, err := watchURL(raw)
		if err != nil || u.String() != want {
			t.Errorf("%s %v", u, err)
		}
	}
}

func TestNativeWatcher(t *testing.T) {
	payload := proto.EncodeFrameDelta(&proto.FrameDelta{Width: 128, Height: 128, TileSize: 128, TileCount: 1, Tiles: []proto.Tile{{Codec: proto.CodecZstdRawBGRA, DataLen: 3, Data: []byte{9, 7, 5}}}})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/watch" {
			t.Error("unwanted subscription")
			return
		}
		u := websocket.Upgrader{}
		ws, e := u.Upgrade(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer ws.Close()
		for _, kind := range []proto.MessageType{proto.MsgHello, proto.MsgAuth} {
			_, b, e := ws.ReadMessage()
			h, err := proto.DecodeHeader(b)
			if e != nil || err != nil || h.Type != kind {
				t.Error("wrong authentication sequence")
				return
			}
			if kind == proto.MsgAuth {
				var a proto.Auth
				if json.Unmarshal(b[proto.HeaderSize:], &a) != nil || a.Token != "test-pin" {
					t.Error("invalid PIN")
					return
				}
			}
		}
		ws.WriteMessage(2, proto.MarshalMessage(proto.MsgReady, nil))
		b, _ := json.Marshal(proto.SurvConfig{DVRs: []proto.DVRInfo{{ID: 2, Name: "Lab"}}, Channels: []proto.ChannelInfo{{DVRID: 2, ChNum: 3, Enabled: true}, {DVRID: 2, ChNum: 9, Enabled: false}, {DVRID: 2, ChNum: 5, Enabled: true}}})
		ws.WriteMessage(2, proto.MarshalMessage(proto.MsgSurvConfig, b))
		ws.WriteMessage(2, proto.MarshalMessage(proto.MsgFullFrame, payload))
		ws.WriteMessage(2, proto.MarshalMessage(proto.MsgFrameDelta, payload))
	}))
	defer srv.Close()
	var out bytes.Buffer
	v := viewer{output: &output{w: &out}, view: command{DVR: 2, Tab: 0, Page: 1, Count: 1}}
	v.relay, _ = watchURL("ws" + strings.TrimPrefix(srv.URL, "http"))
	readyCount := 0
	v.onReady = func() { readyCount++ }
	v.watch(ctx, nil, "test-pin", filepath.Join(t.TempDir(), "address"))
	if readyCount != 1 || v.onReady != nil {
		t.Fatal("credential save must run once after authentication")
	}
	for _, kind := range []string{"online", "catalog", "grid"} {
		header := out.Next(8)
		if len(header) != 8 || header[0] != 255 {
			t.Fatal("event header")
		}
		b := out.Next(int(binary.BigEndian.Uint32(header[2:])))
		var ev struct {
			Kind    string
			Numbers []int
		}
		if bytes.Contains(b, []byte("test-pin")) || json.Unmarshal(b, &ev) != nil || ev.Kind != kind {
			t.Fatalf("bad event %s", kind)
		}
		if kind == "grid" && (len(ev.Numbers) != 6 || ev.Numbers[0] != 2 || ev.Numbers[5] != 5) {
			t.Fatal(ev.Numbers)
		}
	}
	for _, flag := range []byte{1, 0} {
		header := out.Next(8)
		if len(header) != 8 || header[0] != 252 || header[1] != flag || int(binary.BigEndian.Uint32(header[2:])) != len(payload) || !bytes.Equal(out.Next(len(payload)), payload) {
			t.Fatal("desktop tile pipe lost frame type or payload")
		}
	}
}

func TestRejectedPINDoesNotSave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{}
		ws, e := u.Upgrade(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer ws.Close()
		for i := 0; i < 2; i++ {
			if _, _, e = ws.ReadMessage(); e != nil {
				return
			}
		}
		ws.WriteMessage(2, proto.MarshalMessage(proto.MsgError, nil))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	v := viewer{output: &output{w: &bytes.Buffer{}}, onReady: func() { t.Error("saved rejected credentials") }}
	v.relay, _ = watchURL(srv.URL)
	if err := v.watch(ctx, nil, "test-pin", filepath.Join(t.TempDir(), "address")); err != errAuth {
		t.Fatalf("expected auth rejection, got %v", err)
	}
}

func TestSavedRelayStartup(t *testing.T) {
	s := savedLogin{"wss://cam.example.com:443/watch", "001234"}
	for _, addr := range []string{"", "cam.example.com", s.Address} {
		if s.startupPIN(addr) != s.PIN {
			t.Error("did not resume saved relay")
		}
	}
	for _, addr := range []string{"ws://cam.example.com", "other.example.com", "cam.example.com:8443"} {
		if s.startupPIN(addr) != "" {
			t.Error("auto-login to different relay")
		}
	}
	for _, invalid := range []savedLogin{{}, {s.Address, "bad"}, {"ws://", "123456"}} {
		if invalid.startupPIN("") != "" {
			t.Error("invalid stored login used")
		}
	}
}

func TestViewerCollageTab(t *testing.T) {
	var out bytes.Buffer
	v := viewer{output: &output{w: &out}}
	v.selectView(t.Context(), command{Tab: 3, Count: 16, Mode: 1})
	if v.view.Tab != 3 || !bytes.Contains(out.Bytes(), []byte(`"numbers":[0,0,16,1,3]`)) {
		t.Fatal("collage tab lost on grid refresh")
	}
	v.stop()
}

func TestCatalogPreferredDVR(t *testing.T) {
	var out bytes.Buffer
	v := viewer{output: &output{w: &out}, view: command{Count: 16}}
	v.cfg.DVRs = []proto.DVRInfo{{ID: 1, Name: "HIKVISION DVR2"}, {ID: 4, Name: "Hikvision DVR 1"}}
	v.catalog(t.Context())
	if v.view.DVR != 4 {
		t.Fatal(v.view.DVR)
	}
	v.view.DVR = 1
	v.catalog(t.Context())
	if v.view.DVR != 1 {
		t.Fatal("selection overwritten")
	}
	v.view.DVR = 0
	v.cfg.DVRs = v.cfg.DVRs[:1]
	v.catalog(t.Context())
	if v.view.DVR != 1 {
		t.Fatal("fallback")
	}
	v.stop()
}
