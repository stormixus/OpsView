package main

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/opsview/opsview/viewer/internal/turnws"
	"github.com/pion/turn/v4"
	"github.com/pion/webrtc/v4"
)

func TestNativeTURNConfig(t *testing.T) {
	t.Setenv("OPSVIEW_STUN", "stun:stun.example.org")
	t.Setenv("OPSVIEW_TURN", "turns:relay.example.org:443?transport=tcp")
	t.Setenv("OPSVIEW_TURN_USER", "test")
	t.Setenv("OPSVIEW_TURN_PASSWORD", "")
	if len(cameraICEConfig().ICEServers) != 1 {
		t.Fatal("incomplete credentials must preserve STUN")
	}
	t.Setenv("OPSVIEW_TURN_PASSWORD", "test-password")
	cfg := cameraICEConfig()
	if len(cfg.ICEServers) != 2 || cfg.ICETransportPolicy != webrtc.ICETransportPolicyAll {
		t.Fatal("keep direct ICE alongside TURN")
	}
	server := cfg.ICEServers[1]
	if server.URLs[0] != "turns:relay.example.org:443?transport=tcp" || server.Username != "test" || server.Credential != "test-password" {
		t.Fatal("invalid TURN configuration")
	}
	t.Setenv("OPSVIEW_TURN", "https://example.org")
	if len(cameraICEConfig().ICEServers) != 1 {
		t.Fatal("unexpected TURN scheme")
	}
}

// Keep test traffic on loopback. TURN is the only ICE route allowed.
type testListener struct {
	net.Listener
	accept chan net.Conn
	closed chan struct{}
}

func (l *testListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.accept:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *testListener) Close() error { close(l.closed); return nil }

func TestNativeTurnMedia(t *testing.T) {
	key := make([]byte, 32)
	rand.Read(key)
	ticket := hex.EncodeToString(key)
	l := &testListener{accept: make(chan net.Conn), closed: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ticket {
			w.WriteHeader(403)
			return
		}
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		select {
		case l.accept <- turnws.Wrap(ws):
		case <-l.closed:
			ws.Close()
		}
	}))
	defer server.Close()
	l.Listener = server.Listener
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm: "local", AuthHandler: func(user, realm string, _ net.Addr) ([]byte, bool) {
			return turn.GenerateAuthKey(user, realm, ticket), user == "viewer"
		},
		ListenerConfigs: []turn.ListenerConfig{{Listener: l, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"}, PermissionHandler: func(_ net.Addr, ip net.IP) bool { return ip.IsLoopback() }}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	b := &turnBridge{ctx: t.Context(), endpoint: "ws" + strings.TrimPrefix(server.URL, "http"), ticket: ticket, relayOnly: true}
	testNativePeerRTP(t, b)
}
