package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"stasis/internal/app"
	"stasis/internal/autostart"
	"stasis/internal/tray"
)

//go:embed all:frontend/dist
var assets embed.FS

// quitOnSignal makes SIGTERM/SIGINT (logout, shutdown, kill) really quit.
// Wails handles them too, but as a close request, which OnBeforeClose turns
// into hide-to-tray — so stasis would linger until SIGKILLed, leaving every
// process it had paused frozen.
func quitOnSignal(ctx context.Context) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-ch
		tray.Quit(ctx)
	}()
}

func main() {
	// The tray icon runs as an unprivileged helper subprocess (see
	// internal/tray) since the privileged (root) process can't join the
	// login session's D-Bus. Dispatch to that mode before any of the
	// normal root/flag handling below.
	if len(os.Args) > 2 && os.Args[1] == tray.HelperFlag {
		tray.RunHelper(os.Args[2])
		return
	}

	limitGB := flag.Float64("limit-gb", 2.0, "memory threshold in GiB before a tracked process is paused")
	reserveGB := flag.Float64("reserve-gb", 2.0, "keep at least this much total system RAM free; tracked processes get paused (largest first) if total usage climbs past (total RAM - this), to head off the Linux OOM killer")
	flag.Parse()

	if os.Geteuid() != 0 && !generatingBindings {
		fmt.Fprintln(os.Stderr, "stasis must run as root (SIGSTOP/SIGKILL on arbitrary PIDs requires it).")
		fmt.Fprintln(os.Stderr, "Relaunch with: sudo -E ./stasis")
		os.Exit(1)
	}

	// First successful run installs a login autostart entry so the user
	// doesn't need a separate setup step; a marker file makes this a
	// no-op on every later run.
	if !generatingBindings {
		if err := autostart.EnsureInstalled(); err != nil {
			fmt.Fprintln(os.Stderr, "autostart: not installed:", err)
		}
	}

	limitBytes := uint64(*limitGB * 1024 * 1024 * 1024)
	reserveBytes := uint64(*reserveGB * 1024 * 1024 * 1024)
	a := app.New(limitBytes, reserveBytes)

	err := wails.Run(&options.App{
		Title:            "stasis",
		Width:            1280,
		Height:           1000,
		MinWidth:         1024,
		MinHeight:        820,
		StartHidden:      true,
		AssetServer:      &assetserver.Options{Assets: assets},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup: func(ctx context.Context) {
			quitOnSignal(ctx)
			a.Startup(ctx)
			trayRunning := tray.StartParent(ctx, func() { a.SetVisible(true) })
			if !trayRunning {
				// No tray icon means nothing could ever reveal a hidden
				// window — show it instead of starting invisible.
				wailsRuntime.WindowShow(ctx)
				a.SetVisible(true)
			}
		},
		OnShutdown: func(ctx context.Context) {
			tray.Stop()
			a.Shutdown(ctx)
		},
		// Closing the window (X button) hides it instead of quitting, so
		// monitoring keeps running in the background; only the tray's Quit
		// item actually exits the app. runtime.Quit() (called by the tray)
		// routes through this same hook, so check WantsQuit to tell the two
		// apart instead of always hiding.
		OnBeforeClose: func(ctx context.Context) (prevent bool) {
			if tray.WantsQuit() {
				return false
			}
			wailsRuntime.WindowHide(ctx)
			a.SetVisible(false)
			return true
		},
		Bind: []any{a},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err.Error())
		os.Exit(1)
	}
}
