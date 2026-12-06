package knowledge

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// The person may have several computers, each with its own knowledge
// library and its own network, and every computer syncs its library to the
// same cloud account. A note therefore has to say which computer it came
// from: a note that mentions an intranet address is only reachable from the
// computer it was written on.
//
// The machine lives beside the source row instead of in a column of it. The
// source rows are read by many queries that spell out their columns, and a
// column there would have to travel through every one of them.
const sourceMachinesTable = `CREATE TABLE IF NOT EXISTS knowledge_source_machines (
	source_id TEXT PRIMARY KEY,
	machine_id TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY (source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
)`

// ensureKnowledgeSourceMachines creates the table that remembers the
// computer of every source. It is created on every open: the statement is
// idempotent, and a database that predates the table has to gain it.
func ensureKnowledgeSourceMachines(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	if _, err := db.ExecContext(ctx, sourceMachinesTable); err != nil {
		return err
	}
	return nil
}

// sourceMachineBackfillKey marks a library whose older notes have already
// been given a computer.
const sourceMachineBackfillKey = "source_machines_backfilled"

// StampUnnamedSources gives a computer to every note that names none.
//
// The notes that were in the library before any computer was recorded were
// written on this computer: the library lives here, and nothing said
// otherwise. It runs once per library (the marker is in knowledge_meta), so
// a note that arrives later from the cloud without a computer keeps saying
// that its origin is unknown, which is true.
//
// The first computer that names a note wins: a note that already names one
// is left alone.
func (s *SQLiteStore) StampUnnamedSources(ctx context.Context, machineID string) (int, error) {
	machineID = strings.TrimSpace(machineID)
	if s == nil || machineID == "" {
		return 0, nil
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS knowledge_meta (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		return 0, err
	}
	var marker string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM knowledge_meta WHERE key = ?`, sourceMachineBackfillKey).Scan(&marker)
	if err == nil {
		return 0, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO knowledge_source_machines (source_id, machine_id, updated_at)
		SELECT id, ?, ? FROM knowledge_sources
		WHERE id NOT IN (SELECT source_id FROM knowledge_source_machines)`,
		machineID, formatTime(time.Now().UTC()))
	if err != nil {
		return 0, err
	}
	stamped := 0
	if res != nil {
		if n, convErr := res.RowsAffected(); convErr == nil {
			stamped = int(n)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO knowledge_meta(key, value) VALUES (?, ?)`, sourceMachineBackfillKey, formatTime(time.Now().UTC())); err != nil {
		return stamped, err
	}
	return stamped, nil
}

// SetMachineID names the computer this store belongs to. Every source
// written through this store is stamped with it, so a note keeps the
// identity of the computer it was written on.
func (s *SQLiteStore) SetMachineID(machineID string) {
	if s == nil {
		return
	}
	s.machineStamp.Store(strings.TrimSpace(machineID))
}

// MachineID is the computer this store belongs to, empty when the store is
// not on a computer of the person (the cloud library).
func (s *SQLiteStore) MachineID() string {
	if s == nil {
		return ""
	}
	value, _ := s.machineStamp.Load().(string)
	return strings.TrimSpace(value)
}

// applyMachineStamp writes the computer of this store on the source when the
// source does not name one itself.
//
// A source that says where it came from keeps that answer, even when the
// answer is "no computer": a note that arrived from a computer which could
// not say which one wrote it must not be claimed by the computer that
// received it. A note that says nothing is a note this computer wrote, and
// this computer is the only one that knows that.
func (s *SQLiteStore) applyMachineStamp(source Source) Source {
	if s == nil {
		return source
	}
	if source.machineKnown {
		return source
	}
	if strings.TrimSpace(source.MachineID) != "" {
		return source
	}
	source.MachineID = s.MachineID()
	return source
}

// writeSourceMachine remembers which computer a source came from.
//
// An authoritative machine is the note's own answer about where it was
// written. It replaces a wrong one: a note that was claimed by the
// computer that received it is corrected as soon as its origin becomes
// known.
//
// An authoritative "no computer" is an answer as well: the note cannot say
// where it was written. It is recorded as such, so the computer that
// receives the note does not claim it later, when the same text is saved
// on the machine in front of the person. A computer that is already on
// record is kept: a concrete origin is better than no answer, and only a
// known origin may correct it.
//
// A machine that is only a guess never replaces a computer that is already
// on record. A note that was synced from another computer keeps that
// computer even when the person saves the same text again on the machine in
// front of them: the note was written there, and a later save on another
// computer does not rewrite where it came from.
func writeSourceMachine(ctx context.Context, tx *sql.Tx, sourceID, machineID string, authoritative bool) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil
	}
	machineID = strings.TrimSpace(machineID)
	if authoritative {
		if machineID == "" {
			// The origin is unknown, and that is what is on record.
			_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO knowledge_source_machines (source_id, machine_id, updated_at)
				VALUES (?, '', ?)`,
				sourceID, formatTime(time.Now().UTC()))
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO knowledge_source_machines (source_id, machine_id, updated_at)
			VALUES (?, ?, ?)
			ON CONFLICT(source_id) DO UPDATE SET machine_id = excluded.machine_id, updated_at = excluded.updated_at`,
			sourceID, machineID, formatTime(time.Now().UTC()))
		return err
	}
	if machineID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO knowledge_source_machines (source_id, machine_id, updated_at)
		VALUES (?, ?, ?)`,
		sourceID, machineID, formatTime(time.Now().UTC()))
	return err
}

// hydrateSourceMachines names the computer of every listed source.
func (s *SQLiteStore) hydrateSourceMachines(ctx context.Context, sources []Source) error {
	if s == nil || len(sources) == 0 {
		return nil
	}
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		if id := strings.TrimSpace(source.ID); id != "" {
			ids = append(ids, id)
		}
	}
	machines, err := s.sourceMachineRecords(ctx, ids)
	if err != nil {
		return err
	}
	for i := range sources {
		// The record is the truth about where the note was written, also
		// when it says that nobody knows.
		if machine, ok := machines[sources[i].ID]; ok {
			sources[i].MachineID = machine
		}
	}
	return nil
}

// hydrateSearchResultMachines names the computer every hit came from. The
// person may have several computers, and a hit that does not say which one
// cannot be told apart from a hit about the computer in front of them.
func (s *SQLiteStore) hydrateSearchResultMachines(ctx context.Context, results []SearchResult) error {
	if s == nil || len(results) == 0 {
		return nil
	}
	ids := make([]string, 0, len(results))
	for _, result := range results {
		if id := strings.TrimSpace(result.Source.ID); id != "" {
			ids = append(ids, id)
		}
	}
	machines, err := s.sourceMachineRecords(ctx, ids)
	if err != nil {
		return err
	}
	for i := range results {
		if machine, ok := machines[results[i].Source.ID]; ok {
			results[i].Source.MachineID = machine
		}
	}
	return nil
}

// SourceMachines maps source ids to the computers those sources came from.
// A source without a machine is absent from the map: a note that cannot say
// where it was written names no computer.
func (s *SQLiteStore) SourceMachines(ctx context.Context, sourceIDs []string) (map[string]string, error) {
	records, err := s.sourceMachineRecords(ctx, sourceIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(records))
	for sourceID, machineID := range records {
		if machineID != "" {
			out[sourceID] = machineID
		}
	}
	return out, nil
}

// sourceMachineBatchSize keeps one statement within what SQLite accepts.
// A library holds thousands of notes, and a statement with thousands of
// placeholders is more than the driver takes.
const sourceMachineBatchSize = 500

// sourceMachineRecords maps source ids to the computer on record for them.
//
// A note that cannot say where it was written is present with an empty
// value: the record says the origin is unknown, and the computer that
// received the note must not claim it.
func (s *SQLiteStore) sourceMachineRecords(ctx context.Context, sourceIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if s == nil || len(sourceIDs) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(sourceIDs))
	seen := map[string]bool{}
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	for start := 0; start < len(ids); start += sourceMachineBatchSize {
		end := start + sourceMachineBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := make([]interface{}, 0, len(batch))
		for _, id := range batch {
			args = append(args, id)
		}
		rows, err := s.db.QueryContext(ctx, `SELECT source_id, machine_id FROM knowledge_source_machines WHERE source_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var sourceID, machineID string
			if err := rows.Scan(&sourceID, &machineID); err != nil {
				rows.Close()
				return nil, err
			}
			out[sourceID] = strings.TrimSpace(machineID)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
