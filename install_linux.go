// "tpfilter install" and "tpfilter uninstall": the program installs itself. Everything it needs is inside it.
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed tpfilter.service
var serviceFile []byte

//go:embed 40-tpfilter.conf
var xorgFile []byte

//go:embed tpfilter-tray.desktop
var trayFile []byte

const (
	binPath     = "/usr/local/bin/tpfilter"
	servicePath = "/etc/systemd/system/tpfilter.service"
	xorgPath    = "/etc/X11/xorg.conf.d/40-tpfilter.conf"
	trayPath    = "/etc/xdg/autostart/tpfilter-tray.desktop"
)

// files of the first versions (Python, in /opt/tpfilter), removed on install and uninstall
var oldFiles = []string{"/usr/local/sbin/tpfilter-calibrate", "/opt/tpfilter"}

func needRoot(what string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("run this as root:  sudo tpfilter %s", what)
	}
	return nil
}

func copySelf(to string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if a, _ := filepath.EvalSymlinks(self); a == to {
		return nil
	}
	in, err := os.Open(self)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".new" // write beside it and rename, so a running filter keeps its own file
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Close()
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, to)
}

func systemctl(args ...string) error { return exec.Command("systemctl", args...).Run() }

func installCommand(args []string) error {
	if err := needRoot("install"); err != nil {
		return err
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("this installer needs systemd (systemctl was not found)")
	}
	os.MkdirAll(filepath.Dir(binPath), 0o755)
	if err := copySelf(binPath); err != nil {
		return err
	}
	if err := os.WriteFile(servicePath, serviceFile, 0o644); err != nil {
		return err
	}
	if _, err := os.Stat("/etc/X11"); err == nil { // Xorg: settings for the virtual pad (tap, two-finger scroll)
		os.MkdirAll(filepath.Dir(xorgPath), 0o755)
		os.WriteFile(xorgPath, xorgFile, 0o644)
	}
	if _, err := os.Stat(filepath.Dir(trayPath)); err == nil { // the tray icon starts with the desktop
		os.WriteFile(trayPath, trayFile, 0o644)
	}
	for _, p := range oldFiles {
		os.RemoveAll(p)
	}
	systemctl("daemon-reload")
	systemctl("enable", "tpfilter")
	systemctl("restart", "tpfilter")
	time.Sleep(2 * time.Second)
	if systemctl("is-active", "--quiet", "tpfilter") != nil {
		return errors.New("the filter did not start. See:  journalctl -u tpfilter -n 20")
	}
	fmt.Println("The filter is running.")
	fmt.Println("Next: 1) log out and in again (the desktop then uses the clean touchpad's settings, and shows the tray icon)")
	fmt.Println("      2) teach it your touchpad, about 5 minutes:   sudo tpfilter calibrate")
	return nil
}

func uninstallCommand(args []string) error {
	if err := needRoot("uninstall"); err != nil {
		return err
	}
	systemctl("disable", "--now", "tpfilter")
	for _, p := range append([]string{servicePath, xorgPath, trayPath, binPath}, oldFiles...) {
		os.RemoveAll(p)
	}
	systemctl("daemon-reload")
	fmt.Println("Removed. The real touchpad works again as before.")
	fmt.Println("Your calibration and recordings are still in /etc/tpfilter and /var/lib/tpfilter (delete them if you like).")
	return nil
}
