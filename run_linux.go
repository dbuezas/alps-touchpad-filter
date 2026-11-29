// The running program: the pad's bytes go through the estimator to a virtual pad. Also the control socket that
// the tray icon (and "tpfilter filter|multitouch on|off") talk to.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	SwitchFile = "/etc/tpfilter/switches" // the switches survive a restart
	CtlPath    = "/run/tpfilter/ctl"      // a socket; anyone logged in may change a switch
	StatePath  = "/run/tpfilter/state"
	Suffix     = " filtered" // the virtual pad is called "<name of the real pad> filtered"
)

// Switches: what the person chose. Filter off = the pad's own data, as the kernel makes it. Multitouch off = one
// finger only, so nothing can scroll or right-click by mistake.
type Switches struct {
	Filter     bool `json:"filter"`
	Multitouch bool `json:"multitouch"`
}

func (w Switches) String() string {
	o := map[bool]string{true: "on", false: "off"}
	return "filter " + o[w.Filter] + ", multitouch " + o[w.Multitouch]
}

// set changes a switch from a command like "filter off"; false when the command is not one.
func (w *Switches) set(cmd string) bool {
	name, val, _ := strings.Cut(strings.TrimSpace(cmd), " ")
	if val != "on" && val != "off" {
		return false
	}
	switch name {
	case "filter":
		w.Filter = val == "on"
	case "multitouch":
		w.Multitouch = val == "on"
	default:
		return false
	}
	return true
}

func loadSwitches() Switches {
	w := Switches{Filter: true, Multitouch: true}
	if b, err := os.ReadFile(SwitchFile); err == nil {
		json.Unmarshal(b, &w)
	}
	return w
}

func saveSwitches(w Switches) {
	b, _ := json.Marshal(w)
	os.MkdirAll(filepath.Dir(SwitchFile), 0o755)
	os.WriteFile(SwitchFile, append(b, '\n'), 0o644)
}

// state is what the filter does now, for the tray icon.
var state = map[string]any{}

func writeState(kv ...any) {
	for i := 0; i+1 < len(kv); i += 2 {
		state[kv[i].(string)] = kv[i+1]
	}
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
		log.Printf("no control socket (%v): the switches cannot be changed while running", err)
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

// switchCommand: "tpfilter filter off", "tpfilter multitouch on" change a switch of the running filter;
// "tpfilter state" shows what it does.
func switchCommand(args []string) error {
	if len(args) == 0 {
		b, err := os.ReadFile(StatePath)
		if err != nil {
			return errors.New("the filter is not running")
		}
		fmt.Println(string(b))
		return nil
	}
	cmd := strings.Join(args, " ")
	if !new(Switches).set(cmd) {
		return fmt.Errorf("%q: use filter on|off or multitouch on|off", cmd)
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: CtlPath, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("the filter does not answer (%v)", err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte(cmd))
	return err
}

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

// runCommand is "tpfilter run [--lab]", what the service starts.
func runCommand(withLab bool) error {
	log.SetFlags(0)
	cal, from, err := LoadCal()
	if err != nil {
		return err
	}
	log.Printf("tpfilter %s; calibration: %s", version, from)
	sw := loadSwitches()
	writeState("filter", sw.Filter, "multitouch", sw.Multitouch, "calibration", from, "own_calibration", from == OwnCal)
	ctl := openControl()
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
		writeState("pad", d.Name)
		err := runPad(d, cal, &sw, ctl, lab)
		d.Close()
		if errors.Is(err, errDeaf) {
			writeState("filter", false)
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

// estimatorFor: with multitouch off there are never two fingers.
func estimatorFor(sw Switches, cal Cal) *Estimator {
	if !sw.Multitouch {
		cal.Strong, cal.Weak = math.MaxInt32, math.MaxInt32
	}
	return NewEstimator(cal)
}

func runPad(src *InputDevice, cal Cal, sw *Switches, ctl <-chan string, lab *Lab) error {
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
	// The virtual pad is larger than the real one, so a glide never hits its edge. Its resolution must then be
	// given: without one, libinput takes any pad to be about 69 x 50 mm, and the pointer was 7 times slower.
	// A pad that has none gets the one libinput gives the real pad.
	if ax.Resolution == 0 || ay.Resolution == 0 {
		ax.Resolution, ay.Resolution = PadW/69, PadH/50
	}
	u, err := NewUInput(src.Name+Suffix, src.ID.Bustype, src.ID.Vendor, src.ID.Product, src.ID.Version,
		[]uint16{BTN_LEFT, BTN_RIGHT, BTN_MIDDLE, BTN_TOUCH, BTN_TOOL_FINGER, BTN_TOOL_DOUBLETAP},
		[]AbsAxis{{ABS_X, AbsInfo{Min: -OutPad, Max: PadW + OutPad, Resolution: ax.Resolution}}, {ABS_Y, AbsInfo{Min: -OutPad, Max: PadH + OutPad, Resolution: ay.Resolution}}},
		[]uint16{INPUT_PROP_POINTER})
	if err != nil {
		return err
	}
	defer u.Close()
	// R7: the kernel's pad is only made silent. When this program ends, the grab ends with it. With the filter
	// off the kernel's own data goes to the virtual pad, so the switch "multitouch" works there too.
	if err := src.Grab(true); err != nil {
		return err
	}
	defer src.Grab(false)
	log.Printf("listening on %q: %s", tap.Port, *sw)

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
		est     = estimatorFor(*sw, cal)
		kern    State // the kernel's pad, for the filter off
		kfing   = map[uint16]bool{}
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
		case m := <-ctl:
			if next := *sw; next.set(m) && next != *sw {
				*sw = next
				pad.show(State{}, [3]bool{}) // let go of everything before a switch changes
				est = estimatorFor(next, cal)
				saveSwitches(next)
				writeState("filter", next.Filter, "multitouch", next.Multitouch)
				log.Printf("now %s", next)
			}
		case mc := <-tune:
			cal.Motion = mc
			est.cal.Motion = mc
			log.Printf("lab: dead zone now %.3g units with one finger, %.3g with two (from the next touch)", mc.Still1, mc.Still2)
		case evs := <-kernel:
			for _, ev := range evs {
				if ev.Type == EV_KEY && ev.Code == BTN_TOUCH {
					touched = math.Inf(1)
					if ev.Value != 0 {
						touched = time.Since(start).Seconds()
					}
				}
				// the kernel's pad as it is, for the filter off
				switch {
				case ev.Type == EV_ABS && ev.Code == ABS_X:
					kern.X = float64(ev.Value)
				case ev.Type == EV_ABS && ev.Code == ABS_Y:
					kern.Y = float64(ev.Value)
				case ev.Type == EV_KEY && ev.Code == BTN_TOUCH:
					kern.Touch = ev.Value != 0
				case ev.Type == EV_KEY && (ev.Code == BTN_TOOL_FINGER || ev.Code == BTN_TOOL_DOUBLETAP || ev.Code == BTN_TOOL_TRIPLETAP || ev.Code == BTN_TOOL_QUADTAP):
					kfing[ev.Code] = ev.Value != 0
				case ev.Type == EV_KEY && ev.Code >= BTN_LEFT && ev.Code <= BTN_MIDDLE:
					buttons[ev.Code-BTN_LEFT] = ev.Value != 0
				case ev.Type == EV_SYN && ev.Code == 0 && !sw.Filter:
					kern.Fingers = 0
					if kern.Touch {
						kern.Fingers = 1
						if sw.Multitouch && (kfing[BTN_TOOL_DOUBLETAP] || kfing[BTN_TOOL_TRIPLETAP] || kfing[BTN_TOOL_QUADTAP]) {
							kern.Fingers = 2
						}
					}
					pad.show(kern, buttons)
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
					if sw.Filter {
						step(asm.Add(b.T+shift, p))
					}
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
		if sw.Filter {
			pad.show(est.At(now), buttons)
		}
		if time.Since(logged) > time.Minute {
			if reports > 0 {
				log.Printf("last minute: %d reports", reports)
			}
			reports, logged = 0, time.Now()
		}
	}
}
