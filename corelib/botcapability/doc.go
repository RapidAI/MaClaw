// Package botcapability is the MCP servers and skills shared by every desktop
// bot of one account. The document lives on Hub and is copied into that
// owner's MaClawSrv config. HTTP MCP is called from the cloud. Stdio MCP runs
// in the account's cloud desktop, so the person's own computer can be off.
// The command, args, and env are stored here. Views redact secret values.
package botcapability

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/mcp"
)

const (
	maxServers    = 32
	maxSkills     = 64
	maxSkillRunes = 24000
	maxNameRunes  = 80
	maxArgs       = 40
	maxArgRunes   = 1000
	maxEnv        = 40
	maxEnvRunes   = 4000
)

// BuiltinHostID is the person's own MaClaw MCP host. It is not stored as an
// MCP server. While it is on, bots reach it with local_task. MBot settings
// can turn that row off; the row stays on screen and the configuration is
// not deleted. The tools-page switch is the listener, and it is separate
// from this row.
const BuiltinHostID = "maclaw"

// Server is one MCP server the bots may call.
// Transport "http" is called from the cloud and may carry a secret.
// Transport "stdio" is a command run in the account's cloud desktop. Env is
// stored with the command so the bot can start it while the person's
// computer is off. Views do not return env values.
type Server struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Transport  string            `json:"transport"`
	URL        string            `json:"url,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	AuthSecret string            `json:"auth_secret,omitempty"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Disabled   bool              `json:"disabled,omitempty"`
}

// Skill is one instruction the bots can read with action=cap_skill.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Body        string `json:"body"`
}

// Document is the account-wide set.
// BuiltinDisabled turns the person's MaClaw host off for every bot. The
// settings row stays, unchecked. Nothing is deleted, and the host is still
// not stored as an http or stdio server.
type Document struct {
	MCP             []Server `json:"mcp,omitempty"`
	Skills          []Skill  `json:"skills,omitempty"`
	BuiltinDisabled bool     `json:"builtin_disabled,omitempty"`
}

// Update is one settings change. A blank auth secret or header value on an
// upsert keeps the stored secret. EnableSkills is filled in by the GUI before
// the document is saved; this package only sees UpsertSkills.
type Update struct {
	UpsertMCP    []Server        `json:"upsert_mcp,omitempty"`
	RemoveMCP    []string        `json:"remove_mcp,omitempty"`
	SetDisabled  map[string]bool `json:"set_disabled,omitempty"`
	UpsertSkills []Skill         `json:"upsert_skills,omitempty"`
	RemoveSkills []string        `json:"remove_skills,omitempty"`
}

// ServerView is one server with the secret removed.
type ServerView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Transport string   `json:"transport"`
	URL       string   `json:"url,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Disabled  bool     `json:"disabled,omitempty"`
	SecretSet bool     `json:"secret_set,omitempty"`
	// Builtin is the person's MaClaw host. The settings screen shows it, can
	// turn it off, and does not offer delete. It is not a stored account server.
	Builtin bool `json:"builtin,omitempty"`
}

// SkillView is one skill without its body.
type SkillView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// View is what the settings screen and a GET return.
type View struct {
	MCP             []ServerView `json:"mcp"`
	Skills          []SkillView  `json:"skills"`
	Warning         string       `json:"warning,omitempty"`
	BuiltinDisabled bool         `json:"builtin_disabled,omitempty"`
}

// Empty reports a document with nothing stored. A turned-off built-in host
// is stored state: the bots must be told it is off, so the push keeps the
// document instead of deleting the account's capability config.
func (d Document) Empty() bool {
	return !d.BuiltinDisabled && len(d.MCP) == 0 && len(d.Skills) == 0
}

// Parse reads a stored document. Invalid JSON is an error. Nil is empty.
func Parse(raw json.RawMessage) (Document, error) {
	if len(strings.TrimSpace(string(raw))) == 0 || string(raw) == "null" {
		return Document{}, nil
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Document{}, fmt.Errorf("bot capabilities: %w", err)
	}
	return Normalize(doc)
}

// Stamp is a hash of the stored document, secrets included, so a secret
// change is pushed again.
func Stamp(doc Document) string {
	raw, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ViewOf is the redacted form.
func ViewOf(doc Document) View {
	out := View{MCP: []ServerView{}, Skills: []SkillView{}, BuiltinDisabled: doc.builtinHostOff()}
	for _, s := range doc.MCP {
		out.MCP = append(out.MCP, ServerView{
			ID: s.ID, Name: s.Name, Transport: s.Transport, URL: s.URL,
			Command: s.Command, Args: append([]string(nil), s.Args...),
			Disabled: s.Disabled, SecretSet: secretSet(s),
		})
	}
	for _, s := range doc.Skills {
		out.Skills = append(out.Skills, SkillView{Name: s.Name, Description: s.Description})
	}
	return out
}

func secretSet(s Server) bool {
	if strings.TrimSpace(s.AuthSecret) != "" {
		return true
	}
	for _, v := range s.Headers {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	for _, v := range s.Env {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// Normalize checks one document and returns a copy safe to store.
func Normalize(doc Document) (Document, error) {
	if len(doc.Skills) > maxSkills {
		return Document{}, fmt.Errorf("at most %d skills", maxSkills)
	}
	out := Document{BuiltinDisabled: doc.BuiltinDisabled}
	kept, folded := withoutBuiltinServers(doc.MCP)
	if folded {
		out.BuiltinDisabled = true
	}
	if len(kept) > maxServers {
		return Document{}, fmt.Errorf("at most %d MCP servers", maxServers)
	}
	seenMCP := map[string]bool{}
	for _, s := range kept {
		next, err := cleanServer(s)
		if err != nil {
			return Document{}, err
		}
		if reservedBuiltinServer(next) {
			if next.Disabled {
				out.BuiltinDisabled = true
			}
			continue
		}
		if seenMCP[next.ID] {
			return Document{}, fmt.Errorf("duplicate MCP id %s", next.ID)
		}
		seenMCP[next.ID] = true
		out.MCP = append(out.MCP, next)
	}
	seenSkill := map[string]bool{}
	for _, s := range doc.Skills {
		next, err := cleanSkill(s)
		if err != nil {
			return Document{}, err
		}
		key := strings.ToLower(next.Name)
		if seenSkill[key] {
			return Document{}, fmt.Errorf("duplicate skill %s", next.Name)
		}
		seenSkill[key] = true
		out.Skills = append(out.Skills, next)
	}
	return out, nil
}

// IsBuiltinHostID reports the reserved id of the person's MaClaw MCP host.
func IsBuiltinHostID(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), BuiltinHostID)
}

// BuiltinHostView is the settings row for that host. It is not written into
// the stored document. Disabled is filled by WithBuiltinHost.
func BuiltinHostView() ServerView {
	return ServerView{ID: BuiltinHostID, Name: "MaClaw", Transport: "builtin", Builtin: true}
}

// WithBuiltinHost puts that row first. A stored server that reused the
// reserved id is hidden behind it. Disabled follows the account switch, and
// a second wrap keeps that switch instead of turning the row back on.
func WithBuiltinHost(v View) View {
	disabled := v.BuiltinDisabled
	for _, s := range v.MCP {
		if (s.Builtin || IsBuiltinHostID(s.ID)) && s.Disabled {
			disabled = true
		}
	}
	if v.Skills == nil {
		v.Skills = []SkillView{}
	}
	row := BuiltinHostView()
	row.Disabled = disabled
	out := make([]ServerView, 0, len(v.MCP)+1)
	out = append(out, row)
	for _, s := range v.MCP {
		if s.Builtin || IsBuiltinHostID(s.ID) {
			continue
		}
		out = append(out, s)
	}
	v.MCP = out
	v.BuiltinDisabled = disabled
	return v
}

// builtinHostOff reports that bots should not see the person's MaClaw host.
// A legacy stored row with this id and Disabled set counts too, so an old
// document hides the host before the next save strips that row.
func (d Document) builtinHostOff() bool {
	if d.BuiltinDisabled {
		return true
	}
	for _, s := range d.MCP {
		if s.Disabled && (IsBuiltinHostID(s.ID) || reservedBuiltinServer(s)) {
			return true
		}
	}
	return false
}

// reservedBuiltinServer is a row that would be stored under the built-in id.
// The display name "MaClaw" is not reserved; only the id maclaw is.
func reservedBuiltinServer(s Server) bool {
	if IsBuiltinHostID(s.ID) {
		return true
	}
	return IsBuiltinHostID(idFor(s.ID, s.Name))
}

// withoutBuiltinServers drops rows that used the reserved id. folded is true
// when one of those rows was turned off, so that choice is not lost.
func withoutBuiltinServers(servers []Server) (kept []Server, folded bool) {
	dropped := false
	for _, s := range servers {
		if !reservedBuiltinServer(s) {
			continue
		}
		dropped = true
		if s.Disabled {
			folded = true
		}
	}
	if !dropped {
		return servers, false
	}
	kept = make([]Server, 0, len(servers))
	for _, s := range servers {
		if reservedBuiltinServer(s) {
			continue
		}
		kept = append(kept, s)
	}
	return kept, folded
}

// Apply merges one settings change into doc. Blank secrets keep the previous
// value for the same id. Replacing or deleting the built-in MaClaw host is
// refused. Turning it off sets BuiltinDisabled and does not store a server.
func Apply(doc Document, up Update) (Document, error) {
	if err := rejectBuiltinHostChange(up); err != nil {
		return Document{}, err
	}
	next := doc
	next.MCP = append([]Server(nil), doc.MCP...)
	next.Skills = append([]Skill(nil), doc.Skills...)
	kept, folded := withoutBuiltinServers(next.MCP)
	next.MCP = kept
	if folded {
		next.BuiltinDisabled = true
	}
	byID := map[string]int{}
	for i, s := range next.MCP {
		byID[s.ID] = i
	}
	for _, s := range up.UpsertMCP {
		cleaned, err := cleanServer(s)
		if err != nil {
			return Document{}, err
		}
		if i, ok := byID[cleaned.ID]; ok {
			cleaned = mergeSecret(next.MCP[i], cleaned)
			next.MCP[i] = cleaned
			continue
		}
		if len(next.MCP) >= maxServers {
			return Document{}, fmt.Errorf("at most %d MCP servers", maxServers)
		}
		byID[cleaned.ID] = len(next.MCP)
		next.MCP = append(next.MCP, cleaned)
	}
	if len(up.RemoveMCP) > 0 {
		drop := map[string]bool{}
		for _, id := range up.RemoveMCP {
			drop[strings.TrimSpace(id)] = true
		}
		kept := next.MCP[:0]
		for _, s := range next.MCP {
			if drop[s.ID] {
				continue
			}
			kept = append(kept, s)
		}
		next.MCP = kept
	}
	for id, disabled := range up.SetDisabled {
		id = strings.TrimSpace(id)
		if IsBuiltinHostID(id) {
			next.BuiltinDisabled = disabled
			continue
		}
		for i := range next.MCP {
			if next.MCP[i].ID == id {
				next.MCP[i].Disabled = disabled
			}
		}
	}
	bySkill := map[string]int{}
	for i, s := range next.Skills {
		bySkill[strings.ToLower(s.Name)] = i
	}
	for _, s := range up.UpsertSkills {
		cleaned, err := cleanSkill(s)
		if err != nil {
			return Document{}, err
		}
		key := strings.ToLower(cleaned.Name)
		if i, ok := bySkill[key]; ok {
			next.Skills[i] = cleaned
			continue
		}
		if len(next.Skills) >= maxSkills {
			return Document{}, fmt.Errorf("at most %d skills", maxSkills)
		}
		bySkill[key] = len(next.Skills)
		next.Skills = append(next.Skills, cleaned)
	}
	if len(up.RemoveSkills) > 0 {
		drop := map[string]bool{}
		for _, name := range up.RemoveSkills {
			if n, err := CleanSkillName(name); err == nil {
				drop[strings.ToLower(n)] = true
			}
		}
		kept := next.Skills[:0]
		for _, s := range next.Skills {
			if drop[strings.ToLower(s.Name)] {
				continue
			}
			kept = append(kept, s)
		}
		next.Skills = kept
	}
	return Normalize(next)
}

func rejectBuiltinHostChange(up Update) error {
	for _, s := range up.UpsertMCP {
		id := idFor(s.ID, s.Name)
		if IsBuiltinHostID(id) || IsBuiltinHostID(s.ID) {
			return fmt.Errorf("MCP %s is built in and cannot be changed", BuiltinHostID)
		}
	}
	for _, id := range up.RemoveMCP {
		if IsBuiltinHostID(id) {
			return fmt.Errorf("MCP %s is built in and cannot be removed", BuiltinHostID)
		}
	}
	return nil
}

func mergeSecret(prev, next Server) Server {
	if strings.TrimSpace(next.AuthSecret) == "" {
		next.AuthSecret = prev.AuthSecret
	}
	next.Headers = mergeStringMap(prev.Headers, next.Headers)
	next.Env = mergeStringMap(prev.Env, next.Env)
	return next
}

// mergeStringMap keeps a stored value when the update omits the map or sends
// a blank value for that key.
func mergeStringMap(prev, next map[string]string) map[string]string {
	if next == nil {
		if len(prev) == 0 {
			return nil
		}
		return prev
	}
	merged := map[string]string{}
	for k, v := range next {
		if strings.TrimSpace(v) == "" {
			if old, ok := prev[k]; ok {
				v = old
			}
		}
		if strings.TrimSpace(v) != "" {
			merged[k] = v
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func cleanServer(s Server) (Server, error) {
	s.Name = strings.TrimSpace(s.Name)
	s.Transport = strings.ToLower(strings.TrimSpace(s.Transport))
	if s.Name == "" || utf8.RuneCountInString(s.Name) > maxNameRunes || strings.ContainsAny(s.Name, "\r\n") {
		return Server{}, fmt.Errorf("MCP name is required")
	}
	s.ID = idFor(s.ID, s.Name)
	switch s.Transport {
	case "http":
		u, err := url.Parse(strings.TrimSpace(s.URL))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return Server{}, fmt.Errorf("MCP %s needs an http(s) url", s.Name)
		}
		if mcp.IsAlwaysBlockedMCPHost(u.Hostname()) {
			return Server{}, fmt.Errorf("MCP %s url is not allowed", s.Name)
		}
		s.URL = u.String()
		s.Command, s.Args, s.Env = "", nil, nil
		s.Headers = cleanMap(s.Headers)
		s.AuthSecret = strings.TrimSpace(s.AuthSecret)
		if strings.ContainsAny(s.AuthSecret, "\r\n") || len(s.AuthSecret) > 4096 {
			return Server{}, fmt.Errorf("MCP %s secret is invalid", s.Name)
		}
	case "stdio":
		s.Command = strings.TrimSpace(s.Command)
		if s.Command == "" || strings.ContainsAny(s.Command, "\r\n") || utf8.RuneCountInString(s.Command) > 300 {
			return Server{}, fmt.Errorf("MCP %s needs a command", s.Name)
		}
		if len(s.Args) > maxArgs {
			return Server{}, fmt.Errorf("MCP %s has too many arguments", s.Name)
		}
		args := make([]string, 0, len(s.Args))
		for _, a := range s.Args {
			a = strings.TrimSpace(a)
			if a == "" || strings.ContainsAny(a, "\r\n") || utf8.RuneCountInString(a) > maxArgRunes {
				return Server{}, fmt.Errorf("MCP %s has an invalid argument", s.Name)
			}
			args = append(args, a)
		}
		if err := mcp.ValidateCommandSyntax(s.Command); err != nil {
			return Server{}, fmt.Errorf("MCP %s: %w", s.Name, err)
		}
		if _, err := mcp.ValidateCommandArgs(args); err != nil {
			return Server{}, fmt.Errorf("MCP %s: %w", s.Name, err)
		}
		s.Args = args
		s.URL, s.Headers, s.AuthSecret = "", nil, ""
		env, err := cleanEnv(s.Env)
		if err != nil {
			return Server{}, fmt.Errorf("MCP %s: %w", s.Name, err)
		}
		s.Env = env
	default:
		return Server{}, fmt.Errorf("MCP %s transport must be http or stdio", s.Name)
	}
	return s, nil
}

func cleanEnv(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > maxEnv {
		return nil, fmt.Errorf("too many env values")
	}
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		if strings.ContainsAny(k, "\r\n=") || strings.ContainsAny(v, "\r\n") || utf8.RuneCountInString(k) > 80 || utf8.RuneCountInString(v) > maxEnvRunes {
			return nil, fmt.Errorf("env %s is invalid", k)
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil, nil
	}
	// Shared policy floor: identifier-only keys, loader-injection key
	// denylist (PATH/NODE_OPTIONS/LD_PRELOAD/...), value size/newline bounds.
	if _, err := mcp.ValidateEnv(out); err != nil {
		return nil, err
	}
	return out, nil
}

func cleanMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func idFor(id, name string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		id = strings.TrimSpace(name)
	}
	if idPattern(id) {
		return id
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name))))
	return "mcp-" + hex.EncodeToString(sum[:4])
}

func idPattern(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i, r := range id {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok || (i == 0 && (r == '-' || r == '_' || r == '.')) {
			return false
		}
	}
	return true
}

// CleanSkillName is the name used as a directory and as the bot's lookup key.
func CleanSkillName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return "", fmt.Errorf("skill name is required")
	}
	if strings.ContainsAny(name, "/\\\r\n\x00") || name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("skill name %q is not allowed", name)
	}
	return name, nil
}

func cleanSkill(s Skill) (Skill, error) {
	var err error
	s.Name, err = CleanSkillName(s.Name)
	if err != nil {
		return Skill{}, err
	}
	s.Description = strings.TrimSpace(s.Description)
	if utf8.RuneCountInString(s.Description) > 400 {
		s.Description = string([]rune(s.Description)[:400])
	}
	s.Body = strings.TrimSpace(s.Body)
	if s.Body == "" {
		return Skill{}, fmt.Errorf("skill %s has no text", s.Name)
	}
	if utf8.RuneCountInString(s.Body) > maxSkillRunes {
		return Skill{}, fmt.Errorf("skill %s is too long", s.Name)
	}
	return s, nil
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Catalog is the text a bot reads with action=cap_list.
func Catalog(doc Document) string {
	var b strings.Builder
	var lines []string
	if !doc.builtinHostOff() {
		lines = append(lines, "- MaClaw (builtin, cannot be removed). This is the person's own MaClaw MCP host. Call it with local_task. Do not use action=cap_mcp for it, and do not say it is missing. The switch is 工具 → MCP 服务器 in the MaClaw app.")
	}
	for _, s := range doc.MCP {
		if s.Disabled || IsBuiltinHostID(s.ID) || reservedBuiltinServer(s) {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s (%s). Call with action=cap_mcp mcp_server=%s", oneLine(s.Name), s.Transport, s.ID))
	}
	if len(lines) == 0 {
		b.WriteString("MCP servers: none.\n")
	} else {
		b.WriteString("MCP servers:\n")
		for _, line := range lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	if len(doc.Skills) == 0 {
		b.WriteString("Skills: none.")
		return b.String()
	}
	b.WriteString("Skills:\n")
	for _, s := range doc.Skills {
		fmt.Fprintf(&b, "- %s", oneLine(s.Name))
		if s.Description != "" {
			fmt.Fprintf(&b, ": %s", oneLine(s.Description))
		}
		b.WriteByte('\n')
	}
	b.WriteString("Read one with action=cap_skill name=<skill> and follow that text.")
	return b.String()
}

// LookupMCP finds an enabled server by id or name.
func LookupMCP(doc Document, ref string) (Server, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Server{}, fmt.Errorf("mcp_server is required")
	}
	if IsBuiltinHostID(ref) {
		if doc.builtinHostOff() {
			return Server{}, fmt.Errorf("MCP %s is turned off", BuiltinHostID)
		}
		return Server{}, fmt.Errorf("MCP %s is the person's built-in MaClaw host. Call it with local_task, not action=cap_mcp", BuiltinHostID)
	}
	var found *Server
	for i := range doc.MCP {
		s := &doc.MCP[i]
		if strings.EqualFold(s.ID, ref) || strings.EqualFold(s.Name, ref) {
			if found != nil {
				return Server{}, fmt.Errorf("more than one MCP matches %s", ref)
			}
			found = s
		}
	}
	if found == nil {
		return Server{}, fmt.Errorf("no MCP named %s; action=cap_list shows the ones that are on", ref)
	}
	if found.Disabled {
		return Server{}, fmt.Errorf("MCP %s is turned off", found.Name)
	}
	return *found, nil
}

// LookupSkill returns one skill body.
func LookupSkill(doc Document, name string) (Skill, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Skill{}, fmt.Errorf("skill name is required")
	}
	for _, s := range doc.Skills {
		if strings.EqualFold(s.Name, name) {
			return s, nil
		}
	}
	return Skill{}, fmt.Errorf("no skill named %s; action=cap_list shows them", name)
}
