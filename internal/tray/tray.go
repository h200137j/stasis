// Package tray adds a system tray icon so stasis can run hidden in the
// background instead of always showing a window.
//
// stasis runs entirely as root (needed for SIGSTOP/SIGKILL on arbitrary
// PIDs), but a tray icon has to register itself on the desktop session's
// D-Bus (StatusNotifierItem). Session D-Bus daemons reject connections
// authenticating as a different UID than the session owner, so root can't
// join it directly (confirmed: godbus's EXTERNAL auth gets a "broken pipe"
// from the daemon). Instead, the tray icon itself runs in a small
// unprivileged helper subprocess (launched as the original login user via
// `sudo -u`), which talks back to this privileged process over a unix
// socket for the only two things it needs to trigger: show the window, or
// quit the app.
package tray

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// HelperFlag is the argv[1] value that switches main() into helper mode
// (see RunHelper) instead of starting the Wails app.
const HelperFlag = "--tray-helper"

const (
	cmdShow    = "S" // helper -> parent: show the window
	cmdQuit    = "Q" // helper -> parent: quit the app
	cmdTracked = "T" // parent -> helper: tracked-process summary line
)

// MaxTrackedInMenu caps how many tracked processes are listed in the tray
// menu (the menu is a quick-glance preview, not the full dashboard).
const MaxTrackedInMenu = 4

// ProcSummary is the minimal per-process info shown in the tray menu.
type ProcSummary struct {
	Name string
	RSS  uint64
}

var (
	listener net.Listener
	helper   *exec.Cmd

	connMu sync.Mutex
	conn   net.Conn
	// lastPushed is the last preview line sent on conn, so an unchanged
	// preview isn't re-sent (each one costs the helper several D-Bus
	// signals). Reset on every new connection.
	lastPushed string

	quitRequested atomic.Bool
)

// WantsQuit reports whether a real quit was requested (the tray's Quit item
// or a termination signal). wails.Run's
// Quit() also routes through OnBeforeClose (same as a window-manager close
// request), so OnBeforeClose needs this to tell "user clicked the tray's
// Quit" (let it through) apart from "user clicked the window's own close
// button" (hide to tray instead) — otherwise a real quit request would
// just get silently turned into another hide.
func WantsQuit() bool {
	return quitRequested.Load()
}

func socketPath() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return "", fmt.Errorf("XDG_RUNTIME_DIR not set")
	}
	return filepath.Join(dir, "stasis-tray.sock"), nil
}

// StartParent launches the unprivileged tray-helper subprocess and listens
// for its commands, reporting whether the tray is actually running. If
// SUDO_USER isn't set (stasis wasn't launched via `sudo`, so there's no
// unprivileged user to drop to) or XDG_RUNTIME_DIR is missing, it logs a
// warning and returns false — the caller should show the window instead,
// since with no tray icon there'd be no way to ever reveal it. onShow is
// called whenever the tray's Show item reveals the window, so the app can
// track visibility.
func StartParent(ctx context.Context, onShow func()) bool {
	sockPath, err := socketPath()
	if err != nil {
		log.Println("tray: disabled:", err)
		return false
	}
	sudoUser := os.Getenv("SUDO_USER")
	if sudoUser == "" {
		log.Println("tray: disabled: not launched via sudo, no unprivileged user to run the tray icon as")
		return false
	}

	os.Remove(sockPath) // clear a stale socket from a previous unclean exit
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Println("tray: disabled: failed to listen on", sockPath, err)
		return false
	}
	// Listener is created by root; the helper connects as the unprivileged
	// login user, so it needs write access to the socket too.
	if err := os.Chmod(sockPath, 0777); err != nil {
		log.Println("tray: disabled: failed to chmod", sockPath, err)
		l.Close()
		return false
	}
	listener = l

	exe, err := os.Executable()
	if err != nil {
		log.Println("tray: disabled: could not resolve own executable path:", err)
		l.Close()
		listener = nil
		return false
	}

	helper = exec.Command("sudo", "-u", sudoUser, "env",
		"DISPLAY="+os.Getenv("DISPLAY"),
		"WAYLAND_DISPLAY="+os.Getenv("WAYLAND_DISPLAY"),
		"XAUTHORITY="+os.Getenv("XAUTHORITY"),
		"XDG_RUNTIME_DIR="+os.Getenv("XDG_RUNTIME_DIR"),
		exe, HelperFlag, sockPath,
	)
	helper.Stdout = os.Stdout
	helper.Stderr = os.Stderr
	if err := helper.Start(); err != nil {
		log.Println("tray: disabled: failed to start tray helper:", err)
		l.Close()
		listener = nil
		helper = nil
		return false
	}

	go acceptLoop(ctx, l, onShow)
	return true
}

func acceptLoop(ctx context.Context, l net.Listener, onShow func()) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return // listener closed, Stop() was called
		}
		go handleConn(ctx, conn, onShow)
	}
}

func handleConn(ctx context.Context, c net.Conn, onShow func()) {
	connMu.Lock()
	conn = c
	lastPushed = ""
	connMu.Unlock()
	defer func() {
		connMu.Lock()
		if conn == c {
			conn = nil
		}
		connMu.Unlock()
		c.Close()
	}()

	scanner := bufio.NewScanner(c)
	for scanner.Scan() {
		switch scanner.Text() {
		case cmdShow:
			PresentWindow(ctx)
			if onShow != nil {
				onShow()
			}
		case cmdQuit:
			Quit(ctx)
		}
	}
	if err := scanner.Err(); err != nil {
		log.Println("tray: helper connection read error:", err)
	}
}

// Quit exits the app for real, bypassing the hide-to-tray close behaviour.
func Quit(ctx context.Context) {
	quitRequested.Store(true)
	wailsRuntime.Quit(ctx)
}

// PresentWindow shows the window and brings it to the front. WindowShow
// alone only un-hides it; on Linux, Wails implements WindowUnminimise as
// gtk_window_present, which also restores and raises it.
func PresentWindow(ctx context.Context) {
	wailsRuntime.WindowShow(ctx)
	wailsRuntime.WindowUnminimise(ctx)
}

// PushTracked sends the current tracked-process list to the tray helper so
// its menu can show a quick-glance preview. Only the first MaxTrackedInMenu
// entries are sent. A no-op if the tray is disabled or the helper isn't
// connected yet.
func PushTracked(items []ProcSummary) {
	if len(items) > MaxTrackedInMenu {
		items = items[:MaxTrackedInMenu]
	}
	entries := make([]string, len(items))
	for i, it := range items {
		entries[i] = it.Name + "," + strconv.FormatUint(it.RSS, 10)
	}
	line := cmdTracked + "\t" + strings.Join(entries, ";")

	connMu.Lock()
	c := conn
	if c == nil || line == lastPushed {
		connMu.Unlock()
		return
	}
	lastPushed = line
	connMu.Unlock()
	fmt.Fprintln(c, line)
}

// Stop closes the helper socket and terminates the tray-helper subprocess.
// Call from OnShutdown so the tray icon doesn't linger after the app exits.
func Stop() {
	if listener != nil {
		listener.Close()
		listener = nil
	}
	if helper != nil && helper.Process != nil {
		helper.Process.Kill()
		helper = nil
	}
	if sockPath, err := socketPath(); err == nil {
		os.Remove(sockPath)
	}
}
