"""Which clues should the finger-count model use? Compare variants on data the model has not seen:
each recording is cut in two halves; train on one half of every recording, test on the other, and swap.

    python3 analysis/variants.py
"""
import math, collections
import frames, model, train

DT = [0.015, 0.025]          # report interval: normal (10 ms), slower, half speed (the pad's multi-finger mode)

def feats(fr, pb, p_min):
    """per touching frame: (t, dict of clue values)"""
    out = []; prev_s1 = None; pt = None; pp = None
    for f in fr:
        if not f["touch"] or f["p"] < p_min: prev_s1 = None; pt = None; pp = None; continue
        c = min(f["n"], 3) or 1
        band = next(i for i, lim in enumerate(pb) if f["p"] < lim)
        if f["s1_new"] and f["s1"] and None not in f["s1"]:
            j = "far" if prev_s1 and abs(f["s1"][0] - prev_s1[0]) + abs(f["s1"][1] - prev_s1[1]) > 300 else "near" if prev_s1 else "first"
            prev_s1 = f["s1"]
        else: j = "none"
        dt = 0 if pt is None else next((i for i, lim in enumerate(DT) if f["t"] - pt < lim), len(DT))
        dp = 0 if pp is None else (1 if f["p"] - pp >= 6 else -1 if pp - f["p"] >= 6 else 0)
        out.append((f["t"], {"count": c, "press": band, "slot": j, "cp": (c, band), "dt": dt, "dp": dp}))
        pt = f["t"]; pp = f["p"]
    return out

def fit(one, two, clues):
    """log-likelihood ratio table per clue, from lists of feature dicts"""
    llr = {}
    for k in clues:
        c1 = collections.Counter(f[k] for f in one); c2 = collections.Counter(f[k] for f in two)
        vals = set(c1) | set(c2); n1 = len(one) + len(vals); n2 = len(two) + len(vals)
        llr[k] = {v: math.log(((c2[v] + 1) / n2) / ((c1[v] + 1) / n1)) for v in vals}
    return llr

def decide(seq, llr, stay=0.995, hi=0.98, lo=0.05):
    out = []; state = 1; lp = math.log(0.25); last = None
    for t, f in seq:
        if last is None or t - last > 0.12: lp = math.log(0.25); state = 1
        p = 1 / (1 + math.exp(-lp)); p = p * stay + (1 - p) * (1 - stay)
        lp = max(-12, min(12, math.log(p / (1 - p)) + sum(tab.get(f[k], 0.0) for k, tab in llr.items())))
        p = 1 / (1 + math.exp(-lp))
        if state == 1 and p > hi: state = 2
        elif state == 2 and p < lo: state = 1
        out.append(state); last = t
    return out

def halves(fr):
    """cut a recording into its first and second half by time"""
    mid = fr[-1]["t"] / 2
    return [f for f in fr if f["t"] < mid], [dict(f, t=f["t"] - mid) for f in fr if f["t"] >= mid]

VARIANTS = {
    "A  today: count + pressure + slot": ["count", "press", "slot"],
    "B  A + report speed": ["count", "press", "slot", "dt"],
    "C  count and pressure as ONE clue + slot": ["cp", "slot"],
    "D  C + report speed": ["cp", "slot", "dt"],
    "E  D + pressure jump": ["cp", "slot", "dt", "dp"],
}

if __name__ == "__main__":
    cal = train.calibrate(frames.CAP); pb = cal["hmm"]["pb"]; p_min = cal["press"]["off"]
    parts = {}
    for lab, names in ((1, model.ONE), (2, model.TWO)):
        for nm in names:
            fr = frames.load(nm)
            for h, part in enumerate(halves(fr)):
                parts[(nm, h)] = (lab, feats(model.trim(part) if lab == 2 else part, pb, p_min))
    print("%-44s %-22s %-22s %s" % ("variant", "one finger: wrong %", "two fingers: wrong %", "false two-finger starts"))
    for name, clues in VARIANTS.items():
        w1 = n1 = w2 = n2 = ep = 0
        for test_half in (0, 1):
            tr1 = [f for (nm, h), (lab, seq) in parts.items() if h != test_half and lab == 1 for _, f in seq]
            tr2 = [f for (nm, h), (lab, seq) in parts.items() if h != test_half and lab == 2 for _, f in seq]
            llr = fit(tr1, tr2, clues)
            for (nm, h), (lab, seq) in parts.items():
                if h != test_half: continue
                d = decide(seq, llr)
                if lab == 1:
                    w1 += sum(s == 2 for s in d); n1 += len(d); ep += sum(1 for a, b in zip([1] + d, d) if b == 2 and a == 1)
                else: w2 += sum(s == 1 for s in d); n2 += len(d)
        print("%-44s %-22.2f %-22.2f %d" % (name, 100 * w1 / n1, 100 * w2 / n2, ep))
