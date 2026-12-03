package botmgmt

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	hubstore "github.com/RapidAI/CodeClaw/hub/internal/store"
)

// preparedDelegateFile is one attachment after Hub has copied it onto the
// receiver bot's own desktop. Path is the ~/ form written into its order.
type preparedDelegateFile struct {
	Name string
	Path string
	Size int64
}

// openDelegateMailFile opens the bytes named by one mailbox attachment. A
// small file is content-addressed in the mail store; a large one is a bf_…
// reference in Hub's bot file store. In both cases ownership is checked
// before the bytes are streamed.
func (s *Service) openDelegateMailFile(tenantID, userID string, f BotMailFile) (io.ReadCloser, int64, error) {
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(userID))
	if ref := strings.TrimSpace(f.Ref); ref != "" {
		if s.BotFiles == nil {
			return nil, 0, fmt.Errorf("%w: the bot file store is unavailable", ErrSettingsUnavailable)
		}
		m, err := s.BotFiles.Get(hubstore.NormalizeTenantID(tenantID), owner, ref)
		if err != nil {
			return nil, 0, err
		}
		body, err := s.BotFiles.Open(m)
		if err != nil {
			return nil, 0, err
		}
		return body, m.Size, nil
	}
	sha := mailFileSHA(f.SHA)
	if sha == "" {
		return nil, 0, ErrInvalidInput
	}
	body, err := os.Open(filepath.Join(s.mailFileDir(tenantID), sha))
	if err != nil {
		return nil, 0, err
	}
	info, err := body.Stat()
	if err != nil {
		_ = body.Close()
		return nil, 0, err
	}
	return body, info.Size(), nil
}

// prepareDelegateFiles copies the files carried by one delegate note into
// the target bot's materials folder before its run starts. This is the
// bot-to-bot file transfer: the receiver never has to guess whether the
// sender's Linux, Android, shared, or isolated desktop is the same as its
// own. Paths stay inside ~/素材 and file names are sanitized.
func (s *Service) prepareDelegateFiles(ctx context.Context, tenantID, userID string, bot Bot, note BotCrossNote) ([]preparedDelegateFile, error) {
	if len(note.Files) == 0 {
		return nil, nil
	}
	if botNone(bot) {
		return nil, ErrNoDesktop
	}
	uploader, ok := s.Desktop.(DesktopUploader)
	if !ok || uploader == nil {
		return nil, fmt.Errorf("%w: desktop uploads are unavailable", ErrSrv)
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var peers []desktop.MaterialPeer
	for _, other := range rec.Bots {
		if other.ID != bot.ID && other.OwnerUserID == bot.OwnerUserID {
			peers = append(peers, desktop.MaterialPeer{ID: other.ID, Name: other.Name})
		}
	}
	folder := desktop.MaterialsFolder(bot.ID, bot.Name, peers)
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(userID))
	desktopUser := desktopUserForBot(owner, bot)
	ctx = desktoppool.WithComputer(ctx, bot.NodeID)
	ctx = withBotDesktopKind(ctx, bot)
	out := make([]preparedDelegateFile, 0, len(note.Files))
	for i, file := range note.Files {
		name := desktop.SafeMaterialName(file.Name)
		if name == "" {
			name = "file"
		}
		stored := desktop.MaterialStoredName(name, note.ID+"-"+strconv.Itoa(i+1))
		if stored == "" {
			return nil, fmt.Errorf("%w: attachment name is invalid", ErrInvalidInput)
		}
		target, err := desktop.MaterialPath(folder, stored)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
		}
		body, size, err := s.openDelegateMailFile(tenantID, userID, file)
		if err != nil {
			return nil, fmt.Errorf("delegated file %s is unavailable: %w", name, err)
		}
		_, putErr := uploader.UploadFile(ctx, tenantID, desktopUser, target, body, size)
		_ = body.Close()
		if putErr != nil {
			return nil, explainDesktopErr(putErr)
		}
		out = append(out, preparedDelegateFile{Name: name, Path: desktop.MaterialDisplayPath(target), Size: size})
	}
	return out, nil
}

// delegateFilesBrief appends the receiver-local paths to the order. The
// sender's own paths deliberately are not rewritten or trusted: two bots may
// be on different devices, and even two Linux bots may not share a display.
func delegateFilesBrief(body string, files []preparedDelegateFile) string {
	if len(files) == 0 {
		return body
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(body))
	b.WriteString("\n\n（附件已经由 Hub 复制到你自己的桌面，发送方桌面上的原路径在你这里不可用。使用这些路径：")
	for _, file := range files {
		fmt.Fprintf(&b, "\n- %s（原始文件名 %s，%d 字节）", file.Path, file.Name, file.Size)
	}
	b.WriteString("）")
	return b.String()
}
