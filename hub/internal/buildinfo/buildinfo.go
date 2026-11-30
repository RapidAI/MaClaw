// Package buildinfo holds the Hub binary version reported to clients and
// operators. The main package replaces the dev fallback with ldflags-injected
// release metadata during process startup.
package buildinfo

import "github.com/RapidAI/CodeClaw/corelib/versioncheck"

var holder = versioncheck.NewHolder(versioncheck.ComponentHub, "dev", "", "", versioncheck.ProtocolVersion)

func Set(version, commit, builtAt string) {
	holder.Set(version, commit, builtAt)
}

func Current() versioncheck.Info {
	return holder.Current()
}
