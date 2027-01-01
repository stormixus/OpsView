package main

import (
	"context"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"testing"
	"time"
)

type testCamera struct{ stream *gortsplib.ServerStream }

func (s *testCamera) OnDescribe(*gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}
func (s *testCamera) OnSetup(*gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}
func (s *testCamera) OnPlay(*gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func TestDirectCamera(t *testing.T) {
	t.Setenv("OPSVIEW_STUN", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	handler := &testCamera{}
	srv := &gortsplib.Server{RTSPAddress: "127.0.0.1:0", Handler: handler}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	media := &description.Media{Type: description.MediaTypeVideo, Formats: []format.Format{&format.H264{PayloadTyp: 96, PacketizationMode: 1}}}
	handler.stream = &gortsplib.ServerStream{Server: srv, Desc: &description.Session{Medias: []*description.Media{media}}}
	if err := handler.stream.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer handler.stream.Close()
	u, _ := base.ParseURL("rtsp://" + srv.NetListener().Addr().String() + "/camera")
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	received := make(chan *rtp.Packet, 1)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		pkt, _, err := track.ReadRTP()
		if err == nil {
			received <- pkt
		}
	})
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	done := make(chan error, 1)
	go func() {
		done <- sendCamera(ctx, u, pc.LocalDescription().SDP, func(s string) error {
			return pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: s})
		})
	}()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for i := uint16(1); ; i++ {
		select {
		case <-ticker.C:
			pkt := &rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, PayloadType: 96, SequenceNumber: i, Timestamp: uint32(i) * 3600, SSRC: 1234}, Payload: []byte{0x65, 1, 2, 3}}
			if err := handler.stream.WritePacketRTP(media, pkt); err != nil {
				t.Fatal(err)
			}
		case pkt := <-received:
			if len(pkt.Payload) != 4 || pkt.Payload[0] != 0x65 {
				t.Fatal("lost payload")
			}
			cancel()
			select {
			case <-done:
				return
			case <-time.After(3 * time.Second):
				t.Fatal("peer did not close")
			}
		case err := <-done:
			t.Fatalf("peer stopped: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
