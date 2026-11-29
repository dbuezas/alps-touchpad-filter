package main

import (
	"path/filepath"
	"testing"
)

// testCal: the numbers of my pad until the calibration makes them.
var testCal = Cal{TouchDown: 30, OneX: 3, OneY: 4, MaxX: 4, MaxY: 5, Strong: 2, Weak: 6, Hold: 0.45, Wait: 0.045}

// outcome is what the virtual pad did during one recording.
type outcome struct {
	touches     int     // touches shown
	twoTouches  int     // touches that had two fingers at some time
	lateTwo     int     // R2: touches that started with one finger and went to two
	taps        [3]int  // touches short enough to be a tap for the desktop, by finger count
	touchTime   float64 // seconds
	twoTime     float64
	firstReport float64
}

// TapTime: libinput takes a touch shorter than this (and still) for a tap.
const TapTime = 0.18

func play(rec *Recording, cal Cal) outcome {
	var o outcome
	e := NewEstimator(cal)
	reports := rec.Reports()
	var prev State
	var since float64
	startFingers, maxFingers := 0, 0
	end := reports[len(reports)-1].T + 2*cal.Wait + 0.05
	i := 0
	for now := 0.0; now <= end+0.5; now += 0.01 { // the daemon's clock: 100 times per second
		for i < len(reports) && reports[i].T <= now {
			e.Step(reports[i])
			i++
		}
		s := e.At(now)
		if s.Touch && !prev.Touch {
			o.touches++
			since, startFingers, maxFingers = now, s.Fingers, s.Fingers
		}
		if s.Touch {
			o.touchTime += 0.01
			if s.Fingers == 2 {
				o.twoTime += 0.01
			}
			if s.Fingers > maxFingers {
				maxFingers = s.Fingers
			}
		}
		if !s.Touch && prev.Touch {
			if maxFingers == 2 {
				o.twoTouches++
				if startFingers == 1 {
					o.lateTwo++
				}
			}
			if now-since < TapTime {
				o.taps[maxFingers]++
			}
		}
		prev = s
	}
	return o
}

func TestRequirements(t *testing.T) {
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
		o := play(rec, testCal)
		tr := rec.Truth
		share := 0.0
		if o.touchTime > 0 {
			share = 100 * o.twoTime / o.touchTime
		}
		t.Logf("%-14s fingers=%d taps=%-2d tch=%-2d   %3d      %3d       %3d      %2d / %-2d     %5.1f %%", rec.Name, tr["fingers"], tr["taps"], tr["touches"], o.touches, o.twoTouches, o.lateTwo, o.taps[1], o.taps[2], share)
		if n, ok := tr["touches"]; ok && o.touches != n {
			t.Errorf("R1 %s: %d touches, the truth is %d", rec.Name, o.touches, n)
		}
		if o.lateTwo > 0 {
			t.Errorf("R2 %s: %d touches started with one finger and went to two", rec.Name, o.lateTwo)
		}
		if tr["fingers"] == 1 && o.twoTouches > 0 {
			t.Errorf("R3 %s: %d touches with two fingers, with one finger on the pad", rec.Name, o.twoTouches)
		}
		if n := tr["taps"]; n > 0 { // R4: each tap is one touch with the right count
			if o.touches != n || tr["fingers"] == 2 && o.twoTouches != n {
				t.Errorf("R4 %s: %d touches, %d of them with two fingers; the truth is %d taps with %d fingers", rec.Name, o.touches, o.twoTouches, n, tr["fingers"])
			}
		} else if _, known := tr["touches"]; known && o.taps != [3]int{} { // R9: a scroll has no piece that is a tap
			t.Errorf("R9 %s: %d and %d touches short enough for a tap with one and two fingers", rec.Name, o.taps[1], o.taps[2])
		}
	}
}
