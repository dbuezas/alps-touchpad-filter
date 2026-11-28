#!/usr/bin/python3
"""Tray icon for the touchpad filter. It runs as the logged-in user (it is started with the desktop):
switch the filter between "on", "one finger only" and "off", start the calibration, open the report.
It talks to the filter through /run/tpfilter/ctl and reads /run/tpfilter/state. Needs GTK 3 for Python."""
import json, os, socket, subprocess, sys
import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, GLib

CTL, STATE = "/run/tpfilter/ctl", "/run/tpfilter/state"
REPORT = "/var/lib/tpfilter/report.html"
MODES = [("on", "Filter on, with two-finger scrolling"),
         ("single", "Filter on, one finger only (nothing can scroll by mistake)"),
         ("raw", "No filter, with two-finger scrolling (the touchpad's own data)"),
         ("off", "Filter off (the touchpad as it is when the filter is not installed)")]
ICONS = {"on": "input-touchpad", "single": "input-touchpad", "raw": "touchpad-disabled", "off": "touchpad-disabled", None: "dialog-warning"}

def state():
    """what the filter says about itself, or {} when it is not running"""
    # systemd removes /run/tpfilter when the filter stops, so the file is there only while it runs
    try:
        with open(STATE) as f: return json.load(f)
    except (OSError, ValueError): return {}

def send(mode):
    try:
        s = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM); s.sendto(mode.encode(), CTL); s.close()
    except OSError as ex:
        d = Gtk.MessageDialog(message_type=Gtk.MessageType.ERROR, buttons=Gtk.ButtonsType.OK, text="The touchpad filter does not answer")
        d.format_secondary_text("%s\n\nIs it running?  systemctl status tpfilter" % ex); d.run(); d.destroy()
    GLib.timeout_add(300, refresh)

def calibrate(_item=None):
    # needs root: pkexec asks for the password in a normal desktop dialog
    subprocess.Popen(["pkexec", "/usr/local/sbin/tpfilter-calibrate", "--user", os.environ.get("USER", "")])

def report(_item=None):
    subprocess.Popen(["xdg-open", REPORT])

def menu():
    st = state(); m = Gtk.Menu()
    head = Gtk.MenuItem(label="Touchpad filter: " + ("running" if st else "NOT running")); head.set_sensitive(False); m.append(head)
    if st:
        pad = Gtk.MenuItem(label=st.get("pad", "no touchpad found")); pad.set_sensitive(False); m.append(pad)
    m.append(Gtk.SeparatorMenuItem())
    group = None
    for key, label in MODES:
        it = Gtk.RadioMenuItem(label=label, group=group); group = it
        it.set_active(st.get("mode") == key); it.set_sensitive(bool(st))
        it.connect("activate", lambda w, k=key: w.get_active() and k != state().get("mode") and send(k))
        m.append(it)
    m.append(Gtk.SeparatorMenuItem())
    it = Gtk.MenuItem(label="Calibrate the touchpad ... (about 5 minutes)"); it.connect("activate", calibrate); m.append(it)
    it = Gtk.MenuItem(label="Show the calibration report"); it.connect("activate", report); it.set_sensitive(os.path.exists(REPORT)); m.append(it)
    if st and not st.get("own_calibration"):
        w = Gtk.MenuItem(label="Not calibrated on this touchpad yet"); w.set_sensitive(False); m.append(w)
    m.append(Gtk.SeparatorMenuItem())
    it = Gtk.MenuItem(label="Remove this icon (until the next login)"); it.connect("activate", lambda w: Gtk.main_quit()); m.append(it)
    m.show_all(); return m

def tip(st):
    if not st: return "Touchpad filter: not running"
    return "Touchpad filter: " + dict(MODES).get(st.get("mode"), "?")

shown = [None]        # what the icon shows now

# ---- the icon: XApp's status icon where there is one (Linux Mint), else GTK's own ----
try:
    gi.require_version("XApp", "1.0")
    from gi.repository import XApp
    icon = XApp.StatusIcon(); icon.set_name("tpfilter")
    def refresh():
        st = state(); key = (st, os.path.exists(REPORT))
        if key == shown[0]: return True                 # nothing changed: do nothing
        shown[0] = key
        icon.set_icon_name(ICONS.get(st.get("mode"))); icon.set_tooltip_text(tip(st))
        m = menu(); icon.set_primary_menu(m); icon.set_secondary_menu(m); return True
except (ValueError, ImportError):
    icon = Gtk.StatusIcon()
    keep = []
    def popup(_icon, button=1, when=0):
        m = menu(); keep[:] = [m]; m.popup(None, None, Gtk.StatusIcon.position_menu, icon, button, when or Gtk.get_current_event_time())
    icon.connect("activate", popup); icon.connect("popup-menu", popup)
    def refresh():
        st = state()
        if st == shown[0]: return True
        shown[0] = st; icon.set_from_icon_name(ICONS.get(st.get("mode"))); icon.set_tooltip_text(tip(st)); icon.set_visible(True); return True

refresh(); GLib.timeout_add_seconds(5, refresh)
Gtk.main()
