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
