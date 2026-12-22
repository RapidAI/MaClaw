package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

const syncEmissionDebounce = 300 * time.Millisecond

type SyncRecorder interface {
	AppendSkillHubSnapshot(ctx context.Context, snapshot *Snapshot)
}

type Snapshot struct {
	Skills        []HubSkillFull           `json:"skills"`
	Suites        []SkillSuiteFull         `json:"suites,omitempty"`
	SuiteVersions []SkillSuiteFull         `json:"suite_versions,omitempty"`
	Ratings       map[string][]SkillRating `json:"ratings"`
	// Delta marks a partial update (HA-1): only the listed skills/suites/
	// ratings changed and the Deleted* entries must be removed. A full
	// snapshot (Delta=false) keeps the historical replace-everything meaning.
	// Followers must be upgraded before a leader emits delta snapshots.
	Delta                bool     `json:"delta,omitempty"`
	DeletedSkills        []string `json:"deleted_skills,omitempty"`
	DeletedSuites        []string `json:"deleted_suites,omitempty"`
	DeletedSuiteVersions []string `json:"deleted_suite_versions,omitempty"`
	DeletedRatings       []string `json:"deleted_ratings,omitempty"`
}

func (s *SkillStore) SetSyncRecorder(rec SyncRecorder) {
	if s == nil {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.sync = rec
}

func (s *SkillStore) emitSync(ctx context.Context) {
	if s == nil || s.currentSyncRecorder() == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	if !s.beginSyncEmission() {
		return
	}
	go s.runSyncEmission(ctx)
}

func (s *SkillStore) currentSyncRecorder() SyncRecorder {
	if s == nil {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.sync
}

func (s *SkillStore) beginSyncEmission() bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.syncGen++
	if s.syncRunning {
		s.syncPending = true
		return false
	}
	s.syncRunning = true
	s.syncPending = false
	return true
}

func (s *SkillStore) finishOrContinueSyncEmission(gen uint64) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.syncPending || s.syncGen != gen {
		s.syncPending = false
		return true
	}
	s.syncRunning = false
	return false
}

func (s *SkillStore) runSyncEmission(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[hubcenter][skillhub] sync emission recovered: %v", r)
			s.recoverSyncEmission(ctx)
		}
	}()
	for {
		// Debounce window: writes arriving here join the same snapshot dump
		// instead of triggering a back-to-back dump (HA-1).
		time.Sleep(syncEmissionDebounce)
		s.syncMu.Lock()
		gen := s.syncGen
		s.syncPending = false
		s.syncMu.Unlock()
		cur, err := s.DumpSnapshot()
		if err != nil {
			log.Printf("[hubcenter][skillhub] dump sync snapshot: %v", err)
		} else if rec := s.currentSyncRecorder(); rec != nil {
			// HA-1: the first emission sends the full catalog; later emissions
			// send only the skills/suites/ratings that changed since the last
			// accepted snapshot.
			if snap := s.buildSyncEmissionSnapshot(cur); snap != nil {
				rec.AppendSkillHubSnapshot(ctx, snap)
				s.rememberSyncBaseline(cur)
			}
		}
		if !s.finishOrContinueSyncEmission(gen) {
			return
		}
	}
}

func (s *SkillStore) recoverSyncEmission(ctx context.Context) {
	if s == nil {
		return
	}
	restart := false
	s.syncMu.Lock()
	if s.syncPending && s.sync != nil {
		s.syncPending = false
		s.syncRunning = true
		restart = true
	} else {
		s.syncRunning = false
		s.syncPending = false
	}
	s.syncMu.Unlock()
	if restart {
		go s.runSyncEmission(ctx)
	}
}

func (s *SkillStore) buildSyncEmissionSnapshot(cur *Snapshot) *Snapshot {
	if cur == nil {
		return nil
	}
	s.syncMu.Lock()
	last := s.lastSyncSnapshot
	s.syncMu.Unlock()
	if last == nil {
		return cur
	}
	return diffSkillSnapshots(last, cur)
}

func (s *SkillStore) rememberSyncBaseline(cur *Snapshot) {
	if cur == nil {
		return
	}
	s.syncMu.Lock()
	s.lastSyncSnapshot = cur
	s.syncMu.Unlock()
}

// diffSkillSnapshots returns a delta snapshot containing only the entries that
// differ between last and cur, or nil when nothing changed. Deleted entries are
// encoded by id (suite versions use id+\x1f+version for the removal key).
func diffSkillSnapshots(last, cur *Snapshot) *Snapshot {
	if last == nil || cur == nil {
		return nil
	}
	delta := &Snapshot{Delta: true}
	lastSkills := make(map[string]HubSkillFull, len(last.Skills))
	for _, item := range last.Skills {
		lastSkills[item.ID] = item
	}
	curSkills := make(map[string]struct{}, len(cur.Skills))
	for _, item := range cur.Skills {
		curSkills[item.ID] = struct{}{}
		if prev, ok := lastSkills[item.ID]; !ok || !reflect.DeepEqual(prev, item) {
			delta.Skills = append(delta.Skills, item)
		}
	}
	for id := range lastSkills {
		if _, ok := curSkills[id]; !ok {
			delta.DeletedSkills = append(delta.DeletedSkills, id)
		}
	}
	sort.Strings(delta.DeletedSkills)

	lastSuites := make(map[string]SkillSuiteFull, len(last.Suites))
	for _, item := range last.Suites {
		lastSuites[item.ID] = item
	}
	curSuites := make(map[string]struct{}, len(cur.Suites))
	for _, item := range cur.Suites {
		curSuites[item.ID] = struct{}{}
		if prev, ok := lastSuites[item.ID]; !ok || !reflect.DeepEqual(prev, item) {
			delta.Suites = append(delta.Suites, item)
		}
	}
	for id := range lastSuites {
		if _, ok := curSuites[id]; !ok {
			delta.DeletedSuites = append(delta.DeletedSuites, id)
		}
	}
	sort.Strings(delta.DeletedSuites)

	suiteVersionKeyOf := func(item SkillSuiteFull) string { return item.ID + "\x1f" + item.Version }
	lastVersions := make(map[string]SkillSuiteFull, len(last.SuiteVersions))
	for _, item := range last.SuiteVersions {
		lastVersions[suiteVersionKeyOf(item)] = item
	}
	curVersions := make(map[string]struct{}, len(cur.SuiteVersions))
	for _, item := range cur.SuiteVersions {
		key := suiteVersionKeyOf(item)
		curVersions[key] = struct{}{}
		if prev, ok := lastVersions[key]; !ok || !reflect.DeepEqual(prev, item) {
			delta.SuiteVersions = append(delta.SuiteVersions, item)
		}
	}
	for key := range lastVersions {
		if _, ok := curVersions[key]; !ok {
			delta.DeletedSuiteVersions = append(delta.DeletedSuiteVersions, key)
		}
	}
	sort.Strings(delta.DeletedSuiteVersions)

	for id, items := range cur.Ratings {
		prev, ok := last.Ratings[id]
		if !ok || !reflect.DeepEqual(prev, items) {
			if delta.Ratings == nil {
				delta.Ratings = make(map[string][]SkillRating)
			}
			delta.Ratings[id] = items
		}
	}
	for id := range last.Ratings {
		if _, ok := cur.Ratings[id]; !ok {
			delta.DeletedRatings = append(delta.DeletedRatings, id)
		}
	}
	sort.Strings(delta.DeletedRatings)

	if len(delta.Skills) == 0 && len(delta.Suites) == 0 && len(delta.SuiteVersions) == 0 && len(delta.Ratings) == 0 &&
		len(delta.DeletedSkills) == 0 && len(delta.DeletedSuites) == 0 && len(delta.DeletedSuiteVersions) == 0 && len(delta.DeletedRatings) == 0 {
		return nil
	}
	return delta
}

func (s *SkillStore) DumpSnapshot() (*Snapshot, error) {
	if s == nil {
		return &Snapshot{}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := &Snapshot{
		Skills:        make([]HubSkillFull, 0, len(s.skills)),
		Suites:        make([]SkillSuiteFull, 0, len(s.suites)),
		SuiteVersions: make([]SkillSuiteFull, 0),
		Ratings:       make(map[string][]SkillRating, len(s.ratings)),
	}
	for id := range s.suites {
		item := s.suites[id]
		if item == nil {
			continue
		}
		cp := *item
		cp.Members = append([]SkillSuiteMember(nil), item.Members...)
		cp.Skills = append([]HubSkillFull(nil), item.Skills...)
		snap.Suites = append(snap.Suites, cp)
	}
	// Historical Suite revisions are persisted separately from the current
	// catalog entry; include their complete payloads so an HA peer can roll
	// back after failover.
	if entries, err := os.ReadDir(filepath.Join(s.dir, "suite-versions")); err == nil {
		for _, suiteDir := range entries {
			if !suiteDir.IsDir() {
				continue
			}
			files, _ := os.ReadDir(filepath.Join(s.dir, "suite-versions", suiteDir.Name()))
			for _, file := range files {
				if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
					continue
				}
				data, readErr := os.ReadFile(filepath.Join(s.dir, "suite-versions", suiteDir.Name(), file.Name()))
				if readErr != nil {
					continue
				}
				var revision SkillSuiteFull
				if json.Unmarshal(data, &revision) == nil && revision.ID != "" {
					snap.SuiteVersions = append(snap.SuiteVersions, revision)
				}
			}
		}
	}
	sort.Slice(snap.SuiteVersions, func(i, j int) bool {
		if snap.SuiteVersions[i].ID == snap.SuiteVersions[j].ID {
			return snap.SuiteVersions[i].Version < snap.SuiteVersions[j].Version
		}
		return snap.SuiteVersions[i].ID < snap.SuiteVersions[j].ID
	})
	sort.Slice(snap.Suites, func(i, j int) bool { return snap.Suites[i].ID < snap.Suites[j].ID })
	ids := make([]string, 0, len(s.skills))
	for id := range s.skills {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		item := s.skills[id]
		if item == nil {
			continue
		}
		cp := *item
		if cp.Tags != nil {
			cp.Tags = append([]string(nil), cp.Tags...)
		}
		if cp.Triggers != nil {
			cp.Triggers = append([]string(nil), cp.Triggers...)
		}
		if cp.Steps != nil {
			cp.Steps = append([]HubSkillStep(nil), cp.Steps...)
		}
		if cp.Files != nil {
			cp.Files = cloneStringMap(cp.Files)
		}
		if cp.Manifest.RequiredMCP != nil {
			cp.Manifest.RequiredMCP = append([]string(nil), cp.Manifest.RequiredMCP...)
		}
		if cp.Manifest.Permissions != nil {
			cp.Manifest.Permissions = append([]string(nil), cp.Manifest.Permissions...)
		}
		if cp.Manifest.Dependencies != nil {
			cp.Manifest.Dependencies = append([]SkillDependency(nil), cp.Manifest.Dependencies...)
		}
		snap.Skills = append(snap.Skills, cp)
	}
	ratingIDs := make([]string, 0, len(s.ratings))
	for id := range s.ratings {
		ratingIDs = append(ratingIDs, id)
	}
	sort.Strings(ratingIDs)
	for _, id := range ratingIDs {
		items := s.ratings[id]
		cp := make([]SkillRating, 0, len(items))
		cp = append(cp, items...)
		snap.Ratings[id] = cp
	}
	return snap, nil
}

func (s *SkillStore) CountSnapshotRecords() int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := int64(len(s.skills))
	count += int64(len(s.suites))
	for _, items := range s.ratings {
		count += int64(len(items))
	}
	return count
}

func (s *SkillStore) LoadSnapshot(snap *Snapshot) error {
	if s == nil || snap == nil {
		return nil
	}
	if snap.Delta {
		return s.applyDeltaSnapshot(snap)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("create skill dir: %w", err)
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("read skill dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".json") {
			_ = os.Remove(filepath.Join(s.dir, name))
		}
	}
	_ = os.RemoveAll(filepath.Join(s.dir, "suite-versions"))
	nextSkills := make(map[string]*HubSkillFull, len(snap.Skills))
	for _, item := range snap.Skills {
		skillPath, err := s.skillFilePath(item.ID)
		if err != nil {
			return fmt.Errorf("invalid skill id %s: %w", item.ID, err)
		}
		data, err := json.MarshalIndent(item, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal skill %s: %w", item.ID, err)
		}
		if err := os.WriteFile(skillPath, data, 0o644); err != nil {
			return fmt.Errorf("write skill %s: %w", item.ID, err)
		}
		cp := item
		nextSkills[item.ID] = &cp
	}
	nextSuites := make(map[string]*SkillSuiteFull, len(snap.Suites))
	for _, item := range snap.Suites {
		if !validSuiteID(strings.TrimSpace(item.ID)) {
			continue
		}
		data, err := json.MarshalIndent(item, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal suite %s: %w", item.ID, err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, "suite-"+item.ID+".json"), data, 0o644); err != nil {
			return fmt.Errorf("write suite %s: %w", item.ID, err)
		}
		cp := item
		nextSuites[item.ID] = &cp
	}
	for _, revision := range snap.SuiteVersions {
		if !validSuiteID(revision.ID) || revision.Version == "" {
			continue
		}
		if err := s.persistSuiteVersion(revision); err != nil {
			return fmt.Errorf("write suite version %s@%s: %w", revision.ID, revision.Version, err)
		}
	}
	nextRatings := make(map[string][]SkillRating, len(snap.Ratings))
	ratingIDs := make([]string, 0, len(snap.Ratings))
	for id := range snap.Ratings {
		ratingIDs = append(ratingIDs, id)
	}
	sort.Strings(ratingIDs)
	for _, id := range ratingIDs {
		skillPath, err := s.skillFilePath(id)
		if err != nil {
			return fmt.Errorf("invalid ratings skill id %s: %w", id, err)
		}
		items := append([]SkillRating(nil), snap.Ratings[id]...)
		if len(items) > 0 {
			data, err := json.MarshalIndent(items, "", "  ")
			if err != nil {
				return fmt.Errorf("marshal ratings %s: %w", id, err)
			}
			if err := os.WriteFile(strings.TrimSuffix(skillPath, ".json")+"_ratings.json", data, 0o644); err != nil {
				return fmt.Errorf("write ratings %s: %w", id, err)
			}
		}
		nextRatings[id] = items
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skills = nextSkills
	s.suites = nextSuites
	s.ratings = nextRatings
	s.rebuildIndexFromSkills()
	return nil
}

// applyDeltaSnapshot merges a delta snapshot (HA-1) into the skill catalog
// without wiping entries that are not part of the delta.
func (s *SkillStore) applyDeltaSnapshot(snap *Snapshot) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("create skill dir: %w", err)
	}
	for _, item := range snap.Skills {
		skillPath, err := s.skillFilePath(item.ID)
		if err != nil {
			return fmt.Errorf("invalid skill id %s: %w", item.ID, err)
		}
		data, err := json.MarshalIndent(item, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal skill %s: %w", item.ID, err)
		}
		if err := os.WriteFile(skillPath, data, 0o644); err != nil {
			return fmt.Errorf("write skill %s: %w", item.ID, err)
		}
	}
	for _, id := range snap.DeletedSkills {
		skillPath, err := s.skillFilePath(id)
		if err != nil {
			continue
		}
		_ = os.Remove(skillPath)
	}
	for _, item := range snap.Suites {
		if !validSuiteID(strings.TrimSpace(item.ID)) {
			continue
		}
		data, err := json.MarshalIndent(item, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal suite %s: %w", item.ID, err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, "suite-"+item.ID+".json"), data, 0o644); err != nil {
			return fmt.Errorf("write suite %s: %w", item.ID, err)
		}
	}
	for _, id := range snap.DeletedSuites {
		if !validSuiteID(strings.TrimSpace(id)) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, "suite-"+id+".json"))
	}
	for _, revision := range snap.SuiteVersions {
		if !validSuiteID(revision.ID) || revision.Version == "" {
			continue
		}
		if err := s.persistSuiteVersion(revision); err != nil {
			return fmt.Errorf("write suite version %s@%s: %w", revision.ID, revision.Version, err)
		}
	}
	for _, key := range snap.DeletedSuiteVersions {
		parts := strings.SplitN(key, "\x1f", 2)
		if len(parts) != 2 || !validSuiteID(parts[0]) || parts[1] == "" {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, "suite-versions", parts[0], suiteVersionKey(parts[1])+".json"))
	}
	for id, items := range snap.Ratings {
		skillPath, err := s.skillFilePath(id)
		if err != nil {
			return fmt.Errorf("invalid ratings skill id %s: %w", id, err)
		}
		path := strings.TrimSuffix(skillPath, ".json") + "_ratings.json"
		if len(items) == 0 {
			_ = os.Remove(path)
			continue
		}
		data, err := json.MarshalIndent(items, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal ratings %s: %w", id, err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("write ratings %s: %w", id, err)
		}
	}
	for _, id := range snap.DeletedRatings {
		skillPath, err := s.skillFilePath(id)
		if err != nil {
			continue
		}
		_ = os.Remove(strings.TrimSuffix(skillPath, ".json") + "_ratings.json")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range snap.Skills {
		cp := item
		s.skills[item.ID] = &cp
	}
	for _, id := range snap.DeletedSkills {
		delete(s.skills, id)
	}
	for _, item := range snap.Suites {
		cp := item
		s.suites[item.ID] = &cp
	}
	for _, id := range snap.DeletedSuites {
		delete(s.suites, id)
	}
	for id, items := range snap.Ratings {
		if len(items) == 0 {
			delete(s.ratings, id)
			continue
		}
		s.ratings[id] = append([]SkillRating(nil), items...)
	}
	for _, id := range snap.DeletedRatings {
		delete(s.ratings, id)
	}
	s.rebuildIndexFromSkills()
	return nil
}
func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
