#!/usr/bin/python3
"""Touchpad noise filter for the Sony VAIO VPCEH (ALPS GlidePoint, PS/2, ALPS protocol v3).

Why: on the charger, the pad reports ghost 2nd/3rd fingers for 20-40 ms (about 3 per second), a hovering
finger already counts as a touch, the point drifts while a finger lifts, and with two fingers the pad gives
one noisy position only ~34 times per second. libinput takes all of that at face value: the pointer freezes
or jumps, taps become right clicks, and scrolling trembles.

What: grab the real pad, and offer a clean virtual pad ("ALPS GlidePoint filtered") to the desktop:
  - touch is decided from pressure (hover is ignored),
  - a finger-count change must be stable, and a second finger must stay in one place (ghosts jump around),
  - the pointer is held still while a finger lands or lifts, while 2 fingers become 1, and around a click,
  - position jumps after data gaps and jumps to "the other finger" are absorbed,
  - late reports are filled in with predicted positions,
  - two-finger scrolling: spike rejection, direction lock, acceleration and momentum.
Multi-touch slot data (unreliable on this pad) is not passed on; two-finger scrolling still works, because
libinput scrolls on BTN_TOOL_DOUBLETAP + the one position.
If this program stops, the grab ends and the real pad works again as before.
"""
import sys, time, select, math
import evdev
from evdev import ecodes as e, UInput, AbsInfo

SRC_NAME = "AlpsPS/2 ALPS GlidePoint"
OUT_NAME = "ALPS GlidePoint filtered"
DEBOUNCE = 0.10      # s a finger-count change must last (2 -> 1)
DEBOUNCE_UP = 0.065  # s for 1 -> 2 (the second finger must also be steady, see S1_SPREAD)
P_DOWN, P_UP = 95, 90  # pressure (0-127): a touch starts at 95 and ends below 90. A hovering finger gives
                     # 8-20, a resting one 105-125; while lifting, pressure fades 100 -> 75 and the point drifts.
# Two fingers (measured 2026-11-28, fingers held still): the pad gives only ~34 positions per second, each
# +-5 units of noise, spikes of ~50, and now and then it reports the OTHER finger (a jump of 400-500 units).
S1_SPREAD = 320      # a REAL second finger is reported at a steady place (the pad's coarse grid, steps of ~140).
                     # A ghost jumps all over the pad. So 1 -> 2 fingers also needs: second-finger positions
                     # of the whole debounce time lie within this many units of each other, in at least 3 frames.
JUMP2 = 300          # with two fingers, a one-frame move this big is the pad switching fingers, not a move
SPIKE2 = 40          # a sudden step this big after a quiet frame is checked against the next frame (a spike
                     # goes back, a real move goes on). Steady fast scrolling is passed on at once: no lag.
PREDICT = 0.035      # s: between two real positions (the pad sends only ~34 per second with two fingers) the
                     # filter sends predicted ones every 10 ms, from the current speed, at most this far ahead
ONE_LATE = 0.014     # s: with one finger the pad normally reports every 10 ms; later than this = fill in
ONE_MIN = 300        # units/s: slower than this is "still", no prediction
PREDICT_MIN = 12     # units per frame: slower than this is "still", no prediction (else noise would tremble)
# Mac-style scrolling:
#  - acceleration: slow fingers scroll slowly and exactly, a fast swipe scrolls much farther than the fingers move
ACC_SLOW, ACC_FAST = 0.6, 3.0     # scroll gain at slow and at fast finger speed
ACC_V0, ACC_V1 = 15.0, 300.0      # finger speed (mm/s) where the gain starts to rise / reaches ACC_FAST
ACC_EXP = 1.3
#  - momentum: after a fast swipe the page glides on and slows down; a new touch stops it
COAST_START = 500    # output units/s needed at lift to start gliding
COAST_STOP = 60      # glide ends below this speed
COAST_TAU = 0.35     # s: the glide speed falls to 37 % in this time
OUT_PAD = 6000       # the virtual pad is this much larger on every side, so a glide never hits its edge
UNITS_MM = 29.0      # pad units per mm
# Three methods taken from Chrome OS's touchpad library (libgestures):
LAND = 0.08          # s after a touch starts in which a fast pressure RISE also holds the pointer (finger still landing)
CLICK_HOLD = 0.075   # s to hold the pointer around a button press or release (the press shakes the finger)
SNAP_DIST = 40       # units (1.4 mm) of two-finger travel before the scroll direction is decided
SNAP_V, SNAP_H = 50, 30   # degrees: within 50 of vertical = only up/down; within 30 of horizontal = only sideways
SETTLE = 0.15        # s to hold the pointer after two fingers became one
P_DOWN2, P_UP2 = 70, 55  # with two fingers people press more lightly, and the pressure moves around more
P_LIFT1, P_LIFT2 = 100, 70  # "lifting" is only checked below this pressure (one finger / two fingers)
P_FALL = 6           # a pressure drop this big in one frame means "lifting": hold the position
GAP = 0.05           # s without data that counts as a dropout
JUMP = 150           # device units: a move this big right after a dropout is not a real move

def find():
    for p in evdev.list_devices():
        d = evdev.InputDevice(p)
        if d.name == SRC_NAME: return d
        d.close()
    return None

def run(src):
    absinfo = dict(src.capabilities(absinfo=True)[e.EV_ABS])
    ax, ay, ap = absinfo[e.ABS_X], absinfo[e.ABS_Y], absinfo[e.ABS_PRESSURE]
    # the kernel gives no resolution for this pad; it is 69 x 50 mm, so tell libinput (units per mm)
    ax = AbsInfo(ax.value, ax.min, ax.max, 0, 0, ax.resolution or round((ax.max - ax.min) / 69))
    ay = AbsInfo(ay.value, ay.min, ay.max, 0, 0, ay.resolution or round((ay.max - ay.min) / 50))
    axo = AbsInfo(ax.value, ax.min - OUT_PAD, ax.max + OUT_PAD, 0, 0, ax.resolution)
    ayo = AbsInfo(ay.value, ay.min - OUT_PAD, ay.max + OUT_PAD, 0, 0, ay.resolution)
    cap = {
        e.EV_KEY: [e.BTN_LEFT, e.BTN_RIGHT, e.BTN_MIDDLE, e.BTN_TOUCH, e.BTN_TOOL_FINGER, e.BTN_TOOL_DOUBLETAP],
        e.EV_ABS: [(e.ABS_X, axo), (e.ABS_Y, ayo), (e.ABS_PRESSURE, ap)],
    }
    out = UInput(cap, name=OUT_NAME, vendor=src.info.vendor, product=src.info.product, version=src.info.version,
                 bustype=src.info.bustype, input_props=[e.INPUT_PROP_POINTER])
    src.grab()
    st = dict(x=0, y=0, p=0, touch=0, rawtouch=0, s1=None, n=0, bl=0, br=0, bm=0)   # raw state from the pad
    sent = dict(x=None, y=None, p=None, touch=0, n=0, bl=0, br=0, bm=0)
    offx = offy = 0          # jump compensation, cleared when the finger lifts
    cand_n, cand_t = 0, 0.0  # finger count waiting to become stable
    cand_pts = []            # second-finger positions seen while waiting
    cand = dict(pos=None, undone=False)   # pointer position when the possible second finger appeared
    slot = 0
    last_frame = 0.0
    last_raw = None
    stats = dict(ghosts=0, jumps=0, frames=0, lifts=0, glides=0); stats_t = time.monotonic()
    tools = {e.BTN_TOOL_FINGER: 1, e.BTN_TOOL_DOUBLETAP: 2, e.BTN_TOOL_TRIPLETAP: 3, e.BTN_TOOL_QUADTAP: 4}
    tool_on = {}

    eff = dict(touch=0, lifting=False, prev_p=0, t0=0.0, landing=False, landed=True)
    held = dict(on=False, x=0, y=0, reanchor=False, until=0.0)   # "hold the pointer still" state
    glide = dict(on=False, vx=0.0, vy=0.0, t=0.0, x=0.0, y=0.0, last=0.0)   # momentum after a two-finger swipe
    one = dict(x=0, y=0, t=0.0, v=(0.0, 0.0), pred=None)    # one-finger prediction state
    two = dict(ref=None, out=None, cur=None, axis=None, last=None, pend=None, pstep=0, lock=0, v=(0.0, 0.0), pt=0.0, pred=None, pm=None, trav=(0.0, 0.0), spd=0.0)            # two-finger smoothing state

    def gate(now):
        """The pad says 'touch' for a hovering finger too. Decide from pressure, and spot a lifting finger."""
        many = any(tool_on.get(c) for c in (e.BTN_TOOL_DOUBLETAP, e.BTN_TOOL_TRIPLETAP, e.BTN_TOOL_QUADTAP))
        two_now = many and sent["n"] == 2           # really scrolling: use the lighter two-finger numbers
        p_down, p_up = (P_DOWN2, P_UP2) if two_now else (P_DOWN, P_UP)
        if not st["rawtouch"]: eff["touch"] = 0
        elif not eff["touch"] and st["p"] >= p_down: eff["touch"] = 1; eff["t0"] = now; eff["landing"] = False; eff["landed"] = False
        elif eff["touch"] and st["p"] < p_up: eff["touch"] = 0
        st["touch"] = eff["touch"]
        if not eff["touch"]: eff["lifting"] = False; eff["landing"] = False
        elif not eff["landed"] and now > eff["t0"]:
            # still coming down: pressure keeps rising fast. Done when the rise stops or after LAND seconds.
            if now - eff["t0"] < LAND and st["p"] >= eff["prev_p"] + P_FALL: eff["landing"] = True
            else: eff["landing"] = False; eff["landed"] = True
        if not eff["touch"]: pass
        elif not eff["lifting"] and st["p"] <= eff["prev_p"] - P_FALL and st["p"] < (P_LIFT2 if two_now else P_LIFT1):
            eff["lifting"] = True; stats["lifts"] += 1
        elif eff["lifting"] and st["p"] >= eff["prev_p"]:
            eff["lifting"] = False             # pressure stopped falling: it was not a lift
        eff["prev_p"] = st["p"]

    def emit(now, frame=False):
        nonlocal offx, offy, cand_n, cand_t, last_raw
        gate(now)
        # --- momentum: the page glides on after a fast two-finger swipe ---
        if glide["on"]:
            dt = max(0.0, now - glide["last"]); glide["last"] = now
            glide["x"] += glide["vx"] * dt; glide["y"] += glide["vy"] * dt
            f = math.exp(-dt / COAST_TAU); glide["vx"] *= f; glide["vy"] *= f
            inside = axo.min < glide["x"] < axo.max and ayo.min < glide["y"] < ayo.max
            if st["touch"] or not inside or abs(glide["vx"]) + abs(glide["vy"]) < COAST_STOP:
                # a new touch (or the end of the glide): lift the two virtual fingers
                out.write(e.EV_ABS, e.ABS_PRESSURE, 0); out.write(e.EV_KEY, e.BTN_TOUCH, 0)
                out.write(e.EV_KEY, e.BTN_TOOL_DOUBLETAP, 0); out.syn()
                sent.update(touch=0, n=0, p=0); glide["on"] = False; two.update(ref=None, cur=None)
                eff["touch"] = 0; st["touch"] = 0     # a new touch starts cleanly on the next frame
                return
            gx, gy = int(round(glide["x"])), int(round(glide["y"]))
            if gx != sent["x"]: out.write(e.EV_ABS, e.ABS_X, gx)
            if gy != sent["y"]: out.write(e.EV_ABS, e.ABS_Y, gy)
            if (gx, gy) != (sent["x"], sent["y"]): out.syn(); sent["x"], sent["y"] = gx, gy
            return
        if (not st["touch"] and sent["touch"] and sent["n"] == 2 and now - glide["t"] < 0.15
                and abs(glide["vx"]) + abs(glide["vy"]) >= COAST_START and not (st["bl"] or st["br"] or st["bm"])):
            glide.update(on=True, x=float(sent["x"]), y=float(sent["y"]), last=now); stats["glides"] += 1
            offx = offy = 0; held["on"] = False; held["until"] = 0.0; cand_n = 0
            return
        raw_n = max([n for c, n in tools.items() if tool_on.get(c)] or [0])
        raw_n = max(1, min(raw_n, 2)) if st["touch"] else 0  # 3+ fingers are ghosts on this pad: treat as 2
        # --- finger count debounce ---
        n = sent["n"]; changed = False; undo = None
        if not st["touch"]:
            n = 0; cand_n = 0
        elif sent["n"] == 0:
            n = 1                                             # first contact is always one finger
            cand_n, cand_t = raw_n, now
        elif raw_n != sent["n"]:
            if raw_n != cand_n:
                cand_n, cand_t = raw_n, now; cand_pts.clear()
                cand.update(pos=(sent["x"], sent["y"]) if sent["x"] is not None else None, undone=False)
            elif now - cand_t >= (DEBOUNCE_UP if raw_n == 2 else DEBOUNCE):
                pts = cand_pts
                steady = len(pts) >= 3 and max(abs(a[0] - pts[0][0]) + abs(a[1] - pts[0][1]) for a in pts) <= S1_SPREAD
                if raw_n == 2 and not steady:
                    cand_t = now; cand_pts.clear(); stats["ghosts"] += 1     # a long ghost: keep waiting
                elif raw_n == 2 and not cand["undone"] and cand["pos"]:
                    # a real second finger. The pointer moved a little while the filter was still checking:
                    # first put it back where it was when the second finger came (one frame), then switch.
                    undo = cand["pos"]; cand["undone"] = True
                else: n = raw_n; changed = True
        else:
            if cand_n != sent["n"] and cand_n != 0: stats["ghosts"] += 1
            cand_n = raw_n
        if st["touch"] and frame and raw_n == 2 and st["s1"]: cand_pts.append(st["s1"])
        # hold only while 2 fingers may become 1 (the position then jumps to the finger that is left).
        # NOT while 1 may become 2: that is nearly always a ghost, and holding made the pointer stutter.
        pending = bool(st["touch"]) and sent["n"] == 2 and raw_n != n
        # --- dropout jump compensation ---
        if st["touch"] and sent["touch"] and last_raw is not None:
            dx, dy = st["x"] - last_raw[0], st["y"] - last_raw[1]
            if (now - last_raw[2] > GAP and abs(dx) + abs(dy) > JUMP) or (sent["n"] == 2 and abs(dx) + abs(dy) > JUMP2):
                offx -= dx; offy -= dy; stats["jumps"] += 1
        if not st["touch"]: offx = offy = 0; held["on"] = False; held["until"] = 0.0
        last_raw = (st["x"], st["y"], now) if st["touch"] else None
        # --- hold the pointer still while the data cannot be trusted ---
        #  - a finger is lifting (pressure falls fast): the point drifts,
        #  - the finger count is changing (ghost, or a finger of a two-finger gesture went up first):
        #    the pad's one position jumps between "middle of both fingers" and "the finger that is left",
        #  - shortly after 2 fingers became 1: the last finger is most likely on its way up too.
        if changed:
            held["reanchor"] = True
            if sent["n"] == 2 and n == 1: held["until"] = now + SETTLE
        if st["touch"] and (st["bl"], st["br"], st["bm"]) != (sent["bl"], sent["br"], sent["bm"]):
            held["until"] = max(held["until"], now + CLICK_HOLD)
        want = bool(st["touch"]) and sent["touch"] and sent["x"] is not None and (
            eff["lifting"] or eff["landing"] or pending or now < held["until"])
        if want and not held["on"]:
            held.update(on=True, x=sent["x"], y=sent["y"], reanchor=held["reanchor"] and changed)
        if held["on"] and (eff["lifting"] or eff["landing"] or now < held["until"]): held["reanchor"] = True
        if held["on"] and not want:
            # a ghost that went away: just go on (the few ms of real movement catch up, nobody sees it).
            # anything else: go on from the held position, so the pointer does not jump.
            if held["reanchor"] and st["touch"]: offx, offy = held["x"] - st["x"], held["y"] - st["y"]
            held["on"] = False; held["reanchor"] = False
        x = min(axo.max, max(axo.min, st["x"] + offx)); y = min(ayo.max, max(ayo.min, st["y"] + offy))
        if held["on"]: x, y = held["x"], held["y"]
        # --- one finger: when the pad's reports come late (ghost packets halve its rate), fill the gap ---
        if n == 1 and sent["n"] == 1 and not held["on"] and st["touch"] and sent["touch"]:
            if frame:
                if one["t"] and 0.004 < now - one["t"] < 0.08:
                    dt = now - one["t"]; vx, vy = (x - one["x"]) / dt, (y - one["y"]) / dt
                    one["v"] = (vx, vy) if abs(vx) + abs(vy) >= ONE_MIN else (0.0, 0.0)
                else: one["v"] = (0.0, 0.0)
                one.update(x=x, y=y, t=now)
            elif one["t"] and now - one["t"] > ONE_LATE:
                ahead = min(now - one["t"], PREDICT)
                x = int(round(one["x"] + one["v"][0] * ahead)); y = int(round(one["y"] + one["v"][1] * ahead))
            # do not step back against the direction of travel after a prediction
            if one["pred"] is not None:
                if one["v"][0] and (x - one["pred"][0]) * one["v"][0] < 0: x = one["pred"][0]
                if one["v"][1] and (y - one["pred"][1]) * one["v"][1] < 0: y = one["pred"][1]
            one["pred"] = (x, y)
        else:
            one.update(t=0.0, v=(0.0, 0.0), pred=None)
        if undo is not None and st["touch"]:
            offx += undo[0] - x; offy += undo[1] - y; x, y = undo
            one.update(t=0.0, v=(0.0, 0.0), pred=None)
        # --- two fingers: steady the one position the pad gives, and slow the scroll down a little ---
        if n == 2 and sent["n"] == 2 and not held["on"] and st["touch"]:
            if two["ref"] is None:
                two.update(ref=(x, y), out=(sent["x"], sent["y"]), axis=None, last=None, pend=None, pstep=0, lock=0, v=(0.0, 0.0), pt=0.0, pred=None, pm=None, trav=(0.0, 0.0), spd=0.0)
            if frame:
                # spike gate (no lag in normal use): a big step right after a quiet frame waits one frame
                lx, ly = two["last"] if two["last"] else (x, y)
                step = abs(x - lx) + abs(y - ly); moved = True
                if two["pend"] is not None:
                    px, py = two["pend"]; two["pend"] = None
                    two["pstep"] = step if abs(x - px) + abs(y - py) < step else 0   # move went on / spike went back
                    two["last"] = (x, y)
                elif step > SPIKE2 and two["pstep"] < 15:
                    two["pend"] = (x, y); moved = False
                else:
                    two["pstep"] = step; two["last"] = (x, y)
                # speed for the prediction, from the last two real positions
                if moved:
                    dt = now - two["pt"] if two["pt"] else 0
                    if 0.005 < dt < 0.08 and step >= PREDICT_MIN: two["v"] = ((x - lx) / dt, (y - ly) / dt)
                    else: two["v"] = (0.0, 0.0)
                    if 0.005 < dt < 0.08: two["spd"] = 0.5 * two["spd"] + 0.5 * step / dt
                    else: two["spd"] = 0.0
                    two["pt"] = now
                else: two["v"] = (0.0, 0.0)
            lx, ly = two["last"] if two["last"] else (x, y)
            ahead = min(max(0.0, now - two["pt"]), PREDICT) if two["pt"] else 0.0
            mx, my = lx + two["v"][0] * ahead, ly + two["v"][1] * ahead
            # never step backwards against the current direction (the prediction went a little too far):
            # wait there until the real position catches up
            if two["pred"] is not None:
                if two["v"][0] and (mx - two["pred"][0]) * two["v"][0] < 0: mx = two["pred"][0]
                if two["v"][1] and (my - two["pred"][1]) * two["v"][1] < 0: my = two["pred"][1]
            two["pred"] = (mx, my)
            pmx, pmy = two["pm"] if two["pm"] else (mx, my)
            dx, dy = mx - pmx, my - pmy; two["pm"] = (mx, my)
            two["trav"] = (two["trav"][0] + dx, two["trav"][1] + dy)
            if two["axis"] is None and abs(two["trav"][0]) + abs(two["trav"][1]) >= SNAP_DIST:
                ang = math.degrees(math.atan2(abs(two["trav"][0]), abs(two["trav"][1])))   # 0 = up/down, 90 = sideways
                two["axis"] = "v" if ang <= SNAP_V else ("h" if ang >= 90 - SNAP_H else "free")
            if two["axis"] == "v": dx = 0
            elif two["axis"] == "h": dy = 0
            # acceleration: the gain depends on the finger speed
            mm_s = two["spd"] / UNITS_MM
            k = min(1.0, max(0.0, (mm_s - ACC_V0) / (ACC_V1 - ACC_V0)))
            g = ACC_SLOW + (ACC_FAST - ACC_SLOW) * k ** ACC_EXP
            cx, cy = two["cur"] if two["cur"] else two["out"]
            cx = min(axo.max, max(axo.min, cx + dx * g)); cy = min(ayo.max, max(ayo.min, cy + dy * g))
            two["cur"] = (cx, cy)
            if frame:   # remember the output speed: used for the glide if the fingers lift now
                vx = 0 if two["axis"] == "v" else two["v"][0] * g; vy = 0 if two["axis"] == "h" else two["v"][1] * g
                glide.update(vx=vx, vy=vy, t=now)
            x = int(round(cx)); y = int(round(cy))
        elif n == 2 and held["on"] and two["ref"] is not None:
            two.update(ref=None, cur=None)     # position was held: start again from where the output is
        elif n != 2 and two["ref"] is not None:
            # back to one finger: go on from where the scroll position was, without a jump
            if st["touch"] and sent["x"] is not None and not held["on"]:
                offx, offy = sent["x"] - st["x"], sent["y"] - st["y"]; x, y = sent["x"], sent["y"]
            two.update(ref=None, cur=None)
        # --- write the clean frame ---
        ch = False
        def w(t, c, v, key):
            nonlocal ch
            if sent[key] != v: out.write(t, c, v); ch = True
        if st["touch"]:
            w(e.EV_ABS, e.ABS_X, x, "x"); w(e.EV_ABS, e.ABS_Y, y, "y")
            if sent["x"] != x or sent["y"] != y: sent["x"], sent["y"] = x, y
        w(e.EV_ABS, e.ABS_PRESSURE, st["p"] if st["touch"] else 0, "p"); sent["p"] = st["p"] if st["touch"] else 0
        if sent["touch"] != st["touch"]: out.write(e.EV_KEY, e.BTN_TOUCH, st["touch"]); sent["touch"] = st["touch"]; ch = True
        if sent["n"] != n:
            if sent["n"] in (1, 2): out.write(e.EV_KEY, e.BTN_TOOL_FINGER if sent["n"] == 1 else e.BTN_TOOL_DOUBLETAP, 0)
            if n in (1, 2): out.write(e.EV_KEY, e.BTN_TOOL_FINGER if n == 1 else e.BTN_TOOL_DOUBLETAP, 1)
            sent["n"] = n; ch = True
        for k, c in (("bl", e.BTN_LEFT), ("br", e.BTN_RIGHT), ("bm", e.BTN_MIDDLE)):
            if sent[k] != st[k]: out.write(e.EV_KEY, c, st[k]); sent[k] = st[k]; ch = True
        if ch: out.syn()

    try:
        while True:
            # wake up at least every 20 ms while a finger-count change is pending, so it can become stable
            r, _, _ = select.select([src.fd], [], [], 0.01 if (st["rawtouch"] or glide["on"]) else 5)
            now = time.monotonic()
            if not r:
                if st["rawtouch"] or glide["on"]: emit(now)
            else:
                for ev in src.read():
                    if ev.type == e.EV_ABS:
                        if ev.code == e.ABS_MT_SLOT: slot = ev.value
                        elif ev.code == e.ABS_MT_POSITION_X and slot == 1: st["s1"] = (ev.value, (st["s1"] or (0, 0))[1])
                        elif ev.code == e.ABS_MT_POSITION_Y and slot == 1: st["s1"] = ((st["s1"] or (0, 0))[0], ev.value)
                        elif ev.code == e.ABS_X: st["x"] = ev.value
                        elif ev.code == e.ABS_Y: st["y"] = ev.value
                        elif ev.code == e.ABS_PRESSURE: st["p"] = ev.value
                    elif ev.type == e.EV_KEY:
                        if ev.code == e.BTN_TOUCH: st["rawtouch"] = ev.value
                        elif ev.code in tools: tool_on[ev.code] = ev.value
                        elif ev.code == e.BTN_LEFT: st["bl"] = ev.value
                        elif ev.code == e.BTN_RIGHT: st["br"] = ev.value
                        elif ev.code == e.BTN_MIDDLE: st["bm"] = ev.value
                    elif ev.type == e.EV_SYN and ev.code == e.SYN_REPORT:
                        stats["frames"] += 1; emit(now, True)
            if now - stats_t > 60:
                if stats["frames"]: print("last minute: frames=%(frames)d ghosts_filtered=%(ghosts)d jumps_absorbed=%(jumps)d lifts_held=%(lifts)d glides=%(glides)d" % stats, flush=True)
                stats = dict(ghosts=0, jumps=0, frames=0, lifts=0, glides=0); stats_t = now
    finally:
        try: src.ungrab()
        except Exception: pass
        out.close()

while True:
    d = find()
    if d is None: time.sleep(2); continue
    try: run(d)
    except OSError as ex: print("pad went away (%s); waiting for it to come back" % ex, flush=True); time.sleep(1)
