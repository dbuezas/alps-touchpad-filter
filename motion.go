// Where the pointer is.
//
// With one finger it is the pad's exact position, behind a small dead zone (R14, R13): the pad's noise is small
// there, and everything I put in between (a Kalman filter, a rule against jumps, two models of a finger) was
// felt as lag or as rubber on the laptop.
//
// With two fingers the pad's position is one finger's, then the other's, comes half as often and is much
// noisier: there one Kalman filter per axis makes a smooth position with a speed (R6, R10).
package main

import "math"

// MotionCal: the numbers of the position. The calibration measures them.
type MotionCal struct {
	Still1 float64    `json:"still1"` // dead zone with one finger: how far its position wanders while the finger does not move
	Still2 float64    `json:"still2"` // the same with two fingers
	Noise2 float64    `json:"noise2"` // noise of the exact position with two fingers, in units
	Accel2 float64    `json:"accel2"` // how fast two fingers change their speed, in units per second squared (measured, not chosen)
	Press2 float64    `json:"press2"` // change of the pressure from one report to the next with two fingers
	Jump   float64    `json:"jump"`   // a step this many times larger than expected is not the finger moving
	Pitch  [2]float64 `json:"pitch"`  // units from one electrode to the next, columns and rows (rows count from the bottom, so negative)
	First  [2]float64 `json:"first"`  // position of electrode 0
	Margin float64    `json:"margin"` // electrodes the exact position may be beside its blob
	Lag2   float64    `json:"lag2"`   // seconds from one report to the next with two fingers
}

// axis is the Kalman filter of one axis: position and speed, with their uncertainty.
type axis struct {
	x, v          float64
	pxx, pxv, pvv float64
	off           float64 // what was added to the pad's position to keep the output in one piece
}

func (a *axis) start(z float64, noise float64) {
	*a = axis{x: z, pxx: noise * noise, pvv: 1e6}
}

// predict moves the state dt seconds on. A finger changes its speed at random: that is the model.
func (a *axis) predict(dt, accel float64) {
	q := accel * accel
	a.x += a.v * dt
	a.pxx += dt*(2*a.pxv+dt*a.pvv) + q*dt*dt*dt*dt/4
	a.pxv += dt*a.pvv + q*dt*dt*dt/2
	a.pvv += q * dt * dt
}

// update takes the pad's position z with its noise. A step far outside what the filter expects is the exact
// position going over to the other finger: the filter does not follow it, the output goes on from where it
// was.
func (a *axis) update(z, noise, jump float64) (followed bool) {
	innov := z + a.off - a.x
	s := a.pxx + noise*noise
	if innov*innov > jump*jump*s {
		a.off -= innov
		return false
	}
	kx, kv := a.pxx/s, a.pxv/s
	a.x += kx * innov
	a.v += kv * innov
	a.pxx, a.pxv, a.pvv = a.pxx-kx*a.pxx, a.pxv-kx*a.pxv, a.pvv-kv*a.pxv
	return true
}

// TapMove: two fingers must move this far (2 mm) before the output moves: the two fingers of a tap move less.
const TapMove = 60.0

// motion follows one contact.
type motion struct {
	cal     MotionCal
	two     bool
	moving  bool
	t       float64    // time of the last report
	src     [2]float64 // with one finger: the pad's position, moved by shift
	shift   [2]float64 // what is added to the pad's position so that the output stays in one piece when the count changes
	reshift bool       // the count went to one in a report without a position: shift is taken at the next one
	ax, was [2]axis    // with two fingers: the filter after the last report, and after the one before
	wasT    float64    // time of the one before
	z       int        // pressure of the last report that had pressure
	out     [2]float64 // what at gave last: it moves only when the position leaves it by more than the dead zone
	did     [2]string  // what the last report's position did, per axis: followed, jump, between (two blobs), no pressure
	minZ    [2]int     // the pressure a position needs, with one and with two fingers
	speeds  []speedAt  // with two fingers: the filter's speed after each report that moved it (for the glide)
	from    [2]float64 // with two fingers: where the output was when they came
	far     float64    // how far the output went from there
	moved   bool       // ... and if it went further than TapMove
	slack   float64    // the dead zone of two fingers after that: from TapMove down to Still2, as they move
	lastP   [2]float64 // the position of the last call of at, with two fingers
	weight  float64    // how many times less than normal the last position counted, because the pressure changed
}

// hold: this report says nothing about where the fingers are on this axis. The position stays, and the speed is
// not known any more. (Going on with the old speed made the output run off the pad, when the pad gave no
// usable position for a while: recording drift45.)
func (a *axis) hold() {
	a.v, a.pxv, a.pvv = 0, 0, 1e6
}

// step takes one report.
func (m *motion) step(r Report, two bool) {
	pos := [2]float64{float64(r.X), float64(r.Y)}
	// A position needs pressure. With two fingers the pad's pressure falls to almost nothing in some reports,
	// and the position of such a report is somewhere between the fingers.
	pressed := r.Z >= m.minZ[0]
	if two {
		pressed = r.Z >= m.minZ[1]
	}
	if !m.moving {
		if !pressed {
			return
		}
		m.src, m.out, m.t, m.z, m.moving = pos, pos, r.T, r.Z, true
	}
	if two != m.two { // the count changed: the output goes on from where it is
		m.out[0], m.out[1] = m.at(r.T)
		m.two = two
		if two {
			for i := range m.ax {
				m.ax[i].start(m.out[i], m.cal.Noise2) // the first position will be a jump, and set the filter's offset
			}
			m.was, m.wasT = m.ax, r.T
			m.from, m.far, m.speeds, m.moved = m.out, 0, nil, false
		} else {
			m.src, m.reshift = m.out, true
		}
	}
	dt := r.T - m.t
	m.t = r.T
	if !pressed {
		for i := range m.ax {
			m.ax[i].hold()
			m.did[i] = "no pressure"
		}
		return
	}
	if !two {
		if m.reshift {
			m.shift, m.reshift = [2]float64{m.out[0] - pos[0], m.out[1] - pos[1]}, false
		}
		m.src = [2]float64{pos[0] + m.shift[0], pos[1] + m.shift[1]}
		m.did, m.z = [2]string{"followed", "followed"}, r.Z
		return
	}
	m.was, m.wasT = m.ax, r.T-dt
	// While the pressure changes fast, a finger lands or lifts, and the position moves without the finger
	// moving: such a position counts less, by how unusual the change of the pressure is (against the last
	// report that had pressure).
	dz := float64(r.Z-m.z) / m.cal.Press2
	m.weight = math.Sqrt(1 + dz*dz*dz*dz)
	m.z = r.Z
	bits := [2]int{r.ColBits, r.RowBits}
	for i := range m.ax {
		// With a picture, the exact position is a finger's only when it sits on a blob of that axis (R6).
		// Between two blobs it is on its way from one finger to the other, or a mix of both.
		if r.Pic && !m.onBlob(i, pos[i], bits[i]) {
			m.ax[i].hold()
			m.did[i] = "between"
			continue
		}
		m.ax[i].predict(dt, m.cal.Accel2)
		m.did[i] = "jump"
		if m.ax[i].update(pos[i], m.weight*m.cal.Noise2, m.cal.Jump) {
			m.did[i] = "followed"
		}
	}
	if m.did[0] == "followed" || m.did[1] == "followed" {
		m.speeds = append(m.speeds, speedAt{r.T, m.ax[0].v, m.ax[1].v})
		if len(m.speeds) > 64 {
			m.speeds = m.speeds[len(m.speeds)-64:]
		}
	}
}

func (m *motion) onBlob(i int, pos float64, bits int) bool {
	e := (pos - m.cal.First[i]) / m.cal.Pitch[i]
	for _, b := range blobs(bits) {
		if e >= float64(b[0])-m.cal.Margin && e <= float64(b[0]+b[1]-1)+m.cal.Margin {
			return true
		}
	}
	return false
}

// at gives the position for the time now.
//
// With one finger it is the pad's position. With two fingers it is the filter's, one report behind: a point
// between the last two reports, on the curve that has the filter's position and speed at both (R10), so there
// are twice as many positions as reports; past the last report it goes on with the last speed, but never
// further than to where the next report is due.
//
// Still is still (R13): the pad's position wanders while the fingers do not move, and the desktop would move
// with it. So the output stays where it is until the position is more than the dead zone away, and then
// follows at that distance. The dead zone is what the calibration measured with still fingers.
func (m *motion) at(now float64) (x, y float64) {
	p, dead := m.src, m.cal.Still1
	if m.two {
		dead = m.cal.Still2
		t := now - m.cal.Lag2
		for i := range p {
			a, b := &m.was[i], &m.ax[i]
			if h := m.t - m.wasT; t < m.t && h > 0 {
				u := max(0, (t-m.wasT)/h)
				p[i] = (2*u*u*u-3*u*u+1)*a.x + (u*u*u-2*u*u+u)*h*a.v + (-2*u*u*u+3*u*u)*b.x + (u*u*u-u*u)*h*b.v
			} else {
				p[i] = b.x + b.v*min(t-m.t, m.cal.Lag2)
			}
		}
	}
	// Two fingers that have not moved further than a two-finger tap does stand still (R4): libinput scrolls
	// when two fingers move, and a tap that scrolls is no right click. Then the dead zone shrinks back to
	// Still2 while the fingers move, so the output catches up the start without a jump (it moves half as
	// fast again as the fingers until then).
	if m.two {
		if !m.moved {
			if math.Hypot(p[0]-m.from[0], p[1]-m.from[1]) <= TapMove {
				m.lastP = p
				return m.out[0], m.out[1]
			}
			m.moved, m.slack = true, TapMove
		}
		m.slack = max(m.cal.Still2, m.slack-math.Hypot(p[0]-m.lastP[0], p[1]-m.lastP[1])/2)
		m.lastP, dead = p, m.slack
	}
	for i := range p {
		m.out[i] = min(max(m.out[i], p[i]-dead), p[i]+dead)
	}
	if m.two {
		m.far = max(m.far, math.Hypot(m.out[0]-m.from[0], m.out[1]-m.from[1]))
	}
	return m.out[0], m.out[1]
}
