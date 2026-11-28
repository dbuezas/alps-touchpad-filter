// "tpfilter libinput-check FILE.csv": play a recording of the pad into a fake pad, in real time, run this
// program's filter on it, and let libinput (the desktop's own touchpad code) read the filtered pad. It prints
// the clicks and scrolls that libinput makes of it, so a change can be checked against what the desktop
// really does (for example: does a fast scroll still give a right click?). Linux, root, libinput-tools.
// The fake devices are switched off in X (xinput disable, with DISPLAY and XAUTHORITY from the environment),
// so the test never moves or clicks the real pointer.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func libinputCheckCommand(args []string) error {
	if err := needRoot("libinput-check"); err != nil {
		return err
	}
	if len(args) < 1 {
		return errors.New("usage: tpfilter libinput-check FILE.csv")
	}
	evs, err := readCapture(args[0])
	if err != nil {
		return err
	}
	if len(evs) == 0 {
		return errors.New("the recording is empty")
	}
	name := fmt.Sprintf("tpfilter test pad %d", os.Getpid())
	ai := func(max int32) AbsInfo { return AbsInfo{0, 0, max, 0, 0, 0} }
	pad, err := NewUInput(name, 0x11, 2, 8, 0x300,
		[]uint16{BTN_LEFT, BTN_RIGHT, BTN_MIDDLE, BTN_TOUCH, BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP, BTN_TOOL_TRIPLETAP, BTN_TOOL_QUADTAP},
		[]AbsAxis{{ABS_X, ai(2000)}, {ABS_Y, ai(1400)}, {ABS_PRESSURE, ai(127)}, {ABS_MT_SLOT, ai(1)},
			{ABS_MT_POSITION_X, ai(2000)}, {ABS_MT_POSITION_Y, ai(1400)}, {57, AbsInfo{0, 0, 65535, 0, 0, 0}}}, []uint16{INPUT_PROP_POINTER})
	if err != nil {
		return err
	}
	defer pad.Close()
	time.Sleep(300 * time.Millisecond)
	exec.Command("xinput", "disable", name).Run()
	self, _ := os.Executable()
	flt := exec.Command(self, "run", name)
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
	path := out.Path
	out.Close()
	time.Sleep(300 * time.Millisecond)
	if err := exec.Command("xinput", "disable", name+Suffix).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not switch the test pad off in X (DISPLAY/XAUTHORITY?): the real pointer may move")
	}
	li := exec.Command("stdbuf", "-oL", "libinput", "debug-events", "--device", path, "--enable-tap")
	pipe, _ := li.StdoutPipe()
	if err := li.Start(); err != nil {
		return fmt.Errorf("libinput debug-events: %v (is libinput-tools installed?)", err)
	}
	lines := make(chan string, 4096)
	go func() {
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	time.Sleep(time.Second)
	start, t0 := time.Now(), evs[0].t
	for _, e := range evs {
		if d := time.Duration((e.t-t0)*1e9) - time.Since(start); d > 0 {
			time.Sleep(d)
		}
		if e.ev.Type == EV_SYN {
			pad.Syn()
		} else {
			pad.Write(e.ev.Type, e.ev.Code, e.ev.Value)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	li.Process.Kill()
	li.Wait()
	clicks, scrolls := 0, 0
	for l := range lines {
		switch {
		case strings.Contains(l, "POINTER_BUTTON") && strings.Contains(l, "pressed"):
			clicks++
			f := strings.Fields(l)
			fmt.Println("click:", strings.Join(f[2:5], " "))
		case strings.Contains(l, "POINTER_SCROLL_FINGER"):
			scrolls++
		}
	}
	fmt.Printf("libinput made %d clicks and %d scroll events from %s\n", clicks, scrolls, args[0])
	return nil
}
