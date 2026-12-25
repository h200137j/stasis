//go:build bindings

package main

// generatingBindings is true only in the throwaway binary `wails build`
// compiles and runs, as the current user, to generate frontend/wailsjs. That
// run never starts the app, so it needs neither root nor autostart.
const generatingBindings = true
