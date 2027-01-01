package main

import (
	"syscall"
	"testing"
)

func labCores(t *testing.T, pid int) {
	h, e := syscall.OpenProcess(0x0200|0x0400, false, uint32(pid))
	if e != nil {
		t.Fatal(e)
	}
	defer syscall.CloseHandle(h)
	r, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessAffinityMask").Call(uintptr(h), 3)
	if r == 0 {
		t.Fatal(e)
	}
	t.Log("viewer CPU affinity mask 0x3")
}
