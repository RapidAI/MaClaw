package desktop

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
)

// ADBKeyBoard is the open-source input method that turns an adb broadcast
// into typed text. `adb shell input text` only carries ASCII, so CJK — and
// every character the device shell would refuse to parse — needs a real
// input method on the device. The APK is not baked into the image:
// desktopd installs this pinned build over adb after boot. The helpers here
// only build argv and payloads; they never run adb and they never fetch the
// APK.
//
// The pinned build is ADBKeyBoard 2.0 as F-Droid serves it. F-Droid signs
// its own builds and lists the same digest in its signed index, so the
// pinned hash below can be checked against a second source.
//
// Two properties of this build matter on the device. It registers the
// broadcast receiver when its input view is created, so the first text
// lands after a field on the device has been focused once. And it targets
// SDK 29, which is what the redroid images this service boots run
// (Android 12): an app that targets an older SDK keeps the platform's
// legacy receiver behavior on newer releases, but upstream's own newer
// build is the one that registers the receiver as exported everywhere.
// A device on Android 13 or newer needs that newer build, not this one.
const (
	// ADBKeyboardPackage is the ADBKeyBoard package name.
	ADBKeyboardPackage = "com.android.adbkeyboard"
	// ADBKeyboardIME is the input method id `ime enable` and `ime set`
	// take. The IME only receives a broadcast while it is the current
	// input method, so this id is the gate of the text channel.
	ADBKeyboardIME = "com.android.adbkeyboard/.AdbIME"
	// ADBKeyboardAPKURL is the official F-Droid download. Do not
	// substitute another store.
	ADBKeyboardAPKURL = "https://f-droid.org/repo/com.android.adbkeyboard_2.apk"
	// ADBKeyboardAPKSHA256 is the pinned digest of that URL as of
	// 2026-12-04. F-Droid's signed index lists the same hash for
	// com.android.adbkeyboard_2.apk. A mismatch must refuse install; it
	// must not fall back to another file.
	ADBKeyboardAPKSHA256 = "f9446fd3d7f775a764eb0df696b6819a7f3a4ea85bd17871855848ef72d6bb21"
	// ADBKeyboardMaxAPKBytes is the size cap. The APK is about 17 KiB;
	// 1 MiB leaves headroom and still rejects a swapped payload.
	ADBKeyboardMaxAPKBytes = 1 << 20
	// ADBKeyboardTextAction is the broadcast the IME listens for. The
	// payload is base64, so no byte of the text reaches the device
	// shell.
	ADBKeyboardTextAction = "ADB_INPUT_B64"
)

// androidIMEPayloadRE is what the base64 payload may look like. The device
// shell re-parses the adb line, so the payload must not be able to carry a
// metacharacter. The standard base64 alphabet cannot.
var androidIMEPayloadRE = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)

// ParseAPKPackageListed reports whether `pm list packages` printed exactly
// this package name. The name must match whole: a package whose name only
// starts with the wanted one is a different package.
func ParseAPKPackageListed(out, name string) bool {
	want := "package:" + name
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// ParseAPKPackagePresent reports whether `pm path` printed a package path.
// "package:/data/app/.../base.apk" is present. Empty, "Error", or an
// unrelated line is not.
func ParseAPKPackagePresent(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "package:") {
			continue
		}
		// pm path prints "package:<apk>". An empty path is not installed.
		if strings.TrimSpace(strings.TrimPrefix(line, "package:")) != "" {
			return true
		}
	}
	return false
}

// ADBKeyboardPackagePathADBArgs is `adb -s <serial> shell pm path
// com.android.adbkeyboard`. An empty path means the package is not
// installed.
func ADBKeyboardPackagePathADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "pm", "path", ADBKeyboardPackage)
}

// ADBKeyboardPackageListADBArgs is `adb -s <serial> shell pm list packages
// com.android.adbkeyboard`. This is the presence probe to use: `pm path`
// exits non-zero when the package is absent, and the adb client reports
// that as a failed command, so a caller cannot tell "the package is
// missing" from "the device did not answer". `pm list packages` exits zero
// either way and prints the name when the package is there.
func ADBKeyboardPackageListADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "pm", "list", "packages", ADBKeyboardPackage)
}

// ADBKeyboardIMEEnableADBArgs is `adb -s <serial> shell ime enable
// com.android.adbkeyboard/.AdbIME`. Enabling is idempotent.
func ADBKeyboardIMEEnableADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "ime", "enable", ADBKeyboardIME)
}

// ADBKeyboardIMESetADBArgs is `adb -s <serial> shell ime set
// com.android.adbkeyboard/.AdbIME`. The IME must be the current one or a
// broadcast never reaches it.
func ADBKeyboardIMESetADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "ime", "set", ADBKeyboardIME)
}

// ADBKeyboardCurrentIMEADBArgs is `adb -s <serial> shell settings get secure
// default_input_method`. It prints the current input method id, or null.
func ADBKeyboardCurrentIMEADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "settings", "get", "secure", "default_input_method")
}

// ADBKeyboardInstallADBArgs is `adb -s <serial> install -r <host-apk-path>`.
// apkPath must be a host filesystem path with no newlines, NULs, or leading
// dash, so it cannot be smuggled into a second adb argument.
func ADBKeyboardInstallADBArgs(hostPort int, apkPath string) ([]string, error) {
	apkPath = strings.TrimSpace(apkPath)
	if err := ValidAPKPath(apkPath); err != nil {
		return nil, err
	}
	return RedroidADBArgs(hostPort, "install", "-r", apkPath), nil
}

// ADBKeyboardTextBase64 encodes text for the IME broadcast. The IME decodes
// it inside the app, so the device shell never sees a byte of the text: it
// only ever sees the base64 alphabet. Text that does not encode to that
// alphabet is refused.
func ADBKeyboardTextBase64(text string) (string, error) {
	if text == "" {
		return "", fmt.Errorf("%w: text is empty", ErrInvalid)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if !androidIMEPayloadRE.MatchString(encoded) {
		return "", fmt.Errorf("%w: text does not encode to a shell-safe payload", ErrInvalid)
	}
	return encoded, nil
}

// ADBKeyboardTextBroadcastADBArgs is `adb -s <serial> shell am broadcast -a
// ADB_INPUT_B64 --es msg <base64>`. The broadcast carries the text into the
// focused field of the device.
func ADBKeyboardTextBroadcastADBArgs(hostPort int, text string) ([]string, error) {
	encoded, err := ADBKeyboardTextBase64(text)
	if err != nil {
		return nil, err
	}
	return RedroidADBArgs(hostPort, "shell", "am", "broadcast",
		"-a", ADBKeyboardTextAction, "--es", "msg", encoded), nil
}
