package desktopd

import "github.com/RapidAI/CodeClaw/corelib/versioncheck"

var buildInfoHolder = versioncheck.NewHolder(versioncheck.ComponentDesktopd, "dev", "", "", versioncheck.ProtocolVersion)

// SetBuildInfo installs the release metadata injected by the desktopd main
// package at process start. Tests and development binaries keep the dev+VCS
// fallback from versioncheck.NewInfo when no ldflags metadata is present.
func SetBuildInfo(version, commit, builtAt string) {
	buildInfoHolder.Set(version, commit, builtAt)
}

// BuildInfo returns the immutable snapshot exposed in health checks and hub
// enrollment.
func BuildInfo() versioncheck.Info {
	return buildInfoHolder.Current()
}
