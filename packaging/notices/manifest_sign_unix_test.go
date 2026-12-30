//go:build !windows

package main

import "testing"

func isWindowsSymlinkPrivilegeErr(error) bool { return false }

func createWindowsJunctionFallback(t *testing.T, _, _ string) (string, bool) {
	t.Helper()
	return "", false
}
