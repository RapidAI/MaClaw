package guiapp

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type sqliteValueField struct {
	Path   string
	Kind   string
	Text   string
	Number float64
	Bool   bool
}

const maxSQLiteValueNesting = 128

func flattenSQLiteValueFields(value interface{}) ([]sqliteValueField, error) {
	fields := make([]sqliteValueField, 0)
	if err := appendSQLiteValueFields(&fields, "", value, 0); err != nil {
		return nil, err
	}
	return fields, nil
}

func appendSQLiteValueFields(fields *[]sqliteValueField, path string, value interface{}, depth int) error {
	if depth > maxSQLiteValueNesting {
		return fmt.Errorf("SQLite value nesting exceeds %d", maxSQLiteValueNesting)
	}
	switch typed := value.(type) {
	case map[string]interface{}:
		if len(typed) == 0 {
			*fields = append(*fields, sqliteValueField{Path: path, Kind: "m"})
			return nil
		}
		for key, child := range typed {
			if err := appendSQLiteValueFields(fields, sqliteMapFieldPath(path, key), child, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []interface{}:
		if len(typed) == 0 {
			*fields = append(*fields, sqliteValueField{Path: path, Kind: "a"})
			return nil
		}
		for index, child := range typed {
			if err := appendSQLiteValueFields(fields, sqliteArrayFieldPath(path, index), child, depth+1); err != nil {
				return err
			}
		}
		return nil
	case string:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "s", Text: typed})
		return nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return fmt.Errorf("SQLite value at %q is not a finite number", path)
		}
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: typed})
		return nil
	case float32:
		f := float64(typed)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("SQLite value at %q is not a finite number", path)
		}
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: f})
		return nil
	case int:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: float64(typed)})
		return nil
	case int64:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: float64(typed)})
		return nil
	case int32:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: float64(typed)})
		return nil
	case uint:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: float64(typed)})
		return nil
	case uint64:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: float64(typed)})
		return nil
	case json.Number:
		f, err := typed.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("SQLite value at %q is not a finite number", path)
		}
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "n", Number: f})
		return nil
	case []string:
		if len(typed) == 0 {
			*fields = append(*fields, sqliteValueField{Path: path, Kind: "a"})
			return nil
		}
		for index, child := range typed {
			*fields = append(*fields, sqliteValueField{Path: sqliteArrayFieldPath(path, index), Kind: "s", Text: child})
		}
		return nil
	case bool:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "b", Bool: typed})
		return nil
	case nil:
		*fields = append(*fields, sqliteValueField{Path: path, Kind: "0"})
		return nil
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		var normalized interface{}
		if err := json.Unmarshal(raw, &normalized); err != nil {
			return err
		}
		return appendSQLiteValueFields(fields, path, normalized, depth)
	}
}

func sqliteMapFieldPath(parent, key string) string {
	return parent + "/m" + strconv.Itoa(len(key)) + ":" + key
}

func sqliteArrayFieldPath(parent string, index int) string {
	return parent + "/a" + strconv.Itoa(index)
}

type sqliteValuePathSegment struct {
	key     string
	index   int
	isArray bool
}

func parseSQLiteValueFieldPath(path string) ([]sqliteValuePathSegment, error) {
	return parseSQLiteValueFieldPathInto(path, make([]sqliteValuePathSegment, 0, 4))
}

func parseSQLiteValueFieldPathInto(path string, dst []sqliteValuePathSegment) ([]sqliteValuePathSegment, error) {
	if path == "" || path[0] != '/' {
		return nil, fmt.Errorf("invalid SQLite value field path %q", path)
	}
	segments := dst[:0]
	i := 0
	for i < len(path) {
		if path[i] != '/' {
			return nil, fmt.Errorf("invalid SQLite value field path %q", path)
		}
		i++
		if i >= len(path) {
			return nil, fmt.Errorf("invalid SQLite value field path %q", path)
		}
		switch path[i] {
		case 'm':
			i++
			sepOffset := strings.IndexByte(path[i:], ':')
			if sepOffset <= 0 {
				return nil, fmt.Errorf("invalid SQLite map field path %q", path)
			}
			length, err := strconv.Atoi(path[i : i+sepOffset])
			if err != nil || length < 0 {
				return nil, fmt.Errorf("invalid SQLite map field path %q", path)
			}
			keyStart := i + sepOffset + 1
			keyEnd := keyStart + length
			if keyEnd > len(path) {
				return nil, fmt.Errorf("invalid SQLite map key length in %q", path)
			}
			segments = append(segments, sqliteValuePathSegment{key: path[keyStart:keyEnd]})
			i = keyEnd
		case 'a':
			i++
			nextSlash := strings.IndexByte(path[i:], '/')
			numStr := path[i:]
			if nextSlash >= 0 {
				numStr = path[i : i+nextSlash]
			}
			index, err := strconv.Atoi(numStr)
			if err != nil || index < 0 {
				return nil, fmt.Errorf("invalid SQLite array field path %q", path)
			}
			segments = append(segments, sqliteValuePathSegment{index: index, isArray: true})
			i += len(numStr)
		default:
			return nil, fmt.Errorf("invalid SQLite value field path %q", path)
		}
	}
	return segments, nil
}

func sqliteValueFromField(field sqliteValueField) interface{} {
	switch field.Kind {
	case "s":
		return field.Text
	case "n":
		return field.Number
	case "b":
		return field.Bool
	case "m":
		return map[string]interface{}{}
	case "a":
		return []interface{}{}
	default:
		return nil
	}
}

func unflattenSQLiteValueFields(fields []sqliteValueField) (map[string]interface{}, error) {
	root := map[string]interface{}{}
	segBuf := make([]sqliteValuePathSegment, 0, 8)
	for _, field := range fields {
		segments, err := parseSQLiteValueFieldPathInto(field.Path, segBuf)
		if err != nil {
			return nil, err
		}
		segBuf = segments
		if len(segments) > 0 && segments[0].isArray {
			return nil, fmt.Errorf("invalid root array segment in SQLite value field path %q", field.Path)
		}
		updated, err := setSQLiteValueField(root, segments, sqliteValueFromField(field))
		if err != nil {
			return nil, err
		}
		typed, ok := updated.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("invalid root value type for SQLite value field path %q", field.Path)
		}
		root = typed
	}
	return root, nil
}

func setSQLiteValueField(current interface{}, segments []sqliteValuePathSegment, value interface{}) (interface{}, error) {
	if len(segments) == 0 {
		return value, nil
	}
	segment := segments[0]
	if segment.isArray {
		array, _ := current.([]interface{})
		if segment.index >= len(array) {
			needed := segment.index + 1
			if needed <= cap(array) {
				array = array[:needed]
			} else {
				newCap := cap(array) * 2
				if newCap < needed {
					newCap = needed
				}
				if newCap < 8 {
					newCap = 8
				}
				grown := make([]interface{}, needed, newCap)
				copy(grown, array)
				array = grown
			}
		}
		child, err := setSQLiteValueField(array[segment.index], segments[1:], value)
		if err != nil {
			return nil, err
		}
		array[segment.index] = child
		return array, nil
	}
	object, _ := current.(map[string]interface{})
	if object == nil {
		object = map[string]interface{}{}
	}
	child, err := setSQLiteValueField(object[segment.key], segments[1:], value)
	if err != nil {
		return nil, err
	}
	object[segment.key] = child
	return object, nil
}
