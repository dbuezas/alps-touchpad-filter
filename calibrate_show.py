#!/usr/bin/python3
# Fullscreen instruction window for calibrate.py. Shows /tmp/tpcap/step.txt (lines: colour, big text,
# small text), closes when the file says "quit", and reports key presses in /tmp/tpcap/in/key
# (Space or Enter = go, R = redo, Esc or Q = quit).
import gi; gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, GLib, Gdk
w = Gtk.Window(); w.fullscreen(); w.set_keep_above(True)
box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=30); box.set_valign(Gtk.Align.CENTER)
big = Gtk.Label(); small = Gtk.Label(); big.set_line_wrap(True); small.set_line_wrap(True)
big.set_justify(Gtk.Justification.CENTER); small.set_justify(Gtk.Justification.CENTER)
box.pack_start(big, False, False, 0); box.pack_start(small, False, False, 0); w.add(box)
last = [None]
def tick():
    try: t = open("/tmp/tpcap/step.txt").read()
    except OSError: return True
    if t == last[0]: return True
    last[0] = t
    P = t.split("\n") + ["", ""]; L = [P[0], P[1], "\n".join(P[2:]).strip()]
    if L[0] == "quit": Gtk.main_quit(); return False
    w.override_background_color(Gtk.StateFlags.NORMAL, Gdk.RGBA(*{"red": (.75, .1, .1, 1), "green": (.05, .45, .15, 1), "yellow": (.6, .45, 0, 1)}.get(L[0], (.1, .1, .15, 1))))
    esc = GLib.markup_escape_text
    big.set_markup('<span foreground="white" font="38" weight="bold">%s</span>' % esc(L[1]))
    small.set_markup('<span foreground="white" font="22">%s</span>' % esc(L[2]))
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
    # take the keyboard, so SPACE reaches this window even if the window manager did not give it the focus
    w.present()
    seat = Gdk.Display.get_default().get_default_seat()
    ok = seat.grab(w.get_window(), Gdk.SeatCapabilities.KEYBOARD, True, None, None, None, None) == Gdk.GrabStatus.SUCCESS
    return not ok          # try again until it works
GLib.timeout_add(50, tick); w.show_all(); GLib.timeout_add(200, grab); Gtk.main()
