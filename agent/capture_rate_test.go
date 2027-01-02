package main

import (
	"testing"
	"time"
)

func TestCapturePressure(t *testing.T) {
	r := newCaptureRate(5, 10)
	if r.observe(time.Second) || r.observe(time.Millisecond) {
		t.Fatal("reacted to spike")
	}
	for range 30 {
		r.observe(time.Second)
	}
	if r.fps != 5 {
		t.Fatal(r)
	}
	for range 150 {
		r.observe(time.Millisecond)
	}
	if r.fps != 10 {
		t.Fatal(r)
	}
}
