package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// The cloud knowledge mirror is the copy of the person's own notes that the
// Hub keeps for the bots. A bot that runs where the person's computer cannot
// be reached (the computer is asleep, the network is down, the app is closed)
// still has to answer "what did I write about that machine", and it can only
// answer it from a copy.
//
// The mirror is written by the person's own MaClaw app whenever a note is
// written or changes, and it is read by the desktop the bot runs on. It is
// NOT the encrypted sync package (that one is a backup the person moves by
// hand) and it is NOT a share (that one is for other people). It is the
// person's own library, mirrored so the bot can read it.
//
// The mirror is per owner: only the owner's own viewer token may publish or
// read it, and the notes keep the computer they were written on
// (machine_id), because a note that mentions an intranet address only means
// something on the computer it was written on.

const (
	// knowledgeCloudMaxBodyBytes caps one publish request. A delta of
	// changed notes is small; a whole library in one request is not.
	knowledgeCloudMaxBodyBytes int64 = 64 << 20
	// knowledgeCloudDigestHeader carries the mirror digest so a desktop
	// that already has this version does not download it again.
	knowledgeCloudDigestHeader = "X-Maclaw-Knowledge-Digest"
	// knowledgeCloudCountHeader carries the number of notes in the mirror.
	knowledgeCloudCountHeader = "X-Maclaw-Knowledge-Source-Count"
)

// knowledgeCloudMu serializes the read-modify-write of one owner's mirror.
// Two computers of the same person may publish at the same time.
var knowledgeCloudMu sync.Mutex

type knowledgeCloudManifest struct {
	Format      string `json:"format"`
	Version     int    `json:"version"`
	PackageID   string `json:"package_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	TenantID    string `json:"tenant_id,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	SourceCount int    `json:"source_count,omitempty"`
	Editable    bool   `json:"editable,omitempty"`
	Notes       string `json:"notes,omitempty"`
}

// knowledgeCloudSource is one note in the mirror. The field names are the
// `maclaw.knowledge.package` field names, so the desktop reads the mirror
// with the same package reader it uses for a share.
type knowledgeCloudSource struct {
	ID               string   `json:"id,omitempty"`
	Kind             string   `json:"kind,omitempty"`
	URI              string   `json:"uri,omitempty"`
	CanonicalURI     string   `json:"canonical_uri,omitempty"`
	Title            string   `json:"title,omitempty"`
	Author           string   `json:"author,omitempty"`
	SiteName         string   `json:"site_name,omitempty"`
	TopicHint        string   `json:"topic_hint,omitempty"`
	Labels           []string `json:"labels,omitempty"`
	Status           string   `json:"status,omitempty"`
	RelativePath     string   `json:"relative_path,omitempty"`
	BatchID          string   `json:"batch_id,omitempty"`
	ContentHash      string   `json:"content_hash,omitempty"`
	NodeCount        int      `json:"node_count,omitempty"`
	CardCount        int      `json:"card_count,omitempty"`
	FactCount        int      `json:"fact_count,omitempty"`
	CreatedAt        string   `json:"created_at,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
	MachineID        string   `json:"machine_id,omitempty"`
	Content          string   `json:"content,omitempty"`
	ContentBytes     int      `json:"content_bytes,omitempty"`
	ContentTruncated bool     `json:"content_truncated,omitempty"`
}

type knowledgeCloudPackage struct {
	Manifest knowledgeCloudManifest `json:"manifest"`
	Sources  []knowledgeCloudSource  `json:"sources"`
}

// knowledgeCloudEnvelope is the wire shape of both directions. A publish
// carries the notes that changed and the notes that went away; a read
// carries the whole mirror.
type knowledgeCloudEnvelope struct {
	MachineID        string                `json:"machine_id,omitempty"`
	PublishedAt      string                `json:"published_at,omitempty"`
	RemovedSourceIDs []string              `json:"removed_source_ids,omitempty"`
	Package          knowledgeCloudPackage `json:"package"`
}

// knowledgeCloudMirror is what the Hub keeps on disk for one owner.
type knowledgeCloudMirror struct {
	MachineID   string                 `json:"machine_id,omitempty"`
	PublishedAt string                 `json:"published_at,omitempty"`
	UpdatedAt   string                 `json:"updated_at,omitempty"`
	Digest      string                 `json:"digest,omitempty"`
	Manifest    knowledgeCloudManifest `json:"manifest"`
	Sources     []knowledgeCloudSource  `json:"sources"`
}

// PublishKnowledgeCloudPackageHandler stores the notes that changed on the
// person's own computer.
//
//	PUT /api/knowledge/cloud/package
func PublishKnowledgeCloudPackageHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireKnowledgeShareViewer(w, r, identity)
		if !ok {
			return
		}
		if strings.TrimSpace(baseDir) == "" {
			writeError(w, http.StatusServiceUnavailable, "KNOWLEDGE_CLOUD_UNAVAILABLE", "knowledge cloud mirror is not configured")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, knowledgeCloudMaxBodyBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BODY", "could not read the request body")
			return
		}
		if int64(len(raw)) > knowledgeCloudMaxBodyBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "KNOWLEDGE_CLOUD_TOO_LARGE", "the published notes are too large")
			return
		}
		var env knowledgeCloudEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		if strings.TrimSpace(env.Package.Manifest.Format) != "" &&
			strings.TrimSpace(env.Package.Manifest.Format) != "maclaw.knowledge.package" {
			writeError(w, http.StatusBadRequest, "UNSUPPORTED_PACKAGE_FORMAT", "unsupported knowledge package format")
			return
		}
		mirror, err := mergeKnowledgeCloudMirror(baseDir, principal, env)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "KNOWLEDGE_CLOUD_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"digest":      mirror.Digest,
			"source_count": len(mirror.Sources),
			"updated_at":  mirror.UpdatedAt,
			"machine_id":  mirror.MachineID,
		})
	}
}

// GetKnowledgeCloudPackageHandler serves the owner's mirror to the desktop
// the bot runs on.
//
//	GET /api/knowledge/cloud/package
func GetKnowledgeCloudPackageHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireKnowledgeShareViewer(w, r, identity)
		if !ok {
			return
		}
		if strings.TrimSpace(baseDir) == "" {
			writeError(w, http.StatusServiceUnavailable, "KNOWLEDGE_CLOUD_UNAVAILABLE", "knowledge cloud mirror is not configured")
			return
		}
		mirror, err := loadKnowledgeCloudMirror(baseDir, principal)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "KNOWLEDGE_CLOUD_READ_FAILED", err.Error())
			return
		}
		if mirror == nil || len(mirror.Sources) == 0 {
			writeError(w, http.StatusNotFound, "KNOWLEDGE_CLOUD_NOT_FOUND", "no knowledge cloud mirror for this account")
			return
		}
		digest := mirror.Digest
		// A desktop that already has this mirror does not download it again.
		if match := strings.TrimSpace(r.Header.Get("If-None-Match")); match != "" && match == digest {
			w.Header().Set(knowledgeCloudDigestHeader, digest)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		env := knowledgeCloudEnvelope{
			MachineID:   mirror.MachineID,
			PublishedAt: mirror.PublishedAt,
			Package: knowledgeCloudPackage{
				Manifest: mirror.Manifest,
				Sources:  mirror.Sources,
			},
		}
		body, err := json.Marshal(env)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "KNOWLEDGE_CLOUD_READ_FAILED", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set(knowledgeCloudDigestHeader, digest)
		w.Header().Set(knowledgeCloudCountHeader, fmt.Sprintf("%d", len(mirror.Sources)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}
}

// DeleteKnowledgeCloudPackageHandler removes the owner's mirror.
//
//	DELETE /api/knowledge/cloud/package
func DeleteKnowledgeCloudPackageHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireKnowledgeShareViewer(w, r, identity)
		if !ok {
			return
		}
		if strings.TrimSpace(baseDir) == "" {
			writeError(w, http.StatusServiceUnavailable, "KNOWLEDGE_CLOUD_UNAVAILABLE", "knowledge cloud mirror is not configured")
			return
		}
		if err := deleteKnowledgeCloudMirror(baseDir, principal); err != nil {
			writeError(w, http.StatusInternalServerError, "KNOWLEDGE_CLOUD_DELETE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "deleted"})
	}
}

// mergeKnowledgeCloudMirror folds a publish into the owner's mirror. The
// publish carries the notes that changed; the mirror keeps every note the
// person has, so a desktop that was offline for a while still gets the whole
// library in one read.
func mergeKnowledgeCloudMirror(baseDir string, principal *auth.ViewerPrincipal, env knowledgeCloudEnvelope) (*knowledgeCloudMirror, error) {
	knowledgeCloudMu.Lock()
	defer knowledgeCloudMu.Unlock()

	mirror, err := loadKnowledgeCloudMirror(baseDir, principal)
	if err != nil {
		return nil, err
	}
	if mirror == nil {
		mirror = &knowledgeCloudMirror{Sources: []knowledgeCloudSource{}}
	}

	order := make([]string, 0, len(mirror.Sources))
	byID := make(map[string]knowledgeCloudSource, len(mirror.Sources))
	for _, source := range mirror.Sources {
		id := strings.TrimSpace(source.ID)
		if id == "" {
			continue
		}
		if _, seen := byID[id]; seen {
			continue
		}
		byID[id] = source
		order = append(order, id)
	}

	for _, source := range env.Package.Sources {
		id := strings.TrimSpace(source.ID)
		if id == "" {
			// A note without an id cannot be tracked across publishes, and a
			// mirror that cannot tell two notes apart is worse than one
			// note that is missing.
			continue
		}
		if _, known := byID[id]; !known {
			order = append(order, id)
		}
		byID[id] = source
	}

	for _, id := range env.RemovedSourceIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		delete(byID, id)
	}

	sources := make([]knowledgeCloudSource, 0, len(order))
	for _, id := range order {
		source, ok := byID[id]
		if !ok {
			continue
		}
		sources = append(sources, source)
	}

	machineID := strings.TrimSpace(env.MachineID)
	if machineID == "" {
		machineID = mirror.MachineID
	}
	publishedAt := strings.TrimSpace(env.PublishedAt)
	if publishedAt == "" {
		publishedAt = mirror.PublishedAt
	}
	manifest := env.Package.Manifest
	if strings.TrimSpace(manifest.Format) == "" {
		manifest.Format = "maclaw.knowledge.package"
	}
	if manifest.Version <= 0 {
		manifest.Version = 1
	}
	manifest.SourceCount = len(sources)
	if strings.TrimSpace(manifest.OwnerID) == "" && principal != nil {
		manifest.OwnerID = principal.UserID
	}
	if strings.TrimSpace(manifest.TenantID) == "" && principal != nil {
		manifest.TenantID = principal.TenantID
	}
	if strings.TrimSpace(manifest.CreatedAt) == "" {
		manifest.CreatedAt = mirror.Manifest.CreatedAt
	}

	mirror.MachineID = machineID
	mirror.PublishedAt = publishedAt
	mirror.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	mirror.Manifest = manifest
	mirror.Sources = sources
	mirror.Digest = knowledgeCloudDigest(sources)

	if err := saveKnowledgeCloudMirror(baseDir, principal, mirror); err != nil {
		return nil, err
	}
	return mirror, nil
}

// knowledgeCloudDigest identifies the content of a mirror. A desktop sends
// the digest it already has and the Hub answers "not modified" when nothing
// changed.
func knowledgeCloudDigest(sources []knowledgeCloudSource) string {
	h := sha256.New()
	for _, source := range sources {
		_, _ = h.Write([]byte(strings.TrimSpace(source.ID)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(source.MachineID)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(source.ContentHash)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(source.UpdatedAt)))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(source.Content))
		_, _ = h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func knowledgeCloudMirrorDir(baseDir string, principal *auth.ViewerPrincipal) string {
	return knowledgeSyncUserDir(baseDir, principal)
}

func knowledgeCloudMirrorPath(baseDir string, principal *auth.ViewerPrincipal) string {
	return filepath.Join(knowledgeCloudMirrorDir(baseDir, principal), "cloud-package.json")
}

func loadKnowledgeCloudMirror(baseDir string, principal *auth.ViewerPrincipal) (*knowledgeCloudMirror, error) {
	if principal == nil || strings.TrimSpace(baseDir) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(knowledgeCloudMirrorPath(baseDir, principal))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var mirror knowledgeCloudMirror
	if err := json.Unmarshal(data, &mirror); err != nil {
		return nil, fmt.Errorf("knowledge cloud mirror is unreadable: %w", err)
	}
	if mirror.Sources == nil {
		mirror.Sources = []knowledgeCloudSource{}
	}
	return &mirror, nil
}

func saveKnowledgeCloudMirror(baseDir string, principal *auth.ViewerPrincipal, mirror *knowledgeCloudMirror) error {
	if mirror == nil {
		return errors.New("knowledge cloud mirror is empty")
	}
	dir := knowledgeCloudMirrorDir(baseDir, principal)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(mirror, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(knowledgeCloudMirrorPath(baseDir, principal), data, 0o600)
}

func deleteKnowledgeCloudMirror(baseDir string, principal *auth.ViewerPrincipal) error {
	if principal == nil || strings.TrimSpace(baseDir) == "" {
		return nil
	}
	if err := os.Remove(knowledgeCloudMirrorPath(baseDir, principal)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}