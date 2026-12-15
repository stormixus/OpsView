package main

import (
	"encoding/binary"
	"net/http"
	"reflect"
	"time"

	"github.com/gorilla/websocket"
)

const liveGridMaxSubscriptions = 16
const liveGridMaxInflight = 256 << 10

// The dashboard grid shares a single handshake/connection. JSON controls add or
// remove a uint16 slot; binary replies prefix that slot to an unchanged fMP4
// message. The existing per-channel GOP caches and bounded client queues remain
// authoritative. Fullscreen and older clients retain the single-stream route.
type liveGridControl struct {
	Op       string `json:"op"`
	Slot     uint16 `json:"slot"`
	Stream   string `json:"stream,omitempty"`
	Received uint64 `json:"received,omitempty"`
}

type liveGridSubscription struct {
	hub     *survWSHub
	client  *survWSClient
	startup uint8 // remaining startup packets: init, then the first keyframe
}

func (h *Hub) HandleDashboardLiveGridWS(w http.ResponseWriter, r *http.Request) {
	if !h.authedDashboard(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	session := h.sessionByID(r.URL.Query().Get("agent"))
	if session == nil || session.survProxy == nil {
		http.Error(w, "no such agent", http.StatusNotFound)
		return
	}
	h.serveLiveGridWS(w, r, session)
}

// HandleSurvGridWS serves the same multiplexed live-grid WebSocket on the
// /surv/* surface (matching /surv/ws/, /surv/walllayout, /surv/wallorder) so
// desktop viewers can share connections across channels without dashboard cookies.
func (h *Hub) HandleSurvGridWS(w http.ResponseWriter, r *http.Request) {
	agent := r.URL.Query().Get("agent")
	session := h.sessionByID(agent)
	if session == nil && agent == "" {
		session = h.defaultSession()
	}
	if session == nil || session.survProxy == nil {
		http.Error(w, "no such agent", http.StatusNotFound)
		return
	}
	h.serveLiveGridWS(w, r, session)
}

func (h *Hub) serveLiveGridWS(w http.ResponseWriter, r *http.Request, session *agentSession) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	flow := r.URL.Query().Get("flow") == "1"
	controls := make(chan liveGridControl, liveGridMaxSubscriptions)
	done, writerDone := make(chan struct{}), make(chan struct{})
	defer func() {
		close(done)
		conn.Close()
		<-writerDone
	}()
	go func() {
		defer close(writerDone)
		defer conn.Close()
		if flow {
			conn.SetWriteDeadline(time.Now().Add(survWSWriteWait))
			if err := conn.WriteJSON(map[string]any{"op": "flow", "window": liveGridMaxInflight}); err != nil {
				return
			}
		}
		var sent, acknowledged uint64
		canSend := func() bool { return !flow || sent-acknowledged < liveGridMaxInflight }
		subs := make(map[uint16]liveGridSubscription)
		remove := func(slot uint16) {
			if sub, ok := subs[slot]; ok {
				sub.hub.remove(sub.client)
				delete(subs, slot)
			}
		}
		defer func() {
			for slot := range subs {
				remove(slot)
			}
		}()
		apply := func(control liveGridControl) {
			if control.Op == "ack" {
				if control.Received > acknowledged && control.Received <= sent {
					acknowledged = control.Received
				}
				return
			}
			if control.Op == "unsub" {
				remove(control.Slot)
				return
			}
			if _, exists := subs[control.Slot]; !exists && len(subs) >= liveGridMaxSubscriptions {
				return
			}
			remove(control.Slot)
			session.survProxy.mu.RLock()
			entry := session.survProxy.streams[control.Stream]
			var hub *survWSHub
			if entry != nil {
				hub = entry.wsHub
			}
			session.survProxy.mu.RUnlock()
			if hub != nil {
				subs[control.Slot] = liveGridSubscription{hub: hub, client: hub.add(), startup: 2}
			}
		}
		write := func(slot uint16, fragment []byte) error {
			packet := make([]byte, 2+len(fragment))
			binary.BigEndian.PutUint16(packet, slot)
			copy(packet[2:], fragment)
			conn.SetWriteDeadline(time.Now().Add(survWSWriteWait))
			if err := conn.WriteMessage(websocket.BinaryMessage, packet); err != nil {
				return err
			}
			sent += uint64(len(packet))
			return nil
		}
		ping := time.NewTicker(survWSPingPeriod)
		defer ping.Stop()
		for {
			// Apply pending viewport changes before sending old media. Each stream
			// is then selected fairly instead of draining one whole seeded GOP.
			select {
			case control := <-controls:
				apply(control)
				continue
			default:
			}
			// Send ready initialization packets first, then each new channel's
			// first keyframe, before established channels' queued GOP media.
			// hub.add() and deferred seeding both guarantee init/keyframe FIFO.
			prioritized := false
			for phase := uint8(2); phase > 0; phase-- {
				for slot, sub := range subs {
					if sub.startup != phase || !canSend() {
						continue
					}
					select {
					case fragment, ok := <-sub.client.send:
						if !ok {
							remove(slot)
							continue
						}
						sub.startup--
						subs[slot] = sub
						if err := write(slot, fragment); err != nil {
							return
						}
						prioritized = true
					default:
					}
				}
				if prioritized {
					break
				}
			}
			if prioritized {
				continue
			}
			cases := []reflect.SelectCase{
				{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(controls)},
				{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(done)},
				{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(h.done)},
				{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ping.C)},
			}
			slots := make([]uint16, 0, len(subs))
			for slot, sub := range subs {
				if !canSend() {
					break
				}
				slots = append(slots, slot)
				cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(sub.client.send)})
			}
			index, value, ok := reflect.Select(cases)
			switch index {
			case 0:
				apply(value.Interface().(liveGridControl))
			case 1, 2:
				return
			case 3:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(survWSWriteWait)); err != nil {
					return
				}
			default:
				slot := slots[index-4]
				if !ok {
					remove(slot)
					continue
				}
				fragment := value.Interface().([]byte)
				if sub := subs[slot]; sub.startup > 0 {
					sub.startup--
					subs[slot] = sub
				}
				if err := write(slot, fragment); err != nil {
					return
				}
			}
		}
	}()
	conn.SetReadLimit(4096)
	conn.SetReadDeadline(time.Now().Add(survWSPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(survWSPongWait))
	})
	for {
		var control liveGridControl
		if err := conn.ReadJSON(&control); err != nil {
			return
		}
		if control.Op == "ack" {
			if !flow || control.Slot != 0 {
				return
			}
		} else if control.Slot == 0 || (control.Op != "sub" && control.Op != "unsub") {
			return
		}
		if control.Op == "sub" {
			dvr, ch, ok := dvrChOf(control.Stream)
			if !ok || dvr <= 0 || ch <= 0 {
				return
			}
		}
		select {
		case controls <- control:
		case <-writerDone:
			return
		case <-h.done:
			return
		}
	}
}
