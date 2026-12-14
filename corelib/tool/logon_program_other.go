//go:build !windows

package tool

func LogonPathDirs() []string { return nil }

func programCandidates(name string) []string { return []string{name} }

func programPathIsLocal(string) bool { return true }
