// Momentum (R15): after a fast two-finger swipe the page goes on, slower and slower, as on a phone. A new touch
// stops it. The numbers are a choice of how it feels, not something of the pad.
package main

import (
	"math"
	"sort"
)

const (
	GlideStart = 350.0 // units per second at the lift, needed to glide
	GlideStop  = 60.0  // the glide ends below this speed
	GlideTau   = 0.35  // seconds: the speed falls to 37 % in this time
	GlideMin   = 60.0  // units the fingers must have moved: the jitter of a tap must not glide (then no right click)
	GlideLook  = 0.15  // seconds at the end of a swipe that decide its speed
	OutPad     = 6000  // the virtual pad is this much larger on every side, so a glide never hits its edge
)

type speedAt struct{ t, vx, vy float64 }

type glide struct {
	t0, x0, y0, vx, vy float64
}

// swipeSpeed: the speed at the end of a two-finger swipe, from the filter's speeds of its last reports. Not the
// last one, which is often slower already (the fingers are leaving), and not the fastest, which can be a jump
// (one finger left first): the second fastest. 0 when the reports that moved went different ways.
func swipeSpeed(hist []speedAt) (vx, vy float64) {
	if len(hist) < 2 {
		return 0, 0
	}
	end := hist[len(hist)-1].t
	var hs []speedAt
	for _, h := range hist {
		if end-h.t <= GlideLook {
			hs = append(hs, h)
		}
	}
	sp := func(h speedAt) float64 { return math.Hypot(h.vx, h.vy) }
	sort.SliceStable(hs, func(i, j int) bool { return sp(hs[i]) < sp(hs[j]) })
	if len(hs) < 2 {
		return 0, 0
	}
	v := hs[len(hs)-2]
	moved, agree := 0, 0
	for _, h := range hs {
		if sp(h) > 0.2*sp(v) {
			moved++
			if h.vx*v.vx+h.vy*v.vy > 0 {
				agree++
			}
		}
	}
	if 2*agree < moved {
		return 0, 0
	}
	return v.vx, v.vy
}

// at gives where the glide is at the time now, and if it still goes.
func (g *glide) at(now float64) (x, y float64, on bool) {
	dt := now - g.t0
	k := math.Exp(-dt / GlideTau)
	x, y = g.x0+g.vx*GlideTau*(1-k), g.y0+g.vy*GlideTau*(1-k)
	return x, y, math.Hypot(g.vx, g.vy)*k >= GlideStop
}
