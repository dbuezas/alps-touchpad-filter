// The filter itself: no operating-system calls in this file, so it runs the same on the real pad (daemon_linux.go)
// and on recordings (replay.go, on any OS). See README.md for what each step is for.
package main

import (
	"math"
	"sort"
)

// event codes (linux/input-event-codes.h)
const (
	EV_SYN, EV_KEY, EV_ABS                                                    = 0, 1, 3
	ABS_X, ABS_Y, ABS_PRESSURE                                                = 0, 1, 24
	ABS_MT_SLOT, ABS_MT_POSITION_X, ABS_MT_POSITION_Y                         = 47, 53, 54
	BTN_LEFT, BTN_RIGHT, BTN_MIDDLE, BTN_TOUCH                                = 272, 273, 274, 330
	BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP, BTN_TOOL_TRIPLETAP, BTN_TOOL_QUADTAP = 325, 333, 334, 335
	INPUT_PROP_POINTER, INPUT_PROP_BUTTONPAD                                  = 0, 2
)

// ---- Numbers that do not depend on the pad (the pad's own numbers come from the calibration file) ----
const (
	HMM_STAY       = 0.995      // chance per frame that the number of fingers stays the same
	HMM_HI, HMM_LO = 0.98, 0.05 // decide "two" above HI, back to "one" below LO
	HMM_EXIT       = 0.15       // s the model must say "one finger" before a two-finger gesture ends
	T_SOFT2        = 0.03       // s two light fingers must stay at the two-finger pressure to start a touch
	T_SOFT         = 0.10       // s a very light finger must stay at P_SOFT to start a touch
	T_UP           = 0.06       // s the pressure must stay below P_UP to end a touch
	ROLLBACK       = 0.15       // s: at a lift, the pointer is put back to where it was when the pressure began to fall
	JUMP2_R        = 300        // with two fingers, a one-frame move this big is the pad switching fingers
	SPIKE2_R       = 40         // a sudden step this big after a quiet frame is checked against the next frame
	PREDICT        = 0.035      // s: positions are predicted at most this far ahead of the last real one
	ONE_LATE       = 0.014      // s: with one finger the pad reports every 10 ms; later than this = fill in
	ONE_MIN_R      = 300        // units/s: slower than this is "still", no prediction
	WEIGHT         = 0.045      // s: how far the scroll runs behind the fingers (more = softer and heavier)
	V_MIN_R        = 150        // units/s (averaged): slower than this is "still", no prediction
	ACC_SLOW       = 0.42       // scroll gain at slow finger speed
	ACC_FAST       = 2.1        // scroll gain at fast finger speed
	ACC_V0_R       = 435.0      // finger speed (units/s) where the gain starts to rise
	ACC_V1_R       = 8700.0     // ... and where it reaches ACC_FAST
	ACC_EXP        = 1.3
	COAST_START_R  = 350    // output units/s needed at lift to start gliding
	COAST_STOP_R   = 60     // glide ends below this speed
	GLIDE_WAIT     = 0.30   // s the fingers may take to leave the pad after the last good report of the swipe
	COAST_TAU      = 0.35   // s: the glide speed falls to 37 % in this time
	OUT_PAD_R      = 6000   // the virtual pad is this much larger on every side, so a glide never hits its edge
	FAR_R          = 300    // a second-finger position that moves this far in one frame is a ghost
	QUIET_R        = 15     // a frame that moved less than this was "quiet" (for the spike check)
	LAND           = 0.08   // s after a touch starts in which a fast pressure rise also holds the pointer
	SNAP_DIST_R    = 70     // units of two-finger travel before the scroll direction is decided
	SNAP_V, SNAP_H = 50, 30 // degrees: within 50 of vertical = only up/down; within 30 of horizontal = only sideways
	CLICK_HOLD     = 0.075  // s to hold the pointer around a click, only on a pad whose surface is the button
	SETTLE         = 0.15   // s to hold the pointer after two fingers became one
	GAP            = 0.05   // s without data that counts as a dropout
	YOUNG          = 0.15   // s: in a touch younger than this, a second finger needs no "undo" step
	GLIDE_MIN_R    = 60     // units (2 mm) the fingers must have travelled for a glide: a tap's jitter must not
	// start one (the glide keeps the virtual fingers down, and then the desktop sees no tap, so no right click)
	JUMP_R = 150 // a move this big right after a dropout is not a real move
)

// All distances and speeds with _R are for a pad that is 2000 units wide; NewFilter scales them to the pad.

var HMM_LP0 = math.Log(0.2 / 0.8) // a new touch starts as "probably one finger"

type AbsInfo struct{ Value, Min, Max, Fuzz, Flat, Resolution int32 }

type Event struct {
	Type, Code uint16
	Value      int32
}

// Sink is where the clean events go: the virtual pad, or a list in the replay test.
type Sink interface {
	Write(typ, code uint16, value int32)
	Syn()
}

// Calibration holds every number that depends on the pad. calibrate makes it from recordings
// (calibrate_train.go) and writes it as JSON; the filter reads Press and Hmm only.
type Calibration struct {
	Version int    `json:"version"`
	Made    string `json:"made"`
	Range   []int  `json:"range"` // x0, x1, y0, y1 as the pad reports it
	Press   struct {
		Down  float64 `json:"down"`
		Soft  float64 `json:"soft"`
		Up    float64 `json:"up"`
		Off   float64 `json:"off"`
		Fall  float64 `json:"fall"`
		Lift1 float64 `json:"lift1"`
		Down2 float64 `json:"down2"`
		Up2   float64 `json:"up2"`
		Lift2 float64 `json:"lift2"`
	} `json:"press"`
	Quality struct { // how well the touch limits did on the recordings; for the person, the filter ignores it
		NearCountedAsTouch float64 `json:"near_counted_as_touch"`
		TouchMissed        float64 `json:"touch_missed"`
		ExtraTouches       float64 `json:"extra_touches"`
	} `json:"quality"`
	Hmm struct {
		Count []float64 `json:"count"`
		Pb    []float64 `json:"pb"`
		Press []float64 `json:"press"`
		Slot  []float64 `json:"slot"`
	} `json:"hmm"`
	Picture *PictureCal `json:"picture,omitempty"` // only used when the raw reader gives pictures (picture.go)
}

type twoState struct {
	refHas               bool
	outx, outy           int
	curHas               bool
	cx, cy               float64
	axis                 string
	lastHas              bool
	lastx, lasty         int
	pendHas              bool
	pendx, pendy         int
	pstep                int
	vx, vy, emax, emay   float64
	instx, insty         float64
	pt                   float64
	predHas              bool
	predx, predy         float64
	folHas               bool
	folx, foly, fvx, fvy float64
	ft                   float64
	pmHas                bool
	pmx, pmy             float64
	travx, travy, spd    float64
}

type histE struct {
	t       float64
	x, y, p int
}
type glideE struct{ t, vx, vy float64 }

type Filter struct {
	cal      *Calibration
	out      Sink
	Mode     string // "on" or "single" (one finger only); "raw" and "off" are handled by the daemon
	clickpad bool
	Axo, Ayo AbsInfo // the virtual pad's range
	Ap       AbsInfo

	jump, jump2, spike2, oneMin, vMin, coastStart, coastStop, snapDist, accV0, accV1, far, quiet, glideMin float64

	st struct { // raw state from the pad
		x, y, p         int
		touch, rawtouch int
		s1x, s1y        int
		s1has, s1new    bool
		bl, br, bm      int
		picKnown, pic   bool // this report came with picture events; the pad sent a picture
		xm, ym          int
	}
	pc   int      // what the picture of this report says (picNo ... picSplit), or -1 without picture events
	sent struct { // what the virtual pad shows now
		x, y, p     int
		hasXY, hasP bool
		touch, n    int
		bl, br, bm  int
	}
	offx, offy int // jump compensation, cleared when the finger lifts
	hm         struct {
		lp         float64
		s1x, s1y   int
		s1has      bool
		seen2, low float64
	}
	cand struct { // pointer position when the possible second finger appeared
		has, undone bool
		x, y        int
	}
	slot    int
	lastRaw struct {
		has  bool
		x, y int
		t    float64
	}
	toolOn map[uint16]int32
	eff    struct {
		touch           int
		lifting         bool
		prevP           int
		t0              float64
		landing, landed bool
		soft, below     float64
	}
	held struct { // "hold the pointer still" state
		on, reanchor bool
		x, y         int
		until        float64
	}
	hist  []histE  // recent one-finger output positions with their pressure, for the lift rollback
	glide struct { // momentum after a two-finger swipe
		on                    bool
		vx, vy, t, x, y, last float64
		hist                  []glideE
	}
	one struct { // one-finger prediction state
		x, y         int
		t, vx, vy    float64
		predHas      bool
		predx, predy int
	}
	two    twoState       // two-finger smoothing state
	Stats  map[string]int // counted since the last log line
	Totals map[string]int // counted since the start (the replay test reads this)
}

func roundInt(v float64) int { return int(math.RoundToEven(v)) }
func absI(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
func clampI(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// NewFilter makes a filter for a pad with these axes. It returns the axes the virtual pad must have.
func NewFilter(cal *Calibration, ax, ay, ap AbsInfo, clickpad bool, out Sink) *Filter {
	f := &Filter{cal: cal, out: out, Mode: "on", clickpad: clickpad, Ap: ap}
	// the kernel gives no resolution for this pad; it is 69 x 50 mm, so tell libinput (units per mm)
	if ax.Resolution == 0 {
		ax.Resolution = int32(roundInt(float64(ax.Max-ax.Min) / 69))
	}
	if ay.Resolution == 0 {
		ay.Resolution = int32(roundInt(float64(ay.Max-ay.Min) / 50))
	}
	u := float64(ax.Max-ax.Min) / 2000.0 // this pad's units per "reference unit"
	f.jump, f.jump2, f.spike2, f.oneMin, f.vMin = JUMP_R*u, JUMP2_R*u, SPIKE2_R*u, ONE_MIN_R*u, V_MIN_R*u
	f.coastStart, f.coastStop, f.snapDist = COAST_START_R*u, COAST_STOP_R*u, SNAP_DIST_R*u
	f.accV0, f.accV1, f.far, f.quiet = ACC_V0_R*u, ACC_V1_R*u, FAR_R*u, QUIET_R*u
	f.glideMin = GLIDE_MIN_R * u
	pad := int32(OUT_PAD_R * u)
	f.Axo = AbsInfo{ax.Value, ax.Min - pad, ax.Max + pad, 0, 0, ax.Resolution}
	f.Ayo = AbsInfo{ay.Value, ay.Min - pad, ay.Max + pad, 0, 0, ay.Resolution}
	f.hm.lp = HMM_LP0
	f.eff.landed = true
	f.toolOn = map[uint16]int32{}
	f.pc = -1
	f.Stats = map[string]int{}
	f.Totals = map[string]int{}
	return f
}

// Active says if the filter needs a call every 10 ms (a finger is on the pad, or the page is gliding).
func (f *Filter) Active() bool { return f.st.rawtouch != 0 || f.glide.on }

// Feed takes one event from the pad. At the end of a report (SYN) it writes the clean report.
func (f *Filter) Feed(ev Event, now float64) {
	switch ev.Type {
	case EV_ABS:
		switch {
		case ev.Code == ABS_MT_SLOT:
			f.slot = int(ev.Value)
		case ev.Code == ABS_MT_POSITION_X && f.slot == 1:
			if !f.st.s1has {
				f.st.s1y = 0
			}
			f.st.s1x, f.st.s1has, f.st.s1new = int(ev.Value), true, true
		case ev.Code == ABS_MT_POSITION_Y && f.slot == 1:
			if !f.st.s1has {
				f.st.s1x = 0
			}
			f.st.s1y, f.st.s1has, f.st.s1new = int(ev.Value), true, true
		case ev.Code == ABS_X:
			f.st.x = int(ev.Value)
		case ev.Code == ABS_Y:
			f.st.y = int(ev.Value)
		case ev.Code == ABS_PRESSURE:
			f.st.p = int(ev.Value)
		}
	case EV_KEY:
		switch ev.Code {
		case BTN_TOUCH:
			f.st.rawtouch = int(ev.Value)
		case BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP, BTN_TOOL_TRIPLETAP, BTN_TOOL_QUADTAP:
			f.toolOn[ev.Code] = ev.Value
		case BTN_LEFT:
			f.st.bl = int(ev.Value)
		case BTN_RIGHT:
			f.st.br = int(ev.Value)
		case BTN_MIDDLE:
			f.st.bm = int(ev.Value)
		}
	case EV_PICTURE:
		switch ev.Code {
		case PIC_NONE:
			f.st.picKnown, f.st.pic, f.st.xm, f.st.ym = true, false, 0, 0
		case PIC_X:
			f.st.picKnown, f.st.pic, f.st.xm = true, true, int(ev.Value)
		case PIC_Y:
			f.st.picKnown, f.st.pic, f.st.ym = true, true, int(ev.Value)
		}
	case EV_SYN:
		if ev.Code == 0 {
			f.Stats["frames"]++
			f.pc = -1
			if f.st.picKnown && f.cal.Picture != nil {
				f.pc = f.cal.Picture.class(f.st.pic, f.st.xm, f.st.ym)
				f.Stats["pictures"]++
			}
			f.st.picKnown = false // a report without picture events (the raw reader stopped) uses the kernel's count again
			f.Emit(now, true)
		}
	}
}

// ReleaseAll lifts everything on the virtual pad and forgets what the filter knew (the mode changed).
func (f *Filter) ReleaseAll() {
	f.out.Write(EV_ABS, ABS_PRESSURE, 0)
	for _, c := range VirtualKeys {
		f.out.Write(EV_KEY, c, 0)
	}
	f.out.Syn()
	f.sent.touch, f.sent.n, f.sent.p, f.sent.hasP, f.sent.bl, f.sent.br, f.sent.bm = 0, 0, 0, true, 0, 0, 0
	f.glide.on = false
	f.st.rawtouch, f.st.bl, f.st.br, f.st.bm = 0, 0, 0, 0
	f.eff.touch = 0
}

// Idle is for the time when the filter does not own the pad (mode "off").
func (f *Filter) Idle() {
	f.glide.on = false
	f.st.rawtouch = 0
	f.eff.touch = 0
}

// VirtualKeys are the keys the virtual pad has.
var VirtualKeys = []uint16{BTN_LEFT, BTN_RIGHT, BTN_MIDDLE, BTN_TOUCH, BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP}

// gate: the pad says "touch" for a hovering finger too. Decide from pressure, and spot a lifting finger.
func (f *Filter) gate(now float64, frame bool) {
	c := &f.cal.Press
	st, eff := &f.st, &f.eff
	many := f.toolOn[BTN_TOOL_DOUBLETAP] != 0 || f.toolOn[BTN_TOOL_TRIPLETAP] != 0 || f.toolOn[BTN_TOOL_QUADTAP] != 0 || f.pc >= picWide
	// The pad itself counts two fingers: use the lighter two-finger numbers. Two fingers that are not exactly
	// side by side give LESS pressure than one finger on my pad (about 104 against 118), so with the
	// one-finger numbers their touch would start late, break up, or never start.
	twoNow := many
	pDown, pUp := c.Down, c.Up
	if twoNow {
		pDown, pUp = c.Down2, c.Up2
	}
	p := float64(st.p)
	if st.rawtouch == 0 {
		eff.touch = 0
	} else if eff.touch == 0 {
		// A touch starts at once at the one-finger pressure. Below that it must last: a very light finger
		// for T_SOFT, and two light fingers (the pad counts two) for T_SOFT2. Without that wait, the pressure
		// that flickers for one or two reports while two fingers lift would start tiny touches, and the
		// desktop takes each one for a tap (a click).
		var start bool
		light, wait := c.Soft, T_SOFT
		if twoNow && pDown < light {
			light, wait = pDown, T_SOFT2
		}
		if p >= c.Down {
			start = true
		} else if p >= light {
			if eff.soft == 0 {
				eff.soft = now
			}
			// only a report from the pad can end the wait: between reports the pressure is an old value
			start = frame && now-eff.soft >= wait
		} else {
			eff.soft = 0
		}
		if start {
			eff.touch, eff.t0, eff.landing, eff.landed, eff.soft, eff.below = 1, now, false, false, 0, 0
		}
	} else {
		if f.pc >= picWide {
			// The picture shows two fingers, so they are on the pad whatever the pressure says. With two fingers
			// that are not side by side, the pad's pressure falls to 0-16 for 2 or 3 reports in the middle of
			// a touch (5 % of the reports of a diagonal scroll in testdata/raw, none with one finger). Hold
			// still as for a lift, but the touch ends only when the picture or the pad's touch ends.
			if p >= pUp {
				eff.below = 0
			} else if eff.below == 0 {
				eff.below = now
			}
		} else if p < c.Off {
			eff.touch = 0
		} else if p < pUp {
			if eff.below == 0 {
				eff.below = now
			} else if now-eff.below >= T_UP {
				eff.touch = 0
			}
		} else {
			eff.below = 0
		}
	}
	if st.rawtouch == 0 {
		eff.soft = 0
	}
	if eff.touch == 0 {
		eff.below = 0
	}
	st.touch = eff.touch
	prev := float64(eff.prevP)
	if eff.touch == 0 {
		eff.lifting, eff.landing = false, false
	} else if !eff.landed && now > eff.t0 {
		// still coming down: pressure keeps rising fast. Done when the rise stops or after LAND seconds.
		if now-eff.t0 < LAND && p >= prev+c.Fall {
			eff.landing = true
		} else {
			eff.landing, eff.landed = false, true
		}
	}
	lift := c.Lift1
	if twoNow {
		lift = c.Lift2
	}
	if eff.touch == 0 {
	} else if !eff.lifting && p <= prev-c.Fall && p < lift {
		eff.lifting = true
		f.Stats["lifts"]++
	} else if eff.lifting && p >= prev && eff.below == 0 {
		eff.lifting = false // pressure stopped falling: it was not a lift
	}
	if eff.touch != 0 && eff.below != 0 {
		eff.lifting = true // below P_UP: hold until it ends or recovers
	}
	eff.prevP = st.p
}

// hmmFrame adds the clues of one report to the model's belief (hm.lp: above 0 speaks for two fingers).
func (f *Filter) hmmFrame(now float64) {
	st, sent, hm := &f.st, &f.sent, &f.hm
	rawc := 0
	for c, k := range map[uint16]int{BTN_TOOL_FINGER: 1, BTN_TOOL_DOUBLETAP: 2, BTN_TOOL_TRIPLETAP: 3, BTN_TOOL_QUADTAP: 4} {
		if f.toolOn[c] != 0 && k > rawc {
			rawc = k
		}
	}
	if rawc == 0 {
		rawc = 1
	}
	if rawc >= 2 || f.pc >= picWide {
		hm.seen2 = now
	}
	if rawc >= 2 && sent.n == 1 {
		f.Stats["ghosts"]++
	}
	band := len(f.cal.Hmm.Pb) - 1
	for i, lim := range f.cal.Hmm.Pb {
		if float64(st.p) < lim {
			band = i
			break
		}
	}
	slot := 0 // second-finger slot: 0 unchanged, 1 first seen, 2 small step, 3 far jump (ghost)
	if st.s1new && st.s1has {
		switch {
		case hm.s1has && float64(absI(st.s1x-hm.s1x)+absI(st.s1y-hm.s1y)) > f.far:
			slot = 3
		case hm.s1has:
			slot = 2
		default:
			slot = 1
		}
		hm.s1x, hm.s1y, hm.s1has = st.s1x, st.s1y, true
	}
	st.s1new = false
	pr := 1 / (1 + math.Exp(-hm.lp))
	pr = pr*HMM_STAY + (1-pr)*(1-HMM_STAY)
	ci := rawc
	if ci > 3 {
		ci = 3
	}
	lp := math.Log(pr/(1-pr)) + f.cal.Hmm.Press[band]
	if f.pc >= 0 {
		// The picture replaces the pad's count and the second-finger position: both are made from it, and the
		// count flickers between one and two while the picture stays the same.
		lp += f.cal.Picture.W[f.pc]
	} else {
		lp += f.cal.Hmm.Count[ci-1] + f.cal.Hmm.Slot[slot]
	}
	hm.lp = math.Max(-12, math.Min(12, lp))
}

func (f *Filter) resetHmm() {
	f.hm.lp, f.hm.s1has, f.hm.seen2, f.hm.low = HMM_LP0, false, 0, 0
	f.cand.has = false
}

func (f *Filter) resetOne() {
	f.one.t, f.one.vx, f.one.vy, f.one.predHas = 0, 0, 0, false
}

// Emit writes the clean report for the time `now`. frame is true when the pad just sent a report, and
// false for the 10 ms ticks in between.
func (f *Filter) Emit(now float64, frame bool) {
	st, sent, eff, held, glide, two, one, hm, cand := &f.st, &f.sent, &f.eff, &f.held, &f.glide, &f.two, &f.one, &f.hm, &f.cand
	out := f.out
	axMin, axMax, ayMin, ayMax := int(f.Axo.Min), int(f.Axo.Max), int(f.Ayo.Min), int(f.Ayo.Max)
	f.gate(now, frame)
	// --- momentum: the page glides on after a fast two-finger swipe ---
	if glide.on {
		dt := math.Max(0, now-glide.last)
		glide.last = now
		glide.x += glide.vx * dt
		glide.y += glide.vy * dt
		k := math.Exp(-dt / COAST_TAU)
		glide.vx *= k
		glide.vy *= k
		inside := float64(axMin) < glide.x && glide.x < float64(axMax) && float64(ayMin) < glide.y && glide.y < float64(ayMax)
		if st.touch != 0 {
			// A new touch while the page glides: stop the glide, but do NOT lift the virtual fingers. To the
			// desktop the two fingers just stopped and go on: a lift and a new touch 10 ms later looks like a
			// tap to it (a right or left click), and nobody can lift and touch again that fast anyway.
			// The new touch goes on from where the glide stopped, without a jump; if it is one finger, the
			// finger-count model switches to one as usual.
			glide.on = false
			two.refHas, two.curHas = false, false
			f.offx, f.offy = sent.x-st.x, sent.y-st.y
			f.lastRaw.has = false
			held.on, held.until = false, 0
			// the finger-count model starts again from "two fingers"; what it saw while the fingers were
			// lifting (one finger, then none) must not end the gesture at once
			f.hm.low, f.hm.lp, f.hm.seen2 = 0, 12, now
			f.cand.has = false
			f.Stats["catches"]++
			f.Totals["catches"]++
		} else if !inside || math.Abs(glide.vx)+math.Abs(glide.vy) < f.coastStop {
			// the end of the glide: lift the two virtual fingers
			out.Write(EV_ABS, ABS_PRESSURE, 0)
			out.Write(EV_KEY, BTN_TOUCH, 0)
			out.Write(EV_KEY, BTN_TOOL_DOUBLETAP, 0)
			out.Syn()
			sent.touch, sent.n, sent.p, sent.hasP = 0, 0, 0, true
			glide.on = false
			two.refHas, two.curHas = false, false
			eff.touch, st.touch = 0, 0 // a new touch starts cleanly on the next frame
			return
		} else {
			gx, gy := roundInt(glide.x), roundInt(glide.y)
			if gx != sent.x {
				out.Write(EV_ABS, ABS_X, int32(gx))
			}
			if gy != sent.y {
				out.Write(EV_ABS, ABS_Y, int32(gy))
			}
			if gx != sent.x || gy != sent.y {
				out.Syn()
				sent.x, sent.y = gx, gy
			}
			return
		}
	}
	lifted2 := st.touch == 0 && sent.touch != 0 && sent.n == 2 && now-glide.t < GLIDE_WAIT
	if lifted2 {
		// the speed of the swipe: the SECOND fastest report of the last 150 ms. The very last report is
		// often already slower (the fingers are leaving), and a single report can be a jump (one finger
		// left first), so neither the last one nor the fastest one may decide alone.
		var hs []glideE
		for _, h := range glide.hist {
			if glide.t-h.t <= 0.15 {
				hs = append(hs, h)
			}
		}
		sp := func(h glideE) float64 { return math.Abs(h.vx) + math.Abs(h.vy) }
		sort.SliceStable(hs, func(i, j int) bool { return sp(hs[i]) < sp(hs[j]) })
		n := len(hs)
		glide.vx, glide.vy = 0, 0
		if n >= 2 {
			glide.vx, glide.vy = hs[n-2].vx, hs[n-2].vy
		}
		if n > 0 && (n < 2 || sp(hs[n-2]) < 0.2*sp(hs[n-1])) && now-eff.t0 < 0.35 {
			// a very short swipe (the whole touch was shorter than 0.35 s): only one report really moved.
			// Use it, a little slower to be safe. After a longer touch, one moving report is a lift artefact.
			glide.vx, glide.vy = 0.7*hs[n-1].vx, 0.7*hs[n-1].vy
		}
		ref := math.Abs(glide.vx) + math.Abs(glide.vy)
		moved, agree := 0, 0
		for _, h := range hs {
			if sp(h) > 0.2*ref { // the reports that really moved ...
				moved++
				if h.vx*glide.vx+h.vy*glide.vy > 0 { // ... and went the same way
					agree++
				}
			}
		}
		differ := float64(agree) < 0.5*float64(moved)
		if differ {
			glide.vx, glide.vy = 0, 0
		}
		why := "glide"
		switch {
		case n == 0:
			why = "few reports"
		case differ:
			why = "directions differ"
		case math.Abs(glide.vx)+math.Abs(glide.vy) < f.coastStart:
			why = "too slow"
		}
		f.Totals["lift2: "+why]++
		glide.hist = glide.hist[:0]
	}
	if lifted2 && math.Abs(glide.vx)+math.Abs(glide.vy) >= f.coastStart && st.bl == 0 && st.br == 0 && st.bm == 0 &&
		math.Abs(two.travx)+math.Abs(two.travy) >= f.glideMin {
		glide.on, glide.x, glide.y, glide.last = true, float64(sent.x), float64(sent.y), now
		f.Stats["glides"]++
		f.Totals["glides"]++
		f.offx, f.offy = 0, 0
		held.on, held.until = false, 0
		return
	}
	// --- how many fingers? a two-state hidden Markov model (see analysis/model.py) ---
	n := sent.n
	changed := false
	undoHas, undox, undoy := false, 0, 0
	// The model reads every report from the moment the pad feels something, also the ones before the touch
	// starts here (the pressure is still rising then): a two-finger tap has only 5 or 6 reports in all.
	if st.rawtouch == 0 {
		f.resetHmm()
	} else if frame {
		f.hmmFrame(now)
	}
	if st.touch == 0 {
		n = 0
		cand.has = false
	} else {
		if sent.n == 0 {
			n = 1
			cand.has = false
		}
		prob := 1 / (1 + math.Exp(-hm.lp))
		if n == 1 {
			// remember where the pointer was when a second finger became likely, to put it back later
			if prob > 0.5 && !cand.has && sent.hasXY {
				cand.has, cand.x, cand.y, cand.undone = true, sent.x, sent.y, false
			} else if prob < 0.2 {
				cand.has = false
			}
			if prob > HMM_HI && now-hm.seen2 < 0.3 { // the pad itself must have counted 2 lately
				// (a touch younger than YOUNG has moved nothing that must be put back: go to two at once, so
				// that a quick two-finger tap is a two-finger tap)
				if cand.has && !cand.undone && now-eff.t0 >= YOUNG {
					undoHas, undox, undoy = true, cand.x, cand.y
					cand.undone = true
				} else {
					n, changed = 2, true
					f.Stats["twos"]++
				}
			}
		} else if n == 2 {
			// back to one finger only when the model says so for HMM_EXIT seconds without a break
			if prob >= HMM_LO {
				hm.low = 0
			} else if hm.low == 0 {
				hm.low = now
			} else if now-hm.low >= HMM_EXIT {
				n, changed = 1, true
				cand.has = false
				hm.low = 0
			}
		}
	}
	if f.Mode == "single" && n == 2 { // one-finger mode: never two
		n, changed = 1, false
	}
	// hold only while 2 fingers are probably becoming 1 (the position then jumps to the finger that is left)
	pending := st.touch != 0 && sent.n == 2 && n == 2 && hm.lp < 0
	// --- dropout jump compensation ---
	if st.touch != 0 && sent.touch != 0 && f.lastRaw.has {
		dx, dy := st.x-f.lastRaw.x, st.y-f.lastRaw.y
		d := float64(absI(dx) + absI(dy))
		if (now-f.lastRaw.t > GAP && d > f.jump) || (sent.n == 2 && d > f.jump2) {
			f.offx -= dx
			f.offy -= dy
			f.Stats["jumps"]++
		}
	}
	if st.touch == 0 {
		f.offx, f.offy = 0, 0
		held.on, held.until = false, 0
	}
	f.lastRaw.has = st.touch != 0
	f.lastRaw.x, f.lastRaw.y, f.lastRaw.t = st.x, st.y, now
	// --- hold the pointer still while the data cannot be trusted ---
	//  - a finger is lifting (pressure falls fast): the point drifts,
	//  - the finger count is changing: the pad's one position jumps between "middle of both fingers" and
	//    "the finger that is left",
	//  - shortly after 2 fingers became 1: the last finger is most likely on its way up too.
	if changed {
		held.reanchor = true
		if sent.n == 2 && n == 1 {
			held.until = now + SETTLE
		}
	}
	if f.clickpad && st.touch != 0 && (st.bl != sent.bl || st.br != sent.br || st.bm != sent.bm) {
		held.until = math.Max(held.until, now+CLICK_HOLD)
	}
	want := st.touch != 0 && sent.touch != 0 && sent.hasXY && (eff.lifting || eff.landing || pending || now < held.until)
	if want && !held.on {
		held.on, held.x, held.y, held.reanchor = true, sent.x, sent.y, held.reanchor && changed
	}
	if held.on && (eff.lifting || eff.landing || now < held.until) {
		held.reanchor = true
	}
	if held.on && !want {
		// a ghost that went away: just go on (the few ms of real movement catch up, nobody sees it).
		// anything else: go on from the held position, so the pointer does not jump.
		if held.reanchor && st.touch != 0 {
			f.offx, f.offy = held.x-st.x, held.y-st.y
		}
		held.on, held.reanchor = false, false
	}
	x := clampI(st.x+f.offx, axMin, axMax)
	y := clampI(st.y+f.offy, ayMin, ayMax)
	if held.on {
		x, y = held.x, held.y
	}
	// --- one finger: when the pad's reports come late (ghost packets halve its rate), fill the gap ---
	if n == 1 && sent.n == 1 && !held.on && st.touch != 0 && sent.touch != 0 {
		if frame {
			if one.t != 0 && 0.004 < now-one.t && now-one.t < 0.08 {
				dt := now - one.t
				vx, vy := float64(x-one.x)/dt, float64(y-one.y)/dt
				if math.Abs(vx)+math.Abs(vy) >= f.oneMin {
					one.vx, one.vy = vx, vy
				} else {
					one.vx, one.vy = 0, 0
				}
			} else {
				one.vx, one.vy = 0, 0
			}
			one.x, one.y, one.t = x, y, now
		} else if one.t != 0 && now-one.t > ONE_LATE {
			ahead := math.Min(now-one.t, PREDICT)
			x = roundInt(float64(one.x) + one.vx*ahead)
			y = roundInt(float64(one.y) + one.vy*ahead)
		}
		// do not step back against the direction of travel after a prediction
		if one.predHas {
			if one.vx != 0 && float64(x-one.predx)*one.vx < 0 {
				x = one.predx
			}
			if one.vy != 0 && float64(y-one.predy)*one.vy < 0 {
				y = one.predy
			}
		}
		one.predHas, one.predx, one.predy = true, x, y
	} else {
		f.resetOne()
	}
	if undoHas && st.touch != 0 {
		f.offx += undox - x
		f.offy += undoy - y
		x, y = undox, undoy
		f.resetOne()
	}
	// --- two fingers: steady the one position the pad gives, and shape the scroll ---
	if n == 2 && sent.n == 2 && !held.on && st.touch != 0 {
		if !two.refHas {
			cx, cy, curHas := two.cx, two.cy, two.curHas
			*two = twoState{refHas: true, outx: sent.x, outy: sent.y, curHas: curHas, cx: cx, cy: cy}
		}
		if frame {
			// spike gate (no lag in normal use): a big step right after a quiet frame waits one frame
			lx, ly := x, y
			if two.lastHas {
				lx, ly = two.lastx, two.lasty
			}
			step := absI(x-lx) + absI(y-ly)
			moved := true
			if two.pendHas {
				px, py := two.pendx, two.pendy
				two.pendHas = false
				if absI(x-px)+absI(y-py) < step { // the move went on
					two.pstep = step
				} else { // the spike went back
					two.pstep = 0
				}
				two.lastHas, two.lastx, two.lasty = true, x, y
			} else if float64(step) > f.spike2 && float64(two.pstep) < f.quiet {
				two.pendHas, two.pendx, two.pendy = true, x, y
				moved = false
			} else {
				two.pstep = step
				two.lastHas, two.lastx, two.lasty = true, x, y
			}
			if moved {
				dt := 0.0
				if two.pt != 0 {
					dt = now - two.pt
				}
				// speed: averaged over the last few reports, so that slow scrolling is predicted too
				// (one report alone is too noisy for that)
				ok := 0.005 < dt && dt < 0.08
				two.instx, two.insty = 0, 0
				if ok {
					two.instx, two.insty = float64(x-lx)/dt, float64(y-ly)/dt
				}
				two.emax, two.emay = 0.5*two.emax+0.5*two.instx, 0.5*two.emay+0.5*two.insty
				if math.Abs(two.emax)+math.Abs(two.emay) >= f.vMin {
					two.vx, two.vy = two.emax, two.emay
				} else {
					two.vx, two.vy = 0, 0
				}
				if ok {
					two.spd = 0.5*two.spd + 0.5*float64(step)/dt
				} else {
					two.spd = 0
				}
				two.pt = now
			} else {
				two.vx, two.vy, two.emax, two.emay, two.instx, two.insty = 0, 0, 0, 0, 0, 0
			}
		}
		lx, ly := x, y
		if two.lastHas {
			lx, ly = two.lastx, two.lasty
		}
		ahead := 0.0
		if two.pt != 0 {
			ahead = math.Min(math.Max(0, now-two.pt), PREDICT)
		}
		mx, my := float64(lx)+two.vx*ahead, float64(ly)+two.vy*ahead
		// never step backwards against the current direction (the prediction went a little too far):
		// wait there until the real position catches up
		if two.predHas {
			if two.vx != 0 && (mx-two.predx)*two.vx < 0 {
				mx = two.predx
			}
			if two.vy != 0 && (my-two.predy)*two.vy < 0 {
				my = two.predy
			}
		}
		two.predHas, two.predx, two.predy = true, mx, my
		// smooth follower with "weight": a critically damped spring pulls the scroll position to the
		// predicted one, so the steps stay even and it speeds up and slows down softly. It runs about
		// WEIGHT seconds behind the fingers.
		if !two.folHas {
			two.folHas, two.folx, two.foly, two.fvx, two.fvy, two.ft = true, mx, my, 0, 0, now
		}
		dtf := math.Min(0.03, math.Max(0, now-two.ft))
		two.ft = now
		w := 2.0 / WEIGHT
		fx, fy, vx, vy := two.folx, two.foly, two.fvx, two.fvy
		vx += (w*w*(mx-fx) - 2*w*vx) * dtf
		vy += (w*w*(my-fy) - 2*w*vy) * dtf
		two.fvx, two.fvy = vx, vy
		two.folx, two.foly = fx+vx*dtf, fy+vy*dtf
		mx, my = two.folx, two.foly
		pmx, pmy := mx, my
		if two.pmHas {
			pmx, pmy = two.pmx, two.pmy
		}
		dx, dy := mx-pmx, my-pmy
		two.pmHas, two.pmx, two.pmy = true, mx, my
		two.travx += dx
		two.travy += dy
		tx, ty := math.Abs(two.travx), math.Abs(two.travy)
		if two.axis == "" && tx+ty >= f.snapDist {
			ang := math.Atan2(tx, ty) * 180 / math.Pi // 0 = up/down, 90 = sideways
			switch {
			case ang <= SNAP_V:
				two.axis = "v"
			case ang >= 90-SNAP_H:
				two.axis = "h"
			default:
				two.axis = "free"
			}
		}
		if two.axis == "v" && tx > 2*ty && tx > 3*f.snapDist { // it was a sideways scroll after all
			two.axis = "h"
		} else if two.axis == "h" && ty > 2*tx && ty > 3*f.snapDist {
			two.axis = "v"
		}
		if two.axis == "v" {
			dx = 0
		} else if two.axis == "h" {
			dy = 0
		}
		// acceleration: the gain depends on the finger speed
		k := math.Min(1, math.Max(0, (two.spd-f.accV0)/(f.accV1-f.accV0)))
		g := ACC_SLOW + (ACC_FAST-ACC_SLOW)*math.Pow(k, ACC_EXP)
		cx, cy := float64(two.outx), float64(two.outy)
		if two.curHas {
			cx, cy = two.cx, two.cy
		}
		cx = math.Min(float64(axMax), math.Max(float64(axMin), cx+dx*g))
		cy = math.Min(float64(ayMax), math.Max(float64(ayMin), cy+dy*g))
		two.curHas, two.cx, two.cy = true, cx, cy
		if frame { // remember the output speed: used for the glide if the fingers lift now
			gvx, gvy := two.instx*g, two.insty*g
			if two.axis == "v" {
				gvx = 0
			}
			if two.axis == "h" {
				gvy = 0
			}
			glide.hist = append(glide.hist, glideE{now, gvx, gvy})
			if len(glide.hist) > 12 {
				glide.hist = glide.hist[len(glide.hist)-12:]
			}
			glide.t = now
		}
		x, y = roundInt(cx), roundInt(cy)
	} else if n == 2 && held.on && two.refHas {
		two.refHas, two.curHas = false, false // position was held: start again from where the output is
	} else if n != 2 && two.refHas {
		// back to one finger: go on from where the scroll position was, without a jump
		if st.touch != 0 && sent.hasXY && !held.on {
			f.offx, f.offy = sent.x-st.x, sent.y-st.y
			x, y = sent.x, sent.y
		}
		two.refHas, two.curHas = false, false
	}
	// --- lift rollback: undo the drift of the lifting finger ---
	if st.touch != 0 && n == 1 && frame {
		f.hist = append(f.hist, histE{now, x, y, st.p})
		if len(f.hist) > 40 {
			f.hist = f.hist[len(f.hist)-40:]
		}
	}
	if st.touch == 0 && sent.touch != 0 && sent.n == 1 && len(f.hist) > 2 {
		h := f.hist
		k := len(h) - 1
		for k > 0 && now-h[k-1].t <= ROLLBACK && h[k-1].p >= h[k].p-1 {
			k--
		}
		c := &f.cal.Press
		if float64(h[k].p) >= c.Lift1 && float64(h[k].p-h[len(h)-1].p) >= 2*c.Fall && (h[k].x != sent.x || h[k].y != sent.y) {
			out.Write(EV_ABS, ABS_X, int32(h[k].x))
			out.Write(EV_ABS, ABS_Y, int32(h[k].y))
			out.Syn()
			sent.x, sent.y = h[k].x, h[k].y
			f.Stats["rollbacks"]++
		}
	}
	if st.touch == 0 || n != 1 {
		f.hist = f.hist[:0]
	}
	// --- write the clean frame ---
	ch := false
	if st.touch != 0 {
		if !sent.hasXY || sent.x != x {
			out.Write(EV_ABS, ABS_X, int32(x))
			ch = true
		}
		if !sent.hasXY || sent.y != y {
			out.Write(EV_ABS, ABS_Y, int32(y))
			ch = true
		}
		sent.x, sent.y, sent.hasXY = x, y, true
	}
	p := 0
	if st.touch != 0 {
		p = st.p
	}
	if !sent.hasP || sent.p != p {
		out.Write(EV_ABS, ABS_PRESSURE, int32(p))
		ch = true
	}
	sent.p, sent.hasP = p, true
	if sent.touch != st.touch {
		out.Write(EV_KEY, BTN_TOUCH, int32(st.touch))
		sent.touch = st.touch
		ch = true
	}
	if sent.n != n {
		tool := func(k int) uint16 {
			if k == 1 {
				return BTN_TOOL_FINGER
			}
			return BTN_TOOL_DOUBLETAP
		}
		if sent.n == 1 || sent.n == 2 {
			out.Write(EV_KEY, tool(sent.n), 0)
		}
		if n == 1 || n == 2 {
			out.Write(EV_KEY, tool(n), 1)
		}
		sent.n = n
		ch = true
	}
	if sent.bl != st.bl {
		out.Write(EV_KEY, BTN_LEFT, int32(st.bl))
		sent.bl = st.bl
		ch = true
	}
	if sent.br != st.br {
		out.Write(EV_KEY, BTN_RIGHT, int32(st.br))
		sent.br = st.br
		ch = true
	}
	if sent.bm != st.bm {
		out.Write(EV_KEY, BTN_MIDDLE, int32(st.bm))
		sent.bm = st.bm
		ch = true
	}
	if ch {
		out.Syn()
	}
}
