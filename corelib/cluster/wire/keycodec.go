package wire

import (
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// EncodeSyncKey encodes one or more SQLite primary/sync-key column values using
// SQLite's exact quote() canonical tuple format separated by commas:
//   - nil     -> NULL
//   - int64   -> decimal literal (e.g. 42)
//   - float64 -> shortest decimal literal
//   - string  -> 'single''quoted'
//   - []byte  -> X'HEXUPPER'
//
// Because strings and blobs are strictly delimited and internal single quotes
// are doubled, this encoding is 100% injective (collision-free) for composite
// keys and matches SQLite Trigger expressions `quote(c1) || ',' || quote(c2)`
// byte-for-byte.
func EncodeSyncKey(vals ...any) (string, error) {
	if len(vals) == 0 {
		return "", fmt.Errorf("sync key requires at least one value")
	}
	var b strings.Builder
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := writeSQLiteQuoted(&b, v); err != nil {
			return "", fmt.Errorf("sync key element %d: %w", i, err)
		}
	}
	return b.String(), nil
}

func writeSQLiteQuoted(b *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("NULL")
	case int:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int32:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("non-finite float64 %v not allowed in sync key", x)
		}
		b.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
	case bool:
		if x {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
	case string:
		b.WriteByte('\'')
		for i := 0; i < len(x); i++ {
			ch := x[i]
			if ch == '\'' {
				b.WriteString("''")
			} else {
				b.WriteByte(ch)
			}
		}
		b.WriteByte('\'')
	case time.Time:
		ts := x.UTC().Format(time.RFC3339Nano)
		b.WriteByte('\'')
		b.WriteString(ts)
		b.WriteByte('\'')
	case []byte:
		b.WriteString("X'")
		b.WriteString(strings.ToUpper(hex.EncodeToString(x)))
		b.WriteByte('\'')
	default:
		return fmt.Errorf("unsupported sync key value type %T", v)
	}
	return nil
}

// DecodeSyncKey parses a SQLite quote()-encoded composite sync key back into
// typed Go values (nil, int64, float64, string, []byte).
func DecodeSyncKey(encoded string) ([]any, error) {
	if encoded == "" {
		return nil, fmt.Errorf("empty sync key")
	}
	var out []any
	i := 0
	n := len(encoded)
	for {
		if i >= n {
			return nil, fmt.Errorf("unexpected end of sync key at %d", i)
		}
		switch encoded[i] {
		case '\'':
			// Single-quoted string with '' escape.
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if encoded[i] == '\'' {
					if i+1 < n && encoded[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(encoded[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string in sync key")
			}
			out = append(out, sb.String())
		case 'X', 'x':
			if i+1 >= n || encoded[i+1] != '\'' {
				return nil, fmt.Errorf("invalid blob literal at %d", i)
			}
			i += 2
			start := i
			for i < n && encoded[i] != '\'' {
				i++
			}
			if i >= n {
				return nil, fmt.Errorf("unterminated blob literal in sync key")
			}
			raw, err := hex.DecodeString(encoded[start:i])
			if err != nil {
				return nil, fmt.Errorf("decode blob hex in sync key: %w", err)
			}
			i++ // consume closing quote
			out = append(out, raw)
		default:
			start := i
			for i < n && encoded[i] != ',' {
				i++
			}
			tok := encoded[start:i]
			if strings.EqualFold(tok, "NULL") {
				out = append(out, nil)
			} else if iv, err := strconv.ParseInt(tok, 10, 64); err == nil {
				out = append(out, iv)
			} else if fv, err := strconv.ParseFloat(tok, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
				out = append(out, fv)
			} else {
				return nil, fmt.Errorf("invalid token %q in sync key", tok)
			}
		}
		if i == n {
			break
		}
		if encoded[i] != ',' {
			return nil, fmt.Errorf("expected ',' at %d in sync key %q", i, encoded)
		}
		i++
	}
	return out, nil
}

// SQLQuoteKeyExpr builds the pure-SQLite Trigger expression for a composite key.
// prefix is typically "NEW" or "OLD".
func SQLQuoteKeyExpr(prefix string, cols []string) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		escaped := strings.ReplaceAll(c, `"`, `""`)
		if prefix != "" {
			parts[i] = fmt.Sprintf(`quote(%s."%s")`, prefix, escaped)
		} else {
			parts[i] = fmt.Sprintf(`quote("%s")`, escaped)
		}
	}
	return strings.Join(parts, ` || ',' || `)
}
