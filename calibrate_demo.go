package main

import (
	"math"
	"time"
)

// fakePad stands in for the touchpad in "tpfilter calibrate --demo": one finger that wanders over the pad for
// about three seconds, lifts for half a second, and comes back. It sends position packets only.
type fakePad struct {
	ch   chan []TimedPacket
	stop chan struct{}
}

// positionPacket is the 6-byte packet an ALPS v3 pad sends for one finger.
func positionPacket(x, y, z int) Packet {
	return Packet{byte(0x8f | (x&3)<<4), byte(x >> 4 & 0x7f), byte(y >> 4 & 0x7f), 0x08, byte((x>>2&3)<<4 | y&0x0f), byte(z & 0x7f)}
}

func newFakePad() *fakePad {
	p := &fakePad{ch: make(chan []TimedPacket, 256), stop: make(chan struct{})}
	go func() {
		tick := time.NewTicker(10 * time.Millisecond) // a real pad reports this often with one finger
		defer tick.Stop()
		start, down := time.Now(), false
		for {
			select {
			case <-p.stop:
				close(p.ch)
				return
			case now := <-tick.C:
				s := now.Sub(start).Seconds()
				t := float64(now.UnixNano()) / 1e9
				var pk Packet
				switch want := math.Mod(s, 3.6) < 3.1; {
				case want:
					pk, down = positionPacket(1000+int(980*math.Sin(s*1.3)), 700+int(690*math.Sin(s*2.9+1)), 108+int(8*math.Sin(s*7))), true
				case down:
					pk, down = positionPacket(0, 0, 0), false
				default:
					continue
				}
				select {
				case p.ch <- []TimedPacket{{t, pk}}:
				default: // nobody is recording
				}
			}
		}
	}()
	return p
}

func (p *fakePad) Name() string                  { return "fake pad" }
func (p *fakePad) ButtonPad() bool               { return false }
func (p *fakePad) Batches() <-chan []TimedPacket { return p.ch }
func (p *fakePad) Close()                        { close(p.stop) }
