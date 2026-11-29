package main

import (
	"path/filepath"
	"testing"
)

// twoSink measures how long the virtual pad shows two fingers.
type twoSink struct {
	clock           *float64
	two, touch      bool
	since, twoTime  float64
	tsince, touchT  float64
	episodes, withT int // touches of the virtual pad, and how many of them had two fingers at some time
	hadTwo          bool
}

func (s *twoSink) Write(typ, code uint16, v int32) {
	if typ != EV_KEY {
		return
	}
	switch code {
	case BTN_TOOL_DOUBLETAP:
		if v != 0 && !s.two {
			s.since, s.hadTwo = *s.clock, true
		} else if v == 0 && s.two {
			s.twoTime += *s.clock - s.since
		}
		s.two = v != 0
	case BTN_TOUCH:
		if v != 0 && !s.touch {
			s.tsince, s.hadTwo = *s.clock, s.two
		} else if v == 0 && s.touch {
			s.touchT += *s.clock - s.tsince
			s.episodes++
			if s.hadTwo {
				s.withT++
			}
		}
		s.touch = v != 0
	}
}
func (s *twoSink) Syn() {}

func runTwo(t *testing.T, evs []recEvent, cal *Calibration) (*twoSink, *Filter) {
	clock := 0.0
	s := &twoSink{clock: &clock}
	f := replayEvents(evs, cal, s, &clock)
	if s.touch { // the recording ends with the fingers still down
		s.Write(EV_KEY, BTN_TOOL_DOUBLETAP, 0)
		s.Write(EV_KEY, BTN_TOUCH, 0)
	}
	return s, f
}

// The recordings in testdata/raw come from the pad's raw bytes (rawemu.go), so they have the picture. Each one
// runs twice: as it is, and with the picture events taken out (what the filter gets without the raw reader).
func TestPicture(t *testing.T) {
	cal, _, err := loadCalibration("calibration.default.json")
	if err != nil {
		t.Fatal(err)
	}
	type lim struct {
		two     bool
		minTime float64 // share of the touch time shown as two fingers, with the picture
		minEp   int     // touches with two fingers, with the picture
		maxEp   int     // touches in all, with the picture: more means that a touch broke up (0 = no limit)
	}
	limits := map[string]lim{
		"one": {false, 0, 0, 0}, "side": {true, 0.90, 5, 5}, "diag": {true, 0.90, 2, 2}, "stack": {true, 0.90, 8, 9}, "taps_diag": {true, 0.85, 16, 0},
	}
	files, _ := filepath.Glob("testdata/raw/*.csv")
	if len(files) == 0 {
		t.Fatal("no recordings in testdata/raw")
	}
	for _, path := range files {
		name := filepath.Base(path)
		name = name[:len(name)-4]
		evs, err := readCapture(path)
		if err != nil {
			t.Fatal(err)
		}
		var plain []recEvent
		for _, e := range evs {
			if e.ev.Type != EV_PICTURE {
				plain = append(plain, e)
			}
		}
		a, fa := runTwo(t, plain, cal)
		b, fb := runTwo(t, evs, cal)
		share := func(s *twoSink) float64 {
			if s.touchT == 0 {
				return 0
			}
			return s.twoTime / s.touchT
		}
		t.Logf("%-10s kernel count: two %5.1f %% of %5.1f s, touches with two %2d of %2d, starts %2d | picture: two %5.1f %% of %5.1f s, touches with two %2d of %2d, starts %2d",
			name, 100*share(a), a.touchT, a.withT, a.episodes, fa.Stats["twos"], 100*share(b), b.touchT, b.withT, b.episodes, fb.Stats["twos"])
		if fb.Stats["pictures"] == 0 {
			t.Errorf("%s: the filter saw no pictures", name)
		}
		l, ok := limits[name]
		if !ok {
			continue
		}
		if !l.two && b.twoTime != 0 {
			t.Errorf("%s: %.2f s as two fingers with one finger", name, b.twoTime)
		}
		if l.maxEp > 0 && b.episodes > l.maxEp { // the diagonal recording has two touches: the pressure falls in between must not cut them
			t.Errorf("%s: %d touches with the picture (limit %d): a touch broke up", name, b.episodes, l.maxEp)
		}
		if l.two && (share(b) < l.minTime || b.withT < l.minEp) {
			t.Errorf("%s: with the picture, two fingers %.0f %% of the time (limit %.0f) in %d touches (limit %d)", name, 100*share(b), 100*l.minTime, b.withT, l.minEp)
		}
	}
}
