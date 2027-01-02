package main

import (
	"context"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/pion/rtp"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedCameraIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var opens atomic.Int32
	start := make(chan func([]*rtp.Packet, bool), 2)
	stopped := make(chan struct{}, 2)
	p := ingestPool{read: func(c context.Context, u *base.URL, pub func([]*rtp.Packet, bool)) error {
		opens.Add(1)
		start <- pub
		<-c.Done()
		stopped <- struct{}{}
		return c.Err()
	}}
	u, _ := base.ParseURL("rtsp://localhost/camera")
	slow, stopSlow := context.WithCancel(ctx)
	defer stopSlow()
	got := make(chan byte, 1)
	exited := make(chan error, 2)
	go func() { exited <- p.watch(slow, u, func(*rtp.Packet) error { <-slow.Done(); return slow.Err() }) }()
	var pub func([]*rtp.Packet, bool)
	select {
	case pub = <-start:
	case <-ctx.Done():
		t.Fatal("start")
	}
	go func() { exited <- p.watch(ctx, u, func(pkt *rtp.Packet) error { got <- pkt.Payload[0]; return nil }) }()
	for {
		p.mu.Lock()
		n := len(p.sources[u.String()].subs)
		p.mu.Unlock()
		if n == 2 {
			break
		}
		if ctx.Err() != nil || opens.Load() != 1 {
			t.Fatal("not shared")
		}
		time.Sleep(time.Millisecond)
	}
	for n := 0; n < 80; n++ {
		b := []byte{byte(n)}
		pub([]*rtp.Packet{{Payload: b}}, n%20 == 0)
		b[0] = 255
		select {
		case x := <-got:
			if x != byte(n) {
				t.Fatal(x)
			}
		case <-ctx.Done():
			t.Fatal("slow subscriber blocked other viewer")
		}
		if n == 35 {
			stopSlow()
			<-exited
		}
	}
	if opens.Load() != 1 {
		t.Fatal("duplicate connection")
	}
	cancel()
	<-exited
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("leak")
	}
}
