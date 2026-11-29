// The tray icon: "tpfilter tray", started with the desktop as the logged-in user. Its menu switches the filter
// on and off, and multitouch on and off, starts the calibration and opens the report. It talks to the desktop's tray over D-Bus
// (StatusNotifierItem), so it needs no GTK.
package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"time"

	"fyne.io/systray"
)

// padIcon draws a small touchpad: a rounded frame with two buttons at the bottom. slash = the filter does
// nothing now; dim = the filter is not running.
func padIcon(slash, dim bool) []byte {
	const n = 64
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	ink := color.RGBA{0xee, 0xee, 0xee, 0xff}
	if dim {
		ink = color.RGBA{0xe0, 0x90, 0x30, 0xff}
	}
	set := func(x, y int, c color.RGBA) {
		if x >= 0 && y >= 0 && x < n && y < n {
			img.SetRGBA(x, y, c)
		}
	}
	const x0, y0, x1, y1, r, w = 6, 10, 57, 53, 7, 4
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			// distance to the frame's inside: rounded corners
			cx, cy := x, y
			if cx < x0+r {
				cx = x0 + r
			} else if cx > x1-r {
				cx = x1 - r
			}
			if cy < y0+r {
				cy = y0 + r
			} else if cy > y1-r {
				cy = y1 - r
			}
			d2 := (x-cx)*(x-cx) + (y-cy)*(y-cy)
			if d2 > r*r {
				continue // outside the rounded corner
			}
			edge := x < x0+w || x > x1-w || y < y0+w || y > y1-w || (d2 > (r-w)*(r-w) && (cx != x && cy != y))
			line := y >= 38 && y < 38+3
			split := y >= 38 && x >= 30 && x < 33
			if edge || line || split {
				set(x, y, ink)
			}
		}
	}
	if slash {
		red := color.RGBA{0xe5, 0x3e, 0x3e, 0xff}
		for i := 4; i < n-4; i++ {
			for k := -3; k <= 3; k++ {
				set(i+k, n-1-i, red)
			}
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// filterState is what the running filter says about itself; nil when it is not running (systemd removes
// /run/tpfilter when the service stops).
func filterState() map[string]interface{} {
	b, err := os.ReadFile(StatePath)
	if err != nil {
		return nil
	}
	var st map[string]interface{}
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	return st
}

func trayCommand(args []string) error {
	systray.Run(trayReady, func() {})
	return nil
}

func trayReady() {
	icons := map[string][]byte{"on": padIcon(false, false), "off": padIcon(true, false), "down": padIcon(false, true)}
	head := systray.AddMenuItem("Touchpad filter", "")
	head.Disable()
	pad := systray.AddMenuItem("", "")
	pad.Disable()
	systray.AddSeparator()
	filter := systray.AddMenuItemCheckbox("Filter", "", false)
	multi := systray.AddMenuItemCheckbox("Multitouch", "", false)
	systray.AddSeparator()
	calibrate := systray.AddMenuItem("Calibrate the touchpad ... (about 4 minutes)", "")
	report := systray.AddMenuItem("Show the calibration report", "")
	note := systray.AddMenuItem("Not calibrated on this touchpad yet", "")
	note.Disable()
	systray.AddSeparator()
	quit := systray.AddMenuItem("Remove this icon (until the next login)", "")

	shown := "?" // what the icon shows now, so that nothing is redrawn when nothing changed
	refresh := func() {
		st := filterState()
		var sw Switches
		sw.Filter, _ = st["filter"].(bool)
		sw.Multitouch, _ = st["multitouch"].(bool)
		name, _ := st["pad"].(string)
		own, _ := st["own_calibration"].(bool)
		_, err := os.Stat(ReportPath)
		key := sw.String() + "|" + name + "|" + map[bool]string{true: "own", false: ""}[own] + map[bool]string{true: "|report", false: ""}[err == nil]
		if st == nil {
			key = "down"
		}
		if key == shown {
			return
		}
		shown = key
		tip := "Touchpad filter: not running"
		switch {
		case st == nil:
			systray.SetIcon(icons["down"])
			head.SetTitle("Touchpad filter: NOT running")
			pad.Hide()
		default:
			if !sw.Filter {
				systray.SetIcon(icons["off"])
			} else {
				systray.SetIcon(icons["on"])
			}
			head.SetTitle("Touchpad filter: running")
			if name == "" {
				name = "no touchpad found"
			}
			pad.SetTitle(name)
			pad.Show()
			tip = "Touchpad: " + sw.String()
		}
		systray.SetTooltip(tip)
		systray.SetTitle("Touchpad filter")
		o := map[bool]string{true: "on", false: "off"}
		for _, x := range []struct {
			it   *systray.MenuItem
			name string
			on   bool
		}{{filter, "Filter", sw.Filter}, {multi, "Multitouch", sw.Multitouch}} {
			x.it.SetTitle(x.name + ": " + o[x.on])
			if x.on {
				x.it.Check()
			} else {
				x.it.Uncheck()
			}
			if st == nil {
				x.it.Disable()
			} else {
				x.it.Enable()
			}
		}
		if err == nil {
			report.Enable()
		} else {
			report.Disable()
		}
		if st != nil && !own {
			note.Show()
		} else {
			note.Hide()
		}
	}
	refresh()

	clicked := make(chan string, 4)
	for name, it := range map[string]*systray.MenuItem{"filter": filter, "multitouch": multi} {
		go func(name string, it *systray.MenuItem) {
			for range it.ClickedCh {
				clicked <- name
			}
		}(name, it)
	}
	go func() {
		tick := time.NewTicker(3 * time.Second)
		for {
			select {
			case name := <-clicked: // the switch goes to the other side
				on, _ := filterState()[name].(bool)
				switchCommand([]string{name, map[bool]string{true: "off", false: "on"}[on]})
				time.Sleep(300 * time.Millisecond)
				shown = "?" // the click changed the check mark: draw it again from the real state
				refresh()
			case <-calibrate.ClickedCh:
				// needs root: pkexec asks for the password in a normal desktop dialog
				self, _ := os.Executable()
				name := ""
				if u, err := user.Current(); err == nil {
					name = u.Username
				}
				go startAndTell("The calibration did not start", "pkexec", self, "calibrate", "--user", name)
			case <-report.ClickedCh:
				go startAndTell("The report did not open", "xdg-open", ReportPath)
			case <-quit.ClickedCh:
				systray.Quit()
				return
			case <-tick.C:
				refresh()
			}
		}
	}()
}

// startAndTell runs a command and waits for it (so it does not stay behind as a zombie). If it fails, it says
// so in a desktop notification: a menu click that silently does nothing is the worst case.
// pkexec exits with 126 when the person closes the password dialog; that is not an error.
func startAndTell(what string, name string, args ...string) {
	var errOut bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stderr = &errOut
	err := cmd.Run()
	if err == nil {
		return
	}
	if ee, ok := err.(*exec.ExitError); ok && name == "pkexec" && ee.ExitCode() == 126 {
		return
	}
	msg := strings.TrimSpace(errOut.String())
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 300 {
		msg = msg[len(msg)-300:]
	}
	exec.Command("notify-send", "-i", "dialog-error", what, msg).Run()
}
