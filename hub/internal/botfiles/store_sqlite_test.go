package botfiles

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteMigratesLegacyMetaJSON(t *testing.T) {
	dir := t.TempDir()
	id := "bf_0123456789abcdef0123456"
	itemDir := filepath.Join(dir, id)
	if err := os.MkdirAll(itemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := []byte("legacy-bytes")
	if err := os.WriteFile(filepath.Join(itemDir, "data"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	legacy := Meta{
		ID:         id,
		Tenant:     "t1",
		Owner:      "u1",
		BotID:      "bot1",
		Name:       "report.pdf",
		MIME:       "application/pdf",
		Size:       int64(len(payload)),
		Received:   int64(len(payload)),
		Complete:   true,
		Created:    now,
		Updated:    now,
		Expires:    now.Add(24 * time.Hour),
		UploadHash: hashToken("tok"),
	}
	raw, _ := json.Marshal(legacy)
	metaPath := filepath.Join(itemDir, "meta.json")
	if err := os.WriteFile(metaPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}
	t.Cleanup(func() { _ = s.Close() })

	got, err := s.Get("t1", "u1", id)
	if err != nil {
		t.Fatalf("Get migrated file: %v", err)
	}
	if got.Name != "report.pdf" || got.FileKind != FileKindRelay {
		t.Fatalf("unexpected migrated meta: %+v", got)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("legacy meta.json should be renamed after migration")
	}
	if _, err := os.Stat(metaPath + ".migrated"); err != nil {
		t.Fatalf("expected meta.json.migrated: %v", err)
	}
	f, err := s.Open(got)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	buf := make([]byte, len(payload))
	if _, err := f.Read(buf); err != nil || !bytes.Equal(buf, payload) {
		t.Fatalf("data mismatch: %q err=%v", string(buf), err)
	}
}

func TestZeroExpiresArtifactNeverExpires(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	s := &Store{Dir: dir, Now: func() time.Time { return now }}
	t.Cleanup(func() { _ = s.Close() })

	m, _, err := s.Create("t1", "u1", "bot1", "Bot 1", "artifact.txt", "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	m.FileKind = FileKindArtifact
	m.Expires = time.Time{}
	s.mu.Lock()
	if err := s.writeMetaLocked(m); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()

	// Advance 10 years: artifact must still be found and never swept.
	now = now.Add(10 * 365 * 24 * time.Hour)
	if got := s.Sweep(); got != 0 {
		t.Fatalf("artifact was swept: %d", got)
	}
	got, err := s.Get("t1", "u1", m.ID)
	if err != nil {
		t.Fatalf("artifact Get after 10y: %v", err)
	}
	urlPath, exp := s.SignedPath(got)
	if urlPath == "" || !exp.After(now) {
		t.Fatalf("unexpected signed path/exp: %q %v", urlPath, exp)
	}
}

func TestCreateWithSourcePersistsProvenance(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	t.Cleanup(func() { _ = s.Close() })

	m, _, err := s.CreateWithSource("t1", "u1", "bot1", "Bot 1", "out.zip", "application/zip", 0, FileSource{
		RunID:         "run_abc123",
		WorkspacePath: "/home/desktop/work/bot1/abc123/out.zip",
		FileKind:      FileKindArtifact,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("t1", "u1", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RunID != "run_abc123" || got.WorkspacePath != "/home/desktop/work/bot1/abc123/out.zip" || got.FileKind != FileKindArtifact {
		t.Fatalf("unexpected provenance: %+v", got)
	}
	if !got.Expires.IsZero() {
		t.Fatalf("artifact should have zero Expires, got %v", got.Expires)
	}
}
