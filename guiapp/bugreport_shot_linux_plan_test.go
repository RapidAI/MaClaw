package guiapp

import (
	"reflect"
	"testing"
)

func bugReportLinuxToolNames(tools []bugReportLinuxCaptureTool) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Name)
	}
	return out
}

func TestBugReportLinuxCaptureToolOrder(t *testing.T) {
	wantX11 := []string{"scrot", "gnome-screenshot", "spectacle", "import"}
	if got := bugReportLinuxToolNames(bugReportLinuxCaptureTools(false)); !reflect.DeepEqual(got, wantX11) {
		t.Fatalf("X11 tool order = %v, want %v", got, wantX11)
	}
	wantWayland := []string{"grim", "gnome-screenshot", "spectacle"}
	if got := bugReportLinuxToolNames(bugReportLinuxCaptureTools(true)); !reflect.DeepEqual(got, wantWayland) {
		t.Fatalf("Wayland tool order = %v, want %v", got, wantWayland)
	}
}

func TestBugReportLinuxCaptureToolArgs(t *testing.T) {
	const path = "/tmp/maclaw-bugreport.png"
	want := map[string][]string{
		"grim":             {path},
		"gnome-screenshot": {"-f", path},
		"spectacle":        {"-f", "-b", "-n", "-o", path},
		"scrot":            {"-o", path},
		"import":           {"-window", "root", path},
	}
	seen := map[string]bool{}
	for _, wayland := range []bool{false, true} {
		for _, tool := range bugReportLinuxCaptureTools(wayland) {
			seen[tool.Name] = true
			args := tool.Args(path)
			if len(args) == 0 || args[len(args)-1] != path {
				t.Fatalf("%s args = %v, want destination path last", tool.Name, args)
			}
			if got, ok := want[tool.Name]; !ok || !reflect.DeepEqual(args, got) {
				t.Fatalf("%s args = %v, want %v", tool.Name, args, want[tool.Name])
			}
		}
	}
	for name := range want {
		if !seen[name] {
			t.Fatalf("Linux capture tool %q is not listed on either session type", name)
		}
	}
}

func TestBugReportLinuxDisplayMode(t *testing.T) {
	cases := []struct {
		waylandDisplay string
		x11Display     string
		wantWayland    bool
		wantOK         bool
	}{
		{"wayland-0", "", true, true},
		{"wayland-1", ":0", true, true},
		{"", ":0", false, true},
		{"", "", false, false},
	}
	for _, tc := range cases {
		wayland, ok := bugReportLinuxDisplayMode(tc.waylandDisplay, tc.x11Display)
		if wayland != tc.wantWayland || ok != tc.wantOK {
			t.Fatalf("bugReportLinuxDisplayMode(%q, %q) = (%v, %v), want (%v, %v)",
				tc.waylandDisplay, tc.x11Display, wayland, ok, tc.wantWayland, tc.wantOK)
		}
	}
}
