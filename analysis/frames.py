"""Load a capture (t,type,code,value CSV from the raw ALPS pad) into per-SYN frames."""
import csv, os
EV_SYN, EV_KEY, EV_ABS = 0, 1, 3
ABS_X, ABS_Y, ABS_P, MT_SLOT, MT_X, MT_Y, MT_ID = 0, 1, 24, 47, 53, 54, 57
BTN_LEFT, BTN_RIGHT, BTN_TOUCH, T_FINGER, T_DOUBLE, T_TRIPLE, T_QUAD = 272, 273, 330, 325, 333, 334, 335
HERE = os.path.dirname(os.path.abspath(__file__))
CAP = os.path.join(HERE, "..", "captures")
STEPS = ["one_move", "one_strokes", "hover", "taps", "two_still", "two_slow", "two_fast", "two_side", "one_then_two", "click"]

def load(name):
    """-> list of dicts: t, x, y, p, touch, n (raw finger count 0-4), s0, s1 ((x,y) or None), s1_new (slot 1
    changed in this frame), bl, br"""
    st = dict(x=0, y=0, p=0, touch=0, f=0, d=0, tr=0, q=0, bl=0, br=0)
    slot = 0; mt = {0: [None, None], 1: [None, None]}; ids = {0: -1, 1: -1}; s1_new = False
    out = []; t0 = None
    import frames as _self                      # so that a changed frames.CAP is used
    for row in csv.reader(open(os.path.join(_self.CAP, name + ".csv"))):
        if row[0].startswith("#"): continue
        t, ty, co, v = float(row[0]), int(row[1]), int(row[2]), int(row[3])
        if t0 is None: t0 = t
        if ty == EV_KEY:
            k = {BTN_TOUCH: "touch", T_FINGER: "f", T_DOUBLE: "d", T_TRIPLE: "tr", T_QUAD: "q", BTN_LEFT: "bl", BTN_RIGHT: "br"}.get(co)
            if k: st[k] = v
        elif ty == EV_ABS:
            if co == MT_SLOT: slot = v
            elif co == MT_X: mt[slot][0] = v; s1_new |= slot == 1
            elif co == MT_Y: mt[slot][1] = v; s1_new |= slot == 1
            elif co == MT_ID: ids[slot] = v; s1_new |= slot == 1
            else:
                k = {ABS_X: "x", ABS_Y: "y", ABS_P: "p"}.get(co)
                if k: st[k] = v
        elif ty == EV_SYN and co == 0:
            n = 4 if st["q"] else 3 if st["tr"] else 2 if st["d"] else 1 if st["f"] else 0
            out.append(dict(t=t - t0, x=st["x"], y=st["y"], p=st["p"], touch=st["touch"], n=n,
                            s0=tuple(mt[0]) if ids[0] >= 0 else None, s1=tuple(mt[1]) if ids[1] >= 0 else None,
                            s1_new=s1_new, bl=st["bl"], br=st["br"]))
            s1_new = False
    return out

def pad_range(capdir=None):
    """The part of the pad's coordinate range that a finger really reaches: (x0, x1, y0, y1), or None.
    Measured, not assumed: from the 'edges' recording (a finger run along all four edges) when there is one,
    else from every recording in the folder."""
    import frames as _self
    old = _self.CAP
    if capdir: _self.CAP = capdir
    try:
        names = ["edges"] if os.path.exists(os.path.join(_self.CAP, "edges.csv")) else \
                sorted(f[:-4] for f in os.listdir(_self.CAP) if f.endswith(".csv")) if os.path.isdir(_self.CAP) else []
        xs = []; ys = []
        for n in names:
            for f in load(n):
                if f["touch"] and f["p"] >= 60: xs.append(f["x"]); ys.append(f["y"])
        if len(xs) < 200: return None
        xs.sort(); ys.sort(); q = lambda a, p: a[int(p * (len(a) - 1))]
        return q(xs, 0.005), q(xs, 0.995), q(ys, 0.005), q(ys, 0.995)
    finally: _self.CAP = old

def runs(fr, pred):
    """maximal runs of consecutive frames where pred(frame) is true -> list of (i0, i1) inclusive"""
    r = []; a = None
    for i, f in enumerate(fr):
        if pred(f):
            if a is None: a = i
        elif a is not None: r.append((a, i - 1)); a = None
    if a is not None: r.append((a, len(fr) - 1))
    return r
