package main

import (
	"context"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/pion/rtp"
	"sync"
)

// A source is scoped to the exact authenticated, server-selected RTSP URL.
// Never log keys. A viewer joins only after ICE has completed.
type ingestPool struct {
	mu      sync.Mutex
	sources map[string]*cameraSource
	read    func(context.Context, *base.URL, func([]*rtp.Packet, bool)) error
}
type cameraSource struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	subs   map[*cameraSubscriber]struct{}
}
type cameraSubscriber struct {
	frames chan []*rtp.Packet
	ready  bool
}

var liveSources = ingestPool{read: readCamera}

func (p *ingestPool) publish(s *cameraSource, packets []*rtp.Packet, key bool) {
	if len(packets) == 0 {
		return
	}
	// Repacketizers may reference memory owned by the next RTSP callback.
	shared := make([]*rtp.Packet, len(packets))
	for i, pkt := range packets {
		shared[i] = pkt.Clone()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for sub := range s.subs {
		if !sub.ready && !key {
			continue
		}
		select {
		case sub.frames <- shared:
			sub.ready = true
		default:
			// Discard only this viewer's backlog. Re-enter on a whole IDR with SPS/PPS.
			sub.ready = false
			for len(sub.frames) > 0 {
				select {
				case <-sub.frames:
				default:
				}
			}
			if key {
				sub.frames <- shared
				sub.ready = true
			}
		}
	}
}
func (p *ingestPool) watch(ctx context.Context, u *base.URL, write func(*rtp.Packet) error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	key := u.String()
	sub := &cameraSubscriber{frames: make(chan []*rtp.Packet, 8)}
	p.mu.Lock()
	if p.sources == nil {
		p.sources = make(map[string]*cameraSource)
	}
	s := p.sources[key]
	if s == nil {
		parent, cancel := context.WithCancel(context.Background())
		s = &cameraSource{cancel: cancel, done: make(chan struct{}), subs: make(map[*cameraSubscriber]struct{})}
		p.sources[key] = s
		go func() {
			defer cancel()
			err := p.read(parent, u, func(pkts []*rtp.Packet, keyframe bool) { p.publish(s, pkts, keyframe) })
			p.mu.Lock()
			if p.sources[key] == s {
				delete(p.sources, key)
			}
			s.err = err
			close(s.done)
			p.mu.Unlock()
		}()
	}
	s.subs[sub] = struct{}{}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(s.subs, sub)
		if len(s.subs) == 0 {
			if p.sources[key] == s {
				delete(p.sources, key)
			}
			s.cancel()
		}
		p.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return s.err
		case frame := <-sub.frames:
			for _, pkt := range frame {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				copyPacket := *pkt
				if err := write(&copyPacket); err != nil {
					return err
				}
			}
		}
	}
}
