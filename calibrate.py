#!/usr/bin/python3
"""First-time calibration of the touchpad filter. Run on the laptop, as root, with the desktop open:

    sudo python3 calibrate.py                    # all 10 tasks, about 5 minutes
    sudo python3 calibrate.py --only near,taps   # do some tasks again
    sudo python3 calibrate.py --train-only # learn again from the recordings already made

It shows each task fullscreen and waits: press SPACE when you have read it, the screen turns GREEN, and the
recording starts when you touch the pad (R repeats the task before, Esc stops). It records the raw pad for
each task into /var/lib/tpfilter/captures, learns the model from all recordings found there, writes
/etc/tpfilter/calibration.json and restarts the filter, which reads that file at start. Then it opens
/var/lib/tpfilter/report.html: heatmaps and curves of what it found.
The filter is stopped while this runs, and the pad does not move the pointer: use the keyboard."""
import argparse, os, pwd, subprocess, sys, time, select
HERE = os.path.dirname(os.path.realpath(__file__))       # realpath: it is started through a symlink
# Each task records one kind of use that the learning step needs. name, seconds, what to do, details.
TASKS = [
 ("one_normal", 45, "ONE finger, as in everyday use: move over the WHOLE pad", "Slow zigzag lines, out to all four edges and into all corners. Do not lift."),
 ("one_light", 35, "ONE finger, VERY LIGHT touch: move over the WHOLE pad", "Barely touch it, with the fingertip only: as light as you would ever use the pad. All edges and corners. Do not lift."),
 ("near", 35, "NEAR but not touching: slide ONE finger on thin cardboard that lies on the pad",
  "Cardboard about 1 mm thick (like a cereal box), or one sheet of paper folded 3 times (8 layers). Lay it on the pad and slide your finger on it with NORMAL pressure, as if it were the pad. Cover the whole pad."),
 ("one_strokes", 25, "ONE finger: short strokes", "Stroke, lift, put down again. Again and again, in different places."),
 ("taps", 25, "ONE finger: tap each time the screen says TAP", "Light, normal taps. Each one in a different place: top, bottom, left, right, corners, middle."),
 ("two_still", 27, "TWO fingers: put them down and hold COMPLETELY still, then lift. The screen counts for you.",
  "Each time in a different place. Sometimes the fingers side by side, sometimes one above the other."),
 ("two_slow", 30, "TWO fingers: scroll SLOWLY up and down, in different places", "Left side, middle, right side. Keep BOTH fingers on the pad the whole time."),
 ("two_side", 20, "TWO fingers: scroll LEFT and RIGHT, slowly", "Keep BOTH fingers on the pad the whole time. Do NOT lift."),
 ("two_fast", 24, "TWO fingers: one FAST swipe each time the screen says so", "Lift both fingers after each swipe."),
 ("one_then_two", 24, "ONE finger keeps moving all the time. A SECOND finger comes and goes when the screen says so.", "The first finger never lifts and never stops."),
]

# Guided tasks: the screen says what to do right now and counts the seconds. (text, seconds), repeated.
# The text of each step is also written into the recording ("#phase <time> <text>"), so the learning step
# knows what the fingers were doing at each moment.
GUIDE = {
 "taps": [("TAP", 0.3), ("", 0.5)],
 "two_still": [("PUT DOWN two fingers SIDE BY SIDE. Hold still", 3), ("LIFT. Go to another place", 1.5),
               ("PUT DOWN two fingers ONE ABOVE THE OTHER. Hold still", 3), ("LIFT. Go to another place", 1.5)],
 "two_fast": [("SWIPE UP", 0.9), ("lift", 0.6), ("SWIPE DOWN", 0.9), ("lift", 0.6),
              ("SWIPE LEFT", 0.9), ("lift", 0.6), ("SWIPE RIGHT", 0.9), ("lift", 0.6)],
 "one_then_two": [("ONE finger. Keep moving", 3), ("ADD the second finger. Keep moving", 3)],
}

# Tasks that should reach every part of the pad: the screen shows a live map of the pad, drawn over the
# full range the pad reports (grey = not visited yet, yellow = a little, green = enough). It is a guide
# only. Cells that no finger can reach stay grey.
COVER = {"one_normal", "one_light", "near", "taps", "two_still", "two_slow"}
GX, GY, ENOUGH = 10, 7, 6

def desktop_user(name):
    if name: return pwd.getpwnam(name)
    if os.environ.get("SUDO_USER") and os.environ["SUDO_USER"] != "root": return pwd.getpwnam(os.environ["SUDO_USER"])
    for d in sorted(os.listdir("/run/user")):                     # whoever has a login session
        if d.isdigit() and int(d) >= 1000: return pwd.getpwuid(int(d))
    sys.exit("no desktop user found: use --user NAME")

def record(steps, capdir, user, name=None, only=None):
    import evdev_lite as evdev
    sys.path.insert(0, HERE)
    os.makedirs(capdir, exist_ok=True); os.makedirs("/tmp/tpcap", exist_ok=True); os.chmod("/tmp/tpcap", 0o755)
    def show(colour, big, small=""):
        with open("/tmp/tpcap/step.tmp", "w") as f: f.write("%s\n%s\n%s" % (colour, big, small))
        os.replace("/tmp/tpcap/step.tmp", "/tmp/tpcap/step.txt")
    os.makedirs("/tmp/tpcap/in", exist_ok=True); os.chown("/tmp/tpcap/in", user.pw_uid, user.pw_gid)
    def wait_key(timeout=None):
        """the key the window reported: 'go', 'redo' or 'quit' (only these words are accepted)"""
        t0 = time.monotonic()
        while True:
            try:
                with open("/tmp/tpcap/in/key") as f: k = f.read(8).strip()
                os.remove("/tmp/tpcap/in/key")
                if k in ("go", "redo", "quit"): return k
            except OSError: pass
            if timeout is not None and time.monotonic() - t0 >= timeout: return None
            if win.poll() is not None: return "quit"          # the window was closed
            time.sleep(0.05)
    show("", "Touchpad calibration", "Get ready ...")
    subprocess.run(["install", "-m", "755", os.path.join(HERE, "calibrate_show.py"), "/tmp/tpcap/show.py"], check=True)
    env = ["env", "DISPLAY=:0", "XAUTHORITY=%s/.Xauthority" % user.pw_dir, "XDG_RUNTIME_DIR=/run/user/%d" % user.pw_uid]
    win = subprocess.Popen(["sudo", "-u", user.pw_name] + env + ["python3", "/tmp/tpcap/show.py"],
                           stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    subprocess.run(["systemctl", "stop", "tpfilter"]); time.sleep(1)
    try:
        import tpfilter
        dev = tpfilter.find(name)
        if dev is None: sys.exit("no touchpad found (use --device NAME; see: libinput list-devices)")
        print("touchpad:", dev.name, flush=True)
        dev.grab()      # the pad belongs to the calibration now: it does not move the pointer or click on the desktop
        ac = open("/sys/class/power_supply/AC/online").read().strip() if os.path.exists("/sys/class/power_supply/AC/online") else "?"
        show("", "Touchpad calibration: %d short tasks" % len(steps),
             "You need:\n- the charger plugged in (that is when the pad is at its worst)\n"
             "- a piece of thin cardboard, about 1 mm, like a cereal box. Or one sheet of paper folded 3 times.\n\n"
             "Use the pad as you do every day: same fingers, same pressure. Each task tells you if it wants something else.\n"
             "Each task waits for you. Nothing is recorded until you touch the pad.\n\nPress SPACE to begin.   Esc = stop.")
        if wait_key() == "quit": raise KeyboardInterrupt
        # only for a pad whose surface is the button: pressing it shakes the finger
        if evdev.ecodes.INPUT_PROP_BUTTONPAD in dev.input_props() and not only:
            steps = steps + [("click", 15, "ONE finger resting on the pad: press the pad down to click, once per second", "The finger tries to stay in one place.")]
        ai = dict(dev.capabilities(absinfo=True)[3]); rng = (ai[0].min, ai[0].max, ai[1].min, ai[1].max)   # as the pad reports it
        i = 0
        while i < len(steps):
            name, secs, big, small = steps[i]
            # 1) the instruction stays on screen until the person is ready
            hint = "Press SPACE when you have read this. The screen turns GREEN,\nand the recording starts when you touch the pad."
            if i > 0: hint += "\n(R = do the task before this one again.  Esc = stop the calibration)"
            show("", "Task %d of %d:  %s" % (i + 1, len(steps), big), small + "\n\n" + hint)
            k = wait_key()
            if k == "quit": raise KeyboardInterrupt
            if k == "redo" and i > 0: i -= 1; continue
            while dev.read_one() is not None: pass           # drop what came in before the start
            # 2) the clock starts when the finger reaches the pad (for the hover task: comes near it)
            show("green", "GO:  " + big, small + "\n\nThe %d seconds start when you touch the pad." % secs)
            cover = name in COVER; cells = [0] * (GX * GY); px = py = pz = 0; touching = False
            def cov_line():
                if not cover: return ""
                fx = (px - rng[0]) / max(1, rng[1] - rng[0]) if touching and pz > 0 else -1
                fy = (py - rng[2]) / max(1, rng[3] - rng[2]) if touching and pz > 0 else -1
                return "\n@cov %d %d %s %.3f %.3f" % (GX, GY, "".join("0" if c == 0 else "1" if c < ENOUGH else "2" for c in cells), fx, fy)
            if cover: show("green", "GO:  " + big, small + "\nThe map shows where you have been. Grey = not visited yet. Visit every area you can reach.\nIt starts when you touch the pad. Press SPACE when you are done." + cov_line())
            select.select([dev.fd], [], [])
            t0 = time.monotonic(); n = 0; phase = -1; again = False
            with open(os.path.join(capdir, name + ".csv"), "w") as f:
                f.write("# step=%s ac=%s secs=%d range=%d,%d,%d,%d\n" % ((name, ac, secs) + rng))
                while True:
                    left = secs - (time.monotonic() - t0)
                    if left <= 0: break
                    k_ = wait_key(0)                         # SPACE = I am done with this task; R = start it again
                    if k_ == "quit": raise KeyboardInterrupt
                    if k_ == "redo": again = True; break
                    if k_ == "go" and time.monotonic() - t0 > 2: break
                    guide = GUIDE.get(name)
                    if guide:
                        # which step of the cycle are we in, and how long is left of it
                        e_ = (time.monotonic() - t0) % sum(d for _, d in guide); k = 0
                        while e_ >= guide[k][1]: e_ -= guide[k][1]; k += 1
                        if k != phase:
                            phase = k; f.write("#phase %.6f %s\n" % (time.time(), guide[k][0] or "-"))
                        count = "   %d" % int(guide[k][1] - e_ + 1) if guide[k][1] >= 2 else ""
                        show("green" if guide[k][0] else "", guide[k][0] + count, big + "\n" + small + "\n%d seconds left.   SPACE = I am done.   R = start this task again." % int(left + 1) + cov_line())
                    else: show("green", "RECORDING:  " + big, small + "\n%d seconds left.   SPACE = I am done.   R = start this task again." % int(left + 1) + cov_line())
                    r, _, _ = select.select([dev.fd], [], [], 0.05)
                    if r:
                        for ev in dev.read():
                            f.write("%.6f,%d,%d,%d\n" % (ev.timestamp(), ev.type, ev.code, ev.value)); n += 1
                            if ev.type == 3 and ev.code == 0: px = ev.value
                            elif ev.type == 3 and ev.code == 1: py = ev.value
                            elif ev.type == 3 and ev.code == 24: pz = ev.value
                            elif ev.type == 1 and ev.code == 330: touching = bool(ev.value)
                            elif ev.type == 0 and ev.code == 0 and touching and pz > 0:
                                cells[max(0, min(GY - 1, (py - rng[2]) * GY // max(1, rng[3] - rng[2] + 1))) * GX + max(0, min(GX - 1, (px - rng[0]) * GX // max(1, rng[1] - rng[0] + 1)))] += 1
            if again: continue
            print("recorded %-14s %6d events" % (name, n), flush=True)
            show("red", "STOP", "Task %d of %d is done. Take your hand off the pad." % (i + 1, len(steps))); time.sleep(1.5)
            wait_key(0)                                       # forget keys pressed during the task
            i += 1
        show("", "Done. Thank you!", "Learning from the recordings ..."); time.sleep(2)
    finally:
        show("quit", ""); time.sleep(0.5); win.terminate()

if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--only", help="only these tasks, by name and separated by commas (for example: near,two_side)")
    ap.add_argument("--dir", default="/var/lib/tpfilter/captures")
    ap.add_argument("--out", default="/etc/tpfilter/calibration.json")
    ap.add_argument("--user", help="the desktop user (default: the one who ran sudo)")
    ap.add_argument("--device", help="name of the touchpad (default: the first touchpad found)")
    ap.add_argument("--train-only", action="store_true")
    ap.add_argument("--no-open", action="store_true", help="do not open the report in the browser")
    a = ap.parse_args()
    if os.geteuid() != 0: sys.exit("run this as root (sudo)")
    restarted = False
    try:
      try:
          if not a.train_only:
              steps = [t for t in TASKS if not a.only or t[0] in a.only.split(",")]
              record(steps, a.dir, desktop_user(a.user), a.device, a.only)
          sys.path.insert(0, os.path.join(HERE, "analysis"))
          import train
          cal = train.calibrate(a.dir)
          os.makedirs(os.path.dirname(a.out), exist_ok=True)
          import json
          with open(a.out, "w") as f: json.dump(cal, f, indent=1)
          print("wrote", a.out)
          # a page that shows what was found: heatmaps of the pad, curves, the model at work
          import report
          rep_path = os.path.join(os.path.dirname(a.dir.rstrip("/")), "report.html")
          cal["active"] = True       # for the report's first line
          report.write(a.dir, cal, rep_path); os.chmod(rep_path, 0o644)
          print("wrote", rep_path)
          # the new calibration is used from now on: restart the filter, check that it runs, and say so
          subprocess.run(["systemctl", "restart", "tpfilter"]); time.sleep(2)
          ok = subprocess.run(["systemctl", "is-active", "--quiet", "tpfilter"]).returncode == 0
          print("the filter is running with the new calibration" if ok else "the filter did NOT start: journalctl -u tpfilter -n 20")
          restarted = True
          if not a.no_open:
              u = desktop_user(a.user)
              uenv = ["sudo", "-u", u.pw_name, "env", "DISPLAY=:0", "XAUTHORITY=%s/.Xauthority" % u.pw_dir,
                      "XDG_RUNTIME_DIR=/run/user/%d" % u.pw_uid, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus" % u.pw_uid]
              subprocess.run(uenv + ["notify-send", "-t", "15000", "Touchpad calibration finished" if ok else "Touchpad calibration: problem",
                                     "The filter is running with the new calibration." if ok else "The filter did not start."],
                             stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
              subprocess.Popen(["sudo", "-u", u.pw_name, "env", "DISPLAY=:0", "XAUTHORITY=%s/.Xauthority" % u.pw_dir,
                                "XDG_RUNTIME_DIR=/run/user/%d" % u.pw_uid, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus" % u.pw_uid,
                                "xdg-open", rep_path], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
      except KeyboardInterrupt: print("stopped: nothing was learned, the old calibration stays")
    finally:
        if not restarted: subprocess.run(["systemctl", "restart", "tpfilter"])
