//go:build !windows

package main

import "syscall"

// processAlive: the process still runs (the start-time check is Windows only).
func processAlive(pid int, _ string) bool {
	return syscall.Kill(pid, 0) == nil
}
