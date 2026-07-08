#!/usr/bin/env bash
# Installs a login autostart entry for stasis, so it launches hidden in the
# tray on every login instead of needing to be started by hand.
#
# stasis needs root (SIGSTOP/SIGKILL on arbitrary PIDs), so the autostart
# entry runs it via `sudo -E`. This only works passwordlessly if `sudo -n
# true` already succeeds for your user on this machine — if it doesn't,
# either configure passwordless sudo for the stasis binary specifically, or
# switch the Exec line below to `pkexec` (which will prompt for a password
# via a graphical dialog on every login instead).
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="$REPO_DIR/build/bin/stasis"
ICON="$REPO_DIR/build/appicon.png"
AUTOSTART_DIR="$HOME/.config/autostart"
DESKTOP_FILE="$AUTOSTART_DIR/stasis.desktop"

if [ ! -x "$BIN" ]; then
    echo "error: $BIN not found or not executable. Run 'wails build -tags webkit2_41' first." >&2
    exit 1
fi

mkdir -p "$AUTOSTART_DIR"

cat > "$DESKTOP_FILE" <<EOF
[Desktop Entry]
Type=Application
Name=stasis
Comment=Memory monitor that pauses runaway processes
Exec=sudo -E "$BIN" --limit-gb 2
Icon=$ICON
Terminal=false
X-GNOME-Autostart-enabled=true
EOF

echo "Installed $DESKTOP_FILE"
echo "stasis will launch hidden in the tray on your next login."
echo "To undo: rm '$DESKTOP_FILE' (or run scripts/uninstall-autostart.sh)"
