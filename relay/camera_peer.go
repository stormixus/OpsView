package main

import (
	"encoding/json"
	"github.com/opsview/opsview/proto"
)

func peerRequest(id uint32, body []byte) (proto.CameraPeer, bool) {
	var p proto.CameraPeer
	if len(body) > 65536 || json.Unmarshal(body, &p) != nil || p.ID == 0 {
		return p, false
	}
	p.Watcher = id
	return p, p.Action == "stop" || (p.Action == "offer" && p.DVR > 0 && p.Channel > 0 && p.SDP != "")
}

func (s *agentSession) peerReply(body []byte) {
	var p proto.CameraPeer
	if len(body) > 65536 || json.Unmarshal(body, &p) != nil || (p.Action != "answer" && p.Action != "failed") {
		return
	}
	s.routePeerReply(p)
}

func (s *agentSession) routePeerReply(p proto.CameraPeer) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for w := range s.watchers {
		if w.id != p.Watcher {
			continue
		}
		p.Watcher = 0
		select {
		case w.send <- p.Message():
		default:
		}
		return
	}
}
