// The running program: the pad's bytes go through the estimator to a virtual pad.
package main

import (
	"errors"
	"log"
	"math"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// virtualPad writes the estimator's state to the desktop, changes only.
type virtualPad struct {
	u       *UInput
	sent    State
	x, y    int32
	buttons [3]bool
}

var buttonCodes = [3]uint16{BTN_LEFT, BTN_RIGHT, BTN_MIDDLE}

func (p *virtualPad) show(s State, buttons [3]bool) {
	changed := false
	key := func(code uint16, was, is bool) {
		if was != is {
			v := int32(0)
			if is {
				v = 1
			}
			p.u.Write(EV_KEY, code, v)
			changed = true
		}
	}
	if s.Touch {
		if x, y := int32(math.Round(s.X)), int32(math.Round(s.Y)); x != p.x || y != p.y || !p.sent.Touch {
			p.u.Write(EV_ABS, ABS_X, x)
			p.u.Write(EV_ABS, ABS_Y, y)
			p.x, p.y, changed = x, y, true
		}
	}
	key(BTN_TOUCH, p.sent.Touch, s.Touch)
	key(BTN_TOOL_FINGER, p.sent.Fingers == 1, s.Fingers == 1)
	key(BTN_TOOL_DOUBLETAP, p.sent.Fingers == 2, s.Fingers == 2)
	for i, c := range buttonCodes {
		key(c, p.buttons[i], buttons[i])
	}
	p.sent, p.buttons = s, buttons
	if changed {
		p.u.Syn()
	}
}

func runRaw(withLab bool) error {
	log.SetFlags(0)
	cal, err := DefaultCal()
	if err != nil {
		return err
	}
	log.Printf("tpfilter %s, from the pad's raw bytes", version)
	var lab *Lab // nil: no lab page
	if withLab {
		lab = StartLab(cal.Motion)
	}
	said := ""
	for {
		d := FindPad("")
		if d == nil {
			time.Sleep(2 * time.Second)
			continue
		}
		err := runRawPad(d, cal, lab)
		d.Close()
		if errors.Is(err, errDeaf) {
			return err // the kernel's pad drives the desktop now; trying again would only cost touches
		}
		if err.Error() != said { // the same trouble again and again is said once
			said = err.Error()
			log.Printf("not filtering (%v); trying again until it works", err)
		}
		time.Sleep(time.Second)
	}
}

var errDeaf = errors.New("the pad is touched but no bytes come: the touchpad is left to the kernel driver")

// DeafTime: the kernel says "touch" this long and the tap gave nothing: the tap does not work.
const DeafTime = 0.3

func runRawPad(src *InputDevice, cal Cal, lab *Lab) error {
	ax, e1 := src.AbsInfo(ABS_X)
	ay, e2 := src.AbsInfo(ABS_Y)
	if err := errors.Join(e1, e2); err != nil {
		return err
	}
	tap, err := OpenTap(src)
	if err != nil {
		return err // also right after a wake-up, while the kernel still sets the pad up: the caller tries again
	}
	defer tap.Close()
	u, err := NewUInput(src.Name+Suffix, src.ID.Bustype, src.ID.Vendor, src.ID.Product, src.ID.Version,
		[]uint16{BTN_LEFT, BTN_RIGHT, BTN_MIDDLE, BTN_TOUCH, BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP},
		[]AbsAxis{{ABS_X, AbsInfo{Max: PadW, Resolution: ax.Resolution}}, {ABS_Y, AbsInfo{Max: PadH, Resolution: ay.Resolution}}},
		[]uint16{INPUT_PROP_POINTER})
	if err != nil {
		return err
	}
	defer u.Close()
	// R7: the kernel's pad is only made silent. When this program ends, the grab ends with it.
	if err := src.Grab(true); err != nil {
		return err
	}
	defer src.Grab(false)
	log.Printf("listening on %q", tap.Port)

	kernel := make(chan []Event, 16)
	gone := make(chan error, 1)
	go func() {
		for {
			evs, err := src.Read()
			if err != nil {
				gone <- err
				return
			}
			kernel <- evs
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sig)

	var (
		framer  Framer
		asm     Assembler
		est     = NewEstimator(cal)
		pad     = virtualPad{u: u}
		buttons [3]bool
		start   = time.Now()
		shift   = math.Inf(1) // this program's clock minus the kernel's
		heard   = math.Inf(-1)
		touched = math.Inf(1) // since when the kernel says "touch" without a byte from the tap
		reports int
		logged  = time.Now()
	)
	step := func(rs []Report) {
		for _, r := range rs {
			buttons = [3]bool{r.Left, r.Right, r.Middle}
			est.Step(r)
			if lab != nil {
				lab.Show(r, est.Look(), est.At(r.T))
			}
			reports++
		}
	}
	var tune chan MotionCal // nil without the lab: then its case below never comes
	if lab != nil {
		tune = lab.Tune
	}
	tick := time.NewTimer(time.Hour)
	for {
		wait := 5 * time.Second
		if est.Busy() || asm.holding {
			wait = 10 * time.Millisecond
		}
		if !tick.Stop() {
			select {
			case <-tick.C:
			default:
			}
		}
		tick.Reset(wait)
		select {
		case <-sig:
			tap.Close()
			u.Close()
			os.Exit(0)
		case err := <-gone:
			return err
		case mc := <-tune:
			est.cal.Motion = mc
			log.Printf("lab: dead zone now %.3g units with one finger, %.3g with two; one-finger Kalman accel %.6g (0 = off) (from the next touch)", mc.Still1, mc.Still2, mc.Accel1)
		case evs := <-kernel:
			for _, ev := range evs {
				if ev.Type == EV_KEY && ev.Code == BTN_TOUCH {
					touched = math.Inf(1)
					if ev.Value != 0 {
						touched = time.Since(start).Seconds()
					}
				}
			}
		case bs, ok := <-tap.C:
			if !ok {
				return errors.New("the tap closed")
			}
			now := time.Since(start).Seconds()
			shift = min(shift, now-bs[len(bs)-1].T)
			heard = now
			for _, b := range bs {
				if p, ok := framer.Add(b.T+shift, b.B); ok {
					lab.Packet(TimedPacket{b.T + shift, p})
					step(asm.Add(b.T+shift, p))
				}
			}
		case <-tick.C:
		}
		now := time.Since(start).Seconds()
		if since, ok := asm.Waiting(); ok && now-since > PictureWait {
			step(asm.Flush(nil))
		}
		if now-touched > DeafTime && touched > heard {
			return errDeaf
		}
		pad.show(est.At(now), buttons)
		if time.Since(logged) > time.Minute {
			if reports > 0 {
				log.Printf("last minute: %d reports", reports)
			}
			reports, logged = 0, time.Now()
		}
	}
}
