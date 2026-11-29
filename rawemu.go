// The pad's own language: ALPS protocol v3 ("Pinnacle") packets of 6 bytes. alpsEmu does what the kernel driver
// does with them (drivers/input/mouse/alps.c: alps_process_touchpad_packet_v3_v5, alps_process_bitmap,
// alps_report_semi_mt_data) and adds the picture events the kernel has no place for.
//
// Two users: raw_linux.go asks it "which picture belongs to the report the kernel just sent?", and
// "tpfilter rawconvert" turns a log of raw bytes into a recording, so the filter can be tested with pictures
// on any OS.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
)

const (
	alpsXMax, alpsYMax   = 2000, 1400
	alpsXBits, alpsYBits = 15, 11
)

type alpsFields struct {
	isMp, firstMp   bool
	fingers         int // the pad's own count, in a picture packet
	xm, ym          int
	x, y, z         int
	left, right, md bool
}

func alpsDecode(p []byte) (f alpsFields) {
	f.firstMp = p[4]&0x40 != 0
	f.isMp = p[0]&0x40 != 0
	if f.isMp {
		f.fingers = int(p[5]&3) + 1
		f.xm = int(p[4]&0x7e)<<8 | int(p[1]&0x7f)<<2 | int(p[0]&0x30)>>4
		f.ym = int(p[3]&0x70)<<4 | int(p[2]&0x7f)<<1 | int(p[4]&1)
		return
	}
	f.x = int(p[1]&0x7f)<<4 | int(p[4]&0x30)>>2 | int(p[0]&0x30)>>4
	f.y = int(p[2]&0x7f)<<4 | int(p[4]&0x0f)
	f.z = int(p[5] & 0x7f)
	f.left, f.right, f.md = p[3]&1 != 0, p[3]&2 != 0, p[3]&4 != 0
	return
}

// alpsStream cuts a stream of bytes into packets. The first byte of a packet has the bits 0x8f set and the
// other five are below 0x80; the bytes of one packet come about 1 ms apart.
type alpsStream struct {
	pk    []byte
	lastT float64
}

func (s *alpsStream) add(t float64, b byte) []byte {
	if len(s.pk) > 0 && t-s.lastT > 0.02 {
		s.pk = s.pk[:0]
	}
	s.lastT = t
	switch {
	case len(s.pk) == 0 && b&0x8f != 0x8f:
		return nil
	case len(s.pk) > 0 && b >= 0x80:
		s.pk = append(s.pk[:0], b)
		return nil
	}
	s.pk = append(s.pk, b)
	if len(s.pk) < 6 {
		return nil
	}
	p := append([]byte(nil), s.pk...)
	s.pk = s.pk[:0]
	return p
}

type alpsEmu struct {
	multi       bool
	multiData   []byte
	secondTouch int
	abs         map[uint16]int32 // what the kernel last sent, to send changes only (as the input core does)
	key         map[uint16]int32
	slotPos     [2][2]int32
	slotOn      [2]bool
	slotHas     [2]bool
	curSlot     int32
	nextID      int32
	// the last report the kernel sent
	X, Y, Z          int
	Pic              bool
	Xm, Ym, Reported int
}

func newAlpsEmu() *alpsEmu {
	return &alpsEmu{secondTouch: -1, abs: map[uint16]int32{}, key: map[uint16]int32{}}
}

func bitmapPoints(m int) (lo, hi [2]int, fingers int) { // start bit, number of bits
	pt := &lo
	prev := false
	for i := 0; m != 0; i, m = i+1, m>>1 {
		on := m&1 != 0
		if on {
			if !prev {
				pt[0], pt[1] = i, 0
				fingers++
			}
			pt[1]++
		} else if prev {
			pt = &hi
		}
		prev = on
	}
	return
}

// packet takes one packet. When the kernel would send a report for it, it returns that report's events
// (ending with the picture events and SYN); else nil.
func (e *alpsEmu) packet(p []byte) []Event {
	f := alpsDecode(p)
	fingers := 0
	pic, xm, ym := false, 0, 0
	var second [2]int
	if e.multi {
		if f.isMp {
			fingers = f.fingers
			pic, xm, ym = true, f.xm, f.ym
			f = alpsDecode(e.multiData) // the position of this report came one packet before
			if xm == 0 || ym == 0 {
				fingers = 0
			} else {
				second = e.secondCorner(xm, ym, f.x, f.y)
			}
		} else {
			e.multi = false
		}
	}
	if f.isMp {
		return nil
	}
	if !e.multi && f.firstMp {
		e.multi = true
		e.multiData = append(e.multiData[:0], p...)
		return nil
	}
	e.multi = false
	if f.x != 0 && f.y != 0 && f.z == 0 {
		return nil // the kernel drops these as flukes
	}
	var evs []Event
	slot := func(i int, on bool, x, y int) {
		if !on && !e.slotOn[i] {
			return
		}
		if e.curSlot != int32(i) {
			e.curSlot = int32(i)
			evs = append(evs, Event{EV_ABS, ABS_MT_SLOT, int32(i)})
		}
		if on != e.slotOn[i] {
			e.slotOn[i] = on
			id := int32(-1)
			if on {
				id = e.nextID
				e.nextID++
			}
			evs = append(evs, Event{EV_ABS, ABS_MT_TRACKING_ID, id})
		}
		if !on {
			return
		}
		if !e.slotHas[i] || e.slotPos[i][0] != int32(x) {
			evs = append(evs, Event{EV_ABS, ABS_MT_POSITION_X, int32(x)})
		}
		if !e.slotHas[i] || e.slotPos[i][1] != int32(y) {
			evs = append(evs, Event{EV_ABS, ABS_MT_POSITION_Y, int32(y)})
		}
		e.slotHas[i], e.slotPos[i] = true, [2]int32{int32(x), int32(y)}
	}
	set := func(m map[uint16]int32, typ, code uint16, v int32) {
		if old, ok := m[code]; !ok && v == 0 && typ == EV_KEY || ok && old == v {
			return
		}
		m[code] = v
		evs = append(evs, Event{typ, code, v})
	}
	b := func(v bool) int32 {
		if v {
			return 1
		}
		return 0
	}
	if fingers < 2 {
		fingers = 0
		if f.z > 0 {
			fingers = 1
		}
		e.secondTouch = -1
	}
	slot(0, fingers >= 1, f.x, f.y)
	slot(1, fingers >= 2, second[0], second[1])
	set(e.key, EV_KEY, BTN_TOUCH, b(fingers > 0))
	if fingers > 0 { // pointer emulation: the position of the oldest contact, which is slot 0 here
		set(e.abs, EV_ABS, ABS_X, int32(f.x))
		set(e.abs, EV_ABS, ABS_Y, int32(f.y))
	}
	set(e.key, EV_KEY, BTN_TOOL_FINGER, b(fingers == 1))
	set(e.key, EV_KEY, BTN_TOOL_DOUBLETAP, b(fingers == 2))
	set(e.key, EV_KEY, BTN_TOOL_TRIPLETAP, b(fingers == 3))
	set(e.key, EV_KEY, BTN_TOOL_QUADTAP, b(fingers == 4))
	set(e.key, EV_KEY, BTN_LEFT, b(f.left))
	set(e.key, EV_KEY, BTN_RIGHT, b(f.right))
	set(e.key, EV_KEY, BTN_MIDDLE, b(f.md))
	set(e.abs, EV_ABS, ABS_PRESSURE, int32(f.z))
	e.X, e.Y, e.Z, e.Pic, e.Xm, e.Ym = f.x, f.y, f.z, pic, xm, ym
	e.Reported++
	evs = append(evs, e.pictureEvents()...)
	return append(evs, Event{EV_SYN, 0, 0})
}

// pictureEvents: the picture of the last report the kernel sent.
func (e *alpsEmu) pictureEvents() []Event {
	if !e.Pic {
		return []Event{{EV_PICTURE, PIC_NONE, 0}}
	}
	return []Event{{EV_PICTURE, PIC_X, int32(e.Xm)}, {EV_PICTURE, PIC_Y, int32(e.Ym)}}
}

// secondCorner: the kernel's point for the second finger: the corner of the picture's bounding box opposite
// to the one nearest to the position. It picks the corner once per two-finger touch.
func (e *alpsEmu) secondCorner(xm, ym, sx, sy int) [2]int {
	xlo, xhi, fx := bitmapPoints(xm)
	ylo, yhi, fy := bitmapPoints(ym)
	if fx == 1 {
		i := (xlo[1] - 1) / 2
		xlo[1] -= i
		xhi[0] = xlo[0] + i
		xhi[1] = max(i, 1)
	}
	if fy == 1 {
		i := (ylo[1] - 1) / 2
		ylo[1] -= i
		yhi[0] = ylo[0] + i
		yhi[1] = max(i, 1)
	}
	cx := func(p [2]int) int { return alpsXMax * (2*p[0] + p[1] - 1) / (2 * (alpsXBits - 1)) }
	cy := func(p [2]int) int { return alpsYMax - alpsYMax*(2*p[0]+p[1]-1)/(2*(alpsYBits-1)) }
	corner := [4][2]int{{cx(xlo), cy(ylo)}, {cx(xhi), cy(ylo)}, {cx(xhi), cy(yhi)}, {cx(xlo), cy(yhi)}}
	if e.secondTouch == -1 {
		closest := 1 << 62
		for i, c := range corner {
			if d := (sx-c[0])*(sx-c[0]) + (sy-c[1])*(sy-c[1]); d < closest {
				e.secondTouch, closest = i, d
			}
		}
		e.secondTouch = (e.secondTouch + 2) % 4
	}
	return corner[e.secondTouch]
}

var i8042Line = regexp.MustCompile(`\[\s*(\d+\.\d+)\] i8042: \[\d+\] ([0-9a-f]{2}) <- i8042 \(interrupt, 1, 12\)`)

// rawConvert reads a kernel log made with i8042.debug=1 (one line per byte from the pad) and writes the
// recording the kernel driver would have made from it, with the picture events.
func rawConvert(path string, w io.Writer) error {
	fh, err := os.Open(path)
	if err != nil {
		return err
	}
	defer fh.Close()
	out := bufio.NewWriter(w)
	defer out.Flush()
	fmt.Fprintf(out, "# step=raw from=%q made from raw PS/2 bytes with the kernel's rules (rawemu.go) range=0,%d,0,%d\n", path, alpsXMax, alpsYMax)
	var st alpsStream
	emu := newAlpsEmu()
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		m := i8042Line.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		t, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseUint(m[2], 16, 8)
		if p := st.add(t, byte(b)); p != nil {
			for _, ev := range emu.packet(p) {
				fmt.Fprintf(out, "%.6f,%d,%d,%d\n", t, ev.Type, ev.Code, ev.Value)
			}
		}
	}
	return sc.Err()
}
