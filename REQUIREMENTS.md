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

## State

The new estimator (`pad.go`, `estimate.go`) has the stages for contact, finger count and the start of a
touch. Not there yet: position and smoothing (R5, R6, R10), the running program on raw bytes (R7), the
calibration (R11). The old filter (`filter.go` and what belongs to it) goes when the new one runs.

| Recording | Truth | R1 touches | R2 "one, then two" | R3 | R4 |
|---|---|---|---|---|---|
| `diag` | 2 two-finger touches | 2 | 1 | | |
| `side` | two-finger scroll, some lifts | 7 | 2 | | |
| `stack` | two-finger scroll, some lifts | 22 | 3 | | |
| `ghosts_two` | 1 two-finger touch | 1 | 1 | | |
| `one` | one finger | 13 | | 0 with two | |
| `ghosts_one` | one finger, with ghosts | 1 | | 0 with two | |
| `taps_diag` | 20 two-finger taps | 20 | 0 | | 20 of 20 |
| `taps_side_two` | 10 two-finger taps | 10 | 0 | | 8 of 10 |
| `taps_side_one` | 10 one-finger taps | 10 | | 0 with two | 10 of 10 |

Open:

- R2: in the 7 touches that go from one finger to two, the first sign of the second finger came 88 ms or more
  after the first finger (measured), or went away and came back. If the second finger really lands that
  late, "one, then two" is what happened. The test cannot tell that from a late answer yet.
- R4 against R3: in 2 side taps the second finger is one electrode wide for the whole tap. That is what a
  ghost looks like.
