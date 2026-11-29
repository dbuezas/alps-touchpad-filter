package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func taskRecordings(t *testing.T) []*Recording {
	files, _ := filepath.Glob("recordings/*.pk")
	var recs []*Recording
	for _, f := range files {
		rec, err := ReadRecording(f)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Truth["test"] == 0 { // test=1: a moment that went wrong, kept to test the filter; not a calibration task
			recs = append(recs, rec)
		}
	}
	return recs
}

// cal.default.json must be what the calibration learns from recordings/ (UPDATE_CAL=1 writes it again). Only
// touch_down is not learned: there is no recording of a finger near the pad yet.
func TestDefaultCal(t *testing.T) {
	cal, notes, err := Learn(testCal, taskRecordings(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		t.Log("note: " + n)
	}
	b, _ := json.MarshalIndent(cal, "", " ")
	b = append(b, '\n')
	if os.Getenv("UPDATE_CAL") != "" {
		if err := os.WriteFile("cal.default.json", b, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if cal != testCal {
		t.Errorf("cal.default.json is not what the calibration learns from recordings/ now:\n%s", b)
	}
}

// R11: recordings that are not what was asked must be refused, never learned from.
func TestLearnRefuses(t *testing.T) {
	recs := taskRecordings(t)
	find := func(name string) *Recording {
		for _, r := range recs {
			if r.Name == name {
				c := *r
				c.Truth = map[string]int{}
				for k, v := range r.Truth {
					c.Truth[k] = v
				}
				return &c
			}
		}
		t.Fatal("no recording " + name)
		return nil
	}
	replace := func(with *Recording, as string) []*Recording {
		out := []*Recording{}
		for _, r := range recs {
			if r.Name != as {
				out = append(out, r)
			}
		}
		with.Truth = find(as).Truth
		return append(out, with)
	}
	cases := map[string][]*Recording{
		"two fingers where one was asked": replace(find("diag"), "one"),
		"one finger where two were asked": replace(find("one"), "side"),
		"a scroll where taps were asked":  replace(find("side"), "taps_diag"),
		"taps where a scroll was asked":   replace(find("taps_side_one"), "one"),
		"nothing recorded":                nil,
	}
	for name, bad := range cases {
		cal, _, err := Learn(testCal, bad)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if cal != testCal {
			t.Errorf("%s: refused, but the numbers changed", name)
		} else {
			t.Logf("%s: refused: %v", name, err)
		}
	}
}
