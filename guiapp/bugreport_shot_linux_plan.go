package guiapp

// bugReportLinuxCaptureTool is one command that writes a full-screen PNG
// to the path given as its last argument.
type bugReportLinuxCaptureTool struct {
	Name string
	Args func(path string) []string
}

// bugReportLinuxCaptureTools lists the screenshot helpers in the order they
// are tried. Wayland sessions only offer tools that can read the composited
// desktop: scrot and ImageMagick import see the X root, which is black or
// stale under Wayland, so a black picture must not be taken as success.
func bugReportLinuxCaptureTools(wayland bool) []bugReportLinuxCaptureTool {
	grim := bugReportLinuxCaptureTool{
		Name: "grim",
		Args: func(path string) []string { return []string{path} },
	}
	gnome := bugReportLinuxCaptureTool{
		Name: "gnome-screenshot",
		Args: func(path string) []string { return []string{"-f", path} },
	}
	spectacle := bugReportLinuxCaptureTool{
		Name: "spectacle",
		Args: func(path string) []string { return []string{"-f", "-b", "-n", "-o", path} },
	}
	scrot := bugReportLinuxCaptureTool{
		Name: "scrot",
		Args: func(path string) []string { return []string{"-o", path} },
	}
	imagemagick := bugReportLinuxCaptureTool{
		Name: "import",
		Args: func(path string) []string { return []string{"-window", "root", path} },
	}
	if wayland {
		return []bugReportLinuxCaptureTool{grim, gnome, spectacle}
	}
	return []bugReportLinuxCaptureTool{scrot, gnome, spectacle, imagemagick}
}

// bugReportLinuxDisplayMode decides which capture plan fits the session from
// the environment variables that actually give access to a display server.
// WAYLAND_DISPLAY wins when both it and DISPLAY are set (the common Wayland
// session with XWayland); XDG_SESSION_TYPE is not consulted because it can
// say "wayland" while only DISPLAY is reachable (or the reverse inside a
// wrapper). ok is false when neither variable names a display.
func bugReportLinuxDisplayMode(waylandDisplay, x11Display string) (wayland bool, ok bool) {
	if waylandDisplay != "" {
		return true, true
	}
	if x11Display != "" {
		return false, true
	}
	return false, false
}
