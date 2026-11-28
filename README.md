# ALPS touchpad noise filter

A small userspace filter that makes the ALPS "GlidePoint" touchpad of my 2011 Sony VAIO VPCEH usable on
Linux. It sits between the kernel and libinput: it grabs the real pad and offers a clean virtual pad.

## The problem

This pad speaks ALPS protocol v3 over PS/2 (the kernel's `alps.c`). It reports one reliable position,
a pressure value, and a finger count that the kernel derives from a coarse sensor bitmap. I measured:

| What the pad does | Effect in libinput |
|---|---|
| On the charger, ghost 2nd/3rd fingers for 20-40 ms, about 3 per second (10x fewer on battery) | The pointer freezes; taps become right clicks; one finger starts to scroll |
| A hovering finger already reports "touch" at pressure 8-20 (a real touch is 105-125) | The pointer moves before the finger is down |
| While a finger lifts, pressure fades and the position drifts | A small pointer move at the end of every stroke |
| With two fingers: only ~34 positions per second, noisy, with spikes, and now and then the position of the *other* finger | Scrolling trembles, jumps and lags |
| Sometimes no data for ~150 ms, then a far-away position | The pointer jumps |

I found no existing fix. The known workaround is `psmouse.proto=imps` (plain mouse mode), which loses
two-finger scrolling.

## What the filter does

- **How many fingers:** a small hidden Markov model, learned from labeled recordings of this pad, adds up
  three weak clues per frame: the pad's own count (wrong about 10 % of the time), the pressure (it
  saturates at 126 with two fingers), and how the second-finger slot moves (a ghost jumps far, a real
  finger moves in small steps). It decides "two fingers" in about 40 ms.
- **Touch from pressure:** a touch starts at 102, or at 95 held for 100 ms; it ends when the pressure stays
  below 90 for 60 ms (a moving finger dips for 10-50 ms only), or drops below 50.
- **Hold still** while a finger lands or lifts (pressure changing fast), and while two fingers become one.
  On a pad whose surface is the button, also for 75 ms around a click (my pad has separate buttons).
- **Lift rollback:** at a lift, the pointer is put back to where it was when the pressure began to fall.
- **Undo, not hold:** while a second finger is only likely, the pointer keeps moving; when it is
  confirmed, the pointer is first put back where it was.
- **Jumps** after data gaps, and jumps to "the other finger", are absorbed.
- **Prediction:** when reports come late (ghost packets halve the pad's rate; two fingers give 34 Hz),
  positions in between are predicted from the current speed, without stepping back.
- **Scrolling:** spike rejection, direction lock (50° vertical / 30° horizontal), speed-dependent gain
  (0.6 slow to 3.0 fast) and momentum after a fast swipe (a new touch stops it).

Several of these methods and numbers come from Chrome OS's libgestures and from libinput; the rest are
measured on this pad.

Every minute with activity, the filter logs what it did (`journalctl -u tpfilter`).

## Recordings, model and tests

`captures/` holds labeled recordings of my pad, made on the charger with `calibrate.py`.

- `analysis/model.py` learns the finger-count model from them and writes `analysis/model.json`; the
  numbers are copied into `tpfilter.py`.
- `analysis/replay.py` runs the real `tpfilter.py` on every recording, with a fake pad and a fake clock,
  and prints what comes out. It needs no Linux and no python-evdev: `python3 analysis/replay.py`.

- `analysis/variants.py` compares model variants on data they have not seen (train on one half of every
  recording, test on the other). More clues made it worse: the pad's report speed and joint count+pressure
  tables did not beat the three simple clues, so the simple model stays.

On these recordings, the filter starts no two-finger gesture in 80 s of one-finger use with ghosts,
detects all 50 two-finger swipes (median 40 ms after the touch, 90 % within 80 ms), ignores every hover,
and keeps a 25 s one-finger stroke as 2 touches (the pad drops its pressure once). The timing rule I used
first needed 80-250 ms and missed 3 of 9 fast swipes.

## First-time calibration

The numbers built into `tpfilter.py` are from my pad. To learn them on another pad of this kind, run this
on the laptop, with the desktop open and the charger plugged in:

```
sudo python3 calibrate.py
```

It shows 10 short tasks fullscreen (11 on a pad whose surface is the button) (about 5 minutes). It finds the touchpad by what it can do, not by its
name, and takes the pad's size from what the pad reports; nothing about it is fixed in the code. Each task waits until you press SPACE and turns green;
the recording starts when you touch the pad, and it says STOP at the end; R repeats the task before, Esc stops. Some tasks are guided: the screen says
what to do right now (TAP, PUT DOWN, LIFT, SWIPE UP ...) and counts the seconds; these steps are written
into the recording, so the learning step knows what the fingers were doing. Tasks that should
reach the whole pad show a live map of where the finger has been (cells no finger can reach stay grey). The recordings go to
`/var/lib/tpfilter/captures`. At the end it learns the finger-count model from them, writes
`/etc/tpfilter/calibration.json` and restarts the filter, which reads that file at start.
It then opens `/var/lib/tpfilter/report.html`: heatmaps of the pressure over the pad, the pressure curves
of one finger, two fingers and a near finger, what the model learned, and the model at work on a recording.
`--only near,taps` does some tasks again, `--train-only` learns again from the recordings already made.

## Install

Needs `python3-evdev` (Debian/Ubuntu/Mint: `apt install python3-evdev`).

```
install -m 755 tpfilter.py /usr/local/sbin/tpfilter.py
install -D -m 644 calibration.default.json /usr/local/share/tpfilter/calibration.default.json
install -m 644 tpfilter.service /etc/systemd/system/tpfilter.service
install -m 644 local-overrides.quirks /etc/libinput/local-overrides.quirks
install -m 644 40-touchpad.conf /etc/X11/xorg.conf.d/40-touchpad.conf    # Xorg only
systemctl daemon-reload && systemctl enable --now tpfilter
```

Then log out and in again (Xorg reads the config and the quirks at login).

If the filter stops, the grab ends and the real pad works again. The quirks file makes that fallback a
plain one-finger pad, so the ghosts do no harm there either.

## Tuning

Nothing that depends on the pad is fixed in the code. Every pressure number and the finger-count model
come from the calibration file (`/etc/tpfilter/calibration.json`, else `calibration.default.json`, which is
my pad). Distances and speeds are given for a pad 2000 units wide and scaled to the range the pad reports.
What is left at the top of `tpfilter.py` are times and behaviour choices (hold times, scroll gain, momentum),
each with a comment. Restart with `systemctl restart tpfilter`.

## Limits

- Made for one kind of pad: it reports one position, a pressure and a finger count (ALPS v3
  "semi-multitouch"). The filter takes the first touchpad it finds, and `calibrate.py` learns its numbers,
  but on a real multi-touch pad this filter would make things worse: it passes on one position only.
- Some thresholds are rules of thumb on top of measured values (for example "a touch ends 5 below the
  level a near finger reaches"). They are in `analysis/train.py`.
- Two-finger scrolling can never be as smooth as on a modern pad: the hardware gives one position at 34 Hz.
- No pinch or three-finger gestures: the pad cannot report them reliably.
- Tested on Linux Mint 22.3 (Xorg, libinput 1.25, kernel 7.0).
