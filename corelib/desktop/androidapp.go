package desktop

import (
	"fmt"
	"regexp"
	"strings"
)

// Android app management actions accepted by CtlAndroidApp.
const (
	AndroidAppInstall = "install"
	AndroidAppLaunch  = "launch"
	AndroidAppStop    = "stop"
	AndroidAppList    = "list"
)

// AndroidAppActions is the enum exposed to the model for action=android_app.
var AndroidAppActions = []string{
	AndroidAppInstall,
	AndroidAppLaunch,
	AndroidAppStop,
	AndroidAppList,
}

var (
	androidPackageRE  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
	androidActivityRE = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)
)

// ValidAndroidPackageName reports whether pkg is a syntactically valid
// Android applicationId / package name with no shell metacharacters.
func ValidAndroidPackageName(pkg string) bool {
	pkg = strings.TrimSpace(pkg)
	return len(pkg) > 0 && len(pkg) <= 200 && androidPackageRE.MatchString(pkg)
}

// ValidAndroidActivityName reports whether activity is a safe Android
// component class name (e.g. ".MainActivity" or "com.example.MainActivity").
func ValidAndroidActivityName(activity string) bool {
	activity = strings.TrimSpace(activity)
	return len(activity) > 0 && len(activity) <= 200 && !strings.HasPrefix(activity, "-") && androidActivityRE.MatchString(activity)
}

// ValidateAndroidAPKPath validates a container path to an .apk file.
func ValidateAndroidAPKPath(path string) (string, error) {
	clean, err := ContainerPath(path)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".apk") {
		return "", fmt.Errorf("android_app install path must end with .apk")
	}
	return clean, nil
}

// AndroidAppInstallADBArgs builds `adb -s <serial> install -r <hostAPKPath>`.
func AndroidAppInstallADBArgs(port int, hostAPKPath string) ([]string, error) {
	hostAPKPath = strings.TrimSpace(hostAPKPath)
	if hostAPKPath == "" || strings.HasPrefix(hostAPKPath, "-") {
		return nil, fmt.Errorf("invalid host apk path")
	}
	return RedroidADBArgs(port, "install", "-r", "-d", hostAPKPath), nil
}

// AndroidAppLaunchADBArgs builds the adb argv to launch pkg (optionally a
// specific activity) on a redroid device.
func AndroidAppLaunchADBArgs(port int, pkg, activity string) ([]string, error) {
	pkg = strings.TrimSpace(pkg)
	if !ValidAndroidPackageName(pkg) {
		return nil, fmt.Errorf("invalid Android package name %q", pkg)
	}
	activity = strings.TrimSpace(activity)
	if activity != "" {
		if !ValidAndroidActivityName(activity) {
			return nil, fmt.Errorf("invalid Android activity name %q", activity)
		}
		return RedroidADBArgs(port, "shell", "am", "start", "-n", pkg+"/"+activity), nil
	}
	return RedroidADBArgs(port, "shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1"), nil
}

// AndroidAppStopADBArgs builds `adb -s <serial> shell am force-stop <pkg>`.
func AndroidAppStopADBArgs(port int, pkg string) ([]string, error) {
	pkg = strings.TrimSpace(pkg)
	if !ValidAndroidPackageName(pkg) {
		return nil, fmt.Errorf("invalid Android package name %q", pkg)
	}
	return RedroidADBArgs(port, "shell", "am", "force-stop", pkg), nil
}

// AndroidAppListADBArgs builds `adb -s <serial> shell pm list packages -3`.
func AndroidAppListADBArgs(port int) []string {
	return RedroidADBArgs(port, "shell", "pm", "list", "packages", "-3")
}
