package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The cloud knowledge mirror.
//
// A bot that runs where the person's computer cannot be reached — the
// computer is asleep, the app is closed, the network is down — still has to
// answer "what did I write about that machine". It can only answer it from a
// copy, and the copy has to be current: a note written ten minutes ago on the
// person's own computer is a note the bot is expected to know.
//
// So the app publishes its own notes to the Hub whenever they change, and the
// desktop the bot runs on pulls them into the library the bot searches. The
// person never presses anything: a note that is written or edited is picked up
// by the next cycle (or by the kick right after the write), and the note keeps
// the computer it was written on, because a note that mentions an intranet
// address only means something on the computer it came from.
//
// This is NOT the encrypted sync package in the settings (that one is a
// backup the person moves by hand) and it is NOT a share (that one is for
// other people). It is the person's own library, mirrored for their own bots.

const (
	// knowledgeCloudSyncInterval is how often the app looks for notes that
	// changed. A write also kicks the loop, so a note usually reaches the
	// Hub within seconds; the interval is the safety net for changes that
	// happen somewhere else (a file import, an edit in another window).
	knowledgeCloudSyncInterval = 60 * time.Second
	// knowledgeCloudSyncFirstDelay lets the app finish its startup before
	// the first publish.
	knowledgeCloudSyncFirstDelay = 20 * time.Second
	// knowledgeCloudSyncMaxSourcesPerCycle bounds one publish. A library
	// with thousands of notes is published over several cycles instead of
	// one huge request.
	knowledgeCloudSyncMaxSourcesPerCycle = 200
	// knowledgeCloudSyncMaxRemovalsPerCycle bounds the removal list.
	knowledgeCloudSyncMaxRemovalsPerCycle = 500
	// knowledgeCloudSyncPageSize is how many sources are read per query.
	knowledgeCloudSyncPageSize = 1000
	// knowledgeCloudSyncMaxSources is how many sources are read at all.
	// Beyond that the mirror stops growing until the library shrinks.
	knowledgeCloudSyncMaxSources = 20000
	// knowledgeCloudSyncStateFile records what was published, so the app
	// publishes a note once and not on every cycle.
	knowledgeCloudSyncStateFile = "knowledge_cloud_sync.json"
	// knowledgeCloudSyncPath is the Hub route that keeps the mirror.
	knowledgeCloudSyncPath = "/api/knowledge/cloud/package"
)

// knowledgeCloudSyncKick wakes the loop after a local write.
var knowledgeCloudSyncKick = make(chan struct{}, 1)

// knowledgeCloudSyncStarted makes the loop idempotent: a second startup path
// (or a promoted companion) must not run two publishers.
var knowledgeCloudSyncStarted sync.Once

// knowledgeCloudSyncState is what the app remembers about its own mirror.
// Published maps a source id to the state of that note at publish time, so a
// note that did not change is not published again.
type knowledgeCloudSyncState struct {
	Published     map[string]string `json:"published"`
	LastPublishAt string            `json:"last_publish_at,omitempty"`
	Digest        string            `json:"digest,omitempty"`
}

// knowledgeCloudSyncEnvelope is the wire shape of one publish. It carries
// the notes that changed and the notes that went away.
type knowledgeCloudSyncEnvelope struct {
	MachineID        string             `json:"machine_id,omitempty"`
	PublishedAt      string             `json:"published_at,omitempty"`
	RemovedSourceIDs []string           `json:"removed_source_ids,omitempty"`
	Package          guiKnowledgePackage `json:"package"`
}

// kickKnowledgeCloudSync asks the publisher to run soon. Non-blocking; a
// pending kick already covers this request.
func (a *App) kickKnowledgeCloudSync() {
	select {
	case knowledgeCloudSyncKick <- struct{}{}:
	default:
	}
}

// startKnowledgeCloudSync runs the publisher loop.
func (a *App) startKnowledgeCloudSync() {
	if a == nil {
		return
	}
	knowledgeCloudSyncStarted.Do(func() {
		if knowledgeCloudSyncDisabled() {
			a.log("knowledge cloud sync: disabled via MACLAW_KNOWLEDGE_CLOUD_SYNC")
			return
		}
		go func() {
			timer := time.NewTimer(knowledgeCloudSyncFirstDelay)
			defer timer.Stop()
			var done <-chan struct{}
			if a.ctx != nil {
				done = a.ctx.Done()
			}
			for {
				select {
				case <-done:
					return
				case <-knowledgeCloudSyncKick:
				case <-timer.C:
				}
				a.publishKnowledgeCloudChanges()
				timer.Reset(knowledgeCloudSyncInterval)
			}
		}()
	})
}

// knowledgeCloudSyncDisabled reports the operator's opt-out. The mirror is
// the person's own notes on their own account, but an operator who does not
// want it turns it off.
func knowledgeCloudSyncDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_KNOWLEDGE_CLOUD_SYNC"))) {
	case "off", "0", "false", "no":
		return true
	}
	return false
}

// publishKnowledgeCloudChanges publishes the notes that changed since the
// last publish. It is the whole automatic update: no person presses anything.
func (a *App) publishKnowledgeCloudChanges() {
	if a == nil || knowledgeCloudSyncDisabled() {
		return
	}
	hubURL, token, err := a.resolveKnowledgeHubAuth("", "")
	if err != nil {
		// Not signed in to a Hub (or the Hub URL is gone): there is nowhere
		// to publish to, and that is not an error worth shouting about.
		return
	}
	ctx, cancel := context.WithTimeout(a.knowledgeContext(), 3*time.Minute)
	defer cancel()

	store, err := a.openKnowledgeStore()
	if err != nil {
		a.log("knowledge cloud sync: could not open the knowledge store: " + err.Error())
		return
	}
	defer store.Close()

	sources, complete, err := a.listKnowledgeCloudSources(ctx, store)
	if err != nil {
		a.log("knowledge cloud sync: could not read the local library: " + err.Error())
		return
	}
	state := a.loadKnowledgeCloudSyncState()

	changed := make([]knowledge.Source, 0, len(sources))
	for _, source := range sources {
		id := strings.TrimSpace(source.ID)
		if id == "" {
			continue
		}
		if knowledgeCloudSourceState(source) != strings.TrimSpace(state.Published[id]) {
			changed = append(changed, source)
		}
	}
	removed := knowledgeCloudRemovedSources(state, sources, complete)
	if len(changed) == 0 && len(removed) == 0 {
		return
	}
	if len(changed) > knowledgeCloudSyncMaxSourcesPerCycle {
		changed = changed[:knowledgeCloudSyncMaxSourcesPerCycle]
	}
	if len(removed) > knowledgeCloudSyncMaxRemovalsPerCycle {
		removed = removed[:knowledgeCloudSyncMaxRemovalsPerCycle]
	}

	cfg := a.peekConfigOrEmpty()
	pkg, warnings, err := buildGUIKnowledgePackage(ctx, store, cfg, "maclaw knowledge mirror", "Automatic mirror of the notes on this computer, so the bots can read them.", changed, false, false)
	if err != nil {
		a.log("knowledge cloud sync: could not build the package: " + err.Error())
		return
	}
	for _, warning := range warnings {
		a.log("knowledge cloud sync: " + warning)
	}

	envelope := knowledgeCloudSyncEnvelope{
		MachineID:        a.knowledgeMachineID(),
		PublishedAt:      time.Now().UTC().Format(time.RFC3339),
		RemovedSourceIDs: removed,
		Package:          pkg,
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		a.log("knowledge cloud sync: could not encode the package: " + err.Error())
		return
	}
	if err := a.putKnowledgeCloudPackage(ctx, hubURL, token, body); err != nil {
		// The state stays where it was: the next cycle tries again, and a
		// note that was not published is not treated as published.
		a.log("knowledge cloud sync: publish failed: " + err.Error())
		return
	}

	for _, source := range changed {
		id := strings.TrimSpace(source.ID)
		if id == "" {
			continue
		}
		if state.Published == nil {
			state.Published = map[string]string{}
		}
		state.Published[id] = knowledgeCloudSourceState(source)
	}
	for _, id := range removed {
		delete(state.Published, id)
	}
	state.LastPublishAt = time.Now().UTC().Format(time.RFC3339)
	a.saveKnowledgeCloudSyncState(state)
	a.log(fmt.Sprintf("knowledge cloud sync: published %d note(s), removed %d", len(changed), len(removed)))
}

// listKnowledgeCloudSources reads the notes the person can search. A note
// that is disabled is not published: the bot must not answer with a note the
// person turned off.
func (a *App) listKnowledgeCloudSources(ctx context.Context, store *knowledge.SQLiteStore) ([]knowledge.Source, bool, error) {
	if store == nil {
		return nil, false, fmt.Errorf("knowledge store is not available")
	}
	out := make([]knowledge.Source, 0, 64)
	complete := true
	for offset := 0; offset < knowledgeCloudSyncMaxSources; offset += knowledgeCloudSyncPageSize {
		page, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: knowledgeCloudSyncPageSize, Offset: offset})
		if err != nil {
			return nil, false, err
		}
		for _, source := range page {
			if strings.EqualFold(strings.TrimSpace(source.Status), knowledge.StatusDisabled) {
				continue
			}
			out = append(out, source)
		}
		if len(page) < knowledgeCloudSyncPageSize {
			return out, complete, nil
		}
	}
	// The library is larger than the cap: the app cannot tell a note that
	// went away from a note it has not read yet, so it does not claim that
	// anything was removed.
	complete = false
	return out, complete, nil
}

// knowledgeCloudSourceState is the fingerprint of one note. The note is
// published again when this changes.
func knowledgeCloudSourceState(source knowledge.Source) string {
	return strings.TrimSpace(source.UpdatedAt.UTC().Format(time.RFC3339Nano)) + "|" + strings.TrimSpace(source.ContentHash)
}

// knowledgeCloudRemovedSources lists the published notes that are gone from
// the local library. A note the person deleted must not stay in the mirror
// and go on answering the bot.
func knowledgeCloudRemovedSources(state knowledgeCloudSyncState, sources []knowledge.Source, complete bool) []string {
	if !complete || len(state.Published) == 0 {
		return nil
	}
	live := make(map[string]bool, len(sources))
	for _, source := range sources {
		if id := strings.TrimSpace(source.ID); id != "" {
			live[id] = true
		}
	}
	removed := make([]string, 0)
	for id := range state.Published {
		if !live[id] {
			removed = append(removed, id)
		}
	}
	sort.Strings(removed)
	return removed
}

// putKnowledgeCloudPackage sends the changed notes to the Hub.
func (a *App) putKnowledgeCloudPackage(ctx context.Context, hubURL, token string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimRight(hubURL, "/")+knowledgeCloudSyncPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", knowledgeShareBearerToken(token))
	resp, err := hubHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// knowledgeCloudSyncStatePath is where the app remembers what it published.
func (a *App) knowledgeCloudSyncStatePath() string {
	return filepath.Join(a.GetDataDir(), knowledgeCloudSyncStateFile)
}

// loadKnowledgeCloudSyncState reads the publish bookkeeping. A file that
// cannot be read is treated as "nothing published yet": the app publishes
// the library again, which is slow but never wrong.
func (a *App) loadKnowledgeCloudSyncState() knowledgeCloudSyncState {
	state := knowledgeCloudSyncState{Published: map[string]string{}}
	data, err := os.ReadFile(a.knowledgeCloudSyncStatePath())
	if err != nil {
		return state
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return knowledgeCloudSyncState{Published: map[string]string{}}
	}
	if state.Published == nil {
		state.Published = map[string]string{}
	}
	return state
}

// saveKnowledgeCloudSyncState writes the publish bookkeeping.
func (a *App) saveKnowledgeCloudSyncState(state knowledgeCloudSyncState) {
	if state.Published == nil {
		state.Published = map[string]string{}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	path := a.knowledgeCloudSyncStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		a.log("knowledge cloud sync: could not save the publish state: " + err.Error())
	}
}

// knowledgeCloudConfigIsSignedIn reports whether the app has a Hub account to
// publish to. Used by the settings surface and by tests.
func knowledgeCloudConfigIsSignedIn(cfg corelib.AppConfig) bool {
	return strings.TrimSpace(cfg.RemoteHubURL) != "" && strings.TrimSpace(cfg.RemoteViewerToken) != ""
}