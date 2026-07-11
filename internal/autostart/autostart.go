// Package autostart self-installs a login autostart entry the first time
// stasis runs successfully, so "install the package, run it once" is
// enough — no separate setup step. Gated by a marker file so it only
// happens once; the user can still remove the autostart entry by hand
// and it won't come back.
package autostart

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

func userHomeAndIDs() (home string, uid, gid int, ok bool) {
	sudoUser := os.Getenv("SUDO_USER")
	if sudoUser == "" {
		return "", 0, 0, false
	}
	u, err := user.Lookup(sudoUser)
	if err != nil {
		return "", 0, 0, false
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	return u.HomeDir, uid, gid, true
}

// packagedExe is where the .deb installs the binary — the only path the
// packaged sudoers rule (NOPASSWD) covers, and therefore the only one an
// autostart entry can launch without a password prompt at login (which
// has no terminal to answer it, so sudo would just fail silently).
const packagedExe = "/opt/stasis/stasis"

// EnsureInstalled writes a login autostart .desktop entry for the
// currently-running binary, once. No-op if it's already been done (marker
// file present), if we can't resolve the original login user (e.g. not
// launched via sudo), or if this isn't the packaged binary — a dev build's
// path isn't in sudoers, so its autostart entry could never launch.
// Errors are non-fatal to the caller — this is a convenience, not core
// functionality.
func EnsureInstalled() error {
	home, uid, gid, ok := userHomeAndIDs()
	if !ok {
		return nil
	}

	markerPath := filepath.Join(home, ".config", "stasis", ".autostart-installed")
	if _, err := os.Stat(markerPath); err == nil {
		return nil // already done
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve own executable path: %w", err)
	}
	if exe != packagedExe {
		return nil // dev build: don't install an entry that can't start
	}

	autostartDir := filepath.Join(home, ".config", "autostart")
	if err := os.MkdirAll(autostartDir, 0755); err != nil {
		return err
	}
	desktopPath := filepath.Join(autostartDir, "stasis.desktop")

	icon := findIcon(exe)
	content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=stasis
Comment=Memory monitor that pauses runaway processes
Exec=sudo --preserve-env=DISPLAY,WAYLAND_DISPLAY,XDG_RUNTIME_DIR,XAUTHORITY,DBUS_SESSION_BUS_ADDRESS %s
Icon=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, exe, icon)

	if err := os.WriteFile(desktopPath, []byte(content), 0644); err != nil {
		return err
	}
	chown(desktopPath, uid, gid)

	if err := os.MkdirAll(filepath.Dir(markerPath), 0755); err != nil {
		return err
	}
	chown(filepath.Dir(markerPath), uid, gid)
	if err := os.WriteFile(markerPath, []byte("installed\n"), 0644); err != nil {
		return err
	}
	chown(markerPath, uid, gid)

	return nil
}

// findIcon looks for an appicon.png next to the binary (packaged layout,
// e.g. /opt/stasis/appicon.png) or one directory up (dev repo layout,
// build/bin/stasis -> build/appicon.png). Falls back to no icon.
func findIcon(exe string) string {
	dir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(dir, "appicon.png"),
		filepath.Join(dir, "..", "appicon.png"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func chown(path string, uid, gid int) {
	_ = os.Chown(path, uid, gid)
}
