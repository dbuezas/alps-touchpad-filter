// The calibration: measure the numbers of a pad (Cal) from recordings, and refuse a result that makes no sense
// (R11). Each number comes from what the recordings show: a percentile, a longest run, a fit, or the best of a
// few tries measured with the same numbers as the requirement test.
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
)

//go:embed cal.default.json
var defaultCal []byte

// DefaultCal: the numbers of my pad, learned from recordings/ (the test keeps the file in step with them).
// The filter uses them until the calibration has measured the pad it runs on.
func DefaultCal() (cal Cal, err error) {
	err = json.Unmarshal(defaultCal, &cal)
	return
}

// Limits of R10: the output may be this far behind the pad, in seconds, with one and with two fingers.
const LagLimit1, LagLimit2 = 0.020, 0.040

// episodes cuts reports into stays of fingers on the pad, by the pad's own signs only (pressure or picture):
// the calibration cannot use the numbers it is about to measure.
func episodes(reports []Report) [][]Report {
	var out [][]Report
	var cur []Report
	for _, r := range reports {
		if r.Z == 0 && !(r.Pic && r.ColBits != 0 && r.RowBits != 0) {
			continue
		}
		if len(cur) > 0 && r.T-cur[len(cur)-1].T > 0.06 {
			out, cur = append(out, cur), nil
		}
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func percentile(v []float64, p float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

func widest(bits int) (w int) {
	for _, b := range blobs(bits) {
		w = max(w, b[1])
	}
	return
}

// expected says how well a position filter with these numbers expects the positions of one finger: the mean
// log of the chance it gave, before each report, to the position that came.
func expected(eps [][]Report, cal MotionCal) float64 {
	var sum, n float64
	for _, e := range eps {
		var ax [2]axis
		started, last := false, 0.0
		for _, r := range e {
			if r.Z == 0 || r.Pic {
				started = false // a hole: start again after it
				continue
			}
			pos := [2]float64{float64(r.X), float64(r.Y)}
			for i := range ax {
				if !started {
					ax[i].start(pos[i], cal.Noise1)
					continue
				}
				ax[i].predict(r.T-last, [2]float64{cal.Calm, cal.Agile}, math.Exp(-(r.T-last)/cal.Regime))
				_, l := ax[i].update(pos[i], cal.Noise1, 0)
				sum, n = sum+l, n+1
			}
			started, last = true, r.T
		}
	}
	if n == 0 {
		return math.Inf(-1)
	}
	return sum / n
}

// stillWander: how far the position goes from its mean while the fingers do not move (it stays within Still for
// 20 reports): the distance that 99 of 100 reports stay within. 0 when the recordings have no such time.
func stillWander(eps [][]Report) float64 {
	var dev []float64
	for _, e := range eps {
		for k := 0; k+20 <= len(e); k += 10 {
			w := e[k : k+20]
			lo := [2]float64{math.Inf(1), math.Inf(1)}
			hi := [2]float64{math.Inf(-1), math.Inf(-1)}
			var mean [2]float64
			ok := true
			for _, r := range w {
				for d, v := range [2]float64{float64(r.X), float64(r.Y)} {
					lo[d], hi[d], mean[d] = min(lo[d], v), max(hi[d], v), mean[d]+v/20
				}
				ok = ok && r.Z > 0
			}
			if !ok || hi[0]-lo[0] > Still || hi[1]-lo[1] > Still {
				continue
			}
			for _, r := range w {
				dev = append(dev, abs(float64(r.X)-mean[0]), abs(float64(r.Y)-mean[1]))
			}
		}
	}
	if len(dev) < 200 {
		return 0
	}
	return percentile(dev, 0.99)
}

// check: a recording must look like what was asked (R11). A wrong one would teach wrong numbers.
func check(rec *Recording, eps [][]Report) error {
	n, pics := 0, 0
	for _, e := range eps {
		for _, r := range e {
			n++
			if r.Pic {
				pics++
			}
		}
	}
	fingers, taps := rec.Truth["fingers"], rec.Truth["taps"]
	share := float64(pics) / float64(max(n, 1))
	switch {
	case taps == 0 && n < 300:
		return fmt.Errorf("%s: too short (%d reports with a finger down)", rec.Name, n)
	case taps > 0 && (len(eps) < taps*8/10 || len(eps) > taps*12/10):
		return fmt.Errorf("%s: %d taps asked, %d touches seen", rec.Name, taps, len(eps))
	case fingers == 1 && share > 0.4:
		return fmt.Errorf("%s: one finger asked, but %.0f %% of the reports show more than one contact", rec.Name, 100*share)
	case fingers == 2 && share < 0.6:
		return fmt.Errorf("%s: two fingers asked, but only %.0f %% of the reports show more than one contact", rec.Name, 100*share)
	}
	return nil
}

// within refuses a number outside what any pad of this kind can have.
func within(name string, v, lo, hi float64) error {
	if math.IsNaN(v) || v < lo || v > hi {
		return fmt.Errorf("%s = %.4g is outside %.4g to %.4g: the recordings are not what was asked, or this pad is different", name, v, lo, hi)
	}
	return nil
}

// Learn measures a calibration from recordings. A number whose recordings are missing stays as it is in prev
// (notes say which). An error means: nothing may be saved.
func Learn(prev Cal, recs []*Recording) (cal Cal, notes []string, err error) {
	cal = prev
	type taken struct {
		rec *Recording
		eps [][]Report
	}
	var one, two, tap2 []taken
	for _, rec := range recs {
		t := taken{rec, episodes(rec.Reports())}
		if e := check(rec, t.eps); e != nil {
			return prev, nil, e
		}
		switch f, taps := rec.Truth["fingers"], rec.Truth["taps"]; {
		case f == 1 && taps == 0:
			one = append(one, t)
		case f == 2 && taps == 0:
			two = append(two, t)
		case f == 2:
			tap2 = append(tap2, t)
		}
	}
	if len(one) == 0 || len(two) == 0 || len(tap2) == 0 {
		return prev, nil, errors.New("recordings of one finger, of a two-finger scroll and of two-finger taps are all needed")
	}
	m := &cal.Motion
	var errs []error
	need := func(e error) { errs = append(errs, e) }

	// How wide one finger is in the picture, and where the electrodes are (a line through blob centre against
	// exact position). One finger gives a picture only now and then, so this needs a long recording.
	var wx, wy []float64
	var fit [2]struct{ n, se, sp, see, sep float64 }
	for _, t := range one {
		for _, e := range t.eps {
			for _, r := range e {
				cols, rows := blobs(r.ColBits), blobs(r.RowBits)
				if !r.Pic || len(cols) != 1 || len(rows) != 1 || r.Z == 0 {
					continue
				}
				wx, wy = append(wx, float64(cols[0][1])), append(wy, float64(rows[0][1]))
				for i, b := range [][2]int{cols[0], rows[0]} {
					el, pos := float64(b[0])+float64(b[1]-1)/2, float64([2]int{r.X, r.Y}[i])
					f := &fit[i]
					f.n, f.se, f.sp, f.see, f.sep = f.n+1, f.se+el, f.sp+pos, f.see+el*el, f.sep+el*pos
				}
			}
		}
	}
	if len(wx) < 20 {
		notes = append(notes, fmt.Sprintf("only %d pictures of one finger: its width and the electrode positions stay as they were", len(wx)))
	} else {
		cal.OneX, cal.OneY = int(percentile(wx, 0.9)), int(percentile(wy, 0.9))
		cal.MaxX, cal.MaxY = int(slices.Max(wx)), int(slices.Max(wy))
		need(within("width of one finger in columns", float64(cal.MaxX), 1, 6))
		need(within("width of one finger in rows", float64(cal.MaxY), 1, 7))
		for i, f := range fit {
			if d := f.n*f.see - f.se*f.se; d > f.n*f.n { // the finger went over more than a few electrodes
				m.Pitch[i] = (f.n*f.sep - f.se*f.sp) / d
				m.First[i] = (f.sp - m.Pitch[i]*f.se) / f.n
				need(within("distance between electrodes", abs(m.Pitch[i]), 60, 300))
			} else {
				notes = append(notes, "the finger did not go over the whole pad: the electrode positions stay as they were")
			}
		}
	}

	// A ghost is a sign of a second finger while one finger is down. "Two fingers" needs one report more than
	// the longest run of such signs: of weak ones, and of strong ones.
	weak, strong := 0, 0
	for _, t := range one {
		for _, e := range t.eps {
			runW, runS := 0, 0
			for _, r := range e {
				ev, _ := cal.evidence(r)
				if ev > 0 {
					runW++
				} else {
					runW = 0
				}
				if ev == 2 {
					runS++
				} else {
					runS = 0
				}
				weak, strong = max(weak, runW), max(strong, runS)
			}
		}
	}
	cal.Weak, cal.Strong = max(weak+1, 3), max(strong+1, 2)
	need(within("reports of weak signs for two fingers", float64(cal.Weak), 3, 12))
	need(within("reports of strong signs for two fingers", float64(cal.Strong), 2, 6))

	// With two fingers down: how long the pad shows no sign of the second one (Hold), and how long after the
	// first finger the first sign comes (Wait).
	var gaps, first []float64
	for _, t := range append(slices.Clone(two), tap2...) {
		for _, e := range t.eps {
			last, seen := -1.0, false
			sum := 0.0
			for _, r := range e {
				ev, _ := cal.evidence(r)
				if ev > 0 && !seen {
					seen, first = true, append(first, r.T-e[0].T)
				}
				switch ev {
				case 2:
					sum += 1 / float64(cal.Strong)
				case 1:
					sum += 1 / float64(cal.Weak)
				default:
					sum = 0
				}
				if sum >= 1 {
					if last >= 0 && r.T-last > 0.03 {
						gaps = append(gaps, r.T-last)
					}
					last = r.T
				}
			}
		}
	}
	if len(first) < 5 {
		return prev, nil, errors.New("the two-finger recordings show no second finger")
	}
	cal.Wait = percentile(first, 0.85) + 0.005
	need(within("wait before a touch", cal.Wait, 0.015, 0.15))
	if len(gaps) > 0 { // not the longest: once in a while one finger really is up for a moment
		cal.Hold = percentile(gaps, 0.95) + 0.02
	}
	need(within("time the pad loses the second finger", cal.Hold, 0.08, 1.0))

	// The exact position: its noise (from the changes of the step between reports, which a finger makes
	// small), how steady the pressure is, and how often reports come.
	group2reports := func(g []taken) (out [][]Report) {
		for _, t := range g {
			out = append(out, t.eps...)
		}
		return
	}
	for i, group := range [][]taken{one, two} {
		var dd, dz, dt []float64
		for _, t := range group {
			for _, e := range t.eps {
				for k := 2; k < len(e); k++ {
					a, b, c := e[k-2], e[k-1], e[k]
					if a.Z == 0 || b.Z == 0 || c.Z == 0 {
						continue
					}
					dd = append(dd, abs(float64(a.X-2*b.X+c.X)), abs(float64(a.Y-2*b.Y+c.Y)))
					dz = append(dz, abs(float64(c.Z-b.Z)))
					dt = append(dt, c.T-b.T)
				}
			}
		}
		noise := 1.4826 * percentile(dd, 0.5) / math.Sqrt(6)
		press := max(percentile(dz, 0.9), 1)
		lag := percentile(dt, 0.5)
		need(within("noise of the position", noise, 0.2, 40))
		need(within("time between reports", lag, 0.004, 0.05))
		if i == 0 {
			m.Noise1, m.Press1, m.Lag1 = noise, press, lag
		} else {
			m.Noise2, m.Press2, m.Lag2 = noise, press, lag
			// How far the position goes from its mean while two fingers are still: the output must not move then.
			if still := stillWander(group2reports(group)); still > 0 {
				m.Still = still
				need(within("how far the position wanders while two fingers are still", still, 1, 80))
			} else {
				notes = append(notes, "the two fingers were never still: how far the position wanders then stays as it was")
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return prev, nil, err
	}

	// The finger itself: how noisy its position is, how fast it changes its speed when calm and when agile, and
	// how long it stays the one or the other. No rule says which report is calm: the numbers taken are the
	// ones with which the filter expects the one-finger recordings best (it predicts each next report, and
	// the chance it gave to what then came is the measure).
	best := math.Inf(-1)
	found := *m
	for _, noise := range []float64{1, 1.5, 2, 3, 4, 6, 9} {
		for _, calm := range []float64{300, 1000, 3000, 10000} {
			for _, agile := range []float64{30000, 60000, 120000, 250000, 500000} {
				for _, regime := range []float64{0.1, 0.3, 1, 3} {
					try := *m
					try.Noise1, try.Calm, try.Agile, try.Regime = noise, calm, agile, regime
					if l := expected(group2reports(one), try); l > best {
						best, found = l, try
					}
				}
			}
		}
	}
	*m = found

	// The last check (R11): the filter with the new numbers, on the same recordings. One finger must never
	// be two, and every tap must be one touch.
	for _, t := range append(append(slices.Clone(one), two...), tap2...) {
		o := play(t.rec, cal)
		if t.rec.Truth["fingers"] == 1 && o.twoTouches > 0 {
			return prev, nil, fmt.Errorf("with the new numbers, one finger is taken for two in %q", t.rec.Name)
		}
		if n := t.rec.Truth["taps"]; n > 0 && (o.touches != n || o.twoTouches < n*7/10) {
			return prev, nil, fmt.Errorf("with the new numbers, %d taps give %d touches, %d with two fingers, in %q", n, o.touches, o.twoTouches, t.rec.Name)
		}
	}
	return cal, notes, nil
}
