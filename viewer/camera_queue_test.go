package main

import (
	"bytes"
	"context"
	"github.com/opsview/opsview/proto"
	"testing"
	"time"
)

func TestNativeBlockedUI(t *testing.T) {
	var qs []*cameraQueue
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	got := make(chan byte, 16)
	for i := 0; i < 16; i++ {
		q := newCameraQueue(t.Context(), func(b []byte) error {
			if b[0] == 0 {
				entered <- struct{}{}
				<-release
			} else {
				got <- b[0]
			}
			return nil
		})
		qs = append(qs, q)
		q.push([]byte{0})
	}
	for range qs {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("pump stalled")
		}
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for range 300 {
			for _, q := range qs {
				q.push([]byte{1})
			}
		}
	}()
	select {
	case <-sent:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("blocked producer")
	}
	time.Sleep(2 * time.Second)
	for _, q := range qs {
		b := []byte{2}
		q.push(b)
		b[0] = 3
	}
	close(release)
	for range qs {
		select {
		case x := <-got:
			if x != 2 {
				t.Fatal("stale frame or aliased buffer", x)
			}
		case <-time.After(time.Second):
			t.Fatal("missing fresh frame")
		}
	}
	for _, q := range qs {
		q.stop()
		if q.push([]byte{1}) == nil {
			t.Fatal("live after stop")
		}
	}
}
func TestNativeRepeatedCatalog(t *testing.T) {
	a := proto.SurvConfig{AgentID: "a", DVRs: []proto.DVRInfo{{ID: 1}}, Channels: []proto.ChannelInfo{{ChNum: 2, Enabled: true}}}
	if !sameCatalog(a, a) {
		t.Fatal("restarted unchanged source")
	}
	b := a
	b.AgentID = "b"
	if sameCatalog(a, b) {
		t.Fatal("cross-agent reuse")
	}
	b = a
	b.Channels = []proto.ChannelInfo{{ChNum: 3, Enabled: true}}
	if sameCatalog(a, b) {
		t.Fatal("new source ignored")
	}
}
func BenchmarkCameraQueue(b *testing.B) {
	q := newCameraQueue(context.Background(), func([]byte) error { return nil })
	defer q.stop()
	pkt := bytes.Repeat([]byte{1}, 1200)
	b.ResetTimer()
	for range b.N {
		q.push(pkt)
	}
}
