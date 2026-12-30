package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// fakeDriver is a scripted UIDriver for unit tests. Every UI flag mirrors the
// fields of UIStatus; nothing here touches the real desktop app or clipboard.
type fakeDriver struct {
	mu sync.Mutex
	st UIStatus

	// scripted knobs
	statusErr          error
	folderMenu         FolderMenu
	choosePicked       bool
	chooseErr          error
	addAttached        bool
	addErr             error
	composerResult     *ComposerResult
	composerErr        error
	sendErr            error
	replyText          string
	fallbackText       string
	copyEmptyFirst     int
	busyPolls          int
	alwaysBusy         bool
	restoreErr         error
	newChatErr         error
	modeErr            error
	modelErr           error
	openMenuErr        error
	stopErr            error
	panicStatus        bool
	stopWithoutReply   bool
	statusErrAfterSend bool
	idleBusy           bool
	copyHook           func()

	// recorded calls
	calls         []string
	composerTexts []string
	modes         []string
	models        []string
	foldersChosen []string
	foldersAdded  []string
	newChats      int
	restores      int
	minimizes     int
	stopCalls     int
	sendCount     int
	copyCalls     int

	sentCh chan struct{}

	clipboard    string
	hasClipboard bool
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{
		st: UIStatus{
			Found:       true,
			HasComposer: true,
			HasNewChat:  true,
			Doc:         "Google Gemini",
		},
		replyText: "OK",
		sentCh:    make(chan struct{}, 1),
	}
}

func (f *fakeDriver) record(name string) {
	f.calls = append(f.calls, name)
}

func (f *fakeDriver) Status(ctx context.Context) (UIStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("status")
	if f.panicStatus {
		panic("fake status panic")
	}
	if f.statusErr != nil {
		return UIStatus{}, f.statusErr
	}
	if f.statusErrAfterSend && f.sendCount > 0 {
		return UIStatus{}, errors.New("fake status failure after send")
	}
	if f.sendCount == 0 {
		if f.busyPolls > 0 {
			f.busyPolls--
			f.st.Busy = true
		} else {
			f.st.Busy = f.idleBusy
		}
	}
	if f.sendCount > 0 && f.st.Busy {
		if f.alwaysBusy || f.busyPolls > 0 {
			if !f.alwaysBusy {
				f.busyPolls--
			}
		} else {
			f.st.Busy = false
			if f.stopWithoutReply {
				f.st.Send = true
			} else {
				f.st.CopyCount++
			}
		}
	}
	return f.st, nil
}

func (f *fakeDriver) RestoreNoActivate(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("restore_noactivate")
	if f.restoreErr != nil {
		return false, f.restoreErr
	}
	wasIconic := f.st.Iconic
	if wasIconic {
		f.restores++
		f.st.Iconic = false
	}
	return wasIconic, nil
}

func (f *fakeDriver) Minimize(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("minimize")
	f.minimizes++
	f.st.Iconic = true
	return nil
}

func (f *fakeDriver) NewChat(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("new_chat")
	if f.newChatErr != nil {
		return f.newChatErr
	}
	f.newChats++
	f.st.NewChatPage = true
	f.st.HasComposer = true
	f.st.Busy = false
	f.st.Send = false
	f.st.CopyCount = 0
	f.st.ModeChatOn = true
	f.st.ModeTaskOn = false
	f.st.FolderAttached = false
	f.st.FolderChip = ""
	f.st.ComposerValue = ""
	return nil
}

func (f *fakeDriver) SelectMode(ctx context.Context, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("select_mode:" + mode)
	if f.modeErr != nil {
		return f.modeErr
	}
	f.modes = append(f.modes, mode)
	switch mode {
	case "task":
		f.st.ModeTaskOn = true
		f.st.ModeChatOn = false
	case "chat":
		f.st.ModeChatOn = true
		f.st.ModeTaskOn = false
		f.st.FolderAttached = false
		f.st.FolderChip = ""
	}
	return nil
}

func (f *fakeDriver) SelectModel(ctx context.Context, model string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("select_model:" + model)
	if f.modelErr != nil {
		return f.modelErr
	}
	f.models = append(f.models, model)
	f.st.ModelLabel = model
	return nil
}

func (f *fakeDriver) OpenFolderMenu(ctx context.Context) (FolderMenu, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("folder_menu")
	if f.openMenuErr != nil {
		return FolderMenu{}, f.openMenuErr
	}
	return f.folderMenu, nil
}

func (f *fakeDriver) ChooseFolder(ctx context.Context, path string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("folder_choose:" + path)
	if f.chooseErr != nil {
		return false, f.chooseErr
	}
	f.foldersChosen = append(f.foldersChosen, path)
	if !f.choosePicked {
		return false, nil
	}
	f.st.FolderAttached = true
	f.st.FolderChip = filepath.Base(path)
	return true, nil
}

func (f *fakeDriver) AddFolder(ctx context.Context, path string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("folder_add:" + path)
	if f.addErr != nil {
		return false, f.addErr
	}
	f.foldersAdded = append(f.foldersAdded, path)
	if !f.addAttached {
		return false, nil
	}
	f.st.FolderAttached = true
	f.st.FolderChip = filepath.Base(path)
	return true, nil
}

func (f *fakeDriver) SetComposer(ctx context.Context, text string) (ComposerResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("composer_set")
	if f.composerErr != nil {
		return ComposerResult{}, f.composerErr
	}
	f.composerTexts = append(f.composerTexts, text)
	if f.composerResult != nil {
		return *f.composerResult, nil
	}
	f.st.ComposerValue = text
	f.st.Send = true
	return ComposerResult{Matched: true, Send: true}, nil
}

func (f *fakeDriver) Send(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("send")
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sendCount++
	f.st.Busy = true
	f.st.Send = false
	f.st.NewChatPage = false
	f.st.ComposerValue = ""
	if f.busyPolls == 0 && !f.alwaysBusy {
		f.busyPolls = 1
	}
	select {
	case f.sentCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakeDriver) Stop(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("stop")
	if f.stopErr != nil {
		return false, f.stopErr
	}
	f.stopCalls++
	if f.st.Busy {
		f.st.Busy = false
	}
	return true, nil
}

func (f *fakeDriver) CopyLatest(ctx context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("copy_latest")
	f.copyCalls++
	if f.copyEmptyFirst > 0 {
		f.copyEmptyFirst--
		return f.st.CopyCount, nil
	}
	if f.replyText != "" {
		f.clipboard = f.replyText
		f.hasClipboard = true
	}
	if f.copyHook != nil {
		f.copyHook()
	}
	return f.st.CopyCount, nil
}

func (f *fakeDriver) FallbackReplyText(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("reply_text")
	return f.fallbackText, nil
}

func (f *fakeDriver) ClipboardGet(ctx context.Context) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboard, f.hasClipboard, nil
}

func (f *fakeDriver) ClipboardSet(ctx context.Context, text string) error {
	// Mirror the sidecar: a cancelled context fails the call, and empty text
	// clears the clipboard rather than leaving an empty text entry.
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clipboard = text
	f.hasClipboard = text != ""
	return nil
}

func (f *fakeDriver) clipboardState() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clipboard, f.hasClipboard
}

func (f *fakeDriver) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("close")
	return nil
}

func (f *fakeDriver) sentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCount
}

func (f *fakeDriver) setPanicStatus(v bool) {
	f.mu.Lock()
	f.panicStatus = v
	f.mu.Unlock()
}

func (f *fakeDriver) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopCalls
}

func (f *fakeDriver) newChatCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newChats
}

func (f *fakeDriver) snapshot() UIStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st
}

func (f *fakeDriver) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeDriver) hasCall(prefix string) bool {
	for _, c := range f.callList() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func testConfig() Config {
	return Config{
		Mode:              "task",
		NewChat:           true,
		WaitIdle:          2 * time.Second,
		TurnTimeout:       5 * time.Second,
		MinimizeAfterTurn: true,
		PollInterval:      2 * time.Millisecond,
		ClipboardWait:     30 * time.Millisecond,
		LaunchGemini:      false,
	}
}
