// First-time calibration of the touchpad filter. Run on the laptop, as root, with the desktop open:
//
//	sudo tpfilter calibrate                    # all 10 tasks, about 5 minutes
//	sudo tpfilter calibrate --only near,taps   # do some tasks again
//	sudo tpfilter calibrate --train-only       # learn again from the recordings already made
//	tpfilter calibrate --demo                  # try the screens with a fake pad; nothing is learned
//
// It shows each task full screen (a page in the browser, see calibrate_ui.go) and waits: press SPACE when
// you have read it, the screen turns GREEN, and the recording starts when you touch the pad (R repeats the
// task before, Esc stops). It records the raw pad for each task into /var/lib/tpfilter/captures, learns the
// model from all recordings found there (calibrate_train.go), writes /etc/tpfilter/calibration.json and
// restarts the filter, which reads that file at start. Then it opens /var/lib/tpfilter/report.html: heatmaps
// and curves of what it found (calibrate_report.go).
// The filter is stopped while this runs, and the pad does not move the pointer: use the keyboard.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	CapturesDir = "/var/lib/tpfilter/captures"
	ReportPath  = "/var/lib/tpfilter/report.html"
)

// Each task records one kind of use that the learning step needs.
type calTask struct {
	name       string
	secs       int
	big, small string // what to do, details
}

// Tasks without a clock: they end by themselves after this many touches.
var calCount = map[string]int{"two_taps_side": 6, "two_taps_diag": 6, "two_taps_diag2": 6}

const tapHelp = "Quick, light taps with both fingers at once, each one in a different place.\nTake your time: the screen counts your taps."
const countLimit = 120 // s: a task that counts touches gives up after this time

var calTasks = []calTask{
	{"one_normal", 45, "ONE finger, as in everyday use: move over the WHOLE pad", "Slow zigzag lines, out to all four edges and into all corners. Do not lift."},
	{"one_light", 35, "ONE finger, VERY LIGHT touch: move over the WHOLE pad", "Barely touch it, with the fingertip only: as light as you would ever use the pad. All edges and corners. Do not lift."},
	{"near", 35, "NEAR but not touching: slide ONE finger on thin cardboard that lies on the pad",
		"Cardboard about 1 mm thick (like a cereal box), or one sheet of paper folded 3 times (8 layers). Lay it on the pad and slide your finger on it with NORMAL pressure, as if it were the pad. Cover the whole pad."},
	{"one_strokes", 25, "ONE finger: short strokes", "Stroke, lift, put down again. Again and again, in different places."},
	{"taps", 25, "ONE finger: tap each time the screen says TAP", "Light, normal taps. Each one in a different place: top, bottom, left, right, corners, middle."},
	{"two_still", 27, "TWO fingers: put them down and hold COMPLETELY still, then lift. The screen counts for you.",
		"Each time in a different place. Sometimes the fingers side by side, sometimes one above the other."},
	{"two_slow", 30, "TWO fingers: scroll SLOWLY up and down, in different places", "Left side, middle, right side. Keep BOTH fingers on the pad the whole time."},
	{"two_side", 20, "TWO fingers: scroll LEFT and RIGHT, slowly", "Keep BOTH fingers on the pad the whole time. Do NOT lift."},
	{"two_fast", 24, "TWO fingers: one FAST swipe each time the screen says so", "Lift both fingers after each swipe."},
	{"one_then_two", 24, "ONE finger keeps moving all the time. A SECOND finger comes and goes when the screen says so.", "The first finger never lifts and never stops."},
	// The fingers of a real hand are seldom exactly side by side. On a pad like mine that changes everything
	// (lower pressure than one finger, a finger count that flickers), so each way of holding them is its own
	// task. The tap tasks have no clock: they wait, count the taps and end by themselves.
	{"two_taps_side", countLimit, "TWO fingers SIDE BY SIDE: tap 6 times", tapHelp},
	{"two_taps_diag", countLimit, "TWO fingers DIAGONAL, the way your hand rests: tap 6 times", tapHelp},
	{"two_taps_diag2", countLimit, "TWO fingers DIAGONAL, the OTHER way: tap 6 times", tapHelp},
	{"two_diag", 12, "TWO fingers DIAGONAL, the way your hand rests: scroll up and down slowly", "Keep BOTH fingers on the pad the whole time."},
	{"two_diag2", 12, "TWO fingers DIAGONAL, the OTHER way: scroll up and down slowly", "Keep BOTH fingers on the pad the whole time."},
	{"two_stack", 12, "TWO fingers ONE ABOVE THE OTHER: scroll up and down slowly", "Keep BOTH fingers on the pad the whole time."},
	// only for a pad whose surface is the button: pressing it shakes the finger
	{"click", 15, "ONE finger resting on the pad: press the pad down to click, once per second", "The finger tries to stay in one place."},
}

// Guided tasks: the screen says what to do right now and counts the seconds. The steps repeat until the
// task is over. The text of each step is also written into the recording ("#phase <time> <text>"), so it
// is known what the fingers were doing at each moment.
type guideStep struct {
	text string
	secs float64
}

var calGuide = map[string][]guideStep{
	"taps": {{"TAP", 0.3}, {"", 0.5}},
	"two_still": {{"PUT DOWN two fingers SIDE BY SIDE. Hold still", 3}, {"LIFT. Go to another place", 1.5},
		{"PUT DOWN two fingers ONE ABOVE THE OTHER. Hold still", 3}, {"LIFT. Go to another place", 1.5}},
	"two_fast": {{"SWIPE UP", 0.9}, {"lift", 0.6}, {"SWIPE DOWN", 0.9}, {"lift", 0.6},
		{"SWIPE LEFT", 0.9}, {"lift", 0.6}, {"SWIPE RIGHT", 0.9}, {"lift", 0.6}},
	"one_then_two": {{"ONE finger. Keep moving", 3}, {"ADD the second finger. Keep moving", 3}},
}

// Tasks that should reach every part of the pad: the screen shows a live map of the pad, drawn over the
// full range the pad reports (grey = not visited yet, yellow = a little, green = enough). It is a guide
// only. Cells that no finger can reach stay grey.
var calCover = map[string]bool{"one_normal": true, "one_light": true, "near": true, "taps": true, "two_still": true, "two_slow": true}

const coverEnough = 6 // reports in a cell of the map until it turns green

// padSource is the pad that is recorded: the real one (calibrate_linux.go) or a fake one (--demo).
type padSource interface {
	Name() string
	Range() [4]int // x0, x1, y0, y1 as the pad reports it
	ButtonPad() bool
	Batches() <-chan []recEvent // what the pad sent, with the time of each event; closed when the pad is gone
	Close()
}

var errStopped = errors.New("stopped")

// recorder walks the person through the tasks and writes one recording for each.
type recorder struct {
	ui     *calUI
	pad    padSource
	capdir string
	ac     string // "1" = the charger is plugged in; it goes into the first line of each recording

	minTask   time.Duration // SPACE ends a task only after this time, so the key that started it cannot end it
	stopPause time.Duration // how long the red STOP screen stays
	donePause time.Duration // how long the last screen stays
}

func newRecorder(ui *calUI, pad padSource, capdir, ac string) *recorder {
	return &recorder{ui: ui, pad: pad, capdir: capdir, ac: ac, minTask: 2 * time.Second, stopPause: 1500 * time.Millisecond, donePause: 2 * time.Second}
}

// run shows the first screen, then all tasks. errStopped = the person stopped it.
func (r *recorder) run(steps []calTask) error {
	if !r.pad.ButtonPad() {
		var keep []calTask
		for _, st := range steps {
			if st.name != "click" {
				keep = append(keep, st)
			}
		}
		steps = keep
	}
	if len(steps) == 0 {
		return errors.New("no task to record")
	}
	if err := os.MkdirAll(r.capdir, 0o755); err != nil {
		return err
	}
	r.ui.show(uiState{Big: fmt.Sprintf("Touchpad calibration: %d short tasks", len(steps)),
		Small: "You need:\n- the charger plugged in (that is when the pad is at its worst)\n" +
			"- a piece of thin cardboard, about 1 mm, like a cereal box. Or one sheet of paper folded 3 times.\n\n" +
			"Use the pad as you do every day: same fingers, same pressure. Each task tells you if it wants something else.\n" +
			"Each task waits for you. Nothing is recorded until you touch the pad.\n\nPress SPACE to begin.   Esc = stop."})
	if r.ui.waitKey(-1) == "quit" {
		return errStopped
	}
	for i := 0; i < len(steps); {
		st := steps[i]
		progress := fmt.Sprintf("Task %d of %d", i+1, len(steps))
		// 1) the instruction stays on screen until the person is ready
		hint := "Press SPACE when you have read this. The screen turns GREEN,\nand the recording starts when you touch the pad."
		if i > 0 {
			hint += "\n(R = do the task before this one again.  Esc = stop the calibration)"
		}
		r.ui.show(uiState{Progress: progress, Big: st.big, Small: st.small + "\n\n" + hint})
		switch r.ui.waitKey(-1) {
		case "quit":
			return errStopped
		case "redo":
			if i > 0 {
				i--
			}
			continue
		}
		n, err := r.task(st, progress)
		if err != nil {
			return err
		}
		if n < 0 { // R: this task again, from its instruction
			continue
		}
		fmt.Printf("recorded %-14s %6d events\n", st.name, n)
		r.ui.show(uiState{Colour: "red", Progress: progress, Big: "STOP", Small: fmt.Sprintf("Task %d of %d is done. Take your hand off the pad.", i+1, len(steps))})
		if !r.ui.pause(r.stopPause) {
			return errStopped
		}
		i++
	}
	r.ui.show(uiState{Big: "Done. Thank you!", Small: "Learning from the recordings ..."})
	r.ui.pause(r.donePause)
	return nil
}

// task records one task and returns the number of events written, or -1 when the person asked to start
// it again. The recording replaces the older one of this task only when the task was finished.
func (r *recorder) task(st calTask, progress string) (int, error) {
	rng := r.pad.Range()
	batches := r.pad.Batches()
	for drained := false; !drained; { // drop what came in before the start
		select {
		case _, ok := <-batches:
			drained = !ok
		default:
			drained = true
		}
	}
	// the live map
	cover := calCover[st.name]
	cells := make([]int, mapGX*mapGY)
	px, py, pz, touching := 0, 0, 0, false
	cov := func() *uiCover {
		if !cover {
			return nil
		}
		c := &uiCover{GX: mapGX, GY: mapGY, FX: -1, FY: -1}
		if touching && pz > 0 {
			c.FX = float64(px-rng[0]) / float64(maxI(1, rng[1]-rng[0]))
			c.FY = float64(py-rng[2]) / float64(maxI(1, rng[3]-rng[2]))
		}
		b := make([]byte, len(cells))
		for i, n := range cells {
			switch {
			case n == 0:
				b[i] = '0'
			case n < coverEnough:
				b[i] = '1'
			default:
				b[i] = '2'
			}
		}
		c.Cells = string(b)
		return c
	}
	// 2) the clock starts when the finger reaches the pad (for the "near" task: comes near it)
	small := st.small + fmt.Sprintf("\n\nThe %d seconds start when you touch the pad.", st.secs)
	count := calCount[st.name]
	if count > 0 {
		small = st.small
	}
	if cover {
		small = st.small + "\nThe map shows where you have been. Grey = not visited yet. Visit every area you can reach.\nIt starts when you touch the pad. Press SPACE when you are done."
	}
	r.ui.show(uiState{Colour: "green", Progress: progress, Big: "GO:  " + st.big, Small: small, Cover: cov()})
	var first []recEvent
	for first == nil {
		select {
		case <-r.ui.stop:
			return 0, errStopped
		case k := <-r.ui.keys:
			if k == "redo" {
				return -1, nil
			}
		case b, ok := <-batches:
			if !ok {
				return 0, errors.New("the touchpad went away")
			}
			first = b
		}
	}
	tmp := filepath.Join(r.capdir, st.name+".csv.tmp")
	fh, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	defer func() {
		fh.Close()
		os.Remove(tmp) // it is gone already when the task was finished
	}()
	w := bufio.NewWriter(fh)
	fmt.Fprintf(w, "# step=%s ac=%s secs=%d range=%d,%d,%d,%d\n", st.name, r.ac, st.secs, rng[0], rng[1], rng[2], rng[3])
	n := 0
	touches, peak, lastUp := 0, 0, 0.0
	var doneAt time.Time // when the last wanted touch ended
	write := func(evs []recEvent) {
		for _, e := range evs {
			fmt.Fprintf(w, "%.6f,%d,%d,%d\n", e.t, e.ev.Type, e.ev.Code, e.ev.Value)
			n++
			v := int(e.ev.Value)
			switch {
			case e.ev.Type == EV_ABS && e.ev.Code == ABS_X:
				px = v
			case e.ev.Type == EV_ABS && e.ev.Code == ABS_Y:
				py = v
			case e.ev.Type == EV_ABS && e.ev.Code == ABS_PRESSURE:
				pz = v
				if v > peak {
					peak = v
				}
			case e.ev.Type == EV_KEY && e.ev.Code == BTN_TOUCH:
				// one touch = the pad said "touch", the pressure was real at some time, and it ended
				if touching && v == 0 && peak >= 60 && e.t-lastUp > 0.15 {
					touches++
					lastUp = e.t
					if touches == count {
						doneAt = time.Now()
					}
				}
				if v != 0 {
					peak = 0
				}
				touching = v != 0
			case e.ev.Type == EV_SYN && e.ev.Code == 0 && touching && pz > 0:
				cy := clampI((py-rng[2])*mapGY/maxI(1, rng[3]-rng[2]+1), 0, mapGY-1)
				cx := clampI((px-rng[0])*mapGX/maxI(1, rng[1]-rng[0]+1), 0, mapGX-1)
				cells[cy*mapGX+cx]++
			}
		}
	}
	guide := calGuide[st.name]
	cycle := 0.0
	for _, g := range guide {
		cycle += g.secs
	}
	t0, phase := time.Now(), -1
	write(first)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
recording:
	for {
		el := time.Since(t0).Seconds()
		left := float64(st.secs) - el
		if left <= 0 {
			break
		}
		if !doneAt.IsZero() && time.Since(doneAt) > 500*time.Millisecond {
			break // all touches are in (and half a second more, for what the pad sends after a lift)
		}
		keys := fmt.Sprintf("\n%d seconds left.   SPACE = I am done.   R = start this task again.", int(left+1))
		if guide != nil {
			// which step of the cycle are we in, and how long is left of it
			e, k := math.Mod(el, cycle), 0
			for k < len(guide)-1 && e >= guide[k].secs {
				e -= guide[k].secs
				k++
			}
			text, colour := guide[k].text, "green"
			if k != phase {
				phase = k
				name := text
				if name == "" {
					name = "-"
				}
				fmt.Fprintf(w, "#phase %.6f %s\n", float64(time.Now().UnixNano())/1e9, name)
			}
			if text == "" {
				colour = ""
			}
			if guide[k].secs >= 2 {
				text += fmt.Sprintf("   %d", int(guide[k].secs-e+1))
			}
			r.ui.show(uiState{Colour: colour, Progress: progress, Big: text, Small: st.big + "\n" + st.small + keys, Cover: cov()})
		} else if count > 0 {
			r.ui.show(uiState{Colour: "green", Progress: progress, Big: fmt.Sprintf("%d of %d", touches, count),
				Small: st.big + "\n" + st.small + "\n\nR = start this task again.", Cover: cov()})
		} else {
			r.ui.show(uiState{Colour: "green", Progress: progress, Big: "RECORDING:  " + st.big, Small: st.small + keys, Cover: cov()})
		}
		select {
		case <-r.ui.stop:
			return 0, errStopped
		case k := <-r.ui.keys: // SPACE = I am done with this task; R = start it again
			if k == "redo" {
				return -1, nil
			}
			if k == "go" && time.Since(t0) > r.minTask {
				break recording
			}
		case b, ok := <-batches:
			if !ok {
				return 0, errors.New("the touchpad went away")
			}
			write(b)
		case <-tick.C:
		}
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	if err := fh.Close(); err != nil {
		return 0, err
	}
	return n, os.Rename(tmp, filepath.Join(r.capdir, st.name+".csv"))
}

// pickTasks: all tasks, or only the ones named in `only` (separated by commas).
func pickTasks(only string) ([]calTask, error) {
	if only == "" {
		return calTasks, nil
	}
	want := map[string]bool{}
	for _, n := range strings.Split(only, ",") {
		want[strings.TrimSpace(n)] = true
	}
	var steps []calTask
	var names []string
	for _, t := range calTasks {
		names = append(names, t.name)
		if want[t.name] {
			steps = append(steps, t)
			delete(want, t.name)
		}
	}
	for n := range want {
		return nil, fmt.Errorf("--only: no task is called %q (the tasks: %s)", n, strings.Join(names, ", "))
	}
	return steps, nil
}

// ---- the desktop user: the browser, the notification and the report run as that user, not as root ----

func desktopUser(name string) (*user.User, error) {
	if name != "" {
		return user.Lookup(name)
	}
	if s := os.Getenv("SUDO_USER"); s != "" && s != "root" {
		return user.Lookup(s)
	}
	dirs, _ := os.ReadDir("/run/user") // whoever has a login session
	var ids []string
	for _, d := range dirs {
		if n, err := strconv.Atoi(d.Name()); err == nil && n >= 1000 {
			ids = append(ids, d.Name())
		}
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		return user.LookupId(ids[0])
	}
	return nil, errors.New("no desktop user found: use --user NAME")
}

// userCmd makes a command that runs as the desktop user, on that user's screen.
func userCmd(u *user.User, args ...string) *exec.Cmd {
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" { // sudo passes these on, on many systems
			return key + "=" + v
		}
		return key + "=" + fallback
	}
	full := []string{"-u", u.Username, "env", env("DISPLAY", ":0"), env("XAUTHORITY", u.HomeDir+"/.Xauthority"),
		"XDG_RUNTIME_DIR=/run/user/" + u.Uid, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/" + u.Uid + "/bus"}
	return exec.Command("sudo", append(full, args...)...)
}

// browser is the window with the calibration's page.
type browser struct {
	cmd     *exec.Cmd     // a browser of its own, started for this page; nil = a tab in the user's browser
	profile string        // its temporary profile folder
	gone    chan struct{} // closed when cmd has ended
	closing atomic.Bool
}

// openBrowser shows the page to the desktop user. Chrome or Chromium can open it as a full-screen window
// without tabs and menus, with a fresh profile (so it asks nothing and restores nothing). Any other
// browser gets a normal tab, and the page then asks the person to press F11.
func openBrowser(u *user.User, ui *calUI) *browser {
	b := &browser{}
	tab := func() {
		ui.setF11(true)
		cmd := userCmd(u, "xdg-open", ui.URL)
		if cmd.Start() == nil {
			go cmd.Wait()
		} else {
			fmt.Println("could not open a browser. Open this page yourself:", ui.URL)
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		dir, err := os.MkdirTemp("", "tpfilter-calibrate-")
		if err != nil {
			break
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		os.Chown(dir, uid, gid)
		cmd := userCmd(u, path, "--app="+ui.URL, "--start-fullscreen", "--no-first-run", "--no-default-browser-check", "--user-data-dir="+dir)
		if cmd.Start() != nil {
			os.RemoveAll(dir)
			continue
		}
		b.cmd, b.profile, b.gone = cmd, dir, make(chan struct{})
		started := time.Now()
		go func() {
			cmd.Wait()
			close(b.gone)
			switch {
			case b.closing.Load():
			case time.Since(started) < 3*time.Second: // it did not come up at all: use a normal tab
				tab()
			default: // the person closed the window
				ui.quit()
			}
		}()
		return b
	}
	tab()
	return b
}

// close ends the browser that was started for the page, and removes its profile.
func (b *browser) close() {
	b.closing.Store(true)
	if b.cmd == nil {
		return
	}
	b.cmd.Process.Signal(syscall.SIGTERM) // sudo passes it on to the browser
	select {
	case <-b.gone:
	case <-time.After(2 * time.Second):
		b.cmd.Process.Kill()
	}
	// whatever is left of it: every process of this browser has the profile folder in its command line
	exec.Command("pkill", "-f", "--", "--user-data-dir="+b.profile).Run()
	os.RemoveAll(b.profile)
}

func systemctl(args ...string) error { return exec.Command("systemctl", args...).Run() }

// recordSession stops the filter, takes the pad and runs the tasks on the desktop user's screen. The
// caller starts the filter again.
func recordSession(steps []calTask, capdir string, u *user.User, device string) error {
	ui, err := newCalUI()
	if err != nil {
		return err
	}
	defer ui.close()
	ui.show(uiState{Big: "Touchpad calibration", Small: "Get ready ..."})
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		<-sig
		ui.quit()
	}()
	br := openBrowser(u, ui)
	defer br.close()
	systemctl("stop", "tpfilter")
	time.Sleep(time.Second)
	pad, err := openPad(device)
	if err != nil {
		return err
	}
	defer pad.Close() // the pad belonged to the calibration: it did not move the pointer or click on the desktop
	fmt.Println("touchpad:", pad.Name())
	ac := "?"
	if b, err := os.ReadFile("/sys/class/power_supply/AC/online"); err == nil {
		ac = strings.TrimSpace(string(b))
	}
	return newRecorder(ui, pad, capdir, ac).run(steps)
}

// calibrateDemo runs the same screens with a fake pad, on any OS, without touching the filter: to see or
// test the page. Nothing is learned from it.
func calibrateDemo(steps []calTask, capdir string) error {
	if capdir == "" {
		dir, err := os.MkdirTemp("", "tpfilter-demo-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		capdir = dir
	}
	ui, err := newCalUI()
	if err != nil {
		return err
	}
	defer ui.close()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		<-sig
		ui.quit()
	}()
	fmt.Println("demo with a fake pad (nothing is learned). Open this page:", ui.URL)
	pad := newFakePad()
	defer pad.Close()
	err = newRecorder(ui, pad, capdir, "?").run(steps)
	if err == errStopped {
		fmt.Println("stopped")
		return nil
	}
	if err == nil {
		fmt.Println("demo finished")
	}
	return err
}

func calibrateCommand(args []string) error {
	fs := flag.NewFlagSet("tpfilter calibrate", flag.ContinueOnError)
	only := fs.String("only", "", "only these tasks, by name and separated by commas (for example: near,two_side)")
	dir := fs.String("dir", CapturesDir, "the folder with the recordings")
	out := fs.String("out", OwnCalibration, "the calibration file to write")
	rep := fs.String("report", ReportPath, "the report page to write")
	userName := fs.String("user", "", "the desktop user (default: the one who ran sudo)")
	device := fs.String("device", "", "name of the touchpad (default: the first touchpad found)")
	trainOnly := fs.Bool("train-only", false, "do not record: learn again from the recordings already made")
	noOpen := fs.Bool("no-open", false, "do not open the report in the browser")
	demo := fs.Bool("demo", false, "show the tasks with a fake pad; works without a touchpad and learns nothing")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		os.Exit(2) // the flag package has said what is wrong
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("calibrate: unknown argument %q", fs.Arg(0))
	}
	steps, err := pickTasks(*only)
	if err != nil {
		return err
	}
	if *demo {
		capdir := ""
		if *dir != CapturesDir {
			capdir = *dir
		}
		return calibrateDemo(steps, capdir)
	}
	// The filter is restarted when it was stopped for the recording, and when its own calibration file
	// changed. A calibration written somewhere else (--out) is not what the running filter uses.
	active := *out == OwnCalibration
	restarted := false
	if !*trainOnly {
		if os.Geteuid() != 0 {
			return errors.New("run this as root (sudo)")
		}
		u, err := desktopUser(*userName)
		if err != nil {
			return err
		}
		defer func() {
			if !restarted {
				systemctl("restart", "tpfilter")
			}
		}()
		if err := recordSession(steps, *dir, u, *device); err == errStopped {
			fmt.Println("stopped: nothing was learned, the old calibration stays")
			return nil
		} else if err != nil {
			return err
		}
	}
	cal, err := trainCalibration(*dir)
	if err != nil {
		return err
	}
	if err := writeCalibration(cal, *out); err != nil {
		return err
	}
	fmt.Println("wrote", *out)
	// a page that shows what was found: heatmaps of the pad, curves, the model at work
	if err := writeReport(*dir, cal, active, *rep); err != nil {
		return err
	}
	fmt.Println("wrote", *rep)
	ok := true
	if active || !*trainOnly {
		// the new calibration is used from now on: restart the filter, check that it runs, and say so
		systemctl("restart", "tpfilter")
		restarted = true
		time.Sleep(2 * time.Second)
		ok = systemctl("is-active", "--quiet", "tpfilter") == nil
		switch {
		case !ok:
			fmt.Println("the filter did NOT start: journalctl -u tpfilter -n 20")
		case active:
			fmt.Println("the filter is running with the new calibration")
		default:
			fmt.Println("the filter is running again, with the calibration it had (the new one is in", *out+")")
		}
	}
	if *noOpen {
		return nil
	}
	if os.Geteuid() != 0 { // not root (possible with --train-only): this is the desktop user already
		if cmd := exec.Command("xdg-open", *rep); cmd.Start() == nil {
			go cmd.Wait()
		}
		return nil
	}
	u, err := desktopUser(*userName)
	if err != nil {
		fmt.Println("the report was not opened:", err)
		return nil
	}
	if active {
		title, body := "Touchpad calibration finished", "The filter is running with the new calibration."
		if !ok {
			title, body = "Touchpad calibration: problem", "The filter did not start."
		}
		userCmd(u, "notify-send", "-t", "15000", title, body).Run()
	}
	if cmd := userCmd(u, "xdg-open", *rep); cmd.Start() == nil {
		go cmd.Wait()
		time.Sleep(300 * time.Millisecond) // let it start before this program ends
	}
	return nil
}
