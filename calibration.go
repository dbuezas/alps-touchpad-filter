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
	"os"
	"path/filepath"
	"slices"
)

//go:embed cal.default.json
var defaultCal []byte

// OwnCal is the calibration made on this pad.
const OwnCal = "/etc/tpfilter/cal.json"

// DefaultCal: the numbers of my pad, learned from recordings/ (the test keeps the file in step with them).
// The filter uses them until the calibration has measured the pad it runs on.
func DefaultCal() (cal Cal, err error) {
	err = json.Unmarshal(defaultCal, &cal)
	return
}

// LoadCal gives this pad's own numbers, or the built-in ones, and where they came from.
func LoadCal() (Cal, string, error) {
	b, err := os.ReadFile(OwnCal)
	if err != nil {
		cal, err := DefaultCal()
		return cal, "built-in (not calibrated on this pad yet)", err
	}
	var cal Cal
	if err := json.Unmarshal(b, &cal); err != nil {
		return cal, OwnCal, fmt.Errorf("%s: %v", OwnCal, err)
	}
	return cal, OwnCal, nil
}

// SaveCal writes the numbers so that a reader never sees half a file.
func SaveCal(cal Cal, path string) error {
	b, err := json.MarshalIndent(cal, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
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

// stillWander: how far the position goes from its mean while the fingers do not move (it stays within Still for
// 20 reports): the distance that this share of the reports stays within. 0 when the recordings have no such time.
func stillWander(eps [][]Report, share float64) float64 {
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
	return percentile(dev, share)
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
	var near []float64 // pressures of a finger near the pad, not touching
	for _, rec := range recs {
		if rec.Truth["near"] == 1 {
			for _, r := range rec.Reports() {
				if r.Z > 0 && !r.Pic {
					near = append(near, float64(r.Z))
				}
			}
			continue
		}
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
	group2reports := func(g []taken) (out [][]Report) {
		for _, t := range g {
			out = append(out, t.eps...)
		}
		return
	}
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
	// Alone: in the middle of a two-finger touch the pad sends no picture for some reports now and then, and
	// then a picture again: mostly the second finger was there all the time, but a person also lifts one
	// finger for a moment and puts it back (gaps of 21 and 102 reports in my calibration of 2026-11-29). Two
	// more than 9 of 10 such gaps end "two fingers". (A gap that is not followed by a picture is a finger that
	// was lifted; a gap before the second finger was first seen is one that had not come yet.)
	var aloneGaps []float64
	for _, t := range two {
		for _, e := range t.eps {
			run, seen := 0, false // a gap counts only after the second finger was seen: before, it had not come yet
			for _, r := range e {
				switch {
				case r.Pic:
					if seen && run > 0 {
						aloneGaps = append(aloneGaps, float64(run))
					}
					run, seen = 0, true
				case r.Z > 0:
					run++
				}
			}
		}
	}
	if len(aloneGaps) > 0 {
		cal.Alone = int(percentile(aloneGaps, 0.9)) + 2
	}
	need(within("reports without a picture that end two fingers", float64(cal.Alone), 3, 30))
	cal.Wait = percentile(first, 0.85) + 0.005
	need(within("wait before a touch", cal.Wait, 0.015, 0.15))
	// Hold: the pad sends the same picture when one of two fingers lifts as when it only loses it for a while,
	// so the two cannot be told apart. Hold covers 3 of 4 of the gaps: when a finger lifts from a scroll, the
	// other one moves the pointer after about 0.2 s; in return a scroll falls to one finger for a moment about
	// 3 times as often as with a hold that covers 19 of 20 gaps (0.47 s on my pad). The choice of how it feels
	// better is mine (2026-11-29).
	if len(gaps) > 0 {
		cal.Hold = percentile(gaps, 0.75) + 0.02
	}
	need(within("time the pad loses the second finger", cal.Hold, 0.08, 1.0))

	// The exact position: its noise (from the changes of the step between reports, which a finger makes
	// small), how steady the pressure is, and how often reports come.
	// With two fingers: the noise of the exact position (from the changes of the step between reports, which a
	// finger makes small), how fast they change their speed (what is left of those changes when the noise is
	// taken out), how steady the pressure is, and how often reports come.
	var dd, dz, dt []float64
	for _, e := range group2reports(two) {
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
	var sq float64
	for _, v := range dd {
		sq += v * v
	}
	m.Noise2 = 1.4826 * percentile(dd, 0.5) / math.Sqrt(6)
	m.Press2 = max(percentile(dz, 0.9), 1)
	m.Lag2 = percentile(dt, 0.5)
	m.Accel2 = math.Sqrt(max(sq/float64(len(dd))-6*m.Noise2*m.Noise2, 0)) / (m.Lag2 * m.Lag2)
	need(within("noise of the position", m.Noise2, 0.2, 40))
	need(within("time between reports", m.Lag2, 0.004, 0.05))
	need(within("how fast two fingers change their speed", m.Accel2, 2000, 500000))

	// The sensitivity: a finger near the pad (on thin cardboard) reaches the pressure of a light touch, so the
	// two cannot be told apart fully (on my pad a near finger's pressure has a median of 96, a real one's of
	// 114). A touch starts where the near finger is in 1 report of 10.
	if len(near) > 300 {
		cal.TouchDown = int(percentile(near, 0.9))
		need(within("pressure at which a touch starts", float64(cal.TouchDown), float64(cal.TouchUp)+1, 127))
	} else {
		notes = append(notes, "no recording of a finger near the pad: the pressure at which a touch starts stays as it was")
	}

	// Firm: the pressure of one finger in the middle of its touches, without the start and the lift, is below
	// this in 1 report of 100.
	var mid []float64
	for _, e := range group2reports(one) {
		for k := 3; k < len(e)-12; k++ {
			if !e[k].Pic && e[k].Z > 0 {
				mid = append(mid, float64(e[k].Z))
			}
		}
	}
	if len(mid) > 300 {
		cal.Firm = int(percentile(mid, 0.01))
		need(within("pressure of a firm finger", float64(cal.Firm), float64(cal.TouchUp), 127))
	} else {
		notes = append(notes, "too little of one finger: the firm pressure stays as it was")
	}

	// The dead zones: how far the position goes from its mean while the fingers do not move. With one finger
	// the zone holds 95 of 100 reports: it is felt at the start of every move of the pointer, so it must be
	// small. With two fingers it holds 99 of 100: a scroll that moves by itself is worse than one that starts
	// a little late.
	for _, z := range []struct {
		name  string
		eps   [][]Report
		share float64
		still *float64
	}{{"one finger", group2reports(one), 0.95, &m.Still1}, {"two fingers", group2reports(two), 0.99, &m.Still2}} {
		if still := stillWander(z.eps, z.share); still > 0 {
			*z.still = still
			need(within("how far the position wanders while "+z.name+" do not move", still, 0.5, 80))
		} else {
			notes = append(notes, "with "+z.name+" there was no time without a move: the dead zone stays as it was")
		}
	}
	if err := errors.Join(errs...); err != nil {
		return prev, nil, err
	}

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
