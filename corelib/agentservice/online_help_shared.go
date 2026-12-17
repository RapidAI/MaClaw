package agentservice

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// OnlineHelpSharedDirName is the single help tree under Service.DataRoot.
// It is not under a tenant, a user, or an instance.
const OnlineHelpSharedDirName = "help-shared"

// OnlineHelpCurrent names the source generation and the docs generation
// readers are allowed to open. The two revisions move separately: a failed
// docs sync leaves the published source generation where it is.
type OnlineHelpCurrent struct {
	SourceGeneration         string `json:"source_generation"`
	DocsGeneration           string `json:"docs_generation"`
	SourceRevision           string `json:"source_revision"`
	DocsRevision             string `json:"docs_revision"`
	PreviousSourceGeneration string `json:"previous_source_generation,omitempty"`
	PreviousDocsGeneration   string `json:"previous_docs_generation,omitempty"`
}

var onlineHelpSharedRootState = struct {
	sync.RWMutex
	root string
}{}

// SetOnlineHelpSharedRoot records the MaClawSrv data root. Help employees
// read DataRoot/help-shared. The path is process state, not instance metadata,
// so a moved data root is picked up on the next start and is not copied into
// a tenant export.
func SetOnlineHelpSharedRoot(dataRoot string) {
	root := ""
	if strings.TrimSpace(dataRoot) != "" {
		root = filepath.Join(dataRoot, OnlineHelpSharedDirName)
	}
	onlineHelpSharedRootState.Lock()
	onlineHelpSharedRootState.root = root
	onlineHelpSharedRootState.Unlock()
}

// SetOnlineHelpSharedRootExact sets the help-shared directory itself.
// Tests restore the previous value with it.
func SetOnlineHelpSharedRootExact(root string) {
	onlineHelpSharedRootState.Lock()
	onlineHelpSharedRootState.root = strings.TrimSpace(root)
	onlineHelpSharedRootState.Unlock()
}

// OnlineHelpSharedRoot is the help-shared directory, or empty when this
// process has not been given a data root.
func OnlineHelpSharedRoot() string {
	onlineHelpSharedRootState.RLock()
	defer onlineHelpSharedRootState.RUnlock()
	return onlineHelpSharedRootState.root
}

func onlineHelpCurrentPath(sharedRoot string) string {
	return filepath.Join(sharedRoot, "current.json")
}

// ReadOnlineHelpCurrent reads the published pointer. A missing file is an
// empty pointer, not an error: the mirrors are simply not published yet.
func ReadOnlineHelpCurrent(sharedRoot string) (OnlineHelpCurrent, error) {
	raw, err := os.ReadFile(onlineHelpCurrentPath(sharedRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return OnlineHelpCurrent{}, nil
		}
		return OnlineHelpCurrent{}, err
	}
	var cur OnlineHelpCurrent
	if err := json.Unmarshal(raw, &cur); err != nil {
		return OnlineHelpCurrent{}, err
	}
	return cur, nil
}

// WriteOnlineHelpCurrent replaces the pointer by renaming a temp file in the
// same directory. Readers either see the previous pointer or the new one.
func WriteOnlineHelpCurrent(sharedRoot string, cur OnlineHelpCurrent) error {
	if err := os.MkdirAll(sharedRoot, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	target := onlineHelpCurrentPath(sharedRoot)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// OnlineHelpGenerationDir is generations/<id> under the shared root.
func OnlineHelpGenerationDir(sharedRoot, generation string) string {
	generation = strings.TrimSpace(generation)
	if sharedRoot == "" || generation == "" {
		return ""
	}
	return filepath.Join(sharedRoot, "generations", generation)
}

// A help turn pins one generation for its whole life. The publisher keeps
// that directory until the turn releases it, then deletes anything that is
// no longer current or previous.
var onlineHelpGenerationHolds = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

// HoldOnlineHelpGeneration counts one live turn against a published generation.
func HoldOnlineHelpGeneration(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	onlineHelpGenerationHolds.Lock()
	onlineHelpGenerationHolds.n[id]++
	onlineHelpGenerationHolds.Unlock()
}

// ReleaseOnlineHelpGeneration drops one turn's hold. The last hold sweeps
// generations no turn still has open.
func ReleaseOnlineHelpGeneration(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	onlineHelpGenerationHolds.Lock()
	n := onlineHelpGenerationHolds.n[id]
	if n > 1 {
		onlineHelpGenerationHolds.n[id] = n - 1
		onlineHelpGenerationHolds.Unlock()
		return
	}
	if n == 1 {
		delete(onlineHelpGenerationHolds.n, id)
	}
	onlineHelpGenerationHolds.Unlock()
	// A release that does not match a live hold must not sweep. The count is
	// not allowed to go negative and then look like the last reader left.
	if n != 1 {
		return
	}
	if root := OnlineHelpSharedRoot(); root != "" {
		SweepUnheldHelpGenerations(root)
	}
}

// OnlineHelpGenerationHeld reports whether any live turn still has this
// generation open.
func OnlineHelpGenerationHeld(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	onlineHelpGenerationHolds.Lock()
	defer onlineHelpGenerationHolds.Unlock()
	return onlineHelpGenerationHolds.n[id] > 0
}

// SweepUnheldHelpGenerations deletes published snapshots that are neither
// current, previous, nor held by a live turn.
func SweepUnheldHelpGenerations(sharedRoot string) {
	cur, err := ReadOnlineHelpCurrent(sharedRoot)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, id := range []string{
		cur.SourceGeneration, cur.DocsGeneration,
		cur.PreviousSourceGeneration, cur.PreviousDocsGeneration,
	} {
		id = strings.TrimSpace(id)
		if id != "" {
			keep[id] = true
		}
	}
	entries, err := os.ReadDir(filepath.Join(sharedRoot, "generations"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if keep[name] || OnlineHelpGenerationHeld(name) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(sharedRoot, "generations", name))
	}
}
