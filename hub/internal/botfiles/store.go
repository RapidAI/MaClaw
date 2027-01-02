// Package botfiles is Hub's store for files bots deliver that are too large
// to inline in a chat message. MaClawSrv (or the bot's cloud desktop, with a
// one-file upload token) streams the bytes in; the person's MaClaw app
// downloads them over HTTP with Range through a short-lived signed URL that
// also needs that person's own credential. Nothing here is public.
//
// Metadata is stored in a strongly typed SQLite table (botfiles.db) in Dir.
// Legacy per-file meta.json files are imported once on first open and renamed
// to meta.json.migrated.
package botfiles

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Defaults; each has an environment override (see FromEnv).
const (
	DefaultMaxFileBytes  int64 = 2 << 30  // MACLAW_HUB_BOT_FILE_MAX_MB
	DefaultMaxTotalBytes int64 = 20 << 30 // MACLAW_HUB_BOT_FILES_TOTAL_GB
	DefaultRetention           = 72 * time.Hour
	DefaultURLTTL              = time.Hour
	// An upload nobody finished is dropped after this long without bytes.
	StaleUploadAfter = 6 * time.Hour

	FileKindRelay    = "relay"
	FileKindArtifact = "artifact"
)

var (
	ErrNotFound = errors.New("file not found")
	ErrExpired  = errors.New("file expired")
	ErrTooLarge = errors.New("file too large")
	ErrFull     = errors.New("file store is full")
	ErrOffset   = errors.New("upload offset does not match")
	ErrDenied   = errors.New("not allowed")
	ErrInvalid  = errors.New("invalid file")
)

// Meta is one stored file.
type Meta struct {
	ID            string    `json:"id"`
	Tenant        string    `json:"tenant"`
	Owner         string    `json:"owner"`
	BotID         string    `json:"bot_id,omitempty"`
	BotName       string    `json:"bot_name,omitempty"`
	RunID         string    `json:"run_id,omitempty"`
	WorkspacePath string    `json:"workspace_path,omitempty"`
	FileKind      string    `json:"file_kind,omitempty"`
	Name          string    `json:"name"`
	MIME          string    `json:"mime,omitempty"`
	Size          int64     `json:"size"`
	Received      int64     `json:"received"`
	SHA256        string    `json:"sha256,omitempty"`
	Complete      bool      `json:"complete"`
	Created       time.Time `json:"created"`
	Updated       time.Time `json:"updated"`
	Expires       time.Time `json:"expires"` // zero means never expires (artifact)
	UploadHash    string    `json:"upload_hash"`
	Downloads     int       `json:"downloads,omitempty"`
}

// Store keeps binary payloads under Dir/<id>/data and metadata in Dir/botfiles.db.
type Store struct {
	Dir           string
	MaxFileBytes  int64
	MaxTotalBytes int64
	Retention     time.Duration
	URLTTL        time.Duration
	Now           func() time.Time

	mu      sync.Mutex
	db      *sql.DB
	dbDir   string
	key     []byte
	writing map[string]bool
}

const botFilesSchema = `
CREATE TABLE IF NOT EXISTS bot_files (
	id              TEXT PRIMARY KEY,
	tenant_id       TEXT NOT NULL,
	owner_user_id   TEXT NOT NULL,
	bot_id          TEXT NOT NULL DEFAULT '',
	bot_name        TEXT NOT NULL DEFAULT '',
	run_id          TEXT NOT NULL DEFAULT '',
	workspace_path  TEXT NOT NULL DEFAULT '',
	file_kind       TEXT NOT NULL DEFAULT 'relay',
	file_name       TEXT NOT NULL,
	mime_type       TEXT NOT NULL DEFAULT '',
	size_bytes      INTEGER NOT NULL,
	received_bytes  INTEGER NOT NULL DEFAULT 0,
	sha256          TEXT NOT NULL DEFAULT '',
	complete        INTEGER NOT NULL DEFAULT 0,
	upload_hash     TEXT NOT NULL,
	downloads       INTEGER NOT NULL DEFAULT 0,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	expires_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_files_owner
	ON bot_files(tenant_id, owner_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_files_bot
	ON bot_files(tenant_id, bot_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bot_files_expires
	ON bot_files(expires_at) WHERE expires_at > 0;
CREATE INDEX IF NOT EXISTS idx_bot_files_evict
	ON bot_files(complete, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_bot_files_stale
	ON bot_files(complete, updated_at ASC) WHERE complete = 0;
`

// FromEnv builds the store from the environment. dir is used when
// MACLAW_HUB_BOT_FILES_DIR is empty.
func FromEnv(dir string) *Store {
	s := &Store{Dir: dir}
	if v := strings.TrimSpace(os.Getenv("MACLAW_HUB_BOT_FILES_DIR")); v != "" {
		s.Dir = v
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("MACLAW_HUB_BOT_FILE_MAX_MB")), 10, 64); err == nil && n > 0 {
		s.MaxFileBytes = n << 20
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("MACLAW_HUB_BOT_FILES_TOTAL_GB")), 10, 64); err == nil && n > 0 {
		s.MaxTotalBytes = n << 30
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MACLAW_HUB_BOT_FILES_KEEP_HOURS"))); err == nil && n > 0 {
		s.Retention = time.Duration(n) * time.Hour
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MACLAW_HUB_BOT_FILE_URL_MINUTES"))); err == nil && n > 0 {
		s.URLTTL = time.Duration(n) * time.Minute
	}
	return s
}

// Close releases the underlying SQLite connection. Safe to call multiple times
// or on a nil Store.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	s.dbDir = ""
	return err
}

func (s *Store) ensureDBLocked() (*sql.DB, error) {
	if s.db != nil && s.dbDir == s.Dir {
		return s.db, nil
	}
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
		s.dbDir = ""
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	dsn := filepath.Join(s.Dir, "botfiles.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(botFilesSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.db = db
	s.dbDir = s.Dir
	s.migrateLegacyJSONLocked(db)
	return db, nil
}

// migrateLegacyJSONLocked performs a one-time idempotent import of legacy
// Dir/<id>/meta.json files into SQLite and renames each imported file to
// meta.json.migrated.
func (s *Store) migrateLegacyJSONLocked(db *sql.DB) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !validID(e.Name()) {
			continue
		}
		metaPath := filepath.Join(s.dirOf(e.Name()), "meta.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var m Meta
		if json.Unmarshal(raw, &m) != nil || !validID(m.ID) {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.dirOf(m.ID), "data")); err != nil {
			continue
		}
		if m.FileKind == "" {
			m.FileKind = FileKindRelay
		}
		if _, err := upsertMeta(db, m); err != nil {
			continue
		}
		_ = os.Rename(metaPath, metaPath+".migrated")
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func timeToUnixNano(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func unixNanoToTime(ns int64) time.Time {
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func upsertMeta(db *sql.DB, m Meta) (sql.Result, error) {
	kind := m.FileKind
	if kind == "" {
		kind = FileKindRelay
	}
	return db.Exec(`
		INSERT INTO bot_files (
			id, tenant_id, owner_user_id, bot_id, bot_name, run_id, workspace_path,
			file_kind, file_name, mime_type, size_bytes, received_bytes, sha256,
			complete, upload_hash, downloads, created_at, updated_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			file_kind      = excluded.file_kind,
			run_id         = excluded.run_id,
			workspace_path = excluded.workspace_path,
			received_bytes = excluded.received_bytes,
			sha256         = excluded.sha256,
			complete       = excluded.complete,
			downloads      = excluded.downloads,
			updated_at     = excluded.updated_at,
			expires_at     = excluded.expires_at
	`,
		m.ID, m.Tenant, m.Owner, m.BotID, m.BotName, m.RunID, m.WorkspacePath,
		kind, m.Name, m.MIME, m.Size, m.Received, m.SHA256,
		boolToInt(m.Complete), m.UploadHash, m.Downloads,
		timeToUnixNano(m.Created), timeToUnixNano(m.Updated), timeToUnixNano(m.Expires),
	)
}

const selectMetaCols = `
	id, tenant_id, owner_user_id, bot_id, bot_name, run_id, workspace_path,
	file_kind, file_name, mime_type, size_bytes, received_bytes, sha256,
	complete, upload_hash, downloads, created_at, updated_at, expires_at
`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMeta(r rowScanner) (Meta, error) {
	var m Meta
	var complete int
	var created, updated, expires int64
	if err := r.Scan(
		&m.ID, &m.Tenant, &m.Owner, &m.BotID, &m.BotName, &m.RunID, &m.WorkspacePath,
		&m.FileKind, &m.Name, &m.MIME, &m.Size, &m.Received, &m.SHA256,
		&complete, &m.UploadHash, &m.Downloads, &created, &updated, &expires,
	); err != nil {
		return Meta{}, err
	}
	m.Complete = complete != 0
	m.Created = unixNanoToTime(created)
	m.Updated = unixNanoToTime(updated)
	m.Expires = unixNanoToTime(expires)
	return m, nil
}

func (s *Store) readMetaLocked(id string) (Meta, error) {
	if !validID(id) {
		return Meta{}, ErrNotFound
	}
	db, err := s.ensureDBLocked()
	if err != nil {
		return Meta{}, err
	}
	m, err := scanMeta(db.QueryRow(`SELECT `+selectMetaCols+` FROM bot_files WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Meta{}, ErrNotFound
	}
	return m, err
}

func (s *Store) readMeta(id string) (Meta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readMetaLocked(id)
}

func (s *Store) writeMetaLocked(m Meta) error {
	db, err := s.ensureDBLocked()
	if err != nil {
		return err
	}
	_, err = upsertMeta(db, m)
	return err
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) maxFile() int64 {
	if s.MaxFileBytes > 0 {
		return s.MaxFileBytes
	}
	return DefaultMaxFileBytes
}

func (s *Store) maxTotal() int64 {
	if s.MaxTotalBytes > 0 {
		return s.MaxTotalBytes
	}
	return DefaultMaxTotalBytes
}

func (s *Store) retention() time.Duration {
	if s.Retention > 0 {
		return s.Retention
	}
	return DefaultRetention
}

// URLLifetime is how long a signed download URL stays valid.
func (s *Store) URLLifetime() time.Duration {
	if s.URLTTL > 0 {
		return s.URLTTL
	}
	return DefaultURLTTL
}

// MaxFile is the per-file cap in bytes.
func (s *Store) MaxFile() int64 { return s.maxFile() }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func validID(id string) bool {
	if len(id) != 26 || !strings.HasPrefix(id, "bf_") {
		return false
	}
	for _, c := range id[3:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *Store) dirOf(id string) string { return filepath.Join(s.Dir, id) }

func cleanName(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "." || name == "/" || name == ".." || name == "" {
		return ""
	}
	if r := []rune(name); len(r) > 180 {
		name = string(r[len(r)-180:])
	}
	return name
}

// FileSource carries optional workspace provenance and storage lifecycle kind.
type FileSource struct {
	RunID         string
	WorkspacePath string
	FileKind      string // 'relay' (default, expires) or 'artifact' (persistent)
}

// Create reserves room for one file and returns its meta and upload token.
func (s *Store) Create(tenant, owner, botID, botName, name, mime string, size int64) (Meta, string, error) {
	return s.CreateWithSource(tenant, owner, botID, botName, name, mime, size, FileSource{})
}

// CreateWithSource reserves room for one file with optional run/workspace
// provenance and lifecycle kind ('relay' or 'artifact').
func (s *Store) CreateWithSource(tenant, owner, botID, botName, name, mime string, size int64, src FileSource) (Meta, string, error) {
	name = cleanName(name)
	tenant, owner = strings.TrimSpace(tenant), strings.TrimSpace(owner)
	if name == "" || owner == "" || size < 0 {
		return Meta{}, "", ErrInvalid
	}
	if size > s.maxFile() {
		return Meta{}, "", fmt.Errorf("%w: %d bytes, the limit is %d bytes", ErrTooLarge, size, s.maxFile())
	}
	kind := strings.ToLower(strings.TrimSpace(src.FileKind))
	if kind != FileKindArtifact {
		kind = FileKindRelay
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.ensureDBLocked(); err != nil {
		return Meta{}, "", err
	}
	s.sweepLocked()
	if used := s.usedLocked(); used+size > s.maxTotal() {
		s.evictLocked(used + size - s.maxTotal())
		if s.usedLocked()+size > s.maxTotal() {
			return Meta{}, "", ErrFull
		}
	}
	now := s.now()
	tok := randomHex(32)
	expires := now.Add(s.retention())
	if kind == FileKindArtifact {
		expires = time.Time{}
	}
	m := Meta{
		ID:            "bf_" + randomHex(12)[:23],
		Tenant:        tenant,
		Owner:         owner,
		BotID:         strings.TrimSpace(botID),
		BotName:       strings.TrimSpace(botName),
		RunID:         strings.TrimSpace(src.RunID),
		WorkspacePath: strings.TrimSpace(src.WorkspacePath),
		FileKind:      kind,
		Name:          name,
		MIME:          strings.TrimSpace(mime),
		Size:          size,
		Created:       now,
		Updated:       now,
		Expires:       expires,
		UploadHash:    hashToken(tok),
	}
	if err := os.MkdirAll(s.dirOf(m.ID), 0o700); err != nil {
		return Meta{}, "", err
	}
	if err := os.WriteFile(filepath.Join(s.dirOf(m.ID), "data"), nil, 0o600); err != nil {
		return Meta{}, "", err
	}
	if size == 0 {
		sum := sha256.Sum256(nil)
		m.Complete, m.SHA256 = true, hex.EncodeToString(sum[:])
	}
	if err := s.writeMetaLocked(m); err != nil {
		_ = os.RemoveAll(s.dirOf(m.ID))
		return Meta{}, "", err
	}
	return m, tok, nil
}

// CheckUpload returns the meta when tok is this file's upload token.
func (s *Store) CheckUpload(id, tok string) (Meta, error) {
	m, err := s.readMeta(id)
	if err != nil {
		return Meta{}, err
	}
	got := hashToken(strings.TrimSpace(tok))
	if subtle.ConstantTimeCompare([]byte(got), []byte(m.UploadHash)) != 1 {
		return Meta{}, ErrDenied
	}
	return m, nil
}

// Append writes body at offset (which must equal what was received so far)
// and completes the file when every byte is in. It returns the new meta.
func (s *Store) Append(id, tok string, offset int64, body io.Reader) (Meta, error) {
	m, err := s.CheckUpload(id, tok)
	if err != nil {
		return Meta{}, err
	}
	if m.Complete {
		return m, nil
	}
	s.mu.Lock()
	if s.writing == nil {
		s.writing = map[string]bool{}
	}
	if s.writing[id] {
		s.mu.Unlock()
		return m, fmt.Errorf("%w: another upload of this file is running", ErrOffset)
	}
	s.writing[id] = true
	m, _ = s.readMetaLocked(id)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.writing, id)
		s.mu.Unlock()
	}()
	if offset != m.Received {
		return m, fmt.Errorf("%w: the server has %d bytes", ErrOffset, m.Received)
	}
	f, err := os.OpenFile(filepath.Join(s.dirOf(id), "data"), os.O_WRONLY, 0o600)
	if err != nil {
		return m, err
	}
	if err := f.Truncate(m.Received); err != nil {
		f.Close()
		return m, err
	}
	if _, err := f.Seek(m.Received, io.SeekStart); err != nil {
		f.Close()
		return m, err
	}
	// One byte more than allowed tells a too-long upload apart.
	n, cerr := io.Copy(f, io.LimitReader(body, m.Size-m.Received+1))
	if serr := f.Sync(); cerr == nil {
		cerr = serr
	}
	f.Close()
	if m.Received+n > m.Size {
		_ = os.Truncate(filepath.Join(s.dirOf(id), "data"), m.Received)
		return m, fmt.Errorf("%w: more bytes than the declared %d", ErrTooLarge, m.Size)
	}
	m.Received += n
	m.Updated = s.now()
	if m.Received == m.Size {
		sum, herr := fileSHA(filepath.Join(s.dirOf(id), "data"))
		if herr != nil {
			return m, herr
		}
		m.SHA256, m.Complete = sum, true
		if m.FileKind != FileKindArtifact && !m.Expires.IsZero() {
			m.Expires = s.now().Add(s.retention())
		}
	}
	s.mu.Lock()
	werr := s.writeMetaLocked(m)
	s.mu.Unlock()
	if werr != nil {
		return m, werr
	}
	return m, cerr
}

func fileSHA(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Lookup returns a file of this owner even when the upload is still in
// progress. Zero Expires means persistent artifact (never expires).
func (s *Store) Lookup(tenant, owner, id string) (Meta, error) {
	m, err := s.readMeta(id)
	if err != nil {
		return Meta{}, err
	}
	if m.Tenant != strings.TrimSpace(tenant) || m.Owner != strings.TrimSpace(owner) {
		return Meta{}, ErrNotFound
	}
	if !m.Expires.IsZero() && s.now().After(m.Expires) {
		return Meta{}, ErrExpired
	}
	return m, nil
}

// Get returns a finished file of this owner.
func (s *Store) Get(tenant, owner, id string) (Meta, error) {
	m, err := s.Lookup(tenant, owner, id)
	if err != nil {
		return Meta{}, err
	}
	if !m.Complete {
		return m, ErrNotFound
	}
	return m, nil
}

// Open opens a finished file's bytes. The caller closes it.
func (s *Store) Open(m Meta) (*os.File, error) {
	return os.Open(filepath.Join(s.dirOf(m.ID), "data"))
}

// NoteDownload counts one finished download.
func (s *Store) NoteDownload(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.ensureDBLocked()
	if err != nil {
		return
	}
	_, _ = db.Exec(`UPDATE bot_files SET downloads = downloads + 1 WHERE id = ?`, id)
}

func (s *Store) signKey() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		return s.key
	}
	p := filepath.Join(s.Dir, ".sign-key")
	if raw, err := os.ReadFile(p); err == nil && len(raw) >= 32 {
		s.key = raw
		return s.key
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	_ = os.MkdirAll(s.Dir, 0o700)
	_ = os.WriteFile(p, key, 0o600)
	s.key = key
	return key
}

func (s *Store) sig(m Meta, exp int64) string {
	mac := hmac.New(sha256.New, s.signKey())
	fmt.Fprintf(mac, "%s\n%s\n%s\n%d", m.ID, m.Tenant, m.Owner, exp)
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

// DownloadPrefix starts the person's signed download path (relative to Hub).
const DownloadPrefix = "/api/v1/bot-files/"

// SignedPath returns a download path valid until the returned time.
func (s *Store) SignedPath(m Meta) (string, time.Time) {
	exp := s.now().Add(s.URLLifetime())
	if !m.Expires.IsZero() && exp.After(m.Expires) {
		exp = m.Expires
	}
	e := exp.Unix()
	return fmt.Sprintf("%s%s?exp=%d&sig=%s", DownloadPrefix, m.ID, e, s.sig(m, e)), exp
}

// CheckSigned verifies a signed path's exp and sig for m.
func (s *Store) CheckSigned(m Meta, expText, sig string) error {
	exp, err := strconv.ParseInt(strings.TrimSpace(expText), 10, 64)
	if err != nil {
		return ErrDenied
	}
	want := s.sig(m, exp)
	if subtle.ConstantTimeCompare([]byte(want), []byte(strings.TrimSpace(sig))) != 1 {
		return ErrDenied
	}
	if s.now().Unix() > exp {
		return ErrExpired
	}
	return nil
}

func (s *Store) usedLocked() int64 {
	db, err := s.ensureDBLocked()
	if err != nil {
		return 0
	}
	var n int64
	_ = db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM bot_files`).Scan(&n)
	return n
}

// DeleteByBot removes finished and abandoned files for one bot. An upload
// that is still receiving bytes is left for Sweep once it goes stale.
func (s *Store) DeleteByBot(tenant, botID string) {
	if s == nil {
		return
	}
	tenant = strings.TrimSpace(tenant)
	botID = strings.TrimSpace(botID)
	if tenant == "" || botID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.ensureDBLocked()
	if err != nil {
		return
	}
	rows, err := db.Query(`SELECT id FROM bot_files WHERE tenant_id = ? AND bot_id = ?`, tenant, botID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if s.writing[id] {
			continue
		}
		if _, err := db.Exec(`DELETE FROM bot_files WHERE id = ?`, id); err == nil {
			_ = os.RemoveAll(s.dirOf(id))
		}
	}
}

// Sweep removes expired files and stale unfinished uploads.
func (s *Store) Sweep() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepLocked()
}

func (s *Store) sweepLocked() int {
	db, err := s.ensureDBLocked()
	if err != nil {
		return 0
	}
	now := s.now()
	nowNS := now.UnixNano()
	staleNS := now.Add(-StaleUploadAfter).UnixNano()
	rows, err := db.Query(`
		SELECT id FROM bot_files
		WHERE (expires_at > 0 AND expires_at < ?)
		   OR (complete = 0 AND updated_at < ?)
	`, nowNS, staleNS)
	if err != nil {
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	removed := 0
	for _, id := range ids {
		if s.writing[id] {
			continue
		}
		if _, err := db.Exec(`DELETE FROM bot_files WHERE id = ?`, id); err == nil {
			_ = os.RemoveAll(s.dirOf(id))
			removed++
		}
	}
	return removed
}

// evictLocked frees at least need bytes, finished files oldest first.
func (s *Store) evictLocked(need int64) {
	if need <= 0 {
		return
	}
	db, err := s.ensureDBLocked()
	if err != nil {
		return
	}
	rows, err := db.Query(`SELECT id, size_bytes FROM bot_files WHERE complete = 1 ORDER BY created_at ASC`)
	if err != nil {
		return
	}
	type item struct {
		id   string
		size int64
	}
	var items []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.size) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	for _, it := range items {
		if need <= 0 {
			return
		}
		if s.writing[it.id] {
			continue
		}
		if _, err := db.Exec(`DELETE FROM bot_files WHERE id = ?`, it.id); err == nil {
			_ = os.RemoveAll(s.dirOf(it.id))
			need -= it.size
		}
	}
}

// StartSweeper sweeps every interval until stop is closed.
func (s *Store) StartSweeper(interval time.Duration, stop <-chan struct{}) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.Sweep()
			}
		}
	}()
}
