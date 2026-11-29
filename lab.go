// The lab page (lab.html) shows what the pad sends and what the filter makes of it. Live, the filter serves it
// (lab_linux.go). "tpfilter show FILE.pk" makes the same page for a recording, to go through it report by
// report on any computer.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os"
)

//go:embed lab.html
var labHTML []byte

// labShot is one report with what the filter made of it.
type labShot struct {
	Report
	Look
	Out State `json:"out"`
}

// labPage gives the page: live when shots is nil, else with these shots inside.
func labPage(shots []labShot) []byte {
	if shots == nil {
		return labHTML
	}
	b, _ := json.Marshal(shots)
	return bytes.Replace(labHTML, []byte("const SHOTS=null;"), append(append([]byte("const SHOTS="), b...), ';'), 1)
}

// showCommand writes the lab page for a recording to standard output: the filter with the built-in numbers
// (or the pad's own calibration, when there is one), run on every report.
func showCommand(path string) error {
	rec, err := ReadRecording(path)
	if err != nil {
		return err
	}
	cal, err := DefaultCal()
	if err != nil {
		return err
	}
	e := NewEstimator(cal)
	shots := []labShot{}
	for _, r := range rec.Reports() {
		e.Step(r)
		shots = append(shots, labShot{r, e.Look(), e.At(r.T)})
	}
	_, err = os.Stdout.Write(labPage(shots))
	return err
}
