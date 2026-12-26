package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// 中继文件：本地中继在云端 bot 与这台电脑之间搬运过的文件。
// 云端 bot 把文件落到本机（to_local），或把本机上的文件送上云端
// （to_cloud），都走这条链路。聊天附件不走这里：它用 fetchQuiet 保存，
// 不产生中继记录，所以中继文件和「产出物」列表不会重复。
//
// 记录留在本机的数据目录里：关掉应用再打开，那个脚本还在列表里，
// 不用再翻聊天记录去找。

// DesktopBotRelayFile is one file the local relay moved for a bot.
type DesktopBotRelayFile struct {
	ID        string `json:"id"`
	BotID     string `json:"bot_id"`
	BotName   string `json:"bot_name,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	Direction string `json:"direction"` // to_local, to_cloud
	Name      string `json:"name,omitempty"`
	LocalPath string `json:"local_path,omitempty"`
	Remote    string `json:"remote,omitempty"`
	Size      int64  `json:"size"`
	Done      int64  `json:"done"`
	State     string `json:"state"` // running, done, failed
	Error     string `json:"error,omitempty"`
	// At is when the record was last written, RFC3339 in UTC.
	At string `json:"at,omitempty"`
	// Missing is set when the file is no longer on this computer.
	Missing bool `json:"missing,omitempty"`
}

// botRelayFilesKeep is how many records one bot keeps. The list is a log,
// not an archive: a bot that relays a thousand files in a day must not
// push another bot's files out of the list.
const botRelayFilesKeep = 100

var botRelayFiles = struct {
	mu     sync.Mutex
	loaded bool
	items  []DesktopBotRelayFile
}{}

func botRelayFilesPath() string {
	return filepath.Join(maclawpath.DataDir(), "bot_relay_files.json")
}

// botRelayFilesLoad reads the saved log from SQLite (migrating legacy JSON once).
// The caller holds the lock.
func botRelayFilesLoad() []DesktopBotRelayFile {
	if botRelayFiles.loaded {
		return botRelayFiles.items
	}
	botRelayFiles.loaded = true
	p := botRelayFilesPath()
	db, err := openGuiappMiscDB(filepath.Dir(p))
	if err != nil {
		return nil
	}
	if raw, readErr := os.ReadFile(p); readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		var out []DesktopBotRelayFile
		if json.Unmarshal(raw, &out) == nil {
			if writeBotRelayFilesSQLite(db, out) == nil {
				_ = os.Rename(p, p+".migrated")
			}
			botRelayFiles.items = out
			return botRelayFiles.items
		}
	}
	out, err := readBotRelayFilesSQLite(db)
	if err != nil {
		return nil
	}
	botRelayFiles.items = out
	return botRelayFiles.items
}

// botRelayFilesStore writes the log back into SQLite. The caller holds the lock.
func botRelayFilesStore(items []DesktopBotRelayFile) {
	botRelayFiles.items = items
	if db, err := openGuiappMiscDB(filepath.Dir(botRelayFilesPath())); err == nil {
		_ = writeBotRelayFilesSQLite(db, items)
	}
}

// recordBotRelayTransfer keeps one relay transfer in the log.
//
// The relay reports progress every few hundred milliseconds while bytes
// move, so the log is written when the transfer starts and when it ends —
// not on every tick.
func recordBotRelayTransfer(ev localrelay.TransferEvent) {
	direction := strings.TrimSpace(ev.Direction)
	if direction != "to_local" && direction != "to_cloud" {
		return
	}
	botID := strings.TrimSpace(ev.BotID)
	if botID == "" {
		return
	}
	state := strings.TrimSpace(ev.State)
	if state == "" {
		state = "running"
	}
	rec := DesktopBotRelayFile{
		ID:        strings.TrimSpace(ev.ID),
		BotID:     botID,
		BotName:   strings.TrimSpace(ev.BotName),
		RunID:     strings.TrimSpace(ev.RunID),
		Direction: direction,
		Name:      strings.TrimSpace(ev.Name),
		LocalPath: strings.TrimSpace(ev.LocalPath),
		Remote:    strings.TrimSpace(ev.Remote),
		Size:      ev.Size,
		Done:      ev.Done,
		State:     state,
		Error:     strings.TrimSpace(ev.Error),
		At:        time.Now().UTC().Format(time.RFC3339),
	}
	if rec.ID == "" {
		rec.ID = rec.RunID + ":" + rec.Name + ":" + rec.At
	}

	botRelayFiles.mu.Lock()
	defer botRelayFiles.mu.Unlock()
	items := append([]DesktopBotRelayFile(nil), botRelayFilesLoad()...)
	idx := -1
	for i := range items {
		if items[i].ID == rec.ID && items[i].BotID == rec.BotID {
			idx = i
			break
		}
	}
	write := false
	if idx < 0 {
		items = append(items, rec)
		write = true
	} else {
		old := items[idx]
		items[idx] = rec
		// A progress tick keeps the same state; only a new transfer or a
		// finished one is worth a write.
		write = old.State != rec.State
	}
	items = botRelayFilesTrim(items, botID)
	botRelayFiles.items = items
	if write {
		botRelayFilesStore(items)
	}
}

// botRelayFilesTrim drops the oldest records of one bot so the log stays a
// log. Every bot keeps its own records.
func botRelayFilesTrim(items []DesktopBotRelayFile, botID string) []DesktopBotRelayFile {
	idx := []int{}
	for i, item := range items {
		if item.BotID == botID {
			idx = append(idx, i)
		}
	}
	if len(idx) <= botRelayFilesKeep {
		return items
	}
	sort.SliceStable(idx, func(a, b int) bool {
		return items[idx[a]].At < items[idx[b]].At
	})
	drop := make(map[int]bool, len(idx)-botRelayFilesKeep)
	for _, i := range idx[:len(idx)-botRelayFilesKeep] {
		drop[i] = true
	}
	out := make([]DesktopBotRelayFile, 0, len(items))
	for i, item := range items {
		if drop[i] {
			continue
		}
		out = append(out, item)
	}
	return out
}

// ListDesktopBotRelayFiles lists the files the local relay moved for one
// bot, newest first. An empty bot id lists every bot's files.
func (a *App) ListDesktopBotRelayFiles(botID string) []DesktopBotRelayFile {
	return listBotRelayFiles(botID)
}

func listBotRelayFiles(botID string) []DesktopBotRelayFile {
	botID = strings.TrimSpace(botID)
	botRelayFiles.mu.Lock()
	items := append([]DesktopBotRelayFile(nil), botRelayFilesLoad()...)
	botRelayFiles.mu.Unlock()
	out := make([]DesktopBotRelayFile, 0, len(items))
	for _, item := range items {
		if botID != "" && item.BotID != botID {
			continue
		}
		botRelayFilesRefresh(&item)
		out = append(out, item)
	}
	sort.SliceStable(out, func(a, b int) bool {
		return out[a].At > out[b].At
	})
	return out
}

// botRelayFilesRefresh reads the file on this computer: the size on disk is
// the real size, and a file the person deleted is marked instead of opening
// to an error.
//
// Only a finished transfer is read. A running one has no file to read yet,
// and a failed one had its partial file removed — saying that file "is not
// on this computer" would blame the person for the relay's own failure.
func botRelayFilesRefresh(item *DesktopBotRelayFile) {
	if item.LocalPath == "" || item.State != "done" {
		return
	}
	info, err := os.Stat(item.LocalPath)
	if err != nil || info.IsDir() {
		item.Missing = true
		return
	}
	item.Missing = false
	item.Size = info.Size()
}

// closeStaleBotRelayTransfers ends the transfers that were still running when
// the app stopped. Nobody is moving those bytes any more, and a row that
// claims to sit at 40% forever is a lie about this computer.
func closeStaleBotRelayTransfers() {
	botRelayFiles.mu.Lock()
	defer botRelayFiles.mu.Unlock()
	items := append([]DesktopBotRelayFile(nil), botRelayFilesLoad()...)
	changed := false
	for i := range items {
		if items[i].State != "running" {
			continue
		}
		items[i].State = "failed"
		items[i].Error = "the transfer was interrupted (the app restarted)"
		// The time stays the one the transfer happened: the panel shows when
		// the file moved, not when the app noticed it was dead.
		changed = true
	}
	if changed {
		botRelayFilesStore(items)
	}
}
