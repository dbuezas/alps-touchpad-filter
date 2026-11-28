# Touchpad noise filter

A small filter that makes the old ALPS touchpad of my 2011 Sony VAIO VPCEH usable on Linux: no ghost
fingers, no pointer jumps, and smooth two-finger scrolling. It sits between the kernel and libinput.

## Install

Needs Linux with systemd. The filter is one program with no dependencies (the installer downloads it, or
builds it if Go is installed). The calibration and the tray icon still need `python3` with GTK 3, which
desktop systems have.

```
git clone https://github.com/dbuezas/alps-touchpad-filter
cd alps-touchpad-filter
sudo ./install.sh
```

Then:

1. Log out and in again.
2. Teach it your touchpad (about 5 minutes, with the charger plugged in): `sudo tpfilter-calibrate`

After the login there is a touchpad icon in the tray. Its menu switches the filter between **on**,
**one finger only** (no two-finger scrolling, so nothing can scroll by mistake), **no filter with two-finger
scrolling** (the pad's own data, to compare) and **off** (the touchpad as it is when the filter is not
installed), starts the calibration, and opens the calibration report. The choice survives a
restart. Without a tray: `/opt/tpfilter/tpfilter mode off` (or `on`, `single`, `raw`).

To remove it: `sudo ./uninstall.sh`. If the filter ever stops, the real touchpad works again by itself.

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
  "two fingers" in about 40 ms.
- **Touch from pressure:** a touch starts just above what a near finger ever reaches, and ends when the
  pressure stays low for 60 ms (a moving finger dips for a shorter time).
- **Hold still** while a finger lands or lifts (pressure changing fast), and while two fingers become one.
  On a pad whose surface is the button, also for 75 ms around a click.
- **Lift rollback:** at a lift, the pointer is put back to where it was when the pressure began to fall.
- **Undo, not hold:** while a second finger is only likely, the pointer keeps moving; when it is
  confirmed, the pointer is first put back where it was.
- **Jumps** after data gaps, and jumps to "the other finger", are absorbed.
- **Prediction:** when reports come late, positions in between are predicted from the current speed.
- **Scrolling:** spike rejection, direction lock, speed-dependent gain and momentum after a fast swipe.

Some methods and numbers come from Chrome OS's libgestures and from libinput; the rest are measured.
Every minute with activity, the filter logs what it did: `journalctl -u tpfilter`.

## Calibration

`sudo tpfilter-calibrate` shows 10 short tasks fullscreen (11 on a pad whose surface is the button).
You need the charger plugged in, and thin cardboard of about 1 mm (a cereal box) for the "near" task.

- Each task waits until you press SPACE. The recording starts when you touch the pad. R repeats the task
  before, Esc stops.
- Some tasks are guided: the screen says what to do right now (TAP, PUT DOWN, LIFT, SWIPE UP ...) and
  counts the seconds.
- Tasks that should reach the whole pad show a live map of where the finger has been.

At the end it learns from the recordings, writes `/etc/tpfilter/calibration.json`, restarts the filter and
opens a report (`/var/lib/tpfilter/report.html`): heatmaps of the pressure over the pad, the pressure
curves of a near finger, one finger and two fingers, what the model learned, and the model at work.

`--only near,taps` does some tasks again. `--train-only` learns again from the recordings already made.

Until you calibrate, the filter uses `calibration.default.json`, which is from my pad.

## Tuning

Nothing that depends on the pad is fixed in the code. Every pressure number and the finger-count model
come from the calibration file. Distances and speeds are given for a pad 2000 units wide and scaled to the
range the pad reports. What is left at the top of `filter.go` are times and behaviour choices (hold times,
scroll gain, momentum), each with a comment. After a change: `sudo systemctl restart tpfilter`.

`40-tpfilter.conf` (Xorg) turns on tap-to-click and two-finger scrolling for the virtual pad.

## For developers

| File | What it is |
|---|---|
| `filter.go` | The filter itself. No system calls, so it runs the same on the pad and on recordings. |
| `daemon_linux.go`, `evdev_linux.go` | The running program: reads the real pad, makes the virtual pad, takes mode commands. Standard library only. |
| `replay.go`, `filter_test.go` | Run the filter on every recording in `captures/` with a fake clock, on any OS: `go test`, or `go run . replay captures/two_slow.csv`. The test compares with the known output (`testdata/golden.sha256`). |
| `.github/workflows/build.yml` | Tests and builds the program on GitHub; a tag `v*` makes a release with the binaries. |
| `tpfilter.py`, `analysis/replay.py` | The first version of the filter, in Python, and its replay. The Go filter gives exactly the same output on all recordings. They go away when the rest is in Go. |
| `evdev_lite.py` | Linux's input interface for the Python tools, with the standard library only. |
| `tptray.py`, `tpfilter-tray.desktop` | The tray icon (GTK 3), started with the desktop. It sends the mode to the filter's socket `/run/tpfilter/ctl` and reads `/run/tpfilter/state`. |
| `calibrate.py`, `calibrate_show.py` | The guided recording and its fullscreen window (GTK 3). |
| `analysis/train.py`, `model.py` | Turn recordings into the calibration file. |
| `analysis/report.py` | The calibration report. |
| `analysis/replay.py` | Runs the real filter on every recording in `captures/`, with a fake pad and a fake clock. Works on any OS: `python3 analysis/replay.py` |
| `analysis/variants.py` | Compares model variants on data they have not seen. |
| `tests/e2e.py` | On Linux, as root: makes a fake pad, runs the filter on it, checks what comes out. Set `TPFILTER_BIN=/opt/tpfilter/tpfilter` to test the Go program. |
| `captures/` | Labeled recordings of my pad. |
| `extras/` | My own laptop's Xorg settings, and a libinput quirk that makes my pad a plain one-finger pad when the filter is not running. |

On my recordings the filter starts no two-finger gesture in 80 s of one-finger use with ghosts, detects
all 50 two-finger swipes (median 40 ms after the touch), and ignores every near finger. On halves of the
recordings that the model has not seen, it is wrong 0.07 % of the time with one finger and 6 % with two
(mostly the first moment of a touch). More clues did not help: see `analysis/variants.py`.

## Limits

- Two-finger scrolling can never be as smooth as on a modern pad: the hardware gives one position at 34 Hz.
- No pinch or three-finger gestures: the pad cannot report them reliably.
- Some thresholds are rules of thumb on top of measured values (for example "a touch ends 5 below the
  level a near finger reaches"). They are in `analysis/train.py`.
- Tested on one laptop: Linux Mint 22.3, Xorg, libinput 1.25, kernel 7.0.
