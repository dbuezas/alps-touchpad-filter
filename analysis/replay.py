"""Run the real filter (tpfilter.py) on the recorded captures, with a fake pad and a fake clock, and measure
what comes out. This is the regression test: python3 analysis/replay.py"""
import csv, os, sys, types
HERE = os.path.dirname(os.path.abspath(__file__)); sys.path.insert(0, os.path.join(HERE, ".."))
from frames import CAP, STEPS

class Stop(Exception): pass
class Ev:
    def __init__(s, t, ty, co, v): s.t, s.type, s.code, s.value = t, ty, co, v
def replay(name):
    """-> list of output events (t, type, code, value) and the output SYN times"""
    evs = [Ev(float(r[0]), int(r[1]), int(r[2]), int(r[3])) for r in csv.reader(open(os.path.join(CAP, name + ".csv"))) if not r[0].startswith("#")]
    t0 = evs[0].t
    for e_ in evs: e_.t -= t0
    # batches end at SYN
    batches = []; cur = []
    for e_ in evs:
        cur.append(e_)
        if e_.type == 0 and e_.code == 0: batches.append((e_.t, cur)); cur = []
    clock = [0.0]; idx = [0]; out = []
    import importlib
    import evdev_lite as real
    AbsInfo = real.AbsInfo; e = real.ecodes
    class Src:
        name = "AlpsPS/2 ALPS GlidePoint"; fd = 0
        info = types.SimpleNamespace(vendor=2, product=8, version=0x300, bustype=0x11)
        def capabilities(s, absinfo=True):
            return {e.EV_ABS: [(e.ABS_X, AbsInfo(0, 0, 2000, 0, 0, 0)), (e.ABS_Y, AbsInfo(0, 0, 1400, 0, 0, 0)), (e.ABS_PRESSURE, AbsInfo(0, 0, 127, 0, 0, 0))]}
        def input_props(s): return []
        def grab(s): pass
        def ungrab(s): pass
        def read(s):
            b = batches[idx[0]][1]; idx[0] += 1; return b
    class Out:
        def __init__(s, *a, **k): pass
        def write(s, ty, co, v): out.append((clock[0], ty, co, v))
        def syn(s): out.append((clock[0], 0, 0, 0))
        def close(s): pass
    def select(r, w, x, timeout):
        if idx[0] >= len(batches): raise Stop()
        nt = batches[idx[0]][0]
        if nt <= clock[0] + timeout: clock[0] = max(clock[0], nt); return (r, [], [])
        clock[0] += timeout; return ([], [], [])
    import tpfilter
    importlib.reload(tpfilter)
    tpfilter.print = lambda *a, **k: None
    tpfilter.load_calibration(os.path.join(HERE, "..", "calibration.default.json"))
    tpfilter.UInput = Out; tpfilter.time = types.SimpleNamespace(monotonic=lambda: clock[0], sleep=lambda x: None)
    tpfilter.select = types.SimpleNamespace(select=select); tpfilter.print = lambda *a, **k: None
    tpfilter.TOTALS.clear()
    try: tpfilter.run(Src())
    except Stop: pass
    replay.totals = dict(tpfilter.TOTALS)
    return out, e

def summarize(name):
    out, e = replay(name)
    st = dict(touch=0, two=0, x=None, y=None); t_touch = None
    touches = 0; twos = 0; two_time = 0.0; touch_time = 0.0; delays = []; path = 0.0; last = None; lt = None; got2 = False
    still = []   # output position while "two" (for jitter)
    for t, ty, co, v in out:
        if ty == e.EV_KEY and co == e.BTN_TOUCH:
            st["touch"] = v
            if v: t_touch = t; got2 = False; touches += 1
        elif ty == e.EV_KEY and co == e.BTN_TOOL_DOUBLETAP:
            st["two"] = v
            if v:
                twos += 1
                if not got2 and t_touch is not None: delays.append(round(1000 * (t - t_touch))); got2 = True
        elif ty == e.EV_ABS and co == e.ABS_X: st["x"] = v
        elif ty == e.EV_ABS and co == e.ABS_Y: st["y"] = v
        elif ty == 0:
            if lt is not None and st["touch"]:
                touch_time += t - lt
                if st["two"]: two_time += t - lt
            if st["touch"] and st["x"] is not None:
                if last is not None: path += abs(st["x"] - last[0]) + abs(st["y"] - last[1])
                last = (st["x"], st["y"])
                if st["two"]: still.append(last)
            else: last = None
            lt = t
    # movement per touch (for taps this should be ~0), and the last move before each lift
    per = []; cur = 0.0; lastp = None; tch = 0
    for t, ty, co, v in out:
        if ty == e.EV_KEY and co == e.BTN_TOUCH:
            if v: cur = 0.0; lastp = None
            else: per.append(cur)
            tch = v
        elif ty == e.EV_ABS and co in (e.ABS_X, e.ABS_Y) and tch:
            k = 0 if co == e.ABS_X else 1
            if lastp is None: lastp = [None, None]
            if lastp[k] is not None: cur += abs(v - lastp[k])
            lastp[k] = v
    per.sort()
    # smoothness while two fingers are down: share of 10 ms steps in which the output did not move although
    # the scroll was going on (a still step between two moving ones = a visible stutter)
    ys = []; cur = None; two_on = 0; last_t = None
    for t, ty, co, v in out:
        if ty == e.EV_KEY and co == e.BTN_TOOL_DOUBLETAP: two_on = v
        elif ty == e.EV_ABS and co in (e.ABS_X, e.ABS_Y) and two_on: cur = (cur or 0) + 1
        elif ty == 0 and two_on:
            ys.append((t, cur or 0)); cur = 0
    # evenness of the scroll: the output position every 10 ms; how much does the step size change from one
    # step to the next, compared with the step size itself (0 = perfectly even motion)
    pos = []; px = py = None; two_on = 0
    for t, ty, co, v in out:
        if ty == e.EV_KEY and co == e.BTN_TOOL_DOUBLETAP: two_on = v; px = py = None if not v else px
        elif ty == e.EV_ABS and co == e.ABS_X: px = v
        elif ty == e.EV_ABS and co == e.ABS_Y: py = v
        elif ty == 0 and two_on and px is not None and py is not None: pos.append((t, px, py))
    grid = []; k = 0
    if pos:
        t = pos[0][0]
        while t <= pos[-1][0]:
            while k + 1 < len(pos) and pos[k + 1][0] <= t: k += 1
            grid.append((pos[k][1], pos[k][2])); t += 0.01
    st_ = [abs(b[0] - a[0]) + abs(b[1] - a[1]) for a, b in zip(grid, grid[1:])]
    mv = [(a, b) for a, b in zip(st_, st_[1:]) if a + b > 6]            # only while it is moving
    uneven = sum(abs(a - b) for a, b in mv) / max(1e-9, sum((a + b) / 2 for a, b in mv))
    gaps = [b[0] - a[0] for a, b in zip(ys, ys[1:]) if b[0] - a[0] < 0.2]
    stutter = 100.0 * sum(1 for g in gaps if g > 0.018) / max(1, len(gaps))
    return dict(uneven=uneven, stutter=stutter, glides=replay.totals.get("glides", 0), per_touch_median=per[len(per) // 2] if per else 0, touches=touches, twos=twos, two_pct=100 * two_time / max(touch_time, 1e-9), delays=delays, path=path, still=still, n_out=sum(1 for o in out if o[1] == 0))

if __name__ == "__main__":
    print("%-13s %-8s %-9s %-7s %-9s %-9s %-10s %-9s %s" % ("capture", "touches", "glides", "uneven", "move/touch", "2f starts", "2f time %", "out frames", "delay touch->two (ms)"))
    for nm in STEPS:
        if not os.path.exists(os.path.join(CAP, nm + ".csv")): continue
        r = summarize(nm)
        print("%-13s %-8d %-9d %-7.2f %-9d %-9d %-10.1f %-9d %s" % (nm, r["touches"], r["glides"], r["uneven"], r["per_touch_median"], r["twos"], r["two_pct"], r["n_out"], r["delays"][:12]))
