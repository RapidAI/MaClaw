package knowledge

import (
	"context"
	"strings"
)

// SourceContentSizes estimates how many content bytes one package would carry
// for each named source: the document node text plus titles, the same fields
// an export walks. It is a batching estimate, not an exact size — a source
// whose content lives outside document_nodes reads as small, which only means
// the packager may put more sources into one batch.
func (s *SQLiteStore) SourceContentSizes(ctx context.Context, sourceIDs []string) (map[string]int, error) {
	out := map[string]int{}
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
		rows, err := s.db.QueryContext(ctx,
			`SELECT source_id, COALESCE(SUM(LENGTH(text) + LENGTH(COALESCE(title, ''))), 0)
			 FROM document_nodes WHERE source_id IN (`+placeholders+`) GROUP BY source_id`,
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var sourceID string
			var size int
			if err := rows.Scan(&sourceID, &size); err != nil {
				rows.Close()
				return nil, err
			}
			out[sourceID] = size
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
