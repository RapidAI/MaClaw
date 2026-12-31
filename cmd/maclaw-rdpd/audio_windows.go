//go:build windows

package main

import "github.com/RapidAI/CodeClaw/rdpd"

func registerPlatformAudio(srv *rdpd.Server) func() {
	audio := rdpd.NewWindowsAudioBackend()
	srv.RegisterAudio("primary", audio)
	return func() {
		_ = audio.Close()
	}
}
