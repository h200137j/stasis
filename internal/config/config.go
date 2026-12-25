// Package config persists small bits of user configuration across
// restarts. stasis runs as root, so state is split by trust level:
//
//   - The watched-name list and limits live in the login user's home
//     (~/.config/stasis/config.json, resolved via SUDO_USER). Harmless if
//     tampered with — they only select which processes get monitored and when.
//   - Anything stasis *executes or writes as root* — service stop/start
//     commands and buffer-pool file paths — comes only from compiled-in
//     defaults overlaid by the root-owned system config
//     (/etc/stasis/config.json). If those were read from the user's home,
//     any process running as the user could edit them and turn stasis
//     into a passwordless root shell (the packaged sudoers rule lets
//     sudo-group members run stasis without a password).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
)

// systemPath is the root-owned config file for privileged settings. Only
// root can write it (assuming standard /etc permissions), so commands in
// it are as trusted as the binary itself.
const systemPath = "/etc/stasis/config.json"

// Config is the merged view handed to the app: WatchedNames from the user
// config, everything else from defaults + the system config.
type Config struct {
	WatchedNames []string `json:"watchedNames"`
	// LimitGB / ReserveGB are the thresholds saved from the UI, in GiB, or 0
	// if never saved. From the user config: like the watch list, they only
	// affect when watched processes get paused.
	LimitGB   float64 `json:"limitGB"`
	ReserveGB float64 `json:"reserveGB"`
	// StopCommands / StartCommands map a lowercased process name to shell
	// commands that cleanly stop and start that service (e.g. "mysqld" ->
	// "/opt/lampp/lampp stopmysql" / "... startmysql"). Names with both get
	// a "Restart service" button, and — combined with a BufferPoolPaths
	// entry — a "Cold restart" button (stop, truncate the dump file, start).
	// Read from the system config only; ignored in the user config.
	StopCommands  map[string]string `json:"stopCommands"`
	StartCommands map[string]string `json:"startCommands"`
	// RestartCommands is the legacy single-string form ("stop && start").
	// Still honored (system config only) for restart, but a compound
	// string can't have the buffer-pool truncation inserted mid-way, so
	// such names never get a cold restart.
	RestartCommands map[string]string `json:"restartCommands"`
	// BufferPoolPaths maps a lowercased process name to its InnoDB/Aria
	// buffer-pool dump file (e.g. "/opt/lampp/var/mysql/ib_buffer_pool").
	// Read from the system config only.
	BufferPoolPaths map[string]string `json:"bufferPoolPaths"`
}

func userDir() (string, error) {
	home := ""
	if sudoUser := os.Getenv("SUDO_USER"); sudoUser != "" {
		if u, err := user.Lookup(sudoUser); err == nil {
			home = u.HomeDir
		}
	}
	if home == "" {
		home = os.Getenv("HOME")
	}
	if home == "" {
		return "", fmt.Errorf("cannot resolve a home directory to store config in")
	}
	return filepath.Join(home, ".config", "stasis"), nil
}

func userPath() (string, error) {
	d, err := userDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.json"), nil
}

// Load returns the merged config: watch list and limits from the user file,
// privileged fields from the system file. Either file being absent just
// leaves its fields zero — first run has neither.
func Load() (Config, error) {
	var cfg Config

	if p, err := userPath(); err == nil {
		var userCfg Config
		if readJSON(p, &userCfg) == nil {
			// Only the watch list and limits are trusted from the user file; command
			// maps a pre-split config may still carry there are ignored.
			cfg.WatchedNames = userCfg.WatchedNames
			cfg.LimitGB = userCfg.LimitGB
			cfg.ReserveGB = userCfg.ReserveGB
		}
	}

	var sysCfg Config
	if readJSON(systemPath, &sysCfg) == nil {
		cfg.StopCommands = sysCfg.StopCommands
		cfg.StartCommands = sysCfg.StartCommands
		cfg.RestartCommands = sysCfg.RestartCommands
		cfg.BufferPoolPaths = sysCfg.BufferPoolPaths
	}
	return cfg, nil
}

func readJSON(path string, into *Config) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// userFile is everything stasis writes to the user config. Privileged fields
// are never written there — /etc/stasis/config.json is edited by hand, as
// root, only.
type userFile struct {
	WatchedNames []string `json:"watchedNames"`
	LimitGB      float64  `json:"limitGB,omitempty"`
	ReserveGB    float64  `json:"reserveGB,omitempty"`
}

// saveMu serializes updateUser's read-modify-write.
var saveMu sync.Mutex

// SaveWatchedNames writes the watch list to the user config file, keeping
// the saved limits.
func SaveWatchedNames(names []string) error {
	return updateUser(func(f *userFile) { f.WatchedNames = names })
}

// SaveLimits writes the thresholds to the user config file, keeping the
// saved watch list.
func SaveLimits(limitGB, reserveGB float64) error {
	return updateUser(func(f *userFile) { f.LimitGB, f.ReserveGB = limitGB, reserveGB })
}

// updateUser applies change to the user config file, creating it and its
// directory if needed. Since stasis runs as root, newly created files/dirs
// are chowned to the original login user (via SUDO_UID/SUDO_GID) so they
// don't end up root-owned inside the user's own home directory.
func updateUser(change func(*userFile)) error {
	saveMu.Lock()
	defer saveMu.Unlock()
	d, err := userDir()
	if err != nil {
		return err
	}
	p, err := userPath()
	if err != nil {
		return err
	}
	var f userFile
	if data, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(data, &f) // unreadable: start over, as Load does
	}
	change(&f)

	dirExisted := true
	if _, statErr := os.Stat(d); os.IsNotExist(statErr) {
		dirExisted = false
	}
	if err := os.MkdirAll(d, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, data, 0644); err != nil {
		return err
	}
	if !dirExisted {
		chownToSudoUser(d)
	}
	chownToSudoUser(p)
	return nil
}

func chownToSudoUser(path string) {
	uidStr, gidStr := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID")
	if uidStr == "" || gidStr == "" {
		return
	}
	uid, err1 := strconv.Atoi(uidStr)
	gid, err2 := strconv.Atoi(gidStr)
	if err1 != nil || err2 != nil {
		return
	}
	_ = os.Chown(path, uid, gid)
}
