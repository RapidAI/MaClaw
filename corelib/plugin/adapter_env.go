package plugin

import (
	"os"
	"sort"
	"strings"
)

// scrubbedPluginEnv builds the child environment for the legacy script and
// local_mcp adapters. Host secrets such as API keys are not inherited; only
// the OS variables a child process needs to start plus explicit config env.
func scrubbedPluginEnv(extra map[string]string) []string {
	env := []string{"GOMAXPROCS=1"}
	for _, k := range []string{
		"PATH", "PATHEXT", "HOME", "USERPROFILE", "TEMP", "TMP", "TMPDIR",
		"LANG", "LC_ALL", "SystemRoot", "WINDIR", "COMSPEC",
	} {
		if _, overridden := extra[k]; overridden {
			continue
		}
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		if strings.TrimSpace(k) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+extra[k])
	}
	return env
}
