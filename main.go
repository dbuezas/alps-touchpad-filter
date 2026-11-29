// tpfilter: touchpad noise filter. One program, several commands (see usage).
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var version = "dev" // set by the build

//go:embed calibration.default.json
var defaultCalibration []byte // my pad, as a start for a pad that is not calibrated yet

const (
	OwnCalibration = "/etc/tpfilter/calibration.json" // made on this pad by the calibration
	SwitchFile     = "/etc/tpfilter/switches"         // the switches survive a restart
	oldModeFile    = "/etc/tpfilter/mode"             // where older versions kept their mode
	CtlPath        = "/run/tpfilter/ctl"              // a socket; anyone logged in may change a switch
	StatePath      = "/run/tpfilter/state"            // what the filter is doing now, for the tray icon
	Suffix         = " filtered"                      // the virtual pad is called "<name of the real pad> filtered"
)

// Switches: what the person chose. Filter off = the pad's own data, as the kernel makes it. Multitouch off =
// one finger only, so nothing can scroll or right-click by mistake.
type Switches struct {
	Filter     bool `json:"filter"`
	Multitouch bool `json:"multitouch"`
}

func (w Switches) String() string {
	o := map[bool]string{true: "on", false: "off"}
	return "filter " + o[w.Filter] + ", multitouch " + o[w.Multitouch]
}

// mode is what the filter does for these switches: on, single (one finger only), raw (the pad's own data with
// two-finger scrolling) or off (the real pad drives the desktop; my libinput quirk makes it a one-finger pad).
func (w Switches) mode() string {
	switch {
	case w.Filter && w.Multitouch:
		return "on"
	case w.Filter:
		return "single"
	case w.Multitouch:
		return "raw"
	}
	return "off"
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

// loadSwitches reads the switches; an older version's mode is taken over.
func loadSwitches() Switches {
	w := Switches{Filter: true, Multitouch: true}
	if b, err := os.ReadFile(SwitchFile); err == nil {
		json.Unmarshal(b, &w)
	} else if b, err := os.ReadFile(oldModeFile); err == nil {
		m := strings.TrimSpace(string(b))
		w = Switches{Filter: m == "on" || m == "single", Multitouch: m == "on" || m == "raw"}
	}
	return w
}

func saveSwitches(w Switches) {
	b, _ := json.Marshal(w)
	os.MkdirAll(filepath.Dir(SwitchFile), 0o755)
	os.WriteFile(SwitchFile, append(b, '\n'), 0o644)
}

// loadCalibration reads the pad's numbers: from `path` if given, else this pad's own file, else the
// built-in default. It returns the place it came from.
func loadCalibration(path string) (*Calibration, string, error) {
	data, from := defaultCalibration, "built-in default"
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, "", err
		}
		data, from = b, path
	} else if b, err := os.ReadFile(OwnCalibration); err == nil {
		data, from = b, OwnCalibration
	}
	cal := &Calibration{}
	if err := json.Unmarshal(data, cal); err != nil {
		return nil, "", fmt.Errorf("%s: %v", from, err)
	}
	h := cal.Hmm
	if len(h.Count) != 3 || len(h.Slot) != 4 || len(h.Pb) == 0 || len(h.Pb) != len(h.Press) {
		return nil, "", fmt.Errorf("%s: not a calibration file of this version", from)
	}
	return cal, from, nil
}

func usage() {
	fmt.Fprintf(os.Stderr, `tpfilter %s - touchpad noise filter

  sudo tpfilter install            install this program, its service and the tray icon
  sudo tpfilter uninstall          remove them again
  tpfilter run [pad name]          run the filter (the service does this)
  tpfilter filter on|off           the filter, or the pad's own data
  tpfilter multitouch on|off       two fingers (scroll, right click), or one finger only
  tpfilter state                   show what the running filter does
  tpfilter tray                    show the tray icon (started with the desktop)
  tpfilter record [stop]           the running filter saves what the pad sends, to /var/lib/tpfilter/live
  tpfilter replay FILE.csv [CAL.json]  run the filter on a recording and print what comes out
  tpfilter calibrate [options]     record this pad and learn its numbers (as root; -h shows the options)
  sudo tpfilter selftest           check the whole program on a fake pad (the real pad is not touched)
  sudo tpfilter libinput-check FILE.csv  play a recording through the filter and show what libinput makes of it
  tpfilter version
`, version)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "run":
		name := ""
		if len(os.Args) > 2 {
			name = os.Args[2]
		}
		err = runDaemon(name)
	case "filter", "multitouch":
		err = switchCommand(os.Args[1:])
	case "state":
		err = switchCommand(nil)
	case "install":
		err = installCommand(os.Args[2:])
	case "uninstall":
		err = uninstallCommand(os.Args[2:])
	case "libinput-check":
		err = libinputCheckCommand(os.Args[2:])
	case "selftest":
		err = selftestCommand(os.Args[2:])
	case "tray":
		err = trayCommand(os.Args[2:])
	case "record": // "tpfilter record" / "tpfilter record stop": the running filter saves the pad's events
		cmd := "record"
		if len(os.Args) > 2 && os.Args[2] == "stop" {
			cmd = "stop"
		}
		err = switchCommand([]string{cmd})
	case "replay":
		if len(os.Args) < 3 {
			usage()
		}
		calPath := ""
		if len(os.Args) > 3 {
			calPath = os.Args[3]
		}
		var cal *Calibration
		if cal, _, err = loadCalibration(calPath); err == nil {
			var f *Filter
			if f, _, err = replay(os.Args[2], cal, os.Stdout); err == nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(os.Args[2]), f.Totals)
			}
		}
	case "calibrate":
		err = calibrateCommand(os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tpfilter:", err)
		os.Exit(1)
	}
}
