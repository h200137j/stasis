package procutil

import "syscall"

// Pause freezes a process in place with SIGSTOP. The kernel suspends
// scheduling for every thread in the process immediately; it keeps its
// memory resident but does no further work until resumed, which is what
// stops a runaway process from growing further while we alert the user.
func Pause(pid int32) error {
	return syscall.Kill(int(pid), syscall.SIGSTOP)
}

// Resume reverses Pause with SIGCONT.
func Resume(pid int32) error {
	return syscall.Kill(int(pid), syscall.SIGCONT)
}

// Terminate sends SIGKILL. Unlike SIGTERM this cannot be caught or
// ignored by the target, so it is guaranteed to free the memory.
func Terminate(pid int32) error {
	return syscall.Kill(int(pid), syscall.SIGKILL)
}

// Exists reports whether pid is still alive, using the POSIX convention
// that signal 0 performs error checking without actually sending anything.
func Exists(pid int32) bool {
	return syscall.Kill(int(pid), syscall.Signal(0)) == nil
}
