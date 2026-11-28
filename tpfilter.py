#!/usr/bin/python3
"""Touchpad noise filter for the Sony VAIO VPCEH (ALPS GlidePoint, PS/2, ALPS protocol v3).

Why: on the charger, the pad reports ghost 2nd/3rd fingers for 20-40 ms (about 3 per second), a hovering
finger already counts as a touch, the point drifts while a finger lifts, and with two fingers the pad gives
one noisy position only ~34 times per second. libinput takes all of that at face value: the pointer freezes
or jumps, taps become right clicks, and scrolling trembles.

What: grab the real pad, and offer a clean virtual pad ("<name> filtered") to the desktop:
  - touch is decided from pressure (hover is ignored),
  - the number of fingers comes from a small statistical model learned from recordings (pad count,
    pressure, how the second-finger slot moves), not from the pad's own unreliable count,
  - the pointer is held still while a finger lands or lifts, while 2 fingers become 1, and (only on a pad
    whose surface is the button) around a click,
  - position jumps after data gaps and jumps to "the other finger" are absorbed,
  - late reports are filled in with predicted positions,
  - two-finger scrolling: spike rejection, direction lock, acceleration and momentum.
Multi-touch slot data (unreliable on this pad) is not passed on; two-finger scrolling still works, because
libinput scrolls on BTN_TOOL_DOUBLETAP + the one position.
If this program stops, the grab ends and the real pad works again as before.
"""
import os, sys, time, select, math
import evdev_lite as evdev               # the input interface, standard library only
from evdev_lite import ecodes as e, UInput, AbsInfo

SUFFIX = " filtered"      # the virtual pad is called "<name of the real pad> filtered"
# ---- Numbers that depend on the pad: none are fixed here. load_calibration() fills them from the calibration
# file that calibrate.py makes from recordings of the pad (or from calibration.default.json, my pad). ----
# Finger-count detector: per frame, three clues are added up as log-likelihood ratios "two fingers vs one":
HMM_COUNT = None     # the pad's own count: 1, 2, 3+ (it is wrong ~10 % of the time)
HMM_PB = None        # pressure band limits (with two fingers the pressure saturates)
HMM_PRESS = None     # clue per pressure band
HMM_SLOT = None      # second-finger slot: unchanged, first seen, small step, far jump (ghost)
# Touch from pressure:
P_DOWN = None        # a touch starts at once at this pressure (a near, not touching finger never reaches it) ...
P_SOFT = None        # ... or when it stays at this pressure for T_SOFT (a very light finger)
P_UP = None          # a touch ends when the pressure stays below this for T_UP (a moving finger dips shorter) ...
P_OFF = None         # ... or at once below this
P_DOWN2 = P_UP2 = None     # the same two limits while two fingers scroll (lighter contact)
P_LIFT1 = P_LIFT2 = None   # "lifting" is only checked below this pressure (one finger / two fingers)
P_FALL = None        # a pressure change this big in one frame means the finger is landing or lifting
# ---- Numbers that do not depend on the pad ----
HMM_STAY = 0.995            # chance per frame that the number of fingers stays the same
HMM_HI, HMM_LO = 0.98, 0.05   # decide "two" above HI, back to "one" below LO
HMM_EXIT = 0.15             # s the model must say "one finger" before a two-finger gesture ends
HMM_LP0 = math.log(0.2 / 0.8)   # a new touch starts as "probably one finger"
T_SOFT = 0.10        # s, see P_SOFT
T_UP = 0.06          # s, see P_UP
ROLLBACK = 0.15      # s: at a lift, the pointer is put back to where it was when the pressure began to fall
JUMP2_R = 300          # with two fingers, a one-frame move this big is the pad switching fingers, not a move
SPIKE2_R = 40          # a sudden step this big after a quiet frame is checked against the next frame (a spike
                     # goes back, a real move goes on). Steady fast scrolling is passed on at once: no lag.
PREDICT = 0.035      # s: between two real positions (the pad sends only ~34 per second with two fingers) the
                     # filter sends predicted ones every 10 ms, from the current speed, at most this far ahead
ONE_LATE = 0.014     # s: with one finger the pad normally reports every 10 ms; later than this = fill in
ONE_MIN_R = 300        # units/s: slower than this is "still", no prediction
WEIGHT = 0.045       # s: how far the scroll runs behind the fingers (more = softer and heavier, less = more direct)
V_MIN_R = 150          # units/s (averaged): slower than this is "still", no prediction (else noise would tremble)
# Mac-style scrolling:
#  - acceleration: slow fingers scroll slowly and exactly, a fast swipe scrolls much farther than the fingers move
ACC_SLOW, ACC_FAST = 0.42, 2.1     # scroll gain at slow and at fast finger speed
ACC_V0_R, ACC_V1_R = 435.0, 8700.0   # finger speed (units/s) where the gain starts to rise / reaches ACC_FAST
ACC_EXP = 1.3
#  - momentum: after a fast swipe the page glides on and slows down; a new touch stops it
COAST_START_R = 350    # output units/s needed at lift to start gliding
COAST_STOP_R = 60      # glide ends below this speed
GLIDE_WAIT = 0.30    # s: the fingers may take this long to leave the pad after the last good report of the swipe
COAST_TAU = 0.35     # s: the glide speed falls to 37 % in this time
OUT_PAD_R = 6000       # the virtual pad is this much larger on every side, so a glide never hits its edge
FAR_R = 300          # a second-finger position that moves this far in one frame is a ghost
QUIET_R = 15         # a frame that moved less than this was "quiet" (for the spike check)
# All distances and speeds above with _R are for a pad that is 2000 units wide; run() scales them to the pad.
# Two methods taken from Chrome OS's touchpad library (libgestures):
LAND = 0.08          # s after a touch starts in which a fast pressure RISE also holds the pointer (finger still landing)
SNAP_DIST_R = 70       # units (2.4 mm) of two-finger travel before the scroll direction is decided
SNAP_V, SNAP_H = 50, 30   # degrees: within 50 of vertical = only up/down; within 30 of horizontal = only sideways
CLICK_HOLD = 0.075   # s to hold the pointer around a click, ONLY on a pad whose surface is the button ("buttonpad"):
                     # there the press shakes the finger. A pad with separate buttons does not need it.
SETTLE = 0.15        # s to hold the pointer after two fingers became one
GAP = 0.05           # s without data that counts as a dropout
JUMP_R = 150           # device units: a move this big right after a dropout is not a real move

def find(name=None):
    """The touchpad to filter: the device called `name`, else the first real touchpad (a pointer with
    absolute X/Y, pressure, BTN_TOUCH and BTN_TOOL_FINGER) that is not one of our own virtual pads."""
    for p in sorted(evdev.list_devices()):
        d = evdev.InputDevice(p)
        keys = d.capabilities().get(e.EV_KEY, []); absc = [c for c, _ in d.capabilities(absinfo=True).get(e.EV_ABS, [])]
        pad = e.BTN_TOUCH in keys and e.BTN_TOOL_FINGER in keys and all(c in absc for c in (e.ABS_X, e.ABS_Y, e.ABS_PRESSURE))
        if (d.name == name if name else pad and not d.name.endswith(SUFFIX)): return d
        d.close()
    return None

def run(src):
    absinfo = dict(src.capabilities(absinfo=True)[e.EV_ABS])
    ax, ay, ap = absinfo[e.ABS_X], absinfo[e.ABS_Y], absinfo[e.ABS_PRESSURE]
    # the kernel gives no resolution for this pad; it is 69 x 50 mm, so tell libinput (units per mm)
    ax = AbsInfo(ax.value, ax.min, ax.max, 0, 0, ax.resolution or round((ax.max - ax.min) / 69))
    ay = AbsInfo(ay.value, ay.min, ay.max, 0, 0, ay.resolution or round((ay.max - ay.min) / 50))
    clickpad = e.INPUT_PROP_BUTTONPAD in src.input_props()     # the surface itself is the button
    U = (ax.max - ax.min) / 2000.0     # this pad's units per "reference unit"
    JUMP, JUMP2, SPIKE2, ONE_MIN, V_MIN, COAST_START, COAST_STOP, SNAP_DIST, ACC_V0, ACC_V1, FAR, QUIET = [
        v * U for v in (JUMP_R, JUMP2_R, SPIKE2_R, ONE_MIN_R, V_MIN_R, COAST_START_R, COAST_STOP_R, SNAP_DIST_R,
                        ACC_V0_R, ACC_V1_R, FAR_R, QUIET_R)]
    OUT_PAD = int(OUT_PAD_R * U)
    axo = AbsInfo(ax.value, ax.min - OUT_PAD, ax.max + OUT_PAD, 0, 0, ax.resolution)
    ayo = AbsInfo(ay.value, ay.min - OUT_PAD, ay.max + OUT_PAD, 0, 0, ay.resolution)
    cap = {
        e.EV_KEY: [e.BTN_LEFT, e.BTN_RIGHT, e.BTN_MIDDLE, e.BTN_TOUCH, e.BTN_TOOL_FINGER, e.BTN_TOOL_DOUBLETAP],
        e.EV_ABS: [(e.ABS_X, axo), (e.ABS_Y, ayo), (e.ABS_PRESSURE, ap)],
    }
    out = UInput(cap, name=src.name + SUFFIX, vendor=src.info.vendor, product=src.info.product, version=src.info.version,
                 bustype=src.info.bustype, input_props=[e.INPUT_PROP_POINTER])
    grabbed = False
    def set_grab(want):
        nonlocal grabbed
        if want and not grabbed: src.grab(); grabbed = True
        elif not want and grabbed:
            # let go: lift the virtual finger first, then give the real pad back to the desktop
            if sent["touch"]:
                out.write(e.EV_ABS, e.ABS_PRESSURE, 0); out.write(e.EV_KEY, e.BTN_TOUCH, 0)
                out.write(e.EV_KEY, e.BTN_TOOL_FINGER, 0); out.write(e.EV_KEY, e.BTN_TOOL_DOUBLETAP, 0)
                for c in (e.BTN_LEFT, e.BTN_RIGHT, e.BTN_MIDDLE): out.write(e.EV_KEY, c, 0)
                out.syn(); sent.update(touch=0, n=0, p=0, bl=0, br=0, bm=0)
            src.ungrab(); grabbed = False
    st = dict(x=0, y=0, p=0, touch=0, rawtouch=0, s1=None, s1_new=False, n=0, bl=0, br=0, bm=0)   # raw state from the pad
    sent = dict(x=None, y=None, p=None, touch=0, n=0, bl=0, br=0, bm=0)
    offx = offy = 0          # jump compensation, cleared when the finger lifts
    hm = dict(lp=HMM_LP0, s1=None, seen2=0.0, low=0.0)   # detector state
    cand = dict(pos=None, undone=False)   # pointer position when the possible second finger appeared
    slot = 0
    last_frame = 0.0
    last_raw = None
    stats = dict(ghosts=0, jumps=0, frames=0, lifts=0, glides=0, twos=0, rollbacks=0); stats_t = time.monotonic()
    tools = {e.BTN_TOOL_FINGER: 1, e.BTN_TOOL_DOUBLETAP: 2, e.BTN_TOOL_TRIPLETAP: 3, e.BTN_TOOL_QUADTAP: 4}
    tool_on = {}

    eff = dict(touch=0, lifting=False, prev_p=0, t0=0.0, landing=False, landed=True, soft=0.0, below=0.0)
    held = dict(on=False, x=0, y=0, reanchor=False, until=0.0)   # "hold the pointer still" state
    hist = []     # recent one-finger output positions with their pressure, for the lift rollback
    glide = dict(on=False, vx=0.0, vy=0.0, t=0.0, x=0.0, y=0.0, last=0.0, hist=[])   # momentum after a two-finger swipe
    one = dict(x=0, y=0, t=0.0, v=(0.0, 0.0), pred=None)    # one-finger prediction state
    two = dict(ref=None, out=None, cur=None, axis=None, last=None, pend=None, pstep=0, lock=0, v=(0.0, 0.0), ema=(0.0, 0.0), inst=(0.0, 0.0), pt=0.0, pred=None, fol=None, fv=(0.0, 0.0), ft=0.0, pm=None, trav=(0.0, 0.0), spd=0.0)            # two-finger smoothing state

    def gate(now):
        """The pad says 'touch' for a hovering finger too. Decide from pressure, and spot a lifting finger."""
        many = any(tool_on.get(c) for c in (e.BTN_TOOL_DOUBLETAP, e.BTN_TOOL_TRIPLETAP, e.BTN_TOOL_QUADTAP))
        two_now = many and sent["n"] == 2           # really scrolling: use the lighter two-finger numbers
        p_down, p_up = (P_DOWN2, P_UP2) if two_now else (P_DOWN, P_UP)
        if not st["rawtouch"]: eff["touch"] = 0
        elif not eff["touch"]:
            if st["p"] >= p_down: go = True
            elif st["p"] >= P_SOFT:
                if not eff["soft"]: eff["soft"] = now
                go = now - eff["soft"] >= T_SOFT
            else: eff["soft"] = 0.0; go = False
            if go: eff.update(touch=1, t0=now, landing=False, landed=False, soft=0.0, below=0.0)
        else:
            if st["p"] < P_OFF: eff["touch"] = 0
            elif st["p"] < p_up:
                if not eff["below"]: eff["below"] = now
                elif now - eff["below"] >= T_UP: eff["touch"] = 0
            else: eff["below"] = 0.0
        if not st["rawtouch"]: eff["soft"] = 0.0
        if not eff["touch"]: eff["below"] = 0.0
        st["touch"] = eff["touch"]
        if not eff["touch"]: eff["lifting"] = False; eff["landing"] = False
        elif not eff["landed"] and now > eff["t0"]:
            # still coming down: pressure keeps rising fast. Done when the rise stops or after LAND seconds.
            if now - eff["t0"] < LAND and st["p"] >= eff["prev_p"] + P_FALL: eff["landing"] = True
            else: eff["landing"] = False; eff["landed"] = True
        if not eff["touch"]: pass
        elif not eff["lifting"] and st["p"] <= eff["prev_p"] - P_FALL and st["p"] < (P_LIFT2 if two_now else P_LIFT1):
            eff["lifting"] = True; stats["lifts"] += 1
        elif eff["lifting"] and st["p"] >= eff["prev_p"] and not eff["below"]:
            eff["lifting"] = False             # pressure stopped falling: it was not a lift
        if eff["touch"] and eff["below"]: eff["lifting"] = True   # below P_UP: hold until it ends or recovers
        eff["prev_p"] = st["p"]

    def emit(now, frame=False):
        nonlocal offx, offy, last_raw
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
        if not st["touch"] and sent["touch"] and sent["n"] == 2 and now - glide["t"] < GLIDE_WAIT:
            # the speed of the swipe: the SECOND fastest report of the last 150 ms. The very last report is
            # often already slower (the fingers are leaving), and a single report can be a jump (one finger
            # left first), so neither the last one nor the fastest one may decide alone.
            hs = sorted((h for h in glide["hist"] if glide["t"] - h[0] <= 0.15), key=lambda h: abs(h[1]) + abs(h[2]))
            glide["vx"], glide["vy"] = (hs[-2][1], hs[-2][2]) if len(hs) >= 2 else (0.0, 0.0)
            sp = lambda h: abs(h[1]) + abs(h[2])
            if hs and (len(hs) < 2 or sp(hs[-2]) < 0.2 * sp(hs[-1])) and now - eff["t0"] < 0.35:
                # a very short swipe (the whole touch was shorter than 0.35 s): only one report really moved.
                # Use it, a little slower to be safe. After a longer touch, one moving report is a lift artefact.
                glide["vx"], glide["vy"] = 0.7 * hs[-1][1], 0.7 * hs[-1][2]
            ref = abs(glide["vx"]) + abs(glide["vy"])
            mv = [h for h in hs if abs(h[1]) + abs(h[2]) > 0.2 * ref]                    # the reports that really moved
            agree = sum(1 for h in mv if h[1] * glide["vx"] + h[2] * glide["vy"] > 0)     # ... and went the same way
            if agree < 0.5 * len(mv): glide["vx"] = glide["vy"] = 0.0
            why = "few reports" if not hs else "directions differ" if agree < 0.5 * len(mv) else \
                  "too slow" if abs(glide["vx"]) + abs(glide["vy"]) < COAST_START else "glide"
            TOTALS["lift2: " + why] = TOTALS.get("lift2: " + why, 0) + 1
            del glide["hist"][:]
        if (not st["touch"] and sent["touch"] and sent["n"] == 2 and now - glide["t"] < GLIDE_WAIT
                and abs(glide["vx"]) + abs(glide["vy"]) >= COAST_START and not (st["bl"] or st["br"] or st["bm"])):
            glide.update(on=True, x=float(sent["x"]), y=float(sent["y"]), last=now); stats["glides"] += 1
            TOTALS["glides"] = TOTALS.get("glides", 0) + 1
            offx = offy = 0; held["on"] = False; held["until"] = 0.0
            return
        # --- how many fingers? a two-state hidden Markov model (see analysis/model.py) ---
        n = sent["n"]; changed = False; undo = None
        if not st["touch"]:
            n = 0; hm.update(lp=HMM_LP0, s1=None, seen2=0.0, low=0.0); cand["pos"] = None
        else:
            if sent["n"] == 0:
                n = 1; hm.update(lp=HMM_LP0, s1=None, seen2=0.0, low=0.0); cand["pos"] = None
            if frame:
                rawc = max([k for c, k in tools.items() if tool_on.get(c)] or [1])
                if rawc >= 2: hm["seen2"] = now
                if rawc >= 2 and sent["n"] == 1: stats["ghosts"] += 1
                band = next(i for i, lim in enumerate(HMM_PB) if st["p"] < lim)
                if st["s1_new"] and st["s1"]:
                    far = hm["s1"] and abs(st["s1"][0] - hm["s1"][0]) + abs(st["s1"][1] - hm["s1"][1]) > FAR
                    slot = 3 if far else 2 if hm["s1"] else 1
                    hm["s1"] = st["s1"]
                else: slot = 0
                st["s1_new"] = False
                pr = 1 / (1 + math.exp(-hm["lp"])); pr = pr * HMM_STAY + (1 - pr) * (1 - HMM_STAY)
                lp = math.log(pr / (1 - pr)) + HMM_COUNT[min(rawc, 3) - 1] + HMM_PRESS[band] + HMM_SLOT[slot]
                hm["lp"] = max(-12.0, min(12.0, lp))
            prob = 1 / (1 + math.exp(-hm["lp"]))
            if n == 1:
                # remember where the pointer was when a second finger became likely, to put it back later
                if prob > 0.5 and cand["pos"] is None and sent["x"] is not None: cand.update(pos=(sent["x"], sent["y"]), undone=False)
                elif prob < 0.2: cand["pos"] = None
                if prob > HMM_HI and now - hm["seen2"] < 0.3:      # the pad itself must have counted 2 lately
                    if cand["pos"] and not cand["undone"]: undo = cand["pos"]; cand["undone"] = True
                    else: n = 2; changed = True; stats["twos"] += 1
            elif n == 2:
                # back to one finger only when the model says so for HMM_EXIT seconds without a break
                if prob >= HMM_LO: hm["low"] = 0.0
                elif not hm["low"]: hm["low"] = now
                elif now - hm["low"] >= HMM_EXIT: n = 1; changed = True; cand["pos"] = None; hm["low"] = 0.0
        if MODE == "single" and n == 2: n = 1; changed = False      # one-finger mode: never two
        # hold only while 2 fingers are probably becoming 1 (the position then jumps to the finger that is left)
        pending = bool(st["touch"]) and sent["n"] == 2 and n == 2 and hm["lp"] < 0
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
        if clickpad and st["touch"] and (st["bl"], st["br"], st["bm"]) != (sent["bl"], sent["br"], sent["bm"]):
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
                two.update(ref=(x, y), out=(sent["x"], sent["y"]), axis=None, last=None, pend=None, pstep=0, lock=0, v=(0.0, 0.0), ema=(0.0, 0.0), inst=(0.0, 0.0), pt=0.0, pred=None, fol=None, fv=(0.0, 0.0), ft=0.0, pm=None, trav=(0.0, 0.0), spd=0.0)
            if frame:
                # spike gate (no lag in normal use): a big step right after a quiet frame waits one frame
                lx, ly = two["last"] if two["last"] else (x, y)
                step = abs(x - lx) + abs(y - ly); moved = True
                if two["pend"] is not None:
                    px, py = two["pend"]; two["pend"] = None
                    two["pstep"] = step if abs(x - px) + abs(y - py) < step else 0   # move went on / spike went back
                    two["last"] = (x, y)
                elif step > SPIKE2 and two["pstep"] < QUIET:
                    two["pend"] = (x, y); moved = False
                else:
                    two["pstep"] = step; two["last"] = (x, y)
                # speed for the prediction, from the last two real positions
                if moved:
                    dt = now - two["pt"] if two["pt"] else 0
                    # speed: averaged over the last few reports, so that slow scrolling is predicted too
                    # (one report alone is too noisy for that)
                    inst = ((x - lx) / dt, (y - ly) / dt) if 0.005 < dt < 0.08 else (0.0, 0.0)
                    two["inst"] = inst
                    two["ema"] = (0.5 * two["ema"][0] + 0.5 * inst[0], 0.5 * two["ema"][1] + 0.5 * inst[1])
                    two["v"] = two["ema"] if abs(two["ema"][0]) + abs(two["ema"][1]) >= V_MIN else (0.0, 0.0)
                    if 0.005 < dt < 0.08: two["spd"] = 0.5 * two["spd"] + 0.5 * step / dt
                    else: two["spd"] = 0.0
                    two["pt"] = now
                else: two["v"] = (0.0, 0.0); two["ema"] = (0.0, 0.0); two["inst"] = (0.0, 0.0)
            lx, ly = two["last"] if two["last"] else (x, y)
            ahead = min(max(0.0, now - two["pt"]), PREDICT) if two["pt"] else 0.0
            mx, my = lx + two["v"][0] * ahead, ly + two["v"][1] * ahead
            # never step backwards against the current direction (the prediction went a little too far):
            # wait there until the real position catches up
            if two["pred"] is not None:
                if two["v"][0] and (mx - two["pred"][0]) * two["v"][0] < 0: mx = two["pred"][0]
                if two["v"][1] and (my - two["pred"][1]) * two["v"][1] < 0: my = two["pred"][1]
            two["pred"] = (mx, my)
            # smooth follower: the scroll position glides toward the predicted one, so the steps stay even
            # when a real report corrects the prediction (that correction was the roughness)
            # It has "weight": a critically damped spring pulls it to the target, so it also speeds up and
            # slows down softly. It runs about WEIGHT seconds behind the fingers.
            if two["fol"] is None: two["fol"] = (mx, my); two["fv"] = (0.0, 0.0); two["ft"] = now
            dt_ = min(0.03, max(0.0, now - two["ft"])); two["ft"] = now; w_ = 2.0 / WEIGHT
            fx, fy = two["fol"]; vx_, vy_ = two["fv"]
            vx_ += (w_ * w_ * (mx - fx) - 2 * w_ * vx_) * dt_; vy_ += (w_ * w_ * (my - fy) - 2 * w_ * vy_) * dt_
            two["fv"] = (vx_, vy_); two["fol"] = (fx + vx_ * dt_, fy + vy_ * dt_)
            mx, my = two["fol"]
            pmx, pmy = two["pm"] if two["pm"] else (mx, my)
            dx, dy = mx - pmx, my - pmy; two["pm"] = (mx, my)
            two["trav"] = (two["trav"][0] + dx, two["trav"][1] + dy)
            if two["axis"] is None and abs(two["trav"][0]) + abs(two["trav"][1]) >= SNAP_DIST:
                ang = math.degrees(math.atan2(abs(two["trav"][0]), abs(two["trav"][1])))   # 0 = up/down, 90 = sideways
                two["axis"] = "v" if ang <= SNAP_V else ("h" if ang >= 90 - SNAP_H else "free")
            tx_, ty_ = abs(two["trav"][0]), abs(two["trav"][1])
            if two["axis"] == "v" and tx_ > 2 * ty_ and tx_ > 3 * SNAP_DIST: two["axis"] = "h"     # it was a sideways scroll after all
            elif two["axis"] == "h" and ty_ > 2 * tx_ and ty_ > 3 * SNAP_DIST: two["axis"] = "v"
            if two["axis"] == "v": dx = 0
            elif two["axis"] == "h": dy = 0
            # acceleration: the gain depends on the finger speed
            k = min(1.0, max(0.0, (two["spd"] - ACC_V0) / (ACC_V1 - ACC_V0)))
            g = ACC_SLOW + (ACC_FAST - ACC_SLOW) * k ** ACC_EXP
            cx, cy = two["cur"] if two["cur"] else two["out"]
            cx = min(axo.max, max(axo.min, cx + dx * g)); cy = min(ayo.max, max(ayo.min, cy + dy * g))
            two["cur"] = (cx, cy)
            if frame:   # remember the output speed: used for the glide if the fingers lift now
                vx = 0 if two["axis"] == "v" else two["inst"][0] * g; vy = 0 if two["axis"] == "h" else two["inst"][1] * g
                glide["hist"].append((now, vx, vy)); del glide["hist"][:-12]; glide["t"] = now
            x = int(round(cx)); y = int(round(cy))
        elif n == 2 and held["on"] and two["ref"] is not None:
            two.update(ref=None, cur=None)     # position was held: start again from where the output is
        elif n != 2 and two["ref"] is not None:
            # back to one finger: go on from where the scroll position was, without a jump
            if st["touch"] and sent["x"] is not None and not held["on"]:
                offx, offy = sent["x"] - st["x"], sent["y"] - st["y"]; x, y = sent["x"], sent["y"]
            two.update(ref=None, cur=None)
        # --- lift rollback: undo the drift of the lifting finger ---
        if st["touch"] and n == 1 and frame: hist.append((now, x, y, st["p"])); del hist[:-40]
        if not st["touch"] and sent["touch"] and sent["n"] == 1 and len(hist) > 2:
            k = len(hist) - 1
            while k > 0 and now - hist[k - 1][0] <= ROLLBACK and hist[k - 1][3] >= hist[k][3] - 1: k -= 1
            if hist[k][3] >= P_LIFT1 and hist[k][3] - hist[-1][3] >= 2 * P_FALL and (hist[k][1], hist[k][2]) != (sent["x"], sent["y"]):
                out.write(e.EV_ABS, e.ABS_X, hist[k][1]); out.write(e.EV_ABS, e.ABS_Y, hist[k][2]); out.syn()
                sent["x"], sent["y"] = hist[k][1], hist[k][2]; stats["rollbacks"] += 1
        if not st["touch"] or n != 1: del hist[:]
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

    raw_keys = set(cap[e.EV_KEY])
    def release_all():
        """the mode changed: lift everything on the virtual pad and forget what the filter knew"""
        out.write(e.EV_ABS, e.ABS_PRESSURE, 0)
        for c in cap[e.EV_KEY]: out.write(e.EV_KEY, c, 0)
        out.syn(); sent.update(touch=0, n=0, p=0, bl=0, br=0, bm=0)
        glide["on"] = False; st.update(rawtouch=0, bl=0, br=0, bm=0); eff["touch"] = 0
    set_grab(MODE != "off")
    try:
        while True:
            # wake up at least every 20 ms while a finger-count change is pending, so it can become stable
            fds = [src.fd] + ([CTL.fileno()] if CTL is not None else [])
            r, _, _ = select.select(fds, [], [], 0.01 if (st["rawtouch"] or glide["on"]) else 5)
            now = time.monotonic()
            if CTL is not None and CTL.fileno() in r:
                if poll_control(): release_all()
                set_grab(MODE != "off"); r = [x for x in r if x == src.fd]
            if MODE == "raw":
                # no filter at all: copy what the pad says (position, pressure, finger count, buttons) to the
                # virtual pad, so the desktop's two-finger scrolling works on the unfiltered data
                for ev in (src.read() if r else ()):
                    if ev.type == e.EV_ABS and ev.code in (e.ABS_X, e.ABS_Y, e.ABS_PRESSURE): out.write(ev.type, ev.code, ev.value)
                    elif ev.type == e.EV_KEY and ev.code in raw_keys: out.write(ev.type, ev.code, ev.value)
                    elif ev.type == e.EV_KEY and ev.code in (e.BTN_TOOL_TRIPLETAP, e.BTN_TOOL_QUADTAP):
                        out.write(e.EV_KEY, e.BTN_TOOL_DOUBLETAP, ev.value)       # the virtual pad knows up to two fingers
                    elif ev.type == e.EV_SYN and ev.code == e.SYN_REPORT: out.syn()
                continue
            if MODE == "off":
                if r: src.read()                    # the real pad drives the desktop itself; drop our copy
                glide["on"] = False; st["rawtouch"] = 0; eff["touch"] = 0
                continue
            if not r:
                if st["rawtouch"] or glide["on"]: emit(now)
            else:
                for ev in src.read():
                    if ev.type == e.EV_ABS:
                        if ev.code == e.ABS_MT_SLOT: slot = ev.value
                        elif ev.code == e.ABS_MT_POSITION_X and slot == 1: st["s1"] = (ev.value, (st["s1"] or (0, 0))[1]); st["s1_new"] = True
                        elif ev.code == e.ABS_MT_POSITION_Y and slot == 1: st["s1"] = ((st["s1"] or (0, 0))[0], ev.value); st["s1_new"] = True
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
                if stats["frames"]: print("last minute: frames=%(frames)d ghosts_filtered=%(ghosts)d jumps_absorbed=%(jumps)d lifts_held=%(lifts)d glides=%(glides)d two_finger_starts=%(twos)d lift_rollbacks=%(rollbacks)d" % stats, flush=True)
                stats = dict(ghosts=0, jumps=0, frames=0, lifts=0, glides=0, twos=0, rollbacks=0); stats_t = now
    finally:
        try:
            if grabbed: src.ungrab()
        except Exception: pass
        out.close()

# ---- Control while running (used by the tray icon, tptray.py) ----
# MODE: "on" = full filter; "single" = filter, but always one finger (no two-finger scrolling, no ghost can
# ever scroll); "raw" = no filter, the pad's own data goes to the virtual pad as it is (two-finger scrolling
# works, with all the pad's noise); "off" = the filter lets go of the pad, and the real pad works as if the filter was not there.
MODE = "on"
MODES = ("on", "single", "raw", "off")
MODE_FILE = "/etc/tpfilter/mode"            # the chosen mode survives a restart
CTL_PATH = "/run/tpfilter/ctl"              # a socket; anyone logged in may send one of MODES
STATE_PATH = "/run/tpfilter/state"          # what the filter is doing now, for the tray icon to read
CTL = None
STATE = {}

def write_state(**kw):
    STATE.update(kw); STATE["mode"] = MODE
    try:
        import json
        with open(STATE_PATH + ".tmp", "w") as f: json.dump(STATE, f)
        os.replace(STATE_PATH + ".tmp", STATE_PATH)
    except OSError: pass

def poll_control():
    """Read commands from the socket. Returns True when the mode changed."""
    global MODE
    changed = False
    while CTL is not None:
        try: cmd = CTL.recv(32).decode("ascii", "replace").strip()
        except (BlockingIOError, OSError): break
        if cmd in MODES and cmd != MODE:
            MODE = cmd; changed = True
            try:
                with open(MODE_FILE, "w") as f: f.write(MODE + "\n")
            except OSError: pass
            print("mode:", MODE, flush=True)
    if changed: write_state()
    return changed

TOTALS = {}         # how often each thing happened since the start (the replay test reads this)
CALIBRATIONS = ["/etc/tpfilter/calibration.json",                                       # made on this pad by calibrate.py
                os.path.join(os.path.dirname(os.path.realpath(__file__)), "calibration.default.json"),
                "/usr/local/share/tpfilter/calibration.default.json"]                      # my pad, as a start
def load_calibration(path=None):
    """Read every pad-dependent number. Returns the path used; stops the program if there is none."""
    global HMM_COUNT, HMM_PB, HMM_PRESS, HMM_SLOT, P_DOWN, P_SOFT, P_UP, P_OFF, P_DOWN2, P_UP2, P_LIFT1, P_LIFT2, P_FALL
    import json
    for p in ([path] if path else CALIBRATIONS):
        try:
            with open(p) as f: cal = json.load(f)
        except OSError: continue
        h, pr = cal["hmm"], cal["press"]
        HMM_COUNT, HMM_PB, HMM_PRESS, HMM_SLOT = h["count"], h["pb"], h["press"], h["slot"]
        P_DOWN, P_SOFT, P_UP, P_OFF, P_FALL = pr["down"], pr["soft"], pr["up"], pr["off"], pr["fall"]
        P_DOWN2, P_UP2, P_LIFT1, P_LIFT2 = pr["down2"], pr["up2"], pr["lift1"], pr["lift2"]
        note = "" if p == CALIBRATIONS[0] else "  (NOT made on this pad: run calibrate.py)"
        print("calibration: %s, made %s%s" % (p, cal.get("made", "?"), note), flush=True)
        return p
    sys.exit("no calibration file found: run calibrate.py (looked in: %s)" % ", ".join(CALIBRATIONS))

def open_control():
    """The socket for the tray icon, and the mode chosen last time."""
    global CTL, MODE
    import socket
    try:
        with open(MODE_FILE) as f: m = f.read().strip()
        if m in MODES: MODE = m
    except OSError: pass
    try:
        os.makedirs(os.path.dirname(CTL_PATH), exist_ok=True)
        if os.path.exists(CTL_PATH): os.remove(CTL_PATH)
        CTL = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM); CTL.bind(CTL_PATH); CTL.setblocking(False)
        os.chmod(CTL_PATH, 0o666)
    except OSError as ex: print("no control socket (%s): the tray icon cannot switch modes" % ex, flush=True); CTL = None

if __name__ == "__main__":
    used = load_calibration()
    if len(sys.argv) <= 1: open_control()          # a filter started for one named pad (a test) takes no commands
    write_state(calibration=used, own_calibration=used == CALIBRATIONS[0])
    while True:
        d = find(sys.argv[1] if len(sys.argv) > 1 else None)
        if d is None: time.sleep(2); continue
        write_state(pad=d.name)
        try: run(d)
        except OSError as ex: print("pad went away (%s); waiting for it to come back" % ex, flush=True); time.sleep(1)
