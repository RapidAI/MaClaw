package remote

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshPreviewMaxLines is the in-memory ring size for PTY preview text.
// Older lines are dropped from the front; absolute line indices stay stable via droppedLines.
//
// Why 20000: the durable-runtime recovery probe (agentservice) frames its
// read-only git status between markers inside this same ring. If a probe's
// git status output exceeds the ring, the begin marker is evicted before the
// frame completes and the probe fails closed (TaskBlocked) on an otherwise
// healthy workspace. 20000 lines keeps realistic monorepo status frames
// intact; preview consumers are tail-based (PreviewTail) so retention growth
// is invisible to them.
const sshPreviewMaxLines = 20000

// SSHManagedSession 是 SSHSessionManager 管理的单个 SSH 会话。
type SSHManagedSession struct {
	mu           sync.Mutex
	ID           string
	Spec         SSHSessionSpec
	Status       SessionStatus
	Summary      SSHSessionSummary
	Handle       *SSHPTYSession
	PreviewLines []string
	// droppedLines counts lines discarded from the front of PreviewLines so that
	// LineCount/NewLinesSince/WaitForOutput can use stable absolute indices even
	// after the ring buffer trims (fixes EXIT missed after long dumps).
	droppedLines int
	// pendingLine 缓存跨 chunk 的不完整行，避免半行被当成完整行导致
	// prompt/EXIT 检测失败、行号错乱。
	pendingLine string
	// structuredPromptSeen 记录本会话是否展示过带结构的 prompt（user@host、
	// 家目录或绝对路径）。登录横幅里的 prompt 是会话自己的；命令自己的输出
	// 不是，所以写过命令之后不再学。
	structuredPromptSeen bool
	// commandWritten 记录本会话是否已经写入过命令。
	commandWritten bool
	CreatedAt      time.Time
	ExitCode       *int
	LastOutputAt   time.Time
	// OwnerID is the conversation principal that opened this session.
	// It is copied from SSHSessionSpec at create and does not change when
	// the PTY reconnects. Another principal's session is a different session.
	OwnerID string

	// consecutiveExecFailures 记录连续 exec 失败次数（无输出或错误）。
	// 达到阈值时上层应自动关闭并重建会话，避免 LLM 在死会话上无限重试。
	consecutiveExecFailures int

	// reconnectMu is the single replacement of this session's PTY.
	// Take it around the dial, and never while holding mu. The admit flight
	// is a different lock: exec can reconnect while a connect holds that flight.
	reconnectMu sync.Mutex
}

// PreviewTail 返回最后 n 行预览输出。
func (s *SSHManagedSession) PreviewTail(n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 || len(s.PreviewLines) == 0 {
		return nil
	}
	start := 0
	if len(s.PreviewLines) > n {
		start = len(s.PreviewLines) - n
	}
	out := make([]string, len(s.PreviewLines)-start)
	copy(out, s.PreviewLines[start:])
	return out
}

// LineCount 返回逻辑行总数（含已从环形缓冲丢弃的前缀），供 WaitForOutput 做绝对 afterLine。
func (s *SSHManagedSession) LineCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.droppedLines + len(s.PreviewLines)
}

func (s *SSHManagedSession) outputCursor() (lineCount int, pending string) {
	if s == nil {
		return 0, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.droppedLines + len(s.PreviewLines), s.pendingLine
}

// NewLinesSince 返回从绝对行号 afterLine 开始仍保留在缓冲中的新行。
// 若 afterLine 指向已被 ring 丢弃的区域，则从缓冲起点返回（尽力而为）。
func (s *SSHManagedSession) NewLinesSince(afterLine int) ([]string, SessionStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := afterLine - s.droppedLines
	if start < 0 {
		start = 0
	}
	if start > len(s.PreviewLines) {
		return nil, s.Status
	}
	if start == len(s.PreviewLines) {
		return nil, s.Status
	}
	lines := make([]string, len(s.PreviewLines)-start)
	copy(lines, s.PreviewLines[start:])
	return lines, s.Status
}

// trimPreviewLocked drops oldest preview lines when over cap. Caller must hold s.mu.
func (s *SSHManagedSession) trimPreviewLocked() {
	if len(s.PreviewLines) <= sshPreviewMaxLines {
		return
	}
	drop := len(s.PreviewLines) - sshPreviewMaxLines
	copy(s.PreviewLines, s.PreviewLines[drop:])
	clear(s.PreviewLines[sshPreviewMaxLines:])
	s.PreviewLines = s.PreviewLines[:sshPreviewMaxLines]
	s.droppedLines += drop
}

// GetSummary 返回会话摘要的副本。
func (s *SSHManagedSession) GetSummary() SSHSessionSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Summary
}

// HostKeyFingerprint is the pin recorded for this session's handshake.
// Reconnect keeps the session, so the pin stays with it.
func (s *SSHManagedSession) HostKeyFingerprint() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.Spec.HostConfig.HostKeyFingerprint)
}

// PTY is the current shell. Reconnect replaces it, so callers must not keep
// a handle read outside this lock and then close it.
func (s *SSHManagedSession) PTY() *SSHPTYSession {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Handle
}

// HostConfig is a copy of the handshake configuration, including the pin.
func (s *SSHManagedSession) HostConfig() SSHHostConfig {
	if s == nil {
		return SSHHostConfig{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Spec.HostConfig
}

// SSHSessionManager 管理所有 SSH 远程会话的生命周期。
// 复用 SSHPool 做连接管理，对上层暴露与 TUISessionManager 一致的接口模式。
type SSHSessionManager struct {
	mu       sync.RWMutex
	sessions map[string]*SSHManagedSession
	// admits serializes connect for one owner and every identity admission
	// can reuse: the endpoint, and every non-empty label, including a label
	// whose text equals the host id. One flight is stored under each of those keys.
	admits   map[string]*sshAdmitFlight
	pool     *SSHPool
	onUpdate func(sessionID string)
	counter  int
}

// sshAdmitFlight is one connect currently deciding or dialing.
type sshAdmitFlight struct {
	done chan struct{}
}

// NewSSHSessionManager 创建 SSH 会话管理器。
func NewSSHSessionManager(pool *SSHPool) *SSHSessionManager {
	if pool == nil {
		pool = NewSSHPool()
	}
	return &SSHSessionManager{
		sessions: make(map[string]*SSHManagedSession),
		admits:   make(map[string]*sshAdmitFlight),
		pool:     pool,
	}
}

// sshAdmitKeys are the identities SelectReusableSSHSession can treat as one
// session. The host id is always one. A non-empty label is the other, including
// when that label text equals the host id: Select still matches another
// session whose configured label is that text. The display fallback is decided
// from the stored summary, where a label copied from the host id is not a
// configured label. Keys are sorted so the set is stable. Different owners
// stay different keys. The caller acquires every key or none of them.
func sshAdmitKeys(ownerID, hostID, label string) []string {
	owner := strings.TrimSpace(ownerID)
	host := strings.TrimSpace(hostID)
	label = strings.TrimSpace(label)
	keys := []string{"host\n" + owner + "\n" + host}
	if label != "" {
		keys = append(keys, "label\n"+owner+"\n"+label)
	}
	sort.Strings(keys)
	return keys
}

func mergeAdmitKeys(parts ...[]string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, part := range parts {
		for _, key := range part {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// connectAdmitKeys is the request plus the open session that request would
// attach. A host-only connect and a label connect name that same PTY, so both
// have to take its host id and its configured label or they reconnect it twice.
// The pin and capture are the same ones AttachOpenSession will use; a wider
// match would lock a different session and leave the real one unlocked.
// Call it without holding m.mu: it lists sessions itself.
func (m *SSHSessionManager) connectAdmitKeys(ownerID, hostID, label, requestedPin string, capture bool) []string {
	keys := sshAdmitKeys(ownerID, hostID, label)
	if m == nil {
		return keys
	}
	existing := SelectReusableSSHSession(m.List(), hostID, label, ownerID, requestedPin, capture)
	if existing == nil {
		return keys
	}
	summary := existing.GetSummary()
	return mergeAdmitKeys(keys, sshAdmitKeys(ownerID, summary.HostID, configuredSSHLabel(summary)))
}

// DoExclusiveConnect runs fn alone for this owner and for every identity that
// would attach the same open session. Another connect that shares any of those
// keys waits, then decides again, so it sees the session this call published
// instead of opening a second PTY. Keys are chosen again after each wait.
// No key is held while waiting. fn must not call DoExclusiveConnect for an
// overlapping key: that waits on itself.
func (m *SSHSessionManager) DoExclusiveConnect(ownerID, hostID, label, requestedPin string, capture bool, fn func()) {
	if m == nil {
		if fn != nil {
			fn()
		}
		return
	}
	if fn == nil {
		return
	}
	for {
		keys := m.connectAdmitKeys(ownerID, hostID, label, requestedPin, capture)
		m.mu.Lock()
		if m.admits == nil {
			m.admits = make(map[string]*sshAdmitFlight)
		}
		var wait <-chan struct{}
		for _, key := range keys {
			if flight, ok := m.admits[key]; ok && flight != nil {
				wait = flight.done
				break
			}
		}
		if wait != nil {
			m.mu.Unlock()
			<-wait
			continue
		}
		flight := &sshAdmitFlight{done: make(chan struct{})}
		for _, key := range keys {
			m.admits[key] = flight
		}
		m.mu.Unlock()
		func() {
			defer func() {
				m.mu.Lock()
				for _, key := range keys {
					if current := m.admits[key]; current == flight {
						delete(m.admits, key)
					}
				}
				m.mu.Unlock()
				close(flight.done)
			}()
			fn()
		}()
		return
	}
}

// AttachOpenSession is the connect decision for a session that already
// exists. An open session whose PTY is alive is that shell. A terminal
// session, or a PTY whose transport is dead, is a new shell on the same id:
// the SSH connection stays in the pool when it is still usable. A failed
// replacement retires the session and reports RetiredID, the retired
// session's HostConfig, and the error that retired it: the replacement
// attempted the endpoint with those stored credentials, so the caller must
// report that error (and hint at those credentials) rather than dial again —
// a second dial with the same credentials would fail the same way and
// count as a second authentication failure against the server. The next
// connect, with the record gone, dials fresh with the caller's credentials.
// A nil session with a nil error is the only signal that the caller may
// dial. Call it from DoExclusiveConnect so two connects cannot both replace
// or both dial.
func (m *SSHSessionManager) AttachOpenSession(hostID, label, ownerID, requestedPin string, capture bool) (session *SSHManagedSession, reconnected bool, retiredID string, retiredCfg SSHHostConfig, reconnectErr error) {
	if m == nil {
		return nil, false, "", SSHHostConfig{}, nil
	}
	existing := SelectReusableSSHSession(m.List(), hostID, label, ownerID, requestedPin, capture)
	if existing == nil {
		return nil, false, "", SSHHostConfig{}, nil
	}
	summary := existing.GetSummary()
	handle := existing.PTY()
	// TransportLive waits on the keepalive and requires a positive answer:
	// attaching a half-open session would leave the caller on a transport
	// that cannot take its commands. The shell can exit during that wait,
	// so the open handle that was probed has to still be the current shell.
	if SessionStatus(summary.Status).IsOpen() && handle != nil && handle.TransportLive() &&
		SessionStatus(existing.GetSummary().Status).IsOpen() && existing.PTY() == handle {
		return existing, false, "", SSHHostConfig{}, nil
	}
	if err := m.ReconnectByID(existing.ID); err == nil {
		return existing, true, "", SSHHostConfig{}, nil
	} else {
		retiredCfg = existing.HostConfig()
		m.RemoveSession(existing.ID)
		return nil, false, existing.ID, retiredCfg, err
	}
}

// SetOnUpdate 设置会话状态变更回调。
func (m *SSHSessionManager) SetOnUpdate(fn func(sessionID string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

// Pool 返回底层连接池（供外部查看连接状态）。
func (m *SSHSessionManager) Pool() *SSHPool { return m.pool }

// Create 创建并启动一个新的 SSH 交互会话。
func (m *SSHSessionManager) Create(spec SSHSessionSpec) (*SSHManagedSession, error) {
	// 从连接池获取连接。OpenSSH 别名在这里解析成真实地址和跳板，会话 ID 用解析后的主机。
	client, resolvedHostConfig, err := m.pool.AcquireResolved(spec.HostConfig)
	if err != nil {
		return nil, fmt.Errorf("acquire ssh connection: %w", err)
	}
	// Host-key capture is resolved before the PTY starts, so the session's
	// identity, lifecycle release and every later reconnect share one pin.
	spec.HostConfig = resolvedHostConfig
	hostID := spec.HostConfig.SSHHostID()

	// 创建 PTY 会话
	ptySession := NewSSHPTYSession(client, hostID)
	if err := ptySession.Start(spec); err != nil {
		startErr := err
		m.pool.Release(spec.HostConfig, client)
		// Acquire does not probe a client another session still holds.
		// A failed shell on that client would be handed out on every later
		// Create. Replace it once. A client this call just dialed is already
		// gone with the release above, so its failure is the result.
		if m.pool.holdsClient(spec.HostConfig, client) {
			var dialErr error
			client, dialErr = m.pool.Reconnect(spec.HostConfig)
			if dialErr != nil {
				return nil, fmt.Errorf("start ssh pty: %w", startErr)
			}
			hostID = spec.HostConfig.SSHHostID()
			ptySession = NewSSHPTYSession(client, hostID)
			if err = ptySession.Start(spec); err != nil {
				m.pool.Release(spec.HostConfig, client)
				return nil, fmt.Errorf("start ssh pty: %w", err)
			}
		} else {
			return nil, fmt.Errorf("start ssh pty: %w", startErr)
		}
	}

	now := time.Now()
	m.mu.Lock()
	m.counter++
	sessionID := spec.SessionID
	if sessionID == "" {
		sessionID = fmt.Sprintf("ssh_%s_%d", hostID, m.counter)
	}
	m.mu.Unlock()

	label := spec.HostConfig.Label
	if label == "" {
		label = hostID
	}
	spec.OwnerID = strings.TrimSpace(spec.OwnerID)

	session := &SSHManagedSession{
		ID:      sessionID,
		Spec:    spec,
		OwnerID: spec.OwnerID,
		Status:  SessionRunning,
		Summary: SSHSessionSummary{
			SessionID: sessionID,
			HostID:    hostID,
			HostLabel: label,
			Status:    string(SessionRunning),
			UpdatedAt: now.Unix(),
		},
		Handle:    ptySession,
		CreatedAt: now,
	}

	m.mu.Lock()
	m.sessions[sessionID] = session
	m.mu.Unlock()

	go m.runOutputLoop(session, ptySession)
	go m.runExitLoop(session, ptySession)

	return session, nil
}

// Get 获取会话。
func (m *SSHSessionManager) Get(sessionID string) (*SSHManagedSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[sessionID]
	return s, ok
}

// List 列出所有 SSH 会话。
func (m *SSHSessionManager) List() []*SSHManagedSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]*SSHManagedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		result = append(result, s)
	}
	return result
}

// NoteHeldSession records a session this process already holds so catalog
// and exec-wash reads see it through List. It does not dial and does not
// start the output loops. Production connect uses Create.
func (m *SSHSessionManager) NoteHeldSession(session *SSHManagedSession) {
	if m == nil || session == nil || strings.TrimSpace(session.ID) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions == nil {
		m.sessions = make(map[string]*SSHManagedSession)
	}
	m.sessions[session.ID] = session
}

// WriteInput 向 SSH 会话写入命令。
func (m *SSHSessionManager) WriteInput(sessionID, text string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("ssh session %s not found", sessionID)
	}
	// 从这里开始，形状像 prompt 的行就可能是命令自己的输出。
	s.markCommandWritten()
	h := s.PTY()
	if h == nil {
		return fmt.Errorf("ssh session %s has no handle", sessionID)
	}
	return h.Write([]byte(text + "\n"))
}

// WriteInputChecked 向 SSH 会话写入命令，写入前检查连接存活。
// 如果连接已断，尝试自动重连。返回是否发生了重连。
//
// 对半开连接：Write 可能“成功”但数据到不了远端。若会话已空闲较久，
// 先做正向探测，不能应答的连接重连后再写，降低“命令发出却无输出”的假象。
func (m *SSHSessionManager) WriteInputChecked(sessionID, text string) (reconnected bool, err error) {
	s, ok := m.Get(sessionID)
	if !ok {
		return false, fmt.Errorf("ssh session %s not found", sessionID)
	}
	// 从这里开始，形状像 prompt 的行就可能是命令自己的输出。
	s.markCommandWritten()
	h := s.PTY()
	if h == nil {
		return false, fmt.Errorf("ssh session %s has no handle", sessionID)
	}

	// 空闲超过 45s 的会话：写前探测，避免半开 TCP 静默吞命令。
	// TransportLive 要求正向应答：一个在途未决的 keepalive 对“马上要写”
	// 的调用者不算活着，写进去就是写进一条将死的连接。
	s.mu.Lock()
	idle := time.Since(s.LastOutputAt)
	if s.LastOutputAt.IsZero() {
		idle = time.Since(s.CreatedAt)
	}
	s.mu.Unlock()
	if idle > 45*time.Second && !h.TransportLive() {
		if err := m.reconnectSession(s); err != nil {
			return false, fmt.Errorf("空闲会话探测失败且自动重连失败: %w", err)
		}
		return writeAfterReconnect(s, text)
	}

	// 先尝试直接写入
	writeErr := h.Write([]byte(text + "\n"))
	if writeErr == nil {
		return false, nil
	}

	// 写入失败，检查连接是否还能应答
	if h.TransportLive() {
		return false, writeErr
	}

	// 连接已断，尝试重连
	if err := m.reconnectSession(s); err != nil {
		return false, fmt.Errorf("自动重连失败: %w (原始错误: %v)", err, writeErr)
	}
	return writeAfterReconnect(s, text)
}

// writeAfterReconnect writes to the session's current handle after a
// reconnect swapped it. The caller reports reconnected=true either way.
func writeAfterReconnect(s *SSHManagedSession, text string) (bool, error) {
	h := s.PTY()
	if h == nil {
		return true, fmt.Errorf("重连后无可用会话句柄")
	}
	if err := h.Write([]byte(text + "\n")); err != nil {
		return true, fmt.Errorf("重连后写入失败: %w", err)
	}
	return true, nil
}

// reconnectSession 对已断开的会话执行重连：重新建立 SSH 连接和 PTY 会话。
// One session has one replacement. A caller that arrives while another
// replacement is dialing waits, then keeps that PTY when it is alive.
func (m *SSHSessionManager) reconnectSession(s *SSHManagedSession) error {
	if s == nil {
		return fmt.Errorf("ssh session is nil")
	}
	s.reconnectMu.Lock()
	defer s.reconnectMu.Unlock()

	s.mu.Lock()
	spec := s.Spec
	oldHandle := s.Handle
	status := s.Status
	s.mu.Unlock()
	// A live shell is the open session. The probe waits, and the shell can
	// exit during it; reuse the handle only when it is still that open shell.
	// A terminal status means that shell has ended even when the SSH
	// connection is still up, so it is replaced.
	if status.IsOpen() && oldHandle != nil && oldHandle.IsAlive() {
		s.mu.Lock()
		still := s.Status.IsOpen() && s.Handle == oldHandle
		s.mu.Unlock()
		if still {
			return nil
		}
	}

	spec.HostConfig.Defaults()
	oldCfg := spec.HostConfig
	var oldClient *ssh.Client
	transportDead := false
	if oldHandle != nil {
		transportDead = oldHandle.ObservedTransportFailure()
		oldClient = oldHandle.SSHClient()
		// A pooled client survives this shell and acquireReferenced hands it
		// back without probing. A client that cannot answer a keepalive in
		// sshProbeWait — dead, half-open, or parked behind a stuck request —
		// would then stall ptySession.Start on its globalSentMu until the
		// pool keepalive kills it (~30-60s). Close it first: that unblocks
		// every queued request, including this handle's own Close below.
		if !transportDead && oldClient != nil && !sshClientTransportLive(oldClient) {
			transportDead = true
			_ = oldClient.Close()
		}
		_ = oldHandle.Close()
	}

	// The pooled connection outlives one shell. Reuse it unless this handle
	// already recorded a transport failure; that client cannot host a PTY.
	var client *ssh.Client
	var err error
	if transportDead {
		client, err = m.pool.Reconnect(oldCfg)
	} else {
		var resolved SSHHostConfig
		client, resolved, err = m.pool.AcquireResolved(spec.HostConfig)
		if err == nil {
			spec.HostConfig = resolved
		}
	}
	if err != nil {
		return err
	}

	hostID := spec.HostConfig.SSHHostID()
	ptySession := NewSSHPTYSession(client, hostID)
	err = ptySession.Start(spec)
	// Acquire does not probe a client this session still holds, so a failed
	// shell on that same client would be handed out on every later call.
	// Drop both refs and dial one replacement. A client this call just dialed
	// is already that replacement: its start failure is the result. A pooled
	// client borrowed with no old handle to compare against gets the same
	// treatment when it cannot answer a keepalive.
	if err != nil && !transportDead {
		retry := false
		if oldClient == client {
			retry = true
			m.pool.Release(spec.HostConfig, client)
			m.pool.Release(spec.HostConfig, oldClient)
			// Both refs on that client are already gone.
			oldClient = nil
		} else if !sshClientTransportLive(client) {
			retry = true
			m.pool.Release(spec.HostConfig, client)
			// oldClient still holds the session's ref; the shared tail
			// releases it under oldCfg.
		}
		if retry {
			client, err = m.pool.Reconnect(spec.HostConfig)
			if err != nil {
				if oldClient != nil {
					m.pool.Release(oldCfg, oldClient)
				}
				return err
			}
			ptySession = NewSSHPTYSession(client, hostID)
			err = ptySession.Start(spec)
		}
	}
	if err != nil {
		m.pool.Release(spec.HostConfig, client)
		if oldClient != nil && oldClient != client {
			m.pool.Release(oldCfg, oldClient)
		}
		return fmt.Errorf("restart ssh pty: %w", err)
	}
	if oldClient == client {
		// Acquire counted a second ref on the connection this session held.
		m.pool.Release(spec.HostConfig, client)
	} else if oldClient != nil {
		m.pool.Release(oldCfg, oldClient)
	}

	s.mu.Lock()
	s.Spec = spec
	s.Handle = ptySession
	s.Status = SessionRunning
	s.Summary.Status = string(SessionRunning)
	s.Summary.UpdatedAt = time.Now().Unix()
	s.ExitCode = nil
	s.consecutiveExecFailures = 0
	// 清空旧输出，避免重连后行号错乱
	s.PreviewLines = s.PreviewLines[:0]
	s.droppedLines = 0
	s.pendingLine = ""
	s.mu.Unlock()

	go m.runOutputLoop(s, ptySession)
	go m.runExitLoop(s, ptySession)

	return nil
}

// ReconnectByID 通过会话 ID 执行重连。
// 适用于会话已处于 exited/error 状态时，由上层调用恢复会话。
func (m *SSHSessionManager) ReconnectByID(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("ssh session %s not found", sessionID)
	}
	return m.reconnectSession(s)
}

// InterruptByID sends Ctrl+C to the managed SSH PTY session.
func (m *SSHSessionManager) InterruptByID(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("ssh session %s not found", sessionID)
	}
	h := s.PTY()
	if h == nil {
		return fmt.Errorf("ssh session %s has no handle", sessionID)
	}
	return h.Interrupt()
}

// CheckShellResponsive 验证 SSH 会话的 shell 是否真正可响应命令。
// 与 IsAlive() 不同：IsAlive 只检查 SSH 连接级别的心跳，
// CheckShellResponsive 实际发送一个 echo 命令并等待输出，
// 能检测到 shell 被 sqlite3/vim/less 等交互式程序锁住的情况，
// 以及 PTY stdout 管道断裂的情况。
//
// 如果 shell 无响应，会先发送 Ctrl+C 尝试中断当前命令，
// 然后再次检测。如果仍无响应，返回 false。
func (m *SSHSessionManager) CheckShellResponsive(sessionID string) bool {
	s, ok := m.Get(sessionID)
	if !ok {
		return false
	}
	h := s.PTY()
	if h == nil {
		return false
	}

	// 先检查连接级别是否存活
	if !h.IsAlive() {
		return false
	}

	marker := fmt.Sprintf("__mclw_%d__", time.Now().UnixNano()%1000000)

	// 第一次探测
	if m.probeShell(s, h, marker) {
		return true
	}

	// Shell 无响应，尝试发送 Ctrl+C 中断可能挂起的命令
	_ = h.Interrupt()
	time.Sleep(500 * time.Millisecond)
	if s.looksStuckInPager(0) {
		_ = h.Write([]byte("q"))
		time.Sleep(300 * time.Millisecond)
	}

	// 第二次探测
	return m.probeShell(s, h, marker)
}

// probeShell 发送一个带标记的 echo 命令并等待输出。
func (m *SSHSessionManager) probeShell(s *SSHManagedSession, h *SSHPTYSession, marker string) bool {
	probe := fmt.Sprintf("echo %s", marker)
	linesBefore := s.LineCount()
	if err := h.Write([]byte(probe + "\n")); err != nil {
		return false
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		newLines, _ := s.NewLinesSince(linesBefore)
		for _, line := range newLines {
			if strings.Contains(line, marker) {
				return true
			}
		}
	}
	return false
}

// RecordExecSuccess 记录一次成功的 exec 操作，重置连续失败计数。
func (m *SSHSessionManager) RecordExecSuccess(sessionID string) {
	s, ok := m.Get(sessionID)
	if !ok {
		return
	}
	s.mu.Lock()
	s.consecutiveExecFailures = 0
	s.mu.Unlock()
}

// RecordExecFailure 记录一次失败的 exec 操作。
// 返回当前连续失败次数。上层可据此决定是否自动重建会话。
func (m *SSHSessionManager) RecordExecFailure(sessionID string) int {
	s, ok := m.Get(sessionID)
	if !ok {
		return 0
	}
	s.mu.Lock()
	s.consecutiveExecFailures++
	count := s.consecutiveExecFailures
	s.mu.Unlock()
	return count
}

// WaitForOutput 等待命令输出完成。
//
// 完成检测机制（Prompt/Marker-Driven Completion Detection）：
//
// 核心原理：命令执行完毕后，shell 会打印新的 prompt（如 root@server:~# ），
// 或 instrumented 命令会打印 EXIT: N 标记。这两者是确定性完成信号。
//
// 检测优先级：
//  1. 会话退出（SessionExited/SessionError）→ 立即返回
//  2. EXIT: 标记出现在【本命令 afterLine 之后的新输出】→ 收尾后返回
//  3. Shell prompt 出现在新输出最后一行 → 收尾后返回
//
// 重要：
//   - 绝不能在未见 prompt/EXIT 时仅凭短时沉默判定完成（会导致命令踩踏）。
//   - 完成信号只扫描 afterLine 之后的行，避免上一命令残留的 EXIT/prompt 误触发。
//   - 热路径只读尾部行，不每轮复制全部新输出。
//
// maxWait 是最大等待时间上限。超时后发送 Ctrl+C 防止 shell 被锁住。
func (m *SSHSessionManager) WaitForOutput(sessionID string, afterLine int, maxWait time.Duration) ([]string, SessionStatus) {
	return m.WaitForOutputContext(context.Background(), sessionID, afterLine, maxWait)
}

// WaitForOutputContext is the cancellation-aware form of WaitForOutput. It
// returns the lines observed so far when ctx ends and deliberately does not
// interrupt the shared SSH session: a caller that owns an exclusive command
// may decide to send Ctrl+C, while a read-only child cancellation must never
// disrupt another host operation attached to the same session.
func (m *SSHSessionManager) WaitForOutputContext(ctx context.Context, sessionID string, afterLine int, maxWait time.Duration) ([]string, SessionStatus) {
	s, ok := m.Get(sessionID)
	if !ok {
		return nil, SessionError
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if maxWait <= 0 {
		maxWait = 30 * time.Second
	}

	const pollInterval = 300 * time.Millisecond

	// EXIT 是 instrumented 命令的硬边界，收尾 1 轮（~300ms）即可。
	// prompt 后可能还有异步尾输出，多等 1 轮（共 ~600ms）。
	const (
		postExitStableThreshold   = 1
		postPromptStableThreshold = 2
		// pagerQuietThreshold 是分页器提示符（如 less 的 (END)/: 或 --More--）
		// 持续静默多少轮 poll（每轮 300ms，5 轮约 1.5s）后自动发 'q' 退出。
		pagerQuietThreshold  = 5
		maxPagerExitAttempts = 3
	)

	deadline := time.Now().Add(maxWait)
	stableCount := 0
	lastLineCount := afterLine
	_, lastPending := s.outputCursor()
	pagerQuietPolls := 0
	pagerExitAttempts := 0
	exitedByBreak := false
	sawExit := false
	sawPrompt := false
	firstIter := true

	// A deadline means this wait gave up. Interrupt the remote command so the
	// next command is not written into a shell that is still running it.
	// Cancellation is a different caller and must not send Ctrl+C. If the
	// prompt does not come back, say so: the shell is still busy.
	finishDeadline := func() ([]string, SessionStatus) {
		// The main loop ignores a lone prompt line. If that line is already
		// the shell prompt, the command finished; do not interrupt it.
		//
		// The wait still records why it stopped. Without a notice this path
		// looked exactly like a command that finished, and "no notice" would
		// stop meaning "the wait saw a completion signal" — a deadline that
		// expired without an interrupt must not read as settled.
		if s.shellPromptReturnedSince(afterLine) {
			lines, status := s.NewLinesSince(afterLine)
			return append(lines, SSHWaitDeadlinePromptBackNotice), status
		}
		// Only a prompt that appears after Ctrl+C counts. A prompt-shaped
		// line or the same pending prompt the command already showed is not
		// the shell coming back.
		mark, pendingBefore := s.outputCursor()
		// A transport that cannot positively answer cannot take the
		// interrupt either; the write would park on its mutex behind a
		// stuck request until the pool keepalive closes the connection.
		h := s.PTY()
		transportLive := h != nil && h.TransportLive()
		if transportLive {
			_ = h.Interrupt()
			time.Sleep(500 * time.Millisecond)
		}
		lines, status := s.NewLinesSince(afterLine)
		recovered := s.PTY() != nil && s.promptAppearedAfter(mark, pendingBefore)
		// less/more 等分页器不响应 Ctrl+C 退出；若中断后仍停在分页器界面，
		// 补发 'q' 退出分页器，避免把分页器卡住误判成 shell 彻底失联。
		if !recovered && transportLive && s.PTY() == h && !h.ObservedTransportFailure() && s.looksStuckInPager(afterLine) {
			_ = h.Write([]byte("q"))
			time.Sleep(400 * time.Millisecond)
			lines, status = s.NewLinesSince(afterLine)
			recovered = s.PTY() != nil && s.promptAppearedAfter(mark, pendingBefore)
		}
		notice := SSHWaitTimeoutShellBusyNotice
		if recovered && len(lines) == 0 {
			notice = SSHWaitTimeoutInterruptedNoOutputNotice
		} else if recovered {
			notice = SSHWaitTimeoutInterruptedNotice
		}
		return append(lines, notice), status
	}

	for {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return finishDeadline()
			}
			lines, status := s.NewLinesSince(afterLine)
			return lines, status
		}
		if !firstIter {
			// 在 sleep 前检查 deadline，避免超时后仍多睡一轮
			if time.Now().After(deadline) {
				break
			}
			// 剩余时间不足一整轮 poll 时缩短 sleep
			remain := time.Until(deadline)
			sleepFor := pollInterval
			if remain < sleepFor {
				sleepFor = remain
			}
			if sleepFor > 0 {
				select {
				case <-ctx.Done():
					if errors.Is(ctx.Err(), context.DeadlineExceeded) {
						return finishDeadline()
					}
					lines, status := s.NewLinesSince(afterLine)
					return lines, status
				case <-time.After(sleepFor):
				}
			}
		}
		firstIter = false

		// 会话是否已退出
		s.mu.Lock()
		status := s.Status
		s.mu.Unlock()
		if status == SessionExited || status == SessionError {
			lines, st := s.NewLinesSince(afterLine)
			return lines, st
		}
		// A keepalive already finished with a transport error means no
		// output can arrive again, while the channel's own exit may lag the
		// full wait behind a half-open connection.
		if h := s.PTY(); h != nil && h.ObservedTransportFailure() {
			lines, _ := s.NewLinesSince(afterLine)
			return lines, SessionError
		}

		currentCount, pending := s.outputCursor()
		sig := s.completionSignalSince(afterLine)
		if sig.hasExit {
			sawExit = true
		}
		if sig.hasPrompt {
			sawPrompt = true
		}
		sawCompletion := sawExit || sawPrompt

		if currentCount > lastLineCount {
			stableCount = 0
			pagerQuietPolls = 0
			lastLineCount = currentCount
			lastPending = pending
			// 有新输出时不立刻返回，等稳定窗口收齐尾部（EXIT 后的 prompt 等）
			continue
		}

		if pending != lastPending {
			lastPending = pending
			pagerQuietPolls = 0
		} else if !sawCompletion && pagerExitAttempts < maxPagerExitAttempts && lineLooksLikePagerPrompt(pending, true) {
			pagerQuietPolls++
			if pagerQuietPolls >= pagerQuietThreshold {
				pagerQuietPolls = 0
				pagerExitAttempts++
				if h := s.PTY(); h != nil && h.TransportLive() {
					// Keepalive 往返期间若输出已变化（如命令刚好结束），不再误发 'q'。
					if curCount, curPending := s.outputCursor(); curCount == currentCount && curPending == pending && lineLooksLikePagerPrompt(curPending, true) {
						// 首次发 'q' 无噪退出正常 less/more；若仍在分页器（如误入 '/' 搜索态），
						// 后续先发 Ctrl+C 取消搜索再发 'q' 退出。
						if pagerExitAttempts == 1 {
							_ = h.Write([]byte("q"))
						} else {
							_ = h.Write([]byte{3, 'q'})
						}
					}
				}
			}
		}

		stableCount++
		if sawCompletion {
			need := postPromptStableThreshold
			if sawExit && !sawPrompt {
				need = postExitStableThreshold
			}
			if stableCount >= need {
				exitedByBreak = true
				break
			}
		}

		if time.Now().After(deadline) {
			break
		}
	}

	// 最终信号复查（覆盖最后一轮 sleep 期间到达的输出）
	finalSig := s.completionSignalSince(afterLine)
	sawFinalSignal := finalSig.hasExit || finalSig.hasPrompt

	// 超时：未见任何完成信号 → Ctrl+C 打断可能挂起的远端命令
	timedOut := !exitedByBreak && !sawExit && !sawPrompt && !sawFinalSignal
	if timedOut {
		return finishDeadline()
	}

	lines, status := s.NewLinesSince(afterLine)
	if !exitedByBreak {
		// The loop stopped because the deadline arrived, not because the
		// command finished: a completion signal was visible but the output
		// never settled, or the deadline simply won the race. No interrupt
		// was sent, so the wait records that too — same reasoning as the
		// deadline path above.
		lines = append(lines, SSHWaitDeadlinePromptBackNotice)
	}
	return lines, status
}

// completionSignal is a cheap snapshot of whether new output (after afterLine)
// contains an EXIT marker and/or a trailing shell prompt.
type completionSignal struct {
	hasExit   bool
	hasPrompt bool
	newLines  int
}

// shellPromptReturnedSince reports whether the newest output after afterLine
// is a shell prompt, including a single new line and an unfinished pending line.
func (s *SSHManagedSession) shellPromptReturnedSince(afterLine int) bool {
	if s == nil {
		return false
	}
	lines, _ := s.NewLinesSince(afterLine)
	if len(lines) > 0 && s.lineIsPrompt(lines[len(lines)-1]) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingLine != "" && s.lineIsPromptLocked(s.pendingLine)
}

// promptAppearedAfter reports a shell prompt that was not already on screen
// at the cursor. The same pending prompt the command had already drawn does
// not count.
func (s *SSHManagedSession) promptAppearedAfter(afterLine int, pendingBefore string) bool {
	if s == nil {
		return false
	}
	lines, _ := s.NewLinesSince(afterLine)
	if len(lines) > 0 && s.lineIsPrompt(lines[len(lines)-1]) {
		// One new line that is only the pending prompt being committed is
		// the same prompt, not the shell returning after Ctrl+C.
		if len(lines) == 1 && promptLineKey(lines[0]) == promptLineKey(pendingBefore) {
			return false
		}
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := s.pendingLine
	if pending == "" || promptLineKey(pending) == promptLineKey(pendingBefore) {
		return false
	}
	return s.lineIsPromptLocked(pending)
}

// promptLineKey compares prompt text after color codes and trailing cursor
// space are removed. A redraw of the same prompt is not a new prompt.
func promptLineKey(line string) string {
	return strings.TrimRight(stripANSIForPromptCheck(line), " \t\r\n")
}

// lineIsPromptLocked 判断一行是否是本会话的 shell prompt。调用方必须持有 s.mu。
//
// 判据随会话自感知：本会话展示过带结构的 prompt（user@host、家目录、绝对路径）
// 就走结构规则；从未展示过的会话保留旧的宽松规则，避免非标准 prompt
// （如 sh:/tmp$）被读成"命令还没结束"。
func (s *SSHManagedSession) lineIsPromptLocked(line string) bool {
	if s == nil {
		return false
	}
	if s.structuredPromptSeen {
		return shellPromptLine(line, true)
	}
	return shellPromptLine(line, false)
}

// lineIsPrompt 是 lineIsPromptLocked 的加锁版本。
func (s *SSHManagedSession) lineIsPrompt(line string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lineIsPromptLocked(line)
}

// learnStructuredPromptLocked 从新到的行里学一次"本会话的 prompt 形态"。
// 只有还没写过命令时学：写过命令之后，形状像 prompt 的行可能是命令自己的
// 输出，学了就把命令输出当成了会话的 prompt。调用方必须持有 s.mu。
func (s *SSHManagedSession) learnStructuredPromptLocked(lines []string) {
	if s == nil || s.commandWritten || s.structuredPromptSeen {
		return
	}
	for _, line := range lines {
		prefix, last, ok := shellPromptCandidate(line)
		if !ok {
			continue
		}
		if promptPrefixHasShellStructure(prefix, last) {
			s.structuredPromptSeen = true
			return
		}
	}
}

// markCommandWritten 标记本会话已经写入过命令。此后形状像 prompt 的行
// 可能是命令自己的输出，不能再用来学 prompt 形态。
func (s *SSHManagedSession) markCommandWritten() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commandWritten {
		return
	}
	// 登录横幅里的 prompt 如果已经到过缓冲区，此刻就能认出来。
	s.learnStructuredPromptLocked(s.PreviewLines)
	s.commandWritten = true
}

// completionSignalSince inspects only lines after absolute afterLine (O(tail), no full copy).
// This avoids false completion from a previous command's residual EXIT/prompt.
// afterLine is an absolute index compatible with LineCount()/NewLinesSince().
func (s *SSHManagedSession) completionSignalSince(afterLine int) completionSignal {
	s.mu.Lock()
	defer s.mu.Unlock()

	if afterLine < 0 {
		afterLine = 0
	}
	absTotal := s.droppedLines + len(s.PreviewLines)
	if absTotal <= afterLine {
		// Also consider pending incomplete line as potential EXIT/prompt
		if s.pendingLine != "" {
			if lineLooksLikeExitMarker(s.pendingLine) {
				return completionSignal{hasExit: true}
			}
			if s.lineIsPromptLocked(s.pendingLine) {
				return completionSignal{hasPrompt: true}
			}
		}
		return completionSignal{}
	}

	// Map absolute afterLine into PreviewLines index (0 if prefix was ring-dropped).
	bufStart := afterLine - s.droppedLines
	if bufStart < 0 {
		bufStart = 0
	}
	n := len(s.PreviewLines)
	newCount := absTotal - afterLine
	if newCount < 0 {
		newCount = 0
	}
	sig := completionSignal{newLines: newCount}

	// EXIT: scan only the last few NEW lines (instrumented marker is near the end)
	const exitScan = 8
	scanFrom := n - exitScan
	if scanFrom < bufStart {
		scanFrom = bufStart
	}
	for i := n - 1; i >= scanFrom; i-- {
		if lineLooksLikeExitMarker(s.PreviewLines[i]) {
			sig.hasExit = true
			break
		}
	}

	// Prompt: last new line only, and require at least 2 new lines (skip pure echo)
	if newCount >= 2 && n > 0 {
		last := s.PreviewLines[n-1]
		if s.lineIsPromptLocked(last) {
			sig.hasPrompt = true
		} else if s.pendingLine != "" && s.lineIsPromptLocked(s.pendingLine) {
			sig.hasPrompt = true
		}
	}
	return sig
}

// hasCommandExitMarker 检查输出中是否包含 instrumented 完成标记 "EXIT: N"。
// remote coding subagent 与部分工具用 printf '\\nEXIT: %s\\n' 标记命令结束。
func hasCommandExitMarker(lines []string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		// 只检查尾部，避免误匹配命令回显中的 EXIT 字样
		if len(lines)-1-i > 8 {
			break
		}
		if lineLooksLikeExitMarker(lines[i]) {
			return true
		}
	}
	return false
}

// lineLooksLikeExitMarker reports whether a single PTY line is "EXIT: <int>".
func lineLooksLikeExitMarker(line string) bool {
	raw := strings.TrimSpace(stripANSIForPromptCheck(line))
	// "EXIT:" (5) + at least one digit
	if len(raw) < 6 {
		return false
	}
	if !strings.EqualFold(raw[:5], "EXIT:") {
		return false
	}
	rest := strings.TrimSpace(raw[5:])
	if rest == "" {
		return false
	}
	// Accept pure integer, or leading integer token ("0", "127")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return false
	}
	// Reject if non-space junk immediately sticks to digits without separator
	// "EXIT: 0" / "EXIT:0" / "EXIT: 12 " OK; "EXIT: 0x" not treated as marker
	if end < len(rest) {
		c := rest[end]
		if c != ' ' && c != '\t' && c != '\r' {
			return false
		}
	}
	return true
}

// looksLikeShellPrompt 判断最后一行是否像 shell prompt（结构规则）。
//
// 结构规则：prompt 行必须满足下列之一
//   - 前缀含 user@host 形态的 "@"；
//   - 前缀含家目录形态的 "~"；
//   - 前缀是绝对路径（以 "/" 开头）且 prompt 字符是 "#" 或 "$"；
//   - 整行只有单个 "$" / "#" / "%"。
//
// 末字符只认 $ # % >；裸 ">" 是 bash PS2 续行提示符，不是命令完成信号。
//
// 为什么收紧：旧判据只要求前缀含 "@" ":" "~" 任一，于是命令自己的输出
// （"build: 50%"、"price: 100$"）也能通过，"命令已结束"因此是假阳性。
// 收紧后这类输出不再被当成完成信号，而真正的 prompt 形态
// （root@server:~# / user@host:~/project$ / [root@host ~]# / user@host %
// / user@host ~/dir> / ~$ / /root#）都仍然成立。
//
// 非标准 prompt（如 sh:/tmp$）既不含 "@" "~" 也不以 "/" 开头，结构规则不认。
// 这种会话走 looksLikeLooseShellPrompt 兜底，见
// (*SSHManagedSession).lineIsPromptLocked。
func looksLikeShellPrompt(lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	return shellPromptLine(lines[len(lines)-1], true)
}

// looksLikeLooseShellPrompt 是结构规则之前的旧判据：前缀含 "@" ":" "~"
// 任一即算。只用于"本会话从未展示过结构化 prompt"的兜底场景。
func looksLikeLooseShellPrompt(lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	return shellPromptLine(lines[len(lines)-1], false)
}

// shellPromptLine 按给定判据判断一行是否是 shell prompt。
// strict=true 走结构规则，strict=false 走旧的宽松规则。
func shellPromptLine(line string, strict bool) bool {
	prefix, last, ok := shellPromptCandidate(line)
	if !ok {
		return false
	}
	if !strict {
		if prefix == "" {
			return last == '$' || last == '#' || last == '%'
		}
		return strings.ContainsAny(prefix, "@:~")
	}
	return promptPrefixHasShellStructure(prefix, last)
}

// shellPromptCandidate 把一行拆成 "prompt 前缀 + prompt 字符"，并报告该行
// 是否具备 prompt 的形状（剥 ANSI、去尾部空白后末字符是 $ # % >）。
func shellPromptCandidate(line string) (prefix string, last byte, ok bool) {
	cleaned := strings.TrimRight(stripANSIForPromptCheck(line), " \t\r\n")
	if cleaned == "" {
		return "", 0, false
	}
	last = cleaned[len(cleaned)-1]
	switch last {
	case '$', '#', '%', '>':
	default:
		return "", 0, false
	}
	return cleaned[:len(cleaned)-1], last, true
}

// promptPrefixHasShellStructure 判断 prompt 前缀是否具备 shell 结构。
func promptPrefixHasShellStructure(prefix string, last byte) bool {
	if prefix == "" {
		// 单字符 prompt：$ # % 算数；裸 ">" 是 PS2 续行提示符，
		// 不能当作命令完成信号，否则多行脚本执行中途会被误判为已完成。
		return last == '$' || last == '#' || last == '%'
	}
	if strings.Contains(prefix, "@") {
		return true // user@host
	}
	if strings.Contains(prefix, "~") {
		return true // ~/dir
	}
	if strings.HasPrefix(prefix, "/") && (last == '#' || last == '$') {
		return true // /root#
	}
	return false
}

// stripANSIForPromptCheck 剥离 ANSI 转义序列用于 prompt 检测。
// 支持 CSI (\x1b[...X) 和 OSC (\x1b]...BEL/ST) 两种常见格式。
func stripANSIForPromptCheck(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var result []byte
	i := 0
	for i < len(s) {
		if s[i] == '\x1b' {
			i++
			if i >= len(s) {
				break
			}
			if s[i] == '[' {
				// CSI sequence: \x1b[ ... (终止于 0x40-0x7E)
				i++
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7E) {
					i++
				}
				if i < len(s) {
					i++ // 跳过终止字符
				}
			} else if s[i] == ']' {
				// OSC sequence: \x1b] ... (终止于 BEL=0x07 或 ST=\x1b\\)
				i++
				for i < len(s) {
					if s[i] == 0x07 {
						i++
						break
					}
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			} else {
				// 其他转义序列：
				// - \x1b(X / \x1b)X：字符集选择（2 字符参数）
				// - \x1bX：其他单字符转义
				if i < len(s) && (s[i] == '(' || s[i] == ')') {
					i++ // 跳过 ( 或 )
					if i < len(s) {
						i++ // 跳过字符集标识符（如 B）
					}
				} else if i < len(s) {
					i++ // 跳过单字符
				}
			}
		} else {
			result = append(result, s[i])
			i++
		}
	}
	return string(result)
}

// lineLooksLikePagerPrompt reports whether line is an interactive pager prompt
// (such as less's "(END)" / ":" / "lines 1-24" or more's "--More--").
// allowBareColon should only be true for an incomplete pendingLine (no trailing
// newline), never for a completed line in PreviewLines.
func lineLooksLikePagerPrompt(line string, allowBareColon bool) bool {
	if line == "" {
		return false
	}
	cleaned := stripANSIForPromptCheck(line)
	// Pagers frequently redraw the bottom status line with '\r' without '\n'
	// (e.g. "(END)\r(END)" or "\r:"). Inspect the last non-empty CR segment.
	seg := cleaned
	if strings.Contains(seg, "\r") {
		parts := strings.Split(seg, "\r")
		seg = ""
		for i := len(parts) - 1; i >= 0; i-- {
			if t := strings.TrimSpace(parts[i]); t != "" {
				seg = t
				break
			}
		}
	} else {
		seg = strings.TrimSpace(seg)
	}
	if seg == "" {
		return false
	}
	if strings.HasPrefix(seg, "(END)") {
		return true
	}
	if allowBareColon && len(seg) <= 80 && (strings.HasSuffix(seg, "(END)") || strings.Contains(seg, "(press RETURN)")) {
		return true
	}
	if strings.HasPrefix(seg, "--More--") {
		return true
	}
	if allowBareColon && seg == ":" {
		return true
	}
	// less -M / systemctl / journalctl status line: "lines 1-24", "lines 1-24/100 24%"
	if strings.HasPrefix(seg, "lines ") && len(seg) <= 64 {
		rest := seg[len("lines "):]
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i > 0 && i < len(rest) && rest[i] == '-' {
			j := i + 1
			for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
				j++
			}
			if j > i+1 {
				return true
			}
		}
	}
	return false
}

// looksStuckInPager checks whether the session's current pending line or recent
// output since afterLine indicates an interactive pager (less/more) waiting for
// keyboard input.
func (s *SSHManagedSession) looksStuckInPager(afterLine int) bool {
	if s == nil {
		return false
	}
	_, pending := s.outputCursor()
	if lineLooksLikePagerPrompt(pending, true) {
		return true
	}
	lines, _ := s.NewLinesSince(afterLine)
	tildeCount := 0
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-8; i-- {
		trimmed := strings.TrimSpace(stripANSIForPromptCheck(lines[i]))
		if trimmed == "" {
			continue
		}
		if lineLooksLikePagerPrompt(lines[i], false) {
			return true
		}
		if trimmed == "~" {
			tildeCount++
			if tildeCount >= 3 {
				return true
			}
		} else {
			break
		}
	}
	return false
}

// Interrupt 向 SSH 会话发送 Ctrl+C。
func (m *SSHSessionManager) Interrupt(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("ssh session %s not found", sessionID)
	}
	h := s.PTY()
	if h == nil {
		return fmt.Errorf("ssh session %s has no handle", sessionID)
	}
	return h.Interrupt()
}

// Kill 终止 SSH 会话。
func (m *SSHSessionManager) Kill(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("ssh session %s not found", sessionID)
	}
	h := s.PTY()
	if h == nil {
		return fmt.Errorf("ssh session %s has no handle", sessionID)
	}
	return h.Kill()
}

// GetSessionStatus 实现 SessionProvider 接口。
func (m *SSHSessionManager) GetSessionStatus(sessionID string) (SessionStatus, bool) {
	s, ok := m.Get(sessionID)
	if !ok {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Status, true
}

// RemoveSession 从管理器中移除指定会话并关闭其 handle。
// 用于清理底层连接已死但状态仍为 running 的僵尸会话。
//
// PTY 退出不释放池里的连接，下一次接入还要在上面开 shell。
// 会话被移除时才释放这一次引用。连接已经被替换时 Release 对不上 client，是 no-op。
func (m *SSHSessionManager) RemoveSession(sessionID string) {
	m.mu.Lock()
	s, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()

	if ok && s != nil {
		cfg := s.HostConfig()
		var client *ssh.Client
		if handle := s.PTY(); handle != nil {
			client = handle.SSHClient()
			_ = handle.Close()
		}
		s.mu.Lock()
		s.Status = SessionExited
		s.Summary.Status = string(SessionExited)
		s.mu.Unlock()
		if client != nil {
			m.pool.Release(cfg, client)
		}
	}
}

// Close 关闭所有会话和连接池。
func (m *SSHSessionManager) Close() {
	m.mu.Lock()
	sessions := make([]*SSHManagedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.sessions = make(map[string]*SSHManagedSession)
	m.mu.Unlock()

	for _, s := range sessions {
		if h := s.PTY(); h != nil {
			_ = h.Close()
		}
	}
	m.pool.CloseAll()
}

func (m *SSHSessionManager) runOutputLoop(s *SSHManagedSession, handle *SSHPTYSession) {
	if s == nil || handle == nil {
		return
	}
	outCh := handle.Output()
	if outCh == nil {
		return
	}
	for chunk := range outCh {
		if len(chunk) == 0 {
			continue
		}
		now := time.Now()

		s.mu.Lock()
		// This loop belongs to the handle it was started with. A replacement
		// shell has its own loop; the old PTY's trailing bytes are not its output.
		if s.Handle != handle {
			s.mu.Unlock()
			continue
		}
		// 拼接上次未完成的半行，再按完整行切分
		combined := s.pendingLine + string(chunk)
		complete, remainder := splitCompleteSSHLines(combined)
		// Guard against unbounded O(N^2) growth on \r-only progress bars or
		// extremely long binary/single-line output without '\n'.
		const maxPendingLineBytes = 64 * 1024
		const crTrimThresholdBytes = 32 * 1024
		if len(remainder) > crTrimThresholdBytes {
			if idx := strings.LastIndexByte(remainder, '\r'); idx >= 0 && idx+1 < len(remainder) {
				remainder = remainder[idx+1:]
			}
			if len(remainder) > maxPendingLineBytes {
				remainder = remainder[len(remainder)-maxPendingLineBytes:]
			}
		}
		s.pendingLine = remainder
		if len(complete) > 0 {
			s.PreviewLines = append(s.PreviewLines, complete...)
			s.trimPreviewLocked()
			s.Summary.LastOutput = complete[len(complete)-1]
			// 登录横幅里的 prompt 是会话自己的 prompt；写过命令之后，形状
			// 像 prompt 的行就可能是命令自己的输出，不能再学。
			s.learnStructuredPromptLocked(complete)
		}
		// 半行若已是 prompt/EXIT，flush 为一行以便完成检测（无需等待 '\n'）。
		if remainder != "" && (s.lineIsPromptLocked(remainder) || lineLooksLikeExitMarker(remainder)) {
			s.PreviewLines = append(s.PreviewLines, remainder)
			s.trimPreviewLocked()
			s.Summary.LastOutput = remainder
			s.pendingLine = ""
		}
		s.LastOutputAt = now
		s.Summary.UpdatedAt = now.Unix()
		s.mu.Unlock()

		m.mu.RLock()
		cb := m.onUpdate
		m.mu.RUnlock()
		if cb != nil {
			cb(s.ID)
		}
	}

	// channel 关闭后 flush 残留半行
	s.mu.Lock()
	if s.Handle != handle {
		s.mu.Unlock()
		return
	}
	if s.pendingLine != "" {
		s.PreviewLines = append(s.PreviewLines, s.pendingLine)
		s.Summary.LastOutput = s.pendingLine
		s.pendingLine = ""
		s.Summary.UpdatedAt = time.Now().Unix()
	}
	s.mu.Unlock()
}

func (m *SSHSessionManager) runExitLoop(s *SSHManagedSession, handle *SSHPTYSession) {
	if s == nil || handle == nil {
		return
	}
	// handle is the PTY this loop was started for. Reading s.Handle here would
	// race with replacement and could close or exit the new shell.
	exitCh := handle.Exit()
	if exitCh == nil {
		return
	}
	exit := <-exitCh

	// 检查 handle 是否仍然是当前活跃的 handle。
	// 如果 reconnectSession 已经替换了 s.Handle，说明这是旧会话的退出信号，
	// 不应该修改 session 状态（新会话可能正在运行）。
	s.mu.Lock()
	isStale := s.Handle != handle
	if !isStale {
		s.Status = SessionExited
		s.Summary.Status = string(SessionExited)
		s.Summary.UpdatedAt = time.Now().Unix()
		if exit.Code != nil {
			s.ExitCode = exit.Code
		}
		if exit.Err != nil {
			s.Status = SessionError
			s.Summary.Status = string(SessionError)
		}
	}
	s.mu.Unlock()

	// 关闭捕获的旧 handle（不是 s.Handle，避免关闭新会话）。
	// 不释放池连接。shell 结束不是这条 SSH 连接结束；会话还在管理器里时，
	// 下一次接入要在同一条连接上开新的 PTY。RemoveSession 才释放引用。
	_ = handle.Close()

	m.mu.RLock()
	cb := m.onUpdate
	m.mu.RUnlock()
	if cb != nil {
		cb(s.ID)
	}
}

func splitSSHOutputLines(chunk []byte) []string {
	complete, remainder := splitCompleteSSHLines(string(chunk))
	if remainder != "" {
		complete = append(complete, remainder)
	}
	return complete
}

// splitCompleteSSHLines 按 \n 切分，返回完整行与末尾不完整半行。
// 半行必须保留到下一块 chunk，否则 prompt/EXIT 会被拆成多行导致检测失败。
func splitCompleteSSHLines(text string) (complete []string, remainder string) {
	if text == "" {
		return nil, ""
	}
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			line := text[start:i]
			// 去掉行尾 \r（PTY 常见 CRLF）
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			complete = append(complete, line)
			start = i + 1
		}
	}
	if start < len(text) {
		remainder = text[start:]
	}
	return complete, remainder
}
