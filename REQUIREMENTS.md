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
| R13 | Still is still: while two fingers do not move, the output does not move, so the desktop does not scroll. |
| R14 | With one finger the output is the pad's position, behind a small dead zone and nothing else: no filter. |
| R15 | After a fast two-finger swipe the page glides on and slows down; a new touch stops it; a tap never glides. |

The requirements are met as well as the pad's data allows, not in full on every recording. The misses of today
are limits in the test (`limits` in `requirements_test.go`), so the test fails when one gets worse.

## State

The filter works from the pad's packets only. `pad.go` (packets), `estimate.go` (contact, finger count, start
of a touch), `motion.go` (position: one finger has no filter, two fingers a Kalman filter per axis; a dead zone
for both), `tap_linux.go` and `run_linux.go` (the running program), `calibrate.go` (the guided recording) and
`calibration.go` (measures every number and refuses wrong recordings), `measure.go` (the numbers of this table),
`lab*` (the page that shows what the filter does, live or for a recording). `cal.default.json` is what the
calibration learns from `recordings/`; a test keeps it so.

The sensitivity: a touch starts at `touch_down` (learned from the task "near"; 102 on my pad, from the old
calibration, until there is a raw recording of it), ends when the pressure stays below `touch_up` (75) for
60 ms, and one finger's position is used only above `firm` (84, measured: in the middle of a touch 1 report of
100 is below). On `lift_moves` that leaves a slide of 12 units at a lift (median of 34 lifts) where it was 47.
Momentum (R15) is in `glide.go`; the requirement measures leave the glide out.

Not there yet: `touch_up` is not learned (set by hand), the second take of each calibration task (R11: learn on one, check on the other).

With the learned numbers. "Pad" is what the desktop would get without the filter: the pad's last report.

| Recording | Truth | R1 touches | R2 "one, then two" | R4 taps | R6 glitches, pad -> out | Lag | Roughness, pad -> out |
|---|---|---|---|---|---|---|---|
| `diag` | 2 two-finger touches | 2 | 1 | | 209 -> 0 | 7 ms | 48.8 -> 8.5 |
| `side` | two-finger scroll, some lifts | 7 | 2 | | 193 -> 6 | 20 ms | 47.7 -> 8.7 |
| `stack` | two-finger scroll, some lifts | 22 | 2 | | 280 -> 7 | 15 ms | 87.6 -> 13.8 |
| `hscroll` | 15 two-finger swipes | 15 | 2 | | 93 -> 4 | 18 ms | 62.4 -> 11.9 |
| `tremble45` | scroll at 45 degrees, still in between | 4 | 0 | | 6 -> 0 | 4 ms | 25.4 -> 2.4 |
| `drift45` | two fingers still at 45 degrees | 1 | 0 | | 64 -> 1 | | 34.9 -> 7.2 |
| `noscroll45` | scroll at 45 degrees that stalls | 5 | 1 | | 132 -> 6 | | 52.4 -> 9.5 |
| `ghosts_two` | 1 two-finger touch | 1 | 1 | | 2 -> 0 | 21 ms | 24.3 -> 4.3 |
| `one` | one finger | 13, none with two | | | 26 -> 31 | 0.5 ms | 18.9 -> 20.7 |
| `ghosts_one` | one finger, with ghosts | 1, none with two | | | 2 -> 4 | 0.1 ms | 21.0 -> 20.6 |
| `taps_diag` | 20 two-finger taps | 20 | 0 | 19 of 20 | | | |
| `taps_side_two` | 10 two-finger taps | 10 | 0 | 8 of 10 | | | |
| `taps_side_one` | 10 one-finger taps | 10, none with two | | 10 of 10 | | | |

A glitch is a step of 10 ms that differs from the step before by more than 60 units. Roughness is the mean
change of the step per 10 ms. Both are counted on a clock of 10 ms, which the pad's reports do not keep: that
alone gives the pad, and a one-finger output that follows it, their numbers.

R14, one finger: the output is 2.7 units from the pad's position on average (`one`), 0.7 with ghosts. R13, still
fingers: on `tremble45` the pad's position moves 4.1 units per 10 ms and the output 0.15; on `drift45` the pad's
position goes 6617 units in 14 s and the output 2126 (not met).

One finger has no filter: the pad's position, behind a dead zone as large as the position wanders while the
finger is still (measured: 9 units, 0.4 mm). On `one_still_slow_fast` the still finger moves 3.46 units per
10 ms on the pad and 0.06 in the output. Two fingers have a Kalman filter per axis, with measured noise and
measured acceleration, and a dead zone of 19 units.

Tried on the laptop with one finger and taken out again, each one because of how it felt: a Kalman filter with
the smoothing that trembled least (rubber); not following a position far from what the filter expects (the
output stayed 100 units and more away after a fast move); running one report behind (lag); two models of a
finger, calm and agile, mixed by which one predicted the report (calmer and without lag in the numbers, but
too much machinery for what it gave).

Open (`open=1` in a recording's header: the test shows its numbers but does not check them):

- R5, `lift_moves`: while one finger lifts, its pressure falls from about 108 to 75 over 3 to 10 reports, and the
  position moves 47 units meanwhile (median of 34 lifts, 106 at most). A rule "use a position only while the
  pressure is near the highest of the touch" cannot tell this from normal use: there the pressure is 36 below
  its highest in 1 report of 100.
- R3, `hover_second`: a second finger that comes near without touching makes a second blob in the picture,
  mostly one electrode wide next to the finger, for many reports in a row: it is taken for two fingers 36 % of
  the time. Taking only two-electrode blobs as signs halved that, but made two-finger scrolls worse (glitches
  side 8 -> 19, diagonal 1 -> 10, and the touch started 45 ms later), so it is not in.

- R2: in the touches that go from one finger to two, the first sign of the second finger came 88 ms or more
  after the first finger (measured), or went away and came back. If the second finger really lands that
  late, "one, then two" is what happened.
- R4 against R3: one finger once made a blob 6 rows wide, so one blob counts as two fingers only above that:
  1 diagonal tap is lost. In 2 side taps the second finger is one electrode wide for the whole tap, which is
  what a ghost looks like.
- R6: with one finger the output makes 2 glitches the pad does not have.
- R13 costs: a slow scroll starts after the fingers moved 19 units (under 1 mm), and loses twice that when it
  turns around.
- R5 has no test of its own yet (only the move inside a tap).
