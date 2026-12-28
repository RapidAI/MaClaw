package guiapp

import (
	"strings"
	"sync"
)

const pluginGrantSectionMarker = "\n\n[installed-plugin-grants]\n"

const (
	pluginPromptAppendMax = 4 * 1024
	pluginSessionMax      = 2 * 1024
)

// pluginPromptAsk returns one plugin's prompt.append or session.context text.
// A timeout or an over-long body is an error the caller skips.
var pluginPromptAsk func(id, kind string) (string, error)

// pluginPromptHolders lists live plugin ids that hold the named grant.
var pluginPromptHolders func(grant string) []string

type pluginPromptTurn struct {
	mu           sync.Mutex
	session      string
	appends      []string
	askedSession map[string]bool
	askedAppend  map[string]bool
}

var (
	pluginPromptMu    sync.Mutex
	pluginPromptTurns = map[string]*pluginPromptTurn{}
)

const pluginPromptTurnsMaxEntries = 256

// pluginPromptState returns the per-turn section state, creating it when
// absent. The process-wide map is capped: dropping an old turn's state only
// means a re-rendered old prompt would ask its plugin once more.
func pluginPromptState(turnKey string) *pluginPromptTurn {
	pluginPromptMu.Lock()
	defer pluginPromptMu.Unlock()
	st := pluginPromptTurns[turnKey]
	if st != nil {
		return st
	}
	for len(pluginPromptTurns) >= pluginPromptTurnsMaxEntries {
		evicted := false
		for key := range pluginPromptTurns {
			if key == turnKey {
				continue
			}
			delete(pluginPromptTurns, key)
			evicted = true
			break
		}
		if !evicted {
			break
		}
	}
	st = &pluginPromptTurn{
		askedSession: map[string]bool{},
		askedAppend:  map[string]bool{},
	}
	pluginPromptTurns[turnKey] = st
	return st
}

func resetPluginPromptGrantsForTest() {
	pluginPromptMu.Lock()
	pluginPromptTurns = map[string]*pluginPromptTurn{}
	pluginPromptMu.Unlock()
}

// invalidatePluginPromptGrants drops cached prompt.append / session.context
// payloads when a plugin starts, stops, rebuilds, or changes settings.
func invalidatePluginPromptGrants() {
	pluginPromptMu.Lock()
	pluginPromptTurns = map[string]*pluginPromptTurn{}
	pluginPromptMu.Unlock()
}

// appendPluginPromptGrants adds accepted plugin sections after the host fences.
// A prompt that already contains the marker is returned unchanged and does not
// ask again. A rebuilt prompt replays the accepted bytes and does not ask again.
// No holders and no accepted bytes leave the prompt untouched.
func appendPluginPromptGrants(prompt, turnKey string) string {
	return appendPluginPromptGrantsWith(prompt, turnKey, pluginPromptHolders, pluginPromptAsk)
}

func appendPluginPromptGrantsWith(prompt, turnKey string, holders func(string) []string, ask func(string, string) (string, error)) string {
	if strings.Contains(prompt, "[installed-plugin-grants]") {
		return prompt
	}
	st := pluginPromptState(turnKey)
	st.mu.Lock()
	defer st.mu.Unlock()
	var extra strings.Builder
	if st.session != "" {
		extra.WriteString(st.session)
	}
	for _, section := range st.appends {
		extra.WriteString(section)
	}
	if injected := consumePluginInjectedContext(turnKey); injected != "" {
		st.session += injected
		extra.WriteString(injected)
	}
	if ask != nil && holders != nil {
		for _, id := range holders("session.context") {
			if st.askedSession[id] {
				continue
			}
			st.askedSession[id] = true
			text, err := ask(id, "session.context")
			if err != nil || len(text) > pluginSessionMax || text == "" {
				continue
			}
			st.session += text
			extra.WriteString(text)
		}
		for _, id := range holders("prompt.append") {
			if st.askedAppend[id] {
				continue
			}
			st.askedAppend[id] = true
			text, err := ask(id, "prompt.append")
			if err != nil || len(text) > pluginPromptAppendMax || text == "" {
				continue
			}
			section := text
			if !strings.HasPrefix(section, "\n") {
				section = "\n" + section
			}
			st.appends = append(st.appends, section)
			extra.WriteString(section)
		}
	}
	if extra.Len() == 0 {
		return prompt
	}
	return prompt + pluginGrantSectionMarker + extra.String()
}

// appendPluginPromptGrantsForCoding injects the same sections only for a plugin
// that holds coding.tools and the specific grant. A nil coding grant list adds
// nothing. Coding turns call this from the author entry in a later change.
func appendPluginPromptGrantsForCoding(prompt, turnKey string) string {
	if codingPluginGrants == nil {
		return prompt
	}
	filtered := func(grant string) []string {
		if pluginPromptHolders == nil {
			return nil
		}
		var out []string
		for _, id := range pluginPromptHolders(grant) {
			grants := codingPluginGrants(id)
			if !pluginGrantContains(grants, "coding.tools") || !pluginGrantContains(grants, grant) {
				continue
			}
			out = append(out, id)
		}
		return out
	}
	return appendPluginPromptGrantsWith(prompt, turnKey, filtered, pluginPromptAsk)
}

func pluginGrantContains(grants []string, name string) bool {
	for _, grant := range grants {
		if grant == name {
			return true
		}
	}
	return false
}
