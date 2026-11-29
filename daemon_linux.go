// The running filter: grab the real pad, feed the filter, write the virtual pad. Also the control socket that
// the tray icon (and "tpfilter mode") talk to.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var state = map[string]interface{}{}

func writeState(mode string, kv ...interface{}) {
	for i := 0; i+1 < len(kv); i += 2 {
		state[kv[i].(string)] = kv[i+1]
	}
	state["mode"] = mode
	b, _ := json.Marshal(state)
	if os.WriteFile(StatePath+".tmp", b, 0o644) == nil {
		os.Rename(StatePath+".tmp", StatePath)
	}
}

// openControl makes the socket for the tray icon. Commands arrive on the channel.
func openControl() <-chan string {
	ch := make(chan string, 8)
	os.MkdirAll(filepath.Dir(CtlPath), 0o755)
	os.Remove(CtlPath)
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: CtlPath, Net: "unixgram"})
	if err != nil {
		log.Printf("no control socket (%v): the mode cannot be changed while running", err)
		return ch
	}
	os.Chmod(CtlPath, 0o666)
	go func() {
		buf := make([]byte, 64)
		for {
			n, _, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			ch <- strings.TrimSpace(string(buf[:n]))
		}
	}()
	return ch
}

func runDaemon(name string) error {
	log.SetFlags(0)
	cal, from, err := loadCalibration("")
	if err != nil {
		return err
	}
	note := ""
	if from != OwnCalibration {
		note = "  (NOT made on this pad: run the calibration)"
	}
	log.Printf("tpfilter %s; calibration: %s, made %s%s", version, from, cal.Made, note)
	mode := "on"
	var ctl <-chan string
	if name == "" { // a filter started for one named pad (a test) takes no commands
		if b, err := os.ReadFile(ModeFile); err == nil && isMode(strings.TrimSpace(string(b))) {
			mode = strings.TrimSpace(string(b))
		}
		ctl = openControl()
	}
	// Only the real filter (no pad name given) reports its state: a test instance on a fake pad (selftest,
	// libinput-check) must not overwrite it, or the tray icon shows the test's mode instead of the real one.
	report := name == ""
	// the service stops the filter with a signal: take the trace event away first
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sig
		rawCleanup()
		os.Exit(0)
	}()
	if report {
		writeState(mode, "calibration", from, "own_calibration", from == OwnCalibration)
	}
	for {
		d := FindPad(name)
		if d == nil {
			time.Sleep(2 * time.Second)
			continue
		}
		if report {
			writeState(mode, "pad", d.Name)
		}
		err := runPad(d, cal, &mode, ctl)
		d.Close()
		log.Printf("pad went away (%v); waiting for it to come back", err)
		time.Sleep(time.Second)
	}
}

func runPad(src *InputDevice, cal *Calibration, mode *string, ctl <-chan string) error {
	ax, e1 := src.AbsInfo(ABS_X)
	ay, e2 := src.AbsInfo(ABS_Y)
	ap, e3 := src.AbsInfo(ABS_PRESSURE)
	if err := errors.Join(e1, e2, e3); err != nil {
		return err
	}
	var out *UInput
	f := NewFilter(cal, ax, ay, ap, src.Props()[INPUT_PROP_BUTTONPAD], nil)
	out, err := NewUInput(src.Name+Suffix, src.ID.Bustype, src.ID.Vendor, src.ID.Product, src.ID.Version, VirtualKeys,
		[]AbsAxis{{ABS_X, f.Axo}, {ABS_Y, f.Ayo}, {ABS_PRESSURE, ap}}, []uint16{INPUT_PROP_POINTER})
	if err != nil {
		return err
	}
	defer out.Close()
	f.out = out
	grabbed := false
	setGrab := func(want bool) {
		if want != grabbed && src.Grab(want) == nil {
			grabbed = want
		}
	}
	defer setGrab(false)
	setMode := func(m string) {
		*mode = m
		f.Mode = m
		setGrab(m != "off")
	}
	setMode(*mode)

	tap, err := openRawTap(src, ax, ay)
	if err != nil {
		log.Printf("no raw reader (%v): the finger count comes from the kernel only", err)
	} else {
		log.Printf("raw reader on %q: the finger count comes from the pad's picture", tap.Port)
		defer tap.Close()
	}

	events := make(chan []recEvent, 16)
	gone := make(chan error, 1)
	go func() {
		for {
			evs, err := src.ReadTimed()
			if err != nil {
				gone <- err
				return
			}
			events <- evs
		}
	}()
	start := time.Now().Add(-1000 * time.Second) // "now" is never near zero
	statsT := time.Now()
	tick := time.NewTimer(time.Hour)
	for {
		// wake up every 10 ms while a finger is down or the page glides; else sleep until something happens
		wait := 5 * time.Second
		if f.Active() && *mode != "raw" && *mode != "off" {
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
		case err := <-gone:
			return err
		case cmd := <-ctl:
			if cmd == "record" || cmd == "stop" {
				rec.set(cmd == "record", src.Name)
				continue
			}
			if isMode(cmd) && cmd != *mode {
				f.ReleaseAll()
				setMode(cmd)
				os.MkdirAll(filepath.Dir(ModeFile), 0o755)
				os.WriteFile(ModeFile, []byte(cmd+"\n"), 0o644)
				log.Printf("mode: %s", cmd)
				writeState(cmd)
			}
		case tevs := <-events:
			now := time.Since(start).Seconds()
			if tap != nil {
				tevs = tap.annotate(tevs)
			}
			rec.write(tevs)
			evs := make([]Event, len(tevs))
			for i, e := range tevs {
				evs[i] = e.ev
			}
			switch *mode {
			case "raw":
				// no filter at all: copy what the pad says (position, pressure, finger count, buttons) to the
				// virtual pad, so the desktop's two-finger scrolling works on the unfiltered data
				for _, ev := range evs {
					switch {
					case ev.Type == EV_ABS && (ev.Code == ABS_X || ev.Code == ABS_Y || ev.Code == ABS_PRESSURE):
						out.Write(ev.Type, ev.Code, ev.Value)
					case ev.Type == EV_KEY && (ev.Code == BTN_TOOL_TRIPLETAP || ev.Code == BTN_TOOL_QUADTAP):
						out.Write(EV_KEY, BTN_TOOL_DOUBLETAP, ev.Value) // the virtual pad knows up to two fingers
					case ev.Type == EV_KEY:
						for _, k := range VirtualKeys {
							if k == ev.Code {
								out.Write(ev.Type, ev.Code, ev.Value)
							}
						}
					case ev.Type == EV_SYN && ev.Code == 0:
						out.Syn()
					}
				}
			case "off": // the real pad drives the desktop itself; drop our copy
				f.Idle()
			default:
				for _, ev := range evs {
					f.Feed(ev, now)
				}
			}
		case <-tick.C:
			if f.Active() && *mode != "raw" && *mode != "off" {
				f.Emit(time.Since(start).Seconds(), false)
			}
		}
		if time.Since(statsT) > time.Minute {
			if s := f.Stats; s["frames"] > 0 {
				log.Printf("last minute: frames=%d with_picture=%d ghosts_filtered=%d jumps_absorbed=%d lifts_held=%d glides=%d two_finger_starts=%d lift_rollbacks=%d",
					s["frames"], s["pictures"], s["ghosts"], s["jumps"], s["lifts"], s["glides"], s["twos"], s["rollbacks"])
			}
			f.Stats = map[string]int{}
			statsT = time.Now()
		}
	}
}

// modeCommand: "tpfilter mode" shows what the running filter does; "tpfilter mode raw" changes it.
func modeCommand(args []string) error {
	if len(args) == 0 {
		b, err := os.ReadFile(StatePath)
		if err != nil {
			return errors.New("the filter is not running")
		}
		fmt.Println(string(b))
		return nil
	}
	if !isMode(args[0]) && args[0] != "record" && args[0] != "stop" {
		return fmt.Errorf("unknown mode %q (use one of: %s)", args[0], strings.Join(Modes, ", "))
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: CtlPath, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("the filter does not answer (%v)", err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte(args[0]))
	return err
}

// recorder: "tpfilter record" makes the running filter save every event the pad sends, in the format of the
// recordings in captures/ (so "tpfilter replay" can run the filter on it again), until "tpfilter record stop".
// It is for finding out what the pad did when the filter did something wrong in normal use.
type liveRecorder struct {
	f    *os.File
	path string
}

var rec liveRecorder

const RecordDir = "/var/lib/tpfilter/live"

func (r *liveRecorder) set(on bool, pad string) {
	if r.f != nil {
		r.f.Close()
		log.Printf("recording stopped: %s", r.path)
		r.f = nil
	}
	if !on {
		return
	}
	os.MkdirAll(RecordDir, 0o755)
	r.path = filepath.Join(RecordDir, time.Now().Format("2006-01-02_15-04-05")+".csv")
	f, err := os.Create(r.path)
	if err != nil {
		log.Printf("cannot record: %v", err)
		return
	}
	fmt.Fprintf(f, "# step=live pad=%q\n", pad)
	r.f = f
	log.Printf("recording to %s", r.path)
}

func (r *liveRecorder) write(evs []recEvent) {
	if r.f == nil {
		return
	}
	for _, e := range evs {
		fmt.Fprintf(r.f, "%.6f,%d,%d,%d\n", e.t, e.ev.Type, e.ev.Code, e.ev.Value)
	}
}
