package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Blood reports successful image uploads. A connected but undecodable
// peer should fall back just like a failed transport.
type wallProgress [36]atomic.Int64

func (p *wallProgress) Write(slots []byte) (int, error) {
	for _, slot := range slots {
		if slot >= 128 {
			slot -= 128
		}
		if int(slot) < len(p) {
			p[slot].Store(time.Now().UnixMilli())
		}
	}
	return len(slots), nil
}

// Serialize the last fMP4 write with the first RTP packet for each decoder.
type gridSlot struct {
	mu    sync.Mutex
	taken bool
}

var errTaken = errors.New("slot switched to RTP")

func (s *gridSlot) preview(frame []byte, write func([]byte) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken {
		return errTaken
	}
	return write(frame)
}

func (s *gridSlot) takeOver() {
	s.mu.Lock()
	s.taken = true
	s.mu.Unlock()
}

func followGrid(ctx context.Context, endpoint string, dvr int64, channels []int, first, end int, write func([]byte) error) {
	for ctx.Err() == nil {
		if readGrid(ctx, endpoint, dvr, channels, first, end, write) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func readGrid(ctx context.Context, endpoint string, dvr int64, channels []int, first, end int, write func([]byte) error) error {
	dial := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	ws, _, err := dial.DialContext(ctx, endpoint, nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	ws.SetReadLimit(16<<20 + 2)
	var last [36]time.Time
	subscribe := func(i int) error {
		last[i] = time.Now()
		ws.SetWriteDeadline(last[i].Add(4 * time.Second))
		return ws.WriteJSON(map[string]any{"op": "sub", "slot": i + 1, "stream": fmt.Sprintf("dvr%d_ch%d", dvr, channels[i])})
	}
	for i := first; i < end; i++ {
		if err = subscribe(i); err != nil {
			return err
		}
	}
	var removed [36]bool
	active := end - first
	nextCheck := time.Now().Add(4 * time.Second)
	for {
		ws.SetReadDeadline(time.Now().Add(12 * time.Second))
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return err
		}
		if kind != websocket.BinaryMessage || len(data) <= 2 {
			return io.ErrUnexpectedEOF
		}
		i := int(binary.BigEndian.Uint16(data)) - 1
		if i < first || i >= end {
			return errors.New("invalid camera slot")
		}
		// After a relay restart some RTSP sources may not exist at subscribe time.
		// Healthy siblings keep the shared socket alive, so retry silent slots separately.
		now := time.Now()
		last[i] = now
		if !now.Before(nextCheck) {
			nextCheck = now.Add(time.Second)
			for j := first; j < end; j++ {
				if !removed[j] && now.Sub(last[j]) >= 4*time.Second {
					if err = subscribe(j); err != nil {
						return err
					}
				}
			}
		}
		if removed[i] {
			continue
		}
		frame := make([]byte, len(data)+6)
		frame[0], frame[1] = byte(i), byte(len(channels))
		binary.BigEndian.PutUint32(frame[2:], uint32(len(data)-2))
		binary.BigEndian.PutUint16(frame[6:], uint16(channels[i]))
		copy(frame[8:], data[2:])
		if err = write(frame); err == errTaken {
			removed[i] = true
			active--
			if active == 0 {
				return nil
			}
			ws.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if err = ws.WriteJSON(map[string]any{"op": "unsub", "slot": i + 1}); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
}

// Bit 7 distinguishes RTP from the existing fMP4 framing. One reusable
// buffer per peer. The write callback consumes it before returning.
func (p *wallProgress) rtpWriter(slot int, channels []int, write func([]byte) error) func([]byte) error {
	frame := make([]byte, 8+2048)
	frame[0], frame[1] = byte(slot)|0x80, byte(len(channels))
	binary.BigEndian.PutUint16(frame[6:], uint16(channels[slot]))
	return func(packet []byte) error {
		now := time.Now().UnixMilli()
		p[slot].CompareAndSwap(0, now)
		if now-p[slot].Load() > 10000 {
			return errors.New("no native image")
		}
		binary.BigEndian.PutUint32(frame[2:], uint32(len(packet)))
		copy(frame[8:], packet)
		return write(frame[:8+len(packet)])
	}
}

// Bound TCP head-of-line blocking to four cameras on a lossy WAN link.
func startGrid(ctx context.Context, endpoint string, dvr int64, channels []int, write func([]byte) error) {
	const group = 4
	for i := 0; i < len(channels); i += group {
		go followGrid(ctx, endpoint, dvr, channels, i, min(i+group, len(channels)), write)
	}
}
