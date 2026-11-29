package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func bitString(bits, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(".#"[bits>>i&1])
	}
	return b.String()
}

// TestInspect prints a piece of a recording report by report, with what the estimator makes of it:
//
//	REC=tremble45 FROM=2.0 TO=3.5 go test -run TestInspect -v
func TestInspect(t *testing.T) {
	name := os.Getenv("REC")
	if name == "" {
		t.Skip("set REC to the name of a recording")
	}
	from, _ := strconv.ParseFloat(os.Getenv("FROM"), 64)
	to, err := strconv.ParseFloat(os.Getenv("TO"), 64)
	if err != nil {
		to = 1e9
	}
	rec, err := ReadRecording("recordings/" + name + ".pk")
	if err != nil {
		t.Fatal(err)
	}
	e := NewEstimator(testCal)
	var px, py float64
	for _, r := range rec.Reports() {
		e.Step(r)
		s := e.At(r.T)
		if r.T >= from && r.T <= to {
			pic := strings.Repeat(" ", Cols+Rows+3)
			if r.Pic {
				pic = bitString(r.ColBits, Cols) + " | " + bitString(r.RowBits, Rows)
			}
			out := "-"
			if s.Touch {
				look := e.Look()
				out = fmt.Sprintf("%d fingers %6.0f %6.0f  step %5.0f %5.0f  from pad %5.0f %5.0f  x %-8s y %-8s ev %d sum %.2f", s.Fingers, s.X, s.Y, s.X-px, s.Y-py, s.X-float64(r.X), s.Y-float64(r.Y), look.Did[0], look.Did[1], look.Evidence, look.Sum)
			}
			t.Logf("%7.3f  x %4d y %4d z %3d  %s  ->  %s", r.T, r.X, r.Y, r.Z, pic, out)
		}
		px, py = s.X, s.Y
	}
}
