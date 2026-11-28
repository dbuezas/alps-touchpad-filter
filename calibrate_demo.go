package main

import (
	"math"
	"time"
)

// fakePad stands in for the touchpad in "tpfilter calibrate --demo" and in the tests: one finger that
// wanders over the pad for about three seconds, lifts for half a second, and comes back.
type fakePad struct {
	ch   chan []recEvent
	stop chan struct{}
}

func newFakePad() *fakePad {
	p := &fakePad{ch: make(chan []recEvent, 256), stop: make(chan struct{})}
	go func() {
		tick := time.NewTicker(10 * time.Millisecond) // a real pad reports about this often
		defer tick.Stop()
		start, down := time.Now(), false // down: the finger is on the pad
		for {
			select {
			case <-p.stop:
				close(p.ch)
				return
			case now := <-tick.C:
				s := now.Sub(start).Seconds()
				t := float64(now.UnixNano()) / 1e9
				ev := func(typ, code uint16, v int) recEvent { return recEvent{t, Event{typ, code, int32(v)}} }
				var b []recEvent
				switch want := math.Mod(s, 3.6) < 3.1; {
				case want:
					// a real pad says "touch" once; this one repeats it, so a task that starts while the
					// finger is down shows it on the map at once
					b = append(b, ev(EV_KEY, BTN_TOUCH, 1), ev(EV_KEY, BTN_TOOL_FINGER, 1), ev(EV_ABS, ABS_X, 1000+int(980*math.Sin(s*1.3))), ev(EV_ABS, ABS_Y, 700+int(690*math.Sin(s*2.9+1))),
						ev(EV_ABS, ABS_PRESSURE, 108+int(8*math.Sin(s*7))), ev(EV_SYN, 0, 0))
					down = true
				case down:
					b = append(b, ev(EV_ABS, ABS_PRESSURE, 0), ev(EV_KEY, BTN_TOUCH, 0), ev(EV_KEY, BTN_TOOL_FINGER, 0), ev(EV_SYN, 0, 0))
					down = false
				}
				if b != nil {
					select {
					case p.ch <- b:
					default: // nobody is recording
					}
				}
			}
		}
	}()
	return p
}

func (p *fakePad) Name() string               { return "fake pad" }
func (p *fakePad) Range() [4]int              { return [4]int{0, 2000, 0, 1400} }
func (p *fakePad) ButtonPad() bool            { return false }
func (p *fakePad) Batches() <-chan []recEvent { return p.ch }
func (p *fakePad) Close()                     { close(p.stop) }
