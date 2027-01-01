// Package turnws carries a TURN TCP byte stream over authenticated WebSockets.
package turnws

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type Conn struct {
	net.Conn
	ws     *websocket.Conn
	reader io.Reader
	mu     sync.Mutex
}

func Wrap(ws *websocket.Conn) *Conn {
	ws.SetReadLimit(65536)
	return &Conn{Conn: ws.UnderlyingConn(), ws: ws}
}
func (c *Conn) Read(b []byte) (int, error) {
	for {
		if c.reader == nil {
			kind, r, err := c.ws.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("expected binary TURN data")
			}
			c.reader = r
		}
		n, err := c.reader.Read(b)
		if err != io.EOF {
			return n, err
		}
		c.reader = nil
		if n != 0 {
			return n, nil
		}
	}
}
func (c *Conn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := c.ws.WriteMessage(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}
