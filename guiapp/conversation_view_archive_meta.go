package guiapp

import (
	"database/sql"
	"fmt"
	"strings"
)

// aiAssistantUIArchiveMeta is the lightweight index of one archived UI-state
// row. It carries everything the hot/archive window needs to place a row
// (identity, role, stay-hot flags, local scope) without decoding its content or
// reasoning fields into maps. Callers load the payload only for rows that
// actually move or are returned.
type aiAssistantUIArchiveMeta struct {
	Position  int
	ID        string
	Role      string
	Local     bool
	Signature string
	StayHot   bool
}

type aiUIArchiveSlotFields struct {
	unfinishedNonEmpty   bool
	unfinishedStatus     string
	confirmationNonEmpty bool
	confirmationStatus   string
}

// loadAIAssistantUIArchiveMeta returns the ordered archive row metadata and
// whether it is safe to use the metadata window path. Rows with a missing or
// duplicate message id fall back to the full-map path so legacy/rewrite
// handling stays intact.
func loadAIAssistantUIArchiveMeta(db *sql.DB) ([]aiAssistantUIArchiveMeta, bool, error) {
	rows, err := db.Query(`SELECT position, message_id, role, COALESCE(session_key, ''), signature
		FROM ai_assistant_ui_messages WHERE location=? ORDER BY position`, aiAssistantUIArchiveLocation)
	if err != nil {
		return nil, false, err
	}
	metas := make([]aiAssistantUIArchiveMeta, 0)
	seen := map[string]struct{}{}
	valid := true
	for rows.Next() {
		var meta aiAssistantUIArchiveMeta
		var sessionKey string
		if err := rows.Scan(&meta.Position, &meta.ID, &meta.Role, &sessionKey, &meta.Signature); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		meta.ID = strings.TrimSpace(meta.ID)
		meta.Local = aiUILocalSessionKey(sessionKey)
		metas = append(metas, meta)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, false, err
	}
	_ = rows.Close()
	for i := range metas {
		id := strings.TrimSpace(metas[i].ID)
		if id == "" {
			valid = false
			break
		}
		if _, dup := seen[id]; dup {
			valid = false
			break
		}
		seen[id] = struct{}{}
	}
	if !valid {
		return nil, false, nil
	}
	if len(metas) == 0 {
		return metas, true, nil
	}
	fieldsByPosition, err := loadAIAssistantUIArchiveSlotFields(db)
	if err != nil {
		return nil, false, err
	}
	for i := range metas {
		fields := fieldsByPosition[metas[i].Position]
		metas[i].StayHot = aiUIArchiveStayHot(fields)
	}
	return metas, true, nil
}

// loadAIAssistantUIArchiveSlotFields reads only the fields that decide whether
// a message must stay in the hot window (unfinished task card / confirmation
// card). Heavy fields (reasoning, codingTimeline, ...) are never decoded here.
func loadAIAssistantUIArchiveSlotFields(db *sql.DB) (map[int]aiUIArchiveSlotFields, error) {
	unfinishedPrefix := sqliteMapFieldPath("", "unfinishedSlot")
	confirmationPrefix := sqliteMapFieldPath("", "confirmation")
	unfinishedStatusPath := sqliteMapFieldPath(unfinishedPrefix, "status")
	confirmationStatusPath := sqliteMapFieldPath(confirmationPrefix, "status")
	// Flattened paths append '/...' to the map prefix (ASCII '/' < '0'), so
	// a half-open range selects the prefix row and all descendants while
	// letting SQLite use the (location, field_path) index.
	rows, err := db.Query(`SELECT message_position, field_path, value_type, value_text
		FROM ai_assistant_ui_message_fields
		WHERE location=? AND (
			(field_path >= ? AND field_path < ?)
			OR (field_path >= ? AND field_path < ?)
		)`,
		aiAssistantUIArchiveLocation,
		unfinishedPrefix, unfinishedPrefix+"0",
		confirmationPrefix, confirmationPrefix+"0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]aiUIArchiveSlotFields{}
	for rows.Next() {
		var position int
		var path, kind string
		var text sql.NullString
		if err := rows.Scan(&position, &path, &kind, &text); err != nil {
			return nil, err
		}
		state := out[position]
		switch {
		case path == unfinishedPrefix:
			// An empty map row has no descendants; a non-empty map never
			// writes the prefix row itself.
		case strings.HasPrefix(path, unfinishedPrefix+"/"):
			state.unfinishedNonEmpty = true
			if path == unfinishedStatusPath && kind == "s" {
				state.unfinishedStatus = text.String
			}
		case path == confirmationPrefix:
		case strings.HasPrefix(path, confirmationPrefix+"/"):
			state.confirmationNonEmpty = true
			if path == confirmationStatusPath && kind == "s" {
				state.confirmationStatus = text.String
			}
		}
		out[position] = state
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func aiUIArchiveStayHot(fields aiUIArchiveSlotFields) bool {
	if fields.unfinishedNonEmpty {
		status := strings.ToLower(strings.TrimSpace(fields.unfinishedStatus))
		switch status {
		case "completed", "resumed", "dismissed":
			return false
		default:
			return true
		}
	}
	if fields.confirmationNonEmpty {
		status := strings.ToLower(strings.TrimSpace(fields.confirmationStatus))
		if status == "" || status == "pending" {
			return true
		}
	}
	return false
}

func aiUILocalSessionKey(sessionKey string) bool {
	key := strings.TrimSpace(sessionKey)
	return key == "" || strings.EqualFold(key, "desktop-user")
}

// loadAIAssistantUILocalMessageRows decodes only the local-scoped rows of one
// UI-state table, preserving their stored order.
func loadAIAssistantUILocalMessageRows(db aiAssistantUIQueryer, location int) ([]map[string]interface{}, error) {
	rows, err := db.Query(`SELECT position FROM ai_assistant_ui_messages
		WHERE location=? AND is_local=1 ORDER BY position`, location)
	if err != nil {
		return nil, err
	}
	positions := make([]int, 0)
	for rows.Next() {
		var position int
		if err := rows.Scan(&position); err != nil {
			_ = rows.Close()
			return nil, err
		}
		positions = append(positions, position)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	byPosition, err := loadAIAssistantUIMessageRowsAtPositions(db, location, positions)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(positions))
	for _, position := range positions {
		if message := byPosition[position]; message != nil {
			out = append(out, message)
		}
	}
	return out, nil
}

// loadAIAssistantUIMessageRowsAtPositions decodes only the selected rows of one
// UI-state table. Positions are deduplicated and chunked to respect SQLite's
// bind-variable limit.
func loadAIAssistantUIMessageRowsAtPositions(db aiAssistantUIQueryer, location int, positions []int) (map[int]map[string]interface{}, error) {
	out := make(map[int]map[string]interface{}, len(positions))
	if len(positions) == 0 {
		return out, nil
	}
	seen := map[int]struct{}{}
	unique := make([]int, 0, len(positions))
	for _, position := range positions {
		if _, ok := seen[position]; ok {
			continue
		}
		seen[position] = struct{}{}
		unique = append(unique, position)
	}
	const chunkSize = 300
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, location)
		for _, position := range chunk {
			args = append(args, position)
		}
		rows, err := db.Query(`SELECT position, message_id, role, content, session_key, timestamp_ms
			FROM ai_assistant_ui_messages WHERE location=? AND position IN (`+placeholders+`) ORDER BY position`, args...)
		if err != nil {
			return nil, err
		}
		positionsInChunk := make([]int, 0, len(chunk))
		messages := make(map[int]map[string]interface{}, len(chunk))
		for rows.Next() {
			var position int
			var messageID, role string
			var content, sessionKey sql.NullString
			var timestamp sql.NullFloat64
			if err := rows.Scan(&position, &messageID, &role, &content, &sessionKey, &timestamp); err != nil {
				_ = rows.Close()
				return nil, err
			}
			message := map[string]interface{}{"id": messageID, "role": role}
			if content.Valid {
				message["content"] = content.String
			}
			if sessionKey.Valid {
				message["sessionKey"] = sessionKey.String
			}
			if timestamp.Valid {
				message["timestamp"] = timestamp.Float64
			}
			positionsInChunk = append(positionsInChunk, position)
			messages[position] = message
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if len(positionsInChunk) == 0 {
			continue
		}

		fieldRows, err := db.Query(`SELECT message_position, field_path, value_type, value_text, value_number, value_bool
			FROM ai_assistant_ui_message_fields
			WHERE location=? AND message_position IN (`+placeholders+`)
			ORDER BY message_position, field_path`, args...)
		if err != nil {
			return nil, err
		}
		var currentPos int
		hasCurrent := false
		currentFields := make([]sqliteValueField, 0, 32)
		flushCurrent := func() error {
			if !hasCurrent || len(currentFields) == 0 {
				return nil
			}
			if message := messages[currentPos]; message != nil {
				fields, uErr := unflattenSQLiteValueFields(currentFields)
				if uErr != nil {
					return uErr
				}
				for key, value := range fields {
					message[key] = value
				}
			}
			return nil
		}
		for fieldRows.Next() {
			var position int
			var field sqliteValueField
			var text sql.NullString
			var number sql.NullFloat64
			var boolean sql.NullBool
			if err := fieldRows.Scan(&position, &field.Path, &field.Kind, &text, &number, &boolean); err != nil {
				_ = fieldRows.Close()
				return nil, err
			}
			if hasCurrent && position != currentPos {
				if err := flushCurrent(); err != nil {
					_ = fieldRows.Close()
					return nil, err
				}
				currentFields = currentFields[:0]
			}
			currentPos = position
			hasCurrent = true
			field.Text = text.String
			field.Number = number.Float64
			field.Bool = boolean.Valid && boolean.Bool
			currentFields = append(currentFields, field)
		}
		if err := fieldRows.Err(); err != nil {
			_ = fieldRows.Close()
			return nil, err
		}
		_ = fieldRows.Close()
		if err := flushCurrent(); err != nil {
			return nil, err
		}
		for _, position := range positionsInChunk {
			out[position] = messages[position]
		}
	}
	return out, nil
}

type aiUIHotMessageMeta struct {
	Position int
	ID       string
}

// loadAIAssistantUIHotMessageMeta indexes the hot rows that survive the UI
// state's persistable-message filter (the same filter loadAIAssistantUIState
// applies). Only payloads of rows that actually survive the merge are decoded.
func loadAIAssistantUIHotMessageMeta(db *sql.DB) ([]aiUIHotMessageMeta, error) {
	rows, err := db.Query(`SELECT position, message_id, role
		FROM ai_assistant_ui_messages WHERE location=? ORDER BY position`, aiAssistantUIHotLocation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]aiUIHotMessageMeta, 0)
	for rows.Next() {
		var position int
		var id, role string
		if err := rows.Scan(&position, &id, &role); err != nil {
			return nil, err
		}
		id = strings.TrimSpace(id)
		role = strings.TrimSpace(role)
		if id == "" || role == "" || role == "progress" || role == "system" {
			continue
		}
		out = append(out, aiUIHotMessageMeta{Position: position, ID: id})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadAIAssistantUIHotTimelinePositions returns the hot messages that carry a
// non-empty codingTimeline, so the merge only loads those rows when the newer
// snapshot dropped the timeline.
func loadAIAssistantUIHotTimelinePositions(db *sql.DB) (map[int]bool, error) {
	prefix := sqliteMapFieldPath("", "codingTimeline")
	rows, err := db.Query(`SELECT message_position, field_path
		FROM ai_assistant_ui_message_fields
		WHERE location=? AND field_path >= ? AND field_path < ?`,
		aiAssistantUIHotLocation, prefix, prefix+"0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	positions := map[int]bool{}
	for rows.Next() {
		var position int
		var path string
		if err := rows.Scan(&position, &path); err != nil {
			return nil, err
		}
		if path != prefix {
			positions[position] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return positions, nil
}

// loadAIAssistantUIHotTimelinesAtPositions reads only the codingTimeline
// fields for the selected hot rows. Restoring a dropped timeline no longer
// decodes the row's content and reasoning fields just to read one value.
func loadAIAssistantUIHotTimelinesAtPositions(db aiAssistantUIQueryer, positions []int) (map[int]interface{}, error) {
	out := map[int]interface{}{}
	if len(positions) == 0 {
		return out, nil
	}
	prefix := sqliteMapFieldPath("", "codingTimeline")
	seen := map[int]struct{}{}
	unique := make([]int, 0, len(positions))
	for _, position := range positions {
		if _, ok := seen[position]; ok {
			continue
		}
		seen[position] = struct{}{}
		unique = append(unique, position)
	}
	const chunkSize = 300
	var currentFields []sqliteValueField
	flushPosition := func(position int, fields []sqliteValueField) error {
		if len(fields) == 0 {
			return nil
		}
		values, err := unflattenSQLiteValueFields(fields)
		if err != nil {
			return err
		}
		if timeline := codingTimelineValue(values); timeline != nil {
			out[position] = timeline
		}
		return nil
	}
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+3)
		args = append(args, aiAssistantUIHotLocation)
		for _, position := range chunk {
			args = append(args, position)
		}
		args = append(args, prefix, prefix+"0")
		rows, err := db.Query(`SELECT message_position, field_path, value_type, value_text, value_number, value_bool
			FROM ai_assistant_ui_message_fields
			WHERE location=? AND message_position IN (`+placeholders+`)
			  AND field_path >= ? AND field_path < ?
			ORDER BY message_position, field_path`, args...)
		if err != nil {
			return nil, err
		}
		currentFields = currentFields[:0]
		currentPos := -1
		for rows.Next() {
			var position int
			var field sqliteValueField
			var text sql.NullString
			var number sql.NullFloat64
			var boolean sql.NullBool
			if err := rows.Scan(&position, &field.Path, &field.Kind, &text, &number, &boolean); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if len(currentFields) > 0 && position != currentPos {
				if err := flushPosition(currentPos, currentFields); err != nil {
					_ = rows.Close()
					return nil, err
				}
				currentFields = currentFields[:0]
			}
			currentPos = position
			field.Text = text.String
			field.Number = number.Float64
			field.Bool = boolean.Valid && boolean.Bool
			currentFields = append(currentFields, field)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if err := flushPosition(currentPos, currentFields); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// mergeDiskHotMessagesForWindowLocked mirrors mergeConversationSnapshots for
// the stored hot tail + incoming snapshot. It indexes ids first and decodes
// only the stored rows that survive (rows omitted by the caller) plus rows
// whose codingTimeline has to be restored onto the newer copy. It returns
// ok=false when the incoming snapshot has an empty or duplicate id so the
// caller can use the legacy loose-key merge path.
func (a *App) mergeDiskHotMessagesForWindowLocked(db *sql.DB, newer []map[string]interface{}) ([]map[string]interface{}, bool, error) {
	newerByID := make(map[string]int, len(newer))
	for i, message := range newer {
		id := conversationMessageID(message)
		if id == "" {
			return nil, false, nil
		}
		if _, dup := newerByID[id]; dup {
			return nil, false, nil
		}
		newerByID[id] = i
	}
	meta, err := loadAIAssistantUIHotMessageMeta(db)
	if err != nil {
		return nil, false, err
	}
	if len(meta) == 0 {
		return append([]map[string]interface{}(nil), newer...), true, nil
	}
	timelineCandidates := make([]int, 0)
	survivorPositions := make([]int, 0)
	for _, entry := range meta {
		if index, overridden := newerByID[entry.ID]; overridden {
			if codingTimelineValue(newer[index]) == nil {
				timelineCandidates = append(timelineCandidates, entry.Position)
			}
			continue
		}
		survivorPositions = append(survivorPositions, entry.Position)
	}
	overlapLoad := timelineCandidates
	if len(timelineCandidates) > 0 {
		timelinePositions, err := loadAIAssistantUIHotTimelinePositions(db)
		if err != nil {
			return nil, false, err
		}
		overlapLoad = make([]int, 0, len(timelineCandidates))
		for _, position := range timelineCandidates {
			if timelinePositions[position] {
				overlapLoad = append(overlapLoad, position)
			}
		}
	}
	if len(overlapLoad) > 0 {
		timelines, err := loadAIAssistantUIHotTimelinesAtPositions(db, overlapLoad)
		if err != nil {
			return nil, false, err
		}
		for _, entry := range meta {
			index, overridden := newerByID[entry.ID]
			if !overridden || codingTimelineValue(newer[index]) != nil {
				continue
			}
			if timeline := timelines[entry.Position]; timeline != nil {
				if next, ok := messageWithCodingTimeline(newer[index], timeline).(map[string]interface{}); ok {
					newer[index] = next
				}
			}
		}
	}
	survivorPayloads, err := loadAIAssistantUIMessageRowsAtPositions(db, aiAssistantUIHotLocation, survivorPositions)
	if err != nil {
		return nil, false, err
	}
	merged := make([]map[string]interface{}, 0, len(survivorPositions)+len(newer))
	for _, entry := range meta {
		if _, overridden := newerByID[entry.ID]; overridden {
			continue
		}
		message := survivorPayloads[entry.Position]
		if message == nil {
			return nil, false, fmt.Errorf("hot message %q at position %d is missing", entry.ID, entry.Position)
		}
		normalizeAIAssistantUIMessage(message)
		if isPersistableAIAssistantUIMessage(message) {
			merged = append(merged, message)
		}
	}
	merged = append(merged, newer...)
	return merged, true, nil
}

// aiUIRecord is one entry in the merged archive + hot ordering used by the
// window. Archive-sourced records carry no payload; newer records carry the
// caller's map and are written only if they land in the archive.
type aiUIRecord struct {
	id              string
	role            string
	stayHot         bool
	local           bool
	fromArchive     bool
	archivePosition int
	signature       string
	message         map[string]interface{}
}

func (a *App) writeAIAssistantUIArchiveRecordsLocked(db *sql.DB, meta []aiAssistantUIArchiveMeta, records []aiUIRecord) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	oldByID := make(map[string]aiAssistantUIArchiveMeta, len(meta))
	for _, old := range meta {
		oldByID[old.ID] = old
	}
	newIndex := make(map[string]int, len(records))
	for index, record := range records {
		if _, dup := newIndex[record.id]; dup {
			return fmt.Errorf("duplicate archived message id %q", record.id)
		}
		newIndex[record.id] = index
	}
	keptOld := make(map[string]bool, len(records))
	for _, old := range meta {
		index, present := newIndex[old.ID]
		if !present {
			if err := deleteAIAssistantUIMessageRow(tx, aiAssistantUIArchiveLocation, old.Position); err != nil {
				return err
			}
			continue
		}
		record := records[index]
		if record.fromArchive {
			keptOld[old.ID] = true
			continue
		}
		signature := record.signature
		if signature == "" {
			signature, err = aiAssistantUIMessageSignature(record.message)
			if err != nil {
				return err
			}
		}
		if signature == old.Signature {
			keptOld[old.ID] = true
			continue
		}
		// The payload changed: drop the old row and insert the new one below.
		if err := deleteAIAssistantUIMessageRow(tx, aiAssistantUIArchiveLocation, old.Position); err != nil {
			return err
		}
	}
	oldPositions := make([]int, 0, len(keptOld))
	uniformDelta := 0
	uniform := len(keptOld) > 0
	firstDelta := true
	anyShift := false
	for id := range keptOld {
		oldPosition := oldByID[id].Position
		oldPositions = append(oldPositions, oldPosition)
		delta := newIndex[id] - oldPosition
		if delta != 0 {
			anyShift = true
		}
		if firstDelta {
			uniformDelta = delta
			firstDelta = false
		} else if delta != uniformDelta {
			uniform = false
		}
	}
	writer := aiAssistantUIRowWriter{tx: tx}
	defer writer.close()
	if anyShift {
		if uniform {
			// The common trim/appended-prefix case shifts every retained row by
			// the same delta. Move the whole block out of the target range once,
			// then translate it back in two statements instead of issuing two
			// UPDATEs per retained message.
			offset := 1
			for _, old := range meta {
				if old.Position >= offset {
					offset = old.Position + 1
				}
			}
			if len(records) >= offset {
				offset = len(records) + 1
			}
			if _, err := tx.Exec(`UPDATE ai_assistant_ui_messages SET position = position + ? WHERE location=?`,
				offset, aiAssistantUIArchiveLocation); err != nil {
				return err
			}
			if err := shiftAIAssistantUIFieldPositions(tx, oldPositions, offset); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE ai_assistant_ui_messages SET position = position - ? + ? WHERE location=?`,
				offset, uniformDelta, aiAssistantUIArchiveLocation); err != nil {
				return err
			}
			shifted := make([]int, len(oldPositions))
			for i, position := range oldPositions {
				shifted[i] = position + offset
			}
			if err := shiftAIAssistantUIFieldPositions(tx, shifted, uniformDelta-offset); err != nil {
				return err
			}
		} else {
			// Arbitrary reordering: move retained positions out of the
			// non-negative space first so updating them to their new positions
			// cannot collide on the PK.
			if _, err := tx.Exec(`UPDATE ai_assistant_ui_messages SET position = -position - 1 WHERE location=?`, aiAssistantUIArchiveLocation); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE ai_assistant_ui_message_fields SET message_position = -message_position - 1 WHERE location=?`, aiAssistantUIArchiveLocation); err != nil {
				return err
			}
			for id := range keptOld {
				oldPosition := oldByID[id].Position
				newPosition := newIndex[id]
				negative := -oldPosition - 1
				if err := writer.updatePosition(aiAssistantUIArchiveLocation, negative, newPosition); err != nil {
					return err
				}
			}
		}
	}
	for position, record := range records {
		if keptOld[record.id] {
			continue
		}
		if record.message == nil {
			return fmt.Errorf("archived message %q has no payload", record.id)
		}
		signature := record.signature
		if signature == "" {
			signature, err = aiAssistantUIMessageSignature(record.message)
			if err != nil {
				return err
			}
		}
		if err := writer.insertRow(aiAssistantUIArchiveLocation, position, record.message, signature); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if store := a.aiAssistantUIStateDB; store != nil && store.messageSignatures != nil {
		delete(store.messageSignatures, aiAssistantUIArchiveLocation)
	}
	return nil
}

// shiftAIAssistantUIFieldPositions shifts the field rows of the selected
// message positions in chunks to stay under SQLite's bind-variable limit.
func shiftAIAssistantUIFieldPositions(tx *sql.Tx, positions []int, delta int) error {
	if len(positions) == 0 || delta == 0 {
		return nil
	}
	const chunkSize = 300
	for start := 0; start < len(positions); start += chunkSize {
		end := start + chunkSize
		if end > len(positions) {
			end = len(positions)
		}
		chunk := positions[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+2)
		args = append(args, delta, aiAssistantUIArchiveLocation)
		for _, position := range chunk {
			args = append(args, position)
		}
		if _, err := tx.Exec(`UPDATE ai_assistant_ui_message_fields
			SET message_position = message_position + ?
			WHERE location=? AND message_position IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}
