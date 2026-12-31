package tool

import (
	"log"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
)

// The host command-environment seam.
//
// Several host surfaces run shell commands with the process environment:
// background tasks (LocalBackgroundTaskManager), craft skill scripts, and the
// general assistant's bash tool. A machine regularly has a build toolchain
// installed outside the PATH this process inherits, so those surfaces fail on
// `go build` while the coding workbench — which repairs its own environment —
// succeeds. The augmenter below lets the host install one environment repair
// that every corelib shell shares; without it these surfaces run unchanged,
// so headless and test contexts keep their exact previous behavior.

var (
	commandEnvAugmenterMu sync.Mutex
	commandEnvAugmenter   func(env []string) []string
	commandProxy          proxyutil.DynamicProxy
)

// SetCommandEnvAugmenter installs the host's command environment repair.
// Call once at host startup; the last installed function wins.
func SetCommandEnvAugmenter(fn func(env []string) []string) {
	commandEnvAugmenterMu.Lock()
	defer commandEnvAugmenterMu.Unlock()
	commandEnvAugmenter = fn
}

// SetProxyConfig installs the active Agent-scope proxy configuration so all
// shell subprocesses built via AugmentCommandEnv receive HTTP_PROXY /
// HTTPS_PROXY / ALL_PROXY / NO_PROXY automatically.
func SetProxyConfig(cfg proxyutil.Config) {
	if commandProxy.Set(cfg) {
		log.Printf("[proxy] tool.command_env updated: %s", commandProxy.Get().Summary())
	}
}

// AugmentCommandEnv applies the installed augmenter and any active Agent-scope
// proxy environment variables, or returns env unchanged when neither is set.
func AugmentCommandEnv(env []string) []string {
	commandEnvAugmenterMu.Lock()
	fn := commandEnvAugmenter
	commandEnvAugmenterMu.Unlock()
	if fn != nil {
		env = fn(env)
	}
	if pc := commandProxy.Get(); pc.Enabled {
		env = proxyutil.ApplyEnv(env, pc)
	}
	return env
}
