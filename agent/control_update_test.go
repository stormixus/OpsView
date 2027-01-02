package main

import (
	"testing"
	"time"
)

func TestControlUpdate(t *testing.T) {
	a := NewAgent(AgentConfig{})
	a.handleAgentControl([]byte(`{"action":"check-update"}`))
	a.handleAgentControl([]byte(`{"action":"check-update"}`))
	if len(a.updateCheck) != 1 || !waitUpdate(a.stopped, a.updateCheck, nil, time.Now().Add(-time.Hour)) {
		t.Fatal("wake")
	}
	done := make(chan struct{})
	go func() { a.updateCheck <- struct{}{}; close(done) }()
	<-done
	go func() {
		for len(a.updateCheck) > 0 {
			time.Sleep(time.Millisecond)
		}
		close(a.stopped)
	}()
	if waitUpdate(a.stopped, a.updateCheck, nil, time.Now()) {
		t.Fatal("not throttled")
	}
}
func TestPanelSave(t *testing.T) {
	old := Config{PublisherToken: "stub"}
	c := panelAction{Address: "wss://test.invalid/publish", Site: "site", Quality: 1080, Auto: true}
	out, e := c.apply(old)
	if e != nil || out.PublisherToken != old.PublisherToken || !out.AutoStart {
		t.Fatal("token or autostart")
	}
	c.Address = "ws://test.invalid"
	if _, e = c.apply(old); e == nil {
		t.Fatal("plaintext")
	}
}
