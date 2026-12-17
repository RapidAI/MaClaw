package desktopd

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
)

// hostUsernsRemapActive reports whether dockerd is configured with a
// userns-remap. A remapped daemon requires redroid to run with --userns=host
// (the container needs host devices and /data ownership). Reading
// daemon.json works before the dockerd restart too, so a redroid recreated
// during the phase-3 migration window already carries the flag. Non-Linux
// builds ignore the default path so tests never read a developer host's
// docker configuration.
func (s *Service) hostUsernsRemapActive() bool {
	path := ""
	if s != nil {
		path = strings.TrimSpace(s.daemonJSONPath)
	}
	if path == "" {
		if runtime.GOOS != "linux" {
			return false
		}
		path = "/etc/docker/daemon.json"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var conf map[string]json.RawMessage
	if err := json.Unmarshal(raw, &conf); err != nil {
		return false
	}
	rawValue, ok := conf["userns-remap"]
	if !ok {
		return false
	}
	var text string
	if err := json.Unmarshal(rawValue, &text); err == nil {
		text = strings.TrimSpace(strings.ToLower(text))
		return text != "" && text != "false" && text != "no" && text != "off"
	}
	var flag bool
	if err := json.Unmarshal(rawValue, &flag); err == nil {
		return flag
	}
	return false
}

// redroidUsesHostUserns is true when the phase-3 migration switch is on or
// dockerd is already configured with userns-remap.
func (s *Service) redroidUsesHostUserns() bool {
	if s != nil && s.RedroidUsernsHost {
		return true
	}
	return s.hostUsernsRemapActive()
}
