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

- **Touch from pressure:** a touch starts at 95 and ends below 90 (70 / 55 while two fingers scroll).
- **Finger count:** a change must be stable (65 ms for 1→2, 100 ms for 2→1), and a second finger must
  stay in one place for that time. Ghosts jump all over the pad, so they fail this test.
- **Hold still** while a finger lands or lifts (pressure changing fast), while two fingers become one,
  and for 75 ms around a button press.
- **Undo, not hold:** while a possible second finger is checked, the pointer keeps moving; if the finger
  is real, the pointer is first put back where it was.
- **Jumps** after data gaps, and jumps to "the other finger", are absorbed.
- **Prediction:** when reports come late (ghost packets halve the pad's rate; two fingers give 34 Hz),
  positions in between are predicted from the current speed, without stepping back.
- **Scrolling:** spike rejection, direction lock (50° vertical / 30° horizontal), speed-dependent gain
  (0.6 slow to 3.0 fast) and momentum after a fast swipe (a new touch stops it).

Several of these methods and numbers come from Chrome OS's libgestures and from libinput; the rest are
from recordings of this pad (`libinput record`).

Every minute with activity, the filter logs how many ghosts it removed (`journalctl -u tpfilter`).

## Install

Needs `python3-evdev` (Debian/Ubuntu/Mint: `apt install python3-evdev`).

```
install -m 755 tpfilter.py /usr/local/sbin/tpfilter.py
install -m 644 tpfilter.service /etc/systemd/system/tpfilter.service
install -m 644 local-overrides.quirks /etc/libinput/local-overrides.quirks
install -m 644 40-touchpad.conf /etc/X11/xorg.conf.d/40-touchpad.conf    # Xorg only
systemctl daemon-reload && systemctl enable --now tpfilter
```

Then log out and in again (Xorg reads the config and the quirks at login).

If the filter stops, the grab ends and the real pad works again. The quirks file makes that fallback a
plain one-finger pad, so the ghosts do no harm there either.

## Tuning

All numbers are constants at the top of `tpfilter.py`, each with a comment that says what it does and
where it comes from. Restart with `systemctl restart tpfilter`.

## Limits

- Made for one device: input name `AlpsPS/2 ALPS GlidePoint`, 2000 x 1400 units, pressure 0-127.
  Other ALPS v3 pads may work after changing `SRC_NAME` and the pressure numbers.
- Two-finger scrolling can never be as smooth as on a modern pad: the hardware gives one position at 34 Hz.
- No pinch or three-finger gestures: the pad cannot report them reliably.
- Tested on Linux Mint 22.3 (Xorg, libinput 1.25, kernel 7.0).
