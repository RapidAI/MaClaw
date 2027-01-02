package botmgmt

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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

// collabRefFileOwner returns the BotFiles owner namespace for a cross-user
// collaboration note only when the collaboration invite is currently Accepted
// between the receiver (receiverUserID) and sender (note.FromUser). Otherwise
// it returns the receiver's own namespace so single-user isolation holds.
func collabRefFileOwner(rec record, receiverUserID string, note BotCrossNote) string {
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(receiverUserID))
	collabID := strings.TrimSpace(note.CollabID)
	fromOwner, _ := desktop.SplitDesktopUser(strings.TrimSpace(note.FromUser))
	if collabID == "" || fromOwner == "" || fromOwner == owner {
		return owner
	}
	inv := findCollabInvite(rec, collabID)
	if inv == nil || inv.Status != CollabAccepted {
		return owner
	}
	invFrom, _ := desktop.SplitDesktopUser(strings.TrimSpace(inv.FromUserID))
	invTo, _ := desktop.SplitDesktopUser(strings.TrimSpace(inv.ToUserID))
	if (invFrom == fromOwner && invTo == owner) || (invTo == fromOwner && invFrom == owner) {
		return fromOwner
	}
	return owner
}

// openDelegateMailFile opens the bytes named by one mailbox attachment. A
// small file is content-addressed in the mail store; a large one is a bf_…
// reference in Hub's bot file store. In both cases ownership is checked
// before the bytes are streamed. For active cross-user collaboration notes,
// large files live in the sender's BotFiles namespace (note.FromUser).
func (s *Service) openDelegateMailFile(rec record, tenantID, userID string, note BotCrossNote, f BotMailFile) (io.ReadCloser, int64, error) {
	owner, _ := desktop.SplitDesktopUser(strings.TrimSpace(userID))
	if ref := strings.TrimSpace(f.Ref); ref != "" {
		if s.BotFiles == nil {
			return nil, 0, fmt.Errorf("%w: the bot file store is unavailable", ErrSettingsUnavailable)
		}
		tid := hubstore.NormalizeTenantID(tenantID)
		fileOwner := collabRefFileOwner(rec, userID, note)
		m, err := s.BotFiles.Get(tid, fileOwner, ref)
		if err != nil && fileOwner != owner {
			m, err = s.BotFiles.Get(tid, owner, ref)
		}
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
	ctx = desktoppool.WithComputer(ctx, s.desktopComputerFor(ctx, tenantID, owner, bot))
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
		body, size, err := s.openDelegateMailFile(rec, tenantID, userID, note, file)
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

// delegateSharedDesktopCleanup removes stale shared-desktop assumptions from
// an execution order. These sentences were common in older model output and
// are operationally false even when the attachment itself was copied correctly.
func delegateSharedDesktopCleanup(body string) string {
	replacements := []struct{ old, new string }{
		{"我们共用同一云桌面，可直接读取", "接收端使用随任务复制过来的本地附件路径"},
		{"我们共用同一云桌面", "接收端使用随任务复制过来的本地附件路径"},
		{"共用同一云桌面", "使用随任务复制过来的本地附件路径"},
		{"共享同一个云桌面", "使用随任务复制过来的本地附件路径"},
		{"共享同一云桌面", "使用随任务复制过来的本地附件路径"},
		{"共享云桌面", "使用随任务复制过来的本地附件路径"},
		{"共享桌面", "各自独立的桌面"},
		{"we share the same cloud desktop", "the attachment is copied onto the receiver desktop"},
		{"shared cloud desktop", "receiver-local copied attachment"},
		{"shared desktop", "separate desktops"},
	}
	for _, r := range replacements {
		body = strings.ReplaceAll(body, r.old, r.new)
	}
	return strings.TrimSpace(body)
}

const delegateFilesCopiedMarker = "（附件已经由 Hub 复制到你自己的桌面"

// delegateFilesBrief rewrites sender-side paths to the receiver-local copies
// and appends those paths to the order. Two bots may be on different devices,
// and even two Linux bots may not share a display. A retried preparation of
// an already rewritten order is left unchanged rather than appended twice.
func delegateFilesBrief(body string, files []preparedDelegateFile, artifacts []string) string {
	if len(files) == 0 {
		return body
	}
	body = delegateSharedDesktopCleanup(body)
	if strings.Contains(body, delegateFilesCopiedMarker) {
		return body
	}
	for i, file := range files {
		if i < len(artifacts) {
			if from := strings.TrimSpace(artifacts[i]); from != "" && from != file.Path {
				body = strings.ReplaceAll(body, from, file.Path)
			}
		}
	}
	var b strings.Builder
	b.WriteString(body)
	b.WriteString("\n\n" + delegateFilesCopiedMarker + "，发送方桌面上的原路径在你这里不可用。使用这些路径：")
	for _, file := range files {
		fmt.Fprintf(&b, "\n- %s（原始文件名 %s，%d 字节）", file.Path, file.Name, file.Size)
	}
	b.WriteString("）")
	return b.String()
}

const wakeFilesCopiedMarker = "（信箱附件已经由 Hub 复制到你自己的桌面"

// deliverReportMailFiles copies a report's Hub-stored attachments onto the
// target bot's materials folder and rewrites Artifacts to those ~/素材 paths.
// Returns the local paths (empty on miss). Callers must not hold s.mu. Runs
// before kickDispatch so a wake/inbox that follows already sees local paths.
func (s *Service) deliverReportMailFiles(tenantID, userID string, note BotCrossNote) []string {
	if s == nil || len(note.Files) == 0 {
		return nil
	}
	target := strings.TrimSpace(note.Target)
	if target == "" {
		return nil
	}
	// A prior deliver (or wake/claim prepare) may already have rewritten
	// Artifacts — do not upload the same PreferStore bytes again.
	if local := noteLocalMaterialFiles(note); len(local) > 0 {
		arts := make([]string, 0, len(local))
		for _, f := range local {
			if p := strings.TrimSpace(f.Path); p != "" {
				arts = append(arts, p)
			}
		}
		return arts
	}
	ctx, cancel := context.WithTimeout(context.Background(), mailDeliverBudget(note.Files))
	defer cancel()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil
	}
	if stored := findCrossNote(rec.CrossNotes, note.ID); stored != nil && stored.Owner == userID {
		if local := noteLocalMaterialFiles(*stored); len(local) > 0 {
			arts := make([]string, 0, len(local))
			for _, f := range local {
				if p := strings.TrimSpace(f.Path); p != "" {
					arts = append(arts, p)
				}
			}
			return arts
		}
		note = *stored
	}
	var bot Bot
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		if b.ID == target {
			bot = b
			break
		}
	}
	if bot.ID == "" || botNone(bot) {
		return nil
	}
	files, err := s.prepareDelegateFiles(ctx, tenantID, userID, bot, note)
	if err != nil {
		traceBot(target, "report_files", err, "note", note.ID)
		return nil
	}
	s.rememberReportLocalArtifacts(tenantID, userID, note.ID, files)
	arts := make([]string, 0, len(files))
	for _, f := range files {
		if p := strings.TrimSpace(f.Path); p != "" {
			arts = append(arts, p)
		}
	}
	return arts
}

// rememberReportLocalArtifacts rewrites a note's Artifacts to the ~/素材
// paths prepareDelegateFiles just wrote (reports and delegates). For
// delegates it also rewrites Order/Text so a busy retry / GUI claim can
// reuse the local paths without losing the sender-path substitution.
// Best-effort; a missed save still leaves the bytes on the desktop.
func (s *Service) rememberReportLocalArtifacts(tenantID, userID, noteID string, files []preparedDelegateFile) {
	if s == nil || strings.TrimSpace(noteID) == "" || len(files) == 0 {
		return
	}
	arts := make([]string, 0, len(files))
	for _, f := range files {
		if p := strings.TrimSpace(f.Path); p != "" {
			arts = append(arts, p)
		}
	}
	if len(arts) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return
	}
	n := findCrossNote(rec.CrossNotes, noteID)
	if n == nil || n.Owner != userID {
		return
	}
	if n.Kind == "delegate" {
		orig := append([]string(nil), n.Artifacts...)
		body := strings.TrimSpace(firstNonEmptyString(n.Order, n.Text))
		rewritten := delegateFilesBrief(body, files, orig)
		if strings.TrimSpace(n.Order) != "" {
			n.Order = rewritten
		} else {
			n.Text = rewritten
		}
	}
	n.Artifacts = arts
	_ = s.save(ctx, tenantID, rec)
}

// enrichWakeWithMailFiles copies Files from the notes that triggered this
// wake onto the waking bot's materials folder and appends those local paths
// to the wake content. Best-effort: a single note's copy failure does not
// cancel the wake — the person already sees the report in 协作动态.
func (s *Service) enrichWakeWithMailFiles(ctx context.Context, tenantID, userID string, job *dispatchJob) {
	if s == nil || job == nil || len(job.noteIDs) == 0 {
		return
	}
	bot, notes := s.wakeNotesWithFiles(ctx, tenantID, userID, job.botID, job.noteIDs)
	if bot.ID == "" || len(notes) == 0 {
		return
	}
	// Wake jobs do not carry job.note.Files — size the copy budget from the
	// notes that still need a PreferStore→desktop put.
	var need []BotMailFile
	for _, n := range notes {
		if noteLocalMaterialFiles(n) != nil {
			continue
		}
		need = append(need, n.Files...)
	}
	if len(need) > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), mailDeliverBudget(need))
		defer cancel()
	}
	var prepared []preparedDelegateFile
	for _, n := range notes {
		// deliverReportMailFiles already rewrote Artifacts to ~/素材 — reuse
		// them instead of uploading the same bytes again.
		if local := noteLocalMaterialFiles(n); len(local) > 0 {
			prepared = append(prepared, local...)
			continue
		}
		files, err := s.prepareDelegateFiles(ctx, tenantID, userID, bot, n)
		if err != nil {
			traceBot(job.botID, "wake_files", err, "note", n.ID)
			continue
		}
		prepared = append(prepared, files...)
		s.rememberReportLocalArtifacts(tenantID, userID, n.ID, files)
	}
	if len(prepared) == 0 {
		return
	}
	job.content = wakeFilesBrief(job.content, prepared, nil)
}

// mailDeliverBudget is how long Hub may spend copying PreferStore attachments
// onto a receiver desktop. Matches desktop.UploadBudget so a multi-hundred-MB
// put is not cut by the old fixed two-minute window (hub3 2026-12-13).
func mailDeliverBudget(files []BotMailFile) time.Duration {
	var total int64
	for _, f := range files {
		if f.Size > 0 {
			total += int64(f.Size)
		}
	}
	budget := desktop.UploadBudget(total)
	if budget < 2*time.Minute {
		budget = 2 * time.Minute
	}
	return budget
}

// noteLocalMaterialFiles reports that Artifacts already name receiver-local
// materials paths for every attachment (post-deliverReportMailFiles).
// For delegates it also requires the Order/Text rewrite marker: Artifacts
// alone can look local while the brief still names sender paths, and a
// reuse would skip prepare without fixing the brief (worker opens the
// wrong path).
func noteLocalMaterialFiles(n BotCrossNote) []preparedDelegateFile {
	if len(n.Files) == 0 || len(n.Artifacts) != len(n.Files) {
		return nil
	}
	if n.Kind == "delegate" {
		body := strings.TrimSpace(firstNonEmptyString(n.Order, n.Text))
		if !strings.Contains(body, delegateFilesCopiedMarker) {
			return nil
		}
	}
	noteID := strings.TrimSpace(n.ID)
	out := make([]preparedDelegateFile, 0, len(n.Files))
	for i, a := range n.Artifacts {
		a = strings.TrimSpace(a)
		if !mailArtifactIsLocalMaterial(a) {
			return nil
		}
		// Hub's copy embeds note.ID in MaterialStoredName (…-note_xxx-1.ext).
		// A sender's own ~/素材/… path must not skip the PreferStore copy.
		if noteID != "" && !strings.Contains(filepath.Base(filepath.ToSlash(a)), noteID) {
			return nil
		}
		out = append(out, preparedDelegateFile{Name: n.Files[i].Name, Path: a, Size: int64(n.Files[i].Size)})
	}
	return out
}

func mailArtifactIsLocalMaterial(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	// Require the materials root prefix — a bare "素材" substring would treat
	// a sender path like /home/desktop/素材备份/shot.png as already local and
	// skip PreferStore copy onto the receiver.
	if strings.HasPrefix(path, "~/素材/") || strings.HasPrefix(path, desktop.MaterialsRoot+"/") {
		return true
	}
	lower := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(lower, "/materials/")
}

// wakeNotesWithFiles returns the waking bot and the subset of its wake notes
// that carry Hub-stored attachments.
func (s *Service) wakeNotesWithFiles(ctx context.Context, tenantID, userID, botID string, noteIDs []string) (Bot, []BotCrossNote) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return Bot{}, nil
	}
	var bot Bot
	for _, b := range botsOwnedBy(rec.Bots, userID) {
		if b.ID == botID {
			bot = b
			break
		}
	}
	if bot.ID == "" || botNone(bot) {
		return Bot{}, nil
	}
	want := map[string]bool{}
	for _, id := range noteIDs {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	out := make([]BotCrossNote, 0, len(want))
	for _, n := range rec.CrossNotes {
		if !want[n.ID] || n.Owner != userID || n.Target != botID || len(n.Files) == 0 {
			continue
		}
		out = append(out, n)
	}
	return bot, out
}

// wakeFilesBrief names the receiver-local copies Hub placed for a mailbox
// wake. Unlike a delegate order, the wake prompt has no sender paths to
// rewrite — the mailbox text still carries those names as history.
func wakeFilesBrief(body string, files []preparedDelegateFile, _ []string) string {
	if len(files) == 0 {
		return body
	}
	if strings.Contains(body, wakeFilesCopiedMarker) {
		return body
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(body))
	b.WriteString("\n\n" + wakeFilesCopiedMarker + "，发送方桌面上的原路径在你这里不可用。使用这些路径：")
	for _, file := range files {
		fmt.Fprintf(&b, "\n- %s（原始文件名 %s，%d 字节）", file.Path, file.Name, file.Size)
	}
	b.WriteString("）")
	return b.String()
}
