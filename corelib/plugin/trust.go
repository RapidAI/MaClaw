package plugin

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// TrustConfirmFunc is a callback that asks the user whether to trust a
// project-level plugin.  It receives the plugin name and its directory.
type TrustConfirmFunc func(pluginName, pluginDir string) bool

// TrustStore manages the set of trusted project-level plugins.
// Trusted names are persisted to ~/.maclaw/data/trusted_plugins.json.
type TrustStore struct {
	mu       sync.Mutex
	trusted  map[string]bool // plugin name → trusted (non-go_module)
	records  []TrustRecord
	filePath string // ~/.maclaw/data/trusted_plugins.json
	confirm  TrustConfirmFunc
}

// TrustRecord is a hash-bound grant for one go_module install.
// A legacy name in Trusted does not satisfy this record.
type TrustRecord struct {
	Name           string   `json:"name"`
	Scope          string   `json:"scope"`
	SourceSHA256   string   `json:"source_sha256"`
	Channel        string   `json:"channel"` // local or catalog
	AdvancedGrants []string `json:"advanced_grants"`
	GrantedAt      string   `json:"granted_at"`
}

// trustFilePayload is the JSON structure stored on disk.
// Trusted is the legacy name list. Records are the go_module grants.
type trustFilePayload struct {
	Trusted []string      `json:"trusted,omitempty"`
	Records []TrustRecord `json:"records,omitempty"`
}

// OpenTrustFile loads a trust file at path. Tests pass a temp file so the
// user profile store stays untouched. A missing file starts empty.
func OpenTrustFile(path string) *TrustStore {
	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: path,
	}
	ts.load()
	return ts
}

// NewTrustStore creates a TrustStore with the given confirmation callback and
// loads any previously trusted plugins from ~/.maclaw/data/trusted_plugins.json.
func NewTrustStore(confirm TrustConfirmFunc) *TrustStore {
	fp := filepath.Join(corelib.MaclawDataDir(), "trusted_plugins.json")

	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: fp,
		confirm:  confirm,
	}
	ts.load()
	return ts
}

// IsTrusted reports whether the named plugin has already been trusted.
func (ts *TrustStore) IsTrusted(name string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.trusted[name]
}

// CheckTrust returns true if the plugin is already trusted.  Otherwise it
// invokes the confirm callback; if the user confirms, the plugin is added to
// the trusted set and persisted to disk.
func (ts *TrustStore) CheckTrust(name, dir string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.trusted[name] {
		return true
	}

	if ts.confirm != nil && ts.confirm(name, dir) {
		ts.trusted[name] = true
		ts.save()
		return true
	}
	return false
}

// load reads the JSON trust file into the trusted map.
// If the file does not exist or cannot be parsed, the map stays empty.
func (ts *TrustStore) load() {
	data, err := os.ReadFile(ts.filePath)
	if err != nil {
		return // file missing or unreadable — not an error
	}
	var payload trustFilePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return
	}
	for _, name := range payload.Trusted {
		ts.trusted[name] = true
	}
	ts.records = append([]TrustRecord(nil), payload.Records...)
}

// GoModuleTrusted reports whether scope+name is trusted for this exact source hash.
// A legacy name-only entry does not count.
func (ts *TrustStore) GoModuleTrusted(scope, name, sourceSHA256 string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 && sourceSHA256 != "" {
			return true
		}
	}
	return false
}

// GrantLocal records that the person at this computer accepted the declared
// advanced names for this source hash. Channel is always local.
func (ts *TrustStore) GrantLocal(scope, name, sourceSHA256 string, advanced []string) {
	ts.putRecord(TrustRecord{
		Name:           name,
		Scope:          scope,
		SourceSHA256:   sourceSHA256,
		Channel:        "local",
		AdvancedGrants: append([]string(nil), advanced...),
		GrantedAt:      time.Now().UTC().Format(time.RFC3339),
	})
}

// GrantCatalog records the intersection frozen by a catalog listing.
// A local trust dialog must not call this.
func (ts *TrustStore) GrantCatalog(scope, name, sourceSHA256 string, advanced []string) {
	ts.putRecord(TrustRecord{
		Name:           name,
		Scope:          scope,
		SourceSHA256:   sourceSHA256,
		Channel:        "catalog",
		AdvancedGrants: append([]string(nil), advanced...),
		GrantedAt:      time.Now().UTC().Format(time.RFC3339),
	})
}

// NamedRecord returns the grant stored for scope+name, whatever the hash.
func (ts *TrustStore) NamedRecord(scope, name string) (TrustRecord, bool) {
	if ts == nil || name == "" {
		return TrustRecord{}, false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name {
			return rec, true
		}
	}
	return TrustRecord{}, false
}

// Record returns the hash-bound grant for scope+name+hash.
func (ts *TrustStore) Record(scope, name, sourceSHA256 string) (TrustRecord, bool) {
	if ts == nil || sourceSHA256 == "" {
		return TrustRecord{}, false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 {
			return rec, true
		}
	}
	return TrustRecord{}, false
}

// AdvancedGrants returns the granted advanced names for a matching record.
func (ts *TrustStore) AdvancedGrants(scope, name, sourceSHA256 string) []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 {
			return append([]string(nil), rec.AdvancedGrants...)
		}
	}
	return nil
}

// ForgetGoModule removes hash-bound records for scope+name.
func (ts *TrustStore) ForgetGoModule(scope, name string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	kept := ts.records[:0]
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name {
			continue
		}
		kept = append(kept, rec)
	}
	ts.records = kept
	ts.save()
}

func (ts *TrustStore) putRecord(rec TrustRecord) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	replaced := false
	for i, old := range ts.records {
		if old.Scope == rec.Scope && old.Name == rec.Name {
			ts.records[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		ts.records = append(ts.records, rec)
	}
	ts.save()
}

// save writes the trusted map to the JSON file, creating parent directories
// if needed.
func (ts *TrustStore) save() {
	names := make([]string, 0, len(ts.trusted))
	for name := range ts.trusted {
		names = append(names, name)
	}
	payload := trustFilePayload{Trusted: names, Records: ts.records}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		log.Printf("WARN: trust store: marshal failed: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(ts.filePath), 0o755); err != nil {
		log.Printf("WARN: trust store: create dir failed: %v", err)
		return
	}
	if err := writeFileAtomic(ts.filePath, data, 0o644); err != nil {
		log.Printf("WARN: trust store: write failed: %v", err)
	}
}
