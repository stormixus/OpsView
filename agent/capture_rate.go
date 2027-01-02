package main

import "time"

// Use sustained local send pressure only. A successful write is not an
// acknowledgement by the remote viewer. Never discard already encoded deltas.
type captureRate struct{ low, high, fps, blocked, clear int }

func newCaptureRate(low, high int) captureRate {
	high = max(1, min(120, high))
	return captureRate{low: max(1, min(low, high)), high: high, fps: high}
}
func (r captureRate) period() time.Duration { return time.Second / time.Duration(r.fps) }
func (r *captureRate) observe(d time.Duration) bool {
	prev := r.fps
	switch {
	case d >= r.period()*3/4:
		r.clear = 0
		r.blocked++
		if r.blocked >= 3 {
			r.fps = max(r.low, r.fps*3/4)
			r.blocked = 0
		}
	case d < time.Second/time.Duration(r.high)/4:
		r.blocked = 0
		r.clear++
		if r.clear >= 30 {
			r.fps = min(r.high, r.fps+1)
			r.clear = 0
		}
	default:
		r.blocked = 0
		r.clear = 0
	}
	return prev != r.fps
}
