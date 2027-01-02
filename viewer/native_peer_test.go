package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// Convert the first synthetic keyframe to Annex B for the test sender only.
func testKeyframe(t *testing.T) []byte {
	data, err := os.ReadFile("media/testdata/relay.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	add := func(n []byte) { out = append(out, 0, 0, 0, 1); out = append(out, n...) }
	cfg := data[bytes.Index(data, []byte("avcC"))+4:]
	s := int(binary.BigEndian.Uint16(cfg[6:]))
	add(cfg[8 : 8+s])
	p := int(binary.BigEndian.Uint16(cfg[9+s:]))
	add(cfg[11+s : 11+s+p])
	at := bytes.Index(data, []byte("mdat")) - 4
	payload := data[at+8 : at+int(binary.BigEndian.Uint32(data[at:]))]
	for len(payload) > 0 {
		n := int(binary.BigEndian.Uint32(payload))
		add(payload[4 : 4+n])
		payload = payload[4+n:]
	}
	return out
}

func TestNativePeerRTP(t *testing.T) { testNativePeerRTP(t, nil) }

func testNativePeerRTP(t *testing.T, bridge *turnBridge) {
	t.Setenv("OPSVIEW_STUN", "")
	t.Setenv("OPSVIEW_TURN", "")
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var se webrtc.SettingEngine
	if bridge != nil {
		se.SetIncludeLoopbackCandidate(true)
	}
	sender, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "camera", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sender.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	answers := make(chan string, 1)
	offer := func(sdp string) {
		if bridge != nil && (!strings.Contains(sdp, " typ relay") || strings.Contains(sdp, " typ host")) {
			t.Fatal("expected only TURN candidates")
		}
		if !strings.Contains(sdp, "a=recvonly") || strings.Contains(sdp, "VP8") {
			t.Fatal("expected H264 receive-only SDP")
		}
		if err := sender.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
			t.Fatal(err)
		}
		answer, err := sender.CreateAnswer(nil)
		if err != nil {
			t.Fatal(err)
		}
		gathered := webrtc.GatheringCompletePromise(sender)
		if err = sender.SetLocalDescription(answer); err != nil {
			t.Fatal(err)
		}
		select {
		case <-gathered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		answers <- sender.LocalDescription().SDP
	}
	key := testKeyframe(t)
	go func() {
		tick := time.NewTicker(70 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_ = track.WriteSample(media.Sample{Data: key, Duration: 70 * time.Millisecond})
			}
		}
	}()
	var progress wallProgress
	path := os.Getenv("OPSVIEW_TEST_WALL")
	var write = func([]byte) error { return nil }
	if path != "" {
		cmd := exec.CommandContext(ctx, path)
		cmd.Stdout = &progress
		cmd.Stderr = os.Stderr
		pipe, err := startUI(cmd)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			pipe.Close()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}()
		write = func(frame []byte) error { _, err := pipe.Write(frame); return err }
	}
	sink := progress.rtpWriter(0, []int{9}, write)
	var seenSTAP, seenFU bool
	var start int64
	done := errors.New("received")
	err = receiveCamera(ctx, bridge, offer, answers, func(pkt []byte) error {
		if len(pkt) < 13 || pkt[0]>>6 != 2 {
			t.Fatal("invalid RTP datagram")
		}
		switch pkt[12] & 31 {
		case 24:
			seenSTAP = true
		case 28:
			seenFU = true
		}
		if err := sink(pkt); err != nil {
			return err
		}
		if start == 0 {
			start = progress[0].Load()
		}
		if seenSTAP && seenFU && (path == "" || progress[0].Load() > start+1000) {
			return done
		}
		return nil
	})
	if err != done {
		t.Fatalf("STAP-A=%v FU-A=%v: %v", seenSTAP, seenFU, err)
	}
}

func TestNativeRTPFrameAndStall(t *testing.T) {
	var p wallProgress
	calls := 0
	w := p.rtpWriter(1, []int{1, 500}, func(b []byte) error {
		calls++
		if !bytes.Equal(b, []byte{129, 2, 0, 0, 0, 2, 1, 244, 128, 96}) {
			t.Fatal(b)
		}
		return nil
	})
	if err := w([]byte{128, 96}); err != nil {
		t.Fatal(err)
	}
	p[1].Store(time.Now().Add(-11 * time.Second).UnixMilli())
	if w([]byte{128, 96}) == nil || calls != 1 {
		t.Fatal("stalled decoder should fall back")
	}
}

// Feed independent RTP sequence spaces to the installed viewer, including slots
// beyond the hardware budget. Acknowledgements require a successful image upload.
func TestNativeSixteenCameras(t *testing.T) {
	path := os.Getenv("OPSVIEW_TEST_WALL")
	if path == "" {
		t.Skip("requires built viewer")
	}
	key := testKeyframe(t)
	data, err := os.ReadFile("media/testdata/relay.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var units [][]byte
	for len(data) >= 8 {
		size := int(binary.BigEndian.Uint32(data))
		if size < 8 || size > len(data) {
			t.Fatal("bad fixture")
		}
		if string(data[4:8]) == "mdat" {
			unit := data[8:size]
			for rest := unit; len(rest) > 0; {
				n := int(binary.BigEndian.Uint32(rest))
				binary.BigEndian.PutUint32(rest, 1)
				rest = rest[4+n:]
			}
			units = append(units, unit)
		}
		data = data[size:]
	}
	if len(units) < 65 {
		t.Fatal("short fixture")
	}
	units[0] = key
	t.Run("normal", func(t *testing.T) { playGrid(t, path, units[:65], 0) })
	for i := range units {
		units[i] = key
	}
	t.Run("IDR_burst", func(t *testing.T) { playGrid(t, path, units[:65], 0) })
	t.Run("single_channel_loss", func(t *testing.T) { playGrid(t, path, units[:65], 12) })
	t.Run("single_channel_4800ms", func(t *testing.T) {
		frames := make([][]byte, 185)
		for i := range frames {
			frames[i] = key
		}
		playGrid(t, path, frames, 120)
	})
}
func playGrid(t *testing.T, path string, units [][]byte, missing int) {
	loss := missing > 0
	cutoff := 12 + missing
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	var seen wallProgress
	cmd.Stdout = &seen
	cmd.Stderr = os.Stderr
	in, err := startUI(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	packetizer := rtp.NewPacketizer(1200, 96, 42, &codecs.H264Payloader{}, rtp.NewFixedSequencer(33), 90000)
	var resume int64
	for index, unit := range units {
		if loss && index == cutoff {
			if missing >= 120 {
				now := time.Now().UnixMilli()
				for slot := 0; slot < 16; slot++ {
					age := now - seen[slot].Load()
					if slot != 5 && age > 2400 {
						t.Fatalf("unaffected slot %d stalled for %dms", slot, age)
					}
					if slot == 5 && age < 4000 {
						t.Fatalf("outage not exercised: %dms", age)
					}
				}
			}
			if seen[5].Load() == 0 {
				t.Fatal("no initial frame on interrupted channel")
			}
			resume = time.Now().UnixMilli()
		}
		for _, p := range packetizer.Packetize(unit, 3000) {
			b, err := p.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 16; i++ {
				if loss && i == 5 && index >= 12 && index < cutoff {
					continue
				}
				if _, err := in.Write(mediaPacket(128, i, 16, i+1, b)); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	for i := 0; i < 16; i++ {
		if loss && seen[i].Load() <= resume {
			t.Errorf("slot %d did not display after loss", i)
		} else if seen[i].Load() == 0 {
			t.Errorf("slot %d never displayed", i)
		}
	}
}
