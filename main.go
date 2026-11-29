// tpfilter: touchpad filter for ALPS v3 touchpads, from the pad's own bytes. One program, several commands.
package main

import (
	"fmt"
	"os"
)

var version = "dev" // set by the build

func usage() {
	fmt.Fprintf(os.Stderr, `tpfilter %s - touchpad filter

  install                (as root) install this program, its service and the tray icon
  uninstall              (as root) remove them again
  run [--lab]            run the filter (the service does this); --lab: a page on http://127.0.0.1:8765
                         that shows what the pad sends and what the filter makes of it
  filter on|off          the filter, or the pad's own data
  multitouch on|off      two fingers (scroll, right click), or one finger only
  state                  show what the running filter does
  tray                   show the tray icon (started with the desktop)
  calibrate [options]    (as root) record this pad and learn its numbers; -h shows the options
  show FILE.pk           write the lab page for a recording to standard output
  version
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
		err = runCommand(len(os.Args) > 2 && os.Args[2] == "--lab")
	case "filter", "multitouch":
		err = switchCommand(os.Args[1:])
	case "state":
		err = switchCommand(nil)
	case "install":
		err = installCommand(os.Args[2:])
	case "uninstall":
		err = uninstallCommand(os.Args[2:])
	case "tray":
		err = trayCommand(os.Args[2:])
	case "calibrate":
		err = calibrateCommand(os.Args[2:])
	case "show":
		if len(os.Args) < 3 {
			usage()
		}
		err = showCommand(os.Args[2])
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
