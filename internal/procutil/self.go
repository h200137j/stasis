package procutil

import (
	"bytes"
	"os"
	"strconv"
)

// IsSelf reports whether pid is this process or one of its descendants (the
// tray helper and WebKit's web/network processes). None of them may ever be
// paused or capped: a frozen stasis can't show its window, answer an alert,
// or resume anything it paused.
func IsSelf(pid int32) bool {
	self := int32(os.Getpid())
	// The depth bound only guards against a loop if PIDs are recycled mid-walk.
	for depth := 0; pid > 1 && depth < 64; depth++ {
		if pid == self {
			return true
		}
		pid = parentPID(pid)
	}
	return false
}

// SelfName returns this process's name as FindByNames would see it.
func SelfName() string {
	return readComm(int32(os.Getpid()))
}

// parentPID returns pid's parent, or 0 if it can't be read.
func parentPID(pid int32) int32 {
	var buf [512]byte
	n, err := readSmall(procPath(pid, "stat"), buf[:])
	if err != nil {
		return 0
	}
	// "pid (comm) state ppid ...": comm may itself contain spaces or
	// parentheses, so parse from the last ')'.
	stat := buf[:n]
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 2 {
		return 0
	}
	ppid, err := strconv.ParseInt(string(fields[1]), 10, 32)
	if err != nil {
		return 0
	}
	return int32(ppid)
}
