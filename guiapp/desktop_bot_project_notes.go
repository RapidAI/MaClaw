package guiapp

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// DesktopBotProjectAlias is the GUI view of one logical project alias.
type DesktopBotProjectAlias struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	CreatedAt int64  `json:"created_at"`
}

// DesktopBotProjectInfo is the GUI view of one logical shared project.
type DesktopBotProjectInfo struct {
	ID           string                   `json:"id"`
	DisplayName  string                   `json:"display_name"`
	CollectionID string                   `json:"collection_id"`
	PrimaryRepo  string                   `json:"primary_repo"`
	Aliases      []DesktopBotProjectAlias `json:"aliases,omitempty"`
	ActiveNotes  int                      `json:"active_notes"`
	CreatedAt    int64                    `json:"created_at"`
	UpdatedAt    int64                    `json:"updated_at"`
}

// DesktopBotProjectNoteInfo is the GUI view of one project or bot note.
type DesktopBotProjectNoteInfo struct {
	ID           string `json:"id"`
	ScopeType    string `json:"scope_type"`
	ScopeID      string `json:"scope_id"`
	Category     string `json:"category"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Content      string `json:"content"`
	Pinned       bool   `json:"pinned"`
	Status       string `json:"status"`
	SupersededBy string `json:"superseded_by,omitempty"`
	Version      int    `json:"version"`
	EditedBy     string `json:"edited_by"`
	SourceBotID  string `json:"source_bot_id,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// DesktopBotProjectNotesSnapshot bundles notes and projects for the UI panel.
type DesktopBotProjectNotesSnapshot struct {
	Notes    []DesktopBotProjectNoteInfo `json:"notes"`
	Projects []DesktopBotProjectInfo     `json:"projects"`
}

// DesktopBotProjectNoteCreateRequest creates a user-authored project or bot note.
type DesktopBotProjectNoteCreateRequest struct {
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	BotID       string `json:"bot_id"`
	Category    string `json:"category"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	Content     string `json:"content"`
	Pinned      bool   `json:"pinned"`
}

// DesktopBotProjectNoteUpdateRequest updates an existing note.
type DesktopBotProjectNoteUpdateRequest struct {
	BotID           string  `json:"bot_id"`
	ExpectedVersion int     `json:"expected_version"`
	Title           string  `json:"title"`
	Summary         string  `json:"summary"`
	Content         *string `json:"content,omitempty"`
	Category        string  `json:"category"`
	Pinned          *bool   `json:"pinned,omitempty"`
}

func (a *App) ListDesktopBotProjectNotes(botID, projectID, query string) (DesktopBotProjectNotesSnapshot, error) {
	empty := DesktopBotProjectNotesSnapshot{
		Notes:    []DesktopBotProjectNoteInfo{},
		Projects: []DesktopBotProjectInfo{},
	}
	if a == nil {
		return empty, fmt.Errorf("app unavailable")
	}
	if desktopBotExchangeOverride == nil {
		if _, _, err := a.getHubCredentials(); err != nil {
			return empty, err
		}
	}
	q := url.Values{}
	if id := strings.TrimSpace(botID); id != "" {
		q.Set("bot_id", id)
	}
	if pid := strings.TrimSpace(projectID); pid != "" {
		q.Set("project_id", pid)
	}
	if text := strings.TrimSpace(query); text != "" {
		q.Set("q", text)
	}
	path := "/api/v1/project-notes"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out DesktopBotProjectNotesSnapshot
	if err := a.desktopBotCall(ctx, "GET", path, nil, &out, 10*time.Second); err != nil {
		return empty, err
	}
	if out.Notes == nil {
		out.Notes = []DesktopBotProjectNoteInfo{}
	}
	if out.Projects == nil {
		out.Projects = []DesktopBotProjectInfo{}
	}
	return out, nil
}

func (a *App) CreateDesktopBotProjectNote(req DesktopBotProjectNoteCreateRequest) (DesktopBotProjectNoteInfo, error) {
	var zero DesktopBotProjectNoteInfo
	if a == nil {
		return zero, fmt.Errorf("app unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Note DesktopBotProjectNoteInfo `json:"note"`
	}
	if err := a.desktopBotCall(ctx, "POST", "/api/v1/project-notes", req, &out, 10*time.Second); err != nil {
		return zero, err
	}
	return out.Note, nil
}

func (a *App) UpdateDesktopBotProjectNote(id string, req DesktopBotProjectNoteUpdateRequest) (DesktopBotProjectNoteInfo, error) {
	var zero DesktopBotProjectNoteInfo
	if a == nil {
		return zero, fmt.Errorf("app unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return zero, fmt.Errorf("note id is required")
	}
	path := "/api/v1/project-notes/" + url.PathEscape(id)
	if bid := strings.TrimSpace(req.BotID); bid != "" {
		path += "?bot_id=" + url.QueryEscape(bid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Note DesktopBotProjectNoteInfo `json:"note"`
	}
	if err := a.desktopBotCall(ctx, "PATCH", path, req, &out, 10*time.Second); err != nil {
		return zero, err
	}
	return out.Note, nil
}

func (a *App) DeleteDesktopBotProjectNote(id, botID string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("note id is required")
	}
	path := "/api/v1/project-notes/" + url.PathEscape(id)
	if bid := strings.TrimSpace(botID); bid != "" {
		path += "?bot_id=" + url.QueryEscape(bid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return a.desktopBotCall(ctx, "DELETE", path, nil, nil, 10*time.Second)
}

func (a *App) RestoreDesktopBotProjectNote(id, botID string) (DesktopBotProjectNoteInfo, error) {
	var zero DesktopBotProjectNoteInfo
	if a == nil {
		return zero, fmt.Errorf("app unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return zero, fmt.Errorf("note id is required")
	}
	path := "/api/v1/project-notes/" + url.PathEscape(id) + "/restore"
	if bid := strings.TrimSpace(botID); bid != "" {
		path += "?bot_id=" + url.QueryEscape(bid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Note DesktopBotProjectNoteInfo `json:"note"`
	}
	if err := a.desktopBotCall(ctx, "POST", path, nil, &out, 10*time.Second); err != nil {
		return zero, err
	}
	return out.Note, nil
}

func (a *App) MergeDesktopBotProjects(fromID, intoID, botID string) (DesktopBotProjectInfo, error) {
	var zero DesktopBotProjectInfo
	if a == nil {
		return zero, fmt.Errorf("app unavailable")
	}
	path := "/api/v1/projects/merge"
	if bid := strings.TrimSpace(botID); bid != "" {
		path += "?bot_id=" + url.QueryEscape(bid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out struct {
		Project DesktopBotProjectInfo `json:"project"`
	}
	body := map[string]string{
		"from_project_id": strings.TrimSpace(fromID),
		"into_project_id": strings.TrimSpace(intoID),
		"bot_id":          strings.TrimSpace(botID),
	}
	if err := a.desktopBotCall(ctx, "POST", path, body, &out, 10*time.Second); err != nil {
		return zero, err
	}
	return out.Project, nil
}
