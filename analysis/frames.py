"""Load a capture (t,type,code,value CSV from the raw ALPS pad) into per-SYN frames."""
import csv, os
EV_SYN, EV_KEY, EV_ABS = 0, 1, 3
ABS_X, ABS_Y, ABS_P, MT_SLOT, MT_X, MT_Y, MT_ID = 0, 1, 24, 47, 53, 54, 57
BTN_LEFT, BTN_RIGHT, BTN_TOUCH, T_FINGER, T_DOUBLE, T_TRIPLE, T_QUAD = 272, 273, 330, 325, 333, 334, 335
HERE = os.path.dirname(os.path.abspath(__file__))
CAP = os.path.join(HERE, "..", "captures")
STEPS = ["one_normal", "one_light", "near", "one_strokes", "taps", "two_still", "two_slow", "two_side", "two_fast", "one_then_two"]

def load(name):
    """-> list of dicts: t, x, y, p, touch, n (raw finger count 0-4), s0, s1 ((x,y) or None), s1_new (slot 1
    changed in this frame), bl, br"""
    st = dict(x=0, y=0, p=0, touch=0, f=0, d=0, tr=0, q=0, bl=0, br=0)
    slot = 0; mt = {0: [None, None], 1: [None, None]}; ids = {0: -1, 1: -1}; s1_new = False
    out = []; t0 = None
    import frames as _self                      # so that a changed frames.CAP is used
    for row in csv.reader(open(os.path.join(_self.CAP, name + ".csv"))):
        if row[0].startswith("#"): continue          # the header line, and "#phase" lines (see phases())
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
    """The coordinate range of the pad as the pad itself reports it: (x0, x1, y0, y1). calibrate.py writes it
    into the first line of each recording; for recordings without it, the extremes seen in the data."""
    import frames as _self
    d = capdir or _self.CAP
    names = sorted(f for f in os.listdir(d) if f.endswith(".csv")) if os.path.isdir(d) else []
    for n in names:
        head = open(os.path.join(d, n)).readline()
        if "range=" in head: return tuple(int(v) for v in head.split("range=")[1].split()[0].split(","))
    xs = []; ys = []
    for n in names:
        for row in csv.reader(open(os.path.join(d, n))):
            if row[0].startswith("#") or row[1] != "3": continue
            if row[2] == "0": xs.append(int(row[3]))
            elif row[2] == "1": ys.append(int(row[3]))
    return (min(xs), max(xs), min(ys), max(ys)) if xs and ys else None

def group(*kinds):
    """Names of all recordings of these kinds in the folder. A kind can have several sessions:
    "taps" (the newest) and "taps.1", "taps.2" ... (older ones, kept so that nothing learned is lost)."""
    import frames as _self
    have = sorted(f[:-4] for f in os.listdir(_self.CAP) if f.endswith(".csv")) if os.path.isdir(_self.CAP) else []
    return [n for n in have if n.split(".")[0] in kinds]

def phases(name):
    """The guided steps of a recording: list of (time in s from the first event, text). Empty if not guided."""
    import frames as _self
    t0 = None; out = []
    for line in open(os.path.join(_self.CAP, name + ".csv")):
        if line.startswith("#phase "): out.append((float(line.split(" ", 2)[1]), line.split(" ", 2)[2].strip()))
        elif not line.startswith("#") and t0 is None: t0 = float(line.split(",")[0])
    return [(t - (t0 or 0), txt) for t, txt in out]

def runs(fr, pred):
    """maximal runs of consecutive frames where pred(frame) is true -> list of (i0, i1) inclusive"""
    r = []; a = None
    for i, f in enumerate(fr):
        if pred(f):
            if a is None: a = i
        elif a is not None: r.append((a, i - 1)); a = None
    if a is not None: r.append((a, len(fr) - 1))
    return r
