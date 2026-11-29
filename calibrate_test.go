package main

import "testing"

// The guided calibration counts touches as the learning step does: the taps it counts on the screen are the
// taps the learning step finds in the recording.
func TestTouchCounter(t *testing.T) {
	for _, f := range []string{"recordings/taps_side_one.pk", "recordings/taps_diag.pk", "raw-captures/cal-2026-11-29/two_taps_diag.pk"} {
		rec, err := ReadRecording(f)
		if err != nil {
			t.Skip(err) // raw-captures is not in the repository
		}
		var tc touchCounter
		for _, p := range rec.Packets {
			tc.add(p)
		}
		tc.end()
		eps := 0
		for _, e := range episodes(rec.Reports()) {
			peak := 0
			for _, r := range e {
				peak = max(peak, r.Z)
			}
			if peak >= 60 {
				eps++
			}
		}
		if tc.touches != eps {
			t.Errorf("%s: the screen counts %d touches, the learning step finds %d", rec.Name, tc.touches, eps)
		} else {
			t.Logf("%s: %d touches", rec.Name, eps)
		}
	}
}
