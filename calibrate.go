// The calibration: record the pad's packets while the person does a few tasks, measure every number of the
// filter from them (calibration.go), and refuse a result that makes no sense (R11). Run on the laptop, as
// root, with the desktop open:
//
//	sudo tpfilter calibrate                    # all tasks, about 4 minutes
//	sudo tpfilter calibrate --only two_diag    # do some tasks again
//	sudo tpfilter calibrate --learn-only       # learn again from the recordings already made
//	tpfilter calibrate --demo                  # try the screens with a fake pad; nothing is learned
//
// It shows each task full screen (a page in the browser, see calibrate_ui.go) and waits: press SPACE when you
// have read it, the screen turns GREEN, and the recording starts when you touch the pad (R repeats the task
// before, Esc stops). Each task is written to /var/lib/tpfilter/recordings as a recording with what is true
// about it in its header; the filter is stopped meanwhile and the pad does not move the pointer.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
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
	RecordingsDir = "/var/lib/tpfilter/recordings"
	ReportPath    = "/var/lib/tpfilter/report.html"
)

// Each task records one kind of use that the learning step needs (Learn in calibration.go).
type calTask struct {
	name       string
	secs       int    // how long it records; a task with taps ends when they are all in
	truth      string // what is true about the recording: "fingers=2 taps=10"
	big, small string // what to do, details
}

const tapHelp = "Quick, light taps, each one in a different place.\nTake your time: the screen counts your taps."

var calTasks = []calTask{
	{"one_move", 45, "fingers=1 taps=0", "ONE finger, as in everyday use: move over the WHOLE pad", "Slow and fast lines, out to all four edges and into all corners. Do not lift."},
	{"near", 25, "near=1", "NEAR but not touching: slide ONE finger on thin cardboard that lies on the pad",
		"Cardboard about 1 mm thick (like a cereal box), or a sheet of paper folded 3 times. Lay it on the pad and slide your finger on it with NORMAL pressure, as if it were the pad. Cover the whole pad."},
	{"one_still", 20, "fingers=1 taps=0", "ONE finger: hold it still, then move a little", "Follow the screen. Do not lift."},
	{"taps", 120, "fingers=1 taps=10", "ONE finger: tap 10 times", tapHelp},
	{"two_side", 20, "fingers=2 taps=0", "TWO fingers SIDE BY SIDE: scroll up and down, then left and right", "Keep BOTH fingers on the pad. Lift them a few times."},
	{"two_diag", 15, "fingers=2 taps=0", "TWO fingers DIAGONAL, the way your hand rests: scroll up and down", "Keep BOTH fingers on the pad."},
	{"two_diag2", 15, "fingers=2 taps=0", "TWO fingers DIAGONAL, the OTHER way: scroll up and down", "Keep BOTH fingers on the pad."},
	{"two_stack", 15, "fingers=2 taps=0", "TWO fingers ONE ABOVE THE OTHER: scroll up and down", "Keep BOTH fingers on the pad."},
	{"two_still", 24, "fingers=2 taps=0", "TWO fingers: put them down and hold them COMPLETELY still", "Follow the screen. Each time a different way of holding them."},
	{"two_taps_side", 120, "fingers=2 taps=10", "TWO fingers SIDE BY SIDE: tap 10 times", tapHelp},
	{"two_taps_diag", 120, "fingers=2 taps=10", "TWO fingers DIAGONAL: tap 10 times", tapHelp},
}

// taps: how many touches a task wants (from its truth); 0 = it has a clock.
func (t calTask) taps() int {
	for _, kv := range strings.Fields(t.truth) {
		if v, ok := strings.CutPrefix(kv, "taps="); ok {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}

// Guided tasks: the screen says what to do right now and counts the seconds. The steps repeat until the task
// is over.
type guideStep struct {
	text string
	secs float64
}

var calGuide = map[string][]guideStep{
	"one_still": {{"HOLD STILL", 3}, {"MOVE a little, slowly", 2}},
	"two_still": {{"SIDE BY SIDE. Hold still", 3}, {"LIFT", 1}, {"DIAGONAL. Hold still", 3}, {"LIFT", 1},
		{"ONE ABOVE THE OTHER. Hold still", 3}, {"LIFT", 1}},
}

// Tasks that should reach every part of the pad: the screen shows a live map of the pad (grey = not visited
// yet, yellow = a little, green = enough). It is a guide only.
var calCover = map[string]bool{"one_move": true, "near": true, "two_side": true}

const (
	mapGX, mapGY = 10, 7 // cells across the pad in the live map
	coverEnough  = 6     // reports in a cell until it turns green
)

// padSource is the pad that is recorded: the real one (calibrate_linux.go) or a fake one (--demo).
type padSource interface {
	Name() string
	ButtonPad() bool
	Batches() <-chan []TimedPacket // what the pad sent; closed when the pad is gone
	Close()
}

var errStopped = errors.New("stopped")

// recorder walks the person through the tasks and writes one recording for each.
type recorder struct {
	ui    *calUI
	pad   padSource
	dir   string
	power string // "charger plugged in" or "on battery": the pad is worse on the charger

	minTask   time.Duration // SPACE ends a task only after this time, so the key that started it cannot end it
	stopPause time.Duration // how long the red STOP screen stays
	donePause time.Duration // how long the last screen stays
}

func newRecorder(ui *calUI, pad padSource, dir, power string) *recorder {
	return &recorder{ui: ui, pad: pad, dir: dir, power: power, minTask: 2 * time.Second, stopPause: 1500 * time.Millisecond, donePause: 2 * time.Second}
}

// run shows the first screen, then all tasks. errStopped = the person stopped it.
func (r *recorder) run(steps []calTask) error {
	if len(steps) == 0 {
		return errors.New("no task to record")
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	r.ui.show(uiState{Big: fmt.Sprintf("Touchpad calibration: %d short tasks", len(steps)),
		Small: "You need:\n- the charger plugged in (that is when the pad is at its worst)\n" +
			"- thin cardboard, about 1 mm, like a cereal box. Or a sheet of paper folded 3 times.\n\n" +
			"Use the pad as you do every day: same fingers, same pressure. Each task tells you if it wants something else.\n" +
			"Each task waits for you. Nothing is recorded until you touch the pad.\n\nPress SPACE to begin.   Esc = stop."})
	if r.ui.waitKey(-1) == "quit" {
		return errStopped
	}
	for i := 0; i < len(steps); {
		st := steps[i]
		progress := fmt.Sprintf("Task %d of %d", i+1, len(steps))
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
		fmt.Printf("recorded %-14s %6d packets\n", st.name, n)
		// R11: a recording that is not what was asked is done again now, not found out at the end
		if rec, err := ReadRecording(filepath.Join(r.dir, st.name+".pk")); err != nil || check(rec, episodes(rec.Reports())) != nil {
			why := "it could not be read"
			if err == nil {
				why = check(rec, episodes(rec.Reports())).Error()
			}
			fmt.Println("again:", why)
			r.ui.show(uiState{Colour: "red", Progress: progress, Big: "Once more, please", Small: "This task did not work: " + why + "\n\nPress SPACE to do it again.   Esc = stop."})
			if r.ui.waitKey(-1) == "quit" {
				return errStopped
			}
			continue
		}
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

// task records one task and returns the number of packets written, or -1 when the person asked to start it
// again. The recording replaces the older one of this task only when the task was finished.
func (r *recorder) task(st calTask, progress string) (int, error) {
	batches := r.pad.Batches()
	for drained := false; !drained; { // drop what came in before the start
		select {
		case _, ok := <-batches:
			drained = !ok
		default:
			drained = true
		}
	}
	cover := calCover[st.name]
	cells := make([]int, mapGX*mapGY)
	var last Report // the last report with a finger
	cov := func() *uiCover {
		if !cover {
			return nil
		}
		c := &uiCover{GX: mapGX, GY: mapGY, FX: -1, FY: -1}
		if last.Z > 0 {
			c.FX, c.FY = float64(last.X)/PadW, float64(last.Y)/PadH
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
	count := st.taps()
	small := st.small + fmt.Sprintf("\n\nThe %d seconds start when you touch the pad.", st.secs)
	switch {
	case count > 0:
		small = st.small
	case cover:
		small = st.small + "\nThe map shows where you have been. Grey = not visited yet. Visit every area you can reach.\nIt starts when you touch the pad. Press SPACE when you are done."
	}
	r.ui.show(uiState{Colour: "green", Progress: progress, Big: "GO:  " + st.big, Small: small, Cover: cov()})
	var first []TimedPacket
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
	tmp := filepath.Join(r.dir, st.name+".pk.tmp")
	fh, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	defer func() {
		fh.Close()
		os.Remove(tmp) // it is gone already when the task was finished
	}()
	w := bufio.NewWriter(fh)
	fmt.Fprintf(w, "# asked: %s. %s\n# truth: %s\n# recorded: %s, %s, by tpfilter calibrate %s\n",
		st.big, strings.ReplaceAll(st.small, "\n", " "), st.truth, time.Now().Format("2006-01-02 15:04"), r.power, version)
	n, t0 := 0, first[0].T
	var tc touchCounter
	var doneAt time.Time // when the last wanted touch ended
	counted := func() {
		if tc.touches == count && count > 0 && doneAt.IsZero() {
			doneAt = time.Now()
		}
	}
	write := func(pk []TimedPacket) {
		for _, p := range pk {
			fmt.Fprintf(w, "%.6f %x\n", p.T-t0, p.P[:])
			n++
			if rep, feels := tc.add(p); feels && rep.Z > 0 {
				last = rep
				cx, cy := min(rep.X*mapGX/(PadW+1), mapGX-1), min(rep.Y*mapGY/(PadH+1), mapGY-1)
				cells[cy*mapGX+cx]++
			}
			counted()
		}
	}
	guide := calGuide[st.name]
	cycle := 0.0
	for _, g := range guide {
		cycle += g.secs
	}
	start := time.Now()
	write(first)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
recording:
	for {
		el := time.Since(start).Seconds()
		left := float64(st.secs) - el
		if left <= 0 {
			break
		}
		if !doneAt.IsZero() && time.Since(doneAt) > 500*time.Millisecond {
			break // all touches are in, and half a second more
		}
		keys := fmt.Sprintf("\n%d seconds left.   SPACE = I am done.   R = start this task again.", int(left+1))
		switch {
		case guide != nil:
			e, k := math.Mod(el, cycle), 0
			for k < len(guide)-1 && e >= guide[k].secs {
				e -= guide[k].secs
				k++
			}
			r.ui.show(uiState{Colour: "green", Progress: progress, Big: fmt.Sprintf("%s   %d", guide[k].text, int(guide[k].secs-e+1)), Small: st.big + "\n" + st.small + keys, Cover: cov()})
		case count > 0:
			r.ui.show(uiState{Colour: "green", Progress: progress, Big: fmt.Sprintf("%d of %d", tc.touches, count), Small: st.big + "\n" + st.small + "\n\nR = start this task again.", Cover: cov()})
		default:
			r.ui.show(uiState{Colour: "green", Progress: progress, Big: "RECORDING:  " + st.big, Small: st.small + keys, Cover: cov()})
		}
		select {
		case <-r.ui.stop:
			return 0, errStopped
		case k := <-r.ui.keys: // SPACE = I am done with this task; R = start it again
			if k == "redo" {
				return -1, nil
			}
			if k == "go" && time.Since(start) > r.minTask {
				break recording
			}
		case b, ok := <-batches:
			if !ok {
				return 0, errors.New("the touchpad went away")
			}
			write(b)
		case <-tick.C:
			if tc.quiet(time.Now()) {
				last = Report{}
			}
			counted()
		}
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	if err := fh.Close(); err != nil {
		return 0, err
	}
	return n, os.Rename(tmp, filepath.Join(r.dir, st.name+".pk"))
}

// touchCounter counts touches as the learning step does (episodes): a touch ends when the pad felt nothing for
// 0.06 s, and it counts when its pressure was real at some time. (Counting every report without pressure as
// the end of a touch counted 10 taps where there were 7, and the learning step then refused the calibration.)
type touchCounter struct {
	touches  int
	touching bool
	peak     int
	seen     float64   // the pad's time of the last packet that felt something
	seenAt   time.Time // ... and when it came
}

func (c *touchCounter) end() {
	if c.touching && c.peak >= 60 {
		c.touches++
	}
	c.touching, c.peak = false, 0
}

// add takes a packet; for a position packet it gives its report, and if the pad felt something.
func (c *touchCounter) add(p TimedPacket) (rep Report, feels bool) {
	if c.touching && p.T-c.seen > 0.06 {
		c.end()
	}
	if p.P.isPicture() {
		cols := int(p.P[4]&0x7e)<<8 | int(p.P[1]&0x7f)<<2 | int(p.P[0]&0x30)>>4
		rows := int(p.P[3]&0x70)<<4 | int(p.P[2]&0x7f)<<1 | int(p.P[4]&1)
		feels = cols != 0 && rows != 0
	} else {
		rep = p.P.position()
		feels = rep.Z > 0
	}
	if feels {
		c.touching, c.seen, c.seenAt, c.peak = true, p.T, time.Now(), max(c.peak, rep.Z)
	}
	return rep, feels
}

// quiet ends a touch when no packet came for 0.06 s (after a lift the pad goes silent); true when one ended.
func (c *touchCounter) quiet(now time.Time) bool {
	if c.touching && now.Sub(c.seenAt) > 60*time.Millisecond {
		c.end()
		return true
	}
	return false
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

// recordSession stops the filter, takes the pad and runs the tasks on the desktop user's screen. The caller
// starts the filter again.
func recordSession(steps []calTask, dir string, u *user.User, device string) error {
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
	power := "on battery"
	if b, err := os.ReadFile("/sys/class/power_supply/AC/online"); err == nil && strings.TrimSpace(string(b)) == "1" {
		power = "charger plugged in"
	}
	return newRecorder(ui, pad, dir, power).run(steps)
}

// calibrateDemo runs the same screens with a fake pad, on any OS, without touching the filter. Nothing is
// learned from it.
func calibrateDemo(steps []calTask) error {
	dir, err := os.MkdirTemp("", "tpfilter-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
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
	err = newRecorder(ui, pad, dir, "demo").run(steps)
	if err == errStopped {
		fmt.Println("stopped")
		return nil
	}
	if err == nil {
		fmt.Println("demo finished")
	}
	return err
}

// learnFrom reads the recordings in dir and measures the numbers, starting from prev.
func learnFrom(dir string, prev Cal) (Cal, []string, []*Recording, error) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.pk"))
	var recs []*Recording
	for _, f := range files {
		rec, err := ReadRecording(f)
		if err != nil {
			return prev, nil, nil, err
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return prev, nil, nil, fmt.Errorf("no recordings in %s", dir)
	}
	cal, notes, err := Learn(prev, recs)
	return cal, notes, recs, err
}

// writeReport writes a page with the learned numbers and what the filter does with them on each recording.
func writeReport(path string, cal Cal, notes []string, recs []*Recording) error {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>Touchpad calibration</title><style>
body{font:15px/1.5 system-ui,sans-serif;margin:24px;max-width:1000px}td,th{padding:3px 10px;text-align:right}
td:first-child,th:first-child{text-align:left}table{border-collapse:collapse}tr:nth-child(even){background:#8881}
pre{background:#8881;padding:10px}</style></head><body>
<h1>Touchpad calibration</h1><p>` + time.Now().Format("2006-01-02 15:04") + `. What the filter does with the new numbers on the recordings they were learned from.</p>
<table><tr><th>Recording</th><th>Truth</th><th>Touches</th><th>With two fingers</th><th>Glitches, pad &rarr; filter</th><th>Moves while still, pad &rarr; filter</th></tr>
`)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Name < recs[j].Name })
	for _, rec := range recs {
		o := play(rec, cal)
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%d finger(s), %d taps</td><td>%d</td><td>%d</td><td>%d &rarr; %d</td><td>%.2f &rarr; %.2f</td></tr>\n",
			html.EscapeString(rec.Name), rec.Truth["fingers"], rec.Truth["taps"], o.touches, o.twoTouches, o.rawGlitches, o.glitches, o.rawTremble, o.tremble)
	}
	b.WriteString("</table>\n")
	if len(notes) > 0 {
		b.WriteString("<h2>Notes</h2><ul>")
		for _, n := range notes {
			b.WriteString("<li>" + html.EscapeString(n) + "</li>")
		}
		b.WriteString("</ul>\n")
	}
	js, _ := json.MarshalIndent(cal, "", " ")
	b.WriteString("<h2>The numbers</h2><pre>" + html.EscapeString(string(js)) + "</pre></body></html>\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func calibrateCommand(args []string) error {
	fs := flag.NewFlagSet("tpfilter calibrate", flag.ContinueOnError)
	only := fs.String("only", "", "only these tasks, by name and separated by commas (for example: two_diag,two_stack)")
	dir := fs.String("dir", RecordingsDir, "the folder with the recordings")
	out := fs.String("out", OwnCal, "the calibration file to write")
	rep := fs.String("report", ReportPath, "the report page to write")
	userName := fs.String("user", "", "the desktop user (default: the one who ran sudo)")
	device := fs.String("device", "", "name of the touchpad (default: the first touchpad found)")
	learnOnly := fs.Bool("learn-only", false, "do not record: learn again from the recordings already made")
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
		return calibrateDemo(steps)
	}
	active := *out == OwnCal // the running filter reads this file: it must start again
	restarted := false
	if !*learnOnly {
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
	prev, _, err := LoadCal()
	if err != nil {
		return err
	}
	cal, notes, recs, err := learnFrom(*dir, prev)
	if err != nil {
		return fmt.Errorf("%v\nNothing was saved: the old calibration stays", err)
	}
	for _, n := range notes {
		fmt.Println("note:", n)
	}
	if err := SaveCal(cal, *out); err != nil {
		return err
	}
	fmt.Println("wrote", *out)
	if err := writeReport(*rep, cal, notes, recs); err != nil {
		return err
	}
	fmt.Println("wrote", *rep)
	ok := true
	if active || !*learnOnly {
		systemctl("restart", "tpfilter")
		restarted = true
		time.Sleep(2 * time.Second)
		if ok = systemctl("is-active", "--quiet", "tpfilter") == nil; !ok {
			fmt.Println("the filter did NOT start: journalctl -u tpfilter -n 20")
		}
	}
	if *noOpen {
		return nil
	}
	if os.Geteuid() != 0 { // not root (possible with --learn-only): this is the desktop user already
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
