# Touchpad filter

A filter that makes the old ALPS touchpad of my 2011 Sony VAIO VPCEH usable on Linux: no ghost fingers, no
pointer jumps, and two-finger scrolling also with the fingers diagonal. It reads the pad's own bytes, next to
the kernel driver, and offers a clean virtual pad to the desktop.

## Install

Needs Linux with systemd. It is one program with no dependencies (no Python, no GTK).

```
curl -fsSLO https://github.com/dbuezas/alps-touchpad-filter/releases/latest/download/tpfilter-linux-amd64
chmod +x tpfilter-linux-amd64
sudo ./tpfilter-linux-amd64 install
```

(On ARM, take `tpfilter-linux-arm64`. From a clone of this repository, `sudo ./install.sh` does the same, and
builds the program if Go is installed.)

Then:

1. Log out and in again.
2. Teach it your touchpad (about 4 minutes, with the charger plugged in): `sudo tpfilter calibrate`

After the login there is a touchpad icon in the tray. Its menu has two switches, starts the calibration and
opens its report:

- **Filter on/off**: off gives the pad's own data, as the kernel makes it.
- **Multitouch on/off**: off is one finger only, so nothing can scroll or right-click by mistake.

The switches survive a restart. Without a tray: `tpfilter filter off`, `tpfilter multitouch on`, and
`tpfilter state` shows them.

To remove it: `sudo tpfilter uninstall`. If the filter ever stops, the real touchpad works again by itself.

## Is it for my touchpad?

It is for pads like mine: ALPS pads on a PS/2 port that speak protocol v3 ("semi-multitouch"; the kernel log
says `AlpsPS/2`). Any other pad is left alone.

## How it works

The pad sends packets of 6 bytes: a position packet (one exact position, the pressure, the buttons) and, when
it feels more than one contact, a picture packet (which of its 15 columns and 11 rows feel something). The
kernel driver keeps a finger count and two corners of the picture and throws the rest away. The filter
listens to the bytes themselves with a kprobe trace event on `serio_interrupt`, limited inside the kernel to
the pad's port, so the keyboard's bytes are never read. It only listens: the kernel driver works as before,
and the filter only makes its pad silent.

- **Touch**: starts at a pressure that a finger near the pad (not touching) seldom reaches, and ends when the
  pressure stays below a lower one for 60 ms; it stays while the picture shows the fingers, also in the
  reports where the pad's pressure falls to nothing with two fingers. While a finger lifts, its pressure fades
  and its position slides: a position is used only while the finger presses firmly. A touch on the virtual pad starts 45 ms late, so that
  it starts with the right number of fingers.
- **How many fingers**: the pad can see at most two. A second blob in the picture, or one blob too wide for
  one finger, is a sign of a second finger; enough signs in a row make two fingers. A ghost makes a second
  blob one electrode wide for a few reports, a real finger a wider one that stays.
- **Position with one finger**: the pad's position, behind a dead zone of 0.4 mm. No filter: everything I put
  in between was felt as lag or as rubber.
- **Position with two fingers**: the pad's position is one finger's, then the other's, comes half as often and
  is noisy. A Kalman filter per axis makes one smooth position, with twice as many points as reports, and a
  dead zone, so that still fingers do not scroll.
- **Momentum**: after a fast two-finger swipe the page goes on, slower and slower; a new touch stops it. A touch
  as short as a tap never glides, so a two-finger tap stays a right click.

Every number comes from the calibration. `REQUIREMENTS.md` lists what the filter must do, how well it does it
on my recordings, and what is still open.

## Calibration

`sudo tpfilter calibrate` shows 11 short tasks full screen in your browser: one finger moving, near the pad
(on thin cardboard, about 1 mm: a cereal box) and still, taps, two-finger scrolls side by side, diagonal both
ways and one above the other, two fingers still, two-finger taps. Each task waits until you press SPACE, and starts when you touch the pad. R repeats the task before,
Esc stops and keeps the old calibration.

Each recording is checked first: when it does not look like what was asked (one finger where two were asked,
taps where a scroll was asked, too short), nothing is saved and the old calibration stays. Each number also
has a range that any pad of this kind keeps to. At the end the filter runs with the new numbers on the
recordings, and they are refused if one finger is taken for two or taps are lost.

`--only two_diag,two_stack` does some tasks again. `--learn-only` learns again from the recordings already
made (in `/var/lib/tpfilter/recordings`). `--demo` shows the screens with a fake pad, on any OS.

## The lab

`tpfilter run --lab` (instead of the service) serves a page on `http://127.0.0.1:8765`, on the laptop itself:
the picture, the pad's position, the filter's output and what the filter did with each report, live. Any key
asks what went wrong and saves the last minute of touching as a recording. `tpfilter show FILE.pk > page.html`
makes the same page for a recording, to go through it report by report.

## For developers

Go, standard library only, except the tray icon (`fyne.io/systray`, pure Go, talks D-Bus). `go build` gives
one static program. `go test` runs the filter on every recording in `recordings/` and checks the requirements.

| File | What it is |
|---|---|
| `pad.go`, `recording.go` | The packets, and recordings of them (`recordings/*.pk`: one packet per line, what is true about it in the header). |
| `estimate.go`, `motion.go`, `glide.go` | The filter: touch, finger count, position. No system calls, so it runs the same on the pad and on recordings. |
| `calibration.go`, `calibrate*.go` | Measuring the numbers from recordings, and the guided recording. |
| `measure.go`, `requirements_test.go` | What the virtual pad does with a recording, as numbers, and the requirement checks. |
| `tap_linux.go`, `run_linux.go`, `evdev_linux.go` | The running program: the pad's bytes, the virtual pad, the modes. |
| `lab*.go`, `lab.html`, `inspect_test.go` | The lab page, and a report-by-report print of a recording (`REC=drift45 go test -run TestInspect -v`). |
| `tray_linux.go`, `install_linux.go` | The tray icon, and `install` / `uninstall`. |
| `extras/` | My own laptop's Xorg settings, and a libinput quirk. |

Tested on one laptop: Linux Mint 22.3, Xorg, libinput 1.25, kernel 7.0.
