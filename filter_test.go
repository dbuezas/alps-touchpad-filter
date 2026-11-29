package main

import (
	"bufio"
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
	// 17 fast swipes. Swipes that start while the page still glides go on in the same virtual touch (see the
	// glide in filter.go), so the number of two-finger starts is not a measure here; the glides are.
	if twos, glides := count("two_fast"); twos < 1 || glides < 15 {
		t.Errorf("two_fast: %d two-finger starts, %d glides (want at least 1 and 15)", twos, glides)
	}
	// fast short scrolls one after the other: a new touch during the glide must not lift the virtual fingers
	// and touch again a few ms later (libinput takes that for a tap: a right or left click)
	{
		clock := 0.0
		c := &retouchSink{t: &clock}
		if _, err := replayClock("captures/live_fast_scrolls.csv", cal, c, &clock); err != nil {
			t.Fatal(err)
		}
		if c.quick != 0 {
			t.Errorf("live_fast_scrolls: %d new virtual touches less than 50 ms after the last one ended", c.quick)
		}
	}
	// scrolling with the fingers at 45 degrees: while they lift, the pressure flickers for one or two reports.
	// That must not start tiny touches (the desktop takes each one for a tap: a click)
	{
		clock := 0.0
		c := &shortSink{t: &clock}
		if _, err := replayClock("captures/live_diagonal_lifts.csv", cal, c, &clock); err != nil {
			t.Fatal(err)
		}
		if c.short != 0 {
			t.Errorf("live_diagonal_lifts: %d virtual touches shorter than 150 ms", c.short)
		}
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

// retouchSink counts virtual touches that start less than 50 ms after the previous one ended.
type retouchSink struct {
	ended      float64
	quick, ups int
	t          *float64
}

func (c *retouchSink) Write(typ, code uint16, value int32) {
	if typ == EV_KEY && code == BTN_TOUCH {
		now := *c.t
		if value == 1 && c.ups > 0 && now-c.ended < 0.05 {
			c.quick++
		}
		if value == 0 {
			c.ended = now
			c.ups++
		}
	}
}
func (c *retouchSink) Syn() {}

// shortSink counts virtual touches shorter than 150 ms.
type shortSink struct {
	began float64
	short int
	t     *float64
}

func (c *shortSink) Write(typ, code uint16, value int32) {
	if typ == EV_KEY && code == BTN_TOUCH {
		if value == 1 {
			c.began = *c.t
		} else if *c.t-c.began < 0.15 {
			c.short++
		}
	}
}
func (c *shortSink) Syn() {}
