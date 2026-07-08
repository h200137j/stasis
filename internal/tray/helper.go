package tray

import (
	"bufio"
	_ "embed"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/energye/systray"
)

//go:embed assets/tray.png
var iconPNG []byte

// RunHelper is the entry point for the unprivileged tray-icon subprocess
// (main() dispatches to this when argv[1] == HelperFlag). It dials the
// privileged parent's unix socket, shows the actual tray icon/menu (this
// process runs as the login user, so it can register on the session
// D-Bus), forwards menu clicks to the parent, and renders tracked-process
// previews the parent pushes down. Blocks until the tray is closed; the
// caller should exit right after.
func RunHelper(sockPath string) {
	sock, err := net.Dial("unix", sockPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tray helper: failed to connect to parent:", err)
		os.Exit(1)
	}

	systray.Run(func() {
		systray.SetIcon(iconPNG)
		systray.SetTitle("stasis")
		systray.SetTooltip("stasis — memory monitor")

		preview := make([]*systray.MenuItem, MaxTrackedInMenu)
		for i := range preview {
			item := systray.AddMenuItem("", "")
			item.Click(func() { fmt.Fprintln(sock, cmdShow) })
			item.Hide()
			preview[i] = item
		}

		systray.AddSeparator()

		show := systray.AddMenuItem("Show", "Show the stasis window")
		show.Click(func() { fmt.Fprintln(sock, cmdShow) })

		systray.AddSeparator()

		quit := systray.AddMenuItem("Quit", "Quit stasis")
		quit.Click(func() { fmt.Fprintln(sock, cmdQuit) })

		// Parent -> helper: tracked-process preview updates, and detects
		// the parent going away (app quit some other way), in which case
		// we should tear down our own tray icon too.
		go func() {
			scanner := bufio.NewScanner(sock)
			for scanner.Scan() {
				line := scanner.Text()
				if rest, ok := strings.CutPrefix(line, cmdTracked+"\t"); ok {
					applyPreview(preview, rest)
				}
			}
			systray.Quit()
		}()
	}, func() {
		sock.Close()
	})
}

// applyPreview updates the preview menu items from a "name,rss;name,rss"
// line pushed by the parent, showing only entries with data and hiding the
// rest.
func applyPreview(items []*systray.MenuItem, line string) {
	var entries []string
	if line != "" {
		entries = strings.Split(line, ";")
	}
	for i, item := range items {
		if i >= len(entries) {
			item.Hide()
			continue
		}
		parts := strings.SplitN(entries[i], ",", 2)
		if len(parts) != 2 {
			item.Hide()
			continue
		}
		rss, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			item.Hide()
			continue
		}
		item.SetTitle(parts[0] + " — " + humanize(rss))
		item.Show()
	}
}

func humanize(bytes uint64) string {
	const gib = 1024 * 1024 * 1024
	const mib = 1024 * 1024
	if bytes >= gib {
		return fmt.Sprintf("%.2f GiB", float64(bytes)/gib)
	}
	return fmt.Sprintf("%.2f MiB", float64(bytes)/mib)
}
