"""Turn a folder of calibration recordings into the calibration file the filter reads.
Every pressure number the filter uses is derived here from the recordings; none is fixed in the code."""
import math, os, time
import frames, model

T_SOFT, T_UP = 0.10, 0.06          # the same times as in tpfilter.py

def q(v, f):
    v = sorted(v); return v[min(len(v) - 1, int(f * len(v)))]

def gate(fr, down, soft, up, off):
    """The filter's touch rule on one recording -> (share of the time counted as touching, number of touches)."""
    on = False; t_soft = t_below = None; touch_t = 0.0; n = 0; total = 0.0
    for a, b in zip(fr, fr[1:]):
        dt = b["t"] - a["t"]; p = a["p"] if a["touch"] else 0; total += dt
        if not on:
            if p >= down: go = True
            elif p >= soft:
                t_soft = a["t"] if t_soft is None else t_soft; go = a["t"] - t_soft >= T_SOFT
            else: t_soft = None; go = False
            if go: on = True; n += 1; t_soft = t_below = None
        else:
            if p < off: on = False
            elif p < up:
                t_below = a["t"] if t_below is None else t_below
                if a["t"] - t_below >= T_UP: on = False
            else: t_below = None
        if on: touch_t += dt
    return touch_t / max(total, 1e-9), n

def touch_limits(near, real):
    """Choose the pressure limits that best separate a near finger from a real touch, by trying them on the
    recordings: a near finger should count as touching as little as possible, a real touch (also a very
    light one) as much as possible, and a finger that never lifts should stay ONE touch."""
    best = None
    lo = int(q([f["p"] for fr in near for f in fr if f["touch"]], 0.5)); hi = int(q([f["p"] for fr in real for f in fr if f["touch"]], 0.6))
    for down in range(lo, hi + 1):
        for gap in (3, 5, 8, 12):
            soft = down - gap
            for up in (soft - 3, soft - 6, soft - 10, soft - 15):
                off = round(up * 0.55)
                wrong_near = sum(gate(fr, down, soft, up, off)[0] for fr in near) / len(near)
                res = [gate(fr, down, soft, up, off) for fr in real]
                missed = 1 - sum(r[0] for r in res) / len(res)
                splits = sum(max(0, r[1] - 1) for r in res) / len(res)       # these recordings are one long touch each
                cost = wrong_near + missed + 0.01 * splits
                if best is None or cost < best[0]: best = (cost, down, soft, up, off, wrong_near, missed, splits)
    return best

def calibrate(capdir, near_names=None):
    """near_names: which "near" recordings to use (default: all of them)"""
    frames.CAP = capdir
    g = frames.group
    missing = [k for k in model.ONE + model.TWO + ["near"] if not g(k)]
    if missing: raise SystemExit("recordings missing in %s: %s (run tpfilter-calibrate)" % (capdir, ", ".join(missing)))
    near = [frames.load(n) for n in (near_names or g("near"))]
    real = [frames.load(n) for n in g("one_normal", "one_light")]            # a finger that stays on the pad
    one_fr = real + [frames.load(n) for n in g("one_strokes")]
    # ---- touch limits ----
    _, down, soft, up, off, wrong_near, missed, splits = touch_limits(near, real)
    one = [f["p"] for fr in one_fr for f in fr if f["touch"] and f["n"] == 1 and f["p"] >= up]
    # how much the pressure of a resting or moving finger changes from one report to the next
    steps = [abs(b["p"] - a["p"]) for fr in one_fr for a, b in zip(fr, fr[1:]) if a["touch"] and b["touch"] and a["p"] >= down and b["p"] >= down]
    fall = max(3, round(q(steps, 0.97)) + 1)         # a change bigger than this is a finger that lands or lifts
    press = {"down": down, "soft": soft, "up": up, "off": off, "fall": fall,
             "lift1": round(q(one, 0.05)),           # "lifting" is only checked below the usual one-finger pressure
             "down2": up - 20, "up2": off + 5, "lift2": up - 20}      # two fingers: lighter contact while scrolling
    # ---- pressure bands for the finger-count model: where one finger usually is, and the two-finger level ----
    two = [f["p"] for n in g(*model.TWO) for f in frames.load(n) if f["touch"] and f["n"] >= 2]
    edges = sorted(set([q(one, f) for f in (0.05, 0.25, 0.5, 0.75, 0.95)] + [q(two, 0.5)]))
    model.PB = edges + [10 ** 6]; model.P_MIN = off
    llr, _ = model.train()
    return {
        "version": 3, "made": time.strftime("%Y-%m-%d %H:%M"),
        "range": frames.pad_range(capdir),            # x0, x1, y0, y1 as the pad reports it
        "press": press,
        "quality": {"near_counted_as_touch": round(wrong_near, 3), "touch_missed": round(missed, 3), "extra_touches": round(splits, 2)},
        "hmm": {"count": [llr[0][k] for k in (1, 2, 3)], "pb": model.PB,
                "press": [llr[1][i] for i in range(len(model.PB))],
                "slot": [llr[2][k] for k in ("none", "first", "near", "far")]},
    }

if __name__ == "__main__":
    import json, sys
    capdir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(frames.HERE, "..", "captures")
    out = sys.argv[2] if len(sys.argv) > 2 else os.path.join(frames.HERE, "..", "calibration.default.json")
    cal = calibrate(capdir)
    with open(out, "w") as f: json.dump(cal, f, indent=1)
    print("wrote", out); print(json.dumps(cal["press"])); print(json.dumps(cal["quality"])); print("bands", cal["hmm"]["pb"])
    print("count clue", [round(v, 2) for v in cal["hmm"]["count"]], "pressure clue", [round(v, 2) for v in cal["hmm"]["press"]], "slot clue", [round(v, 2) for v in cal["hmm"]["slot"]])
