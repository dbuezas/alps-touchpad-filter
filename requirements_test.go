package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// testCal: the built-in numbers.
var testCal = func() Cal {
	cal, err := DefaultCal()
	if err != nil {
		panic(err)
	}
	return cal
}()

// limits: the requirements are not met in full on every recording. These are the misses of today, so the test
// fails when one gets worse. REQUIREMENTS.md says why each one is there.
var limits = map[string]struct{ lateTwo, lostTaps, glitches int }{
	"diag": {1, 0, 0}, "side": {2, 0, 0}, "stack": {2, 0, 0}, "ghosts_two": {1, 0, 0}, "hscroll": {2, 0, 0}, "one": {0, 0, 2},
	"taps_diag": {0, 1, 0}, "taps_side_two": {0, 2, 0},
}

func TestRequirements(t *testing.T) { checkRequirements(t, testCal) }

func checkRequirements(t *testing.T, cal Cal) {
	files, _ := filepath.Glob("recordings/*.pk")
	if len(files) == 0 {
		t.Fatal("no recordings")
	}
	t.Logf("%-14s %-22s touches  with-two  late-two  taps(1f/2f)  two-time", "recording", "truth")
	for _, path := range files {
		rec, err := ReadRecording(path)
		if err != nil {
			t.Fatal(err)
		}
		o := play(rec, cal)
		tr := rec.Truth
		share := 0.0
		if o.touchTime > 0 {
			share = 100 * o.twoTime / o.touchTime
		}
		t.Logf("%-14s fingers=%d taps=%-2d tch=%-2d   %3d      %3d       %3d      %2d / %-2d     %5.1f %%", rec.Name, tr["fingers"], tr["taps"], tr["touches"], o.touches, o.twoTouches, o.lateTwo, o.taps[1], o.taps[2], share)
		slices.Sort(o.travel)
		med, top := 0.0, 0.0
		if k := len(o.travel); k > 0 {
			med, top = o.travel[k/2], o.travel[k-1]
		}
		t.Logf("%-14s   roughness pad %5.2f -> out %5.2f units   lag %4.1f ms   glitches pad %3d -> out %3d   still pad %4.2f -> out %4.2f   travel per touch: median %4.0f, most %4.0f", "", o.rawRough, o.rough, 1000*o.lag, o.rawGlitches, o.glitches, o.rawTremble, o.tremble, med, top)
		lim := limits[rec.Name]
		if n, ok := tr["touches"]; ok && o.touches != n {
			t.Errorf("R1 %s: %d touches, the truth is %d", rec.Name, o.touches, n)
		}
		if o.lateTwo > lim.lateTwo {
			t.Errorf("R2 %s: %d touches started with one finger and went to two (limit %d)", rec.Name, o.lateTwo, lim.lateTwo)
		}
		if tr["fingers"] == 1 && o.twoTouches > 0 {
			t.Errorf("R3 %s: %d touches with two fingers, with one finger on the pad", rec.Name, o.twoTouches)
		}
		if n := tr["taps"]; n > 0 { // R4: each tap is one touch with the right count
			if o.touches != n || tr["fingers"] == 2 && o.twoTouches < n-lim.lostTaps {
				t.Errorf("R4 %s: %d touches, %d of them with two fingers; the truth is %d taps with %d fingers (limit: %d lost)", rec.Name, o.touches, o.twoTouches, n, tr["fingers"], lim.lostTaps)
			}
		} else if _, known := tr["touches"]; known && o.taps != [3]int{} { // R9: a scroll has no piece that is a tap
			t.Errorf("R9 %s: %d and %d touches short enough for a tap with one and two fingers", rec.Name, o.taps[1], o.taps[2])
		}
		if o.glitches > lim.glitches || o.glitches > o.rawGlitches && o.rawGlitches > 0 {
			t.Errorf("R6 %s: %d glitches (limit %d; the pad itself has %d)", rec.Name, o.glitches, lim.glitches, o.rawGlitches)
		}
		if lagLimit := map[int]float64{1: LagLimit1, 2: LagLimit2}[tr["fingers"]]; o.lag > lagLimit {
			t.Errorf("R10 %s: the output is %.0f ms behind (limit %.0f)", rec.Name, 1000*o.lag, 1000*lagLimit)
		}
	}
}

// TestSweep shows what the numbers of the two-finger position filter do: NOISE2=10 ACCEL2=5000 go test -run TestSweep -v
func TestSweep(t *testing.T) {
	if os.Getenv("SWEEP") == "" {
		t.Skip("set SWEEP=1")
	}
	for _, rest := range []float64{300, 600, 1000, 2000} {
		for _, gain := range []float64{3, 5, 8, 12} {
			cal := testCal
			cal.Motion.Noise2, cal.Motion.Rest2, cal.Motion.Gain2 = 10, rest, gain
			line := fmt.Sprintf("rest2 %5.0f gain2 %3.0f |", rest, gain)
			for _, n := range []string{"tremble45", "diag", "side", "stack", "hscroll", "ghosts_two"} {
				rec, _ := ReadRecording("recordings/" + n + ".pk")
				o := play(rec, cal)
				line += fmt.Sprintf(" %s still %4.2f lag %2.0f gl %2d |", n, o.tremble, 1000*o.lag, o.glitches)
			}
			t.Log(line)
		}
	}
}
