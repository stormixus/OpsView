package main

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/opsview/opsview/proto"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/webrtc/v4"
)

// Each authenticated watcher owns its own answer table.
type signaling struct {
	pin     string
	pending sync.Map
	send    func([]byte) error
}

var wallID atomic.Uint32
var errICE = errors.New("WebRTC ICE connectivity check failed")
var errNoAnswer = errors.New("no WebRTC signaling answer")

func (s *signaling) answer(p proto.CameraPeer) {
	if f, ok := s.pending.Load(p.ID); ok {
		f.(func(proto.CameraPeer))(p)
	}
}
func (s *signaling) camera(ctx context.Context, dvr int64, channel int, ticket string, write func([]byte) error) error {
	id := wallID.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan string, 1)
	s.pending.Store(id, func(p proto.CameraPeer) {
		if p.Action != "answer" || p.SDP == "" {
			cancel()
			return
		}
		select {
		case answers <- p.SDP:
		default:
		}
	})
	defer s.pending.Delete(id)
	defer s.send(proto.CameraPeer{ID: id, Action: "stop"}.Message())
	var bridge *turnBridge
	if ticket != "" {
		bridge = &turnBridge{ctx: ctx, endpoint: "wss://ops.hotelpos.net/ops-turn/v1/stream", ticket: ticket}
	}
	return receiveCamera(ctx, bridge, func(offer string) {
		if s.send(proto.CameraPeer{ID: id, Action: "offer", DVR: dvr, Channel: channel, SDP: offer}.Message()) != nil {
			cancel()
		}
	}, answers, write)
}

func cameraICEConfig() webrtc.Configuration {
	cfg := webrtc.Configuration{}
	if stun := os.Getenv("OPSVIEW_STUN"); strings.HasPrefix(stun, "stun:") {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: []string{stun}}}
	}
	endpoint := os.Getenv("OPSVIEW_TURN")
	user, password := os.Getenv("OPSVIEW_TURN_USER"), os.Getenv("OPSVIEW_TURN_PASSWORD")
	if user != "" && password != "" && (strings.HasPrefix(endpoint, "turn:") || strings.HasPrefix(endpoint, "turns:")) {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: []string{endpoint}, Username: user, Credential: password})
	}
	return cfg
}

// Pion handles ICE, DTLS and SRTP. Do not unmarshal payloads, buffer
// access units or decode in Go. TrackRemote.Read yields full plaintext RTP.
func receiveCamera(ctx context.Context, bridge *turnBridge, offer func(string), answers <-chan string, write func([]byte) error) error {
	cfg := cameraICEConfig()
	// OpsView agents advertise numeric addresses. Avoid per-tile multicast
	// sockets and link-local IPv6 checks on unrelated tunnels and radios.
	var settings webrtc.SettingEngine
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetIPFilter(func(ip net.IP) bool { return ip.To4() != nil || !ip.IsLinkLocalUnicast() })
	gatherTimeout := 2 * time.Second
	if bridge != nil {
		gatherTimeout = 5 * time.Second
		bridge.configure(&cfg, &settings)
	}
	// Request missing packets before another burst can displace them.
	// Bound retries so an unrecoverable gap cannot flood the uplink.
	media := &webrtc.MediaEngine{}
	if err := media.RegisterDefaultCodecs(); err != nil {
		return err
	}
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptorsWithOptions(media, registry,
		webrtc.WithNackGeneratorOptions(nack.GeneratorInterval(40*time.Millisecond), nack.GeneratorMaxNacksPerPacket(12))); err != nil {
		return err
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(registry)).NewPeerConnection(cfg)
	if err != nil {
		return err
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { pc.Close() })
	defer stop()
	tracks := make(chan *webrtc.TrackRemote, 1)
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if !strings.EqualFold(t.Codec().MimeType, webrtc.MimeTypeH264) {
			cancel()
			return
		}
		select {
		case tracks <- t:
		default:
		}
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateDisconnected {
			cancel()
		}
	})
	tr, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	if err != nil {
		return err
	}
	var codecs []webrtc.RTPCodecParameters
	for _, c := range tr.Receiver().GetParameters().Codecs {
		if strings.EqualFold(c.MimeType, webrtc.MimeTypeH264) && strings.Contains(c.SDPFmtpLine, "packetization-mode=1") {
			codecs = append(codecs, c)
		}
	}
	if len(codecs) == 0 {
		return errors.New("no H.264 packetization-mode 1 codec")
	}
	if err = tr.SetCodecPreferences(codecs); err != nil {
		return err
	}
	local, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(local); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-gathered:
	case <-time.After(gatherTimeout):
	}
	offer(pc.LocalDescription().SDP)
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timeout.C:
		return errNoAnswer
	case sdp := <-answers:
		if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
			return err
		}
	}
	timeout.Reset(10 * time.Second)
	var track *webrtc.TrackRemote
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timeout.C:
		if pc.ICEConnectionState() == webrtc.ICEConnectionStateChecking {
			return errICE
		}
		return context.DeadlineExceeded
	case track = <-tracks:
	}
	buf := make([]byte, 2048)
	for {
		if err = track.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
			return err
		}
		n, _, err := track.Read(buf)
		if err != nil {
			return err
		}
		if err = write(buf[:n]); err != nil {
			return err
		}
	}
}
