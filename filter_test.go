package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The regression test: run the filter on every recording in captures/ and compare what comes out with the
// known output (testdata/golden.sha256). After a change that is meant to change the output, look at the
// difference with "tpfilter replay", then update the file:  UPDATE_GOLDEN=1 go test
func TestReplayMatchesGolden(t *testing.T) {
	cal, _, err := loadCalibration("calibration.default.json")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("captures/*.csv")
	if len(files) == 0 {
		t.Fatal("no recordings in captures/")
	}
	got := map[string]string{}
	var lines []string
	for _, p := range files {
		h := sha256.New()
		if _, _, err := replay(p, cal, h); err != nil {
			t.Fatal(err)
		}
		got[filepath.Base(p)] = fmt.Sprintf("%x", h.Sum(nil))
		lines = append(lines, got[filepath.Base(p)]+"  "+filepath.Base(p))
	}
	const golden = "testdata/golden.sha256"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(golden, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	fh, err := os.Open(golden)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	seen := 0
	for sc := bufio.NewScanner(fh); sc.Scan(); {
		p := strings.Fields(sc.Text())
		if len(p) != 2 {
			continue
		}
		seen++
		if got[p[1]] != p[0] {
			t.Errorf("%s: the filter's output changed", p[1])
		}
	}
	if seen != len(files) {
		t.Errorf("%d recordings, but %d entries in %s", len(files), seen, golden)
	}
}

// What must never happen, whatever the numbers are: one finger must not start a two-finger gesture, and a
// near finger must not touch.
func TestBehaviour(t *testing.T) {
	cal, _, err := loadCalibration("calibration.default.json")
	if err != nil {
		t.Fatal(err)
	}
	count := func(name string) (twos, glides int) {
		c := &countSink{}
		f, err := replayTo("captures/"+name+".csv", cal, c)
		if err != nil {
			t.Fatal(err)
		}
		return c.twos, f.Totals["glides"]
	}
	// The ".1" recordings are from a session with many ghost fingers (about 3 per second). There the filter
	// still starts a few false two-finger gestures: a known weakness. The numbers are the state of today; they
	// must not get worse, and should go to 0.
	limit := map[string]int{"one_normal": 0, "one_light": 0, "one_strokes": 0, "taps": 0, "near": 0,
		"one_normal.1": 3, "one_strokes.1": 2, "taps.1": 1}
	for nm, max := range limit {
		if twos, _ := count(nm); twos > max {
			t.Errorf("%s: %d two-finger starts with one finger (limit %d)", nm, twos, max)
		}
	}
	if twos, glides := count("two_fast"); twos < 17 || glides < 15 {
		t.Errorf("two_fast: %d two-finger starts, %d glides (want at least 17 and 15)", twos, glides)
	}
	if _, glides := count("two_still"); glides != 0 {
		t.Errorf("two_still: %d glides after holding still", glides)
	}
}

type countSink struct{ twos int }

func (c *countSink) Write(typ, code uint16, value int32) {
	if typ == EV_KEY && code == BTN_TOOL_DOUBLETAP && value == 1 {
		c.twos++
	}
}
func (c *countSink) Syn() {}

// A two-finger tap (fingers still) must stay a tap for the desktop: the virtual touch is shorter than its
// 180 ms tap limit. A short fast two-finger swipe must not: its virtual touch lasts longer (see TAP_GUARD).
func TestTwoFingerTapAndShortSwipe(t *testing.T) {
	cal, _, err := loadCalibration("calibration.default.json")
	if err != nil {
		t.Fatal(err)
	}
	// touch length of the first virtual touch that had two fingers, for a synthetic gesture of `frames`
	// reports 10 ms apart that moves `step` units down per report
	run := func(frames int, step int) float64 {
		var b strings.Builder
		b.WriteString("# synthetic\n")
		ts := 1000.0
		for i := 0; i < frames; i++ {
			n := 2
			if i < 2 {
				n = 1 // the second finger lands a moment later, as on the real pad
			}
			fmt.Fprintf(&b, "%.6f,3,0,900\n%.6f,3,1,%d\n%.6f,3,24,126\n%.6f,1,330,1\n", ts, ts, 500+step*i, ts, ts)
			fmt.Fprintf(&b, "%.6f,1,325,%d\n%.6f,1,333,%d\n", ts, map[bool]int{true: 1}[n == 1], ts, map[bool]int{true: 1}[n == 2])
			if n == 2 {
				fmt.Fprintf(&b, "%.6f,3,47,1\n%.6f,3,53,1200\n%.6f,3,54,%d\n", ts, ts, ts, 520+step*i)
			}
			fmt.Fprintf(&b, "%.6f,0,0,0\n", ts)
			ts += 0.010
		}
		fmt.Fprintf(&b, "%.6f,3,24,0\n%.6f,1,330,0\n%.6f,1,325,0\n%.6f,1,333,0\n%.6f,0,0,0\n", ts, ts, ts, ts, ts)
		ts += 1
		fmt.Fprintf(&b, "%.6f,0,0,0\n", ts) // a last report much later, so the replay runs past the lift
		p := filepath.Join(t.TempDir(), "g.csv")
		os.WriteFile(p, []byte(b.String()), 0o644)
		var out bytes.Buffer
		if _, _, err := replay(p, cal, &out); err != nil {
			t.Fatal(err)
		}
		var t0 float64
		had2 := false
		for _, l := range strings.Split(out.String(), "\n") {
			var tm float64
			var ty, co, v int
			if n, _ := fmt.Sscanf(l, "%f %d %d %d", &tm, &ty, &co, &v); n != 4 {
				continue
			}
			switch {
			case ty == EV_KEY && co == BTN_TOUCH && v == 1:
				t0, had2 = tm, false
			case ty == EV_KEY && co == BTN_TOOL_DOUBLETAP && v == 1:
				had2 = true
			case ty == EV_KEY && co == BTN_TOUCH && v == 0 && had2:
				return tm - t0
			}
		}
		t.Fatalf("no two-finger touch in the output (%d frames, step %d)", frames, step)
		return 0
	}
	if d := run(10, 0); d >= 0.18 {
		t.Errorf("a still two-finger tap of 100 ms became a virtual touch of %.0f ms: no right click", 1000*d)
	}
	// 6 units per report: it moves 1.5 mm + in 120 ms, but too slowly to start the momentum (which would keep
	// the virtual fingers down anyway)
	if d := run(12, 6); d < 0.18 {
		t.Errorf("a short two-finger swipe of 120 ms became a virtual touch of only %.0f ms: right click", 1000*d)
	}
}
