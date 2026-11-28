#!/usr/bin/python3
# Fullscreen instruction window for calibrate.py. Shows /tmp/tpcap/step.txt (lines: colour, big text,
# small text), closes when the file says "quit", and reports key presses in /tmp/tpcap/in/key
# (Space or Enter = go, R = redo, Esc or Q = quit).
import gi; gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, GLib, Gdk
w = Gtk.Window(); w.fullscreen(); w.set_keep_above(True)
box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12); box.set_valign(Gtk.Align.CENTER)
box.set_margin_start(40); box.set_margin_end(40); box.set_margin_top(10); box.set_margin_bottom(10)
big = Gtk.Label(); small = Gtk.Label(); big.set_line_wrap(True); small.set_line_wrap(True)
big.set_justify(Gtk.Justification.CENTER); small.set_justify(Gtk.Justification.CENTER)
# wrap long lines inside the screen: without a width limit a label grows wider than the screen
for lab, chars in ((big, 46), (small, 80)): lab.set_max_width_chars(chars); lab.set_width_chars(chars); lab.set_xalign(0.5)
PW, PH = 360, 250       # size of the pad map on screen (it must fit under the text on a 768-pixel-high screen)
pad = Gtk.DrawingArea(); pad.set_size_request(PW, PH); pad.set_halign(Gtk.Align.CENTER)
cov = [None]            # (columns, rows, "0120...", finger x, finger y): cells 0 = not visited, 1 = a little,
                        # 2 = enough; the finger position is 0..1 across the pad, or -1 when it is not on the pad
def draw(_a, cr):
    if not cov[0]: return
    gx, gy, cells, fx, fy = cov[0]; cw, ch = PW / gx, PH / gy
    for i, c in enumerate(cells[:gx * gy]):
        x, y = i % gx, i // gx
        cr.set_source_rgb(*{"0": (.22, .22, .25), "1": (.85, .65, .1), "2": (.2, .75, .3)}.get(c, (.22, .22, .25)))
        cr.rectangle(x * cw + 2, y * ch + 2, cw - 4, ch - 4); cr.fill()
    cr.set_source_rgb(1, 1, 1); cr.set_line_width(2); cr.rectangle(1, 1, PW - 2, PH - 2); cr.stroke()
    if fx >= 0:                      # where the finger is right now
        import math
        cr.set_source_rgb(1, 1, 1); cr.arc(fx * PW, fy * PH, 9, 0, 2 * math.pi); cr.fill()
        cr.set_source_rgb(0, 0, 0); cr.set_line_width(2); cr.arc(fx * PW, fy * PH, 9, 0, 2 * math.pi); cr.stroke()
pad.connect("draw", draw)
box.pack_start(big, False, False, 0); box.pack_start(pad, False, False, 0); box.pack_start(small, False, False, 0); w.add(box)
last = [None]
def tick():
    try: t = open("/tmp/tpcap/step.txt").read()
    except OSError: return True
    if t == last[0]: return True
    last[0] = t
    P = t.split("\n") + ["", ""]
    c = [l for l in P if l.startswith("@cov ")]
    P = [l for l in P if not l.startswith("@cov ")]
    if c:
        try: _, gx, gy, cells, fx, fy = c[0].split(" "); cov[0] = (int(gx), int(gy), cells, float(fx), float(fy))
        except ValueError: cov[0] = None
    else: cov[0] = None
    pad.set_visible(bool(cov[0])); pad.queue_draw()
    L = [P[0], P[1], "\n".join(P[2:]).strip()]
    if L[0] == "quit": Gtk.main_quit(); return False
    w.override_background_color(Gtk.StateFlags.NORMAL, Gdk.RGBA(*{"red": (.75, .1, .1, 1), "green": (.05, .45, .15, 1), "yellow": (.6, .45, 0, 1)}.get(L[0], (.1, .1, .15, 1))))
    esc = GLib.markup_escape_text
    big.set_markup('<span foreground="white" font="%d" weight="bold">%s</span>' % (20 if cov[0] else 30, esc(L[1])))
    small.set_markup('<span foreground="white" font="%d">%s</span>' % (13 if cov[0] else 18, esc(L[2])))
    return True
def key(_w, ev):
    name = Gdk.keyval_name(ev.keyval) or ""
    word = {"space": "go", "Return": "go", "KP_Enter": "go", "r": "redo", "R": "redo", "Escape": "quit", "q": "quit", "Q": "quit"}.get(name)
    if word:
        try:
            with open("/tmp/tpcap/in/key.tmp", "w") as f: f.write(word)
            import os; os.replace("/tmp/tpcap/in/key.tmp", "/tmp/tpcap/in/key")
        except OSError: pass
    return True
w.connect("key-press-event", key)
def grab():
    # no mouse pointer over this window: the map shows where the finger is
    w.get_window().set_cursor(Gdk.Cursor.new_for_display(Gdk.Display.get_default(), Gdk.CursorType.BLANK_CURSOR))
    # take the keyboard, so SPACE reaches this window even if the window manager did not give it the focus
    w.present()
    seat = Gdk.Display.get_default().get_default_seat()
    ok = seat.grab(w.get_window(), Gdk.SeatCapabilities.KEYBOARD, True, None, None, None, None) == Gdk.GrabStatus.SUCCESS
    return not ok          # try again until it works
GLib.timeout_add(25, tick); w.show_all(); GLib.timeout_add(200, grab); Gtk.main()
