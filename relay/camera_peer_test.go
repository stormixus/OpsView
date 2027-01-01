package main

import (
	"encoding/json"
	"github.com/opsview/opsview/proto"
	"testing"
)

func TestCameraPeerIsolation(t *testing.T) {
	a := &Watcher{id: 1, send: make(chan []byte, 1)}
	b := &Watcher{id: 2, send: make(chan []byte, 1)}
	s := &agentSession{watchers: map[*Watcher]struct{}{a: {}, b: {}}}
	offer := proto.CameraPeer{Watcher: b.id, ID: 4, Action: "offer", DVR: 1, Channel: 1, SDP: "video"}
	p, ok := peerRequest(a.id, offer.Message()[proto.HeaderSize:])
	if !ok || p.Watcher != a.id {
		t.Fatal("spoofed watcher")
	}
	p.Action = "answer"
	if _, ok = peerRequest(a.id, p.Message()[proto.HeaderSize:]); ok {
		t.Fatal("viewer sent answer")
	}
	s.peerReply(p.Message()[proto.HeaderSize:])
	if len(b.send) != 0 || len(a.send) != 1 {
		t.Fatal("reply routing")
	}
	var answer proto.CameraPeer
	if json.Unmarshal((<-a.send)[proto.HeaderSize:], &answer) != nil || answer.Watcher != 0 || answer.ID != 4 {
		t.Fatal("invalid reply")
	}
}
