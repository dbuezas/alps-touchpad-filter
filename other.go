//go:build !linux

package main

import "errors"

// The filter itself works on Linux only. Here the tests work, "show", and "calibrate --demo".
var errLinux = errors.New("this command works on Linux only")

func runCommand(withLab bool) error          { return errLinux }
func switchCommand(args []string) error      { return errLinux }
func installCommand(args []string) error     { return errLinux }
func uninstallCommand(args []string) error   { return errLinux }
func trayCommand(args []string) error        { return errLinux }
func openPad(name string) (padSource, error) { return nil, errLinux }
