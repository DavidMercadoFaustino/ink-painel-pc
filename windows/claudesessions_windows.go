//go:build windows

package main

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// processAlive: the process still runs and, when Claude Code wrote its start time (a FILETIME), it is
// the same process: a session that was killed leaves its file behind, and Windows reuses PIDs.
func processAlive(pid int, procStart string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != 259 { // STILL_ACTIVE
		return false
	}
	start, err := strconv.ParseInt(procStart, 10, 64)
	if err != nil || start < 1e17 { // not a FILETIME (absent, or a WSL clock-tick count)
		return true
	}
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil {
		return true
	}
	d := int64(ftU64(c)) - start
	return d > -10_000_000 && d < 10_000_000 // within a second
}
