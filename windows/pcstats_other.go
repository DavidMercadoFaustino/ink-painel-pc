//go:build !windows

package main

// The PC tab's system numbers are only collected on Windows for now (pcstats_windows.go).
// On Linux the tab still gets the AI quotas and GitHub.

func sampleSystem() *pcSys { return nil }

func topProcesses(int) []pcProc { return nil }
