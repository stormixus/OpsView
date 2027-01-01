package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fixture struct {
	init    []byte
	packets [][]byte
}

func loadFixture(t *testing.T, size string) fixture {
	b, err := os.ReadFile("bench/" + size + ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	at := 0
	for i := 0; i+8 <= len(b); {
		end := i + int(binary.BigEndian.Uint32(b[i:]))
		if end <= i || end > len(b) {
			t.Fatal("fixture")
		}
		switch string(b[i+4 : i+8]) {
		case "moof":
			if i > 0 && at == 0 {
				f.init = b[:i]
			}
			at = i
		case "mdat":
			f.packets = append(f.packets, b[at:end])
		}
		i = end
	}
	if len(f.packets) != 90 || len(f.init) == 0 {
		t.Fatal("invalid stream")
	}
	return f
}

type counter struct{ n [72]atomic.Int64 }

func (c *counter) Write(data []byte) (int, error) {
	for _, b := range data {
		if b >= 128 && b < 200 {
			c.n[b-128].Add(1)
		}
	}
	return len(data), nil
}
func (c *counter) snapshot() (n [72]int64) {
	for i := range n {
		n[i] = c.n[i].Load()
	}
	return
}

func TestWANBench(t *testing.T) {
	if os.Getenv("WALL_LAB") == "" {
		t.Skip("lab only")
	}
	sources := []fixture{loadFixture(t, "960x576"), loadFixture(t, "960x480"), loadFixture(t, "640x360")}
	var cams [16]fixture
	var total int
	for i := range cams {
		j := 0
		if i == 13 {
			j = 1
		} else if i > 13 {
			j = 2
		}
		cams[i] = sources[j]
		for _, p := range cams[i].packets {
			total += len(p) + 2
		}
	}
	fmt.Printf("16 x 30fps: %.2f Mbps\n", float64(total)*8/3e6)
	for _, sc := range []struct {
		name        string
		mbps, delay int
	}{{"lan", 1000, 1}, {"wan", 15, 50}, {"slow", 6, 50}} {
		for _, variant := range []string{"old", "new"} {
			if os.Getenv("LAB_SHORT") != "" && sc.name != "wan" {
				continue
			}
			t.Run(sc.name+"-"+variant, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 28*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "bench/"+variant+"/opsview-ui.exe")
				var metrics counter
				cmd.Stdout = &metrics
				cmd.Stderr = os.Stderr
				var w io.WriteCloser
				var err error
				if variant == "new" {
					w, err = startUI(cmd)
				} else {
					w, err = cmd.StdinPipe()
					if err == nil {
						err = cmd.Start()
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				defer func() { w.Close(); cancel(); cmd.Wait() }()
				labCores(t, cmd.Process.Pid)
				out := output{w: w}
				out.status(ctx, "online", "lab")
				meta := []int{16, 0, 16, 1, 1}
				ids := []int{}
				names := []string{}
				for i := 1; i <= 16; i++ {
					ids = append(ids, i)
					names = append(names, fmt.Sprint("Camera ", i))
				}
				out.event(ctx, "grid", "4", append(meta, ids...), names)
				var peers [16]*websocket.Conn
				group := 16
				if variant == "new" {
					group = 4
				}
				var ready sync.WaitGroup
				ready.Add(16 / group)
				srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
					up := websocket.Upgrader{}
					conn, e := up.Upgrade(rw, r, nil)
					if e != nil {
						return
					}
					defer conn.Close()
					for j := 0; j < group; j++ {
						var req struct{ Slot int }
						if conn.ReadJSON(&req) != nil {
							return
						}
						peers[req.Slot-1] = conn
					}
					ready.Done()
					<-ctx.Done()
				}))
				defer srv.Close()
				defer cancel()
				write := func(b []byte) error { return out.write(ctx, b) }
				endpoint := "ws" + strings.TrimPrefix(srv.URL, "http")
				if variant == "new" {
					startGrid(ctx, endpoint, 4, ids, write)
				} else {
					go followGrid(ctx, endpoint, 4, ids, 0, 16, write)
				}
				connected := make(chan struct{})
				go func() { ready.Wait(); close(connected) }()
				select {
				case <-connected:
				case <-time.After(4 * time.Second):
					t.Fatal("connect timeout")
				}
				time.Sleep(time.Second)
				start := time.Now()
				// Shared serialization budget, deterministic per-stream GOP phase. Send on
				// separate sockets so renderer backpressure stays local to each group.
				for first := 0; first < 16; first += group {
					go func(first int) {
						due := start
						for frame := -1; ctx.Err() == nil; frame++ {
							for i := 0; i < 16; i++ {
								p := cams[i].init
								if frame >= 0 {
									p = cams[i].packets[(frame+(i%3)*30)%90]
								}
								src := start.Add(time.Duration(max(0, frame)) * time.Second / 30)
								if src.After(due) {
									due = src
								}
								due = due.Add(time.Duration((len(p) + 2) * 8000 / sc.mbps))
								if i < first || i >= first+group {
									continue
								}
								target := due.Add(time.Duration(sc.delay) * time.Millisecond)
								if sc.name != "lan" && frame >= 0 && frame%90 == 45 && first == 0 {
									target = target.Add(100 * time.Millisecond)
								}
								time.Sleep(time.Until(target))
								if ctx.Err() != nil {
									return
								}
								msg := make([]byte, len(p)+2)
								binary.BigEndian.PutUint16(msg, uint16(i+1))
								copy(msg[2:], p)
								if peers[i].WriteMessage(2, msg) != nil {
									return
								}
							}
						}
					}(first)
				}
				time.Sleep(time.Until(start.Add(4 * time.Second)))
				a := metrics.snapshot()
				t0 := time.Now()
				time.Sleep(12 * time.Second)
				b := metrics.snapshot()
				secs := time.Since(t0).Seconds()
				var decoded, shown, delayed float64
				var list []string
				minimum := math.Inf(1)
				active := 0
				for i := 0; i < 16; i++ {
					x := float64(b[i]-a[i]) / secs
					y := float64(b[i+36]-a[i+36]) / secs
					if x > 0 && y > 0 {
						active++
					}
					decoded += x
					shown += y
					minimum = math.Min(minimum, y)
					delayed += secs - float64(b[i]-a[i])/30
					list = append(list, fmt.Sprintf("%.1f", y))
				}
				fmt.Printf("LAB %s %s active=%d decoded=%.2f refresh=%.2f minimum=%.2f driftSec=%.2f byCamera=%s\n", sc.name, variant, active, decoded/16, shown/16, minimum, delayed/16, strings.Join(list, ","))
				if active == 0 {
					t.Error("no pictures")
				}
			})
		}
	}
}
