package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/opsview/opsview/proto"
)

func watchURL(value string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if !strings.Contains(value, "://") {
		value = "wss://" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/" && u.Path != "/watch") {
		return nil, errors.New("invalid relay address")
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return nil, errors.New("invalid relay protocol")
	}
	u.Path = "/watch"
	return u, nil
}

type viewer struct {
	*output
	local      *CCTVManager
	cfg        proto.SurvConfig
	view       command
	peer       *signaling
	relay      *url.URL
	stop       context.CancelFunc
	startPeers func()
	onReady    func()
}

func (s savedLogin) startupPIN(endpoint string) string {
	if !s.valid() || (endpoint != "" && !s.matches(endpoint)) {
		return ""
	}
	return s.PIN
}

func runViewer(ctx context.Context, cmds <-chan command, o *output) {
	local := NewCCTVManager()
	local.startup(ctx)
	defer local.Shutdown()
	dir := filepath.Dir(local.dbPath)
	o.status(ctx, "compact", fmt.Sprint(compactEnabled(dir)))
	updates := make(chan string, 1)
	go viewerUpdates(ctx, o, updates)
	path := filepath.Join(dir, "relay-url")
	b, _ := os.ReadFile(path)
	endpoint := strings.TrimSpace(string(b))
	var startupPIN string
	if os.Getenv("WATCH_URL") != "" {
		startupPIN = os.Getenv("WATCH_PIN")
		endpoint = os.Getenv("WATCH_URL")
	} else {
		saved, err := loadLogin()
		if err != nil {
			o.status(ctx, "notice", "저장된 PIN을 읽을 수 없습니다")
		}
		startupPIN = saved.startupPIN(endpoint)
		if startupPIN != "" {
			endpoint = saved.Address
		}
		if saved.PIN != "" {
			o.status(ctx, "savedRelay", saved.Address)
		}
	}
	if endpoint == "" {
		endpoint = "ws://127.0.0.1:8080"
	}
	o.status(ctx, "address", endpoint)
	o.status(ctx, "auto", fmt.Sprint(isAutoStartEnabled()))
	var cancel context.CancelFunc
	var controls chan command
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	start := func(c command) {
		if cancel != nil {
			cancel()
		}
		session, stop := context.WithCancel(ctx)
		cancel = stop
		controls = make(chan command, 16)
		v := &viewer{output: o, local: local, view: command{Count: 16, Tab: 1, Mode: 1}}
		if c.Action == "local" {
			go v.localSession(session, controls)
			return
		}
		if c.Action == "stream" {
			go v.singleStream(session, c.Value)
			return
		}
		u, err := watchURL(c.Value)
		if err != nil {
			o.status(ctx, "error", "주소를 확인해 주세요")
			return
		}
		v.relay = u
		if c.Action == "remember" {
			record := savedLogin{c.Value, c.Secret}
			v.onReady = func() {
				if err := record.save(); err != nil {
					o.status(session, "notice", "접속 성공 · PIN 저장 실패")
					return
				}
				o.status(session, "savedRelay", record.Address)
			}
		}
		go v.remoteSession(session, controls, c.Secret, path)
	}
	if startupPIN != "" {
		start(command{Value: endpoint, Secret: startupPIN})
		startupPIN = ""
	}
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-cmds:
			switch c.Action {
			case "forget":
				if err := (savedLogin{}).save(); err != nil {
					o.status(ctx, "notice", "PIN 저장 해제 실패")
					continue
				}
				o.status(ctx, "savedRelay", "")
				o.status(ctx, "notice", "Blood Store에서 PIN을 지웠습니다")
			case "saved":
				saved, err := loadLogin()
				if err != nil {
					o.status(ctx, "error", "저장된 PIN을 읽을 수 없습니다")
					continue
				}
				if !saved.matches(c.Value) {
					o.status(ctx, "error", "저장된 PIN의 서버 주소가 다릅니다")
					continue
				}
				start(command{Action: "remember", Value: saved.Address, Secret: saved.PIN})
			case "remember", "connect", "local", "stream":
				start(c)
			case "disconnect":
				if cancel != nil {
					cancel()
				}
				controls = nil
				o.status(ctx, "offline", "")
			case "auto":
				if setAutoStart(c.Value == "true") != nil {
					o.status(ctx, "notice", "자동 시작 설정 실패")
				}
				o.status(ctx, "auto", fmt.Sprint(isAutoStartEnabled()))
			case "compact":
				if saveCompact(dir, c.Value == "true") != nil {
					o.status(ctx, "notice", "몰입 설정 저장 실패")
				}
			case "update", "install":
				select {
				case updates <- c.Action:
				case <-ctx.Done():
					return
				}

			default:
				select {
				case controls <- c:
				default:
				}
			}
		}
	}
}

func (v *viewer) remoteSession(ctx context.Context, controls <-chan command, pin, path string) {
	for attempt := 0; ctx.Err() == nil; attempt++ {
		v.status(ctx, "connecting", v.relay.Host)
		started := time.Now()
		err := v.watch(ctx, controls, pin, path)
		if time.Since(started) > 30*time.Second {
			attempt = 0
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errAuth) {
			v.status(ctx, "error", "PIN 또는 에이전트 상태를 확인하세요")
			return
		}
		if attempt >= 4 {
			v.status(ctx, "error", "릴레이 연결 실패")
			return
		}
		v.status(ctx, "retry", "연결이 끊겨 다시 시도합니다")
		select {
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		case <-ctx.Done():
			return
		}
	}
}

var errAuth = errors.New("watch authentication failed")

func (v *viewer) watch(parent context.Context, controls <-chan command, pin, path string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	dial := websocket.Dialer{HandshakeTimeout: 6 * time.Second}
	ws, _, err := dial.DialContext(ctx, v.relay.String(), nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { ws.Close() })
	defer stop()
	ws.SetReadLimit(proto.MaxPayloadSize + proto.HeaderSize)
	var mu sync.Mutex
	v.peer = &signaling{pin: pin, send: func(b []byte) error {
		mu.Lock()
		defer mu.Unlock()
		ws.SetWriteDeadline(time.Now().Add(4 * time.Second))
		return ws.WriteMessage(websocket.BinaryMessage, b)
	}}
	for _, m := range []struct {
		t    proto.MessageType
		data any
	}{
		{proto.MsgHello, proto.Hello{Role: "watcher", Client: "opsview-viewer", ClientVersion: Version, Supports: []string{"zstd"}}},
		{proto.MsgAuth, proto.Auth{Token: pin}},
	} {
		b, _ := json.Marshal(m.data)
		if err = v.peer.send(proto.MarshalMessage(m.t, b)); err != nil {
			return err
		}
	}
	ws.SetReadDeadline(time.Now().Add(8 * time.Second))
	input := make(chan []byte, 4)
	go func() {
		defer close(input)
		for {
			_, b, e := ws.ReadMessage()
			if e != nil {
				return
			}
			ws.SetReadDeadline(time.Time{})
			select {
			case input <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() {
		if v.stop != nil {
			v.stop()
		}
	}()
	ready := false
	haveCatalog := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case c := <-controls:
			if ready && c.Action == "view" {
				prev := v.view
				if prev.Tab != 0 && c.Tab != 0 && prev.DVR == c.DVR && prev.Page == c.Page && prev.Count == c.Count &&
					(prev.Mode == c.Mode || (prev.Mode == 1 && c.Mode == 0 && v.startPeers != nil)) {
					v.view = c
					if prev.Mode != c.Mode {
						v.startPeers()
					}
				} else {
					v.selectView(ctx, c)
				}
			}
		case data, ok := <-input:
			if !ok {
				return errors.New("watch closed")
			}
			h, e := proto.DecodeHeader(data)
			if e != nil || int(h.PayloadLen) != len(data)-proto.HeaderSize {
				continue
			}
			b := data[proto.HeaderSize:]
			if !ready && h.Type != proto.MsgReady {
				return errAuth
			}
			switch h.Type {
			case proto.MsgReady:
				ready = true
				os.WriteFile(path, []byte(v.relay.String()), 0600)
				v.status(ctx, "online", v.relay.Host)
				if v.onReady != nil && ctx.Err() == nil {
					v.onReady()
					v.onReady = nil
				}
			case proto.MsgSurvConfig:
				var cfg proto.SurvConfig
				if json.Unmarshal(b, &cfg) == nil {
					// A publisher reconnect broadcasts the catalog again, even
					// when the active camera sources and layout did not change.
					// Always reinitialize on a new watcher session.
					if haveCatalog && sameCatalog(v.cfg, cfg) {
						continue
					}
					haveCatalog = true
					v.cfg = cfg
					v.catalog(ctx)
				}
			case proto.MsgCameraPeer:
				var p proto.CameraPeer
				if len(b) <= 65536 && json.Unmarshal(b, &p) == nil {
					v.peer.answer(p)
				}
			case proto.MsgFullFrame, proto.MsgFrameDelta:
				if len(b) < proto.FrameDeltaHeaderSize {
					continue
				}
				// Each ReadMessage owns its buffer. Reuse the last eight bytes
				// of its OVP header for the native pipe without copying tiles.
				frame := data[proto.HeaderSize-8:]
				frame[0], frame[1], frame[6], frame[7] = 252, 0, 0, 0
				if h.Type == proto.MsgFullFrame {
					frame[1] = 1
				}
				binary.BigEndian.PutUint32(frame[2:], uint32(len(b)))
				if err := v.write(ctx, frame); err != nil {
					return err
				}
			case proto.MsgError:
				return errAuth
			}
		}
	}
}

func (v *viewer) catalog(ctx context.Context) {
	var ids []int
	var names []string
	found := false
	var preferred int64
	for _, d := range v.cfg.DVRs {
		if d.ID <= 0 {
			continue
		}
		ids = append(ids, int(d.ID))
		name := d.Name
		if name == "" {
			name = fmt.Sprintf("DVR %d", d.ID)
		}
		names = append(names, name)
		if preferred == 0 && strings.EqualFold(strings.Join(strings.Fields(name), ""), "HIKVISIONDVR1") {
			preferred = d.ID
		}
		found = found || d.ID == v.view.DVR
	}
	if len(ids) == 0 {
		v.view.DVR = 0
	}
	if !found && len(ids) > 0 {
		v.view.DVR = int64(ids[0])
		if preferred != 0 {
			v.view.DVR = preferred
		}
		v.view.Page = 0
	}
	v.event(ctx, "catalog", "", ids, names)
	v.selectView(ctx, v.view)
}
func (v *viewer) selectView(parent context.Context, c command) {
	if c.Count < 1 || c.Count > 36 || c.Page < 0 || c.Page > 65535 || c.Mode < 0 || c.Mode > 2 || c.Tab < 0 || c.Tab > 3 {
		return
	}
	if v.stop != nil {
		v.stop()
	}
	ctx, cancel := context.WithCancel(parent)
	v.stop = cancel
	v.startPeers = nil
	var list []proto.ChannelInfo
	for _, ch := range v.cfg.Channels {
		if ch.DVRID == c.DVR && ch.Enabled && ch.ChNum > 0 && ch.ChNum <= 65535 {
			list = append(list, ch)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
	if c.Page*c.Count >= len(list) {
		c.Page = 0
	}
	v.view = c
	start := c.Page * c.Count
	var channels []int
	var names []string
	for _, ch := range list[start:min(len(list), start+c.Count)] {
		channels = append(channels, ch.ChNum)
		names = append(names, ch.Name)
	}
	progress := new(wallProgress)
	v.mu.Lock()
	if ctx.Err() == nil {
		v.progress.Store(progress)
	}
	v.mu.Unlock()
	v.event(ctx, "grid", fmt.Sprint(c.DVR), append([]int{len(list), c.Page, c.Count, c.Mode, c.Tab}, channels...), names)
	if c.Tab == 0 || len(channels) == 0 {
		return
	}
	write := func(frame []byte) error { return v.write(ctx, frame) }
	if v.relay == nil {
		d, err := v.local.getDVR(c.DVR)
		if err != nil {
			return
		}
		for i, n := range channels {
			go v.streamLocal(ctx, d, n, i, len(channels), write)
		}
		return
	}
	u := *v.relay
	u.Path = "/surv/grid-ws"
	u.RawQuery = url.Values{"agent": {v.cfg.AgentID}}.Encode()
	endpoint := u.String()
	if c.Mode == 2 {
		agent := v.cfg.AgentID
		for i := range channels {
			go func() {
				streamHLS(ctx, u, agent, c.DVR, channels[i], i, len(channels), write)
				followGrid(ctx, endpoint, c.DVR, channels, i, i+1, write)
			}()
		}
		return
	}

	// A WS -> WebRTC selection keeps the existing subscriptions and decoders live.
	peer := v.peer
	var slots [36]gridSlot
	preview := func(frame []byte) error {
		return slots[frame[0]].preview(frame, write)
	}
	v.startPeers = func() {
		ticket := gridTicket(v.relay, v.cfg.AgentID, peer.pin)
		for i, channel := range channels {
			go func() {
				slot := &slots[i]
				q := newCameraQueue(ctx, func(frame []byte) error {
					slot.takeOver()
					return write(frame)
				})
				err := peer.camera(q.ctx, c.DVR, channel, ticket(ctx), progress.rtpWriter(i, channels, q.push))
				q.stop()
				if ctx.Err() != nil {
					return
				}
				reason := "failed"
				if errors.Is(err, errNoAnswer) {
					reason = "unanswered"
				} else if errors.Is(err, errICE) {
					reason = "ice"
				}
				v.event(ctx, "peerEnd", reason, []int{i}, nil)
				if slot.taken {
					// This slot left the shared preview. Restart it with a fresh fMP4 init.
					followGrid(ctx, endpoint, c.DVR, channels, i, i+1, write)
				}
			}()
		}
	}
	startGrid(ctx, endpoint, c.DVR, channels, preview)
	if c.Mode == 0 {
		v.startPeers()
	}
}

func sameCatalog(a, b proto.SurvConfig) bool {
	return a.AgentID == b.AgentID && slices.Equal(a.DVRs, b.DVRs) && slices.Equal(a.Channels, b.Channels)
}
