package guiapp

import (
	"errors"
	"sync"
)

// skydiveInjectGate is the one desktop-injection lock. A click, type, observe,
// find, or script holds it until that function returns, including the settle
// and the refresh. The same goroutine may enter again: computer_script calls
// computer_click on the goroutine that already holds the lock, and the inner
// return must not drop the script's hold.
//
// The lock is not held across a Skydive model call. beginChat covers that
// gap for callers that ask the screen gate. Callers that already passed an
// earlier check take this lock and ask again immediately before SendInput.
type skydiveInjectGate struct {
	mu     sync.Mutex
	wait   sync.Cond
	holder uint64
	depth  int
}

func newSkydiveInjectGate() *skydiveInjectGate {
	g := &skydiveInjectGate{}
	g.wait.L = &g.mu
	return g
}

var skydiveInject = newSkydiveInjectGate()

func skydiveInjectEnter() {
	id := computerUseGoroutineID()
	skydiveInject.mu.Lock()
	defer skydiveInject.mu.Unlock()
	for skydiveInject.depth > 0 && (id == 0 || skydiveInject.holder != id) {
		skydiveInject.wait.Wait()
	}
	if skydiveInject.depth == 0 {
		skydiveInject.holder = id
	}
	skydiveInject.depth++
}

func skydiveInjectLeave() {
	id := computerUseGoroutineID()
	skydiveInject.mu.Lock()
	defer skydiveInject.mu.Unlock()
	if skydiveInject.depth == 0 {
		return
	}
	if id != 0 && skydiveInject.holder != id {
		return
	}
	skydiveInject.depth--
	if skydiveInject.depth == 0 {
		skydiveInject.holder = 0
		skydiveInject.wait.Broadcast()
	}
}

func skydiveChatBusy() string {
	if desktopScreenInputGate.chatActive() {
		return screenOccupantChatBusy
	}
	return ""
}

// skydiveScreenBusy reports any screen occupation, including an MBot that
// holds the screen. A wake waits for the gate instead of retrying in a loop.
func skydiveScreenBusy() bool {
	return desktopScreenInputGate.chatActive() || desktopScreenInputGate.mbotOccupant() != ""
}

// skydiveBeforeDesktopInject is the last check before a bot or desktop-env
// SendInput. The entry check can pass, then a Skydive wake calls beginChat
// during the model call. This recheck runs after the inject lock is taken.
func skydiveBeforeDesktopInject(fn func() error) error {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if msg := skydiveChatBusy(); msg != "" {
		return errors.New(msg)
	}
	if fn == nil {
		return nil
	}
	return fn()
}

func skydiveBeforeGUIInject(fn func() string) string {
	skydiveInjectEnter()
	defer skydiveInjectLeave()
	if msg := skydiveChatBusy(); msg != "" {
		return msg
	}
	if fn == nil {
		return ""
	}
	return fn()
}
