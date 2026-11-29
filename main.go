// tpfilter: touchpad noise filter. One program, several commands (see usage).
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

var version = "dev" // set by the build

//go:embed calibration.default.json
var defaultCalibration []byte // my pad, as a start for a pad that is not calibrated yet

const (
	OwnCalibration = "/etc/tpfilter/calibration.json" // made on this pad by the calibration
	ModeFile       = "/etc/tpfilter/mode"             // the chosen mode survives a restart
	CtlPath        = "/run/tpfilter/ctl"              // a socket; anyone logged in may send a mode
	StatePath      = "/run/tpfilter/state"            // what the filter is doing now, for the tray icon
	Suffix         = " filtered"                      // the virtual pad is called "<name of the real pad> filtered"
)

var Modes = []string{"on", "single", "raw", "off"}

func isMode(m string) bool {
	for _, k := range Modes {
		if k == m {
			return true
		}
	}
	return false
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
	if cal.Picture == nil || len(cal.Picture.W) != picClasses { // the learning step does not make this part yet
		def := &Calibration{}
		if err := json.Unmarshal(defaultCalibration, def); err != nil || def.Picture == nil || len(def.Picture.W) != picClasses {
			return nil, "", fmt.Errorf("built-in calibration has no picture part")
		}
		cal.Picture = def.Picture
	}
	return cal, from, nil
}

func usage() {
	fmt.Fprintf(os.Stderr, `tpfilter %s - touchpad noise filter

  sudo tpfilter install            install this program, its service and the tray icon
  sudo tpfilter uninstall          remove them again
  tpfilter run [pad name]          run the filter (the service does this)
  tpfilter mode [on|single|raw|off]  show or change what the running filter does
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
	case "mode":
		err = modeCommand(os.Args[2:])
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
		err = modeCommand([]string{cmd})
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
	case "rawconvert": // for developers: a log of the pad's raw bytes -> a recording with pictures
		if len(os.Args) < 3 {
			usage()
		}
		err = rawConvert(os.Args[2], os.Stdout)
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
