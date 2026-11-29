// "tpfilter selftest": an end-to-end check on a real Linux machine, as root, without touching the real pad.
// It makes a fake pad with uinput, runs the filter on it, sends one finger stroke with a ghost finger and one
// two-finger scroll, and reads what comes out of the filtered device.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

func selftestCommand(args []string) error {
	if err := needRoot("selftest"); err != nil {
		return err
	}
	name := fmt.Sprintf("tpfilter test pad %d", os.Getpid())
	ai := func(max int32) AbsInfo { return AbsInfo{0, 0, max, 0, 0, 0} }
	pad, err := NewUInput(name, 0x11, 2, 8, 0x300,
		[]uint16{BTN_LEFT, BTN_RIGHT, BTN_TOUCH, BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP, BTN_TOOL_TRIPLETAP},
		[]AbsAxis{{ABS_X, ai(2000)}, {ABS_Y, ai(1400)}, {ABS_PRESSURE, ai(127)}, {ABS_MT_SLOT, ai(1)},
			{ABS_MT_POSITION_X, ai(2000)}, {ABS_MT_POSITION_Y, ai(1400)}}, []uint16{INPUT_PROP_POINTER})
	if err != nil {
		return err
	}
	defer pad.Close()
	self, _ := os.Executable()
	flt := exec.Command(self, "run", name) // the real program, on the fake pad only
	if err := flt.Start(); err != nil {
		return err
	}
	defer func() { flt.Process.Kill(); flt.Wait() }()
	var out *InputDevice
	for i := 0; i < 50 && out == nil; i++ {
		time.Sleep(100 * time.Millisecond)
		out = FindPad(name + Suffix)
	}
	if out == nil {
		return errors.New("the filtered device did not appear")
	}
	defer out.Close()
	if k, a := out.Keys(), out.Abs(); !k[BTN_TOOL_DOUBLETAP] || !a[ABS_X] || !a[ABS_Y] || !a[ABS_PRESSURE] || a[ABS_MT_SLOT] {
		return errors.New("the filtered device has the wrong keys or axes")
	}
	var mu sync.Mutex
	var got []Event
	go func() {
		for {
			evs, err := out.Read()
			if err != nil {
				return
			}
			mu.Lock()
			got = append(got, evs...)
			mu.Unlock()
		}
	}()
	take := func() []Event {
		mu.Lock()
		defer mu.Unlock()
		g := got
		got = nil
		return g
	}
	b := func(v bool) int32 {
		if v {
			return 1
		}
		return 0
	}
	frame := func(x, y, p, n int32, s1 *[2]int32) {
		pad.Write(EV_ABS, ABS_X, x)
		pad.Write(EV_ABS, ABS_Y, y)
		pad.Write(EV_ABS, ABS_PRESSURE, p)
		pad.Write(EV_KEY, BTN_TOUCH, b(n > 0))
		pad.Write(EV_KEY, BTN_TOOL_FINGER, b(n == 1))
		pad.Write(EV_KEY, BTN_TOOL_DOUBLETAP, b(n == 2))
		if s1 != nil {
			pad.Write(EV_ABS, ABS_MT_SLOT, 1)
			pad.Write(EV_ABS, ABS_MT_POSITION_X, s1[0])
			pad.Write(EV_ABS, ABS_MT_POSITION_Y, s1[1])
		}
		pad.Syn()
		time.Sleep(12 * time.Millisecond)
	}
	values := func(evs []Event, typ, code uint16) (v []int32) {
		for _, e := range evs {
			if e.Type == typ && e.Code == code {
				v = append(v, e.Value)
			}
		}
		return
	}
	twoStarts := func(evs []Event) (n int) {
		for _, v := range values(evs, EV_KEY, BTN_TOOL_DOUBLETAP) {
			n += int(v)
		}
		return
	}
	// 1) one finger moves right; a ghost second finger flashes for two frames
	for i := int32(0); i < 40; i++ {
		if i == 20 || i == 21 {
			frame(600+10*i, 700, 116, 2, &[2]int32{300 + 900*(i%2), 200})
		} else {
			frame(600+10*i, 700, 116, 1, nil)
		}
	}
	frame(1000, 700, 0, 0, nil)
	time.Sleep(200 * time.Millisecond)
	evs := take()
	xs := values(evs, EV_ABS, ABS_X)
	if len(xs) <= 25 || xs[len(xs)-1]-xs[0] <= 300 {
		return fmt.Errorf("one-finger motion did not come through (%d positions)", len(xs))
	}
	if twoStarts(evs) != 0 {
		return errors.New("a two-frame ghost started a two-finger gesture")
	}
	// 2) two fingers scroll down: full pressure, steady second finger
	for i := int32(0); i < 40; i++ {
		frame(900, 400+12*i, 126, 2, &[2]int32{1200, 420 + 12*(i/3)*3})
	}
	frame(900, 880, 0, 0, nil)
	time.Sleep(600 * time.Millisecond)
	evs = take()
	if twoStarts(evs) == 0 {
		return errors.New("two fingers were not detected")
	}
	ys := values(evs, EV_ABS, ABS_Y)
	lo, hi := int32(1<<30), int32(-1<<30)
	for _, y := range ys {
		if y < lo {
			lo = y
		}
		if y > hi {
			hi = y
		}
	}
	if len(ys) == 0 || hi-lo <= 100 {
		return errors.New("the scroll did not move")
	}
	fmt.Println("ok: one finger passes, the ghost is ignored, two fingers scroll")
	return nil
}
