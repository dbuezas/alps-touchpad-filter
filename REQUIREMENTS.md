# Requirements

What the filter must do. Each one is a number that `go test -run TestRequirements -v` checks on the
recordings in `recordings/` (packets of my pad, with what is true about each one in its header). A stage in
the code names the requirements it serves; a stage that serves none does not belong in the code.

| # | Requirement |
|---|---|
| R1 | One touch on the pad gives exactly one touch on the virtual pad: no cuts, no extra touches. |
| R2 | The finger count is right from the first report the virtual pad sends, never "one, then two". A fixed short wait before the first report is allowed. |
| R3 | One finger never becomes two, also with ghost fingers. |
| R4 | A tap with N fingers gives exactly one tap with N fingers. |
| R5 | The pointer does not move while a finger lands or lifts. |
| R6 | A scroll follows the fingers: no jump, no direction flip, a fixed maximum delay. |
| R7 | If the filter stops, the touchpad still works. |
| R8 | Every stage names the requirement it serves. Numbers of the pad are in the calibration file only. |
| R9 | A scroll has no gap that the desktop takes for a tap or a right-click tap. |
| R10 | Pointer and scroll are smooth. The filter adds points between the pad's reports to raise the rate, computed by a Kalman filter or an equal method, with numbers from the calibration. The pad's own points can be thrown away, delayed or smoothed when they are jitter or a ghost. |
| R11 | The calibration never gives a nonsense result, also when the pad changes a little or a task is done wrong. |
| R12 | The code is clean and efficient, with no unused code and no patches on patches. |

The requirements are met as well as the pad's data allows, not in full on every recording. The misses of today
are limits in the test (`limits` in `requirements_test.go`), so the test fails when one gets worse.

## State

The new filter works from the pad's packets only: `pad.go` (packets), `estimate.go` (contact, finger count,
start of a touch), `motion.go` (position, a Kalman filter per axis), `tap_linux.go` and `run_linux.go` (the
running program, `tpfilter run2`), `calibration.go` (measures every number from recordings and refuses wrong
ones), `measure.go` (the numbers of this table). `cal.default.json` is what the calibration learns from
`recordings/`; a test keeps it so.

Not there yet: the guided recording for the calibration (the tasks on the screen, each one twice), a recording
of a finger near the pad (for the pressure at which a touch starts; that number is set by hand), modes and
tray for the new program, momentum after a swipe (not a requirement so far). The old filter (`filter.go` and
what belongs to it) goes when the new program has all of that.

With the learned numbers:

| Recording | Truth | R1 touches | R2 "one, then two" | R3 with two | R4 taps | R6 glitches, pad -> out | R10 lag | R10 roughness, pad -> out |
|---|---|---|---|---|---|---|---|---|
| `diag` | 2 two-finger touches | 2 | 1 | | | 7 -> 0 | 29 ms | 9.0 -> 6.0 |
| `side` | two-finger scroll, some lifts | 7 | 2 | | | 11 -> 0 | 34 ms | 8.6 -> 5.6 |
| `stack` | two-finger scroll, some lifts | 22 | 2 | | | 48 -> 0 | 23 ms | 23.9 -> 7.8 |
| `hscroll` | 15 two-finger swipes | 15 | 2 | | | 9 -> 0 | 26 ms | 16.1 -> 7.1 |
| `tremble45` | scroll at 45 degrees, fingers still in between | 4 | 0 | | | 3 -> 0 | 6 ms | 6.9 -> 2.4 |
| `ghosts_two` | 1 two-finger touch | 1 | 1 | | | 0 -> 0 | 37 ms | 2.6 -> 2.2 |
| `one` | one finger | 13 | | 0 | | 0 -> 2 | 14 ms | 7.3 -> 7.8 |
| `ghosts_one` | one finger, with ghosts | 1 | | 0 | | 0 -> 0 | 9 ms | 5.3 -> 4.8 |
| `taps_diag` | 20 two-finger taps | 20 | 0 | | 19 of 20 | | | |
| `taps_side_two` | 10 two-finger taps | 10 | 0 | | 8 of 10 | | | |
| `taps_side_one` | 10 one-finger taps | 10 | | 0 | 10 of 10 | | | |

A glitch is a step of 10 ms that differs from the step before by more than 60 units. Roughness is the mean
change of the step per 10 ms. While the fingers are still at 45 degrees (`tremble45`) the position moves
3.65 units per 10 ms on the pad and 1.42 in the output. Inside a tap the position moves 26 units (median,
one finger; 40 at most), 15 with two fingers side by side.

Open:

- R2: in the touches that go from one finger to two, the first sign of the second finger came 88 ms or more
  after the first finger (measured), or went away and came back. If the second finger really lands that
  late, "one, then two" is what happened.
- R4 against R3: one finger once made a blob 6 rows wide, so one blob counts as two fingers only above that:
  1 diagonal tap is lost. In 2 side taps the second finger is one electrode wide for the whole tap, which is
  what a ghost looks like.
- R6, R10: with one finger the output is not smoother than the pad (its noise is under 2 units there), and
  makes 2 glitches the pad does not have.
- R5 has no test of its own yet (only the move inside a tap).
