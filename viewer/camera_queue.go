package main

import (
	"context"
	"io"
	"sync"
	"time"
)

// Per-peer FIFO between SRTP and the UI pipe. The producer never waits for
// another channel's write. Keep sequence numbers intact: Blood detects gaps,
// discards incomplete frames and resumes at a clean random access point.
const cameraDepth = 128
const cameraAge = 750 * time.Millisecond

type cameraPacket struct {
	when time.Time
	size int
	data [2056]byte
}
type cameraQueue struct {
	mu          sync.Mutex
	frames      [cameraDepth]cameraPacket
	head, count int
	wake        chan struct{}
	done        chan struct{}
	cancel      context.CancelFunc
	ctx         context.Context
}

func newCameraQueue(parent context.Context, write func([]byte) error) *cameraQueue {
	ctx, cancel := context.WithCancel(parent)
	q := &cameraQueue{ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go q.pump(write)
	return q
}
func (q *cameraQueue) push(b []byte) error {
	if err := q.ctx.Err(); err != nil {
		return err
	}
	if len(b) > len(q.frames[0].data) {
		return io.ErrShortBuffer
	}
	q.mu.Lock()
	if q.count == cameraDepth {
		q.head = (q.head + 1) % cameraDepth
		q.count--
	}
	p := &q.frames[(q.head+q.count)%cameraDepth]
	p.when = time.Now()
	p.size = copy(p.data[:], b)
	q.count++
	signal := q.count == 1
	q.mu.Unlock()
	if signal {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	return nil
}
func (q *cameraQueue) pump(write func([]byte) error) {
	defer close(q.done)
	defer q.cancel()
	var tmp [2056]byte
	for {
		select {
		case <-q.ctx.Done():
			return
		case <-q.wake:
		}
		for q.ctx.Err() == nil {
			q.mu.Lock()
			if q.count == 0 {
				q.mu.Unlock()
				break
			}
			p := &q.frames[q.head]
			q.head = (q.head + 1) % cameraDepth
			q.count--
			if time.Since(p.when) > cameraAge {
				q.mu.Unlock()
				continue
			}
			n := copy(tmp[:], p.data[:p.size])
			q.mu.Unlock()
			if write(tmp[:n]) != nil {
				return
			}
		}
	}
}

// Join before handing the same slot back to fMP4.
func (q *cameraQueue) stop() { q.cancel(); <-q.done }
