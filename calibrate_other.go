//go:build !linux

package main

import "errors"

func openPad(name string) (padSource, error) {
	return nil, errors.New("recording the touchpad works on Linux only (here: --train-only and --demo)")
}
