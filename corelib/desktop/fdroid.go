package desktop

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Official F-Droid is the default app store on maclaw-redroid phones and
// tablets. It is not baked into /system: desktopd installs this pinned APK
// over adb after boot. The helpers here only build argv; they never run adb
// and they never fetch the APK.

const (
	// FDroidPackage is the official client package name.
	FDroidPackage = "org.fdroid.fdroid"
	// FDroidVersionName is the pinned release name (2.0.3).
	FDroidVersionName = "2.0.3"
	// FDroidMinVersionCode is the lowest versionCode that counts as present.
	// A lower code, or a missing package, is (re)installed.
	FDroidMinVersionCode = 2000053
	// FDroidAPKURL is the official download. Do not substitute another store.
	FDroidAPKURL = "https://f-droid.org/F-Droid.apk"
	// FDroidAPKSHA256 is the pinned digest of that URL as of 2026-12-03.
	// A mismatch must refuse install; it must not fall back to another file.
	FDroidAPKSHA256 = "dac55a0d17b1edf7e7286b48cfbd70c7c52fbb32a00af062c68830a437c47959"
)

// FDroidPackagePathADBArgs is `adb -s <serial> shell pm path org.fdroid.fdroid`.
// An empty path means the package is not installed.
func FDroidPackagePathADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "pm", "path", FDroidPackage)
}

// FDroidPackageListADBArgs is `adb -s <serial> shell pm list packages
// org.fdroid.fdroid`. This is the presence probe to use: `pm path` exits
// non-zero when the package is absent and the adb client reports that as a
// failed command. `pm list packages` exits zero either way.
func FDroidPackageListADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "pm", "list", "packages", FDroidPackage)
}

// FDroidVersionCodeADBArgs is `adb -s <serial> shell dumpsys package
// org.fdroid.fdroid`. Callers parse versionCode from the text; dumpsys is
// used because `pm dump` is not stable across the redroid images we boot.
func FDroidVersionCodeADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "dumpsys", "package", FDroidPackage)
}

// FDroidInstallADBArgs is `adb -s <serial> install -r <host-apk-path>`.
// apkPath must be a host filesystem path with no newlines, NULs, or leading
// dash, so it cannot be smuggled into a second adb argument.
func FDroidInstallADBArgs(hostPort int, apkPath string) ([]string, error) {
	apkPath = strings.TrimSpace(apkPath)
	if err := ValidFDroidAPKPath(apkPath); err != nil {
		return nil, err
	}
	return RedroidADBArgs(hostPort, "install", "-r", apkPath), nil
}

// ValidFDroidAPKPath rejects paths that could change the adb argv. A space is
// allowed (Windows cache dirs) because the runner passes argv, not a shell.
func ValidFDroidAPKPath(apkPath string) error {
	if reason := apkPathProblem(apkPath); reason != "" {
		return fmt.Errorf("%w: fdroid %s", ErrInvalid, reason)
	}
	return nil
}

// ValidAPKPath rejects a host path that could change the adb argv or read a
// file outside the cache directory that was hashed. A space is allowed
// (Windows cache dirs) because the runner passes argv, not a shell.
func ValidAPKPath(apkPath string) error {
	if reason := apkPathProblem(apkPath); reason != "" {
		return fmt.Errorf("%w: %s", ErrInvalid, reason)
	}
	return nil
}

// apkPathProblem is the one rule both path checks share. It returns the
// reason the path is refused, or an empty string when the path is fine.
func apkPathProblem(apkPath string) string {
	if apkPath == "" || strings.ContainsAny(apkPath, "\r\n\x00") || strings.HasPrefix(apkPath, "-") {
		return "apk path is invalid"
	}
	if !filepath.IsAbs(apkPath) {
		return "apk path must be absolute"
	}
	// "C:foo" is not absolute on Windows and would be read relative to adb's
	// cwd. A cleaned ".." must not escape the cache directory we hashed.
	if vol := filepath.VolumeName(apkPath); vol != "" && !strings.HasPrefix(apkPath, vol+string(filepath.Separator)) {
		return "apk path must be absolute"
	}
	if apkPath != filepath.Clean(apkPath) {
		return "apk path is not clean"
	}
	return ""
}

// ParseFDroidPackagePresent reports whether `pm path` printed a package path.
// "package:/data/app/.../base.apk" is present. Empty, "Error", or an
// unrelated line is not.
func ParseFDroidPackagePresent(out string) bool {
	return ParseAPKPackagePresent(out)
}

// ParseFDroidVersionCode reads the installed versionCode from dumpsys package
// output. It accepts "versionCode=2000053" and "versionCode=2000053 minSdk=...".
// Hidden API rows ("versionCode=null minSdk=...") are skipped so they cannot
// hide a missing or older install. Missing output returns ok=false so the
// caller reinstalls rather than treating a probe failure as "already new enough".
func ParseFDroidVersionCode(out string) (int, bool) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		idx := strings.Index(line, "versionCode=")
		if idx < 0 {
			continue
		}
		rest := line[idx+len("versionCode="):]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			continue
		}
		// dumpsys also prints "versionCode=N targetSdk=M" on hidden-api rows.
		// The package's own row is the one that carries minSdk=. Prefer that
		// so a null hidden-api row cannot win, and a targetSdk-only row cannot
		// be mistaken for the installed client.
		if !strings.Contains(line, "minSdk=") {
			continue
		}
		n, err := strconv.Atoi(rest[:end])
		if err != nil || n <= 0 {
			continue
		}
		return n, true
	}
	return 0, false
}
