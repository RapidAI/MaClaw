//go:build !windows

package rdpd

// IsParsecVDDInstalled always returns false on non-Windows hosts.
func IsParsecVDDInstalled() bool { return false }
