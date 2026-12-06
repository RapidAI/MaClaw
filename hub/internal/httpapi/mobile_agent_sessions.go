package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// Assistant sessions for the middle assistant page: one main session plus
// named sessions, shared by phone and desktop. Sessions and their turns live
// in the Mobile state store (the same sqlite database as drafts and meeting
// recordings), so the owner purge path removes them together with everything
// else the owner left behind.

const (
	mobileAgentSessionMainID           = "main"
	mobileAgentSessionDefaultTitle     = "新对话"
	mobileAgentSessionTitleMaxRunes    = 40
	mobileAgentSessionMessageLimit     = 50
	mobileAgentSessionMessageLimitMax  = 200
	mobileAgentSessionStoreUnavailable = "SESSION_STORE_UNAVAILABLE"
	mobileAgentSessionNotFoundCode     = "SESSION_NOT_FOUND"
)

// mobileAgentSessionTimeLayout is a fixed width UTC timestamp so the sqlite
// text columns compare and sort chronologically (RFC3339Nano trims trailing
// zeros, which breaks lexicographic ordering of equal instants).
const mobileAgentSessionTimeLayout = "2006-01-02T15:04:05.000000000Z"

// mobileAgentSessionRoleUser / mobileAgentSessionRoleAssistant are the two
// transcript roles a stored message can carry.
const (
	mobileAgentSessionRoleUser      = "user"
	mobileAgentSessionRoleAssistant = "assistant"
)

var (
	errMobileAgentSessionNotFound      = errors.New("assistant session not found")
	errMobileAgentSessionTitleRequired = errors.New("assistant session title is required")
)

type mobileAgentSessionRecord struct {
	ID        string
	TenantID  string
	OwnerID   string
	Title     string
	IsMain    bool
	Pinned    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

type mobileAgentMessageRecord struct {
	ID        string
	TenantID  string
	OwnerID   string
	SessionID string
	Role      string // "user" | "assistant"
	Text      string
	Sources   []map[string]string // web citations, may be empty
	// BotID is the bot that answered the turn. An empty value means the
	// assistant's own agent answered it.
	BotID     string `json:"bot_id,omitempty"`
	BotName   string `json:"bot_name,omitempty"`
	CreatedAt time.Time
}

type mobileAgentSessionCreateRequest struct {
	Title string `json:"title"`
}

type mobileAgentSessionUpdateRequest struct {
	Title  *string `json:"title"`
	Pinned *bool   `json:"pinned"`
}

// mobileAgentSessionSeq keeps generated ids unique even when two turns land
// in the same nanosecond.
var mobileAgentSessionSeq atomic.Uint64

func mobileAgentSessionNewID(prefix string) string {
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UTC().UnixNano(), mobileAgentSessionSeq.Add(1))
}

// mobileAgentSessionNormalizeID maps an empty session id to the main session:
// old clients send no session id and their turns belong to the main session.
func mobileAgentSessionNormalizeID(sessionID string) string {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return mobileAgentSessionMainID
	}
	return id
}

// mobileAgentSessionTitle clips a title to 40 runes (like mobileAgentJobTitle).
func mobileAgentSessionTitle(title string) string {
	title = strings.TrimSpace(title)
	runes := []rune(title)
	if len(runes) > mobileAgentSessionTitleMaxRunes {
		return string(runes[:mobileAgentSessionTitleMaxRunes]) + "…"
	}
	return title
}

func mobileAgentSessionTime(t time.Time) string {
	return t.UTC().Format(mobileAgentSessionTimeLayout)
}

func mobileAgentSessionBoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// mobileAgentSessionStore opens the shared Mobile state database. The session
// tables live next to drafts and recordings, so one purge covers them all.
func mobileAgentSessionStore() (*sql.DB, error) {
	path := mobileStatePath()
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("mobile state path is empty")
	}
	db, fallback, err := mobileOpenStateDB(path)
	if err != nil {
		return nil, err
	}
	if fallback {
		return nil, errors.New("mobile state store is unavailable")
	}
	return db, nil
}

func mobileAgentSessionWriteTx(tx *sql.Tx, record mobileAgentSessionRecord) error {
	payload, err := mobileJSONPayload(record)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO mobile_agent_sessions(tenant_id,owner_id,id,title,is_main,pinned,created_at,updated_at,payload)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant_id,owner_id,id) DO UPDATE SET title=excluded.title,is_main=excluded.is_main,pinned=excluded.pinned,updated_at=excluded.updated_at,payload=excluded.payload`,
		record.TenantID, record.OwnerID, record.ID, record.Title,
		mobileAgentSessionBoolInt(record.IsMain), mobileAgentSessionBoolInt(record.Pinned),
		mobileAgentSessionTime(record.CreatedAt), mobileAgentSessionTime(record.UpdatedAt), payload)
	return err
}

// mobileAgentSessionInsertTx never overwrites an existing session: the main
// session must keep its title and pin when a second request creates it.
func mobileAgentSessionInsertTx(tx *sql.Tx, record mobileAgentSessionRecord) error {
	payload, err := mobileJSONPayload(record)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO mobile_agent_sessions(tenant_id,owner_id,id,title,is_main,pinned,created_at,updated_at,payload)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant_id,owner_id,id) DO NOTHING`,
		record.TenantID, record.OwnerID, record.ID, record.Title,
		mobileAgentSessionBoolInt(record.IsMain), mobileAgentSessionBoolInt(record.Pinned),
		mobileAgentSessionTime(record.CreatedAt), mobileAgentSessionTime(record.UpdatedAt), payload)
	return err
}

func mobileAgentMessageWriteTx(tx *sql.Tx, record mobileAgentMessageRecord) error {
	payload, err := mobileJSONPayload(record)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO mobile_agent_messages(tenant_id,owner_id,id,session_id,role,created_at,payload)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(tenant_id,owner_id,id) DO UPDATE SET session_id=excluded.session_id,role=excluded.role,created_at=excluded.created_at,payload=excluded.payload`,
		record.TenantID, record.OwnerID, record.ID, record.SessionID, record.Role,
		mobileAgentSessionTime(record.CreatedAt), payload)
	return err
}

func mobileAgentSessionDecode(raw []byte) (mobileAgentSessionRecord, bool) {
	var record mobileAgentSessionRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return mobileAgentSessionRecord{}, false
	}
	return record, true
}

func mobileAgentMessageDecode(raw []byte) (mobileAgentMessageRecord, bool) {
	var record mobileAgentMessageRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return mobileAgentMessageRecord{}, false
	}
	return record, true
}

// mobileAgentSessionLoadAll returns every session of one owner. Rows of other
// owners or other tenants are never visible here.
func mobileAgentSessionLoadAll(tenantID, ownerID string) ([]mobileAgentSessionRecord, error) {
	db, err := mobileAgentSessionStore()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT payload FROM mobile_agent_sessions WHERE tenant_id=? AND owner_id=?`, tenantID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]mobileAgentSessionRecord, 0, 8)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if record, ok := mobileAgentSessionDecode(raw); ok {
			out = append(out, record)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func mobileAgentSessionLookupTx(tx *sql.Tx, tenantID, ownerID, sessionID string) (mobileAgentSessionRecord, bool, error) {
	var raw []byte
	err := tx.QueryRow(`SELECT payload FROM mobile_agent_sessions WHERE tenant_id=? AND owner_id=? AND id=?`, tenantID, ownerID, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return mobileAgentSessionRecord{}, false, nil
	}
	if err != nil {
		return mobileAgentSessionRecord{}, false, err
	}
	record, ok := mobileAgentSessionDecode(raw)
	return record, ok, nil
}

// mobileAgentSessionLookup finds one session of the given owner.
func mobileAgentSessionLookup(tenantID, ownerID, sessionID string) (mobileAgentSessionRecord, bool, error) {
	db, err := mobileAgentSessionStore()
	if err != nil {
		return mobileAgentSessionRecord{}, false, err
	}
	var raw []byte
	err = db.QueryRow(`SELECT payload FROM mobile_agent_sessions WHERE tenant_id=? AND owner_id=? AND id=?`, tenantID, ownerID, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return mobileAgentSessionRecord{}, false, nil
	}
	if err != nil {
		return mobileAgentSessionRecord{}, false, err
	}
	record, ok := mobileAgentSessionDecode(raw)
	return record, ok, nil
}

// mobileAgentSessionEnsureMain returns the owner's main session and creates it
// when it is missing, so a fresh account always has exactly one main session.
func mobileAgentSessionEnsureMain(tenantID, ownerID string) (mobileAgentSessionRecord, error) {
	records, err := mobileAgentSessionLoadAll(tenantID, ownerID)
	if err != nil {
		return mobileAgentSessionRecord{}, err
	}
	for _, record := range records {
		if record.ID == mobileAgentSessionMainID {
			return record, nil
		}
	}
	now := time.Now().UTC()
	created := mobileAgentSessionRecord{
		ID:        mobileAgentSessionMainID,
		TenantID:  tenantID,
		OwnerID:   ownerID,
		Title:     mobileAgentSessionDefaultTitle,
		IsMain:    true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	owners := []mobileStateOwner{{tenantID: tenantID, ownerID: ownerID}}
	mobileRunOwnedStateTransaction(owners, func(tx *sql.Tx) error {
		return mobileAgentSessionInsertTx(tx, created)
	})
	// Re-read: a concurrent request may have created or renamed it already.
	records, err = mobileAgentSessionLoadAll(tenantID, ownerID)
	if err != nil {
		return created, err
	}
	for _, record := range records {
		if record.ID == mobileAgentSessionMainID {
			return record, nil
		}
	}
	return created, nil
}

// mobileAgentSessionList returns the owner's sessions, pinned first and then
// by updated_at descending.
func mobileAgentSessionList(tenantID, ownerID string) ([]mobileAgentSessionRecord, error) {
	records, err := mobileAgentSessionLoadAll(tenantID, ownerID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Pinned != records[j].Pinned {
			return records[i].Pinned
		}
		if !records[i].UpdatedAt.Equal(records[j].UpdatedAt) {
			return records[i].UpdatedAt.After(records[j].UpdatedAt)
		}
		return records[i].ID < records[j].ID
	})
	return records, nil
}

func mobileAgentSessionCreate(tenantID, ownerID, title string) (mobileAgentSessionRecord, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = mobileAgentSessionDefaultTitle
	}
	now := time.Now().UTC()
	record := mobileAgentSessionRecord{
		ID:        mobileAgentSessionNewID("mobses"),
		TenantID:  tenantID,
		OwnerID:   ownerID,
		Title:     mobileAgentSessionTitle(title),
		CreatedAt: now,
		UpdatedAt: now,
	}
	owners := []mobileStateOwner{{tenantID: tenantID, ownerID: ownerID}}
	mobileRunOwnedStateTransaction(owners, func(tx *sql.Tx) error {
		return mobileAgentSessionWriteTx(tx, record)
	})
	return record, nil
}

// mobileAgentSessionUpdate renames a session and/or pins it. The main session
// may be renamed and pinned; it is never deleted.
func mobileAgentSessionUpdate(tenantID, ownerID, sessionID string, title *string, pinned *bool) (mobileAgentSessionRecord, error) {
	record, ok, err := mobileAgentSessionLookup(tenantID, ownerID, sessionID)
	if err != nil {
		return mobileAgentSessionRecord{}, err
	}
	if !ok {
		return mobileAgentSessionRecord{}, errMobileAgentSessionNotFound
	}
	if title != nil {
		next := mobileAgentSessionTitle(*title)
		if next == "" {
			return mobileAgentSessionRecord{}, errMobileAgentSessionTitleRequired
		}
		record.Title = next
	}
	if pinned != nil {
		record.Pinned = *pinned
	}
	record.UpdatedAt = time.Now().UTC()
	owners := []mobileStateOwner{{tenantID: tenantID, ownerID: ownerID}}
	mobileRunOwnedStateTransaction(owners, func(tx *sql.Tx) error {
		return mobileAgentSessionWriteTx(tx, record)
	})
	return record, nil
}

// mobileAgentSessionDelete removes a session and its messages.
func mobileAgentSessionDelete(tenantID, ownerID, sessionID string) error {
	owners := []mobileStateOwner{{tenantID: tenantID, ownerID: ownerID}}
	mobileRunOwnedStateTransaction(owners, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM mobile_agent_messages WHERE tenant_id=? AND owner_id=? AND session_id=?`, tenantID, ownerID, sessionID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM mobile_agent_sessions WHERE tenant_id=? AND owner_id=? AND id=?`, tenantID, ownerID, sessionID)
		return err
	})
	return nil
}

// mobileAgentSessionMessages returns one page of the transcript, oldest first
// inside the page. before is exclusive: only strictly older messages are
// returned. hasMore reports whether older messages remain.
func mobileAgentSessionMessages(tenantID, ownerID, sessionID string, limit int, before time.Time) ([]mobileAgentMessageRecord, bool, error) {
	db, err := mobileAgentSessionStore()
	if err != nil {
		return nil, false, err
	}
	query := `SELECT payload FROM mobile_agent_messages WHERE tenant_id=? AND owner_id=? AND session_id=?`
	args := []any{tenantID, ownerID, sessionID}
	if !before.IsZero() {
		query += ` AND created_at<?`
		args = append(args, mobileAgentSessionTime(before))
	}
	// One extra row tells us whether older messages exist.
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	records := make([]mobileAgentMessageRecord, 0, limit+1)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		if record, ok := mobileAgentMessageDecode(raw); ok {
			records = append(records, record)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	// The query answered newest first; the page itself is returned oldest first.
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return records, hasMore, nil
}

// mobileAgentSessionMessageCounts counts the stored messages per session.
func mobileAgentSessionMessageCounts(tenantID, ownerID string) (map[string]int, error) {
	db, err := mobileAgentSessionStore()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT session_id, count(*) FROM mobile_agent_messages WHERE tenant_id=? AND owner_id=? GROUP BY session_id`, tenantID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var sessionID string
		var count int
		if err := rows.Scan(&sessionID, &count); err != nil {
			return nil, err
		}
		out[sessionID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// mobileAgentSessionActiveTaskCount counts the in-memory assistant jobs of one
// session that are still running.
func mobileAgentSessionActiveTaskCount(tenantID, ownerID, sessionID string) int {
	mobileAgentJobs.Lock()
	defer mobileAgentJobs.Unlock()
	count := 0
	for _, job := range mobileAgentJobs.jobs {
		if job.OwnerID != ownerID || !mobileMeetingRecordingTenantMatches(tenantID, job.TenantID) {
			continue
		}
		if mobileAgentSessionNormalizeID(job.SessionID) != sessionID {
			continue
		}
		if mobileJobIsActive(job.Status) {
			count++
		}
	}
	return count
}

// mobileAgentSessionTasks lists the in-memory assistant jobs of one session,
// newest first.
func mobileAgentSessionTasks(tenantID, ownerID, sessionID string) []map[string]any {
	mobileAgentJobs.Lock()
	jobs := make([]mobileAgentJobRecord, 0, 4)
	for _, job := range mobileAgentJobs.jobs {
		if job.OwnerID != ownerID || !mobileMeetingRecordingTenantMatches(tenantID, job.TenantID) {
			continue
		}
		if mobileAgentSessionNormalizeID(job.SessionID) != sessionID {
			continue
		}
		jobs = append(jobs, job)
	}
	mobileAgentJobs.Unlock()
	sort.SliceStable(jobs, func(i, j int) bool {
		if !jobs[i].CreatedAt.Equal(jobs[j].CreatedAt) {
			return jobs[i].CreatedAt.After(jobs[j].CreatedAt)
		}
		return jobs[i].JobID > jobs[j].JobID
	})
	out := make([]map[string]any, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, map[string]any{
			"job_id":     job.JobID,
			"status":     job.Status,
			"query":      job.Query,
			"created_at": job.CreatedAt.UTC().Format(time.RFC3339),
			"updated_at": job.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// mobileRecordSessionTurn appends one finished turn to a session. An empty
// session id belongs to the main session. The session is created on demand so
// a turn never lands nowhere, the first question names the session while its
// title is still the default one, and the write honours the owner purge
// tombstone.
func mobileRecordSessionTurn(tenantID, ownerID, sessionID, query, answer string, sources []map[string]string) {
	mobileRecordSessionTurnForBot(tenantID, ownerID, sessionID, query, answer, sources, "", "")
}

// mobileRecordSessionTurnForBot is mobileRecordSessionTurn for a turn that
// was answered by one of the person's own bots. The bot is named on both
// messages: the question says who was asked, the answer says who answered.
// The phone shows the name on the question, so a transcript read later still
// says which bot ran.
func mobileRecordSessionTurnForBot(tenantID, ownerID, sessionID, query, answer string, sources []map[string]string, botID, botName string) {
	tenantID = mobileMeetingRecordingTenantID(tenantID)
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return
	}
	query = strings.TrimSpace(query)
	answer = strings.TrimSpace(answer)
	if query == "" && answer == "" {
		return
	}
	if !mobileOwnerWriteAllowed(tenantID, ownerID) {
		return
	}
	sessionID = mobileAgentSessionNormalizeID(sessionID)
	now := time.Now().UTC()
	owners := []mobileStateOwner{{tenantID: tenantID, ownerID: ownerID}}
	mobileRunOwnedStateTransaction(owners, func(tx *sql.Tx) error {
		session, ok, err := mobileAgentSessionLookupTx(tx, tenantID, ownerID, sessionID)
		if err != nil {
			return err
		}
		if !ok {
			session = mobileAgentSessionRecord{
				ID:        sessionID,
				TenantID:  tenantID,
				OwnerID:   ownerID,
				Title:     mobileAgentSessionDefaultTitle,
				IsMain:    sessionID == mobileAgentSessionMainID,
				CreatedAt: now,
				UpdatedAt: now,
			}
		}
		if query != "" && session.Title == mobileAgentSessionDefaultTitle {
			session.Title = mobileAgentSessionTitle(query)
		}
		session.UpdatedAt = now
		if err := mobileAgentSessionWriteTx(tx, session); err != nil {
			return err
		}
		if query != "" {
			if err := mobileAgentMessageWriteTx(tx, mobileAgentMessageRecord{
				ID:        mobileAgentSessionNewID("mobmsg"),
				TenantID:  tenantID,
				OwnerID:   ownerID,
				SessionID: sessionID,
				Role:      mobileAgentSessionRoleUser,
				Text:      query,
				BotID:     strings.TrimSpace(botID),
				BotName:   strings.TrimSpace(botName),
				CreatedAt: now,
			}); err != nil {
				return err
			}
		}
		if answer != "" {
			if err := mobileAgentMessageWriteTx(tx, mobileAgentMessageRecord{
				ID:        mobileAgentSessionNewID("mobmsg"),
				TenantID:  tenantID,
				OwnerID:   ownerID,
				SessionID: sessionID,
				Role:      mobileAgentSessionRoleAssistant,
				Text:      answer,
				Sources:   sources,
				BotID:     strings.TrimSpace(botID),
				BotName:   strings.TrimSpace(botName),
				CreatedAt: now.Add(time.Millisecond),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func mobileAgentSessionPayload(record mobileAgentSessionRecord, messageCount, activeTasks int) map[string]any {
	return map[string]any{
		"id":            record.ID,
		"title":         record.Title,
		"is_main":       record.IsMain,
		"pinned":        record.Pinned,
		"message_count": messageCount,
		"active_tasks":  activeTasks,
		"created_at":    record.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at":    record.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func mobileAgentMessagePayload(record mobileAgentMessageRecord) map[string]any {
	sources := record.Sources
	if sources == nil {
		sources = []map[string]string{}
	}
	return map[string]any{
		"id":         record.ID,
		"session_id": record.SessionID,
		"role":       record.Role,
		"text":       record.Text,
		"sources":    sources,
		// The bot that answered the turn. Empty means the assistant's own
		// agent did.
		"bot_id":   record.BotID,
		"bot_name": record.BotName,
		// Nanosecond precision: the client pages backwards with
		// ?before=<created_at> and the store filters on the nanosecond
		// column, so a whole-second timestamp would skip the messages
		// that landed in the same second.
		"created_at": record.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// MobileAgentSessionsHandler lists and creates assistant sessions.
//
//	GET  /api/mobile/agent/sessions — list (creates the main session on demand)
//	POST /api/mobile/agent/sessions — create a named session
func MobileAgentSessionsHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}
		tenantID := mobileMeetingRecordingTenantID(principal.TenantID)
		switch r.Method {
		case http.MethodGet:
			mobileAgentSessionsList(w, tenantID, ownerID)
		case http.MethodPost:
			mobileAgentSessionCreateHandler(w, r, tenantID, ownerID)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET or POST /api/mobile/agent/sessions")
		}
	}
}

func mobileAgentSessionsList(w http.ResponseWriter, tenantID, ownerID string) {
	if !mobileOwnerWriteAllowed(tenantID, ownerID) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	if _, err := mobileAgentSessionEnsureMain(tenantID, ownerID); err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	records, err := mobileAgentSessionList(tenantID, ownerID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	counts, err := mobileAgentSessionMessageCounts(tenantID, ownerID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	out := make([]map[string]any, 0, len(records))
	for _, record := range records {
		out = append(out, mobileAgentSessionPayload(record, counts[record.ID], mobileAgentSessionActiveTaskCount(tenantID, ownerID, record.ID)))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": out,
		"count":    len(out),
		// The Hub does not track a per-client active session; the client
		// keeps its own selection and the main session is the default.
		"active_session_id": mobileAgentSessionMainID,
	})
}

func mobileAgentSessionCreateHandler(w http.ResponseWriter, r *http.Request, tenantID, ownerID string) {
	if !mobileOwnerWriteAllowed(tenantID, ownerID) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	var req mobileAgentSessionCreateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON")
		return
	}
	record, err := mobileAgentSessionCreate(tenantID, ownerID, req.Title)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"session": mobileAgentSessionPayload(record, 0, 0),
	})
}

// MobileAgentSessionHandler renames, pins and deletes one session.
//
//	PATCH  /api/mobile/agent/sessions/{sessionId}
//	DELETE /api/mobile/agent/sessions/{sessionId}
func MobileAgentSessionHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("sessionId"))
		if sessionID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "session id is required")
			return
		}
		tenantID := mobileMeetingRecordingTenantID(principal.TenantID)
		switch r.Method {
		case http.MethodPatch:
			mobileAgentSessionPatch(w, r, tenantID, ownerID, sessionID)
		case http.MethodDelete:
			mobileAgentSessionDeleteHandler(w, tenantID, ownerID, sessionID)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use PATCH or DELETE /api/mobile/agent/sessions/{sessionId}")
		}
	}
}

func mobileAgentSessionPatch(w http.ResponseWriter, r *http.Request, tenantID, ownerID, sessionID string) {
	if !mobileOwnerWriteAllowed(tenantID, ownerID) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	var req mobileAgentSessionUpdateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON")
		return
	}
	if req.Title == nil && req.Pinned == nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "title or pinned is required")
		return
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "title must not be empty")
		return
	}
	record, err := mobileAgentSessionUpdate(tenantID, ownerID, sessionID, req.Title, req.Pinned)
	if errors.Is(err, errMobileAgentSessionNotFound) {
		writeError(w, http.StatusNotFound, mobileAgentSessionNotFoundCode, "assistant session not found")
		return
	}
	if errors.Is(err, errMobileAgentSessionTitleRequired) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "title must not be empty")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	counts, err := mobileAgentSessionMessageCounts(tenantID, ownerID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session": mobileAgentSessionPayload(record, counts[record.ID], mobileAgentSessionActiveTaskCount(tenantID, ownerID, record.ID)),
	})
}

func mobileAgentSessionDeleteHandler(w http.ResponseWriter, tenantID, ownerID, sessionID string) {
	if sessionID == mobileAgentSessionMainID {
		writeError(w, http.StatusBadRequest, "MAIN_SESSION_PROTECTED", "the main session cannot be deleted")
		return
	}
	if !mobileOwnerWriteAllowed(tenantID, ownerID) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	_, ok, err := mobileAgentSessionLookup(tenantID, ownerID, sessionID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, mobileAgentSessionNotFoundCode, "assistant session not found")
		return
	}
	if err := mobileAgentSessionDelete(tenantID, ownerID, sessionID); err != nil {
		writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// MobileAgentSessionMessagesHandler returns one page of the transcript.
//
//	GET /api/mobile/agent/sessions/{sessionId}/messages?limit=50&before=<RFC3339>
func MobileAgentSessionMessagesHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET /api/mobile/agent/sessions/{sessionId}/messages")
			return
		}
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("sessionId"))
		if sessionID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "session id is required")
			return
		}
		limit, err := mobileAgentSessionPageLimit(r.URL.Query().Get("limit"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "limit must be a positive number")
			return
		}
		var before time.Time
		if raw := strings.TrimSpace(r.URL.Query().Get("before")); raw != "" {
			parsed, parseErr := time.Parse(time.RFC3339, raw)
			if parseErr != nil {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "before must be an RFC3339 timestamp")
				return
			}
			before = parsed.UTC()
		}
		tenantID := mobileMeetingRecordingTenantID(principal.TenantID)
		if _, err := mobileAgentSessionResolve(tenantID, ownerID, sessionID); err != nil {
			if errors.Is(err, errMobileAgentSessionNotFound) {
				writeError(w, http.StatusNotFound, mobileAgentSessionNotFoundCode, "assistant session not found")
				return
			}
			writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
			return
		}
		messages, hasMore, err := mobileAgentSessionMessages(tenantID, ownerID, sessionID, limit, before)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
			return
		}
		out := make([]map[string]any, 0, len(messages))
		for _, message := range messages {
			out = append(out, mobileAgentMessagePayload(message))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"messages": out,
			"count":    len(out),
			"has_more": hasMore,
		})
	}
}

// MobileAgentSessionTasksHandler lists the running assistant jobs of a session.
//
//	GET /api/mobile/agent/sessions/{sessionId}/tasks
func MobileAgentSessionTasksHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET /api/mobile/agent/sessions/{sessionId}/tasks")
			return
		}
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("sessionId"))
		if sessionID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "session id is required")
			return
		}
		tenantID := mobileMeetingRecordingTenantID(principal.TenantID)
		if _, err := mobileAgentSessionResolve(tenantID, ownerID, sessionID); err != nil {
			if errors.Is(err, errMobileAgentSessionNotFound) {
				writeError(w, http.StatusNotFound, mobileAgentSessionNotFoundCode, "assistant session not found")
				return
			}
			writeError(w, http.StatusServiceUnavailable, mobileAgentSessionStoreUnavailable, "assistant session store is unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"tasks": mobileAgentSessionTasks(tenantID, ownerID, sessionID),
		})
	}
}

// mobileAgentSessionResolve returns one session of the owner. The main
// session is created on demand; every other unknown session is a 404.
func mobileAgentSessionResolve(tenantID, ownerID, sessionID string) (mobileAgentSessionRecord, error) {
	record, ok, err := mobileAgentSessionLookup(tenantID, ownerID, sessionID)
	if err != nil {
		return mobileAgentSessionRecord{}, err
	}
	if ok {
		return record, nil
	}
	if sessionID == mobileAgentSessionMainID {
		return mobileAgentSessionEnsureMain(tenantID, ownerID)
	}
	return mobileAgentSessionRecord{}, errMobileAgentSessionNotFound
}

// mobileAgentSessionPageLimit clamps the requested page size.
func mobileAgentSessionPageLimit(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return mobileAgentSessionMessageLimit, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	if value <= 0 {
		return mobileAgentSessionMessageLimit, nil
	}
	if value > mobileAgentSessionMessageLimitMax {
		return mobileAgentSessionMessageLimitMax, nil
	}
	return value, nil
}
