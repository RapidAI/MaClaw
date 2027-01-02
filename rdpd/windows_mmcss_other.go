//go:build !windows

package rdpd

func boostThreadMMCSS(string) func() { return func() {} }
