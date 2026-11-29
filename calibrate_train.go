// The learning step of the calibration: turn a folder of recordings into the numbers the filter reads.
// Every pressure number the filter uses is derived here from the recordings; none is fixed in the code.
// No operating-system calls besides reading files, so it runs (and is tested) on any OS.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const ABS_MT_TRACKING_ID = 57

// frame is the state of the raw pad at one report (one SYN) of a recording.
type frame struct {
	t          float64 // seconds from the first event
	x, y, p, n int     // n: the pad's own finger count, 0-4
	touch      bool
	s1ok       bool // the second-finger slot is in use and its position is known
	s1x, s1y   int
	s1new      bool // the second-finger slot changed in this frame
}

func loadFrames(path string) ([]frame, error) {
	evs, err := readCapture(path)
	if err != nil {
		return nil, err
	}
	var st struct {
		x, y, p            int
		touch, f, d, tr, q bool
	}
	type slotState struct {
		x, y       int
		hasX, hasY bool
		id         int
	}
	mt := [2]slotState{{id: -1}, {id: -1}}
	slot, s1new := 0, false
	var out []frame
	for _, r := range evs {
		v := int(r.ev.Value)
		switch r.ev.Type {
		case EV_KEY:
			switch r.ev.Code {
			case BTN_TOUCH:
				st.touch = v != 0
			case BTN_TOOL_FINGER:
				st.f = v != 0
			case BTN_TOOL_DOUBLETAP:
				st.d = v != 0
			case BTN_TOOL_TRIPLETAP:
				st.tr = v != 0
			case BTN_TOOL_QUADTAP:
				st.q = v != 0
			}
		case EV_ABS:
			switch r.ev.Code {
			case ABS_MT_SLOT:
				slot = v
			case ABS_MT_POSITION_X, ABS_MT_POSITION_Y, ABS_MT_TRACKING_ID:
				if slot < 0 || slot > 1 { // the pad follows two fingers only
					break
				}
				s := &mt[slot]
				switch r.ev.Code {
				case ABS_MT_POSITION_X:
					s.x, s.hasX = v, true
				case ABS_MT_POSITION_Y:
					s.y, s.hasY = v, true
				default:
					s.id = v
				}
				s1new = s1new || slot == 1
			case ABS_X:
				st.x = v
			case ABS_Y:
				st.y = v
			case ABS_PRESSURE:
				st.p = v
			}
		case EV_SYN:
			if r.ev.Code != 0 {
				break
			}
			n := 0
			switch {
			case st.q:
				n = 4
			case st.tr:
				n = 3
			case st.d:
				n = 2
			case st.f:
				n = 1
			}
			s1 := mt[1]
			out = append(out, frame{t: r.t - evs[0].t, x: st.x, y: st.y, p: st.p, n: n, touch: st.touch,
				s1ok: s1.id >= 0 && s1.hasX && s1.hasY, s1x: s1.x, s1y: s1.y, s1new: s1new})
			s1new = false
		}
	}
	return out, nil
}

// recordings is one folder of recordings. Each file is read once.
type recordings struct {
	dir   string
	names []string // without ".csv", sorted
	cache map[string][]frame
	err   error // the first file that could not be read
}

func openRecordings(dir string) *recordings {
	r := &recordings{dir: dir, cache: map[string][]frame{}}
	files, _ := filepath.Glob(filepath.Join(dir, "*.csv"))
	for _, f := range files {
		r.names = append(r.names, strings.TrimSuffix(filepath.Base(f), ".csv"))
	}
	sort.Strings(r.names)
	return r
}

// group: the names of all recordings of these kinds. A kind can have several sessions: "taps" (the newest)
// and "taps.1", "taps.2" ... (older ones, kept so that nothing learned is lost).
func (r *recordings) group(kinds ...string) []string {
	var out []string
	for _, n := range r.names {
		for _, k := range kinds {
			if strings.SplitN(n, ".", 2)[0] == k {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

func (r *recordings) has(name string) bool {
	_, err := os.Stat(filepath.Join(r.dir, name+".csv"))
	return err == nil
}

func (r *recordings) load(name string) []frame {
	if fr, ok := r.cache[name]; ok {
		return fr
	}
	fr, err := loadFrames(filepath.Join(r.dir, name+".csv"))
	if err != nil && r.err == nil {
		r.err = err
	}
	r.cache[name] = fr
	return fr
}

func (r *recordings) loadAll(names []string) [][]frame {
	var out [][]frame
	for _, n := range names {
		out = append(out, r.load(n))
	}
	return out
}

// padRange: the coordinate range of the pad as the pad itself reports it (x0, x1, y0, y1). The recording
// step writes it into the first line of each recording; for recordings without it, the extremes seen in
// the data. nil when there is nothing to go by.
func padRange(dir string) []int {
	files, _ := filepath.Glob(filepath.Join(dir, "*.csv"))
	sort.Strings(files)
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		head, _ := bufio.NewReader(fh).ReadString('\n')
		fh.Close()
		if i := strings.Index(head, "range="); i >= 0 {
			var rng []int
			if fields := strings.Fields(head[i+len("range="):]); len(fields) > 0 {
				for _, v := range strings.Split(fields[0], ",") {
					if n, err := strconv.Atoi(v); err == nil {
						rng = append(rng, n)
					}
				}
			}
			if len(rng) == 4 {
				return rng
			}
		}
	}
	var x0, x1, y0, y1 int
	seenX, seenY := false, false
	for _, f := range files {
		evs, _ := readCapture(f)
		for _, r := range evs {
			v := int(r.ev.Value)
			if r.ev.Type == EV_ABS && r.ev.Code == ABS_X {
				if !seenX || v < x0 {
					x0 = v
				}
				if !seenX || v > x1 {
					x1 = v
				}
				seenX = true
			} else if r.ev.Type == EV_ABS && r.ev.Code == ABS_Y {
				if !seenY || v < y0 {
					y0 = v
				}
				if !seenY || v > y1 {
					y1 = v
				}
				seenY = true
			}
		}
	}
	if !seenX || !seenY {
		return nil
	}
	return []int{x0, x1, y0, y1}
}

// touchRuns: maximal runs of consecutive frames where pred is true, as (first, last) indexes.
func touchRuns(fr []frame, pred func(*frame) bool) [][2]int {
	var out [][2]int
	a := -1
	for i := range fr {
		if pred(&fr[i]) {
			if a < 0 {
				a = i
			}
		} else if a >= 0 {
			out = append(out, [2]int{a, i - 1})
			a = -1
		}
	}
	if a >= 0 {
		out = append(out, [2]int{a, len(fr) - 1})
	}
	return out
}

// ---- the finger-count model ----
// Hidden state: 1 or 2 real fingers. Per frame the pad gives three weak clues:
//   count  the pad's own finger count (1, 2, 3+)        - wrong about 10 % of the time in both directions
//   band   the pressure band                            - with two fingers the pressure saturates
//   slot   what the second-finger slot did this frame   - a ghost jumps far, a real finger moves in small steps
// The filter adds the clues up over time; here their weights are counted from recordings with a known
// number of fingers.

const (
	slotNone, slotFirst, slotNear, slotFar = 0, 1, 2, 3
)

type clue struct {
	t                 float64
	count, band, slot int // indexes: count 0-2 (1, 2, 3+ fingers), band into the pressure bands, slot as above
}

// clues: one entry for each frame that counts as touching. bands are the upper limits of the pressure
// bands; frames below pMin are "not touching".
func clues(fr []frame, bands []int, pMin int) []clue {
	var out []clue
	prev := false
	var px, py int
	for i := range fr {
		f := &fr[i]
		if !f.touch || f.p < pMin {
			prev = false
			continue
		}
		c := f.n
		if c > 3 {
			c = 3
		}
		if c == 0 {
			c = 1
		}
		band := len(bands) - 1
		for k, lim := range bands {
			if f.p < lim {
				band = k
				break
			}
		}
		slot := slotNone
		if f.s1new && f.s1ok {
			switch {
			case prev && absI(f.s1x-px)+absI(f.s1y-py) > 300:
				slot = slotFar
			case prev:
				slot = slotNear
			default:
				slot = slotFirst
			}
			prev, px, py = true, f.s1x, f.s1y
		}
		out = append(out, clue{f.t, c - 1, band, slot})
	}
	return out
}

// trimTouches drops the frames within 0.15 s of the start or end of a touch: landing and lifting are not
// clean examples.
func trimTouches(fr []frame) []frame {
	const cut = 0.15
	var out []frame
	for _, r := range touchRuns(fr, func(f *frame) bool { return f.touch }) {
		for i := r[0]; i <= r[1]; i++ {
			if fr[i].t-fr[r[0]].t > cut && fr[r[1]].t-fr[i].t > cut {
				out = append(out, fr[i])
			}
		}
	}
	return out
}

var (
	oneKinds = []string{"one_normal", "one_strokes", "taps"} // recordings with one finger only
	twoKinds = []string{"two_still", "two_slow", "two_side"} // two fingers on the pad (the ends of each touch are cut off)
	// two fingers diagonal, or one above the other: the pad then reports a lower pressure than for one finger.
	// The finger-count model learns from these too, when they were recorded (older calibrations have none).
	twoOdd = []string{"two_diag", "two_diag2", "two_stack"}
)

// trainClues counts how often each clue value occurs with one and with two fingers and returns, for each
// value, the log of the ratio: above 0 speaks for two fingers. Order: count, band, slot.
func trainClues(rec *recordings, bands []int, pMin int) [3][]float64 {
	sizes := [3]int{3, len(bands), 4}
	var cnt [2][3][]float64
	for lab, kinds := range [2][]string{oneKinds, append(append([]string{}, twoKinds...), twoOdd...)} {
		for k := range sizes {
			cnt[lab][k] = make([]float64, sizes[k])
		}
		for _, nm := range rec.group(kinds...) {
			for _, c := range clues(trimTouches(rec.load(nm)), bands, pMin) {
				cnt[lab][0][c.count]++
				cnt[lab][1][c.band]++
				cnt[lab][2][c.slot]++
			}
		}
	}
	var llr [3][]float64
	for k, size := range sizes {
		t1, t2 := 0.0, 0.0
		for v := 0; v < size; v++ {
			t1 += cnt[0][k][v]
			t2 += cnt[1][k][v]
		}
		llr[k] = make([]float64, size)
		for v := 0; v < size; v++ {
			two := (cnt[1][k][v] + 2) / (t2 + 2*float64(size))
			one := (cnt[0][k][v] + 2) / (t1 + 2*float64(size))
			llr[k][v] = math.Log(two / one)
		}
	}
	return llr
}

// ---- the touch limits ----

// quantile: the value at share f of the sorted list (not interpolated).
func quantile(v []int, f float64) int {
	s := append([]int(nil), v...)
	sort.Ints(s)
	i := int(f * float64(len(s)))
	if i > len(s)-1 {
		i = len(s) - 1
	}
	return s[i]
}

// roundTo rounds to `digits` decimals the way a person reads the number (exactly, half to even).
func roundTo(v float64, digits int) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', digits, 64), 64)
	return r
}

// touchGate runs the filter's touch rule on one recording and returns the share of the time counted as
// touching, and the number of touches.
func touchGate(fr []frame, down, soft, up, off int) (float64, int) {
	on, hasSoft, hasBelow := false, false, false
	var tSoft, tBelow, touchT, total float64
	n := 0
	for i := 0; i+1 < len(fr); i++ {
		a := &fr[i]
		dt := fr[i+1].t - a.t
		p := 0
		if a.touch {
			p = a.p
		}
		total += dt
		if !on {
			start := false
			if p >= down {
				start = true
			} else if p >= soft {
				if !hasSoft {
					tSoft, hasSoft = a.t, true
				}
				start = a.t-tSoft >= T_SOFT
			} else {
				hasSoft = false
			}
			if start {
				on = true
				n++
				hasSoft, hasBelow = false, false
			}
		} else {
			if p < off {
				on = false
			} else if p < up {
				if !hasBelow {
					tBelow, hasBelow = a.t, true
				}
				if a.t-tBelow >= T_UP {
					on = false
				}
			} else {
				hasBelow = false
			}
		}
		if on {
			touchT += dt
		}
	}
	return touchT / math.Max(total, 1e-9), n
}

type touchLimits struct {
	down, soft, up, off       int
	wrongNear, missed, splits float64
}

// findTouchLimits chooses the pressure limits that best separate a near finger from a real touch, by
// trying them on the recordings: a near finger should count as touching as little as possible, a real
// touch (also a very light one) as much as possible, and a finger that never lifts should stay ONE touch.
func findTouchLimits(near, real [][]frame) (touchLimits, error) {
	touching := func(recs [][]frame) []int {
		var p []int
		for _, fr := range recs {
			for i := range fr {
				if fr[i].touch {
					p = append(p, fr[i].p)
				}
			}
		}
		return p
	}
	pn, pr := touching(near), touching(real)
	if len(pn) == 0 || len(pr) == 0 {
		return touchLimits{}, fmt.Errorf("the recordings 'near' or 'one_normal' have no touches")
	}
	lo, hi := quantile(pn, 0.5), quantile(pr, 0.6)
	var best touchLimits
	bestCost, found := 0.0, false
	for down := lo; down <= hi; down++ {
		for _, gap := range []int{3, 5, 8, 12} {
			soft := down - gap
			for _, up := range []int{soft - 3, soft - 6, soft - 10, soft - 15} {
				off := roundInt(float64(up) * 0.55)
				wrongNear := 0.0
				for _, fr := range near {
					share, _ := touchGate(fr, down, soft, up, off)
					wrongNear += share
				}
				wrongNear /= float64(len(near))
				seen, extra := 0.0, 0
				for _, fr := range real { // these recordings are one long touch each
					share, n := touchGate(fr, down, soft, up, off)
					seen += share
					if n > 1 {
						extra += n - 1
					}
				}
				missed := 1 - seen/float64(len(real))
				splits := float64(extra) / float64(len(real))
				// float64(): one multiplication and one addition, never fused, so every machine picks the same limits
				cost := wrongNear + missed + float64(0.01*splits)
				if !found || cost < bestCost {
					bestCost, found = cost, true
					best = touchLimits{down, soft, up, off, wrongNear, missed, splits}
				}
			}
		}
	}
	if !found {
		return best, fmt.Errorf("no touch limits found: the 'near' recording presses harder than the real touches")
	}
	return best, nil
}

// trainCalibration learns the calibration from the recordings in dir.
func trainCalibration(dir string) (*Calibration, error) {
	rec := openRecordings(dir)
	var missing []string
	for _, k := range append(append(append([]string{}, oneKinds...), twoKinds...), "near") {
		if len(rec.group(k)) == 0 {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("recordings missing in %s: %s (run: tpfilter calibrate)", dir, strings.Join(missing, ", "))
	}
	near := rec.loadAll(rec.group("near"))
	real := rec.loadAll(rec.group("one_normal", "one_light")) // a finger that stays on the pad
	oneFr := append(append([][]frame{}, real...), rec.loadAll(rec.group("one_strokes"))...)
	if rec.err != nil {
		return nil, rec.err
	}
	// ---- touch limits ----
	lim, err := findTouchLimits(near, real)
	if err != nil {
		return nil, err
	}
	var one, steps []int
	for _, fr := range oneFr {
		for i := range fr {
			f := &fr[i]
			if f.touch && f.n == 1 && f.p >= lim.up {
				one = append(one, f.p)
			}
			// how much the pressure of a resting or moving finger changes from one report to the next
			if i+1 < len(fr) && f.touch && fr[i+1].touch && f.p >= lim.down && fr[i+1].p >= lim.down {
				steps = append(steps, absI(fr[i+1].p-f.p))
			}
		}
	}
	var two []int
	for _, fr := range rec.loadAll(rec.group(twoKinds...)) {
		for i := range fr {
			if fr[i].touch && fr[i].n >= 2 {
				two = append(two, fr[i].p)
			}
		}
	}
	if rec.err != nil {
		return nil, rec.err
	}
	if len(one) == 0 || len(steps) == 0 || len(two) == 0 {
		return nil, fmt.Errorf("the recordings in %s have too few touches to learn from", dir)
	}
	cal := &Calibration{Version: 3, Made: time.Now().Format("2006-01-02 15:04"), Range: padRange(dir)}
	fall := quantile(steps, 0.97) + 1 // a change bigger than this is a finger that lands or lifts
	if fall < 3 {
		fall = 3
	}
	p := &cal.Press
	p.Down, p.Soft, p.Up, p.Off, p.Fall = float64(lim.down), float64(lim.soft), float64(lim.up), float64(lim.off), float64(fall)
	p.Lift1 = float64(quantile(one, 0.05)) // "lifting" is only checked below the usual one-finger pressure
	// two fingers: lighter contact while scrolling
	p.Down2, p.Up2, p.Lift2 = float64(lim.up-20), float64(lim.off+5), float64(lim.up-20)
	cal.Quality.NearCountedAsTouch = roundTo(lim.wrongNear, 3)
	cal.Quality.TouchMissed = roundTo(lim.missed, 3)
	cal.Quality.ExtraTouches = roundTo(lim.splits, 2)
	// ---- pressure bands for the finger-count model: where one finger usually is, and the two-finger level ----
	set := map[int]bool{quantile(two, 0.5): true}
	for _, f := range []float64{0.05, 0.25, 0.5, 0.75, 0.95} {
		set[quantile(one, f)] = true
	}
	var bands []int
	for v := range set {
		bands = append(bands, v)
	}
	sort.Ints(bands)
	bands = append(bands, 1000000)
	llr := trainClues(rec, bands, lim.off)
	if rec.err != nil {
		return nil, rec.err
	}
	cal.Hmm.Count, cal.Hmm.Press, cal.Hmm.Slot = llr[0], llr[1], llr[2]
	for _, b := range bands {
		cal.Hmm.Pb = append(cal.Hmm.Pb, float64(b))
	}
	return cal, nil
}

// writeCalibration writes the file the filter reads at start.
func writeCalibration(cal *Calibration, path string) error {
	b, err := json.MarshalIndent(cal, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
