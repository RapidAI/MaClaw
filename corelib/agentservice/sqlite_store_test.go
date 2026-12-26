package agentservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSQLiteStoreLifecycleIsAtomicAndDurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	message := Message{ID: "msg-sqlite", SessionID: "sess-sqlite", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "hello", CreatedAt: now}
	run := Run{ID: "run-sqlite", TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, SessionID: message.SessionID, UserMessageID: message.ID, Status: RunStatusRunning, StartedAt: now}
	if err := store.SaveRunAdmissionWithEvents(message, run, []RunEvent{{ID: "run:run-sqlite:run.started", TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, SessionID: run.SessionID, RunID: run.ID, Type: "run.started"}}); err != nil {
		t.Fatal(err)
	}
	assistant := Message{ID: "assistant-sqlite", SessionID: message.SessionID, TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, Role: MessageRoleAssistant, Content: "world", CreatedAt: now}
	run.Status = RunStatusSucceeded
	run.AssistantMessageID = assistant.ID
	if err := store.SaveRunCompletionWithEvents(assistant, run, []RunEvent{
		{ID: "run:run-sqlite:assistant.message", TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, SessionID: run.SessionID, RunID: run.ID, Type: "assistant.message", Payload: map[string]any{"message_id": assistant.ID}},
		{ID: "run:run-sqlite:run.completed", TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, SessionID: run.SessionID, RunID: run.ID, Type: "run.completed", Payload: map[string]any{"message_id": assistant.ID}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	messages, err := reopened.ListMessages(message.SessionID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages=%#v err=%v", messages, err)
	}
	gotRun, err := reopened.GetRun(run.TenantID, run.UserID, run.InstanceID, run.ID)
	if err != nil || gotRun.Status != RunStatusSucceeded || gotRun.AssistantMessageID != assistant.ID {
		t.Fatalf("run=%#v err=%v", gotRun, err)
	}
	events, err := reopened.ListAfter(run.TenantID, run.UserID, run.ID, 0, 10)
	if err != nil || len(events) != 3 || events[0].Sequence != 1 || events[2].Type != "run.completed" {
		t.Fatalf("events=%#v err=%v", events, err)
	}
}

func TestSQLiteStoreGenericLifecycleTransactionUsesSharedOutbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generic-service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	message := Message{ID: "msg-generic-sqlite", SessionID: "sess-generic-sqlite", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "hello", CreatedAt: now}
	run := Run{ID: "run-generic-sqlite", TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, SessionID: message.SessionID, UserMessageID: message.ID, Status: RunStatusRunning, StartedAt: now}
	if err := store.CommitRunLifecycle(RunLifecycleMutation{
		Phase: RunLifecyclePhaseAdmission, Message: &message, Run: run,
		Events: []RunEvent{{TenantID: run.TenantID, UserID: run.UserID, RunID: run.ID, Type: "run.started"}},
	}); err != nil {
		t.Fatal(err)
	}
	events, err := store.ListAfter(run.TenantID, run.UserID, run.ID, 0, 10)
	if err != nil || len(events) != 1 || events[0].Type != "run.started" {
		t.Fatalf("generic lifecycle events=%#v err=%v", events, err)
	}
	if _, err := store.GetRun(run.TenantID, run.UserID, run.InstanceID, run.ID); err != nil {
		t.Fatalf("generic lifecycle run not committed: %v", err)
	}
}

func TestSQLiteStoreLifecycleRollbackLeavesNoPartialState(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	message := Message{ID: "msg-rollback", SessionID: "sess", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "hello"}
	run := Run{ID: "run-rollback", TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, SessionID: message.SessionID, UserMessageID: message.ID, Status: RunStatusRunning}
	// A malformed payload cannot be encoded by the JSON state document. The
	// event itself is valid, so force a repository error with a duplicate client
	// message key after the first transaction and verify no second run is left.
	message.Metadata = map[string]string{"client_message_id": "same"}
	if err := store.SaveRunAdmissionWithEvents(message, run, nil); err != nil {
		t.Fatal(err)
	}
	badMessage := Message{ID: "msg-bad", SessionID: "sess", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "bad"}
	badRun := Run{ID: "run-bad", TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, SessionID: message.SessionID, UserMessageID: badMessage.ID, Status: RunStatusRunning}
	if err := store.SaveRunAdmissionWithEvents(badMessage, badRun, []RunEvent{{TenantID: badRun.TenantID, UserID: badRun.UserID, InstanceID: badRun.InstanceID, SessionID: badRun.SessionID, RunID: badRun.ID, Type: "run.started", Payload: map[string]any{"unsupported": func() {}}}}); err == nil {
		t.Fatal("unsupported event payload should fail state serialization")
	}
	if _, err := store.GetRun(badRun.TenantID, badRun.UserID, badRun.InstanceID, badRun.ID); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("bad run=%v; want absent after rollback", err)
	}
	duplicate := message
	duplicate.ID = "msg-rollback-2"
	duplicateRun := run
	duplicateRun.ID = "run-rollback-2"
	if err := store.SaveRunAdmissionWithEvents(duplicate, duplicateRun, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate err=%v; want ErrAlreadyExists", err)
	}
	if _, err := store.GetRun(message.TenantID, message.UserID, message.InstanceID, duplicateRun.ID); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("duplicate run=%v; want absent", err)
	}
	messages, err := store.ListMessages(message.SessionID)
	if err != nil || len(messages) != 1 {
		t.Fatalf("messages=%#v err=%v", messages, err)
	}
}

func TestSQLiteStoreConcurrentLifecycleWritesRemainSerialized(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const writers = 20
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			run := Run{ID: "run-concurrent-" + string(rune('a'+i)), TenantID: "tenant", UserID: "user", InstanceID: "instance", SessionID: "session", UserMessageID: "msg-concurrent-" + string(rune('a'+i)), Status: RunStatusRunning}
			message := Message{ID: run.UserMessageID, SessionID: run.SessionID, TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, Role: MessageRoleUser, Content: "hello"}
			if err := store.SaveRunAdmissionWithEvents(message, run, []RunEvent{{TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, SessionID: run.SessionID, RunID: run.ID, Type: "run.started"}}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent lifecycle write: %v", err)
	}
	runs, err := store.ListRuns("tenant", "user", "instance")
	if err != nil || len(runs) != writers {
		t.Fatalf("runs=%d err=%v; want %d", len(runs), err, writers)
	}
}

func TestNewServiceCanSelectSQLiteControlPlaneBackend(t *testing.T) {
	svc, err := NewService(Config{DataRoot: t.TempDir(), StoreBackend: "sqlite", TokenSecret: "test-token-secret-0123456789"}, nil, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.store.(*SQLiteStore); !ok {
		t.Fatalf("service store=%T; want *SQLiteStore", svc.store)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNewServiceRejectsUnknownStoreBackend(t *testing.T) {
	if _, err := NewService(Config{DataRoot: t.TempDir(), StoreBackend: "postgres", TokenSecret: "test-token-secret-0123456789"}, nil, EchoExecutor{}); err == nil {
		t.Fatal("unknown store backend should fail during composition")
	}
}

func TestSQLiteStoreSeparateHandlesKeepLifecycleWritesAndIdempotencyAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.db")
	first, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	defer second.Close()
	const writers = 2
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i, store := range []*SQLiteStore{first, second} {
		wg.Add(1)
		go func(i int, store *SQLiteStore) {
			defer wg.Done()
			message := Message{ID: "cross-msg-" + string(rune('a'+i)), SessionID: "cross-session", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "hello", Metadata: map[string]string{"client_message_id": "key-" + string(rune('a'+i))}}
			run := Run{ID: "cross-run-" + string(rune('a'+i)), TenantID: message.TenantID, UserID: message.UserID, InstanceID: message.InstanceID, SessionID: message.SessionID, UserMessageID: message.ID, Status: RunStatusRunning}
			if err := store.SaveRunAdmissionWithEvents(message, run, []RunEvent{{TenantID: run.TenantID, UserID: run.UserID, InstanceID: run.InstanceID, SessionID: run.SessionID, RunID: run.ID, Type: "run.started"}}); err != nil {
				errs <- err
			}
		}(i, store)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("cross-handle lifecycle write: %v", err)
		}
	}
	runs, err := first.ListRuns("tenant", "user", "instance")
	if err != nil || len(runs) != writers {
		t.Fatalf("runs=%d err=%v; want %d", len(runs), err, writers)
	}
}

// A credential digest must survive the SQLite snapshot round trip: the read
// path rehydrates the state before every lookup, so a digest dropped from the
// snapshot turns every /api/v1/auth/token exchange into a 401. See IssueToken.
func TestSQLiteStoreCredentialSecretDigestSurvivesSnapshotReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	apiKey := "mck_digest-persist"
	apiSecret := "mcs_digest-persist"
	digest := HashSecretWithPepper(apiSecret, "")
	if digest == "" {
		t.Fatal("empty digest")
	}
	if err := store.SaveCredential(Credential{ID: "cred-digest", TenantID: "tenant", UserID: "user", Name: "persist", APIKeyHash: hashAPIKey(apiKey), APIKeyPrefix: deriveAPIKeyPrefix(apiKey), Status: CredentialStatusActive, TokenVersion: 1, SecretDigest: digest, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// A read rehydrates from the persisted snapshot; the digest must be there.
	cred, err := store.GetCredentialByAPIKey(apiKey)
	if err != nil {
		t.Fatal(err)
	}
	if cred.SecretDigest == "" {
		t.Fatal("secret digest was dropped by the snapshot round trip")
	}
	if !VerifySecretWithPepper(apiSecret, cred.SecretDigest, "") {
		t.Fatal("persisted digest does not verify the api secret")
	}
}

// IssueToken must keep working across a service restart on the SQLite
// backend: the second process rehydrates the state from the persisted
// snapshot, so the API secret digest has to be part of it.
func TestSQLiteBackendIssueTokenSurvivesServiceRestart(t *testing.T) {
	root := t.TempDir()
	newSvc := func() *Service {
		svc, err := NewService(Config{DataRoot: root, StoreBackend: "sqlite", TokenSecret: "test-token-secret-0123456789"}, nil, EchoExecutor{})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := newSvc()
	tenant, err := svc.CreateTenant(context.Background(), CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(context.Background(), CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	cred, err := svc.CreateCredential(context.Background(), CreateCredentialInput{TenantID: tenant.ID, UserID: user.ID, Name: "hub-connection"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.IssueToken(context.Background(), IssueTokenInput{APIKey: cred.APIKey, APISecret: cred.APISecret})
	if err != nil {
		t.Fatalf("issue token in the creating process: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	// Restart: a fresh service over the same state file.
	reopened := newSvc()
	defer reopened.Close()
	second, err := reopened.IssueToken(context.Background(), IssueTokenInput{APIKey: cred.APIKey, APISecret: cred.APISecret})
	if err != nil {
		t.Fatalf("issue token after restart: %v", err)
	}
	if second.AccessToken == "" || first.AccessToken == "" {
		t.Fatal("empty access token")
	}
}

func TestSQLiteStoreImportsLegacyJSONStateWithoutSecrets(t *testing.T) {
	root := t.TempDir()
	legacyPath := filepath.Join(root, "store.json")
	dbPath := filepath.Join(root, "service.db")
	legacy := `{"tenants":{"tenant":{"id":"tenant","name":"legacy"}},"credentials":{"legacy":{"id":"cred","tenant_id":"tenant","user_id":"user","api_key":"legacy-secret","status":"active"}}}`
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.GetTenant("tenant"); err != nil {
		t.Fatalf("legacy tenant was not imported: %v", err)
	}
	cred, err := store.GetCredentialByAPIKey("legacy-secret")
	if err != nil || cred.APIKeyHash == "" || cred.APIKey != "" {
		t.Fatalf("legacy credential normalization failed: %#v err=%v", cred, err)
	}
	var apiKey, apiKeyHash string
	var payload []byte
	if err := store.db.QueryRow(`SELECT api_key, api_key_hash, v FROM as_credentials`).Scan(&apiKey, &apiKeyHash, &payload); err != nil {
		t.Fatal(err)
	}
	if apiKey != "" || apiKeyHash == "" || strings.Contains(string(payload), "legacy-secret") {
		t.Fatalf("sqlite rows leaked plaintext credential: api_key=%q hash=%q payload=%s", apiKey, apiKeyHash, payload)
	}
}

func TestSQLiteStoreSeparateHandlesAssignMonotonicEventSequences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	first, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	defer second.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, store := range []*SQLiteStore{first, second} {
		wg.Add(1)
		go func(store *SQLiteStore) {
			defer wg.Done()
			_, err := store.Append(RunEvent{TenantID: "tenant", UserID: "user", RunID: "run", Type: "assistant.delta"})
			if err != nil {
				errs <- err
			}
		}(store)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("cross-handle append: %v", err)
	}
	events, err := first.ListAfter("tenant", "user", "run", 0, 10)
	if err != nil || len(events) != 2 || events[0].Sequence != 1 || events[1].Sequence != 2 {
		t.Fatalf("events=%#v err=%v; want sequences 1,2", events, err)
	}
}

func TestSQLiteStoreCrossHandleDuplicateClientMessageIsRejectedAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.db")
	first, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	defer second.Close()
	message := Message{SessionID: "session", TenantID: "tenant", UserID: "user", InstanceID: "instance", Role: MessageRoleUser, Content: "hello", Metadata: map[string]string{"client_message_id": "same"}}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, store := range []*SQLiteStore{first, second} {
		wg.Add(1)
		go func(i int, store *SQLiteStore) {
			defer wg.Done()
			candidate := message
			candidate.ID = "msg-duplicate-" + string(rune('a'+i))
			err := store.SaveMessage(candidate)
			errs <- err
		}(i, store)
	}
	wg.Wait()
	close(errs)
	successes := 0
	duplicates := 0
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrAlreadyExists):
			duplicates++
		default:
			t.Fatalf("cross-handle duplicate write: %v", err)
		}
	}
	if successes != 1 || duplicates != 1 {
		t.Fatalf("successes=%d duplicates=%d; want one of each", successes, duplicates)
	}
}

func TestSQLiteStoreIndexedIdentityLookups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lookup.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	cred := Credential{ID: "cred-rotate", TenantID: "tenant", UserID: "user", Name: "key", APIKeyHash: hashAPIKey("old-key"), Status: CredentialStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveCredential(cred); err != nil {
		t.Fatal(err)
	}
	cred.APIKeyHash = hashAPIKey("new-key")
	if err := store.SaveCredential(cred); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := store.db.QueryRow(`SELECT count(*) FROM as_credentials WHERE credential_id=?`, cred.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("credential rows=%d err=%v", n, err)
	}
	got, err := store.GetCredential("tenant", "user", cred.ID)
	if err != nil || got.APIKeyHash != cred.APIKeyHash {
		t.Fatalf("credential=%#v err=%v", got, err)
	}
	if _, err := store.GetCredentialByAPIKey("old-key"); !errors.Is(err, ErrCredentialNotFound) {
		t.Fatalf("old key err=%v", err)
	}
	session := Session{ID: "sess-1", TenantID: "tenant", UserID: "user", InstanceID: "instance", Metadata: map[string]string{"client_session_key": "stable"}, CreatedAt: now, UpdatedAt: now}
	if err := store.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	other := session
	other.ID = "sess-2"
	if err := store.SaveSession(other); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("session duplicate err=%v", err)
	}
	for i := 0; i < 30; i++ {
		message := Message{ID: "assistant-" + strings.Repeat("n", i+1), SessionID: session.ID, TenantID: session.TenantID, UserID: session.UserID, InstanceID: session.InstanceID, Role: MessageRoleAssistant, Content: strings.Repeat("payload", 40), CreatedAt: now}
		if err := store.SaveMessage(message); err != nil {
			t.Fatal(err)
		}
	}
	userMessage := Message{ID: "user-1", SessionID: session.ID, TenantID: session.TenantID, UserID: session.UserID, InstanceID: session.InstanceID, Role: MessageRoleUser, Content: "hello", Metadata: map[string]string{"client_message_id": "same"}, CreatedAt: now}
	if err := store.SaveMessage(userMessage); err != nil {
		t.Fatal(err)
	}
	userMessage.ID = "user-2"
	if err := store.SaveMessage(userMessage); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("message duplicate err=%v", err)
	}
	if _, err := store.db.Exec(`UPDATE as_sessions SET client_session_key=''`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE as_messages SET client_message_id=''`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE as_meta SET hotpath_backfill=0`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err = reopened.GetCredential("tenant", "user", cred.ID)
	if err != nil || got.APIKeyHash != cred.APIKeyHash {
		t.Fatalf("backfilled credential=%#v err=%v", got, err)
	}
	if err := reopened.SaveSession(other); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("backfilled session duplicate err=%v", err)
	}
	if err := reopened.SaveMessage(userMessage); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("backfilled message duplicate err=%v", err)
	}
}
