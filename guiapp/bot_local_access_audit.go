package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// LocalRelayAuditEntry is one relay request recorded on this computer for
// the owner-facing audit list in the local-access settings dialog. Secrets
// (SSH passwords/keys, MCP args, text bodies) are never recorded.
type LocalRelayAuditEntry struct {
	At         string `json:"at"`
	Op         string `json:"op"`
	Caller     string `json:"caller,omitempty"`
	BotID      string `json:"bot_id,omitempty"`
	BotName    string `json:"bot_name,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Path       string `json:"path,omitempty"`
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Server     string `json:"server,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Result     string `json:"result"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

const localRelayAuditKeep = 500

var localRelayAuditMu sync.Mutex

func localRelayAuditPath() string {
	return filepath.Join(maclawpath.DataDir(), "bot_local_access_audit.jsonl")
}

// readLocalRelayAuditLocked reads the JSONL audit file. The caller holds
// localRelayAuditMu. A damaged line is skipped; it must never stop the relay.
func readLocalRelayAuditLocked() []LocalRelayAuditEntry {
	raw, err := os.ReadFile(localRelayAuditPath())
	if err != nil {
		return nil
	}
	var out []LocalRelayAuditEntry
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var item LocalRelayAuditEntry
		if json.Unmarshal([]byte(line), &item) == nil && strings.TrimSpace(item.Op) != "" {
			out = append(out, item)
		}
	}
	return trimLocalRelayAudit(out, localRelayAuditKeep)
}

// writeLocalRelayAuditLocked rewrites the JSONL file atomically with 0600.
// The caller holds localRelayAuditMu.
func writeLocalRelayAuditLocked(items []LocalRelayAuditEntry) error {
	p := localRelayAuditPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, item := range items {
		line, err := json.Marshal(item)
		if err != nil {
			continue
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// trimLocalRelayAudit keeps the newest entries up to keep.
func trimLocalRelayAudit(items []LocalRelayAuditEntry, keep int) []LocalRelayAuditEntry {
	if keep <= 0 || len(items) <= keep {
		return items
	}
	return append([]LocalRelayAuditEntry(nil), items[len(items)-keep:]...)
}

// recordLocalRelayAudit appends one finished relay request to the local
// audit log. Failures are swallowed: auditing must never break the relay.
func recordLocalRelayAudit(ev localrelay.AuditEvent) {
	item := LocalRelayAuditEntry{
		At: ev.At.UTC().Format(time.RFC3339), Op: strings.TrimSpace(ev.Op), Caller: ev.Caller,
		BotID: ev.BotID, BotName: ev.BotName, RunID: ev.RunID,
		Path: ev.Path, Host: ev.Host, Port: ev.Port,
		Server: ev.Server, Tool: ev.Tool, Result: ev.Result, Error: ev.Error,
		DurationMs: ev.DurationMs,
	}
	if item.At == "" || strings.HasPrefix(item.At, "0001-") {
		item.At = time.Now().UTC().Format(time.RFC3339)
	}
	if item.Result == "" {
		item.Result = "ok"
	}
	localRelayAuditMu.Lock()
	defer localRelayAuditMu.Unlock()
	items := append(readLocalRelayAuditLocked(), item)
	items = trimLocalRelayAudit(items, localRelayAuditKeep)
	_ = writeLocalRelayAuditLocked(items)
}

// listLocalRelayAudit returns the newest entries first, at most limit when
// limit > 0.
func listLocalRelayAudit(limit int) []LocalRelayAuditEntry {
	localRelayAuditMu.Lock()
	items := append([]LocalRelayAuditEntry(nil), readLocalRelayAuditLocked()...)
	localRelayAuditMu.Unlock()
	if limit > 0 && len(items) > limit {
		items = items[len(items)-limit:]
	}
	out := make([]LocalRelayAuditEntry, 0, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		out = append(out, items[i])
	}
	return out
}
