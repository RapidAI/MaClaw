package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/projectnotes"
)

func (s *HTTPServer) handleListProjectNotes(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusOK, map[string]any{"notes": []projectnotes.Note{}, "projects": []projectnotes.Project{}})
		return
	}
	q := r.URL.Query()
	scopeType := strings.TrimSpace(q.Get("scope_type"))
	scopeID := strings.TrimSpace(q.Get("scope_id"))
	if projID := strings.TrimSpace(q.Get("project_id")); projID != "" {
		scopeType = projectnotes.ScopeProject
		scopeID = projID
	} else if botID := strings.TrimSpace(q.Get("bot_id")); botID != "" && scopeType == "" {
		scopeType = projectnotes.ScopeBot
		scopeID = botID
	}
	status := strings.TrimSpace(q.Get("status"))
	queryText := strings.TrimSpace(q.Get("q"))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))

	var (
		notes []projectnotes.Note
		err   error
	)
	if queryText != "" {
		notes, err = store.SearchNotes(r.Context(), p.TenantID, p.UserID, scopeType, scopeID, queryText, limit)
	} else {
		notes, err = store.ListNotes(r.Context(), projectnotes.ListFilter{
			TenantID:  p.TenantID,
			UserID:    p.UserID,
			ScopeType: scopeType,
			ScopeID:   scopeID,
			Status:    status,
			Limit:     limit,
		})
	}
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	if notes == nil {
		notes = []projectnotes.Note{}
	}
	projects, _ := store.ListProjects(r.Context(), p.TenantID, p.UserID, 50)
	if projects == nil {
		projects = []projectnotes.Project{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": notes, "projects": projects})
}

func (s *HTTPServer) handleCreateProjectNote(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	var req struct {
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
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	scopeType := strings.ToLower(strings.TrimSpace(req.ScopeType))
	scopeID := strings.TrimSpace(req.ScopeID)
	if scopeType == "" {
		if strings.TrimSpace(req.ProjectID) != "" || strings.TrimSpace(req.ProjectName) != "" {
			scopeType = projectnotes.ScopeProject
		} else if strings.TrimSpace(req.BotID) != "" {
			scopeType = projectnotes.ScopeBot
		}
	}
	if scopeType == projectnotes.ScopeProject {
		if scopeID == "" {
			scopeID = strings.TrimSpace(req.ProjectID)
		}
		if scopeID == "" && strings.TrimSpace(req.ProjectName) != "" {
			kind := projectnotes.AliasName
			if strings.Contains(req.ProjectName, "/") && !strings.HasPrefix(req.ProjectName, "/") {
				kind = projectnotes.AliasRepo
			}
			proj, err := store.ResolveOrCreateProject(r.Context(), p.TenantID, p.UserID, kind, req.ProjectName, req.ProjectName)
			if err != nil {
				writeProjectNotesError(w, err)
				return
			}
			scopeID = proj.ID
		}
	} else if scopeType == projectnotes.ScopeBot && scopeID == "" {
		scopeID = strings.TrimSpace(req.BotID)
	}

	res, err := store.SaveNote(r.Context(), projectnotes.SaveInput{
		TenantID:    p.TenantID,
		UserID:      p.UserID,
		ScopeType:   scopeType,
		ScopeID:     scopeID,
		Category:    req.Category,
		Title:       req.Title,
		Summary:     req.Summary,
		Content:     req.Content,
		Pinned:      req.Pinned,
		EditedBy:    projectnotes.EditedByUser,
		SourceBotID: strings.TrimSpace(req.BotID),
	})
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *HTTPServer) handleUpdateProjectNote(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	noteID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		ExpectedVersion int     `json:"expected_version"`
		Title           string  `json:"title"`
		Summary         string  `json:"summary"`
		Content         *string `json:"content"`
		Category        string  `json:"category"`
		Pinned          *bool   `json:"pinned"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	in := projectnotes.UpdateInput{
		TenantID:        p.TenantID,
		UserID:          p.UserID,
		NoteID:          noteID,
		ExpectedVersion: req.ExpectedVersion,
		Title:           req.Title,
		Summary:         req.Summary,
		Category:        req.Category,
		Pinned:          req.Pinned,
		Actor:           projectnotes.EditedByUser,
	}
	if req.Content != nil {
		in.Content = *req.Content
		in.HasContent = true
	}
	updated, err := store.UpdateNote(r.Context(), in)
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"note": updated})
}

func (s *HTTPServer) handleDeleteProjectNote(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	noteID := strings.TrimSpace(r.PathValue("id"))
	if err := store.DeleteNote(r.Context(), p.TenantID, p.UserID, noteID, projectnotes.EditedByUser); err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "archived", "id": noteID})
}

func (s *HTTPServer) handleRestoreProjectNote(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	noteID := strings.TrimSpace(r.PathValue("id"))
	restored, err := store.RestoreNote(r.Context(), p.TenantID, p.UserID, noteID)
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"note": restored})
}

func (s *HTTPServer) handleListProjects(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusOK, map[string]any{"projects": []projectnotes.Project{}})
		return
	}
	projects, err := store.ListProjects(r.Context(), p.TenantID, p.UserID, 100)
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	if projects == nil {
		projects = []projectnotes.Project{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *HTTPServer) handleAddProjectAlias(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	projectID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if err := store.AddAlias(r.Context(), p.TenantID, p.UserID, projectID, req.Kind, req.Value); err != nil {
		writeProjectNotesError(w, err)
		return
	}
	proj, err := store.GetProject(r.Context(), p.TenantID, p.UserID, projectID)
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": proj})
}

func (s *HTTPServer) handleMergeProjects(w http.ResponseWriter, r *http.Request, p agentservice.Principal) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project notes store is unavailable"})
		return
	}
	var req struct {
		FromProjectID string `json:"from_project_id"`
		IntoProjectID string `json:"into_project_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	merged, err := store.MergeProjects(r.Context(), p.TenantID, p.UserID, req.FromProjectID, req.IntoProjectID)
	if err != nil {
		writeProjectNotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": merged})
}

func writeProjectNotesError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, projectnotes.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, projectnotes.ErrVersionConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, projectnotes.ErrProtectedUserNote), errors.Is(err, projectnotes.ErrCredentialRefused):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, projectnotes.ErrRunWriteLimit):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
}
