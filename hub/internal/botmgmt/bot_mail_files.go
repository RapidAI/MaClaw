package botmgmt

// bot_mail_files.go: files a bot shares in a message mid-run. The sender
// (MaClawSrv notify_main with paths) uploads the bytes with the message, Hub
// keeps them content-addressed next to the mailbox, and the receiver (the
// GUI main bot, or anything reading the mailbox) fetches them as soon as the
// message arrives, not only when the sender's run ends.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	mailFileMax      = 8 << 20 // per file, decoded
	mailFilesPerNote = 3
	mailFileKeep     = 8 * 24 * time.Hour // a little longer than the 7-day mailbox
)

// BotMailFile is one stored file on a message. SHA names the bytes on Hub.
type BotMailFile struct {
	Name string `json:"name"`
	MIME string `json:"mime,omitempty"`
	Size int    `json:"size"`
	SHA  string `json:"sha256"`
	// Ref names a large file kept in Hub's bot file store instead of the
	// mail files; the person's app downloads it through a signed link.
	Ref string `json:"ref,omitempty"`
}

func cleanMailFiles(in []BotMailFile) []BotMailFile {
	out := []BotMailFile{}
	for _, f := range in {
		name := mailFileName(f.Name)
		if name == "" || len(f.SHA) != 64 || len(out) >= mailFilesPerNote {
			continue
		}
		out = append(out, BotMailFile{Name: name, MIME: strings.TrimSpace(f.MIME), Size: f.Size, SHA: strings.ToLower(f.SHA), Ref: strings.TrimSpace(f.Ref)})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mailFileName(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "." || name == "/" || name == ".." {
		return ""
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[len(r)-120:])
	}
	return name
}

func (s *Service) mailFileDir(tenantID string) string {
	base := ""
	if s != nil {
		base = strings.TrimSpace(s.MailFileDir)
	}
	if base == "" {
		base = filepath.Join(os.TempDir(), "maclaw-bot-mail")
	}
	sum := sha256.Sum256([]byte("tenant:" + strings.TrimSpace(tenantID)))
	return filepath.Join(base, hex.EncodeToString(sum[:8]))
}

// StoreBotMailFile keeps one shared file and returns its message entry.
func (s *Service) StoreBotMailFile(tenantID, name, mime string, data []byte) (BotMailFile, error) {
	name = mailFileName(name)
	if name == "" || len(data) == 0 || len(data) > mailFileMax {
		return BotMailFile{}, ErrInvalidInput
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	dir := s.mailFileDir(tenantID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return BotMailFile{}, err
	}
	s.pruneMailFiles(dir)
	dst := filepath.Join(dir, sha)
	if _, err := os.Stat(dst); err != nil {
		tmp := dst + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return BotMailFile{}, err
		}
		if err := os.Rename(tmp, dst); err != nil {
			return BotMailFile{}, err
		}
	} else {
		now := time.Now()
		_ = os.Chtimes(dst, now, now)
	}
	return BotMailFile{Name: name, MIME: strings.TrimSpace(mime), Size: len(data), SHA: sha}, nil
}

// mailFileSHA accepts only a 64-character hex digest. Anything else is
// refused so a stored name cannot be used as a path.
func mailFileSHA(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if len(raw) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(raw); err != nil {
		return ""
	}
	return raw
}

func mailSHAReferenced(notes []BotCrossNote, sha string) bool {
	for _, n := range notes {
		for _, f := range n.Files {
			if mailFileSHA(f.SHA) == sha {
				return true
			}
		}
	}
	return false
}

// forgetUnreferencedMailFiles removes content-addressed bytes that belonged
// to a deleted bot and that no remaining note still names.
func (s *Service) forgetUnreferencedMailFiles(tenantID string, shas []string, notes []BotCrossNote) {
	if s == nil || len(shas) == 0 {
		return
	}
	dir := s.mailFileDir(tenantID)
	seen := map[string]bool{}
	for _, sha := range shas {
		sha = mailFileSHA(sha)
		if sha == "" || seen[sha] {
			continue
		}
		seen[sha] = true
		if mailSHAReferenced(notes, sha) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, sha))
	}
}

func (s *Service) pruneMailFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cut := time.Now().Add(-mailFileKeep)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().Before(cut) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// ReadBotMailFile returns a file on one of the user's messages. The note
// must belong to this user; botID, when set, must be its sender or target.
func (s *Service) ReadBotMailFile(ctx context.Context, tenantID, userID, botID, noteID, name string) (BotMailFile, []byte, error) {
	f, data, _, err := s.ReadBotMailFileWithOwner(ctx, tenantID, userID, botID, noteID, name)
	return f, data, err
}

// ReadBotMailFileWithOwner returns a file on one of the user's messages along
// with the owner userID for Ref files (for active cross-user collaboration
// notes, Ref files live under the sender's FromUser namespace).
func (s *Service) ReadBotMailFileWithOwner(ctx context.Context, tenantID, userID, botID, noteID, name string) (BotMailFile, []byte, string, error) {
	if s == nil {
		return BotMailFile{}, nil, "", ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	noteID = strings.TrimSpace(noteID)
	name = strings.TrimSpace(name)
	if userID == "" || noteID == "" || name == "" {
		return BotMailFile{}, nil, "", ErrNotFound
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	s.mu.Unlock()
	if err != nil {
		return BotMailFile{}, nil, "", err
	}
	for _, n := range rec.CrossNotes {
		if n.Owner != userID || n.ID != noteID {
			continue
		}
		if botID != "" && n.From != botID && n.Target != botID {
			return BotMailFile{}, nil, "", ErrNotFound
		}
		for _, f := range n.Files {
			if f.Name != name && f.SHA != name {
				continue
			}
			if f.Ref != "" {
				fileOwner := collabRefFileOwner(rec, userID, n)
				// The bytes are in the bot file store; the caller links or streams them.
				return f, nil, fileOwner, nil
			}
			sha := mailFileSHA(f.SHA)
			if sha == "" {
				return BotMailFile{}, nil, "", ErrNotFound
			}
			data, err := os.ReadFile(filepath.Join(s.mailFileDir(tenantID), sha))
			if err != nil {
				return BotMailFile{}, nil, "", ErrNotFound
			}
			return f, data, userID, nil
		}
	}
	return BotMailFile{}, nil, "", ErrNotFound
}
