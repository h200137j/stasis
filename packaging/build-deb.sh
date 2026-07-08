#!/usr/bin/env bash
# Builds stasis_<version>_amd64.deb from the already-built
# build/bin/stasis binary. Run `wails build -tags webkit2_41` first.
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${1:-0.1.0}"
PKG_DIR="$(mktemp -d)"
trap 'rm -rf "$PKG_DIR"' EXIT

BIN="$REPO_DIR/build/bin/stasis"
ICON="$REPO_DIR/build/appicon.png"
if [ ! -x "$BIN" ]; then
    echo "error: $BIN not found. Run 'wails build -tags webkit2_41' first." >&2
    exit 1
fi

mkdir -p "$PKG_DIR/DEBIAN" "$PKG_DIR/opt/stasis" "$PKG_DIR/usr/share/applications" "$PKG_DIR/etc/sudoers.d"

install -m 0755 "$BIN" "$PKG_DIR/opt/stasis/stasis"
install -m 0644 "$ICON" "$PKG_DIR/opt/stasis/appicon.png"
install -m 0644 "$REPO_DIR/packaging/stasis.desktop" "$PKG_DIR/usr/share/applications/stasis.desktop"
install -m 0440 "$REPO_DIR/packaging/stasis.sudoers" "$PKG_DIR/etc/sudoers.d/stasis"

cat > "$PKG_DIR/DEBIAN/control" <<EOF
Package: stasis
Version: $VERSION
Section: utils
Priority: optional
Architecture: amd64
Depends: libwebkit2gtk-4.1-0, libgtk-3-0, sudo
Maintainer: stasis
Description: Memory monitor that pauses runaway processes
 stasis watches memory usage of chosen processes (grouped by name),
 pausing, capping, or alerting on them before the Linux OOM killer has
 to step in. Runs hidden in the system tray; auto-tracks watched names
 across restarts.
EOF

cat > "$PKG_DIR/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
chmod 0755 /opt/stasis/stasis
if [ -f /etc/sudoers.d/stasis ]; then
    chmod 0440 /etc/sudoers.d/stasis
    if ! visudo -c -f /etc/sudoers.d/stasis >/dev/null 2>&1; then
        echo "stasis: /etc/sudoers.d/stasis failed validation, removing it" >&2
        rm -f /etc/sudoers.d/stasis
    fi
fi
exit 0
EOF
chmod 0755 "$PKG_DIR/DEBIAN/postinst"

cat > "$PKG_DIR/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = "purge" ] || [ "$1" = "remove" ]; then
    rm -f /etc/sudoers.d/stasis
fi
exit 0
EOF
chmod 0755 "$PKG_DIR/DEBIAN/postrm"

OUT="$REPO_DIR/stasis_${VERSION}_amd64.deb"
dpkg-deb --root-owner-group --build "$PKG_DIR" "$OUT"
echo "Built $OUT"
