package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// resetBotRelayFiles forgets the cached copy, the way a restart does: the
// next read has to come from the file on disk.
func resetBotRelayFiles() {
	botRelayFiles.mu.Lock()
	defer botRelayFiles.mu.Unlock()
	botRelayFiles.loaded = false
	botRelayFiles.items = nil
}

// A file the relay landed on this computer is listed for the bot that sent
// it, with the path the person can open.
func TestRelayFileLogKeepsTheTransferThatLanded(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	path := filepath.Join(t.TempDir(), "snapshot_dbs.py")
	if err := os.WriteFile(path, []byte("print('ok')"), 0o600); err != nil {
		t.Fatalf("write the relayed file: %v", err)
	}
	recordBotRelayTransfer(localrelay.TransferEvent{
		ID: "t1", BotID: "bot_1", BotName: "Bot 1", Direction: "to_local",
		Name: "snapshot_dbs.py", LocalPath: path, Size: 11, Done: 11, State: "done",
	})

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 {
		t.Fatalf("want one relay file, got %d", len(rows))
	}
	row := rows[0]
	if row.Name != "snapshot_dbs.py" || row.LocalPath != path {
		t.Fatalf("relay file lost its name or path: %+v", row)
	}
	if row.Direction != "to_local" || row.State != "done" {
		t.Fatalf("relay file lost its direction or state: %+v", row)
	}
	if row.Size != 11 {
		t.Fatalf("want the size on disk (11), got %d", row.Size)
	}
	if row.Missing {
		t.Fatal("the file is on this computer; it must not be marked missing")
	}
}

// The log is a file on disk: the relay files are still there after the app
// restarts.
func TestRelayFileLogSurvivesARestart(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{
		ID: "t2", BotID: "bot_1", Direction: "to_local", Name: "win_snapshot.ps1", State: "done",
	})
	resetBotRelayFiles()

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 || rows[0].Name != "win_snapshot.ps1" {
		t.Fatalf("the relay log did not survive the restart: %+v", rows)
	}
}

// One bot's relay files are not another bot's.
func TestRelayFileLogFiltersByBot(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{ID: "a", BotID: "bot_1", Direction: "to_local", Name: "a.txt", State: "done"})
	recordBotRelayTransfer(localrelay.TransferEvent{ID: "b", BotID: "bot_2", Direction: "to_local", Name: "b.txt", State: "done"})

	if rows := listBotRelayFiles("bot_2"); len(rows) != 1 || rows[0].Name != "b.txt" {
		t.Fatalf("bot_2 must only see its own relay files: %+v", rows)
	}
	if rows := listBotRelayFiles(""); len(rows) != 2 {
		t.Fatalf("every bot's files listed together, want 2, got %d", len(rows))
	}
}

// A file the person deleted is marked, not opened to an error.
func TestRelayFileLogMarksAMissingFile(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	path := filepath.Join(t.TempDir(), "gone.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("write the relayed file: %v", err)
	}
	recordBotRelayTransfer(localrelay.TransferEvent{
		ID: "t3", BotID: "bot_1", Direction: "to_local", Name: "gone.txt", LocalPath: path, State: "done",
	})
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the relayed file: %v", err)
	}

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 || !rows[0].Missing {
		t.Fatalf("the deleted file must be marked missing: %+v", rows)
	}
}

// A failed transfer is the relay's failure, not a file the person deleted:
// the partial file is gone because the relay removed it.
func TestRelayFileLogDoesNotBlameAFailedTransfer(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{
		ID: "t7", BotID: "bot_1", Direction: "to_local", Name: "partial.bin",
		LocalPath: filepath.Join(t.TempDir(), "partial.bin"), Size: 100, Done: 40, State: "failed",
		Error: "received 40 B of 100 B; the partial file was removed",
	})

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 {
		t.Fatalf("want one relay file, got %d", len(rows))
	}
	if rows[0].Missing {
		t.Fatal("a failed transfer must not be reported as a file the person deleted")
	}
	if rows[0].Error == "" {
		t.Fatal("the failed transfer must say why it failed")
	}
}

// A transfer that was still running when the app stopped is over: nobody is
// moving those bytes any more.
func TestRelayFileLogClosesATransferLeftRunning(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{
		ID: "t6", BotID: "bot_1", Direction: "to_local", Name: "half.bin", Size: 100, Done: 40, State: "running",
	})
	closeStaleBotRelayTransfers()

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 || rows[0].State != "failed" {
		t.Fatalf("a transfer left running must be closed: %+v", rows)
	}
	if rows[0].Error == "" {
		t.Fatal("the closed transfer must say why it ended")
	}
}

// The log is a log: a bot that relays a lot does not grow it forever.
func TestRelayFileLogStaysShort(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	for i := 0; i < botRelayFilesKeep+20; i++ {
		recordBotRelayTransfer(localrelay.TransferEvent{
			ID: fmt.Sprintf("t%d", i),
			BotID: "bot_1", Direction: "to_local", Name: "f.txt", State: "done",
		})
	}
	if rows := listBotRelayFiles("bot_1"); len(rows) != botRelayFilesKeep {
		t.Fatalf("want the log trimmed to %d, got %d", botRelayFilesKeep, len(rows))
	}
}

// A progress report is the same transfer: the log keeps one row for it.
func TestRelayFileLogUpdatesOneTransfer(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{ID: "t4", BotID: "bot_1", Direction: "to_local", Name: "big.bin", Size: 100, Done: 10, State: "running"})
	recordBotRelayTransfer(localrelay.TransferEvent{ID: "t4", BotID: "bot_1", Direction: "to_local", Name: "big.bin", Size: 100, Done: 60, State: "running"})
	recordBotRelayTransfer(localrelay.TransferEvent{ID: "t4", BotID: "bot_1", Direction: "to_local", Name: "big.bin", Size: 100, Done: 100, State: "done"})

	rows := listBotRelayFiles("bot_1")
	if len(rows) != 1 {
		t.Fatalf("one transfer must be one row, got %d", len(rows))
	}
	if rows[0].State != "done" || rows[0].Done != 100 {
		t.Fatalf("the finished transfer is not the row: %+v", rows[0])
	}
}

// A tunnel is not a file: it must not grow the relay log.
func TestRelayFileLogIgnoresTunnels(t *testing.T) {
	withLocalRelayDataDir(t)
	resetBotRelayFiles()
	t.Cleanup(resetBotRelayFiles)

	recordBotRelayTransfer(localrelay.TransferEvent{ID: "t5", BotID: "bot_1", Direction: "tunnel", Target: "127.0.0.1:9", State: "running"})
	if rows := listBotRelayFiles("bot_1"); len(rows) != 0 {
		t.Fatalf("a tunnel is not a file, got %+v", rows)
	}
}
