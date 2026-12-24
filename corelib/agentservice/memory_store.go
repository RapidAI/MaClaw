package agentservice

import (
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"
)

type Store interface {
	SaveTenant(Tenant) error
	GetTenant(string) (Tenant, error)
	ListTenants() ([]Tenant, error)
	DeleteTenant(string) error
	SaveUser(User) error
	GetUser(string, string) (User, error)
	ListUsers(string) ([]User, error)
	DeleteUser(string, string) error
	SaveCredential(Credential) error
	GetCredential(string, string, string) (Credential, error)
	ListCredentials(string, string) ([]Credential, error)
	GetCredentialByAPIKey(string) (Credential, error)
	SaveUserConfig(UserConfig) error
	GetUserConfig(string, string) (UserConfig, error)
	SaveInstance(Instance) error
	GetInstance(string, string, string) (Instance, error)
	ListInstances(string, string) ([]Instance, error)
	DeleteInstance(string, string, string) error
	SaveSession(Session) error
	GetSession(string, string, string, string) (Session, error)
	ListSessions(string, string, string) ([]Session, error)
	DeleteSession(string, string, string, string) error
	SaveMessage(Message) error
	GetMessage(string, string) (Message, error)
	ListMessages(string) ([]Message, error)
	DeleteMessages(string, []string) (int, error)
	SaveRun(Run) error
	GetRun(string, string, string, string) (Run, error)
	ListRuns(string, string, string) ([]Run, error)
	GetRunByUserMessageID(string, string, string, string) (Run, error)
	SaveAuditEvent(AuditEvent) error
	ListAuditEvents(string, string) ([]AuditEvent, error)
	DeleteAuditEvents(string, string) (int, error)
}

// StoreSnapshotter provides a detached, read-only view for one-shot startup
// scans. Writes through the returned Store affect only the detached copy.
type StoreSnapshotter interface {
	Snapshot() (Store, error)
}

func snapshotStore(store Store) (Store, error) {
	if store == nil {
		return nil, ErrServiceClosed
	}
	if snapshotter, ok := store.(StoreSnapshotter); ok {
		return snapshotter.Snapshot()
	}
	return store, nil
}

// MemoryStore is an in-process implementation of the agentservice control-plane
// Store interface. Despite the historical name, it is not Maclaw long-term memory;
// user/agent memory must go through corelib/memory.Store.
type MemoryStore struct {
	mu          sync.RWMutex
	tenants     map[string]Tenant
	users       map[string]User
	credentials map[string]Credential
	userConfigs map[string]UserConfig
	instances   map[string]Instance
	sessions    map[string]Session
	messages    map[string][]Message
	runs        map[string]Run
	runEvents   map[string][]RunEvent
	auditEvents []AuditEvent
	// dirty, when set by a row-backed owner (SQLiteStore rows mode), records
	// which entities a write touched so only those rows are persisted.
	dirty *storeDirty
}

type storeState struct {
	Tenants     map[string]Tenant     `json:"tenants,omitempty"`
	Users       map[string]User       `json:"users,omitempty"`
	Credentials map[string]Credential `json:"credentials,omitempty"`
	UserConfigs map[string]UserConfig `json:"user_configs,omitempty"`
	Instances   map[string]Instance   `json:"instances,omitempty"`
	Sessions    map[string]Session    `json:"sessions,omitempty"`
	Messages    map[string][]Message  `json:"messages,omitempty"`
	Runs        map[string]Run        `json:"runs,omitempty"`
	RunEvents   map[string][]RunEvent `json:"run_events,omitempty"`
	AuditEvents []AuditEvent          `json:"audit_events,omitempty"`
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tenants:     map[string]Tenant{},
		users:       map[string]User{},
		credentials: map[string]Credential{},
		userConfigs: map[string]UserConfig{},
		instances:   map[string]Instance{},
		sessions:    map[string]Session{},
		messages:    map[string][]Message{},
		runs:        map[string]Run{},
		runEvents:   map[string][]RunEvent{},
		auditEvents: []AuditEvent{},
	}
}

func newMemoryStoreFromState(state storeState) *MemoryStore {
	s := NewMemoryStore()
	if state.Tenants != nil {
		s.tenants = state.Tenants
	}
	if state.Users != nil {
		s.users = state.Users
	}
	if state.Credentials != nil {
		s.credentials = make(map[string]Credential, len(state.Credentials))
		for k, v := range state.Credentials {
			stored := normalizeStoredCredential(v, k)
			lookupKey := credentialLookupKey(stored)
			if lookupKey == "" {
				continue
			}
			s.credentials[lookupKey] = stored
		}
	}
	if state.UserConfigs != nil {
		s.userConfigs = state.UserConfigs
	}
	if state.Instances != nil {
		s.instances = state.Instances
	}
	if state.Sessions != nil {
		s.sessions = state.Sessions
	}
	if state.Messages != nil {
		s.messages = state.Messages
	}
	if state.Runs != nil {
		s.runs = state.Runs
	}
	if state.RunEvents != nil {
		s.runEvents = state.RunEvents
	}
	if state.AuditEvents != nil {
		s.auditEvents = state.AuditEvents
	}
	return s
}

// snapshotLocked copies the complete control-plane state while the caller
// holds s.mu. Keeping the locking wrapper separate lets the in-memory
// lifecycle transaction take a savepoint without attempting to RLock a
// mutex it already owns.
func (s *MemoryStore) snapshotLocked() storeState {
	state := storeState{
		Tenants:     make(map[string]Tenant, len(s.tenants)),
		Users:       make(map[string]User, len(s.users)),
		Credentials: make(map[string]Credential, len(s.credentials)),
		UserConfigs: make(map[string]UserConfig, len(s.userConfigs)),
		Instances:   make(map[string]Instance, len(s.instances)),
		Sessions:    make(map[string]Session, len(s.sessions)),
		Messages:    make(map[string][]Message, len(s.messages)),
		Runs:        make(map[string]Run, len(s.runs)),
		RunEvents:   make(map[string][]RunEvent, len(s.runEvents)),
		AuditEvents: append([]AuditEvent(nil), s.auditEvents...),
	}
	for k, v := range s.tenants {
		state.Tenants[k] = v
	}
	for k, v := range s.users {
		state.Users[k] = v
	}
	for k, v := range s.credentials {
		state.Credentials[k] = v
	}
	for k, v := range s.userConfigs {
		state.UserConfigs[k] = v
	}
	for k, v := range s.instances {
		state.Instances[k] = v
	}
	for k, v := range s.sessions {
		state.Sessions[k] = v
	}
	for k, v := range s.messages {
		state.Messages[k] = append([]Message(nil), v...)
	}
	for k, v := range s.runs {
		state.Runs[k] = v
	}
	for k, v := range s.runEvents {
		state.RunEvents[k] = append([]RunEvent(nil), v...)
	}
	return state
}

func (s *MemoryStore) snapshot() storeState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

func (s *MemoryStore) Snapshot() (Store, error) {
	if s == nil {
		return nil, ErrServiceClosed
	}
	return newMemoryStoreFromState(s.snapshot()), nil
}

// restoreLocked replaces the mutable maps from a previously captured
// snapshot while the caller holds s.mu. It is deliberately a full-state
// restore: a lifecycle call may append more than one event and must not leave
// a partially committed event map when any later append is rejected.
func (s *MemoryStore) restoreLocked(state storeState) {
	if s == nil {
		return
	}
	restored := newMemoryStoreFromState(state)
	s.touchAll()
	s.tenants = restored.tenants
	s.users = restored.users
	s.credentials = restored.credentials
	s.userConfigs = restored.userConfigs
	s.instances = restored.instances
	s.sessions = restored.sessions
	s.messages = restored.messages
	s.runs = restored.runs
	s.runEvents = restored.runEvents
	s.auditEvents = restored.auditEvents
}

// restore replaces the mutable maps from a previously captured snapshot. It
// is used by legacy JSON file-store transactions and SQLiteStore legacy
// fallbacks when a mutation must be undone against the in-memory read model.
func (s *MemoryStore) restore(state storeState) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.restoreLocked(state)
	s.mu.Unlock()
}

func NewID(prefix string) string { return prefix + "_" + uuid.NewString() }

func composite(tenantID, userID string) string { return tenantID + ":" + userID }

func (s *MemoryStore) SaveTenant(v Tenant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tenants[v.ID] = v
	s.touch(collTenants, v.ID)
	return nil
}

func (s *MemoryStore) GetTenant(id string) (Tenant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.tenants[id]
	if !ok {
		return Tenant{}, ErrTenantNotFound
	}
	return v, nil
}

func (s *MemoryStore) ListTenants() ([]Tenant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Tenant, 0, len(s.tenants))
	for _, v := range s.tenants {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) DeleteTenant(tenantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tenants[tenantID]; !ok {
		return ErrTenantNotFound
	}
	delete(s.tenants, tenantID)
	s.touch(collTenants, tenantID)
	for key, user := range s.users {
		if user.TenantID == tenantID {
			delete(s.users, key)
			s.touch(collUsers, key)
		}
	}
	for key, cred := range s.credentials {
		if cred.TenantID == tenantID {
			delete(s.credentials, key)
			s.touch(collCredentials, key)
		}
	}
	for key, cfg := range s.userConfigs {
		if cfg.TenantID == tenantID {
			delete(s.userConfigs, key)
			s.touch(collUserConfigs, key)
		}
	}
	for instanceID, inst := range s.instances {
		if inst.TenantID == tenantID {
			delete(s.instances, instanceID)
			s.touch(collInstances, instanceID)
		}
	}
	for sessionID, sess := range s.sessions {
		if sess.TenantID == tenantID {
			delete(s.sessions, sessionID)
			s.touch(collSessions, sessionID)
			delete(s.messages, sessionID)
			s.touchMessagesRewrite(sessionID)
		}
	}
	for runID, run := range s.runs {
		if run.TenantID == tenantID {
			delete(s.runs, runID)
			s.touch(collRuns, runID)
			delete(s.runEvents, runEventScope(run.TenantID, run.UserID, run.ID))
			s.touchRunEventsRewrite(runEventScope(run.TenantID, run.UserID, run.ID))
		}
	}
	return nil
}

func (s *MemoryStore) SaveUser(v User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[composite(v.TenantID, v.ID)] = v
	s.touch(collUsers, composite(v.TenantID, v.ID))
	return nil
}

func (s *MemoryStore) GetUser(tenantID, userID string) (User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.users[composite(tenantID, userID)]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return v, nil
}

func (s *MemoryStore) ListUsers(tenantID string) ([]User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]User, 0)
	for _, v := range s.users {
		if v.TenantID == tenantID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) DeleteUser(tenantID, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := composite(tenantID, userID)
	if _, ok := s.users[key]; !ok {
		return ErrUserNotFound
	}
	delete(s.users, key)
	s.touch(collUsers, key)
	delete(s.userConfigs, key)
	s.touch(collUserConfigs, key)
	for lookupKey, cred := range s.credentials {
		if cred.TenantID == tenantID && cred.UserID == userID {
			delete(s.credentials, lookupKey)
			s.touch(collCredentials, lookupKey)
		}
	}
	for instanceID, inst := range s.instances {
		if inst.TenantID == tenantID && inst.UserID == userID {
			delete(s.instances, instanceID)
			s.touch(collInstances, instanceID)
		}
	}
	for sessionID, sess := range s.sessions {
		if sess.TenantID == tenantID && sess.UserID == userID {
			delete(s.sessions, sessionID)
			s.touch(collSessions, sessionID)
			delete(s.messages, sessionID)
			s.touchMessagesRewrite(sessionID)
		}
	}
	for runID, run := range s.runs {
		if run.TenantID == tenantID && run.UserID == userID {
			delete(s.runs, runID)
			s.touch(collRuns, runID)
			delete(s.runEvents, runEventScope(run.TenantID, run.UserID, run.ID))
			s.touchRunEventsRewrite(runEventScope(run.TenantID, run.UserID, run.ID))
		}
	}
	return nil
}

func (s *MemoryStore) SaveCredential(v Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := normalizeStoredCredential(v, "")
	lookupKey := credentialLookupKey(stored)
	if lookupKey == "" {
		return ErrCredentialNotFound
	}
	for key, existing := range s.credentials {
		if existing.ID == stored.ID {
			delete(s.credentials, key)
			s.touch(collCredentials, key)
		}
	}
	s.credentials[lookupKey] = stored
	s.touch(collCredentials, lookupKey)
	return nil
}

func (s *MemoryStore) GetCredential(tenantID, userID, credentialID string) (Credential, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.credentials {
		if v.ID == credentialID && v.TenantID == tenantID && v.UserID == userID {
			return v, nil
		}
	}
	return Credential{}, ErrCredentialNotFound
}

func (s *MemoryStore) ListCredentials(tenantID, userID string) ([]Credential, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Credential, 0)
	for _, v := range s.credentials {
		if v.TenantID == tenantID && v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) GetCredentialByAPIKey(apiKey string) (Credential, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	lookupKey := credentialLookupKey(Credential{APIKey: apiKey})
	if lookupKey == "" {
		return Credential{}, ErrCredentialNotFound
	}
	if v, ok := s.credentials[lookupKey]; ok {
		return v, nil
	}
	return Credential{}, ErrCredentialNotFound
}

func (s *MemoryStore) SaveUserConfig(v UserConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userConfigs[composite(v.TenantID, v.UserID)] = v
	s.touch(collUserConfigs, composite(v.TenantID, v.UserID))
	return nil
}

func (s *MemoryStore) GetUserConfig(tenantID, userID string) (UserConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.userConfigs[composite(tenantID, userID)]
	if !ok {
		return UserConfig{}, ErrUserConfigNotFound
	}
	return v, nil
}

func (s *MemoryStore) SaveInstance(v Instance) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.instances[v.ID] = v
	s.touch(collInstances, v.ID)
	return nil
}

func (s *MemoryStore) GetInstance(tenantID, userID, instanceID string) (Instance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.instances[instanceID]
	if !ok || v.TenantID != tenantID || v.UserID != userID {
		return Instance{}, ErrInstanceNotFound
	}
	return v, nil
}

func (s *MemoryStore) ListInstances(tenantID, userID string) ([]Instance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Instance, 0)
	for _, v := range s.instances {
		if v.TenantID == tenantID && v.UserID == userID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) DeleteInstance(tenantID, userID, instanceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.instances[instanceID]
	if !ok || v.TenantID != tenantID || v.UserID != userID {
		return ErrInstanceNotFound
	}
	delete(s.instances, instanceID)
	s.touch(collInstances, instanceID)
	for sessionID, sess := range s.sessions {
		if sess.TenantID == tenantID && sess.UserID == userID && sess.InstanceID == instanceID {
			delete(s.sessions, sessionID)
			s.touch(collSessions, sessionID)
			delete(s.messages, sessionID)
			s.touchMessagesRewrite(sessionID)
		}
	}
	for runID, run := range s.runs {
		if run.TenantID == tenantID && run.UserID == userID && run.InstanceID == instanceID {
			delete(s.runs, runID)
			s.touch(collRuns, runID)
			delete(s.runEvents, runEventScope(run.TenantID, run.UserID, run.ID))
			s.touchRunEventsRewrite(runEventScope(run.TenantID, run.UserID, run.ID))
		}
	}
	return nil
}

func (s *MemoryStore) SaveSession(v Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key := strings.TrimSpace(v.Metadata["client_session_key"]); key != "" {
		for _, existing := range s.sessions {
			if existing.ID == v.ID || existing.TenantID != v.TenantID || existing.UserID != v.UserID || existing.InstanceID != v.InstanceID {
				continue
			}
			if strings.TrimSpace(existing.Metadata["client_session_key"]) == key {
				return ErrAlreadyExists
			}
		}
	}
	s.sessions[v.ID] = v
	s.touch(collSessions, v.ID)
	return nil
}

func (s *MemoryStore) GetSession(tenantID, userID, instanceID, sessionID string) (Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.sessions[sessionID]
	if !ok || v.TenantID != tenantID || v.UserID != userID || v.InstanceID != instanceID {
		return Session{}, ErrSessionNotFound
	}
	return v, nil
}

func (s *MemoryStore) ListSessions(tenantID, userID, instanceID string) ([]Session, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Session, 0)
	for _, v := range s.sessions {
		if v.TenantID == tenantID && v.UserID == userID && v.InstanceID == instanceID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) DeleteSession(tenantID, userID, instanceID, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sessions[sessionID]
	if !ok || v.TenantID != tenantID || v.UserID != userID || v.InstanceID != instanceID {
		return ErrSessionNotFound
	}
	delete(s.sessions, sessionID)
	s.touch(collSessions, sessionID)
	delete(s.messages, sessionID)
	s.touchMessagesRewrite(sessionID)
	for runID, run := range s.runs {
		if run.TenantID == tenantID && run.UserID == userID && run.InstanceID == instanceID && run.SessionID == sessionID {
			delete(s.runs, runID)
			s.touch(collRuns, runID)
			delete(s.runEvents, runEventScope(run.TenantID, run.UserID, run.ID))
			s.touchRunEventsRewrite(runEventScope(run.TenantID, run.UserID, run.ID))
		}
	}
	return nil
}

func (s *MemoryStore) reviseMessageLocked(v Message) {
	items := s.messages[v.SessionID]
	if strings.TrimSpace(v.ID) == "" {
		v.ID = NewID("msg")
	} else {
		for i := range items {
			if items[i].ID == v.ID {
				items[i] = v
				s.messages[v.SessionID] = items
				s.touchMessagesRewrite(v.SessionID)
				return
			}
		}
	}
	s.messages[v.SessionID] = append(items, v)
	s.touchMessagesAppend(v.SessionID)
}

// ReviseMessage replaces one stored message. A missing id is inserted.
// Finish uses it to persist a receipt that was decided after the first save.
func (s *MemoryStore) ReviseMessage(v Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviseMessageLocked(freezeMessage(v))
	return nil
}

// ReviseRunReceipt replaces the message and the run while holding one lock.
func (s *MemoryStore) ReviseRunReceipt(msg Message, run Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviseMessageLocked(freezeMessage(msg))
	s.runs[run.ID] = freezeRun(run)
	s.touch(collRuns, run.ID)
	return nil
}

func (s *MemoryStore) SaveMessage(v Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureUniqueClientMessageLocked(v); err != nil {
		return err
	}
	s.messages[v.SessionID] = append(s.messages[v.SessionID], freezeMessage(v))
	s.touchMessagesAppend(v.SessionID)
	return nil
}

func (s *MemoryStore) ensureUniqueClientMessageLocked(v Message) error {
	if v.Role != MessageRoleUser {
		return nil
	}
	key := strings.TrimSpace(v.Metadata["client_message_id"])
	if key == "" {
		return nil
	}
	for _, existing := range s.messages[v.SessionID] {
		if existing.Role != MessageRoleUser || existing.TenantID != v.TenantID || existing.UserID != v.UserID || existing.InstanceID != v.InstanceID {
			continue
		}
		if strings.TrimSpace(existing.Metadata["client_message_id"]) == key {
			return ErrAlreadyExists
		}
	}
	return nil
}

func (s *MemoryStore) GetMessage(sessionID, messageID string) (Message, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, message := range s.messages[sessionID] {
		if message.ID == messageID {
			return freezeMessage(message), nil
		}
	}
	return Message{}, ErrMessageNotFound
}

func (s *MemoryStore) ListMessages(sessionID string) ([]Message, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]Message(nil), s.messages[sessionID]...)
	return out, nil
}

func (s *MemoryStore) DeleteMessages(sessionID string, ids []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) == 0 {
		return 0, nil
	}
	want := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			want[id] = struct{}{}
		}
	}
	if len(want) == 0 {
		return 0, nil
	}
	items := s.messages[sessionID]
	kept := items[:0]
	deleted := 0
	for _, item := range items {
		if _, ok := want[item.ID]; ok {
			deleted++
			continue
		}
		kept = append(kept, item)
	}
	if deleted == 0 {
		return 0, nil
	}
	s.messages[sessionID] = append([]Message(nil), kept...)
	s.touchMessagesRewrite(sessionID)
	return deleted, nil
}

func (s *MemoryStore) SaveRun(v Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[v.ID] = freezeRun(v)
	s.touch(collRuns, v.ID)
	return nil
}

// appendRunEventLocked appends one event while the MemoryStore mutex is held.
// It intentionally mirrors RunEventStore's idempotency contract so a
// lifecycle transaction and a standalone event append have identical replay
// behavior.
func (s *MemoryStore) appendRunEventLocked(event RunEvent) (RunEvent, error) {
	if s == nil {
		return RunEvent{}, errors.New("run event store is unavailable")
	}
	if s.runEvents == nil {
		s.runEvents = make(map[string][]RunEvent)
	}
	key := runEventScope(event.TenantID, event.UserID, event.RunID)
	items := s.runEvents[key]
	if event.Sequence == 0 {
		var maxSequence uint64
		for _, existing := range items {
			if existing.Sequence > maxSequence {
				maxSequence = existing.Sequence
			}
		}
		event.Sequence = maxSequence + 1
	}
	var err error
	event, err = normalizeRunEvent(event)
	if err != nil {
		return RunEvent{}, err
	}
	for _, existing := range items {
		if existing.Sequence == event.Sequence || (event.ID != "" && existing.ID == event.ID) {
			return cloneRunEvent(existing), nil
		}
	}
	items = append(items, event)
	sort.Slice(items, func(i, j int) bool { return items[i].Sequence < items[j].Sequence })
	s.runEvents[key] = items
	s.touchRunEventInsert(key, event.Sequence)
	return event, nil
}

// Append implements RunEventStore for the same in-process repository used by
// MemoryStore message/run lifecycle operations. Keeping events in this store
// enables atomic lifecycle tests and makes the in-memory host faithful to the
// durable SQLite-backed path.
func (s *MemoryStore) Append(event RunEvent) (RunEvent, error) {
	if s == nil {
		return RunEvent{}, errors.New("run event store is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	canonical, err := s.appendRunEventLocked(event)
	if err != nil {
		return RunEvent{}, err
	}
	return canonical, nil
}

func (s *MemoryStore) SequenceForID(tenantID, userID, runID, eventID string) (uint64, bool, error) {
	if s == nil {
		return 0, false, errors.New("run event store is unavailable")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, event := range s.runEvents[runEventScope(tenantID, userID, runID)] {
		if event.ID == eventID {
			return event.Sequence, true, nil
		}
	}
	return 0, false, nil
}

func (s *MemoryStore) ListAfter(tenantID, userID, runID string, after uint64, limit int) ([]RunEvent, error) {
	if s == nil {
		return nil, errors.New("run event store is unavailable")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := s.runEvents[runEventScope(tenantID, userID, runID)]
	out := make([]RunEvent, 0, minIntRunEventStore(limit, len(items)))
	for _, event := range items {
		if event.Sequence <= after {
			continue
		}
		out = append(out, cloneRunEvent(event))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *MemoryStore) Close() error { return nil }

func (s *MemoryStore) GetRun(tenantID, userID, instanceID, runID string) (Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.runs[runID]
	if !ok || v.TenantID != tenantID || v.UserID != userID || v.InstanceID != instanceID {
		return Run{}, ErrRunNotFound
	}
	return freezeRun(v), nil
}

func (s *MemoryStore) ListRuns(tenantID, userID, instanceID string) ([]Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Run, 0)
	for _, v := range s.runs {
		if v.TenantID == tenantID && v.UserID == userID && v.InstanceID == instanceID {
			out = append(out, freezeRun(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

func (s *MemoryStore) GetRunByUserMessageID(tenantID, userID, instanceID, userMessageID string) (Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.runs {
		if v.TenantID == tenantID && v.UserID == userID && v.InstanceID == instanceID && v.UserMessageID == userMessageID {
			return freezeRun(v), nil
		}
	}
	return Run{}, ErrRunNotFound
}

func (s *MemoryStore) SaveAuditEvent(v AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auditEvents = append(s.auditEvents, v)
	s.touchAuditAppend()
	return nil
}

func (s *MemoryStore) ListAuditEvents(tenantID, userID string) ([]AuditEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEvent, 0, len(s.auditEvents))
	for _, v := range s.auditEvents {
		if tenantID != "" && v.TenantID != tenantID {
			continue
		}
		if userID != "" && v.UserID != userID {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// DeleteAuditEvents removes a user's agent-runtime audit entries. This is
// intentionally separate from the Hub approval audit trail: agent-runtime
// events can contain user-provided prompts and resource metadata and must not
// survive a user-data purge.
func (s *MemoryStore) DeleteAuditEvents(tenantID, userID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.auditEvents[:0]
	deleted := 0
	for _, event := range s.auditEvents {
		if event.TenantID == tenantID && event.UserID == userID {
			deleted++
			continue
		}
		kept = append(kept, event)
	}
	s.auditEvents = kept
	s.touchAuditRewrite()
	return deleted, nil
}

func normalizeStoredCredential(v Credential, legacyLookupKey string) Credential {
	if strings.TrimSpace(v.APIKeyHash) == "" {
		source := strings.TrimSpace(v.APIKey)
		if source == "" {
			source = strings.TrimSpace(legacyLookupKey)
		}
		if source != "" {
			v.APIKeyHash = hashAPIKey(source)
		}
	}
	if strings.TrimSpace(v.APIKeyPrefix) == "" {
		source := strings.TrimSpace(v.APIKey)
		if source == "" {
			source = strings.TrimSpace(legacyLookupKey)
		}
		if source != "" {
			v.APIKeyPrefix = deriveAPIKeyPrefix(source)
		}
	}
	if strings.TrimSpace(v.APIKeyHash) != "" {
		v.APIKey = ""
	}
	v.APISecret = ""
	v.TokenVersion = credentialTokenVersion(v)
	return v
}
