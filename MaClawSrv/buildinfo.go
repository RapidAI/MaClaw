package main

import "github.com/RapidAI/CodeClaw/corelib/versioncheck"

func serviceBuildInfo() versioncheck.Info {
	return versioncheck.NewInfo(versioncheck.ComponentMaclawSrv, serviceVersion, serviceCommit, serviceBuiltAt, versioncheck.ProtocolVersion)
}
