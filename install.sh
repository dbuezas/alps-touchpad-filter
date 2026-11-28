#!/bin/sh
# Install the touchpad filter. Run:  sudo ./install.sh
# The filter is one program without dependencies. It is taken from ./tpfilter if that file is there, else
# built with Go if Go is installed, else downloaded from the project's releases.
# The calibration and the tray icon still need python3 with GTK 3 (desktop systems have both).
set -e
[ "$(id -u)" = 0 ] || { echo "run this as root:  sudo ./install.sh"; exit 1; }
command -v python3 >/dev/null || { echo "python3 is needed"; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
D=/opt/tpfilter
mkdir -p "$D/analysis"
REPO=https://github.com/dbuezas/alps-touchpad-filter
case "$(uname -m)" in x86_64) A=amd64 ;; aarch64) A=arm64 ;; *) A= ;; esac
if [ -x "$HERE/tpfilter" ]; then
    install -m 755 "$HERE/tpfilter" "$D/tpfilter"
elif command -v go >/dev/null; then
    (cd "$HERE" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(git -C "$HERE" describe --tags --always 2>/dev/null || echo local)" -o "$D/tpfilter" .)
elif [ -n "$A" ] && command -v curl >/dev/null; then
    curl -fsSL -o "$D/tpfilter.new" "$REPO/releases/latest/download/tpfilter-linux-$A" && chmod 755 "$D/tpfilter.new" && mv "$D/tpfilter.new" "$D/tpfilter"
elif [ -n "$A" ] && command -v wget >/dev/null; then
    wget -q -O "$D/tpfilter.new" "$REPO/releases/latest/download/tpfilter-linux-$A" && chmod 755 "$D/tpfilter.new" && mv "$D/tpfilter.new" "$D/tpfilter"
fi
[ -x "$D/tpfilter" ] || { echo "could not get the tpfilter program: put it next to install.sh (from $REPO/releases)"; exit 1; }
"$D/tpfilter" version >/dev/null || { echo "the tpfilter program does not run on this machine"; exit 1; }
install -m 755 "$HERE/calibrate.py" "$HERE/tptray.py" "$D/"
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
