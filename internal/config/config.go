// Package config persists small bits of user configuration — currently
// just the set of process names to watch — across restarts. stasis runs
// as root, so this resolves the original login user's home directory
// (via SUDO_USER) rather than writing into /root, which the user would
// never see.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// Config is the persisted, user-editable state.
type Config struct {
	WatchedNames []string `json:"watchedNames"`
	// RestartCommands maps a lowercased process name to a shell command that
	// cleanly restarts that service (e.g. "mysqld" ->
	// "/opt/lampp/lampp stopmysql && /opt/lampp/lampp startmysql"). Only names
	// with an entry here get a
	// "Restart service" button in the UI — generic re-exec of a GUI app from
	// root would lose state and break its session, so restart is opt-in per
	// known service.
	RestartCommands map[string]string `json:"restartCommands"`
	// BufferPoolPaths maps a lowercased process name to the path of its
	// InnoDB/Aria buffer-pool dump file (e.g. "mysqld" ->
	// "/opt/lampp/var/mysql/ib_buffer_pool"). Only names with an entry here
	// get a "Clear buffer pool" button — truncating that file means the
	// next clean restart comes up cold instead of immediately re-warming
	// back to its old memory footprint.
	BufferPoolPaths map[string]string `json:"bufferPoolPaths"`
}

func dir() (string, error) {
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

func path() (string, error) {
	d, err := dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.json"), nil
}

// Load reads the persisted config. Returns a zero-value Config (not an
// error) if no config file exists yet, e.g. on first run.
func Load() (Config, error) {
	p, err := path()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save writes cfg to disk, creating the config directory if needed. Since
// stasis runs as root, newly created files/dirs are chowned to the
// original login user (via SUDO_UID/SUDO_GID) so they don't end up
// root-owned inside the user's own home directory.
func Save(cfg Config) error {
	d, err := dir()
	if err != nil {
		return err
	}
	dirExisted := true
	if _, statErr := os.Stat(d); os.IsNotExist(statErr) {
		dirExisted = false
	}
	if err := os.MkdirAll(d, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	p, err := path()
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
