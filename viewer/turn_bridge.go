package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/opsview/opsview/viewer/internal/turnws"
	"github.com/pion/webrtc/v4"
)

// Request one short-lived ticket for the whole grid. Never send a login
// to another host, a redirect, or a plaintext endpoint.
func gridTicket(relay *url.URL, agent, pin string) func(context.Context) string {
	var once sync.Once
	var ticket string
	return func(ctx context.Context) string {
		once.Do(func() {
			if relay == nil || relay.Scheme != "wss" || relay.Host != "ops.hotelpos.net" || agent == "" || pin == "" || os.Getenv("OPSVIEW_TURN") != "" {
				return
			}
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://ops.hotelpos.net/ops-turn/v1/session", nil)
			req.Header.Set("X-OpsView-PIN", pin)
			req.Header.Set("X-OpsView-Agent", agent)
			res, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				return
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return
			}
			data, err := io.ReadAll(io.LimitReader(res.Body, 44))
			if err == nil && len(data) == 43 {
				ticket = string(data)
			}
		})
		return ticket
	}
}

type turnBridge struct {
	ctx       context.Context
	endpoint  string
	ticket    string
	relayOnly bool
}

func (b turnBridge) Dial(_, _ string) (net.Conn, error) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+b.ticket)
	d := websocket.Dialer{HandshakeTimeout: 4 * time.Second, Proxy: http.ProxyFromEnvironment}
	ws, _, err := d.DialContext(b.ctx, b.endpoint, h)
	if err != nil {
		return nil, err
	}
	return turnws.Wrap(ws), nil
}

func (b turnBridge) configure(cfg *webrtc.Configuration, se *webrtc.SettingEngine) {
	// Pion uses the WSS dialer for TURN/TCP. Direct host candidates stay enabled.
	se.SetICEProxyDialer(b)
	if b.relayOnly {
		cfg.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: []string{"turn:ops.hotelpos.net:443?transport=tcp"}, Username: "viewer", Credential: b.ticket})
}
