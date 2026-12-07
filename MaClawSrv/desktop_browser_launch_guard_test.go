package main

import "testing"

// The desktop runs one browser, with the person's login and every gate.
// A second browser started from the shell has none of that: it opens a
// scratch profile, the site answers with a login wall, and its window
// keeps reloading in front of the person (bot_7d3043e8ffd973a4,
// run_c458d0a9 on 2026-12-07).
func TestDesktopRefuseBrowserLaunch(t *testing.T) {
	for _, cmd := range []string{
		"chromium https://www.jd.com/",
		"chromium --user-data-dir=/tmp/jdtest --no-sandbox https://www.jd.com/",
		"/usr/bin/chromium --headless --dump-dom https://search.jd.com/Search?keyword=water",
		"google-chrome --no-sandbox https://www.jd.com",
		"chromium-browser https://m.jd.com",
		"nohup chromium --user-data-dir=/tmp/x https://m.jd.com &",
		"bash -c \"chromium --user-data-dir=/tmp/x https://m.jd.com\"",
		"echo ok; chromium https://m.jd.com",
	} {
		if err := desktopRefuseBrowserLaunch(cmd); err == nil {
			t.Fatalf("%q was not refused", cmd)
		}
	}
	for _, cmd := range []string{
		"ps aux | grep chromium",
		"ls -la /usr/lib/chromium",
		"which chromium",
		"pkill chromium",
		"cat /etc/chromium/policies",
		"echo chromium",
		"ls -la /tmp/jdtest",
		"wmctrl -a chromium",
	} {
		if err := desktopRefuseBrowserLaunch(cmd); err != nil {
			t.Fatalf("%q refused: %v", cmd, err)
		}
	}
}
