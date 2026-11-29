package main

import (
	"errors"
	"fmt"
)

// realPad is the touchpad itself, grabbed: while the calibration has it, it does not move the pointer or
// click on the desktop.
type realPad struct {
	d        *InputDevice
	rng      [4]int
	clickpad bool
	ch       chan []recEvent
}

func openPad(name string) (padSource, error) {
	d := FindPad(name)
	if d == nil {
		return nil, errors.New("no touchpad found (use --device NAME; see: libinput list-devices)")
	}
	ax, e1 := d.AbsInfo(ABS_X)
	ay, e2 := d.AbsInfo(ABS_Y)
	if err := errors.Join(e1, e2, d.Grab(true)); err != nil {
		d.Close()
		return nil, fmt.Errorf("%s: %v", d.Name, err)
	}
	p := &realPad{d: d, rng: [4]int{int(ax.Min), int(ax.Max), int(ay.Min), int(ay.Max)}, clickpad: d.Props()[INPUT_PROP_BUTTONPAD],
		ch: make(chan []recEvent, 1024)}
	go func() {
		for {
			evs, err := d.ReadTimed()
			if err != nil { // the pad is gone, or Close was called
				close(p.ch)
				return
			}
			select {
			case p.ch <- evs:
			default: // nobody is recording now; the recorder drops what came before a task anyway
			}
		}
	}()
	return p, nil
}

func (p *realPad) Name() string               { return p.d.Name }
func (p *realPad) Range() [4]int              { return p.rng }
func (p *realPad) ButtonPad() bool            { return p.clickpad }
func (p *realPad) Batches() <-chan []recEvent { return p.ch }
func (p *realPad) Close() {
	p.d.Grab(false)
	p.d.Close()
}
