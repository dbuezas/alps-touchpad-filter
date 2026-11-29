package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func abs(v float64) float64 { return math.Abs(v) }

// testCal: the numbers of my pad until the calibration makes them.
var testCal = Cal{TouchDown: 30, OneX: 3, OneY: 4, MaxX: 4, MaxY: 5, Strong: 2, Weak: 6, Hold: 0.45, Wait: 0.045,
	Motion: MotionCal{Noise1: 1.8, Noise2: 10, Rest1: 50000, Gain1: 0, Rest2: 1000, Gain2: 3, Press1: 3, Press2: 15, Jump: 5, Lag1: 0.01, Lag2: 0.02,
		Pitch: [2]float64{123, -125}, First: [2]float64{100, 1340}, Margin: 1}}

// limits: the requirements are not met in full on every recording. These are the misses of today, so the test
// fails when one gets worse. REQUIREMENTS.md says why each one is there.
var limits = map[string]struct{ lateTwo, lostTaps, glitches int }{
	"diag": {1, 0, 0}, "side": {2, 0, 0}, "stack": {2, 0, 2}, "ghosts_two": {1, 0, 0}, "hscroll": {2, 0, 0}, "one": {0, 0, 1}, "taps_side_two": {0, 2, 0},
}

// outcome is what the virtual pad did during one recording.
type outcome struct {
	touches             int     // touches shown
	twoTouches          int     // touches that had two fingers at some time
	lateTwo             int     // R2: touches that started with one finger and went to two
	taps                [3]int  // touches short enough to be a tap for the desktop, by finger count
	touchTime           float64 // seconds
	twoTime             float64
	travel              []float64 // per touch: the farthest the position went from where the touch started (R5 in taps)
	rough, rawRough     float64   // R10: mean square of the change of the step, per 10 ms, output and pad
	lag                 float64   // R6, R10: seconds the output is behind the pad while it moves
	glitches            int       // R6: steps of 10 ms that differ from the step before by more than Glitch
	rawGlitches         int       // the same in the pad's own positions
	tremble, rawTremble float64   // R10: mean step per 10 ms while the fingers are still (the pad's position stays within Still for 0.4 s)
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

// rawAt gives the pad's own position at a time, on a straight line between its two nearest reports.
func rawAt(reports []Report, i int, now float64) (x, y float64, ok bool) {
	for i > 0 && (reports[i-1].T > now || reports[i-1].Z == 0) {
		i--
	}
	j := i
	for j < len(reports) && reports[j].Z == 0 {
		j++
	}
	if i == 0 || j >= len(reports) || reports[j].T-reports[i-1].T > 0.05 {
		return 0, 0, false
	}
	a, b := reports[i-1], reports[j]
	f := (now - a.T) / (b.T - a.T)
	return float64(a.X) + f*float64(b.X-a.X), float64(a.Y) + f*float64(b.Y-a.Y), true
}

// TapTime: libinput takes a touch shorter than this (and still) for a tap.
const TapTime = 0.18

func play(rec *Recording, cal Cal) outcome {
	var o outcome
	e := NewEstimator(cal)
	reports := rec.Reports()
	var prev State
	var since float64
	var x0, y0, far float64
	var hist [][2]float64 // output positions of this touch, one per 10 ms
	var rhist [][2]float64
	var lagNum, lagDen, n, stillN float64
	startFingers, maxFingers := 0, 0
	end := reports[len(reports)-1].T + 2*cal.Wait + 0.05
	i := 0
	for now := 0.0; now <= end+0.5; now += 0.01 { // the daemon's clock: 100 times per second
		for i < len(reports) && reports[i].T <= now {
			e.Step(reports[i])
			i++
		}
		s := e.At(now)
		if s.Touch && !prev.Touch {
			o.touches++
			since, startFingers, maxFingers = now, s.Fingers, s.Fingers
			x0, y0, far, hist, rhist = s.X, s.Y, 0, nil, nil
		}
		if s.Touch {
			far = max(far, abs(s.X-x0), abs(s.Y-y0))
			hist = append(hist, [2]float64{s.X, s.Y})
			if rx, ry, ok := rawAt(reports, i, now); ok && len(rhist) == len(hist)-1 {
				rhist = append(rhist, [2]float64{rx, ry})
			} else {
				tremble(hist, rhist, &o.tremble, &o.rawTremble, &stillN)
				hist, rhist = hist[:0], rhist[:0] // a hole in the pad's data: start the comparison again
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
					lagNum += (rhist[k-2][d] - hist[k-2][d]) * v
					lagDen += v * v
				}
				n++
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
				if startFingers == 1 {
					o.lateTwo++
				}
			}
			if now-since < TapTime {
				o.taps[maxFingers]++
			}
			o.travel = append(o.travel, far)
			tremble(hist, rhist, &o.tremble, &o.rawTremble, &stillN)
			hist, rhist = nil, nil
		}
		prev = s
	}
	if n > 0 {
		o.rough, o.rawRough = math.Sqrt(o.rough/n), math.Sqrt(o.rawRough/n)
	}
	if stillN > 0 {
		o.tremble, o.rawTremble = o.tremble/stillN, o.rawTremble/stillN
	}
	if lagDen > 0 {
		o.lag = lagNum / lagDen
	}
	return o
}

func TestRequirements(t *testing.T) {
	files, _ := filepath.Glob("recordings/*.pk")
	if len(files) == 0 {
		t.Fatal("no recordings")
	}
	t.Logf("%-14s %-22s touches  with-two  late-two  taps(1f/2f)  two-time", "recording", "truth")
	for _, path := range files {
		rec, err := ReadRecording(path)
		if err != nil {
			t.Fatal(err)
		}
		o := play(rec, testCal)
		tr := rec.Truth
		share := 0.0
		if o.touchTime > 0 {
			share = 100 * o.twoTime / o.touchTime
		}
		t.Logf("%-14s fingers=%d taps=%-2d tch=%-2d   %3d      %3d       %3d      %2d / %-2d     %5.1f %%", rec.Name, tr["fingers"], tr["taps"], tr["touches"], o.touches, o.twoTouches, o.lateTwo, o.taps[1], o.taps[2], share)
		slices.Sort(o.travel)
		med, top := 0.0, 0.0
		if k := len(o.travel); k > 0 {
			med, top = o.travel[k/2], o.travel[k-1]
		}
		t.Logf("%-14s   roughness pad %5.2f -> out %5.2f units   lag %4.1f ms   glitches pad %3d -> out %3d   still pad %4.2f -> out %4.2f   travel per touch: median %4.0f, most %4.0f", "", o.rawRough, o.rough, 1000*o.lag, o.rawGlitches, o.glitches, o.rawTremble, o.tremble, med, top)
		lim := limits[rec.Name]
		if n, ok := tr["touches"]; ok && o.touches != n {
			t.Errorf("R1 %s: %d touches, the truth is %d", rec.Name, o.touches, n)
		}
		if o.lateTwo > lim.lateTwo {
			t.Errorf("R2 %s: %d touches started with one finger and went to two (limit %d)", rec.Name, o.lateTwo, lim.lateTwo)
		}
		if tr["fingers"] == 1 && o.twoTouches > 0 {
			t.Errorf("R3 %s: %d touches with two fingers, with one finger on the pad", rec.Name, o.twoTouches)
		}
		if n := tr["taps"]; n > 0 { // R4: each tap is one touch with the right count
			if o.touches != n || tr["fingers"] == 2 && o.twoTouches < n-lim.lostTaps {
				t.Errorf("R4 %s: %d touches, %d of them with two fingers; the truth is %d taps with %d fingers (limit: %d lost)", rec.Name, o.touches, o.twoTouches, n, tr["fingers"], lim.lostTaps)
			}
		} else if _, known := tr["touches"]; known && o.taps != [3]int{} { // R9: a scroll has no piece that is a tap
			t.Errorf("R9 %s: %d and %d touches short enough for a tap with one and two fingers", rec.Name, o.taps[1], o.taps[2])
		}
		if o.glitches > lim.glitches || o.glitches > o.rawGlitches && o.rawGlitches > 0 {
			t.Errorf("R6 %s: %d glitches (limit %d; the pad itself has %d)", rec.Name, o.glitches, lim.glitches, o.rawGlitches)
		}
		if lagLimit := map[int]float64{1: 0.020, 2: 0.040}[tr["fingers"]]; o.lag > lagLimit {
			t.Errorf("R10 %s: the output is %.0f ms behind (limit %.0f)", rec.Name, 1000*o.lag, 1000*lagLimit)
		}
	}
}

// TestSweep shows what the numbers of the two-finger position filter do: NOISE2=10 ACCEL2=5000 go test -run TestSweep -v
func TestSweep(t *testing.T) {
	if os.Getenv("SWEEP") == "" {
		t.Skip("set SWEEP=1")
	}
	for _, rest := range []float64{300, 600, 1000, 2000} {
		for _, gain := range []float64{3, 5, 8, 12} {
			cal := testCal
			cal.Motion.Noise2, cal.Motion.Rest2, cal.Motion.Gain2 = 10, rest, gain
			line := fmt.Sprintf("rest2 %5.0f gain2 %3.0f |", rest, gain)
			for _, n := range []string{"tremble45", "diag", "side", "stack", "hscroll", "ghosts_two"} {
				rec, _ := ReadRecording("recordings/" + n + ".pk")
				o := play(rec, cal)
				line += fmt.Sprintf(" %s still %4.2f lag %2.0f gl %2d |", n, o.tremble, 1000*o.lag, o.glitches)
			}
			t.Log(line)
		}
	}
}
