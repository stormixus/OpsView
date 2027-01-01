package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bluenviron/gohlslib/v2"
	"github.com/bluenviron/gohlslib/v2/pkg/codecs"
	"github.com/opsview/opsview/proto"
	"github.com/pion/rtp"
)

func (v *viewer) localSession(ctx context.Context, controls <-chan command) {
	defer func() {
		if v.stop != nil {
			v.stop()
		}
	}()
	v.status(ctx, "local", "Local")
	reload := func() {
		ds, err := v.local.ListDVRs()
		if err != nil {
			v.status(ctx, "notice", "DVR 목록 오류")
			return
		}
		v.cfg = proto.SurvConfig{}
		for _, d := range ds {
			v.cfg.DVRs = append(v.cfg.DVRs, proto.DVRInfo{ID: d.ID, Name: d.Name})
			cs, _ := v.local.ListChannels(d.ID)
			for _, c := range cs {
				v.cfg.Channels = append(v.cfg.Channels, proto.ChannelInfo{ID: c.ID, DVRID: d.ID, ChNum: c.ChNum, Name: c.Name, Order: c.Order, Enabled: c.Enabled})
			}
		}
		v.catalog(ctx)
	}
	reload()
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-controls:
			switch c.Action {
			case "view":
				v.selectView(ctx, c)
			case "rename", "earlier", "later":
				list, err := v.local.ListChannels(c.DVR)
				if err != nil {
					v.status(ctx, "notice", "채널 조회 실패")
					continue
				}
				var order []int
				for _, ch := range list {
					order = append(order, ch.ChNum)
				}
				for i, ch := range list {
					if ch.ChNum != c.Channel {
						continue
					}
					if c.Action == "rename" {
						err = v.local.UpdateChannel(ch.ID, c.Name, ch.Order, ch.Enabled)
					} else {
						step := 1
						if c.Action == "earlier" {
							step = -1
						}
						for j := i + step; j >= 0 && j < len(list); j += step {
							if !list[j].Enabled {
								continue
							}
							order[i], order[j] = order[j], order[i]
							err = v.local.ReorderChannels(c.DVR, order)
							break
						}
					}
					break
				}
				if err != nil {
					v.status(ctx, "notice", "채널 변경 실패")
				} else {
					reload()
				}
			case "edit":
				d, err := v.local.getDVR(c.DVR)
				if err != nil {
					continue
				}
				index := map[string]int{"onvif": 0, "rtsp": 1, "isapi": 2, "dahua": 3, "auto": 4}[d.Protocol]
				high := 0
				if d.StreamQuality == "main" {
					high = 1
				}
				v.event(ctx, "edit", "", []int{index, high}, []string{d.Name, net.JoinHostPort(d.Addr, strconv.Itoa(d.Port)), d.Username})
			case "add", "save":
				host, port, err := net.SplitHostPort(strings.TrimSpace(c.Value))
				p, e := strconv.Atoi(port)
				if err != nil || e != nil || host == "" || p < 1 || p > 65535 || c.Name == "" {
					v.status(ctx, "notice", "이름과 주소를 확인하세요")
					continue
				}
				var d DVRConfig
				if c.Action == "save" {
					d, err = v.local.getDVR(c.DVR)
				} else {
					d, err = v.local.AddDVR(c.Name, host, p, "", 0, c.User, c.Secret, c.Protocol)
				}
				if err == nil {
					quality := "sub"
					if c.Channel == 1 {
						quality = "main"
					}
					if c.Secret == "" {
						c.Secret = d.Password
					}
					err = v.local.UpdateDVR(d.ID, c.Name, host, p, d.ExtAddr, d.ExtPort, c.User, c.Secret, d.RefreshRate, quality, c.Protocol)
				}
				if err != nil {
					v.status(ctx, "notice", "DVR 저장 실패")
					continue
				}
				v.view.DVR = d.ID
				reload()
				c.DVR = d.ID
				fallthrough
			case "discover":
				v.status(ctx, "notice", "채널 검색 중…")
				_, err := v.local.DiscoverChannels(c.DVR)
				if err != nil {
					v.status(ctx, "notice", "검색 실패 · 주소와 계정을 확인하세요")
				} else {
					v.status(ctx, "notice", "채널 검색 완료")
				}
				reload()
			case "delete":
				if v.local.DeleteDVR(c.DVR) != nil {
					v.status(ctx, "notice", "삭제 실패")
				} else {
					reload()
				}
			case "ptz":
				go func() {
					if v.local.PTZ(c.DVR, c.Channel, c.Value) != nil {
						v.status(ctx, "notice", "ONVIF PTZ 실패")
					}
				}()
			}
		}
	}
}

func mediaPacket(kind, slot, count, ch int, payload []byte) []byte {
	f := make([]byte, 8+len(payload))
	f[0], f[1] = byte(kind+slot), byte(count)
	binary.BigEndian.PutUint32(f[2:], uint32(len(payload)))
	binary.BigEndian.PutUint16(f[6:], uint16(ch))
	copy(f[8:], payload)
	return f
}

func avcc(unit [][]byte) []byte {
	var b []byte
	for _, n := range unit {
		if len(n) == 0 {
			continue
		}
		if len(b)+len(n)+4 > 4194304 {
			return nil
		}
		b = binary.BigEndian.AppendUint32(b, uint32(len(n)))
		b = append(b, n...)
	}
	return b
}

func (v *viewer) streamLocal(ctx context.Context, d DVRConfig, ch, i, count int, write func([]byte) error) {
	for ctx.Err() == nil {
		func() {
			client, h, base, media, err := v.local.connectH264(d, ch)
			if err != nil {
				return
			}
			defer client.Close()
			if ctx.Err() != nil {
				return
			}
			if _, err = client.Setup(base, media, 0, 0); err != nil {
				return
			}
			s, p := h.SafeParams()
			if len(s) > 0 && len(p) > 0 {
				if b := avcc([][]byte{s, p}); len(b) > 0 {
					write(mediaPacket(64, i, count, ch, b))
				}
			}
			client.OnPacketRTP(media, h, func(pkt *rtp.Packet) {
				if b, err := pkt.Marshal(); err == nil && len(b) <= 2048 {
					write(mediaPacket(192, i, count, ch, b))
				}
			})
			if _, err = client.Play(nil); err != nil {
				return
			}
			stop := context.AfterFunc(ctx, func() { client.Close() })
			defer stop()
			client.Wait()
		}()
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}
func streamHLS(ctx context.Context, u url.URL, agent string, dvr int64, ch, slot, count int, write func([]byte) error) {
	if u.Scheme == "wss" {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	u.RawQuery = ""
	u.Path = "/surv/"
	if agent != "" {
		if strings.ContainsAny(agent, "/\\") || agent == ".." {
			return
		}
		u.Path += agent + "/"
	}
	u.Path += fmt.Sprintf("dvr%d_ch%d/index.m3u8", dvr, ch)
	playHLS(ctx, u.String(), ch, slot, count, write)
}

func playHLS(ctx context.Context, uri string, ch, slot, count int, write func([]byte) error) {
	c := &gohlslib.Client{URI: uri, HTTPClient: &http.Client{Timeout: 12 * time.Second}}
	c.OnTracks = func(tracks []*gohlslib.Track) error {
		for _, tr := range tracks {
			if h, ok := tr.Codec.(*codecs.H264); ok {
				first := true
				c.OnDataH26x(tr, func(_, _ int64, au [][]byte) {
					if first {
						au = append([][]byte{h.SPS, h.PPS}, au...)
						first = false
					}
					if b := avcc(au); len(b) > 0 {
						write(mediaPacket(64, slot, count, ch, b))
					}
				})
				return nil
			}
		}
		return errors.New("no H264")
	}
	if c.Start() != nil {
		return
	}
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	c.Wait2()
}

// This transient input is never persisted or sent to the relay.
func (v *viewer) singleStream(ctx context.Context, raw string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps" && u.Scheme != "http" && u.Scheme != "https") {
		v.status(ctx, "error", "RTSP 또는 HLS 주소를 확인하세요")
		return
	}
	v.status(ctx, "stream", u.Host)
	v.event(ctx, "grid", "1", []int{1, 0, 1, 1, 1, 1}, []string{u.Hostname()})
	write := func(frame []byte) error { return v.write(ctx, frame) }
	if u.Scheme == "rtsp" || u.Scheme == "rtsps" {
		v.streamLocal(ctx, DVRConfig{Protocol: "direct", Addr: u.String()}, 1, 0, 1, write)
	} else {
		playHLS(ctx, u.String(), 1, 0, 1, write)
		v.status(ctx, "error", "스트림 종료 또는 H.264 재생 실패")
	}
}
