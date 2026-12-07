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
		"firefox https://www.jd.com",
		"maclaw-browser https://www.jd.com",
		"browser https://www.jd.com",
		"nohup chromium --user-data-dir=/tmp/x https://m.jd.com &",
		"timeout 60 chromium https://www.jd.com",
		"sudo -u root chromium https://www.jd.com",
		"sudo -p chromium https://www.jd.com",
		"env FOO=bar chromium https://www.jd.com",
		"env -i chromium https://www.jd.com",
		"setsid chromium https://www.jd.com",
		"setsid --fork chromium https://www.jd.com",
		"nice -n 5 chromium https://www.jd.com",
		"xvfb-run -a chromium https://www.jd.com",
		"command chromium https://www.jd.com",
		"command -p chromium https://www.jd.com",
		"bash -c \"chromium --user-data-dir=/tmp/x https://m.jd.com\"",
		"echo ok; chromium https://m.jd.com",
		"echo $(chromium https://www.jd.com)",
		"echo `chromium https://www.jd.com`",
		// The shapes the second review found: a wrapper that eats the
		// program name, a wrapper behind a wrapper, a bundled shell flag,
		// and a version flag in front of a URL.
		"sudo -m chromium https://www.jd.com",
		"sudo env chromium https://www.jd.com",
		"sudo -u root env chromium https://www.jd.com",
		"nohup setsid chromium https://www.jd.com",
		"env timeout 60 chromium https://www.jd.com",
		"timeout 60s chromium https://www.jd.com",
		"timeout 5m chromium https://www.jd.com",
		"xargs chromium https://www.jd.com",
		"bash -lc \"chromium https://www.jd.com\"",
		"sh -lc \"chromium --user-data-dir=/tmp/x https://m.jd.com\"",
		"nohup bash -lc \"chromium --user-data-dir=/tmp/x https://m.jd.com\" &",
		"chromium --version https://www.jd.com",
		"chromium --help https://www.jd.com",
		"chromium -v https://www.jd.com",
	} {
		if err := desktopRefuseBrowserLaunch(cmd); err == nil {
			t.Fatalf("%q was not refused", cmd)
		}
	}
	for _, cmd := range []string{
		"ps aux | grep chromium",
		"ls -la /usr/lib/chromium",
		"which chromium",
		"command -v chromium",
		"pkill chromium",
		"pkill -f 'chromium --user-data-dir=/tmp/jdtest'",
		"cat /etc/chromium/policies",
		"echo chromium",
		"echo \"chromium is running\"",
		"grep 'chromium started' /var/log/app.log",
		"chromium --version",
		"chromium --help",
		"find . -name '*.log' | xargs rm",
		"ls -la /tmp/jdtest",
		"wmctrl -a chromium",
		"echo hello",
	} {
		if err := desktopRefuseBrowserLaunch(cmd); err != nil {
			t.Fatalf("%q refused: %v", cmd, err)
		}
	}
}

// The guard must not keep a word list of its own: every program the
// platform knows as a browser has to be refused here too, or a second
// browser finds its way back in through the next program name.
func TestDesktopRefuseBrowserLaunchCoversThePlatformBrowserList(t *testing.T) {
	for _, program := range []string{
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
		"chrome", "firefox", "firefox-esr", "maclaw-browser", "x-www-browser",
		"sensible-browser", "browser",
	} {
		if !desktopIsBrowserProgram(program) {
			t.Fatalf("%q should be a browser program for the platform", program)
		}
		if err := desktopRefuseBrowserLaunch(program + " https://www.jd.com"); err == nil {
			t.Fatalf("%q was not refused", program)
		}
	}
}
