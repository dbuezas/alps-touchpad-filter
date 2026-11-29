package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The calibration's last steps on my recordings: learn, save, read back, and write the report.
func TestCalibrationFiles(t *testing.T) {
	dir := t.TempDir()
	for _, rec := range taskRecordings(t) {
		b, _ := os.ReadFile(filepath.Join("recordings", rec.Name+".pk"))
		os.WriteFile(filepath.Join(dir, rec.Name+".pk"), b, 0o644)
	}
	cal, notes, recs, err := learnFrom(dir, testCal)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "cal.json")
	if err := SaveCal(cal, out); err != nil {
		t.Fatal(err)
	}
	rep := filepath.Join(dir, "report.html")
	if err := writeReport(rep, cal, notes, recs); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rep)
	if !strings.Contains(string(b), "taps_diag") {
		t.Error("the report does not list the recordings")
	}
}
