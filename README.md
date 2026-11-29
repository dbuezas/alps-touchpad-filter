# Touchpad noise filter

A small filter that makes the old ALPS touchpad of my 2011 Sony VAIO VPCEH usable on Linux: no ghost
fingers, no pointer jumps, and smooth two-finger scrolling. It sits between the kernel and libinput.

## Install

Needs Linux with systemd. It is one program with no dependencies (no Python, no GTK).

```
curl -fsSLO https://github.com/dbuezas/alps-touchpad-filter/releases/latest/download/tpfilter-linux-amd64
chmod +x tpfilter-linux-amd64
sudo ./tpfilter-linux-amd64 install
```

(On ARM, take `tpfilter-linux-arm64`. From a clone of this repository, `sudo ./install.sh` does the same,
and builds the program if Go is installed.)

Then:

1. Log out and in again.
2. Teach it your touchpad (about 5 minutes, with the charger plugged in): `sudo tpfilter calibrate`

After the login there is a touchpad icon in the tray. Its menu switches the filter between **on**,
**one finger only** (no two-finger scrolling, so nothing can scroll by mistake), **no filter with two-finger
scrolling** (the pad's own data, to compare) and **off** (the touchpad as it is when the filter is not
installed), starts the calibration, and opens the calibration report. The choice survives a restart.
Without a tray: `tpfilter mode off` (or `on`, `single`, `raw`).

To remove it: `sudo tpfilter uninstall`. If the filter ever stops, the real touchpad works again by itself.

## Is it for my touchpad?

It is for pads like mine: old PS/2 pads that report **one position, a pressure and a finger count**
(ALPS protocol v3, "semi-multitouch"). The filter takes the first touchpad it finds, and the calibration
learns its numbers. On a modern multi-touch pad it would make things worse, because it passes on one
position only.

## What it fixes

Measured on my pad:

| What the pad does | What you see without the filter |
|---|---|
| On the charger, ghost 2nd/3rd fingers for 20-40 ms, about 3 per second (10x fewer on battery) | The pointer freezes; taps become right clicks; one finger starts to scroll |
| A finger near the pad, not touching, already reports "touch" | The pointer moves before the finger is down |
| While a finger lifts, the pressure fades and the position drifts | A small pointer move at the end of every stroke |
| With two fingers: one position, only ~34 per second, noisy, sometimes of the *other* finger | Scrolling trembles, jumps and lags |
| Sometimes no data for ~150 ms, then a far-away position | The pointer jumps |

The only other workaround I know is `psmouse.proto=imps` (plain mouse mode), which loses two-finger scrolling.

## How it works

The filter grabs the real pad and offers a clean virtual pad, called "<name of the real pad> filtered".

- **How many fingers:** a small hidden Markov model adds up three weak clues per report: the pad's own
  count (wrong about 10 % of the time), the pressure (it sits at the maximum with two fingers), and how the
  second-finger position moves (a ghost jumps far, a real finger moves in small steps). It decides
  "two fingers" in about 40 ms. It reads every report from the first contact, also the ones before the
  pressure is high enough for a touch: a two-finger tap has only 5 or 6 reports in all.
- **The pad's picture** (ALPS protocol v3 on a PS/2 port only): with more than one contact the pad also sends
  which of its 15 columns and 11 rows feel something. The kernel makes a finger count and two corner points
  from that and drops the rest. The filter listens to the pad's bytes next to the kernel driver and reads the
  picture itself. The pad can see two fingers at most, so every picture is one finger or two: two blobs on an
  axis are two fingers, one blob too wide for one finger is two fingers close together. The picture then
  takes the place of the pad's count and of the second-finger position in the model: the count flickers
  between one and two while the picture stays the same. See "The raw reader" below.
- **Touch from pressure:** a touch starts just above what a near finger ever reaches, and ends when the
  pressure stays low for 60 ms (a moving finger dips for a shorter time).
- **Hold still** while a finger lands or lifts (pressure changing fast), and while two fingers become one.
  On a pad whose surface is the button, also for 75 ms around a click.
- **Lift rollback:** at a lift, the pointer is put back to where it was when the pressure began to fall.
- **Undo, not hold:** while a second finger is only likely, the pointer keeps moving; when it is
  confirmed, the pointer is first put back where it was.
- **Jumps** after data gaps, and jumps to "the other finger", are absorbed.
- **Prediction:** when reports come late, positions in between are predicted from the current speed.
- **Scrolling:** spike rejection, direction lock, speed-dependent gain, a soft follower with a little
  weight (about 45 ms behind the fingers), and momentum after a fast swipe.

Some methods and numbers come from Chrome OS's libgestures and from libinput; the rest are measured.
Every minute with activity, the filter logs what it did: `journalctl -u tpfilter`.

## The raw reader

The filter gets the pad's bytes from a kprobe trace event on the kernel function `serio_interrupt`
(`/sys/kernel/tracing/instances/tpfilter`), limited inside the kernel to the pad's port, so the keyboard's
bytes are never read. It only listens: the kernel driver works as before. A picture is used for a report only
when the report made from the raw bytes has the same position and pressure as the kernel's report (93 % of
the reports on my laptop); the others use the kernel's count as before. So does everything when the reader
cannot start: the log (`journalctl -u tpfilter`) says "no raw reader" and why. The line "last minute" in the
log shows how many reports had a picture (`with_picture`).

On raw bytes recorded from my pad and replayed (`testdata/raw`, `go test -run TestPicture -v`), share of the
touch time the virtual pad shows two fingers, without and with the picture: fingers side by side 99 % and
99 %, diagonal 92 % and 99 %, one above the other 85 % and 99 %, diagonal two-finger taps 72 % and 94 %
(15 and 17 taps of 20 seen as two fingers). One finger: no two-finger time in both.

Not known yet: how the picture looks in a session with many ghost fingers; I have no raw recording of one.
The numbers for the picture (the widest blob of one finger, and what each kind of picture is worth) are in
the calibration file under `picture`; the learning step does not learn them yet, so they are the ones of my
pad.

## Calibration

`sudo tpfilter calibrate` shows 16 short tasks (17 on a pad whose surface is the button) on a full-screen
page in your browser. You need the charger plugged in, and thin cardboard of about 1 mm (a cereal box)
for the "near" task.

- Each task waits until you press SPACE. The recording starts when you touch the pad. SPACE ends a task,
  R repeats the task before, Esc stops and keeps the old calibration.
- Some tasks are guided: the screen says what to do right now (TAP, PUT DOWN, LIFT, SWIPE UP ...) and
  counts the seconds.
- Tasks that should reach the whole pad show a live map of where the finger has been.
- The two-finger tap tasks have no clock: they count your taps and end by themselves.

At the end it learns from the recordings, writes `/etc/tpfilter/calibration.json`, restarts the filter,
checks that it runs, and opens a report (`/var/lib/tpfilter/report.html`): heatmaps of the pressure over
the pad, the pressure curves of a near finger, one finger and two fingers, what the model learned, and
the model at work.

`--only near,taps` does some tasks again. `--train-only` learns again from the recordings already made.
`--demo` shows the page with a fake pad, on any OS.

Until you calibrate, the filter uses the calibration of my pad, which is built into the program.

## Tuning

Nothing that depends on the pad is fixed in the code. Every pressure number and the finger-count model
come from the calibration file. Distances and speeds are given for a pad 2000 units wide and scaled to the
range the pad reports. What is left at the top of `filter.go` are times and behaviour choices (hold times,
scroll gain, momentum), each with a comment.

`40-tpfilter.conf` (Xorg) turns on tap-to-click and two-finger scrolling for the virtual pad.

## For developers

Go, standard library only, except the tray icon (`fyne.io/systray`, pure Go, talks D-Bus). `go build`
gives one static program. GitHub builds it on every push; a tag `v*` makes a release with the binaries.

| File | What it is |
|---|---|
| `filter.go` | The filter itself. No system calls, so it runs the same on the pad and on recordings. |
| `daemon_linux.go`, `evdev_linux.go` | The running program: reads the real pad, makes the virtual pad, takes mode commands. |
| `tray_linux.go` | The tray icon (StatusNotifierItem over D-Bus, no GTK). |
| `calibrate*.go`, `calibrate_page.html` | The guided recording (a local web page), the learning step and the report. |
| `install_linux.go` | `tpfilter install` / `uninstall`: the service, the Xorg settings and the tray autostart are inside the program. |
| `replay.go`, `filter_test.go` | Run the filter on every recording in `captures/` with a fake clock, on any OS: `go test`, or `go run . replay captures/two_slow.csv`. The test compares with the known output (`testdata/golden.sha256`). |
| `calibrate_test.go` | The learning step must give the known calibration (`testdata/calibration.golden.json`) from `captures/`. |
| `trace_test.go` | Shows what the finger-count model believes at every report of a recording: `FILE=two_taps_diag.csv go test -run TestTrace -v` (also `FROM=` and `TO=`, in seconds). |
| `picture.go`, `raw_linux.go` | The pad's picture: what it says about the finger count, and the reader that gets it from the pad's raw bytes. |
| `rawemu.go`, `picture_test.go` | What the kernel driver does with the pad's packets, done again here: it tells which picture belongs to which report, and `tpfilter rawconvert LOG` makes a recording with pictures from a log of raw bytes (kernel log with `i8042.debug=1`), for `testdata/raw`. |
| `selftest_linux.go` | `sudo tpfilter selftest`: makes a fake pad, runs the filter on it, checks what comes out. |
| `captures/` | Labeled recordings of my pad. |
| `extras/` | My own laptop's Xorg settings, and a libinput quirk that makes my pad a plain one-finger pad when the filter is not running. |

The first version was in Python. At the port, the Go filter gave exactly the same output on all recordings
(82 325 events), and the Go learning step gave the same numbers.

Tried and dropped: the time between two reports as a clue for the finger count. My pad reports every 10 ms
with one finger and every 20 ms with two, also when its finger count says one. But in a session with ghost
fingers it reports every 20 ms for long stretches with one finger too (39 % and 68 % of the intervals in
`one_normal.1` and `one_strokes.1`), so the clue gave 8 and 4 false two-finger starts there in place of 4
and 3, for one more tap of 18.

Also tried and dropped, two clues from the last few reports. Both make the ghost-heavy recordings better and
the diagonal fingers worse, so they move the same trade-off and do not beat it:

- How many of the last 5 reports counted two fingers (a ghost lasts 1 or 2 reports, a real finger stays):
  false two-finger starts 4 and 3 -> 3 and 1, but two-finger taps seen 15 -> 8 of 18 and stacked scroll
  79 % -> 55 %. A tap has only 5 or 6 reports, and with diagonal fingers the count flickers like a ghost.
- How much the pressure changes from one report to the next (two fingers press evenly): false starts
  4 and 3 -> 1 and 2, taps the same, but stacked scroll 79 % -> 68 % and the scroll starts up to 100 ms later.

Count changes, pressure zigzags and position jumps back and forth separate one finger from two by less than
a factor of 3 per report on my recordings: too weak to try.

On my recordings the filter starts no two-finger gesture in one-finger use when there are no ghosts,
detects all two-finger swipes with the fingers side by side (median 40 ms after the touch), and ignores a
finger in the air.

## Limits

- Two-finger scrolling can never be as smooth as on a modern pad: the hardware gives one position at 34 Hz.
- **Two fingers work best side by side.** With the fingers diagonal, or one above the other, the pad
  reports a lower pressure than for one finger and its finger count flickers. The filter then uses the
  lighter two-finger limits as soon as the pad itself counts two, and the finger-count model learns from the
  diagonal and stacked recordings of the calibration (`two_diag`, `two_diag2`, `two_stack`). On recordings the
  model did not learn from, replayed with the calibration learned from `captures/`: 15 of 18 two-finger taps
  are seen as two fingers (11 when the model learned from side-by-side fingers only, and read the reports
  only from the start of the touch); a scroll with stacked fingers is seen as two fingers 85 % of the time
  (56 %), a diagonal one 89 % (81 %). The price, in the two ghost-heavy recordings below: 4 and 4 false
  two-finger starts (4 and 2). Some taps cannot be saved: the pad reports one finger for the whole tap.
  These numbers are without the pad's picture; with it, see "The raw reader".
- With the picture, a contact much wider than a finger (a thumb laid flat) can be taken for two fingers.
- A very short, very light two-finger stroke (about 1 mm in 0.15 s) looks like a two-finger tap and can give
  a right click.
- In a session with many ghost fingers (about 3 per second) the filter still starts a few false two-finger
  gestures: 6 in about 80 s of my oldest recordings. The limit is in `filter_test.go`.
- A finger on 1 mm cardboard reads almost like a very light touch on my pad, so "near" and "light" cannot
  be told apart fully.
- No pinch or three-finger gestures: the pad cannot report them reliably.
- Some thresholds are rules of thumb on top of measured values. They are in `calibrate_train.go`.
- Tested on one laptop: Linux Mint 22.3, Xorg, libinput 1.25, kernel 7.0.
