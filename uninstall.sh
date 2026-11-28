#!/bin/sh
# Remove the touchpad filter. The real touchpad works again as before. Run:  sudo ./uninstall.sh
[ "$(id -u)" = 0 ] || { echo "run this as root:  sudo ./uninstall.sh"; exit 1; }
systemctl disable --now tpfilter 2>/dev/null
rm -f /etc/systemd/system/tpfilter.service /etc/X11/xorg.conf.d/40-tpfilter.conf /usr/local/sbin/tpfilter-calibrate /etc/xdg/autostart/tpfilter-tray.desktop
rm -rf /opt/tpfilter
systemctl daemon-reload
echo "Removed. Your calibration and recordings are still in /etc/tpfilter and /var/lib/tpfilter (delete them if you like)."
