#!/usr/bin/python3
"""End-to-end check on a real Linux machine, as root, without touching the real pad: make a fake pad with
uinput, run the filter on it, send one finger stroke and one two-finger scroll, and read what comes out of
the filtered device.   sudo python3 tests/e2e.py"""
import os, select, subprocess, sys, time
HERE = os.path.dirname(os.path.abspath(__file__)); sys.path.insert(0, os.path.join(HERE, ".."))
import evdev_lite as ev
e = ev.ecodes
NAME = "tpfilter test pad %d" % os.getpid()
cap = {e.EV_KEY: [e.BTN_LEFT, e.BTN_RIGHT, e.BTN_TOUCH, e.BTN_TOOL_FINGER, e.BTN_TOOL_DOUBLETAP, e.BTN_TOOL_TRIPLETAP],
       e.EV_ABS: [(e.ABS_X, ev.AbsInfo(0, 0, 2000, 0, 0, 0)), (e.ABS_Y, ev.AbsInfo(0, 0, 1400, 0, 0, 0)),
                  (e.ABS_PRESSURE, ev.AbsInfo(0, 0, 127, 0, 0, 0)), (e.ABS_MT_SLOT, ev.AbsInfo(0, 0, 1, 0, 0, 0)),
                  (e.ABS_MT_POSITION_X, ev.AbsInfo(0, 0, 2000, 0, 0, 0)), (e.ABS_MT_POSITION_Y, ev.AbsInfo(0, 0, 1400, 0, 0, 0))]}
pad = ev.UInput(cap, NAME, bustype=0x11, vendor=2, product=8, version=0x300, input_props=[e.INPUT_PROP_POINTER])
# TPFILTER_BIN=/path/to/tpfilter tests the Go program; without it, the Python filter
CMD = [os.environ["TPFILTER_BIN"], "run", NAME] if os.environ.get("TPFILTER_BIN") else [sys.executable, os.path.join(HERE, "..", "tpfilter.py"), NAME]
flt = subprocess.Popen(CMD, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
try:
    out = None
    for _ in range(50):
        time.sleep(0.1)
        for p in ev.list_devices():
            d = ev.InputDevice(p)
            if d.name == NAME + " filtered": out = d; break
            d.close()
        if out: break
    assert out, "the filtered device did not appear"
    oc = out.capabilities(absinfo=True)
    assert e.BTN_TOOL_DOUBLETAP in oc[e.EV_KEY] and [c for c, _ in oc[e.EV_ABS]] == [e.ABS_X, e.ABS_Y, e.ABS_PRESSURE], oc
    got = []
    def pump(t):
        end = time.time() + t
        while time.time() < end:
            r, _, _ = select.select([out.fd], [], [], 0.02)
            if r: got.extend(out.read())
    def frame(x, y, p, n, s1=None):
        pad.write(e.EV_ABS, e.ABS_X, x); pad.write(e.EV_ABS, e.ABS_Y, y); pad.write(e.EV_ABS, e.ABS_PRESSURE, p)
        pad.write(e.EV_KEY, e.BTN_TOUCH, 1 if n else 0)
        pad.write(e.EV_KEY, e.BTN_TOOL_FINGER, 1 if n == 1 else 0); pad.write(e.EV_KEY, e.BTN_TOOL_DOUBLETAP, 1 if n == 2 else 0)
        if s1: pad.write(e.EV_ABS, e.ABS_MT_SLOT, 1); pad.write(e.EV_ABS, e.ABS_MT_POSITION_X, s1[0]); pad.write(e.EV_ABS, e.ABS_MT_POSITION_Y, s1[1])
        pad.syn(); pump(0.012)
    # 1) one finger moves right; a ghost second finger flashes for two frames
    for i in range(40): frame(600 + 10 * i, 700, 116, 2 if i in (20, 21) else 1, (300 + 900 * (i % 2), 200) if i in (20, 21) else None)
    frame(1000, 700, 0, 0); pump(0.2)
    xs = [v.value for v in got if v.type == e.EV_ABS and v.code == e.ABS_X]
    two = [v for v in got if v.type == e.EV_KEY and v.code == e.BTN_TOOL_DOUBLETAP and v.value == 1]
    assert len(xs) > 25 and xs[-1] - xs[0] > 300, "one-finger motion did not come through: %s" % xs[:5]
    assert not two, "a two-frame ghost started a two-finger gesture"
    # 2) two fingers scroll down: full pressure, steady second finger
    del got[:]
    for i in range(40): frame(900, 400 + 12 * i, 126, 2, (1200, 420 + 12 * (i // 3) * 3))
    frame(900, 880, 0, 0); pump(0.6)
    two = [v for v in got if v.type == e.EV_KEY and v.code == e.BTN_TOOL_DOUBLETAP and v.value == 1]
    ys = [v.value for v in got if v.type == e.EV_ABS and v.code == e.ABS_Y]
    assert two, "two fingers were not detected"
    assert ys and max(ys) - min(ys) > 100, "the scroll did not move"
    print("ok: one finger passes, the ghost is ignored, two fingers scroll")
finally:
    flt.terminate()
    try: print(flt.communicate(timeout=3)[0].strip()[-300:])
    except Exception: pass
    pad.close()
