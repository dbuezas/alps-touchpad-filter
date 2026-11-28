"""Turn a folder of calibration recordings into the calibration file the filter reads.
Every pressure number the filter uses is derived here from the recordings; none is fixed in the code."""
import math, os, time
import frames, model

NEAR = ["hover", "area_hover"]                       # a finger close to the pad, not touching
ONE = ["one_move", "one_strokes", "click", "area_normal"]

def q(v, f):
    v = sorted(v); return v[min(len(v) - 1, int(f * len(v)))]

def calibrate(capdir):
    frames.CAP = capdir
    have = lambda n: os.path.exists(os.path.join(capdir, n + ".csv"))
    missing = [n for n in model.ONE + model.TWO if not have(n)] + ([] if any(have(n) for n in NEAR) else ["hover"])
    if missing: raise SystemExit("recordings missing in %s: %s (run calibrate.py without --set)" % (capdir, ", ".join(missing)))
    near = [f["p"] for n in NEAR if have(n) for f in frames.load(n) if f["touch"]]
    one_fr = [fr for n in ONE if have(n) for fr in [frames.load(n)]]
    # ---- touch thresholds, from "near" against "one finger" ----
    soft = round(q(near, 0.95))                      # a near finger is below this 95 % of the time
    down = math.ceil(q(near, 0.995)) + 1             # ... and practically never reaches this
    up = soft - 5; off = round(up * 0.55)
    one = [f["p"] for fr in one_fr for f in fr if f["touch"] and f["n"] == 1 and f["p"] >= up]
    # how much the pressure of a resting or moving finger changes from one report to the next
    steps = [abs(b["p"] - a["p"]) for fr in one_fr for a, b in zip(fr, fr[1:]) if a["touch"] and b["touch"] and a["p"] >= down and b["p"] >= down]
    fall = max(3, round(q(steps, 0.97)) + 1)         # a drop bigger than this is a finger that lifts
    press = {"down": down, "soft": soft, "up": up, "off": off, "fall": fall,
             "lift1": round(q(one, 0.05)),           # "lifting" is only checked below the usual one-finger pressure
             "down2": up - 20, "up2": off + 5, "lift2": up - 20}      # two fingers: lighter contact while scrolling
    # ---- pressure bands for the finger-count model: where one finger usually is, and the two-finger level ----
    two = [f["p"] for n in model.TWO for f in frames.load(n) if f["touch"] and f["n"] >= 2]
    edges = sorted(set([q(one, f) for f in (0.05, 0.25, 0.5, 0.75, 0.95)] + [q(two, 0.5)]))
    model.PB = edges + [10 ** 6]; model.P_MIN = off
    llr, _ = model.train()
    return {
        "version": 2, "made": time.strftime("%Y-%m-%d %H:%M"),
        "range": frames.pad_range(capdir),            # x0, x1, y0, y1 as the pad reports it
        "press": press,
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
    print("wrote", out); print(json.dumps(cal["press"])); print("bands", cal["hmm"]["pb"])
