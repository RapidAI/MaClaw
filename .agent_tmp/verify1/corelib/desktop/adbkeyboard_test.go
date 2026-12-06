package desktop

import (
	"path/filepath"
	"testing"
)

func TestADBKeyboardIMEArgs(t *testing.T) {
	enable := ADBKeyboardIMEEnableADBArgs(5555)
	if len(enable) != 7 || enable[0] != "adb" || enable[2] != "127.0.0.1:5555" ||
		enable[3] != "shell" || enable[4] != "ime" || enable[5] != "enable" || enable[6] != ADBKeyboardIME {
		t.Fatalf("enable args %v", enable)
	}
	set := ADBKeyboardIMESetADBArgs(5555)
	if len(set) != 7 || set[5] != "set" || set[6] != ADBKeyboardIME {
		t.Fatalf("set args %v", set)
	}
	current := ADBKeyboardCurrentIMEADBArgs(5555)
	if len(current) != 8 || current[3] != "shell" || current[4] != "settings" || current[5] != "get" ||
		current[6] != "secure" || current[7] != "default_input_method" {
		t.Fatalf("current ime args %v", current)
	}
	path := ADBKeyboardPackagePathADBArgs(5555)
	if len(path) != 7 || path[4] != "pm" || path[5] != "path" || path[6] != ADBKeyboardPackage {
		t.Fatalf("package path args %v", path)
	}
	list := ADBKeyboardPackageListADBArgs(5555)
	if len(list) != 8 || list[4] != "pm" || list[5] != "list" || list[6] != "packages" || list[7] != ADBKeyboardPackage {
		t.Fatalf("package list args %v", list)
	}
}

func TestADBKeyboardTextBroadcastCarriesBase64(t *testing.T) {
	args, err := ADBKeyboardTextBroadcastADBArgs(5555, "你好")
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, arg := range args {
		joined += arg + " "
	}
	if args[3] != "shell" || args[4] != "am" || args[5] != "broadcast" ||
		args[6] != "-a" || args[7] != ADBKeyboardTextAction || args[8] != "--es" || args[9] != "msg" {
		t.Fatalf("broadcast args %v", args)
	}
	if args[10] != "5L2g5aW9" {
		t.Fatalf("payload %q", args[10])
	}
	if !androidIMEPayloadRE.MatchString(args[10]) {
		t.Fatalf("payload %q is not shell-safe", args[10])
	}
	if _, err := ADBKeyboardTextBroadcastADBArgs(5555, ""); err == nil {
		t.Fatal("empty text was accepted")
	}
}

func TestADBKeyboardInstallArgsRejectABadPath(t *testing.T) {
	if _, err := ADBKeyboardInstallADBArgs(5555, "relative.apk"); err == nil {
		t.Fatal("a relative path was accepted")
	}
	if _, err := ADBKeyboardInstallADBArgs(5555, "-rf"); err == nil {
		t.Fatal("a leading dash was accepted")
	}
	apk := filepath.Join(t.TempDir(), "ADBKeyboard.apk")
	args, err := ADBKeyboardInstallADBArgs(5555, apk)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 6 || args[3] != "install" || args[4] != "-r" || args[5] != apk {
		t.Fatalf("install args %v", args)
	}
}

func TestParseAPKPackageListed(t *testing.T) {
	// `pm list packages` is the presence probe: it exits zero whether or
	// not the package is there, so the caller learns "missing" instead of
	// "the command failed".
	if !ParseAPKPackageListed("package:com.android.adbkeyboard\n", ADBKeyboardPackage) {
		t.Fatal("a listed package was read as missing")
	}
	if ParseAPKPackageListed("", ADBKeyboardPackage) {
		t.Fatal("nothing was read as present")
	}
	if ParseAPKPackageListed("Error: package not found\n", ADBKeyboardPackage) {
		t.Fatal("an error was read as present")
	}
	if ParseAPKPackageListed("package:com.android.adbkeyboard.extra\n", ADBKeyboardPackage) {
		t.Fatal("another package was read as present")
	}
}

func TestParseAPKPackagePresent(t *testing.T) {
	if !ParseAPKPackagePresent("package:/data/app/com.android.adbkeyboard-1/base.apk\n") {
		t.Fatal("a package path was read as missing")
	}
	if ParseAPKPackagePresent("") || ParseAPKPackagePresent("Error: package not found\n") {
		t.Fatal("a missing package was read as present")
	}
	if ParseAPKPackagePresent("package:\n") {
		t.Fatal("an empty package path was read as present")
	}
}
