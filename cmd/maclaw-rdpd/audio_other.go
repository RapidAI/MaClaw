//go:build !windows

package main

import "github.com/RapidAI/CodeClaw/rdpd"

func registerPlatformAudio(_ *rdpd.Server) func() {
	return func() {}
}
