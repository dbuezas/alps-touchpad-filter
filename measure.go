// Measuring: what the virtual pad does with a recording, as numbers. The requirement test uses it, and the
// calibration uses it to choose its numbers and to check itself (R11).
package main

import "math"

func abs(v float64) float64 { return math.Abs(v) }

// outcome is what the virtual pad did during one recording.
type outcome struct {
	touches             int     // touches shown
	glides              int     // R15: glides after a touch
	twoTouches          int     // touches that had two fingers at some time
	lateTwo             int     // R2: touches that started with one finger and went to two
	taps                [3]int  // touches short enough to be a tap for the desktop, by finger count
	touchTime           float64 // seconds
	twoTime             float64
	travel              []float64 // per touch: the farthest the position went from where the touch started (R5 in taps)
	rough, rawRough     float64   // R10: mean square of the change of the step, per 10 ms, output and pad
	lag                 float64   // R6, R10: seconds the output is behind the pad while it moves
	lagWorst            float64   // the same for the touch where it is largest (a short scroll is behind more than a long one)
	glitches            int       // R6: steps of 10 ms that differ from the step before by more than Glitch
	rawGlitches         int       // the same in the pad's own positions
	tremble, rawTremble float64   // R10: mean step per 10 ms while the fingers are still (the pad's position stays within Still for 0.4 s)
	path, rawPath       float64   // how far the output and the pad's position went in all, in units (for recordings where the fingers are still)
	away, awayMax       float64   // R14: how far the output is from the pad's position at the same moment: mean and most, in units
}

// Still: the fingers do not move when the pad's position stays within this many units for 0.4 s.
const Still = 40.0

// tremble adds up the steps of the output and of the pad while the fingers are still.
func tremble(hist, rhist [][2]float64, sum, rsum, n *float64) {
	for k := 20; k+20 < len(rhist); k++ {
		still := true
		for d := 0; d < 2 && still; d++ {
			lo, hi := rhist[k][d], rhist[k][d]
			for _, p := range rhist[k-20 : k+21] {
				lo, hi = min(lo, p[d]), max(hi, p[d])
			}
			still = hi-lo <= Still
		}
		if still {
			*sum += abs(hist[k][0]-hist[k-1][0]) + abs(hist[k][1]-hist[k-1][1])
			*rsum += abs(rhist[k][0]-rhist[k-1][0]) + abs(rhist[k][1]-rhist[k-1][1])
			*n++
		}
	}
}

// Glitch: a change of the step, in units per 10 ms, that a finger cannot make.
const Glitch = 60.0

// rawAt gives the pad's own position at a time: that of its last report with pressure. It is what the desktop
// has at that moment when there is no filter.
func rawAt(reports []Report, i int, now float64) (x, y float64, z int, ok bool) {
	for i > 0 && (reports[i-1].T > now || reports[i-1].Z == 0) {
		i--
	}
	if i == 0 || now-reports[i-1].T > 0.05 {
		return 0, 0, 0, false
	}
	return float64(reports[i-1].X), float64(reports[i-1].Y), reports[i-1].Z, true
}

// TapTime: libinput takes a touch shorter than this (and still) for a tap. (The glide uses it too: a touch that
// short never glides.)
const TapTime = 0.18

func play(rec *Recording, cal Cal) outcome {
	var o outcome
	e := NewEstimator(cal)
	reports := rec.Reports()
	reports = append(reports, Report{T: reports[len(reports)-1].T + 0.01}) // the pad feels nothing: a recording can end with the fingers down
	var prev State
	var since float64
	var x0, y0, far float64
	var hist [][2]float64 // output positions of this touch, one per 10 ms
	var rhist [][2]float64
	var lagNum, lagDen, n, stillN, awayN float64
	gliding := false
	// lag of this touch: (pad - output) against the pad's speed, per axis, with a constant taken out (a touch
	// that stopped a glide goes on from where the glide was: its output has an offset to the pad on purpose)
	var tN float64
	var sd, sv, sdv, svv [2]float64
	addLag := func() {
		var num, den float64
		for d := 0; d < 2; d++ {
			if tN > 0 {
				num += sdv[d] - sd[d]*sv[d]/tN
				den += svv[d] - sv[d]*sv[d]/tN
			}
		}
		lagNum, lagDen = lagNum+num, lagDen+den
		if tN >= 30 && den > 0 {
			o.lagWorst = max(o.lagWorst, num/den)
		}
		tN, sd, sv, sdv, svv = 0, [2]float64{}, [2]float64{}, [2]float64{}, [2]float64{}
	}
	startFingers, maxFingers := 0, 0
	end := reports[len(reports)-1].T + 2*cal.Wait + 0.05
	i := 0
	for now := 0.0; now <= end+0.5; now += 0.01 { // the daemon's clock: 100 times per second
		for i < len(reports) && reports[i].T <= now {
			e.Step(reports[i])
			i++
		}
		s := e.At(now)
		if s.Glide { // the requirements are about the touches; the glide after one is not part of it
			if !gliding {
				o.glides++
			}
			s = State{}
		}
		gliding = e.out.Glide
		if s.Touch && !prev.Touch {
			o.touches++
			since, startFingers, maxFingers = now, s.Fingers, s.Fingers
			x0, y0, far, hist, rhist = s.X, s.Y, 0, nil, nil
		}
		if s.Touch {
			far = max(far, abs(s.X-x0), abs(s.Y-y0))
			hist = append(hist, [2]float64{s.X, s.Y})
			rx, ry, rz, ok := rawAt(reports, i, now)
			if ok && len(rhist) == len(hist)-1 {
				rhist = append(rhist, [2]float64{rx, ry})
			} else {
				tremble(hist, rhist, &o.tremble, &o.rawTremble, &stillN)
				hist, rhist = hist[:0], rhist[:0] // a hole in the pad's data: start the comparison again
			}
			if k := len(hist); k >= 1 && rz >= cal.Firm { // while a finger lifts, its position is not the finger's (R5)
				d := max(abs(hist[k-1][0]-rhist[k-1][0]), abs(hist[k-1][1]-rhist[k-1][1]))
				o.away, o.awayMax, awayN = o.away+d, max(o.awayMax, d), awayN+1
			}
			if k := len(hist); k >= 2 {
				o.path += abs(hist[k-1][0]-hist[k-2][0]) + abs(hist[k-1][1]-hist[k-2][1])
				o.rawPath += abs(rhist[k-1][0]-rhist[k-2][0]) + abs(rhist[k-1][1]-rhist[k-2][1])
			}
			if k := len(hist); k >= 3 {
				for d := 0; d < 2; d++ {
					dd := hist[k-1][d] - 2*hist[k-2][d] + hist[k-3][d]
					rd := rhist[k-1][d] - 2*rhist[k-2][d] + rhist[k-3][d]
					o.rough += dd * dd
					o.rawRough += rd * rd
					if abs(dd) > Glitch {
						o.glitches++
					}
					if abs(rd) > Glitch {
						o.rawGlitches++
					}
					v := (rhist[k-1][d] - rhist[k-3][d]) / 0.02 // the pad's speed
					behind := rhist[k-2][d] - hist[k-2][d]
					sd[d], sv[d], sdv[d], svv[d] = sd[d]+behind, sv[d]+v, sdv[d]+behind*v, svv[d]+v*v
				}
				n++
				tN++
			}
		}
		if s.Touch {
			o.touchTime += 0.01
			if s.Fingers == 2 {
				o.twoTime += 0.01
			}
			if s.Fingers > maxFingers {
				maxFingers = s.Fingers
			}
		}
		if !s.Touch && prev.Touch {
			if maxFingers == 2 {
				o.twoTouches++
				if startFingers == 1 && now-since >= TapTime { // a tap gets its count at its end, on purpose
					o.lateTwo++
				}
			}
			if now-since < TapTime {
				o.taps[maxFingers]++
			}
			o.travel = append(o.travel, far)
			addLag()
			tremble(hist, rhist, &o.tremble, &o.rawTremble, &stillN)
			hist, rhist = nil, nil
		}
		prev = s
	}
	if n > 0 {
		o.rough, o.rawRough = math.Sqrt(o.rough/n), math.Sqrt(o.rawRough/n)
	}
	if awayN > 0 {
		o.away /= awayN
	}
	if stillN > 0 {
		o.tremble, o.rawTremble = o.tremble/stillN, o.rawTremble/stillN
	}
	if lagDen > 0 {
		o.lag = lagNum / lagDen
	}
	return o
}
