package memory

import (
	"sort"
	"strings"
	"time"
)

// HostStatusCatRow is one category row in host-facing status projections.
type HostStatusCatRow struct {
	Category string  `json:"category"`
	Count    int     `json:"count"`
	Percent  float64 `json:"percent"`
}

// HostStatusData is the structured memory status used by GUI/TUI/server hosts.
type HostStatusData struct {
	TotalEntries      int     `json:"total_entries"`
	MaxCapacity       int     `json:"max_capacity"`
	CapacityPercent   float64 `json:"capacity_percent"`
	RecallableEntries int     `json:"recallable_entries"`
	// TaskManagementEntries counts durable task-management rows (sidebar/project
	// task list records). They are intentionally excluded from RecallableEntries
	// and Categories so they do not read as task_artifact memory bloat.
	TaskManagementEntries int                `json:"task_management_entries,omitempty"`
	DormantEntries        int                `json:"dormant_entries"`
	SupersededEntries     int                `json:"superseded_entries"`
	InvalidEntries        int                `json:"invalid_entries"`
	ArchivedEntries       int                `json:"archived_entries"`
	StaleEntries          int                `json:"stale_entries"`
	PinnedEntries         int                `json:"pinned_entries"`
	EmbedderActive        bool               `json:"embedder_active"`
	NoEmbedding           int                `json:"no_embedding"`
	OldestEntry           string             `json:"oldest_entry,omitempty"`
	NewestEntry           string             `json:"newest_entry,omitempty"`
	Categories            []HostStatusCatRow `json:"categories"`
}

// ListEntriesForHost returns active memory entries for host management UIs.
func (s *Store) ListEntriesForHost(category Category, keyword string) []Entry {
	if s == nil {
		return nil
	}
	return s.ListActiveForOwner(category, keyword, "", false)
}

// ListActiveForOwner returns active entries matching category and keyword.
// An empty ownerID keeps every owner. A named owner in strict mode must match
// exactly. Otherwise legacy empty-owner rows stay visible and other named
// owners stay out.
func (s *Store) ListActiveForOwner(category Category, keyword, ownerID string, strictOwner bool) []Entry {
	if s == nil {
		return nil
	}
	listed := s.List(category, keyword)
	ownerID = strings.TrimSpace(ownerID)
	out := make([]Entry, 0, len(listed))
	for _, entry := range listed {
		if !entry.IsActive() {
			continue
		}
		if ownerID != "" {
			if strictOwner {
				if !memoryOwnersEqual(entry.OwnerID, ownerID) {
					continue
				}
			} else if !namedOwnerVisible(entry.OwnerID, ownerID) {
				continue
			}
			if entry.Boundary != nil && strings.TrimSpace(entry.Boundary.OwnerID) != "" && !memoryOwnersEqual(entry.Boundary.OwnerID, ownerID) {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

// ListArchiveEntriesForHost returns archived memory entries for host management UIs.
func (s *Store) ListArchiveEntriesForHost(category Category, keyword string) []Entry {
	if s == nil {
		return nil
	}
	return s.ListArchive(category, keyword)
}

// SearchEntriesForHost returns ranked memory search results for host UIs and CLIs.
func (s *Store) SearchEntriesForHost(category Category, keyword string, limit int) []Entry {
	if s == nil {
		return nil
	}
	return s.Search(category, keyword, limit)
}

// StatsForHost returns aggregate store statistics for host tools.
func (s *Store) StatsForHost() StoreStats {
	if s == nil {
		return StoreStats{Categories: map[Category]int{}}
	}
	return s.Stats()
}

// FlushForHost persists pending memory changes for host workflows that need a
// durability boundary before reading derived projections.
func (s *Store) FlushForHost() error {
	if s == nil {
		return nil
	}
	return s.Flush()
}

// RecentArtifactTitlesForHost returns display-ready titles for recently created
// task artifacts. Hosts use this projection instead of scanning memory entries
// and duplicating artifact title rules.
func (s *Store) RecentArtifactTitlesForHost(since time.Time, limit int) []string {
	if s == nil || limit <= 0 {
		return nil
	}
	entries := s.EntriesSince(since)
	titles := make([]string, 0, limit)
	for _, entry := range entries {
		if MapToCanonical(entry.Category) != CategoryTaskArtifact {
			continue
		}
		title := artifactTitleForHost(entry)
		if title == "" {
			continue
		}
		titles = append(titles, title)
		if len(titles) >= limit {
			break
		}
	}
	return titles
}

func artifactTitleForHost(entry Entry) string {
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = strings.TrimSpace(entry.Content)
	}
	if title == "" {
		return ""
	}
	runes := []rune(strings.ReplaceAll(title, "\n", " "))
	if len(runes) > 50 {
		return string(runes[:50]) + "..."
	}
	return string(runes)
}

// HealthReportForHost returns an aggregate health projection for host UIs.
func (s *Store) HealthReportForHost() *HealthReport {
	if s == nil {
		return &HealthReport{}
	}
	return s.HealthReport()
}

// StatusForHost returns the common structured memory status projection used by
// host UI surfaces. It centralizes category percentages and stable sorting.
func (s *Store) StatusForHost() *HostStatusData {
	if s == nil {
		return &HostStatusData{MaxCapacity: 2000, Categories: []HostStatusCatRow{}}
	}
	hr := s.HealthReport()
	data := &HostStatusData{
		TotalEntries:          hr.ActiveEntries,
		MaxCapacity:           hr.MaxCapacity,
		CapacityPercent:       hr.CapacityPercent,
		RecallableEntries:     hr.RecallableEntries,
		TaskManagementEntries: hr.TaskManagementEntries,
		DormantEntries:        hr.DormantEntries,
		SupersededEntries:     hr.SupersededEntries,
		InvalidEntries:        hr.InvalidEntries,
		ArchivedEntries:       hr.ArchivedEntries,
		StaleEntries:          hr.StaleEntries,
		PinnedEntries:         hr.PinnedEntries,
		EmbedderActive:        hr.EmbedderActive,
		NoEmbedding:           hr.NoEmbedding,
		OldestEntry:           hr.OldestEntry,
		NewestEntry:           hr.NewestEntry,
		Categories:            []HostStatusCatRow{},
	}
	total := hr.RecallableEntries
	if total == 0 {
		total = 1
	}
	for category, count := range hr.RecallableCategoryCounts {
		data.Categories = append(data.Categories, HostStatusCatRow{
			Category: category,
			Count:    count,
			Percent:  float64(count) / float64(total) * 100,
		})
	}
	sort.SliceStable(data.Categories, func(i, j int) bool {
		if data.Categories[i].Count != data.Categories[j].Count {
			return data.Categories[i].Count > data.Categories[j].Count
		}
		return data.Categories[i].Category < data.Categories[j].Category
	})
	return data
}
