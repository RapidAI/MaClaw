package guiapp

import "errors"

// errExternalProgrammingToolsDisabled is returned wherever the GUI used to
// launch an external coding CLI (Claude, Codex, OpenCode, iFlow, Kilo,
// CodeBuddy) through a ProviderAdapter and an SDK, PTY, Codex SDK, or Kilo
// SDK execution strategy. Coding runs in the built-in assistant instead.
func errExternalProgrammingToolsDisabled() error {
	return errors.New("external programming tools are disabled; use the built-in AI assistant")
}
