package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopBotOrderReadLeavesNoDatabaseBehind(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("order = %v, want empty", got)
	}
	if _, err := os.Stat(app.desktopBotOrderDBPath()); !os.IsNotExist(err) {
		t.Fatalf("a read created the database: %v", err)
	}
}

func TestDesktopBotOrderPersistsInDataSQLite(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveDesktopBotOrder("alice", []string{"bot_3", "bot_1"}); err != nil {
		t.Fatalf("SaveDesktopBotOrder() error = %v", err)
	}
	if err := app.SaveDesktopBotOrder("bob", []string{"bot_9"}); err != nil {
		t.Fatalf("SaveDesktopBotOrder(bob) error = %v", err)
	}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 2 || got[0] != "bot_3" || got[1] != "bot_1" {
		t.Fatalf("alice order = %v, want [bot_3 bot_1]", got)
	}
	other, err := app.LoadDesktopBotOrder("bob")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder(bob) error = %v", err)
	}
	if len(other) != 1 || other[0] != "bot_9" {
		t.Fatalf("bob order = %v, want [bot_9]", other)
	}
	path := app.desktopBotOrderDBPath()
	if !strings.HasSuffix(path, filepath.Join("data", "desktop_bot_order.db")) {
		t.Fatalf("database path = %q, want data/desktop_bot_order.db", path)
	}
}

func TestDesktopBotOrderWithoutStoredOrderIsEmpty(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("order = %v, want empty", got)
	}
}

func TestDesktopBotOrderReplacesThePreviousOrder(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveDesktopBotOrder("alice", []string{"bot_1", "bot_2", "bot_3"}); err != nil {
		t.Fatalf("first save error = %v", err)
	}
	if err := app.SaveDesktopBotOrder("alice", []string{"bot_3", "bot_2"}); err != nil {
		t.Fatalf("second save error = %v", err)
	}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 2 || got[0] != "bot_3" || got[1] != "bot_2" {
		t.Fatalf("order = %v, want [bot_3 bot_2]", got)
	}
}

func TestDesktopBotOrderSkipsBlankAndDuplicateIDs(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveDesktopBotOrder("alice", []string{"bot_2", "", "   ", "bot_2", "bot_1"}); err != nil {
		t.Fatalf("SaveDesktopBotOrder() error = %v", err)
	}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 2 || got[0] != "bot_2" || got[1] != "bot_1" {
		t.Fatalf("order = %v, want [bot_2 bot_1]", got)
	}
}

func TestDesktopBotOrderClearGoesBackToNameOrder(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveDesktopBotOrder("alice", []string{"bot_2", "bot_1"}); err != nil {
		t.Fatalf("save error = %v", err)
	}
	if err := app.ClearDesktopBotOrder("alice"); err != nil {
		t.Fatalf("ClearDesktopBotOrder() error = %v", err)
	}
	got, err := app.LoadDesktopBotOrder("alice")
	if err != nil {
		t.Fatalf("LoadDesktopBotOrder() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("order = %v, want empty", got)
	}
}
