#!/usr/bin/python3
"""First-time calibration of the touchpad filter. Run on the laptop, as root, with the desktop open:

    sudo python3 calibrate.py              # all tasks, about 8 minutes
    sudo python3 calibrate.py --set area   # only the whole-pad tasks
    sudo python3 calibrate.py --train-only # learn again from the recordings already made

It shows each task fullscreen and waits: press SPACE when you have read it, the screen turns GREEN, and the
recording starts when you touch the pad (R repeats the task before, Esc stops). It records the raw pad for
each task into /var/lib/tpfilter/captures, learns the model from all recordings found there, writes
/etc/tpfilter/calibration.json and restarts the filter, which reads that file at start. Then it opens
/var/lib/tpfilter/report.html: heatmaps and curves of what it found.
The filter is stopped while this runs, so the pointer acts strange during the recording."""
import argparse, os, pwd, subprocess, sys, time, select
HERE = os.path.dirname(os.path.abspath(__file__))
SETS = {
 "basic": [
  ("one_move", 25, "ONE finger: move it around ALL the time, all over the pad", "Press as you do in everyday use. Never lift the finger."),
  ("one_strokes", 25, "ONE finger: short strokes", "Stroke, lift, put down again. Again and again."),
  ("hover", 20, "NEAR but not touching: slide ONE finger on thin cardboard that lies on the pad",
   "Cardboard about 1 mm thick (like a cereal box), or one sheet of paper folded 3 times (8 layers). Lay it on the pad and slide your finger on it with NORMAL pressure, as if it were the pad. Move around the middle."),
  ("taps", 15, "ONE finger: tap about once per second", "Light, normal taps. In different places."),
  ("two_still", 15, "TWO fingers: put them down and hold COMPLETELY still", "Do not move at all."),
  ("two_slow", 20, "TWO fingers: scroll SLOWLY up and down", "Do not lift the fingers."),
  ("two_fast", 20, "TWO fingers: FAST swipes up and down", "Lift both fingers after each swipe."),
  ("two_side", 15, "TWO fingers: scroll LEFT and RIGHT", "Do not lift the fingers."),
  ("one_then_two", 20, "ONE finger moving. Add a SECOND finger for 2 seconds, lift it. Repeat.", "The first finger never lifts and keeps moving."),
  ("click", 15, "ONE finger resting on the pad. Press the LEFT touchpad button once per second", "The resting finger tries to stay still."),
 ],
 "area": [
  ("area_normal", 45, "ONE finger, NORMAL pressure: colour in the WHOLE pad", "Slow zigzag lines. Go right up to ALL four edges and into ALL corners. Do not lift."),
  ("area_light", 35, "ONE finger, VERY LIGHT touch: colour in the WHOLE pad again", "As light as you would ever use it. All edges and corners. Do not lift."),
  ("area_hover", 35, "NEAR but not touching, WHOLE pad: slide ONE finger on the thin cardboard",
   "The same 1 mm cardboard (or paper folded 3 times) on the pad, NORMAL finger pressure. Slow zigzag over the whole pad, all edges and corners."),
  ("area_taps", 30, "ONE finger: TAP all over the pad", "Top, bottom, left, right, corners, middle. About 2 taps per second."),
  ("area_two", 35, "TWO fingers: scroll up and down in DIFFERENT places", "Left side, middle, right side, near the top, near the bottom. Do not lift."),
  ("two_side", 25, "TWO fingers: scroll LEFT and RIGHT, slowly", "Keep BOTH fingers on the pad the whole time. Do NOT lift."),
  ("two_side_fast", 20, "TWO fingers: FAST swipes LEFT and RIGHT", "Lift both fingers after each swipe."),
 ],
}

# Tasks that must reach every part of the pad: the screen shows a live map of the pad (grey = not visited yet,
# yellow = a little, green = enough), and the task goes on until 90 % is green, at most 3 times its time.
COVER = {"one_move", "area_normal", "area_light", "area_hover", "area_taps", "area_two"}
GX, GY, ENOUGH = 10, 7, 6

def desktop_user(name):
    if name: return pwd.getpwnam(name)
    if os.environ.get("SUDO_USER") and os.environ["SUDO_USER"] != "root": return pwd.getpwnam(os.environ["SUDO_USER"])
    for d in sorted(os.listdir("/run/user")):                     # whoever has a login session
        if d.isdigit() and int(d) >= 1000: return pwd.getpwuid(int(d))
    sys.exit("no desktop user found: use --user NAME")

def record(steps, capdir, user, name=None):
    import evdev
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
        ac = open("/sys/class/power_supply/AC/online").read().strip() if os.path.exists("/sys/class/power_supply/AC/online") else "?"
        show("", "Touchpad calibration: %d short tasks" % len(steps),
             "You need:\n- the charger plugged in (that is when the pad is at its worst)\n"
             "- a piece of thin cardboard, about 1 mm, like a cereal box. Or one sheet of paper folded 3 times.\n\n"
             "Use the pad as you do every day: same fingers, same pressure. Each task tells you if it wants something else.\n"
             "Each task waits for you. Nothing is recorded until you touch the pad.\n\nPress SPACE to begin.   Esc = stop.")
        if wait_key() == "quit": raise KeyboardInterrupt
        # How far a finger really reaches is learned on the way, from every position seen so far (a pad can
        # claim a larger range than a finger can reach; then the map could never turn green).
        seen_pts = []           # touching positions of all tasks of this run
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
            cover = name in COVER; cells = [0] * (GX * GY); px = py = pz = 0; touching = False; pts = []
            def cov_line():
                # the map is redrawn from the points: when the finger reaches further out, the map grows
                if not cover: return ""
                allp = seen_pts + pts
                if len(allp) < 20: return "\n@cov %d %d %s" % (GX, GY, "0" * (GX * GY))
                xs = sorted(p[0] for p in allp); ys = sorted(p[1] for p in allp); q = lambda v, f: v[int(f * (len(v) - 1))]
                x0, x1, y0, y1 = q(xs, 0.005), q(xs, 0.995), q(ys, 0.005), q(ys, 0.995)
                for k in range(len(cells)): cells[k] = 0
                for x, y in pts:
                    cells[max(0, min(GY - 1, (y - y0) * GY // max(1, y1 - y0))) * GX + max(0, min(GX - 1, (x - x0) * GX // max(1, x1 - x0)))] += 1
                return "\n@cov %d %d %s" % (GX, GY, "".join("0" if c == 0 else "1" if c < ENOUGH else "2" for c in cells))
            if cover: show("green", "GO:  " + big, small + "\n\nGrey = not visited yet. Go right out to the edges: the map grows with how far you reach. Make it all green.\nIt starts when you touch the pad." + cov_line())
            select.select([dev.fd], [], [])
            t0 = time.monotonic(); n = 0
            with open(os.path.join(capdir, name + ".csv"), "w") as f:
                f.write("# step=%s ac=%s secs=%d\n" % (name, ac, secs))
                while True:
                    left = secs - (time.monotonic() - t0)
                    done = 100 * sum(c >= ENOUGH for c in cells) // len(cells)
                    if left <= 0 and (not cover or done >= 90 or left <= -2 * secs): break
                    if cover:
                        note = "%d seconds left" % int(left + 1) if left > 0 else "Time is up, but the map is not green yet: fill the grey and yellow areas"
                        show("green", "RECORDING:  " + big, small + "\n%d %% of the pad covered.  %s" % (done, note) + cov_line())
                    else: show("green", "RECORDING:  " + big, small + "\n\n%d seconds left" % int(left + 1))
                    r, _, _ = select.select([dev.fd], [], [], 0.2)
                    if r:
                        for ev in dev.read():
                            f.write("%.6f,%d,%d,%d\n" % (ev.timestamp(), ev.type, ev.code, ev.value)); n += 1
                            if ev.type == 3 and ev.code == 0: px = ev.value
                            elif ev.type == 3 and ev.code == 1: py = ev.value
                            elif ev.type == 3 and ev.code == 24: pz = ev.value
                            elif ev.type == 1 and ev.code == 330: touching = bool(ev.value)
                            elif ev.type == 0 and ev.code == 0 and touching and pz > 0 and (px or py): pts.append((px, py))
            print("recorded %-14s %6d events" % (name, n), flush=True)
            seen_pts += pts[::3]
            show("red", "STOP", "Task %d of %d is done. Take your hand off the pad." % (i + 1, len(steps))); time.sleep(1.5)
            wait_key(0)                                       # forget keys pressed during the task
            i += 1
        show("", "Done. Thank you!", "Learning from the recordings ..."); time.sleep(2)
    finally:
        show("quit", ""); time.sleep(0.5); win.terminate()

if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--set", choices=["all", "basic", "area"], default="all")
    ap.add_argument("--dir", default="/var/lib/tpfilter/captures")
    ap.add_argument("--out", default="/etc/tpfilter/calibration.json")
    ap.add_argument("--user", help="the desktop user (default: the one who ran sudo)")
    ap.add_argument("--device", help="name of the touchpad (default: the first touchpad found)")
    ap.add_argument("--train-only", action="store_true")
    ap.add_argument("--no-open", action="store_true", help="do not open the report in the browser")
    a = ap.parse_args()
    if os.geteuid() != 0: sys.exit("run this as root (sudo)")
    try:
      try:
          if not a.train_only:
              steps = SETS["basic"] + SETS["area"] if a.set == "all" else SETS[a.set]
              seen = {}                                   # a later task with the same name replaces the earlier one
              for s in steps: seen[s[0]] = s
              record(list(seen.values()), a.dir, desktop_user(a.user), a.device)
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
          report.write(a.dir, cal, rep_path); os.chmod(rep_path, 0o644)
          print("wrote", rep_path)
          if not a.no_open:
              u = desktop_user(a.user)
              subprocess.Popen(["sudo", "-u", u.pw_name, "env", "DISPLAY=:0", "XAUTHORITY=%s/.Xauthority" % u.pw_dir,
                                "XDG_RUNTIME_DIR=/run/user/%d" % u.pw_uid, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus" % u.pw_uid,
                                "xdg-open", rep_path], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
      except KeyboardInterrupt: print("stopped: nothing was learned, the old calibration stays")
    finally:
        subprocess.run(["systemctl", "restart", "tpfilter"])
