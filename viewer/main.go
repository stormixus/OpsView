package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
)

// No web server or browser. Both directions use private inherited pipes.
type command struct {
	Action, Value, Secret, Name, User, Protocol string
	DVR                                         int64
	Mode, Page, Count, Tab, Channel             int
}
type output struct {
	mu       sync.Mutex
	w        io.Writer
	progress atomic.Pointer[wallProgress]
}

func (o *output) write(ctx context.Context, b []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_, err := o.w.Write(b)
	return err
}
func (o *output) event(ctx context.Context, kind, msg string, numbers []int, labels []string) {
	if numbers == nil {
		numbers = []int{}
	}
	if labels == nil {
		labels = []string{}
	}
	b, _ := json.Marshal(map[string]any{"kind": kind, "text": msg, "numbers": numbers, "labels": labels})
	if len(b) > 1<<20 {
		return
	}
	f := make([]byte, len(b)+8)
	f[0] = 255
	binary.BigEndian.PutUint32(f[2:], uint32(len(b)))
	copy(f[8:], b)
	o.write(ctx, f)
}
func (o *output) status(ctx context.Context, kind, msg string) { o.event(ctx, kind, msg, nil, nil) }

//go:embed native/brand.png
var brandPNG []byte

func (o *output) brand(ctx context.Context) {
	src, err := png.Decode(bytes.NewReader(brandPNG))
	if err != nil {
		return
	}
	img := image.NewRGBA(src.Bounds())
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	o.write(ctx, mediaPacket(253, 0, 0, img.Bounds().Dx(), img.Pix))
}

var reportStartupError = func(err error) {}

func startUI(cmd *exec.Cmd) (*os.File, error) {
	r, w, err := mediaPipe()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	cmd.Stdin = r
	if err = cmd.Start(); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

func main() {
	path, err := os.Executable()
	if err != nil {
		reportStartupError(err)
		log.Fatal(err)
	}
	name := "opsview-ui"
	if runtime.GOOS == "darwin" {
		name = "OpsView.app/Contents/MacOS/opsview-ui"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	child := exec.Command(filepath.Join(filepath.Dir(path), name))
	if runtime.GOOS != "windows" {
		child.Stderr = os.Stderr
	}
	child.Env = append(os.Environ(), "WATCH_PIN=")
	out, err := child.StdoutPipe()
	if err != nil {
		reportStartupError(err)
		log.Fatal(err)
	}
	in, err := startUI(child)
	if err != nil {
		reportStartupError(err)
		log.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	o := &output{w: in}
	cmds := make(chan command, 32)
	go func() {
		defer cancel()
		r := bufio.NewReader(out)
		for {
			c, e := r.Peek(1)
			if e != nil {
				return
			}
			if c[0] >= 128 {
				slot, _ := r.ReadByte()
				if p := o.progress.Load(); p != nil {
					p.Write([]byte{slot})
				}
				continue
			}
			line, e := r.ReadBytes('\n')
			if e != nil {
				return
			}
			var cmd command
			if json.Unmarshal(line, &cmd) == nil {
				select {
				case cmds <- cmd:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	go func() { o.brand(ctx); runViewer(ctx, cmds, o) }()
	err = child.Wait()
	cancel()
	in.Close()
	if err != nil && !errors.Is(err, context.Canceled) {
		reportStartupError(err)
		log.Print(err)
	}
}
