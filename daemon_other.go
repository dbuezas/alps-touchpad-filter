//go:build !linux

package main

import "errors"

func runDaemon(name string) error {
	return errors.New("the filter itself runs on Linux only (replay works here)")
}
func installCommand(args []string) error {
	return errors.New("this command works on Linux only")
}
func uninstallCommand(args []string) error {
	return errors.New("this command works on Linux only")
}
func selftestCommand(args []string) error {
	return errors.New("this command works on Linux only")
}
func libinputCheckCommand(args []string) error {
	return errors.New("this command works on Linux only")
}
func trayCommand(args []string) error {
	return errors.New("this command works on Linux only")
}
func modeCommand(args []string) error { return errors.New("this command works on Linux only") }
func runRaw(withLab bool) error       { return errors.New("this command works on Linux only") }
