package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestNativeGridFrame(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		var req struct {
			Slot       int
			Stream, Op string
		}
		if err = ws.ReadJSON(&req); err != nil || req.Slot != 17 || req.Stream != "dvr2_ch9" || req.Op != "sub" {
			t.Errorf("subscription %+v %v", req, err)
			return
		}
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, 17, 1, 2, 3})
	}))
	defer srv.Close()
	channels := make([]int, 17)
	channels[16] = 9
	stop := errors.New("done")
	err := readGrid(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), 2, channels, 16, 17, func(frame []byte) error {
		if !bytes.Equal(frame, []byte{16, 17, 0, 0, 0, 3, 0, 9, 1, 2, 3}) {
			t.Errorf("bad pipe frame %v", frame)
		}
		return stop
	})
	if err != stop {
		t.Fatal(err)
	}
}

func TestNativePeerLeavesSharedGrid(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		var req struct {
			Slot int
			Op   string
		}
		for i := 1; i <= 2; i++ {
			if err := ws.ReadJSON(&req); err != nil || req.Slot != i || req.Op != "sub" {
				t.Errorf("subscribe %+v %v", req, err)
				return
			}
		}
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 1})
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 2})
		if err := ws.ReadJSON(&req); err != nil || req.Slot != 1 || req.Op != "unsub" {
			t.Errorf("unsubscribe %+v %v", req, err)
			return
		}
		// A queued fragment from the old subscription cannot overwrite the RTP decoder.
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 3})
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, 2, 4})
	}))
	defer srv.Close()
	var slots [2]gridSlot
	var got []byte
	stop := errors.New("done")
	err := readGrid(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), 1, []int{7, 9}, 0, 2, func(frame []byte) error {
		slot := &slots[frame[0]]
		if frame[8] == 2 {
			slot.takeOver()
		}
		return slot.preview(frame, func(f []byte) error {
			got = append(got, f[8])
			if f[0] == 1 {
				return stop
			}
			return nil
		})
	})
	if err != stop || !bytes.Equal(got, []byte{1, 4}) {
		t.Fatalf("frames %v: %v", got, err)
	}
}

func TestNativeGridRetriesOnlySilentSlot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		ws.SetReadDeadline(time.Now().Add(9 * time.Second))
		var req struct {
			Slot       int
			Stream, Op string
		}
		for i := 1; i <= 2; i++ {
			if err := ws.ReadJSON(&req); err != nil || req.Slot != i {
				t.Errorf("initial sub %v %v", req, err)
				return
			}
		}
		done := make(chan struct{})
		defer close(done)
		go func() {
			tick := time.NewTicker(150 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					if ws.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 42}) != nil {
						return
					}
				}
			}
		}()
		if err := ws.ReadJSON(&req); err != nil || req.Op != "sub" || req.Slot != 2 || req.Stream != "dvr2_ch9" {
			t.Errorf("missing retry for late camera: %+v %v", req, err)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	readGrid(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), 2, []int{7, 9}, 0, 2, func([]byte) error { return nil })
}

func TestNativeGridStalledGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := websocket.Upgrader{}
		ws, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		var req struct{ Slot int }
		if ws.ReadJSON(&req) != nil {
			return
		}
		if req.Slot == 1 {
			<-ctx.Done()
			return
		}
		ws.WriteMessage(websocket.BinaryMessage, []byte{0, byte(req.Slot), 1})
		<-ctx.Done()
	}))
	defer srv.Close()
	defer cancel()
	got := make(chan byte, 4)
	startGrid(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), 1, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, func(frame []byte) error {
		select {
		case got <- frame[0]:
		case <-ctx.Done():
		}
		return nil
	})
	seen := map[byte]bool{}
	for !seen[4] || !seen[8] {
		select {
		case slot := <-got:
			seen[slot] = true
		case <-ctx.Done():
			t.Fatal("healthy channels blocked", seen)
		}
	}
}
