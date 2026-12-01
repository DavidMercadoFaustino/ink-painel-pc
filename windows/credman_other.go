//go:build !windows

package main

// Credential Manager is Windows only (credman_windows.go).
func readGenericCredential(string) (string, bool) { return "", false }
