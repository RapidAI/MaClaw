package toolresult

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ArgumentsSpillTool is the handle-footer tool name for a spilled tool-call
// argument payload. It names the spill, not the tool the model invoked.
const ArgumentsSpillTool = "tool_call_arguments"

// maxProjectedArgumentDepth bounds how many nested context projections
// RecoverProjectedArguments will unwrap. A deeper chain is treated as
// unreadable so a wrapper is never executed as tool arguments.
const maxProjectedArgumentDepth = 8

// IsContextProjectedArguments reports whether args is a host context
// projection of tool-call arguments: a JSON object whose top-level
// _context_compressed field is true. A projection is a view of a spilled
// payload, not a tool schema.
func IsContextProjectedArguments(args string) bool {
	_, ok := contextProjectedPreview(args)
	return ok
}

// RecoverProjectedArguments inverts a context projection to the spilled
// original. Nested projections unwrap to the root payload. A non-projection
// returns "", false. An unreadable handle, a foreign session, a cycle, or a
// chain past maxProjectedArgumentDepth also returns "", false; callers tell
// that apart from a real argument string with IsContextProjectedArguments.
// root "" uses maclawpath.ToolResultsDir(). An empty sessionKey reads only
// the default spill directory and does not search other sessions.
//
// This heals a transcript that already stored a projection in
// function.arguments. New spills are not written back into that field.
func RecoverProjectedArguments(args, sessionKey, root string) (string, bool) {
	payload, _, ok := recoverProjectedArguments(args, sessionKey, root, 0, map[string]struct{}{})
	return payload, ok
}

// RecoverProjectedArgumentHandle unwraps a context projection to the spilled
// parameter object and the id of the spill that stores that object. Nested
// wrappers resolve to the root spill. The outermost footer's id names the
// next wrapper, not the parameter object.
func RecoverProjectedArgumentHandle(args, sessionKey, root string) (payload, id string, ok bool) {
	return recoverProjectedArguments(args, sessionKey, root, 0, map[string]struct{}{})
}

// ArgumentSpillFooter is the model-facing pointer to a spilled parameter
// object. It does not repeat the object: function.arguments still holds that.
func ArgumentSpillFooter(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return HandleFooterMarker + "\nid: " + id + "\ntool: " + ArgumentsSpillTool + "\n"
}

// AppendSpillNote attaches a spilled-body preview to tool-result content.
// The note is context the model reads. It is not a tool-call argument.
func AppendSpillNote(content, note string) string {
	note = strings.TrimSpace(note)
	if note == "" || strings.Contains(content, note) {
		return content
	}
	if strings.TrimSpace(content) == "" {
		return note
	}
	return content + "\n" + note
}

func recoverProjectedArguments(args, sessionKey, root string, depth int, seen map[string]struct{}) (payload, id string, ok bool) {
	preview, projected := contextProjectedPreview(args)
	if !projected {
		if depth == 0 {
			return "", "", false
		}
		return args, "", true
	}
	if depth >= maxProjectedArgumentDepth {
		return "", "", false
	}
	handleID, tool, found := projectedArgumentHandle(preview)
	if !found {
		return "", "", false
	}
	if tool != "" && tool != ArgumentsSpillTool {
		return "", "", false
	}
	if _, dup := seen[handleID]; dup {
		return "", "", false
	}
	seen[handleID] = struct{}{}
	raw, err := readProjectedArgument(handleID, sessionKey, root)
	if err != nil || len(raw) == 0 {
		return "", "", false
	}
	payload, rootID, ok := recoverProjectedArguments(string(raw), sessionKey, root, depth+1, seen)
	if !ok {
		return "", "", false
	}
	if rootID == "" {
		rootID = handleID
	}
	return payload, rootID, true
}

// contextProjectedPreview accepts one JSON object whose _context_compressed
// field is boolean true. The preview string may be absent; projected is still
// true so the caller refuses to execute the wrapper.
func contextProjectedPreview(args string) (preview string, projected bool) {
	dec := json.NewDecoder(strings.NewReader(args))
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return "", false
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return "", false
	}
	flag, exists := raw["_context_compressed"]
	if !exists {
		return "", false
	}
	var compressed bool
	if err := json.Unmarshal(flag, &compressed); err != nil || !compressed {
		return "", false
	}
	previewRaw, exists := raw["preview"]
	if !exists {
		return "", true
	}
	if err := json.Unmarshal(previewRaw, &preview); err != nil {
		return "", true
	}
	return preview, true
}

// projectedArgumentHandle reads the outermost spill footer. Nested previews
// carry earlier markers; the footer appended to this preview is last.
// tool is empty when the footer has an id but no tool line.
func projectedArgumentHandle(preview string) (id, tool string, ok bool) {
	idx := strings.LastIndex(preview, HandleFooterMarker)
	if idx < 0 {
		return "", "", false
	}
	rest := preview[idx+len(HandleFooterMarker):]
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if id == "" && strings.HasPrefix(line, "id: ") {
			id = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		} else if tool == "" && strings.HasPrefix(line, "tool: ") {
			tool = strings.TrimSpace(strings.TrimPrefix(line, "tool: "))
		}
	}
	if id == "" {
		return "", "", false
	}
	return id, tool, true
}

func readProjectedArgument(id, sessionKey, root string) ([]byte, error) {
	rootAbs, err := storeRoot(root)
	if err != nil {
		return nil, err
	}
	var path string
	if strings.TrimSpace(sessionKey) == "" {
		path, err = resolveDefaultSessionHandle(rootAbs, id)
	} else {
		path, err = Resolve(id, "", sessionKey, root)
	}
	if err != nil {
		return nil, err
	}
	return readStoreFile(rootAbs, path)
}

// resolveDefaultSessionHandle opens an empty-owner spill. Those land in
// default/. Other session directories are not searched.
func resolveDefaultSessionHandle(rootAbs, id string) (string, error) {
	id = NormalizeHandleID(id)
	if id == "" || id == "x" {
		return "", fmt.Errorf("toolresult: invalid id")
	}
	for _, suffix := range []string{".txt", encryptedSuffix} {
		candidate := filepath.Join(rootAbs, "default", id+suffix)
		st, err := os.Stat(candidate)
		if err != nil || st.IsDir() {
			continue
		}
		if err := validateResolvedStorePath(rootAbs, candidate, ""); err != nil {
			continue
		}
		return candidate, nil
	}
	return "", fmt.Errorf("toolresult: handle %q not found", id)
}
