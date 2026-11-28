"""Learn a one-finger / two-finger detector from the labeled captures, and compare it with the timing rule.

Hidden state: 1 or 2 real fingers. Per frame the pad gives three weak clues:
  c  the pad's own finger count (1, 2, 3+)            - wrong ~10 % of the time in both directions
  pb the pressure band                                - with two fingers it saturates at 126
  j  what the second-finger slot did in this frame    - a ghost jumps far, a real finger moves in small steps
A two-state hidden Markov model (forward filter) adds the clues up over time."""
import math, json, collections, sys
from frames import *
P_MIN = 0     # frames below this pressure are "not touching"; train.py sets it from the recordings
PB = []       # pressure band limits; train.py derives them from the recordings
def feats(fr):
    """-> list of (t, (c, pb, j)) for frames that count as touching"""
    out = []; prev_s1 = None
    for f in fr:
        if not f["touch"] or f["p"] < P_MIN: prev_s1 = None; continue
        c = min(f["n"], 3) or 1
        pb = next(i for i, lim in enumerate(PB) if f["p"] < lim)
        if f["s1_new"] and f["s1"] and None not in f["s1"]:
            j = "far" if prev_s1 and abs(f["s1"][0] - prev_s1[0]) + abs(f["s1"][1] - prev_s1[1]) > 300 else "near" if prev_s1 else "first"
            prev_s1 = f["s1"]
        else: j = "none"
        out.append((f["t"], (c, pb, j)))
    return out
def trim(fr, cut=0.15):
    """drop frames within `cut` s of a touch start/end (landing and lifting are not clean examples)"""
    keep = [False] * len(fr)
    for a, b in runs(fr, lambda f: f["touch"]):
        for i in range(a, b + 1):
            keep[i] = fr[i]["t"] - fr[a]["t"] > cut and fr[b]["t"] - fr[i]["t"] > cut
    return [f for f, k in zip(fr, keep) if k]
ONE = ["one_normal", "one_strokes", "taps"]      # kinds of recordings with one finger only
TWO = ["two_still", "two_slow", "two_side"]      # kinds with two fingers on the pad (the ends of each touch are cut off)
def train():
    cnt = {1: [collections.Counter() for _ in range(3)], 2: [collections.Counter() for _ in range(3)]}
    for lab, names in ((1, ONE), (2, TWO)):
        for nm in group(*names):
            for _, ft in feats(trim(load(nm))):
                for k in range(3): cnt[lab][k][ft[k]] += 1
    vals = [[1, 2, 3], list(range(len(PB))), ["none", "first", "near", "far"]]
    llr = []
    for k in range(3):
        t1, t2 = sum(cnt[1][k].values()), sum(cnt[2][k].values())
        llr.append({v: math.log(((cnt[2][k][v] + 2) / (t2 + 2 * len(vals[k]))) / ((cnt[1][k][v] + 2) / (t1 + 2 * len(vals[k])))) for v in vals[k]})
    return llr, cnt
def hmm(seq, llr, stay=0.985, hi=0.97, lo=0.03):
    """forward filter -> list of (t, decided state). New touch starts at 'one finger' with prior 0.2 for two."""
    out = []; state = 1; lp = math.log(0.2 / 0.8); last_t = None
    for t, ft in seq:
        if last_t is None or t - last_t > 0.12: lp = math.log(0.2 / 0.8); state = 1
        p = 1 / (1 + math.exp(-lp)); p = p * stay + (1 - p) * (1 - stay)        # sticky transition
        lp = math.log(p / (1 - p)) + sum(llr[k][ft[k]] for k in range(3))
        lp = max(-12, min(12, lp)); p = 1 / (1 + math.exp(-lp))
        if state == 1 and p > hi: state = 2
        elif state == 2 and p < lo: state = 1
        out.append((t, state)); last_t = t
    return out
def rule(fr):
    """the timing rule of the current filter: 2 if count>=2 for 65 ms with a steady second finger; 1 after 100 ms of count 1"""
    out = []; state = 1; ct = None; pts = []; dn = None
    for f in fr:
        if not f["touch"] or f["p"] < P_MIN: state = 1; ct = None; dn = None; continue
        if state == 1:
            if f["n"] >= 2:
                if ct is None: ct = f["t"]; pts = []
                if f["s1"] and None not in f["s1"]: pts.append(f["s1"])
                if f["t"] - ct >= 0.065:
                    if len(pts) >= 3 and max(abs(q[0] - pts[0][0]) + abs(q[1] - pts[0][1]) for q in pts) <= 320: state = 2; dn = None
                    else: ct = f["t"]; pts = []
            else: ct = None
        else:
            if f["n"] <= 1:
                if dn is None: dn = f["t"]
                elif f["t"] - dn >= 0.10: state = 1; ct = None
            else: dn = None
        out.append((f["t"], state))
    return out
def score(dec, truth):
    """fraction of touching time decided wrongly, and number of wrong episodes"""
    if not dec: return 0.0, 0
    wrong = sum(1 for _, s in dec if s != truth); ep = 0; prev = truth
    for _, s in dec:
        if s != truth and prev == truth: ep += 1
        prev = s
    return 100.0 * wrong / len(dec), ep
if __name__ == "__main__":
    llr, cnt = train()
    for k, nm in enumerate(["pad count", "pressure band (<110,<120,<125,>=125)", "second-finger slot"]):
        print(nm, {v: round(x, 2) for v, x in llr[k].items()})
    print("\n%-13s truth  %-26s %-26s" % ("capture", "timing rule: wrong% / episodes", "HMM: wrong% / episodes"))
    for nm, truth in [(n, 1) for n in ONE] + [(n, 2) for n in TWO]:
        fr = trim(load(nm)) if truth == 2 else load(nm)
        a = score(rule(fr), truth); b = score(hmm(feats(fr), llr), truth)
        print("%-13s %d      %5.1f%% / %-3d                %5.1f%% / %-3d" % (nm, truth, a[0], a[1], b[0], b[1]))
    json.dump({"llr": [{str(v): x for v, x in d.items()} for d in llr]}, open("model.json", "w"), indent=1)
