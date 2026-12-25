package guiapp

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
)

const warmACPIdleTTL = 5 * time.Minute

type warmACPKey struct {
	command string
	args    string
	cwd     string
}

type warmACPClient struct {
	mu       sync.Mutex
	key      warmACPKey
	proc     *localACPProcess
	client   *acpagent.Client
	lastUsed time.Time
	alive    bool
}

var (
	warmACPPoolMu sync.Mutex
	warmACPPool   = map[warmACPKey]*warmACPClient{}
)

func makeWarmACPKey(command string, args []string, cwd string) warmACPKey {
	return warmACPKey{
		command: strings.TrimSpace(command),
		args:    strings.Join(args, "\x00"),
		cwd:     strings.TrimSpace(cwd),
	}
}

func acquireWarmACPClient(ctx context.Context, command string, args []string, cwd string) (entry *warmACPClient, reused bool, initDur time.Duration, err error) {
	key := makeWarmACPKey(command, args, cwd)

	warmACPPoolMu.Lock()
	entry = warmACPPool[key]
	if entry == nil {
		entry = &warmACPClient{key: key}
		warmACPPool[key] = entry
	}
	warmACPPoolMu.Unlock()

	entry.mu.Lock()
	if entry.alive && entry.client != nil && entry.proc != nil {
		select {
		case <-entry.client.Done():
			entry.closeLocked()
		default:
			if time.Since(entry.lastUsed) <= warmACPIdleTTL {
				entry.lastUsed = time.Now()
				return entry, true, 0, nil
			}
			entry.closeLocked()
		}
	}

	t0 := time.Now()
	proc, err := startLocalACPAgentProcess(command, args, cwd, nil)
	if err != nil {
		entry.mu.Unlock()
		return nil, false, 0, err
	}
	client := acpagent.NewClient(proc.stdout, proc.stdin)
	initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = client.Initialize(initCtx, acpagent.InitializeParams{
		ProtocolVersion:    acpagent.ProtocolVersion,
		ClientCapabilities: map[string]any{},
		ClientInfo:         acpagent.ImplementationInfo{Name: "maclaw", Title: "MaClaw", Version: "1"},
	})
	initCancel()
	if err != nil {
		stderr := proc.stderrText()
		_ = client.Close()
		proc.Close()
		entry.mu.Unlock()
		return nil, false, time.Since(t0), wrapACPTurnError("ACP initialize 失败", err, stderr)
	}
	entry.proc = proc
	entry.client = client
	entry.alive = true
	entry.lastUsed = time.Now()
	return entry, false, time.Since(t0), nil
}

func (e *warmACPClient) release(healthy bool) {
	if healthy {
		e.lastUsed = time.Now()
	} else {
		e.closeLocked()
	}
	e.mu.Unlock()
}

func (e *warmACPClient) closeLocked() {
	if e.client != nil {
		_ = e.client.Close()
		e.client = nil
	}
	if e.proc != nil {
		e.proc.Close()
		e.proc = nil
	}
	e.alive = false
}

func (e *warmACPClient) stderrText() string {
	if e.proc == nil {
		return ""
	}
	return e.proc.stderrText()
}
