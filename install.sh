#!/bin/sh
# Install the touchpad filter. Needs only python3 (and, for the calibration screen, GTK 3 for Python,
# which desktop systems have). Run:  sudo ./install.sh
set -e
[ "$(id -u)" = 0 ] || { echo "run this as root:  sudo ./install.sh"; exit 1; }
command -v python3 >/dev/null || { echo "python3 is needed"; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
D=/opt/tpfilter
mkdir -p "$D/analysis"
install -m 755 "$HERE/tpfilter.py" "$HERE/calibrate.py" "$HERE/tptray.py" "$D/"
install -m 644 "$HERE/evdev_lite.py" "$HERE/calibrate_show.py" "$HERE/calibration.default.json" "$D/"
install -m 644 "$HERE"/analysis/frames.py "$HERE"/analysis/model.py "$HERE"/analysis/train.py "$HERE"/analysis/report.py "$D/analysis/"
install -m 644 "$HERE/tpfilter.service" /etc/systemd/system/tpfilter.service
[ -d /etc/X11 ] && install -D -m 644 "$HERE/40-tpfilter.conf" /etc/X11/xorg.conf.d/40-tpfilter.conf
[ -d /etc/xdg/autostart ] && install -m 644 "$HERE/tpfilter-tray.desktop" /etc/xdg/autostart/tpfilter-tray.desktop
ln -sf "$D/calibrate.py" /usr/local/sbin/tpfilter-calibrate
systemctl daemon-reload
systemctl enable tpfilter >/dev/null 2>&1
systemctl restart tpfilter
sleep 2
if systemctl is-active --quiet tpfilter; then
    echo "The filter is running."
    echo "Next: 1) log out and in again (the desktop then uses the clean touchpad's settings, and shows the tray icon)"
    echo "      2) teach it your touchpad, about 5 minutes:   sudo tpfilter-calibrate"
else
    echo "The filter did not start. See:  journalctl -u tpfilter -n 20"; exit 1
fi
