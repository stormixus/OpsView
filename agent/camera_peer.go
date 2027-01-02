package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/gorilla/websocket"
	"github.com/opsview/opsview/proto"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type peerKey struct{ watcher, id uint32 }
type cameraPeers struct {
	sync.Mutex
	sessions map[peerKey]context.CancelFunc
}

func newCameraPeers() *cameraPeers {
	return &cameraPeers{sessions: make(map[peerKey]context.CancelFunc)}
}
func (p *cameraPeers) stop(w, id uint32) {
	p.Lock()
	defer p.Unlock()
	for key, cancel := range p.sessions {
		if (w == 0 || key.watcher == w) && (id == 0 || key.id == id) {
			cancel()
		}
	}
}

func (p *cameraPeers) handle(a *Agent, conn *websocket.Conn, body []byte) {
	var s proto.CameraPeer
	if len(body) > 65536 || json.Unmarshal(body, &s) != nil || s.Watcher == 0 {
		return
	}
	if s.Action == "leave" {
		p.stop(s.Watcher, 0)
		return
	}
	if s.ID == 0 {
		return
	}
	if s.Action == "stop" {
		p.stop(s.Watcher, s.ID)
		return
	}
	if s.Action != "offer" || a.survMgr == nil {
		return
	}
	key := peerKey{s.Watcher, s.ID}
	p.Lock()
	if len(p.sessions) >= 36 || p.sessions[key] != nil {
		p.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.sessions[key] = cancel
	p.Unlock()
	go func() {
		defer func() { cancel(); p.Lock(); delete(p.sessions, key); p.Unlock() }()
		reply := proto.CameraPeer{Watcher: s.Watcher, ID: s.ID, Action: "failed"}
		u, err := a.survMgr.peerSource(s.DVR, s.Channel)
		if err == nil {
			err = sendCamera(ctx, u, s.SDP, func(answer string) error {
				reply.Action = "answer"
				reply.SDP = answer
				return a.wsWrite(conn, reply.Message())
			})
		}
		if err != nil && ctx.Err() == nil {
			reply.Action = "failed"
			reply.SDP = ""
			a.wsWrite(conn, reply.Message())
		}
	}()
}

// Never accept network addresses or credentials from a viewer.
func (m *SurveillanceManager) peerSource(id int64, num int) (*base.URL, error) {
	d, err := m.getDVR(id)
	if err != nil {
		return nil, err
	}
	var uri string
	if err = m.db.QueryRow("SELECT rtsp_uri FROM channels WHERE dvr_id=? AND ch_num=? AND enabled=1", id, num).Scan(&uri); err != nil {
		return nil, err
	}
	port := 554
	if d.Protocol == "rtsp" && d.Port > 0 {
		port = d.Port
	}
	u := url.URL{Scheme: "rtsp", Host: net.JoinHostPort(d.Addr, strconv.Itoa(port)), Path: fmt.Sprintf("/Streaming/Channels/%d02", num)}
	if d.Protocol == "dahua" {
		u.Path = "/cam/realmonitor"
		u.RawQuery = fmt.Sprintf("channel=%d&subtype=1", num)
	}
	if uri != "" {
		parsed, err := url.Parse(uri)
		if err != nil || parsed.Scheme != "rtsp" || !strings.EqualFold(parsed.Hostname(), d.Addr) {
			return nil, errors.New("invalid profile")
		}
		u = *parsed
	}
	u.User = url.UserPassword(d.Username, d.Password)
	return base.ParseURL(u.String())
}

func sendCamera(ctx context.Context, u *base.URL, offer string, reply func(string) error) error {
	if strings.Count(offer, "\nm=") != 1 || !strings.Contains(offer, "\nm=video ") {
		return errors.New("video only")
	}
	cfg := webrtc.Configuration{}
	if stun := os.Getenv("OPSVIEW_STUN"); strings.HasPrefix(stun, "stun:") {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: []string{stun}}}
	}
	pc, err := webrtc.NewPeerConnection(cfg)
	if err != nil {
		return err
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan struct{}, 1)
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			select {
			case ready <- struct{}{}:
			default:
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected:
			cancel()
		}
	})
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "camera", "opsview")
	if err != nil {
		return err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return err
	}
	go func() {
		for {
			if _, _, err := sender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-gathered:
	case <-time.After(2 * time.Second):
	}
	if err = reply(pc.LocalDescription().SDP); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
	case <-time.After(10 * time.Second):
		return context.DeadlineExceeded
	}
	return liveSources.watch(ctx, u, track.WriteRTP)
}

func readCamera(ctx context.Context, u *base.URL, publish func([]*rtp.Packet, bool)) error {
	tcp := gortsplib.ProtocolTCP
	c := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &tcp, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second}
	if err := c.Start(); err != nil {
		return err
	}
	defer c.Close()
	desc, _, err := c.Describe(u)
	if err != nil {
		return err
	}
	var h *format.H264
	media := desc.FindFormat(&h)
	if media == nil {
		return errors.New("H.264 unavailable")
	}
	if _, err = c.Setup(desc.BaseURL, media, 0, 0); err != nil {
		return err
	}
	// Some cameras supply parameter sets only in RTSP SDP. WebRTC needs
	// them in-band at an IDR. Repacketize to leave room for SRTP and IPv6.
	dec, err := h.CreateDecoder()
	if err != nil {
		return err
	}
	enc, err := h.CreateEncoder()
	if err != nil {
		return err
	}
	enc.PayloadMaxSize = 1150
	sps, pps := h.SafeParams()
	c.OnPacketRTP(media, h, func(pkt *rtp.Packet) {
		au, err := dec.Decode(pkt)
		if err != nil {
			return
		}
		key, hasSPS, hasPPS := false, false, false
		for _, nal := range au {
			if len(nal) == 0 {
				return
			}
			switch nal[0] & 31 {
			case 5:
				key = true
			case 7:
				sps = append([]byte(nil), nal...)
				hasSPS = true
			case 8:
				hasPPS = true
				pps = append([]byte(nil), nal...)
			}
		}
		if key && !(hasSPS && hasPPS) && len(sps) > 0 && len(pps) > 0 {
			au = append([][]byte{sps, pps}, au...)
		}
		packets, err := enc.Encode(au)
		if err != nil {
			return
		}
		for _, out := range packets {
			out.Timestamp = pkt.Timestamp
		}
		publish(packets, key)
	})
	if _, err = c.Play(nil); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}
