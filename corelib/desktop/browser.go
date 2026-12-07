package desktop

import (
	"strings"
)

// The browser on a phone or tablet is what lets a bot do a web task on a
// device that has no Chromium and no CDP. It is not baked into /system:
// desktopd installs this pinned APK over adb after boot, the same way the
// F-Droid client and the ADBKeyBoard IME are installed. The helpers here
// only build argv; they never run adb and never fetch the APK.
//
// The pinned build is the DuckDuckGo Privacy Browser from F-Droid. It is the
// one browser in that store that ships an x86_64 build, which is what a
// redroid container runs: the Firefox build there is armeabi only, so it
// cannot be installed on the tablet at all.
const (
	// BrowserPackage is the pinned browser package name.
	BrowserPackage = "com.duckduckgo.mobile.android"
	// BrowserVersionCode is the pinned versionCode (5.304.0).
	BrowserVersionCode = 53040000
	// BrowserAPKURL is the official download. Do not substitute another store.
	BrowserAPKURL = "https://f-droid.org/repo/com.duckduckgo.mobile.android_53040000.apk"
	// BrowserAPKSHA256 is the pinned digest of that URL as of 2026-12-07.
	// A mismatch must refuse install; it must not fall back to another file.
	BrowserAPKSHA256 = "480d35685894f0df48e1881ad3cb87e0103273d7e4675e3a8213560b4a7f4b26"
	// BrowserMaxAPKBytes bounds the download. The APK is about 99 MiB.
	BrowserMaxAPKBytes = 128 << 20
)

// BrowserPackageListADBArgs is `adb -s <serial> shell pm list packages
// com.duckduckgo.mobile.android`. This is the presence probe to use:
// `pm path` exits non-zero when the package is absent and the adb client
// reports that as a failed command. `pm list packages` exits zero either way.
func BrowserPackageListADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "pm", "list", "packages", BrowserPackage)
}

// BrowserVersionCodeADBArgs is `adb -s <serial> shell dumpsys package
// com.duckduckgo.mobile.android`. Callers parse versionCode from the text;
// dumpsys is used because `pm dump` is not stable across the redroid images
// we boot.
func BrowserVersionCodeADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "dumpsys", "package", BrowserPackage)
}

// BrowserInstallADBArgs is `adb -s <serial> install -r <host-apk-path>`.
// apkPath must be a host filesystem path with no newlines, NULs, or leading
// dash, so it cannot be smuggled into a second adb argument.
func BrowserInstallADBArgs(hostPort int, apkPath string) ([]string, error) {
	apkPath = strings.TrimSpace(apkPath)
	if err := ValidAPKPath(apkPath); err != nil {
		return nil, err
	}
	return RedroidADBArgs(hostPort, "install", "-r", apkPath), nil
}
