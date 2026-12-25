package computeruse

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// androidAppRequest builds the control request for managing Android APKs
// and apps on a phone or tablet bot's own redroid container.
func androidAppRequest(args map[string]any) (map[string]any, error) {
	action := androidAppAction(args)
	if action == "" {
		return nil, fmt.Errorf("android_app needs op=install, launch, stop or list")
	}
	req := map[string]any{"op": desktop.CtlAndroidApp, "action": action}
	switch action {
	case desktop.AndroidAppInstall:
		rawPath := StringArg(args, "path", "apk", "apk_path")
		cleanPath, err := desktop.ValidateAndroidAPKPath(rawPath)
		if err != nil {
			return nil, fmt.Errorf("android_app install needs path to an .apk file in the container: %w", err)
		}
		req["path"] = cleanPath
		if pkg := strings.TrimSpace(StringArg(args, "package", "package_name", "app_id")); pkg != "" {
			if !desktop.ValidAndroidPackageName(pkg) {
				return nil, fmt.Errorf("android_app install has invalid package name %q", pkg)
			}
			req["package"] = pkg
		}
		if act := strings.TrimSpace(StringArg(args, "activity")); act != "" {
			if !desktop.ValidAndroidActivityName(act) {
				return nil, fmt.Errorf("android_app install has invalid activity name %q", act)
			}
			req["activity"] = act
		}
	case desktop.AndroidAppLaunch:
		pkg := strings.TrimSpace(StringArg(args, "package", "package_name", "app_id"))
		if !desktop.ValidAndroidPackageName(pkg) {
			return nil, fmt.Errorf("android_app launch needs package=<applicationId> (e.g. com.example.app)")
		}
		req["package"] = pkg
		if act := strings.TrimSpace(StringArg(args, "activity")); act != "" {
			if !desktop.ValidAndroidActivityName(act) {
				return nil, fmt.Errorf("android_app launch has invalid activity name %q", act)
			}
			req["activity"] = act
		}
	case desktop.AndroidAppStop:
		pkg := strings.TrimSpace(StringArg(args, "package", "package_name", "app_id"))
		if !desktop.ValidAndroidPackageName(pkg) {
			return nil, fmt.Errorf("android_app stop needs package=<applicationId>")
		}
		req["package"] = pkg
	case desktop.AndroidAppList:
		// No extra parameters needed.
	default:
		return nil, fmt.Errorf("android_app needs op=install, launch, stop or list")
	}
	return req, nil
}

func androidAppAction(args map[string]any) string {
	for _, key := range []string{"op", "do", "kind", "input"} {
		if name := strings.ToLower(strings.TrimSpace(StringArg(args, key))); name != "" {
			return name
		}
	}
	if name := strings.ToLower(strings.TrimSpace(StringArg(args, "action"))); name != "" && name != desktop.CtlAndroidApp {
		return name
	}
	return ""
}
