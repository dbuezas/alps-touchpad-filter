// Where the pointer is (R5, R6, R10): one Kalman filter per axis turns the pad's exact positions into a smooth
// position with a speed, so the position can be given for any moment, also between two reports.
package main

import "math"

// MotionCal: the numbers of the Kalman filter. The calibration measures them.
type MotionCal struct {
	Noise1 float64    `json:"noise1"` // noise of the exact position with one finger, in units
	Noise2 float64    `json:"noise2"` // the same with two fingers
	Accel1 float64    `json:"accel1"` // how fast one finger changes its speed, in units per second squared (measured, not chosen)
	Accel2 float64    `json:"accel2"` // the same for two fingers
	Still  float64    `json:"still"`  // how far the position wanders while two fingers do not move
	Press1 float64    `json:"press1"` // change of the pressure from one report to the next while one finger rests
	Press2 float64    `json:"press2"` // the same with two fingers: their pressure is much less steady
	Jump   float64    `json:"jump"`   // a step this many times larger than expected is not the finger moving
	Pitch  [2]float64 `json:"pitch"`  // units from one electrode to the next, columns and rows (rows count from the bottom, so negative)
	First  [2]float64 `json:"first"`  // position of electrode 0
	Margin float64    `json:"margin"` // electrodes the exact position may be beside its blob
	Lag1   float64    `json:"lag1"`   // seconds from one report to the next with one finger
	Lag2   float64    `json:"lag2"`   // the same with two fingers: the reports come half as often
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

// update takes the pad's position z with its noise. With two fingers (jump > 0), a step far outside what the
// filter expects is the exact position going over to the other finger: the filter does not follow it, the
// output goes on from where it was. With one finger there is no other finger: every position is followed, so
// the output can never stay away from the pad's position (R14). A fast move is far outside what the filter
// expects too; taken for a jump, it left the output 100 units and more behind for the rest of the touch.
func (a *axis) update(z, noise, jump float64) (followed bool) {
	innov := z + a.off - a.x
	s := a.pxx + noise*noise
	if jump > 0 && innov*innov > jump*jump*s {
		a.off -= innov
		return false
	}
	kx, kv := a.pxx/s, a.pxv/s
	a.x += kx * innov
	a.v += kv * innov
	a.pxx, a.pxv, a.pvv = a.pxx-kx*a.pxx, a.pxv-kx*a.pxv, a.pvv-kv*a.pxv
	return true
}

// motion follows one contact.
type motion struct {
	cal     MotionCal
	ax, was [2]axis // after the last report taken, and after the one before
	t, wasT float64 // their times
	z       int     // pressure of the last report
	lag     float64
	moving  bool
	two     bool
	out     [2]float64 // what at gave last with two fingers: it moves only when the position leaves it by more than Still
	did     [2]string  // what the last report's position did, per axis: followed, jump (too far to be the finger), between (two blobs), no pressure
	minZ    int        // the pressure a position needs: the one at which a touch can start
	weight  float64    // how many times less than normal the last position counted, because the pressure changed
}

// hold: this report says nothing about where the finger is on this axis. The position stays, and the speed is
// not known any more. (Going on with the old speed made the output run off the pad, when the pad gave no
// usable position for a while: recording drift45.)
func (a *axis) hold() {
	a.v, a.pxv, a.pvv = 0, 0, 1e6
}

// step takes one report.
func (m *motion) step(r Report, two bool) {
	pos := [2]float64{float64(r.X), float64(r.Y)}
	noise, press, accel := m.cal.Noise1, m.cal.Press1, m.cal.Accel1
	if two {
		noise, press, accel = m.cal.Noise2, m.cal.Press2, m.cal.Accel2
	}
	// A position needs pressure. With two fingers the pad's pressure falls to almost nothing in some reports,
	// and the position of such a report is somewhere between the fingers.
	pressed := r.Z >= m.minZ
	if !m.moving {
		if !pressed {
			return
		}
		for i := range m.ax {
			m.ax[i].start(pos[i], noise)
		}
		m.was, m.t, m.wasT, m.z, m.moving, m.lag = m.ax, r.T, r.T, r.Z, true, m.cal.Lag1
		return
	}
	m.lag = m.cal.Lag1
	if two {
		m.lag = m.cal.Lag2
	}
	if two != m.two {
		m.two = false
		m.out[0], m.out[1] = m.at(r.T) // the count changed: the output goes on from where it is
		m.two = two
	}
	m.was, m.wasT = m.ax, m.t
	dt := r.T - m.t
	m.t = r.T
	if !pressed {
		for i := range m.ax {
			m.ax[i].hold()
			m.did[i] = "no pressure"
		}
		return
	}
	// While the pressure changes fast, a finger lands or lifts, and the position moves without the finger
	// moving (R5): such a position counts less, by how unusual the change of the pressure is (against the
	// last report that had pressure).
	dz := float64(r.Z-m.z) / press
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
		m.ax[i].predict(dt, accel)
		m.did[i] = "jump"
		jump := m.cal.Jump
		if !two {
			jump = 0
		}
		if m.ax[i].update(pos[i], m.weight*noise, jump) {
			m.did[i] = "followed"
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
// With one finger it is the filter's position at the last report (R14): the pad sends 100 reports per second
// with little noise, and that is what the desktop gets, with no delay. Going on with the filter's speed until
// the next report would give more positions, but the speed is too unsure for that: the output shook three
// times as much as the pad (measured on the one-finger recordings).
//
// With two fingers the reports come half as often and are much noisier. The output runs one report behind and
// is a point between the last two reports, on the curve that has the filter's position and speed at both
// (R10): twice as many positions as reports. And still is still (R13): the pad's position wanders while the
// fingers do not move, and the desktop would scroll with it. So the output stays where it is until the
// position is more than Still away, and then follows at that distance.
func (m *motion) at(now float64) (x, y float64) {
	if !m.two {
		return m.ax[0].x, m.ax[1].x
	}
	t := now - m.lag
	var p [2]float64
	for i := range p {
		a, b := &m.was[i], &m.ax[i]
		if h := m.t - m.wasT; t < m.t && h > 0 {
			u := max(0, (t-m.wasT)/h)
			p[i] = (2*u*u*u-3*u*u+1)*a.x + (u*u*u-2*u*u+u)*h*a.v + (-2*u*u*u+3*u*u)*b.x + (u*u*u-u*u)*h*b.v
		} else {
			p[i] = b.x + b.v*min(t-m.t, m.lag) // never further than to where the next report is due
		}
		m.out[i] = min(max(m.out[i], p[i]-m.cal.Still), p[i]+m.cal.Still)
		p[i] = m.out[i]
	}
	return p[0], p[1]
}
