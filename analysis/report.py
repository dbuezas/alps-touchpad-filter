"""Draw what the calibration found: one self-contained HTML page with inline SVG (no libraries needed).

    python3 analysis/report.py [captures-dir] [out.html]
"""
import html, math, os, statistics as S, sys
import frames, model

GX, GY = 10, 7          # heatmap cells across the pad
RNG = [0, 1, 0, 1]   # the pad's coordinate range; write() sets it

def have(name): return os.path.exists(os.path.join(frames.CAP, name + ".csv"))
def load_all(names): return [f for n in names if have(n) for f in frames.load(n)]

def grid(fr, cond, fn, min_n=6):
    cells = [[[] for _ in range(GX)] for _ in range(GY)]
    for f in fr:
        if cond(f): cells[max(0, min(GY - 1, (f["y"] - RNG[2]) * GY // max(1, RNG[3] - RNG[2])))][max(0, min(GX - 1, (f["x"] - RNG[0]) * GX // max(1, RNG[1] - RNG[0])))].append(f["p"])
    return [[fn(sorted(c)) if len(c) >= min_n else None for c in row] for row in cells]
def pct(q): return lambda c: c[min(len(c) - 1, int(q * len(c)))]

def colour(v, lo, hi):
    """blue (low) -> white -> orange (high)"""
    t = 0.5 if hi == lo else max(0.0, min(1.0, (v - lo) / (hi - lo)))
    a, b = ((38, 84, 160), (245, 245, 245)) if t < 0.5 else ((245, 245, 245), (214, 96, 30))
    u = t * 2 if t < 0.5 else t * 2 - 2 + 1
    return "rgb(%d,%d,%d)" % tuple(round(a[i] + (b[i] - a[i]) * u) for i in range(3))

def heat(title, note, g, lo, hi):
    cw, ch = 46, 38; o = ['<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">' % (html.escape(title), html.escape(note), GX * cw + 2, GY * ch + 2, GX * cw + 2)]
    for y, row in enumerate(g):
        for x, v in enumerate(row):
            fill = "#ddd" if v is None else colour(v, lo, hi)
            o.append('<rect x="%d" y="%d" width="%d" height="%d" fill="%s" stroke="#fff"/>' % (x * cw + 1, y * ch + 1, cw, ch, fill))
            o.append('<text x="%d" y="%d" text-anchor="middle" font-size="13" fill="#222">%s</text>' % (x * cw + 1 + cw / 2, y * ch + 1 + ch / 2 + 5, "·" if v is None else "%d" % v))
    o.append('</svg></figure>'); return "".join(o)

def lines(title, note, series, xmax, xlabel, ymax=None, w=560, h=240, shade=None):
    """series: list of (name, colour, [(x, y)...])"""
    ymax = ymax or max([y for _, _, pts in series for _, y in pts] + [1e-9]) * 1.05
    L, B, T, R = 46, 30, 8, 8
    X = lambda x: L + (w - L - R) * x / xmax; Y = lambda y: h - B - (h - B - T) * min(y, ymax) / ymax
    o = ['<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">' % (html.escape(title), html.escape(note), w, h, w)]
    for a, b, col in (shade or []): o.append('<rect x="%.1f" y="%d" width="%.1f" height="%d" fill="%s" opacity=".25"/>' % (X(a), T, X(b) - X(a), h - B - T, col))
    o.append('<path d="M%d %d V%d H%d" fill="none" stroke="#888"/>' % (L, T, h - B, w - R))
    for i in range(6):
        xv = xmax * i / 5; o.append('<text x="%.1f" y="%d" font-size="11" text-anchor="middle" fill="#555">%g</text>' % (X(xv), h - B + 14, round(xv, 1)))
    o.append('<text x="%d" y="%d" font-size="11" text-anchor="end" fill="#555">%s</text>' % (w - R, h - 2, html.escape(xlabel)))
    o.append('<text x="%d" y="%d" font-size="11" fill="#555">%g</text>' % (2, T + 10, round(ymax, 2)))
    for k, (name, col, pts) in enumerate(series):
        if pts: o.append('<path d="M%s" fill="none" stroke="%s" stroke-width="2"/>' % (" L".join("%.1f %.1f" % (X(x), Y(y)) for x, y in pts), col))
        o.append('<text x="%d" y="%d" font-size="12" fill="%s">— %s</text>' % (L + 8 + 135 * (k % 4), T + 12 + 14 * (k // 4), col, html.escape(name)))
    o.append('</svg></figure>'); return "".join(o)

def bars(title, note, labels, values, w=420, h=200):
    m = max(abs(v) for v in values) or 1; L, B, T = 10, 34, 8; bw = (w - 2 * L) / len(values); mid = T + (h - B - T) / 2
    o = ['<figure><figcaption><b>%s</b><br>%s</figcaption><svg viewBox="0 0 %d %d" width="%d">' % (html.escape(title), html.escape(note), w, h, w),
         '<line x1="%d" x2="%d" y1="%.1f" y2="%.1f" stroke="#888"/>' % (L, w - L, mid, mid)]
    for i, (lab, v) in enumerate(zip(labels, values)):
        hh = (h - B - T) / 2 * abs(v) / m; y = mid - hh if v > 0 else mid
        o.append('<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>' % (L + i * bw + 3, y, bw - 6, hh, "#d6601e" if v > 0 else "#2654a0"))
        o.append('<text x="%.1f" y="%.1f" font-size="11" text-anchor="middle" fill="#222">%+.1f</text>' % (L + i * bw + bw / 2, y - 3 if v > 0 else y + hh + 12, v))
        o.append('<text x="%.1f" y="%d" font-size="11" text-anchor="middle" fill="#555">%s</text>' % (L + i * bw + bw / 2, h - 8, html.escape(str(lab))))
    o.append('</svg></figure>'); return "".join(o)

def hist(fr, cond):
    c = [0] * 128
    for f in fr:
        if cond(f): c[max(0, min(127, f["p"]))] += 1
    n = sum(c) or 1; return [(p, 100.0 * v / n) for p, v in enumerate(c)]

def write(capdir, cal, out):
    frames.CAP = capdir
    RNG[:] = cal.get("range") or frames.pad_range(capdir) or RNG
    model.PB = cal["hmm"]["pb"]; model.P_MIN = cal["press"]["off"]       # the same bands and limits as the filter
    one = load_all(["one_normal", "one_strokes"]); light = load_all(["one_light"])
    near = load_all(["near"]); two = load_all(["two_still", "two_slow", "two_side"])
    t1 = lambda f: f["touch"] and f["p"] >= cal["press"]["off"]
    P = ['<!doctype html><meta charset="utf-8"><title>Touchpad calibration</title><style>body{font:15px/1.45 system-ui,sans-serif;max-width:1180px;margin:24px auto;padding:0 16px;color:#222;background:#fafafa}'
         'figure{display:inline-block;vertical-align:top;margin:10px 14px 18px 0}figcaption{font-size:13px;color:#444;max-width:520px;margin-bottom:6px}h2{margin-top:34px;border-bottom:1px solid #ccc}svg{background:#fff;border:1px solid #ddd}</style>',
         '<h1>Touchpad calibration report</h1>' + ('<p style="background:#dff3e3;border:1px solid #6bb37a;padding:10px 14px;border-radius:6px"><b>The calibration is finished.</b> The filter now uses these values. You can close this page.</p>' if cal.get("active") else '') + '<p>Made %s from the recordings in <code>%s</code>. The pad is drawn as you see it from above; numbers are the pad\'s pressure value (0-127). The maps cover the full range the pad reports (x %d-%d, y %d-%d); cells that no finger can reach stay grey.</p>' % ((html.escape(cal.get("made", "?")), html.escape(capdir)) + tuple(RNG))]
    # --- 1) pressure over the pad ---
    P.append("<h2>1. Pressure in each area of the pad</h2><p>If these maps are not even, the pad is more sensitive in some places than in others. Grey cells had too few samples.</p>")
    g_one = grid(one, lambda f: t1(f) and f["n"] == 1, pct(0.5)); P.append(heat("One finger, normal pressure", "median pressure", g_one, 95, 125))
    if light: g_l = grid(light, lambda f: f["touch"], pct(0.5)); P.append(heat("One finger, very light touch", "median pressure", g_l, 80, 125))
    g_near = grid(near, lambda f: f["touch"], pct(0.9)) if near else None
    if near: P.append(heat("Near, not touching (finger on 1 mm cardboard)", "90th percentile: what a hovering finger can reach", g_near, 0, 110))
    if two: P.append(heat("Two fingers", "median pressure (126 = the pad's maximum)", grid(two, lambda f: f["touch"] and f["n"] >= 2, pct(0.5)), 100, 127))
    if light and near:
        g_lo = grid(light, lambda f: f["touch"], pct(0.1))
        m = [[None if a is None or b is None else a - b for a, b in zip(ra, rb)] for ra, rb in zip(g_lo, g_near)]
        P.append(heat("Room between 'near' and 'light touch'", "lightest touches (10th percentile) minus near (90th). Blue or below 0 = the pad cannot tell them apart there", m, -15, 40))
    if cal.get("pmap"):
        P.append(heat("Learned: pressure where a touch starts", "the filter uses this per-area value instead of one fixed number", cal["pmap"]["down"], 80, 115))
    # --- 2) pressure distributions ---
    P.append("<h2>2. How often each pressure value occurs</h2>")
    P.append(lines("Pressure by situation", "percent of frames at each pressure value. Where curves overlap, pressure alone cannot decide.",
                   [("near (cardboard)", "#888", hist(near, lambda f: f["touch"])), ("light touch", "#2a9d8f", hist(light, lambda f: f["touch"])),
                    ("one finger", "#2654a0", hist(one, lambda f: t1(f) and f["n"] == 1)), ("two fingers", "#d6601e", hist(two, lambda f: f["touch"] and f["n"] >= 2))], 127, "pressure", ymax=30))
    # --- 3) what the model learned ---
    h = cal["hmm"]
    P.append("<h2>3. What the finger-count model learned</h2><p>Each bar is how strongly one clue speaks for <span style='color:#d6601e'>two fingers</span> (up) or <span style='color:#2654a0'>one finger</span> (down). The filter adds the three clues for every report from the pad and keeps a running total.</p>")
    P.append(bars("Clue 1: the pad's own finger count", "the pad is wrong about 10 % of the time, so this alone is weak", ["1", "2", "3+"], h["count"]))
    P.append(bars("Clue 2: pressure", "below each limit; the last bar is the pad's maximum", ["<%d" % v if v < 999 else "max" for v in h["pb"]], h["press"], w=520))
    P.append(bars("Clue 3: the second-finger position", "a real finger moves in small steps, a ghost jumps far", ["no news", "first seen", "small step", "far jump"], h["slot"]))
    # --- 4) ghosts ---
    P.append("<h2>4. Ghost fingers</h2>")
    gd = []; tt = 0.0
    for nm in ("one_normal", "one_strokes"):
        if not have(nm): continue
        fr = frames.load(nm); tt += sum(fr[i]["t"] - fr[i - 1]["t"] for i in range(1, len(fr)) if fr[i]["touch"])
        gd += [1000 * (fr[b]["t"] - fr[a]["t"]) + 10 for a, b in frames.runs(fr, lambda f: f["touch"] and f["n"] >= 2)]
    bins = [0] * 21
    for d in gd: bins[min(20, int(d // 20))] += 1
    P.append(lines("How long a ghost lasts", "%d ghost fingers in %.0f s of one-finger use (%.1f per second); the last point is 400 ms and more" % (len(gd), tt, len(gd) / max(tt, 1e-9)),
                   [("number of ghosts", "#a33", [(i * 20, v) for i, v in enumerate(bins)])], 400, "ms"))
    # --- 5) the model at work ---
    if have("one_then_two"):
        fr = frames.load("one_then_two"); ft = model.feats(fr); lp = math.log(0.25); st = 1; pr = []; dec = []; low = 0.0
        llr = [dict(zip((1, 2, 3), h["count"])), dict(enumerate(h["press"])), dict(zip(("none", "first", "near", "far"), h["slot"]))]
        for t, f in ft:
            p = 1 / (1 + math.exp(-lp)); p = p * 0.995 + (1 - p) * 0.005
            lp = max(-12, min(12, math.log(p / (1 - p)) + llr[0][f[0]] + llr[1][f[1]] + llr[2][f[2]])); p = 1 / (1 + math.exp(-lp))
            if st == 1 and p > 0.98: st = 2
            elif st == 2 and p < 0.05: st = 1
            pr.append((t, p)); dec.append((t, st))
        shade = []; a = None
        for t, s_ in dec:
            if s_ == 2 and a is None: a = t
            if s_ == 1 and a is not None: shade.append((a, t, "#d6601e")); a = None
        if a is not None: shade.append((a, dec[-1][0], "#d6601e"))
        tm = fr[-1]["t"]
        P.append("<h2>5. The model at work</h2><p>Recording: one finger moves all the time, and a second finger comes and goes. Orange background = the filter says \"two fingers\".</p>")
        P.append(lines("The pad's own count", "1, 2, 3 or 4 fingers as the pad reports it: it flickers", [("pad count / 4", "#888", [(f["t"], f["n"] / 4) for f in fr if f["touch"]])], tm, "seconds", ymax=1.05, w=1100, h=150, shade=shade))
        P.append(lines("The model's belief in 'two fingers'", "0 = surely one finger, 1 = surely two", [("probability", "#d6601e", pr)], tm, "seconds", ymax=1.05, w=1100, h=170, shade=shade))
    open(out, "w").write("\n".join(P))
    return out

if __name__ == "__main__":
    import train
    capdir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(frames.HERE, "..", "captures")
    out = sys.argv[2] if len(sys.argv) > 2 else "report.html"
    print("wrote", write(capdir, train.calibrate(capdir), out))
