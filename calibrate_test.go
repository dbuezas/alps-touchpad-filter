package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The learning step must keep finding the known numbers. The golden file first came from the Python trainer
// this was ported from (analysis/train.py, in the git history). Its "hmm" part is from this trainer since the
// finger-count model also learns from the diagonal and stacked two-finger recordings.
// Whole numbers must be equal; the others may differ by 1e-9 (the logarithm's last digit).
func TestTrainMatchesGolden(t *testing.T) {
	cal, err := trainCalibration("captures")
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := json.Marshal(cal)
	gold, err := os.ReadFile("testdata/calibration.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var a, b map[string]interface{}
	if err := json.Unmarshal(mine, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(gold, &b); err != nil {
		t.Fatal(err)
	}
	delete(a, "made")
	delete(b, "made")
	worst := 0.0
	var cmp func(path string, x, y interface{})
	cmp = func(path string, x, y interface{}) {
		switch yv := y.(type) {
		case map[string]interface{}:
			xv, ok := x.(map[string]interface{})
			if !ok || len(xv) != len(yv) {
				t.Errorf("%s: got %v, want %v", path, x, y)
				return
			}
			for k := range yv {
				cmp(path+"."+k, xv[k], yv[k])
			}
		case []interface{}:
			xv, ok := x.([]interface{})
			if !ok || len(xv) != len(yv) {
				t.Errorf("%s: got %v, want %v", path, x, y)
				return
			}
			for i := range yv {
				cmp(path+"[]", xv[i], yv[i])
			}
		case float64:
			xv, ok := x.(float64)
			d := math.Abs(xv - yv)
			if !ok || d > 1e-9 || yv == math.Trunc(yv) && xv != yv {
				t.Errorf("%s: got %v, want %v", path, x, y)
			}
			worst = math.Max(worst, d)
		default:
			if x != y {
				t.Errorf("%s: got %v, want %v", path, x, y)
			}
		}
	}
	cmp("", a, b)
	t.Logf("largest difference to the known numbers: %g", worst)
	// the file the calibration writes must be one the filter can read
	tmp := t.TempDir() + "/cal.json"
	if err := writeCalibration(cal, tmp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadCalibration(tmp); err != nil {
		t.Fatal(err)
	}
}

// The report must have all its parts, and say that the calibration is in use only when it is.
func TestReport(t *testing.T) {
	cal, _, err := loadCalibration("testdata/calibration.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	const box = "The calibration is finished."
	for _, active := range []bool{false, true} {
		out := filepath.Join(t.TempDir(), "sub", "report.html")
		if err := writeReport("captures", cal, active, out); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(out)
		page := string(b)
		for _, want := range []string{"<h2>1. Pressure in each area", "Room between &#x27;near&#x27; and &#x27;light touch&#x27;", "<h2>2. How often", "<h2>3. What the finger-count model learned",
			"<h2>4. Ghost fingers", "<h2>5. The model at work", "Made 2026-", "(x 0-2000, y 0-1400)"} {
			if !strings.Contains(page, want) {
				t.Errorf("the report has no %q", want)
			}
		}
		if strings.Contains(page, "%!") || strings.Contains(page, "NaN") {
			t.Error("the report has a badly written number")
		}
		if strings.Contains(page, box) != active {
			t.Errorf("active=%v, but the box that says so: %v", active, !active)
		}
		if n := strings.Count(page, "<svg"); n != 12 {
			t.Errorf("%d drawings in the report, want 12", n)
		}
	}
}

// The recording, without a pad and without a browser: this test plays the page (it reads the state and
// sends the keys over HTTP), and a fake pad plays the finger.
func TestRecordingFlow(t *testing.T) {
	ui, err := newCalUI()
	if err != nil {
		t.Fatal(err)
	}
	defer ui.srv.Close()
	pad := newFakePad()
	defer pad.Close()
	dir := t.TempDir()
	rec := newRecorder(ui, pad, dir, "1")
	rec.minTask, rec.stopPause, rec.donePause = 150*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
	steps, err := pickTasks("one_normal,taps")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- rec.run(steps) }()

	state := func() (st uiState) {
		resp, err := http.Get(ui.URL + "state")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	waitFor := func(what string, cond func(uiState) bool) uiState {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if st := state(); cond(st) {
				return st
			}
		}
		t.Fatalf("the screen never showed: %s (it shows %+v)", what, state())
		return uiState{}
	}
	key := func(k string) int {
		resp, err := http.Post(ui.URL+"key", "text/plain", strings.NewReader(k))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	instruction := func(n string) func(uiState) bool {
		return func(st uiState) bool { return st.Progress == "Task "+n+" of 2" && st.Colour == "" && st.Cover == nil }
	}
	recording := func(st uiState) bool { return strings.HasSuffix(st.Small, "R = start this task again.") }

	// the page itself, and the doors that must stay shut
	if resp, err := http.Get(ui.URL); err != nil || resp.StatusCode != 200 {
		t.Fatalf("the page: %v %v", resp, err)
	} else {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(b), "cursor: none") {
			t.Error("this is not the calibration page")
		}
	}
	if resp, _ := http.Get(ui.URL[:strings.LastIndex(strings.TrimSuffix(ui.URL, "/"), "/")] + "/0123456789abcdef/state"); resp == nil || resp.StatusCode != 404 {
		t.Error("the state can be read without the secret part of the address")
	}
	if key("format-disk") != http.StatusBadRequest {
		t.Error("an unknown key was accepted")
	}

	waitFor("the first screen", func(st uiState) bool { return strings.HasPrefix(st.Big, "Touchpad calibration: 2 short tasks") })
	key("go")
	waitFor("task 1", instruction("1"))
	key("go")
	st := waitFor("recording task 1, with the map", func(st uiState) bool { return recording(st) && st.Colour == "green" && st.Cover != nil })
	if len(st.Cover.Cells) != mapGX*mapGY || !strings.HasPrefix(st.Big, "RECORDING:") {
		t.Errorf("recording screen: %+v", st)
	}
	waitFor("a visited cell and the finger on the map", func(st uiState) bool {
		return st.Cover != nil && strings.ContainsAny(st.Cover.Cells, "12") && st.Cover.FX >= 0 && st.Cover.FX <= 1 && st.Cover.FY >= 0 && st.Cover.FY <= 1
	})
	key("redo") // start task 1 again: nothing is kept
	waitFor("task 1 again", instruction("1"))
	if _, err := os.Stat(filepath.Join(dir, "one_normal.csv")); err == nil {
		t.Error("a task that was started again left a recording")
	}
	key("go")
	waitFor("recording task 1", recording)
	time.Sleep(rec.minTask + 50*time.Millisecond)
	key("go")
	waitFor("STOP", func(st uiState) bool { return st.Colour == "red" && st.Big == "STOP" })
	waitFor("task 2", instruction("2"))
	key("redo") // back to task 1
	waitFor("task 1 once more", instruction("1"))
	key("go")
	waitFor("recording task 1", recording)
	time.Sleep(rec.minTask + 50*time.Millisecond)
	key("go")
	waitFor("task 2", instruction("2"))
	key("go")
	waitFor("the guide of task 2", func(st uiState) bool { return recording(st) && st.Big == "TAP" })
	waitFor("the pause in the guide", func(st uiState) bool { return recording(st) && st.Big == "" && st.Colour == "" })
	time.Sleep(rec.minTask)
	key("go")
	waitFor("the last screen", func(st uiState) bool { return st.Big == "Done. Thank you!" })
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// the recordings: a first line with the range, events, the guide's steps; and they can be read back
	for name, phases := range map[string]bool{"one_normal": false, "taps": true} {
		b, err := os.ReadFile(filepath.Join(dir, name+".csv"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), "# step="+name+" ac=1 secs=") || !strings.Contains(string(b), " range=0,2000,0,1400\n") {
			t.Errorf("%s: first line: %q", name, strings.SplitN(string(b), "\n", 2)[0])
		}
		if strings.Contains(string(b), "\n#phase ") != phases {
			t.Errorf("%s: guide steps in the recording: %v, want %v", name, !phases, phases)
		}
		fr, err := loadFrames(filepath.Join(dir, name+".csv"))
		if err != nil || len(fr) < 5 {
			t.Errorf("%s: %d frames, %v", name, len(fr), err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) > 0 {
		t.Errorf("unfinished recordings were left: %v", left)
	}
	if rng := padRange(dir); len(rng) != 4 || rng[1] != 2000 || rng[3] != 1400 {
		t.Errorf("range read back from the recordings: %v", rng)
	}

	// Esc ends every wait
	go func() { done <- rec.run(steps) }()
	waitFor("the first screen", func(st uiState) bool { return strings.HasPrefix(st.Big, "Touchpad calibration:") })
	key("quit")
	if err := <-done; err != errStopped {
		t.Errorf("after Esc: %v, want %v", err, errStopped)
	}
}
