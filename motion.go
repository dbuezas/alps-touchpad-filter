// Where the pointer is (R5, R6, R10): one Kalman filter per axis turns the pad's exact positions into a smooth
// position with a speed, so the position can be given for any moment, also between two reports.
package main

import "math"

// MotionCal: the numbers of the Kalman filter. The calibration measures them.
type MotionCal struct {
	Noise1 float64 `json:"noise1"` // noise of the exact position with one finger, in units
	Noise2 float64 `json:"noise2"` // the same with two fingers
	// A finger is calm (still, or moving evenly) or agile (starting, stopping, turning). How fast it changes its
	// speed in each, in units per second squared, and how long it stays the one or the other, in seconds.
	Calm   float64    `json:"calm"`
	Agile  float64    `json:"agile"`
	Regime float64    `json:"regime"`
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

// model is one Kalman filter of one axis: position and speed, with their uncertainty.
type model struct {
	x, v          float64
	pxx, pxv, pvv float64
}

// axis follows a finger on one axis with two models of it at once: a calm finger, which hardly changes its
// speed (still, or moving evenly), and an agile one (starting, stopping, turning). After each report the two
// are weighed by how well each one predicted it, and the position is their mix.
//
// One model alone cannot do both: with one number for "how fast a finger changes its speed" it either
// follows the pad's noise while the finger is still, or is behind when the finger starts. The noise of a still
// finger looks like an acceleration as large as a moving finger's (measured: 44000 against 47000 units per
// second squared), so one filter cannot tell them apart; over a few reports the two models can.
type axis struct {
	m    [2]model   // calm, agile
	w    [2]float64 // how much each one counts (they add up to 1)
	x, v float64    // the mix
	pxx  float64    // how unsure the mixed position is
	off  float64    // what was added to the pad's position to keep the output in one piece
}

func (a *axis) start(z float64, noise float64) {
	one := model{x: z, pxx: noise * noise, pvv: 1e6}
	*a = axis{m: [2]model{one, one}, w: [2]float64{0.5, 0.5}}
	a.mix()
}

// mix makes the position, the speed and the uncertainty of both models together.
func (a *axis) mix() {
	a.x = a.w[0]*a.m[0].x + a.w[1]*a.m[1].x
	a.v = a.w[0]*a.m[0].v + a.w[1]*a.m[1].v
	a.pxx = 0
	for j := range a.m {
		d := a.m[j].x - a.x
		a.pxx += a.w[j] * (a.m[j].pxx + d*d)
	}
}

// predict moves the state dt seconds on. Before that, each model takes over a part of the other one, as much
// as the finger may have changed between calm and agile since the last report (it stays what it is with the
// chance "stay"): so a model that was wrong for a while starts again from where the other one is.
func (a *axis) predict(dt float64, accel [2]float64, stay float64) {
	c := [2]float64{stay*a.w[0] + (1-stay)*a.w[1], (1-stay)*a.w[0] + stay*a.w[1]}
	var next [2]model
	for j := range next {
		wi := [2]float64{(1 - stay) * a.w[0] / c[j], (1 - stay) * a.w[1] / c[j]}
		wi[j] = stay * a.w[j] / c[j]
		n := &next[j]
		n.x = wi[0]*a.m[0].x + wi[1]*a.m[1].x
		n.v = wi[0]*a.m[0].v + wi[1]*a.m[1].v
		for i := range a.m {
			dx, dv := a.m[i].x-n.x, a.m[i].v-n.v
			n.pxx += wi[i] * (a.m[i].pxx + dx*dx)
			n.pxv += wi[i] * (a.m[i].pxv + dx*dv)
			n.pvv += wi[i] * (a.m[i].pvv + dv*dv)
		}
		// a finger changes its speed at random, by accel: that is the model
		q := accel[j] * accel[j]
		n.x += n.v * dt
		n.pxx += dt*(2*n.pxv+dt*n.pvv) + q*dt*dt*dt*dt/4
		n.pxv += dt*n.pvv + q*dt*dt*dt/2
		n.pvv += q * dt * dt
	}
	a.m, a.w = next, c
	a.mix()
}

// update takes the pad's position z with its noise, and gives how well the filter expected it (the log of the
// chance of z: the calibration looks for the numbers that make it large). With two fingers (jump > 0), a step
// far outside what the filter expects is the exact position going over to the other finger: the filter does
// not follow it, the output goes on from where it was. With one finger there is no other finger: every position
// is followed, so the output can never stay away from the pad's position (R14).
func (a *axis) update(z, noise, jump float64) (followed bool, logLike float64) {
	z += a.off
	if d := z - a.x; jump > 0 && d*d > jump*jump*(a.pxx+noise*noise) {
		a.off -= d
		return false, 0
	}
	var like [2]float64
	for j := range a.m {
		m := &a.m[j]
		innov, s := z-m.x, m.pxx+noise*noise
		like[j] = math.Exp(-innov*innov/(2*s)) / math.Sqrt(2*math.Pi*s)
		kx, kv := m.pxx/s, m.pxv/s
		m.x += kx * innov
		m.v += kv * innov
		m.pxx, m.pxv, m.pvv = m.pxx-kx*m.pxx, m.pxv-kx*m.pxv, m.pvv-kv*m.pxv
	}
	total := max(like[0]*a.w[0]+like[1]*a.w[1], 1e-300)
	a.w[0] = min(max(like[0]*a.w[0]/total, 1e-6), 1-1e-6) // never quite 0: a model that counts nothing cannot come back
	a.w[1] = 1 - a.w[0]
	a.mix()
	return true, math.Log(total)
}

// hold: this report says nothing about where the finger is on this axis. The position stays, and the speed is
// not known any more. (Going on with the old speed made the output run off the pad, when the pad gave no
// usable position for a while: recording drift45.)
func (a *axis) hold() {
	for j := range a.m {
		a.m[j].v, a.m[j].pxv, a.m[j].pvv = 0, 0, 1e6
	}
	a.mix()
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

// step takes one report.
func (m *motion) step(r Report, two bool) {
	pos := [2]float64{float64(r.X), float64(r.Y)}
	noise, press := m.cal.Noise1, m.cal.Press1
	if two {
		noise, press = m.cal.Noise2, m.cal.Press2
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
		m.ax[i].predict(dt, [2]float64{m.cal.Calm, m.cal.Agile}, math.Exp(-dt/m.cal.Regime))
		m.did[i] = "jump"
		jump := m.cal.Jump
		if !two {
			jump = 0
		}
		if followed, _ := m.ax[i].update(pos[i], m.weight*noise, jump); followed {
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
