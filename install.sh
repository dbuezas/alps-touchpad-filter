#!/bin/sh
# Get the tpfilter program and let it install itself. Run:  sudo ./install.sh
# The program is taken from ./tpfilter if that file is there, else built with Go if Go is installed, else
# downloaded from the project's releases. It has no dependencies.
set -e
[ "$(id -u)" = 0 ] || { echo "run this as root:  sudo ./install.sh"; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=https://github.com/dbuezas/alps-touchpad-filter
case "$(uname -m)" in x86_64) A=amd64 ;; aarch64) A=arm64 ;; *) A= ;; esac
T=$(mktemp)
trap 'rm -f "$T"' EXIT
if [ -x "$HERE/tpfilter" ]; then
    cp "$HERE/tpfilter" "$T"
elif command -v go >/dev/null; then
    (cd "$HERE" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(git -C "$HERE" describe --tags --always 2>/dev/null || echo local)" -o "$T" .)
elif [ -n "$A" ] && command -v curl >/dev/null; then
    curl -fsSL -o "$T" "$REPO/releases/latest/download/tpfilter-linux-$A"
elif [ -n "$A" ] && command -v wget >/dev/null; then
    wget -q -O "$T" "$REPO/releases/latest/download/tpfilter-linux-$A"
else
    echo "could not get the tpfilter program: download it from $REPO/releases and run:  sudo ./tpfilter-linux-... install"; exit 1
fi
chmod 755 "$T"
"$T" install
