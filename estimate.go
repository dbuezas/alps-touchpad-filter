// The estimator: reports of the pad in, the state of the virtual pad out. Each stage serves requirements of
// REQUIREMENTS.md, named at the stage.
package main

// Cal holds every number that depends on the pad. The calibration measures them (see calibration.go).
type Cal struct {
	TouchDown int `json:"touch_down"` // pressure at which a contact starts: a finger near the pad stays below

	OneX int `json:"one_x"` // widest blob of a normal single finger, in electrodes
	OneY int `json:"one_y"`
	MaxX int `json:"max_x"` // widest blob a single finger ever made
	MaxY int `json:"max_y"`

	Strong int     `json:"strong"` // reports in a row with strong evidence that make "two fingers"
	Weak   int     `json:"weak"`   // the same with weak evidence (a ghost is weak evidence, and short)
	Hold   float64 `json:"hold"`   // seconds "two fingers" lasts without new evidence: the pad loses a finger this long
	Wait   float64 `json:"wait"`   // seconds between a contact and its touch on the virtual pad

	Motion MotionCal `json:"motion"`
}

// State is what the virtual pad shows.
type State struct {
	Touch   bool
	Fingers int     // 1 or 2 while Touch
	X, Y    float64 // one position, also with two fingers
}

// contact is one stay of fingers on the pad.
type contact struct {
	start, end float64
	open       bool    // the fingers are still down
	two        bool    // two fingers now, or when it ended
	lastEv     float64 // last report with any sign of a second finger
	shown      float64 // when the virtual pad started to show it (0 = not yet)
	motion     motion
}

type Estimator struct {
	cal      Cal
	ev       int       // what the last report's picture said about a second finger
	sum      float64   // evidence for a second finger, 1 = enough
	lastTwo  float64   // last report where the evidence was enough
	contacts []contact // the ones the virtual pad has not finished showing; the last one can be open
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

	// Contact (R1, R9): the pad feels something. A contact starts with pressure; a finger that only comes
	// near gives little, or a picture alone. Then the pressure can fall to 0 for a few reports in the middle
	// of a two-finger touch, but the picture still shows the fingers.
	// A contact that ended less than Wait ago is still the same one: any sign of a finger takes it up again,
	// and its gap is never shown.
	recent := was || c != nil && r.T-c.end < e.cal.Wait
	if !(r.Z >= e.cal.TouchDown || recent && (r.Z > 0 || seen)) {
		if was {
			c.open, c.end = false, r.T
		}
		return
	}
	if !was {
		if recent {
			c.open = true
		} else {
			e.contacts = append(e.contacts, contact{start: r.T, open: true, lastEv: -1, motion: motion{cal: e.cal.Motion, minZ: e.cal.TouchDown}})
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
	if ev > 0 {
		c.lastEv = r.T
	}
	if e.sum >= 1 {
		c.two, e.lastTwo = true, r.T
	} else if c.two && r.T-e.lastTwo > e.cal.Hold {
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

// Busy says if the virtual pad has something to show now or soon: then At wants a call every 10 ms.
func (e *Estimator) Busy() bool { return len(e.contacts) > 0 }

// At gives the state of the virtual pad for the time now.
//
// The virtual pad shows each contact Wait seconds late (R2, R1, R9). In that time a second finger that lands
// too shows its first sign, so the touch starts with the right count; while there are signs of a second
// finger that are not yet enough, the start waits for the answer. A touch lasts as long as its contact did.
func (e *Estimator) At(now float64) State {
	for len(e.contacts) > 0 {
		c := &e.contacts[0]
		if c.shown == 0 {
			undecided := c.open && !c.two && c.lastEv >= 0 && now-c.lastEv < e.cal.Wait
			if now < c.start+e.cal.Wait || undecided {
				return State{}
			}
			c.shown = now
		}
		if c.open || now < c.shown+(c.end-c.start) {
			s := State{Touch: true, Fingers: 1}
			if c.two {
				s.Fingers = 2
			}
			t := now
			if !c.open { // the fingers are gone: the position stays where it was then
				t = c.end
			}
			s.X, s.Y = c.motion.at(t)
			return s
		}
		e.contacts = e.contacts[1:]
	}
	return State{}
}
