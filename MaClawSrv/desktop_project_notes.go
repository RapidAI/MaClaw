package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/projectnotes"
)

var (
	desktopProjectNotesMu    sync.RWMutex
	desktopProjectNotesStore *projectnotes.Store
)

// initDesktopProjectNotes opens the co-located knowledge.db under dataRoot/state
// and installs the project_note tool & dynamic L1 prompt hooks. Fail-open: an
// open error logs a warning and never prevents MaClawSrv from starting.
func initDesktopProjectNotes(dataRoot string) {
	dbPath := filepath.Join(strings.TrimSpace(dataRoot), "state", "knowledge.db")
	store, err := projectnotes.Open(dbPath)
	if err != nil {
		log.Printf("[project-notes] fail-open init %s: %v", dbPath, err)
		return
	}
	setDesktopProjectNotesStore(store)
}

func setDesktopProjectNotesStore(store *projectnotes.Store) {
	desktopProjectNotesMu.Lock()
	desktopProjectNotesStore = store
	desktopProjectNotesMu.Unlock()
	if store != nil {
		agentservice.DesktopProjectNote = desktopProjectNoteCall
		agentservice.DesktopProjectNotesPrompt = desktopProjectNotesPrompt
	} else {
		agentservice.DesktopProjectNote = nil
		agentservice.DesktopProjectNotesPrompt = nil
	}
}

func getDesktopProjectNotesStore() *projectnotes.Store {
	desktopProjectNotesMu.RLock()
	defer desktopProjectNotesMu.RUnlock()
	return desktopProjectNotesStore
}

func closeDesktopProjectNotes() {
	desktopProjectNotesMu.Lock()
	store := desktopProjectNotesStore
	desktopProjectNotesStore = nil
	desktopProjectNotesMu.Unlock()
	agentservice.DesktopProjectNote = nil
	agentservice.DesktopProjectNotesPrompt = nil
	if store != nil {
		_ = store.Close()
	}
}

// desktopRepoOwnerUser strips the "::desk::<bot>" suffix from scope.UserID so
// repo-tool bindings share the exact same owner key as project_note tool calls.
func desktopRepoOwnerUser(scope agentruntime.Scope) string {
	u := strings.TrimSpace(scope.UserID)
	if idx := strings.Index(u, "::desk::"); idx > 0 {
		return strings.TrimSpace(u[:idx])
	}
	return u
}

// desktopProjectNoteBindRepo automatically binds a session to the project
// identified by repoPath when the repo tool operates on it.
func desktopProjectNoteBindRepo(ctx context.Context, tenantID, userID, sessionID, repoPath string) {
	store := getDesktopProjectNotesStore()
	repoPath = strings.TrimSpace(repoPath)
	sessionID = strings.TrimSpace(sessionID)
	if store == nil || repoPath == "" || sessionID == "" || strings.TrimSpace(userID) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	proj, err := store.ResolveOrCreateProject(ctx, tenantID, userID, projectnotes.AliasRepo, repoPath, repoPath)
	if err != nil || proj == nil {
		return
	}
	_ = store.BindSessionProject(ctx, tenantID, userID, sessionID, proj.ID, "repo_tool")
}

func desktopProjectNotesPrompt(ctx context.Context, tenantID, userID, sessionID, botID string) string {
	store := getDesktopProjectNotesStore()
	if store == nil || strings.TrimSpace(userID) == "" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return store.BuildL1PromptBlock(ctx, tenantID, userID, sessionID, botID)
}

func desktopProjectNoteCall(ctx context.Context, call agentservice.ProjectNoteCall) (string, error) {
	store := getDesktopProjectNotesStore()
	if store == nil {
		return "", fmt.Errorf("project notes store is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	action := strings.ToLower(strings.TrimSpace(stringArg(call.Args, "action")))
	tenantID := strings.TrimSpace(call.TenantID)
	userID := strings.TrimSpace(call.UserID)
	botID := strings.TrimSpace(call.BotID)
	sessionID := strings.TrimSpace(call.SessionID)
	projectArg := strings.TrimSpace(stringArg(call.Args, "project"))

	resolveScope := func(createIfMissing bool) (string, string, *projectnotes.Project, error) {
		scope := strings.ToLower(strings.TrimSpace(stringArg(call.Args, "scope")))
		if scope == projectnotes.ScopeBot {
			if botID == "" {
				return "", "", nil, fmt.Errorf("bot_id is unavailable for bot-scoped notes")
			}
			return projectnotes.ScopeBot, botID, nil, nil
		}
		if projectArg != "" {
			if p, err := store.ResolveProject(ctx, tenantID, userID, projectArg); err == nil {
				// Only bind session on write paths (createIfMissing == true); read-only
				// list/search with an explicit project must not hijack the session binding.
				if createIfMissing && sessionID != "" {
					_ = store.BindSessionProject(ctx, tenantID, userID, sessionID, p.ID, "note_tool")
				}
				return projectnotes.ScopeProject, p.ID, p, nil
			}
			if createIfMissing {
				kind := projectnotes.AliasName
				if strings.Contains(projectArg, "/") && !strings.HasPrefix(projectArg, "/") {
					kind = projectnotes.AliasRepo
				}
				p, err := store.ResolveOrCreateProject(ctx, tenantID, userID, kind, projectArg, projectArg)
				if err != nil {
					return "", "", nil, err
				}
				if sessionID != "" {
					_ = store.BindSessionProject(ctx, tenantID, userID, sessionID, p.ID, "note_tool")
				}
				return projectnotes.ScopeProject, p.ID, p, nil
			}
			return "", "", nil, fmt.Errorf("project %q not found", projectArg)
		}
		if sessionID != "" {
			if p, err := store.SessionProject(ctx, tenantID, userID, sessionID); err == nil {
				return projectnotes.ScopeProject, p.ID, p, nil
			}
		}
		if scope == projectnotes.ScopeProject {
			return "", "", nil, fmt.Errorf("no project is bound to this session; pass project=<name or owner/repo> or call action=bind first")
		}
		if botID != "" {
			return projectnotes.ScopeBot, botID, nil, nil
		}
		return "", "", nil, fmt.Errorf("project or bot scope is required")
	}

	switch action {
	case "bind":
		if projectArg == "" {
			return "", fmt.Errorf("project is required for action=bind")
		}
		kind := projectnotes.AliasName
		if strings.Contains(projectArg, "/") && !strings.HasPrefix(projectArg, "/") {
			kind = projectnotes.AliasRepo
		}
		p, err := store.ResolveOrCreateProject(ctx, tenantID, userID, kind, projectArg, projectArg)
		if err != nil {
			return "", err
		}
		if sessionID != "" {
			if err := store.BindSessionProject(ctx, tenantID, userID, sessionID, p.ID, "note_tool"); err != nil {
				return "", err
			}
		}
		notes, _ := store.ListNotes(ctx, projectnotes.ListFilter{
			TenantID: tenantID, UserID: userID, ScopeType: projectnotes.ScopeProject, ScopeID: p.ID, Status: projectnotes.StatusActive, Limit: 20,
		})
		return formatProjectNotesList(fmt.Sprintf("bound session to project %s (id=%s)", p.DisplayName, p.ID), notes), nil

	case "list":
		scopeType, scopeID, proj, err := resolveScope(false)
		if err != nil {
			return "", err
		}
		limit := srvScheduleIntArg(call.Args, "limit", 20)
		notes, err := store.ListNotes(ctx, projectnotes.ListFilter{
			TenantID: tenantID, UserID: userID, ScopeType: scopeType, ScopeID: scopeID, Status: projectnotes.StatusActive, Limit: limit,
		})
		if err != nil {
			return "", err
		}
		header := fmt.Sprintf("notes (%s:%s)", scopeType, scopeID)
		if proj != nil {
			header = fmt.Sprintf("project notes for %s (id=%s)", proj.DisplayName, proj.ID)
		}
		return formatProjectNotesList(header, notes), nil

	case "search":
		scopeType, scopeID, proj, err := resolveScope(false)
		if err != nil {
			// Allow cross-project search for this user when no project is bound yet.
			scopeType, scopeID = "", ""
		}
		query := strings.TrimSpace(stringArg(call.Args, "query"))
		limit := srvScheduleIntArg(call.Args, "limit", 10)
		notes, err := store.SearchNotes(ctx, tenantID, userID, scopeType, scopeID, query, limit)
		if err != nil {
			return "", err
		}
		header := fmt.Sprintf("search results for %q", query)
		if proj != nil {
			header = fmt.Sprintf("search results in %s for %q", proj.DisplayName, query)
		}
		return formatProjectNotesList(header, notes), nil

	case "save":
		scopeType, scopeID, _, err := resolveScope(true)
		if err != nil {
			return "", err
		}
		res, err := store.SaveNote(ctx, projectnotes.SaveInput{
			TenantID:    tenantID,
			UserID:      userID,
			ScopeType:   scopeType,
			ScopeID:     scopeID,
			Category:    stringArg(call.Args, "category"),
			Title:       stringArg(call.Args, "title"),
			Summary:     stringArg(call.Args, "summary"),
			Content:     stringArg(call.Args, "content"),
			Pinned:      boolArg(call.Args, "pinned"),
			EditedBy:    projectnotes.EditedByBot,
			SourceBotID: botID,
			SourceRunID: strings.TrimSpace(call.RunID),
		})
		if err != nil {
			return "", err
		}
		if res.DuplicateOf != nil {
			return fmt.Sprintf("duplicate active note already exists: note_id=%s version=%d title=%q summary=%q. Call action=update or action=supersede if you want to modify it.",
				res.DuplicateOf.ID, res.DuplicateOf.Version, res.DuplicateOf.Title, res.DuplicateOf.Summary), nil
		}
		msg := fmt.Sprintf("saved note_id=%s scope=%s:%s category=%s title=%q", res.Note.ID, res.Note.ScopeType, res.Note.ScopeID, res.Note.Category, res.Note.Title)
		if res.SoftCapWarning != "" {
			msg += "\nwarning: " + res.SoftCapWarning
		}
		return msg, nil

	case "update":
		noteID := strings.TrimSpace(stringArg(call.Args, "note_id"))
		if noteID == "" {
			return "", fmt.Errorf("note_id is required for action=update")
		}
		_, hasContent := call.Args["content"]
		var pinnedPtr *bool
		if _, hasPinned := call.Args["pinned"]; hasPinned {
			v := boolArg(call.Args, "pinned")
			pinnedPtr = &v
		}
		updated, err := store.UpdateNote(ctx, projectnotes.UpdateInput{
			TenantID:        tenantID,
			UserID:          userID,
			NoteID:          noteID,
			ExpectedVersion: srvScheduleIntArg(call.Args, "expected_version", 0),
			Title:           stringArg(call.Args, "title"),
			Summary:         stringArg(call.Args, "summary"),
			Content:         stringArg(call.Args, "content"),
			HasContent:      hasContent,
			Category:        stringArg(call.Args, "category"),
			Pinned:          pinnedPtr,
			Actor:           projectnotes.EditedByBot,
			SourceBotID:     botID,
			SourceRunID:     strings.TrimSpace(call.RunID),
		})
		if err != nil {
			if errors.Is(err, projectnotes.ErrProtectedUserNote) {
				return "", fmt.Errorf("this pinned note was manually edited by the user and cannot be overwritten by the bot; ask the user before changing it")
			}
			return "", err
		}
		return fmt.Sprintf("updated note_id=%s version=%d title=%q", updated.ID, updated.Version, updated.Title), nil

	case "supersede":
		oldID := strings.TrimSpace(stringArg(call.Args, "old_note_id"))
		if oldID == "" {
			oldID = strings.TrimSpace(stringArg(call.Args, "note_id"))
		}
		if oldID == "" {
			return "", fmt.Errorf("old_note_id is required for action=supersede")
		}
		newNote, err := store.SupersedeNote(ctx, oldID, projectnotes.SaveInput{
			TenantID:    tenantID,
			UserID:      userID,
			Category:    stringArg(call.Args, "category"),
			Title:       stringArg(call.Args, "title"),
			Summary:     stringArg(call.Args, "summary"),
			Content:     stringArg(call.Args, "content"),
			Pinned:      boolArg(call.Args, "pinned"),
			EditedBy:    projectnotes.EditedByBot,
			SourceBotID: botID,
			SourceRunID: strings.TrimSpace(call.RunID),
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("superseded %s with note_id=%s title=%q", oldID, newNote.ID, newNote.Title), nil

	case "delete":
		noteID := strings.TrimSpace(stringArg(call.Args, "note_id"))
		if noteID == "" {
			return "", fmt.Errorf("note_id is required for action=delete")
		}
		if err := store.DeleteNote(ctx, tenantID, userID, noteID, projectnotes.EditedByBot); err != nil {
			return "", err
		}
		return fmt.Sprintf("archived note_id=%s (restorable within 30 days)", noteID), nil

	case "restore":
		noteID := strings.TrimSpace(stringArg(call.Args, "note_id"))
		if noteID == "" {
			return "", fmt.Errorf("note_id is required for action=restore")
		}
		restored, err := store.RestoreNote(ctx, tenantID, userID, noteID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("restored note_id=%s title=%q", restored.ID, restored.Title), nil

	default:
		return "", fmt.Errorf("unknown project_note action %q", action)
	}
}

func formatProjectNotesList(header string, notes []projectnotes.Note) string {
	if len(notes) == 0 {
		return header + ": (none)"
	}
	var b strings.Builder
	b.WriteString(header + ":\n")
	for _, n := range notes {
		pin := ""
		if n.Pinned {
			pin = " [pinned]"
		}
		fmt.Fprintf(&b, "- id=%s v=%d (%s%s, by=%s) %s: %s\n", n.ID, n.Version, n.Category, pin, n.EditedBy, n.Title, n.Summary)
		if strings.TrimSpace(n.Content) != "" && strings.TrimSpace(n.Content) != strings.TrimSpace(n.Summary) {
			fmt.Fprintf(&b, "  detail: %s\n", n.Content)
		}
	}
	return strings.TrimSpace(b.String())
}

// Keep json imported for future structured payload helpers.
var _ = json.Marshal
