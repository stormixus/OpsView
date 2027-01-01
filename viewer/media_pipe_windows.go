package main

import (
	"os"
	"syscall"
)

// A burst of 16 IDRs must not require a UI event-loop turn per small pipeful.
// Keep the buffer bounded so a slow renderer still backpressures the reader.
func mediaPipe() (*os.File, *os.File, error) {
	var r, w syscall.Handle
	if err := syscall.CreatePipe(&r, &w, nil, 128<<10); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(r), "media-in"), os.NewFile(uintptr(w), "media-out"), nil
}
