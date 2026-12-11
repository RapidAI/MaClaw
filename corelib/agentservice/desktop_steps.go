package agentservice

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// DesktopStepper is the service database this process already opened.
// A memory store has no step journal. The table is not a workflow engine:
// it has no scheduler, no retry count, and no next fire. schema_version of
// agentservice_state stays 1.
type DesktopStepper interface {
	RunDesktopStep(step desktopbot.Step, command string, run func() (string, error)) (text string, replayed bool, err error)
	// RunAuthorized is the server permit path. cap_mcp should use this with
	// an EffectPermit instead of a model tool-call id.
	RunAuthorized(permit desktopbot.EffectPermit, command string, run func() (string, error)) (text string, replayed bool, err error)
	ResumeDesktopRound(runID, progressNext string) (desktopbot.ResumePlan, error)
	FinishedDesktopStep(key string) (text string, done bool, err error)
}

// DesktopDeliveryLedger is the durable record of the files that actually
// reached the person. A delivery is materialized on the reply that is
// published, so the step journal alone cannot tell "the file is with the
// person" from "the tool returned and that reply was never published". The
// ledger is written when the reply is published and read before a delivery is
// materialized again.
type DesktopDeliveryLedger interface {
	RecordDesktopDelivery(runID, fingerprint, name string) error
	DesktopDeliveryPublished(runID, fingerprint string) (bool, error)
}

// DesktopDeliveryPathLedger is the optional extension of the delivery
// ledger. It remembers WHERE a delivered file is and WHICH chat session
// received it. The name is what a continuation needs to reuse the file
// instead of rebuilding the whole pipeline, and the session is what tells a
// second copy of the same name apart from a fresh request.
//
// It is optional on purpose: a store that does not keep this extra fact
// still serves the ledger contract above.
type DesktopDeliveryPathLedger interface {
	// RecordDesktopDeliveryPath remembers a delivery that is not published
	// yet: the file is on the desktop, but the reply carrying it has not
	// gone out. The path is what a continuation needs to hand the same file
	// over again.
	RecordDesktopDeliveryPath(runID, fingerprint, name, path, sessionID string) error
	// RecordDesktopDeliveryPublishedPath remembers a delivery that reached
	// the person, with the file's path and the chat session it went to.
	RecordDesktopDeliveryPublishedPath(runID, fingerprint, name, path, sessionID string) error
	// DesktopDeliveryPublishedInSession reports that this chat already
	// received a file under this name.
	DesktopDeliveryPublishedInSession(sessionID, name string) (found bool, path string, err error)
	// DesktopDeliveryPath reports where a delivered file of this run is.
	DesktopDeliveryPath(runID, fingerprint string) (string, bool, error)
}

// DesktopDeliveredArtifacts is the optional extension that reports where the
// files a run delivered are. The ledger keeps the path; the reply that
// carried the bytes does not, and it must not: a cloud path in a person
// facing reply is a path the person cannot open.
type DesktopDeliveredArtifacts interface {
	DesktopDeliveredArtifactPaths(runID string) (map[string]string, error)
}

// DesktopStepper returns the sqlite step journal, or nil when this service
// has no database. Resume does not send and does not persist from EndDesktopRound.
func (s *Service) DesktopStepper() DesktopStepper {
	if s == nil {
		return nil
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return nil
	}
	return db
}

// SetCommitmentCheckpointFactProvider installs the host environment observer
// used at committed desktop-step boundaries. It must be configured before
// execution starts; facts are filtered for secret-looking keys and persisted
// only as small recovery references.
func (s *Service) SetCommitmentCheckpointFactProvider(provider func(ctx context.Context, runID string) map[string]string) {
	if s == nil {
		return
	}
	if db, ok := s.store.(*SQLiteStore); ok && db != nil {
		db.checkpointFactProvider = provider
	}
}

// The row is one future Temporal step result. This commit does not install
// Temporal. The table stops at step number, tool, idempotency key, result,
// and done.
func (s *SQLiteStore) ensureDesktopStepTableLocked() error {
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS desktop_step_journal (
  idempotency_key TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  step_no INTEGER NOT NULL,
  tool TEXT NOT NULL,
  result TEXT NOT NULL,
  done INTEGER NOT NULL
)`)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS desktop_step_journal_run ON desktop_step_journal(run_id, step_no)`)
	if err != nil {
		return err
	}
	// Reconcile abandoned prepared rows. done=0 is written before run(); a
	// prepared row this live process is still running stays in liveSteps. Any
	// other prepared row belongs to a dead attempt: its side effect may or may
	// not have run, so it is reconciled to unknown (3) and never replayed.
	rows, qerr := s.db.Query(`SELECT idempotency_key FROM desktop_step_journal WHERE done=0`)
	if qerr != nil {
		return qerr
	}
	var stale []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		if _, live := s.liveSteps[key]; !live {
			stale = append(stale, key)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, key := range stale {
		if _, err := s.db.Exec(`UPDATE desktop_step_journal SET done=3 WHERE idempotency_key=? AND done=0`, key); err != nil {
			return err
		}
		_, _ = s.db.Exec(`UPDATE execution_steps SET status='unknown',finished_at=? WHERE idempotency_key=? AND status='started'`, time.Now().UTC().Unix(), key)
	}
	return nil
}

func (s *SQLiteStore) guardDesktopStepsLocked() error {
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	if desktopbot.JournalOnVM(s.path) {
		return desktopbot.ErrJournalOnVM
	}
	return nil
}

// ensureDesktopDeliveryLedgerLocked creates the ledger of files that reached
// the person. It is server state next to the step journal: a delivery that
// is only remembered in the journal says the tool returned, not that the
// person has the file.
func (s *SQLiteStore) ensureDesktopDeliveryLedgerLocked() error {
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS desktop_delivery_ledger (
  run_id TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  path TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  published INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (run_id, fingerprint)
)`)
	if err != nil {
		return err
	}
	// A ledger written by an older binary has no path and no session. Those
	// two columns are what let a later turn hand the same file over again
	// instead of rebuilding it, so they are added in place.
	for _, col := range []struct{ name, ddl string }{
		{"path", `ALTER TABLE desktop_delivery_ledger ADD COLUMN path TEXT NOT NULL DEFAULT ''`},
		{"session_id", `ALTER TABLE desktop_delivery_ledger ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`},
		{"published", `ALTER TABLE desktop_delivery_ledger ADD COLUMN published INTEGER NOT NULL DEFAULT 1`},
	} {
		has, err := s.desktopDeliveryLedgerHasColumnLocked(col.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := s.db.Exec(col.ddl); err != nil {
			return err
		}
	}
	return nil
}

// desktopDeliveryLedgerHasColumnLocked reports whether the ledger already
// carries a column. An older ledger is migrated in place, so the check has
// to be the schema's own answer and not a version counter.
func (s *SQLiteStore) desktopDeliveryLedgerHasColumnLocked(name string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(desktop_delivery_ledger)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(strings.TrimSpace(colName), strings.TrimSpace(name)) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// RecordDesktopDelivery remembers that a reply carrying this file reached the
// person. It is written when the reply is published, so a delivery whose
// reply never went out leaves no record and may be delivered again.
func (s *SQLiteStore) RecordDesktopDelivery(runID, fingerprint, name string) error {
	if s == nil {
		return ErrServiceClosed
	}
	runID = strings.TrimSpace(runID)
	fingerprint = strings.TrimSpace(fingerprint)
	if runID == "" || fingerprint == "" {
		return fmt.Errorf("a delivered file needs a run id and a fingerprint")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO desktop_delivery_ledger(run_id,fingerprint,name,created_at,published) VALUES(?,?,?,?,1) ON CONFLICT(run_id,fingerprint) DO UPDATE SET name=excluded.name,published=1`,
		runID, fingerprint, strings.TrimSpace(name), time.Now().UTC().Unix())
	return err
}

// RecordDesktopDeliveryPath remembers a delivery that has NOT reached the
// person yet: the file is on the desktop, but the reply that carries it has
// not gone out. The path is what lets a continuation hand the same file
// over again instead of generating a second copy under the same name.
//
// The row stays unpublished until the reply is published. A delivery whose
// reply never went out must stay deliverable.
func (s *SQLiteStore) RecordDesktopDeliveryPath(runID, fingerprint, name, path, sessionID string) error {
	if s == nil {
		return ErrServiceClosed
	}
	runID = strings.TrimSpace(runID)
	fingerprint = strings.TrimSpace(fingerprint)
	if runID == "" || fingerprint == "" {
		return fmt.Errorf("a delivered file needs a run id and a fingerprint")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO desktop_delivery_ledger(run_id,fingerprint,name,created_at,path,session_id,published) VALUES(?,?,?,?,?,?,0) ON CONFLICT(run_id,fingerprint) DO UPDATE SET name=excluded.name,path=excluded.path,session_id=excluded.session_id`,
		runID, fingerprint, strings.TrimSpace(name), time.Now().UTC().Unix(), strings.TrimSpace(path), strings.TrimSpace(sessionID))
	return err
}

// RecordDesktopDeliveryPublishedPath remembers that this file reached the
// person, with the file's path and the chat session it went to.
func (s *SQLiteStore) RecordDesktopDeliveryPublishedPath(runID, fingerprint, name, path, sessionID string) error {
	if s == nil {
		return ErrServiceClosed
	}
	runID = strings.TrimSpace(runID)
	fingerprint = strings.TrimSpace(fingerprint)
	if runID == "" || fingerprint == "" {
		return fmt.Errorf("a delivered file needs a run id and a fingerprint")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO desktop_delivery_ledger(run_id,fingerprint,name,created_at,path,session_id,published) VALUES(?,?,?,?,?,?,1) ON CONFLICT(run_id,fingerprint) DO UPDATE SET name=excluded.name,path=excluded.path,session_id=excluded.session_id,published=1`,
		runID, fingerprint, strings.TrimSpace(name), time.Now().UTC().Unix(), strings.TrimSpace(path), strings.TrimSpace(sessionID))
	return err
}

// DesktopDeliveryPublishedInSession reports that this chat session already
// received a file under this name. It is the answer to "would this be a
// second copy of the same report": the name is the identity, because a
// report delivered under one name is one report.
func (s *SQLiteStore) DesktopDeliveryPublishedInSession(sessionID, name string) (bool, string, error) {
	if s == nil {
		return false, "", ErrServiceClosed
	}
	sessionID = strings.TrimSpace(sessionID)
	name = strings.TrimSpace(name)
	if sessionID == "" || name == "" {
		return false, "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return false, "", err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return false, "", err
	}
	var path string
	err := s.db.QueryRow(`SELECT path FROM desktop_delivery_ledger WHERE session_id=? AND name=? AND published=1 ORDER BY created_at DESC LIMIT 1`, sessionID, name).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		// A ledger written before the session column existed knows the run,
		// and the run knows its session. The older deliveries count too:
		// they reached the person in this same chat.
		err = s.db.QueryRow(`SELECT l.path FROM desktop_delivery_ledger l JOIN as_runs r ON r.k=l.run_id WHERE r.session_id=? AND l.name=? AND l.published=1 ORDER BY l.created_at DESC LIMIT 1`, sessionID, name).Scan(&path)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return false, "", nil
		}
		return false, "", err
	}
	return true, path, nil
}

// DesktopDeliveryPath reports where a delivered file of this run is.
func (s *SQLiteStore) DesktopDeliveryPath(runID, fingerprint string) (string, bool, error) {
	if s == nil {
		return "", false, ErrServiceClosed
	}
	runID = strings.TrimSpace(runID)
	fingerprint = strings.TrimSpace(fingerprint)
	if runID == "" || fingerprint == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return "", false, err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return "", false, err
	}
	var path string
	err := s.db.QueryRow(`SELECT path FROM desktop_delivery_ledger WHERE run_id=? AND fingerprint=?`, runID, fingerprint).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	return path, true, nil
}

// DesktopDeliveryPublished reports that this exact file already reached the
// person in this run. A turn continued after a restart uses it to keep the
// file from arriving twice.
func (s *SQLiteStore) DesktopDeliveryPublished(runID, fingerprint string) (bool, error) {
	if s == nil {
		return false, ErrServiceClosed
	}
	runID = strings.TrimSpace(runID)
	fingerprint = strings.TrimSpace(fingerprint)
	if runID == "" || fingerprint == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return false, err
	}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return false, err
	}
	var name string
	err := s.db.QueryRow(`SELECT name FROM desktop_delivery_ledger WHERE run_id=? AND fingerprint=? AND published=1`, runID, fingerprint).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// FinishedDesktopStep returns the recorded result only when that key is done.
func (s *SQLiteStore) FinishedDesktopStep(key string) (string, bool, error) {
	if s == nil {
		return "", false, ErrServiceClosed
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return "", false, err
	}
	if err := s.ensureDesktopStepTableLocked(); err != nil {
		return "", false, err
	}
	text, done, err := s.finishedDesktopStepLocked(key)
	if err != nil || !done {
		return "", false, err
	}
	return text, true, nil
}

// finishedDesktopStepLocked returns the recorded result only when the key is
// committed (done=1). It also reports the raw done flag so RunDesktopStep can
// tell a replayable miss from a prepared or unknown row it must not rerun.
func (s *SQLiteStore) finishedDesktopStepLocked(key string) (string, bool, error) {
	var result string
	var done int
	err := s.db.QueryRow(`SELECT result, done FROM desktop_step_journal WHERE idempotency_key=?`, key).Scan(&result, &done)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if done != 1 {
		return "", false, nil
	}
	return result, true, nil
}

// desktopStepStateLocked returns the raw done flag for a key, or -1 when the
// journal has no row for it. done: 0 prepared, 1 committed, 2 failed, 3 unknown.
func (s *SQLiteStore) desktopStepStateLocked(key string) (int, error) {
	var done int
	err := s.db.QueryRow(`SELECT done FROM desktop_step_journal WHERE idempotency_key=?`, key).Scan(&done)
	if errors.Is(err, sql.ErrNoRows) {
		return -1, nil
	}
	if err != nil {
		return -1, err
	}
	return done, nil
}

// desktopStepCandidateKeys returns the primary key followed by compatibility
// aliases. The primary key is the only write key; aliases are read so a
// semantic-key deployment still honors rows written by call-id-key binaries.
func desktopStepCandidateKeys(step desktopbot.Step) []string {
	out := []string{}
	seen := map[string]struct{}{}
	for _, key := range append([]string{step.Key}, step.CompatKeys...) {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// SaveDesktopStep inserts one completed step. The first result for a key
// sticks. A failed step is not stored. schema_version is not changed.
func (s *SQLiteStore) SaveDesktopStep(step desktopbot.Step) (desktopbot.Step, error) {
	if s == nil {
		return step, ErrServiceClosed
	}
	if !step.Done {
		return step, fmt.Errorf("a desktop step is stored only after it succeeds")
	}
	step.Key = strings.TrimSpace(step.Key)
	if step.Key == "" {
		return step, fmt.Errorf("desktop step key is empty")
	}
	step.RunID = strings.TrimSpace(step.RunID)
	if step.RunID == "" {
		return step, fmt.Errorf("desktop step run id is empty")
	}
	step.Tool = desktopbot.EffectName(step.Tool, "")
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return step, err
	}
	if err := s.ensureDesktopStepTableLocked(); err != nil {
		return step, err
	}
	if step.Number <= 0 {
		var max sql.NullInt64
		if err := s.db.QueryRow(`SELECT MAX(step_no) FROM desktop_step_journal WHERE run_id=?`, step.RunID).Scan(&max); err != nil {
			return step, err
		}
		if max.Valid {
			step.Number = int(max.Int64) + 1
		} else {
			step.Number = 1
		}
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO desktop_step_journal(idempotency_key, run_id, step_no, tool, result, done) VALUES(?,?,?,?,?,1)`,
		step.Key, step.RunID, step.Number, step.Tool, step.Result)
	if err != nil {
		return step, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var done int
		stored := desktopbot.Step{Key: step.Key}
		err := s.db.QueryRow(`SELECT run_id, step_no, tool, result, done FROM desktop_step_journal WHERE idempotency_key=?`, step.Key).Scan(
			&stored.RunID, &stored.Number, &stored.Tool, &stored.Result, &done)
		if err != nil {
			return step, err
		}
		stored.Done = done == 1
		return stored, nil
	}
	return step, nil
}

// ListDesktopSteps returns the completed steps of one run, in step order.
func (s *SQLiteStore) ListDesktopSteps(runID string) ([]desktopbot.Step, error) {
	if s == nil {
		return nil, ErrServiceClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return nil, err
	}
	if err := s.ensureDesktopStepTableLocked(); err != nil {
		return nil, err
	}
	// Only committed steps (done=1) count toward a resume point. Prepared,
	// failed, and unknown rows never mark a step as completed.
	rows, err := s.db.Query(`SELECT idempotency_key, run_id, step_no, tool, result, done FROM desktop_step_journal WHERE run_id=? AND done=1 ORDER BY step_no, idempotency_key`, strings.TrimSpace(runID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []desktopbot.Step
	for rows.Next() {
		var step desktopbot.Step
		var done int
		if err := rows.Scan(&step.Key, &step.RunID, &step.Number, &step.Tool, &step.Result, &done); err != nil {
			return nil, err
		}
		step.Done = done == 1
		out = append(out, step)
	}
	return out, rows.Err()
}

func executionStepEffectClass(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "email", "charge", "send_to_user":
		return "non_idempotent"
	case "install", "git push", "docker compose up", "delivery":
		return "idempotent_mutation"
	default:
		return "external_unknown"
	}
}

func executionStepArgsHash(command string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(command)))
	return fmt.Sprintf("%x", sum[:])
}

// writeExecutionStepStart dual-writes the normalized execution_steps row while
// the legacy desktop journal remains the compatibility/read path. It is a
// best-effort projection: pre-commitment legacy runs simply have no row.
func (s *SQLiteStore) writeExecutionStepStart(runID string, number int, tool, action, key, command string) {
	var commitmentID string
	var epoch int
	if err := s.db.QueryRow(`SELECT commitment_id,execution_epoch FROM worker_leases WHERE run_id=? AND status='active' ORDER BY created_at DESC LIMIT 1`, runID).Scan(&commitmentID, &epoch); err != nil {
		return
	}
	now := time.Now().UTC().Unix()
	_, _ = s.db.Exec(`INSERT INTO execution_steps(commitment_id,run_id,execution_epoch,step_number,tool_name,action_name,effect_class,idempotency_key,args_hash,status,started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(run_id,step_number) DO UPDATE SET execution_epoch=excluded.execution_epoch,tool_name=excluded.tool_name,action_name=excluded.action_name,effect_class=excluded.effect_class,idempotency_key=excluded.idempotency_key,args_hash=excluded.args_hash,status='started',started_at=excluded.started_at,finished_at=0,result_summary=''`, commitmentID, runID, epoch, number, tool, action, executionStepEffectClass(tool), key, executionStepArgsHash(command), "started", now)
}

func (s *SQLiteStore) finishExecutionStep(key, status, result string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	if r := []rune(result); len(r) > 500 {
		result = string(r[:500])
	}
	_, _ = s.db.Exec(`UPDATE execution_steps SET status=?,result_summary=?,finished_at=? WHERE idempotency_key=?`, status, result, time.Now().UTC().Unix(), key)
}

// RunDesktopStep runs a side effect once. The confirmation to run and the
// effect claim are committed in the same critical section: a prepared row is
// written before run() is allowed to dial, so a crash can never leave a real
// side effect with no journal row. The same committed key returns the recorded
// result and does not call run. Compatibility aliases are consulted before
// any new attempt, but only the primary key is written for new rows. A
// read-only step always runs and is not stored. An empty key is not stored.
//
// A prepared or unknown row is never replayed: prepared means this process is
// still running it, and unknown means a dead attempt may already have run the
// side effect. A failed run (done=2) is a clean retryable miss and may run
// again.
func (s *SQLiteStore) RunDesktopStep(step desktopbot.Step, command string, run func() (string, error)) (string, bool, error) {
	if s == nil {
		return "", false, ErrServiceClosed
	}
	if run == nil {
		return "", false, fmt.Errorf("desktop step has no body")
	}
	if !step.Journaled && !desktopbot.SideEffect(step.Tool, command) {
		text, err := run()
		return text, false, err
	}
	keys := desktopStepCandidateKeys(step)
	s.mu.Lock()
	err := s.guardDesktopStepsLocked()
	if err == nil && strings.TrimSpace(step.Key) != "" {
		err = s.ensureDesktopStepTableLocked()
	}
	if len(keys) == 0 {
		s.mu.Unlock()
		text, err := run()
		return text, false, err
	}
	key := keys[0]
	if err := s.ensureDesktopStepTableLocked(); err != nil {
		s.mu.Unlock()
		return "", false, err
	}
	states := make(map[string]int, len(keys))
	for _, candidate := range keys {
		state, stateErr := s.desktopStepStateLocked(candidate)
		if stateErr != nil {
			s.mu.Unlock()
			return "", false, stateErr
		}
		states[candidate] = state
	}
	// A prepared/unknown alias wins over every other state. It means some
	// attempt may already have performed the effect; even if another alias was
	// later committed, this is a reconciliation fact rather than permission to
	// dial again.
	for _, candidate := range keys {
		if states[candidate] != 0 && states[candidate] != 3 {
			continue
		}
		if step.Materialized {
			// A materialized effect is not lost when its attempt died: the
			// bytes only reach the person when the reply is published, and a
			// dead attempt never published one. The file has to be
			// materialized again on the reply that is published now. A row
			// this process is still running stays refused.
			if states[candidate] == 0 {
				if _, live := s.liveSteps[candidate]; live {
					s.mu.Unlock()
					return "", false, desktopbot.ErrStepOutcomeUnknown
				}
			}
			continue
		}
		s.mu.Unlock()
		return "", false, desktopbot.ErrStepOutcomeUnknown
	}
	for _, candidate := range keys {
		if states[candidate] != 1 {
			continue
		}
		if step.Materialized {
			// Committed, but the effect is on a reply that may never have
			// been published. The body runs again and re-materializes the
			// bytes on the reply this turn publishes.
			break
		}
		// Committed: replay the recorded result, never re-dial. Compatibility
		// rows are read here but not rewritten; new attempts use the primary key.
		text, done, ferr := s.finishedDesktopStepLocked(candidate)
		s.mu.Unlock()
		if ferr != nil {
			return "", false, ferr
		}
		if !done {
			return "", false, fmt.Errorf("desktop step %s state changed under the journal lock", candidate)
		}
		return text, true, nil
	}
	var err error
	// state -1 (no row) or 2 (failed): claim the step by writing a prepared
	// row in the same critical section that decides run() may dial.
	runID := strings.TrimSpace(step.RunID)
	tool := desktopbot.EffectName(step.Tool, command)
	number := step.Number
	if number <= 0 {
		var max sql.NullInt64
		if err := s.db.QueryRow(`SELECT MAX(step_no) FROM desktop_step_journal WHERE run_id=?`, runID).Scan(&max); err != nil {
			s.mu.Unlock()
			return "", false, err
		}
		if max.Valid {
			number = int(max.Int64) + 1
		} else {
			number = 1
		}
	}
	s.liveSteps[key] = struct{}{}
	if _, err := s.db.Exec(`INSERT INTO desktop_step_journal(idempotency_key, run_id, step_no, tool, result, done) VALUES(?,?,?,?,?,0) ON CONFLICT(idempotency_key) DO UPDATE SET run_id=excluded.run_id, step_no=excluded.step_no, tool=excluded.tool, done=0, result=''`,
		key, runID, number, tool, ""); err != nil {
		delete(s.liveSteps, key)
		s.mu.Unlock()
		return "", false, err
	}
	s.writeExecutionStepStart(runID, number, tool, strings.TrimSpace(step.Tool), key, command)
	s.mu.Unlock()

	text, runErr := run()

	s.mu.Lock()
	if runErr == nil {
		// Commit: the side effect is confirmed done with its recorded result.
		_, err = s.db.Exec(`UPDATE desktop_step_journal SET result=?, done=1 WHERE idempotency_key=?`, text, key)
	} else {
		// Failed is a clean, retryable miss: the side effect did not happen.
		_, err = s.db.Exec(`UPDATE desktop_step_journal SET done=2 WHERE idempotency_key=?`, key)
	}
	if runErr == nil {
		s.finishExecutionStep(key, "succeeded", text)
	} else {
		s.finishExecutionStep(key, "failed", "")
	}
	delete(s.liveSteps, key)
	s.mu.Unlock()
	if err != nil {
		return "", false, err
	}
	if runErr != nil {
		return text, false, runErr
	}
	s.saveDesktopStepCheckpoint(context.Background(), runID, number, tool, key)
	return text, false, nil
}

func sanitizedCheckpointFacts(ctx context.Context, provider func(context.Context, string) map[string]string, runID string) map[string]string {
	out := map[string]string{}
	if provider == nil {
		return out
	}
	defer func() {
		// A host observer bug must never turn a committed step into a failed
		// checkpoint edge.
		if recover() != nil {
			out = map[string]string{}
		}
	}()
	facts := provider(ctx, runID)
	for key, value := range facts {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" || len(key) > 64 {
			continue
		}
		secretish := strings.Contains(key, "secret") || strings.Contains(key, "token") || strings.Contains(key, "password") || strings.Contains(key, "cookie") || strings.Contains(key, "credential")
		if secretish {
			continue
		}
		valid := true
		for _, r := range key {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' {
				continue
			}
			valid = false
			break
		}
		if !valid {
			continue
		}
		value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
		if len(value) > 240 {
			value = value[:240]
		}
		if value != "" {
			out[key] = value
		}
	}
	return out
}

// saveDesktopStepCheckpoint is the execution-time checkpoint edge. The journal
// row is the authoritative side-effect fact; this checkpoint is its recovery
// projection, written only while the same run still owns the commitment epoch.
func (s *SQLiteStore) saveDesktopStepCheckpoint(ctx context.Context, runID string, stepNo int, tool, key string) {
	if s == nil || strings.TrimSpace(runID) == "" {
		return
	}
	lease, err := s.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		return
	}
	c, err := s.GetCommitment(ctx, lease.CommitmentID)
	if err != nil {
		return
	}
	summary, _ := s.DesktopStepRecoverySummary(runID)
	effect := strings.TrimSpace(tool + ":" + key)
	mustNotRepeat, _ := json.Marshal(summary.CompletedEffects)
	unknownEffects, _ := json.Marshal(summary.UnknownEffects)
	if string(unknownEffects) == "null" {
		unknownEffects = []byte("[]")
	}
	externalRefs := map[string]string{"run_id": strings.TrimSpace(runID)}
	if len(summary.DeliveredArtifacts) > 0 {
		// The files a continuation may deliver again. They are named so the
		// brief can tell the model what already exists instead of leaving it
		// to rebuild the whole pipeline.
		externalRefs["delivered_artifacts"] = strings.Join(summary.DeliveredArtifacts, "；")
	}
	for k, v := range sanitizedCheckpointFacts(ctx, s.checkpointFactProvider, runID) {
		externalRefs[k] = v
	}
	externalRefsJSON, _ := json.Marshal(externalRefs)
	cp := CommitmentCheckpoint{
		CommitmentID:      c.ID,
		ExecutionEpoch:    lease.ExecutionEpoch,
		SpecVersion:       c.SpecVersion,
		GoalSummary:       firstNonEmpty(c.CurrentSpec, c.OriginalRequest),
		WhereWeAre:        fmt.Sprintf("committed desktop step %d (%s)", stepNo, effect),
		NextSafeAction:    "continue after the committed step; do not repeat steps listed in must_not_repeat",
		LastCompletedStep: summary.LastCompletedStep,
		CurrentStep:       summary.CurrentStep,
		ArtifactRefs:      "[]",
		ExternalRefs:      string(externalRefsJSON),
		MustNotRepeat:     string(mustNotRepeat),
		UnknownEffects:    string(unknownEffects),
		RecoveryHint:      "checkpoint written at a committed desktop step boundary",
	}
	_ = s.SaveCheckpoint(ctx, cp)
}

// ResumeDesktopRound starts at the step after the last completed one.
// It does not call send_to_user. The progress line stays the display line.
func (s *SQLiteStore) ResumeDesktopRound(runID, progressNext string) (desktopbot.ResumePlan, error) {
	steps, err := s.ListDesktopSteps(runID)
	if err != nil {
		return desktopbot.ResumePlan{}, err
	}
	plan := desktopbot.ResumeExecution("", desktopbot.Sections{NextStep: progressNext}, steps)
	plan.Sentence = ""
	return plan, nil
}

// DesktopStepRecoverySummary is the side-effect boundary a commitment
// checkpoint needs. Unknown rows are the steps a dead attempt may already have
// performed; they are names/keys for reconciliation, never a retry order.
type DesktopStepRecoverySummary struct {
	LastCompletedStep int      `json:"last_completed_step"`
	CurrentStep       int      `json:"current_step"`
	CompletedEffects  []string `json:"completed_effects"`
	UnknownEffects    []string `json:"unknown_effects"`
	// DeliveredArtifacts are the files a deliver step produced. A delivery
	// is not a machine side effect: the bytes reach the person when the
	// reply is published. The list names the files a continuation may
	// deliver again, instead of telling it not to repeat them.
	DeliveredArtifacts []string `json:"delivered_artifacts"`
}

func (s *SQLiteStore) DesktopStepRecoverySummary(runID string) (DesktopStepRecoverySummary, error) {
	out := DesktopStepRecoverySummary{}
	if s == nil || strings.TrimSpace(runID) == "" {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return out, err
	}
	if err := s.ensureDesktopStepTableLocked(); err != nil {
		return out, err
	}
	// Where the delivered files are. The ledger keeps it, because the
	// person facing reply must not carry a cloud path.
	paths := s.desktopDeliveredArtifactPathsLocked(runID)
	rows, err := s.db.Query(`SELECT step_no,tool,idempotency_key,done,result FROM desktop_step_journal WHERE run_id=? ORDER BY step_no,idempotency_key`, strings.TrimSpace(runID))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var stepNo, done int
		var tool, key, result string
		if err := rows.Scan(&stepNo, &tool, &key, &done, &result); err != nil {
			return out, err
		}
		if stepNo > out.CurrentStep {
			out.CurrentStep = stepNo
		}
		if done == 1 {
			if stepNo > out.LastCompletedStep {
				out.LastCompletedStep = stepNo
			}
			if desktopbot.MaterializedEffect(tool) {
				// A delivery is not "never repeat": the person may never have
				// received it, because the file only travels with a published
				// reply. It is named as an artifact instead.
				if name := desktopDeliveredArtifactName(result); name != "" {
					out.DeliveredArtifacts = append(out.DeliveredArtifacts, desktopDeliveredArtifactLabel(name, paths[name]))
				}
				continue
			}
			out.CompletedEffects = append(out.CompletedEffects, strings.TrimSpace(tool+":"+key))
		}
		if done == 3 {
			if desktopbot.MaterializedEffect(tool) {
				// A delivery whose attempt died is not a side effect to
				// reconcile with a person: the file is materialized again on
				// the reply that is published now. Holding the whole resume
				// for a file the person never received would be worse.
				continue
			}
			out.UnknownEffects = append(out.UnknownEffects, strings.TrimSpace(tool+":"+key))
		}
	}
	return out, rows.Err()
}

// desktopDeliveredArtifactName reads the file name out of a recorded
// delivery result: "Delivered 北京今日天气报告.pdf (90072 bytes) on this chat
// reply.". The name is what a continuation needs; the size is noise.
func desktopDeliveredArtifactName(result string) string {
	text := strings.TrimSpace(result)
	if text == "" {
		return ""
	}
	at := strings.Index(text, "Delivered ")
	if at < 0 {
		return ""
	}
	rest := strings.TrimSpace(text[at+len("Delivered "):])
	if end := strings.Index(rest, " ("); end > 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

// desktopDeliveredArtifactLabel is what a continuation brief shows: the
// name, and the path when the delivery recorded one. A name without a path
// cannot be reused, so it is shown on its own only when there is no path.
func desktopDeliveredArtifactLabel(name, path string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return name
	}
	return name + "（" + path + "）"
}

// DesktopDeliveredArtifactPaths reports where the files this run delivered
// are, by name. The ledger keeps the path: the reply that carried the bytes
// must not, because a cloud path in a person facing reply is a path the
// person cannot open.
func (s *SQLiteStore) DesktopDeliveredArtifactPaths(runID string) (map[string]string, error) {
	out := map[string]string{}
	if s == nil || strings.TrimSpace(runID) == "" {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardDesktopStepsLocked(); err != nil {
		return out, err
	}
	return s.desktopDeliveredArtifactPathsLocked(runID), nil
}

// desktopDeliveredArtifactPathsLocked reads the paths of one run's
// deliveries out of the ledger.
func (s *SQLiteStore) desktopDeliveredArtifactPathsLocked(runID string) map[string]string {
	out := map[string]string{}
	if err := s.ensureDesktopDeliveryLedgerLocked(); err != nil {
		return out
	}
	rows, err := s.db.Query(`SELECT name,path FROM desktop_delivery_ledger WHERE run_id=? AND path<>''`, strings.TrimSpace(runID))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var name, path string
		if err := rows.Scan(&name, &path); err != nil {
			return out
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out[name] = path
	}
	return out
}
