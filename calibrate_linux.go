package main

import (
	"errors"
	"fmt"
)

// realPad is the touchpad, listened to through the tap and grabbed: while the calibration has it, it does not
// move the pointer or click on the desktop.
type realPad struct {
	d        *InputDevice
	tap      *Tap
	clickpad bool
	ch       chan []TimedPacket
}

func openPad(name string) (padSource, error) {
	d := FindPad(name)
	if d == nil {
		return nil, errors.New("no touchpad found (use --device NAME; see: libinput list-devices)")
	}
	tap, err := OpenTap(d)
	if err == nil {
		if err = d.Grab(true); err != nil {
			tap.Close()
		}
	}
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("%s: %v", d.Name, err)
	}
	p := &realPad{d: d, tap: tap, clickpad: d.Props()[INPUT_PROP_BUTTONPAD], ch: make(chan []TimedPacket, 1024)}
	go func() {
		var f Framer
		for bs := range tap.C {
			var pk []TimedPacket
			for _, b := range bs {
				if q, ok := f.Add(b.T, b.B); ok {
					pk = append(pk, TimedPacket{b.T, q})
				}
			}
			if len(pk) > 0 {
				select {
				case p.ch <- pk:
				default: // nobody is recording now; the recorder drops what came before a task anyway
				}
			}
		}
		close(p.ch)
	}()
	return p, nil
}

func (p *realPad) Name() string                  { return p.d.Name }
func (p *realPad) ButtonPad() bool               { return p.clickpad }
func (p *realPad) Batches() <-chan []TimedPacket { return p.ch }
func (p *realPad) Close() {
	p.tap.Close()
	p.d.Grab(false)
	p.d.Close()
}
