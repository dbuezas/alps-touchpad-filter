// The estimator: reports of the pad in, the state of the virtual pad out. Each stage serves requirements of
// REQUIREMENTS.md, named at the stage.
package main

import "math"

// Cal holds every number that depends on the pad. The calibration measures them (see calibration.go).
type Cal struct {
	// The sensitivity (R1, R5, R9): a contact starts at TouchDown, which a finger near the pad never reaches. It
	// ends when the pressure stays below TouchUp for LiftTime; only a position with at least TouchUp is used.
	TouchDown int `json:"touch_down"`
	TouchUp   int `json:"touch_up"`
	// Firm: one finger's position is used only with this pressure. While a finger lifts its pressure fades and
	// its position slides away (R5); in normal use it is below this in 1 report of 100.
	Firm int `json:"firm"`

	OneX int `json:"one_x"` // widest blob of a normal single finger, in electrodes
	OneY int `json:"one_y"`
	MaxX int `json:"max_x"` // widest blob a single finger ever made
	MaxY int `json:"max_y"`

	Strong int     `json:"strong"` // reports in a row with strong evidence that make "two fingers"
	Weak   int     `json:"weak"`   // the same with weak evidence (a ghost is weak evidence, and short)
	Hold   float64 `json:"hold"`   // seconds "two fingers" lasts without new evidence: the pad loses a finger this long
	Alone  int     `json:"alone"`  // reports in a row without any picture that end "two fingers": the pad itself feels one contact
	Wait   float64 `json:"wait"`   // seconds between a contact and its touch on the virtual pad

	Motion MotionCal `json:"motion"`
}

// State is what the virtual pad shows.
type State struct {
	Touch   bool
	Fingers int     // 1 or 2 while Touch
	X, Y    float64 // one position, also with two fingers
	Glide   bool    // the fingers are gone and the page glides on (the virtual pad still shows them)
}

// contact is one stay of fingers on the pad.
// LiftTime: the pressure must stay below TouchUp this long to end a contact (a moving finger dips for less).
const LiftTime = 0.06

type contact struct {
	start, end float64
	open       bool    // the fingers are still down
	two        bool    // two fingers now, or when it ended
	lastEv     float64 // last report with any sign of a second finger
	shown      float64 // when the virtual pad started to show it (0 = not yet)
	below      float64 // since when the pressure is below TouchUp (0 = it is not)
	reports    int     // reports in it, and how many of them showed a sign of a second finger
	signs      int
	strong     int         // ... and a strong sign
	glided     bool        // the glide after it was decided
	glide      *glide      // its glide, while it goes
	off        [2]float64  // added to its positions: a touch that stopped a glide goes on from where the glide was
	still      *[2]float64 // where a young two-finger touch stands (see at)
	motion     motion
}

type Estimator struct {
	cal      Cal
	ev       int       // what the last report's picture said about a second finger
	sum      float64   // evidence for a second finger, 1 = enough
	lastTwo  float64   // last report where the evidence was enough
	contacts []contact // the ones the virtual pad has not finished showing; the last one can be open
	alone    int       // reports in a row with pressure and without a picture
	caught   bool      // a new touch stopped a glide: it is shown at once, from where the glide was
	out      State     // what At gave last
}

func NewEstimator(cal Cal) *Estimator { return &Estimator{cal: cal} }

// evidence: what one picture says about a second finger (0 nothing, 1 weak, 2 strong), and if it shows a
// contact at all. Serves R3 and R4: a ghost is a second blob one electrode wide for a few reports, a real
// second finger is wider, or stays.
func (c *Cal) evidence(r Report) (ev int, seen bool) {
	if !r.Pic {
		return 0, false
	}
	cols, rows := blobs(r.ColBits), blobs(r.RowBits)
	if len(cols) == 0 || len(rows) == 0 {
		return 0, false
	}
	for _, ax := range []struct {
		b        [][2]int
		one, max int
	}{{cols, c.OneX, c.MaxX}, {rows, c.OneY, c.MaxY}} {
		w1, w2 := 0, 0 // the two widest blobs of this axis
		for _, b := range ax.b {
			if b[1] > w1 {
				w1, w2 = b[1], w1
			} else if b[1] > w2 {
				w2 = b[1]
			}
		}
		switch {
		case w2 >= 2 || w2 == 0 && w1 > ax.max:
			return 2, true
		case w2 == 1 || w1 > ax.one:
			ev = 1
		}
	}
	return ev, true
}

// Step takes one report of the pad.
func (e *Estimator) Step(r Report) {
	ev, seen := e.cal.evidence(r)
	e.ev = ev
	var c *contact
	if n := len(e.contacts); n > 0 {
		c = &e.contacts[n-1]
	}
	was := c != nil && c.open

	// Contact (R1, R9): it starts with the pressure of a touch (two fingers that are not side by side press
	// less than one: with a picture, TouchUp is enough). It ends when the pressure stays below TouchUp for
	// LiftTime and the picture shows no fingers: a moving finger dips for a shorter time, and with two fingers
	// the pressure falls to 0 for a few reports while the picture still shows them. A contact that ended less
	// than Wait ago is still the same one: any sign of a finger takes it up again, and its gap is never shown.
	recent := was || c != nil && r.T-c.end < e.cal.Wait
	press := r.Z >= e.cal.TouchUp
	if was {
		switch {
		case press || seen:
			c.below = 0
		case c.below == 0:
			c.below = r.T
		}
	}
	held := was && r.Z > 0 && r.T-c.below < LiftTime
	if !(r.Z >= e.cal.TouchDown || seen && press || recent && (press || seen || held)) {
		if was {
			c.open, c.end = false, r.T
		}
		return
	}
	if !was {
		if recent {
			c.open = true
		} else {
			e.contacts = append(e.contacts, contact{start: r.T, open: true, lastEv: -1, motion: motion{cal: e.cal.Motion, minZ: [2]int{e.cal.Firm, e.cal.TouchUp}}})
			c = &e.contacts[len(e.contacts)-1]
			e.sum = 0
		}
	}

	// Finger count (R3, R4): evidence in reports that follow each other adds up; one report without it
	// starts again from nothing.
	switch ev {
	case 2:
		e.sum += 1 / float64(e.cal.Strong)
	case 1:
		e.sum += 1 / float64(e.cal.Weak)
	default:
		e.sum = 0
	}
	c.reports++
	if ev > 0 {
		c.lastEv = r.T
		c.signs++
	}
	if ev == 2 {
		c.strong++
	}
	// Back to one finger: the pad loses the second finger for up to Hold seconds while it still sends a picture,
	// but when it sends none for Alone reports in a row it feels one contact only: a finger was lifted.
	if r.Z > 0 && !r.Pic {
		e.alone++
	} else {
		e.alone = 0
	}
	if e.sum >= 1 {
		c.two, e.lastTwo = true, r.T
	} else if c.two && (r.T-e.lastTwo > e.cal.Hold || e.alone >= e.cal.Alone) {
		c.two = false
	}
	c.motion.step(r, c.two)
}

// Look is what the estimator made of the last report, for the lab page.
type Look struct {
	Contact  bool      `json:"contact"`
	Two      bool      `json:"two"`
	Evidence int       `json:"ev"`     // 0 none, 1 weak, 2 strong
	Sum      float64   `json:"sum"`    // 1 = enough for two fingers
	Did      [2]string `json:"did"`    // per axis: followed, jump, between
	Weight   float64   `json:"weight"` // 1 = the position counted in full
}

func (e *Estimator) Look() Look {
	l := Look{Evidence: e.ev, Sum: e.sum}
	if n := len(e.contacts); n > 0 && e.contacts[n-1].open {
		c := &e.contacts[n-1]
		l.Contact, l.Two, l.Did, l.Weight = true, c.two, c.motion.did, c.motion.weight
	}
	return l
}

// twoTap (R4): a tap is too short for signs in a row, so it is judged as a whole when it is over. It is a
// two-finger tap with a strong sign of a second finger in any report (two blobs, or one too wide for a finger:
// a ghost is one electrode wide), or with a sign in at least half of its reports. The two fingers of a tap
// seldom land at the same time: the second one is often seen only in the last report or two. The virtual pad
// shows the tap with two fingers for its last TapCount seconds, and the desktop counts the most fingers of a
// tap.
func (c *contact) twoTap(now float64) bool {
	two := c.strong >= 1 || c.signs >= 2 && 2*c.signs >= c.reports
	return two && !c.open && c.end-c.start < TapTime && now >= c.shown+(c.end-c.start)-TapCount
}

// TapCount: how long a tap shows its final count before it ends.
const TapCount = 0.02

// Busy says if the virtual pad has something to show now or soon (also a glide): then At wants a call every
// 10 ms.
func (e *Estimator) Busy() bool { return len(e.contacts) > 0 }

// At gives the state of the virtual pad for the time now.
//
// The virtual pad shows each contact Wait seconds late (R2, R1, R9). In that time a second finger that lands
// too shows its first sign, so the touch starts with the right count; while there are signs of a second
// finger that are not yet enough, the start waits for the answer. A touch lasts as long as its contact did,
// and a fast two-finger swipe glides on after it (R15).
func (e *Estimator) At(now float64) State {
	e.out = e.at(now)
	return e.out
}

func (e *Estimator) at(now float64) State {
	for len(e.contacts) > 0 {
		c := &e.contacts[0]
		if c.shown == 0 {
			undecided := c.open && !c.two && c.lastEv >= 0 && now-c.lastEv < e.cal.Wait
			if now < c.start+e.cal.Wait || undecided {
				if e.caught { // a touch stopped the glide: the page stands still, the fingers stay down
					return State{Touch: true, Fingers: 2, X: e.out.X, Y: e.out.Y, Glide: true}
				}
				return State{}
			}
			c.shown = now
			if e.caught { // to the desktop the fingers never left: the touch goes on from where the glide stopped,
				// with the count of its own fingers (one finger moves the pointer, two scroll)
				e.caught = false
				x, y := c.motion.at(now)
				c.off = [2]float64{e.out.X - x, e.out.Y - y}
			}
		}
		if c.open || now < c.shown+(c.end-c.start) {
			s := State{Touch: true, Fingers: 1}
			if c.two || c.twoTap(now) {
				s.Fingers = 2
			}
			t := now
			if !c.open { // the fingers are gone: the position stays where it was then
				t = c.end
			}
			x, y := c.motion.at(t)
			x, y = x+c.off[0], y+c.off[1]
			// A two-finger tap must not move (R4): libinput scrolls when two fingers move, and then there is
			// no right click. The pad's position of two fingers jumps from one finger to the other, so it
			// does. A touch shown with two fingers stands still until it is longer than a tap; then it goes
			// on from there, without a jump.
			young := now-c.shown < TapTime
			switch {
			case s.Fingers == 2 && young && c.still == nil:
				c.still = &[2]float64{e.out.X, e.out.Y}
				if !e.out.Touch {
					c.still = &[2]float64{x, y}
				}
				fallthrough
			case s.Fingers == 2 && young:
				s.X, s.Y = c.still[0], c.still[1]
				return s
			case c.still != nil:
				c.off[0], c.off[1] = c.off[0]+c.still[0]-x, c.off[1]+c.still[1]-y
				x, y, c.still = c.still[0], c.still[1], nil
			}
			s.X, s.Y = x, y
			return s
		}
		if !c.glided {
			c.glided = true
			// a touch as short as a tap stays a tap for the desktop (R4): the glide would keep the fingers down
			long := c.end-c.start > TapTime+0.02
			if vx, vy := swipeSpeed(c.motion.speeds); c.two && long && c.motion.far >= GlideMin && math.Hypot(vx, vy) >= GlideStart {
				x, y := c.motion.at(c.end)
				c.glide = &glide{t0: now, x0: x + c.off[0], y0: y + c.off[1], vx: vx, vy: vy}
			}
		}
		if c.glide != nil {
			x, y, on := c.glide.at(now)
			if on && len(e.contacts) == 1 {
				return State{Touch: true, Fingers: 2, X: x, Y: y, Glide: true}
			}
			e.caught = on // a new touch stops the glide
			e.out.X, e.out.Y = x, y
		}
		e.contacts = e.contacts[1:]
	}
	return State{}
}
