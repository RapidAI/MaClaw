package main

import (
	"context"
	"time"
)

// UIStatus is the sidecar "status" snapshot of the Gemini for Windows window.
// Every flag mirrors UI Automation control or pattern state.
type UIStatus struct {
	Found          bool   `json:"found"`
	PID            int    `json:"pid"`
	HWND           int64  `json:"hwnd"`
	Iconic         bool   `json:"iconic"`
	Doc            string `json:"doc"`
	Busy           bool   `json:"busy"`
	Send           bool   `json:"send"`
	CopyCount      int    `json:"copyCount"`
	HasComposer    bool   `json:"hasComposer"`
	ComposerValue  string `json:"composerValue"`
	ComposerName   string `json:"composerName"`
	NewChatPage    bool   `json:"newChatPage"`
	ModeChatOn     bool   `json:"modeChatOn"`
	ModeTaskOn     bool   `json:"modeTaskOn"`
	FolderAttached bool   `json:"folderAttached"`
	FolderChip     string `json:"folderChip"`
	ModelLabel     string `json:"modelLabel"`
	HasNewChat     bool   `json:"hasNewChat"`
}

// FolderMenu is the task-mode folder picker state.
type FolderMenu struct {
	Attached bool     `json:"attached"`
	Items    []string `json:"items"`
	HasAdd   bool     `json:"hasAdd"`
}

// ComposerResult reports whether the prompt landed in the Gemini input box.
type ComposerResult struct {
	Matched bool `json:"matched"`
	Send    bool `json:"send"`
}

// UIDriver is the primitive UI-automation surface the turn loop drives. The
// Windows sidecar implements it; tests substitute a scripted fake.
type UIDriver interface {
	Status(ctx context.Context) (UIStatus, error)
	RestoreNoActivate(ctx context.Context) (bool, error)
	Minimize(ctx context.Context) error
	NewChat(ctx context.Context) error
	SelectMode(ctx context.Context, mode string) error
	SelectModel(ctx context.Context, model string) error
	OpenFolderMenu(ctx context.Context) (FolderMenu, error)
	ChooseFolder(ctx context.Context, path string) (bool, error)
	AddFolder(ctx context.Context, path string) (bool, error)
	SetComposer(ctx context.Context, text string) (ComposerResult, error)
	Send(ctx context.Context) error
	Stop(ctx context.Context) (bool, error)
	CopyLatest(ctx context.Context) (int, error)
	FallbackReplyText(ctx context.Context) (string, error)
	ClipboardGet(ctx context.Context) (text string, hasText bool, err error)
	ClipboardSet(ctx context.Context, text string) error
	Close() error
}

// Config configures one gemini-desktop-acp process.
type Config struct {
	Mode              string        // "task" (default) or "chat"
	Folder            string        // default folder for task mode (session cwd wins)
	Model             string        // "", "auto", "helium", "neon", "carbon"
	NewChat           bool          // start a fresh Gemini conversation per turn
	WaitIdle          time.Duration // how long to wait while Gemini is already generating
	TurnTimeout       time.Duration // max wait for one reply
	MinimizeAfterTurn bool          // re-minimize a window that was minimized before the turn
	PollInterval      time.Duration
	ClipboardWait     time.Duration // how long to poll the clipboard after clicking copy
	StallGrace        time.Duration // after Busy was seen: how long a stopped generation may show no reply
	StatusFailAfter   time.Duration // fail the turn when window status polling has errored this long
	LaunchGemini      bool
	GeminiExe         string
	LockName          string        // cross-process turn mutex name ("" disables it)
	LockWait          time.Duration // how long to wait for another process's turn
}
