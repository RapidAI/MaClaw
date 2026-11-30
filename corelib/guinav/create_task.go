package guinav

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// createTaskID is a banner action, not a rail page. The bare
// maclaw://nav/create-task form is rejected. Canonical accepts only the
// query form produced by FormatCreateTask.
const createTaskID = "create-task"

// maxBannerLinkRunes matches the notification link_url cap.
const maxBannerLinkRunes = 500

// CreateTask is the task a pinned banner starts.
// Place is local, cloud, or remote. Type is chat or coding.
// Remote requires a coding task and the SSH fields.
type CreateTask struct {
	Place    string
	Type     string
	Command  string
	Host     string
	Port     int
	User     string
	Password string
	WorkDir  string
}

// ParseCreateTask reads a create-task link. Place and type are lowercased.
// The other fields keep their case. An invalid link returns false.
func ParseCreateTask(raw string) (CreateTask, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return CreateTask{}, false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return CreateTask{}, false
	}
	if !strings.EqualFold(parsed.Scheme, "maclaw") || !strings.EqualFold(parsed.Host, "nav") {
		return CreateTask{}, false
	}
	if strings.ToLower(strings.Trim(parsed.Path, "/")) != createTaskID {
		return CreateTask{}, false
	}
	if strings.Contains(parsed.RawQuery, ";") || parsed.RawQuery == "" {
		return CreateTask{}, false
	}
	fields, ok := createTaskQuery(parsed.RawQuery)
	if !ok {
		return CreateTask{}, false
	}
	task, ok := createTaskFromFields(fields)
	if !ok {
		return CreateTask{}, false
	}
	return task, true
}

// FormatCreateTask returns the canonical link. The result is empty when the
// task is invalid or the link is longer than the banner field.
func FormatCreateTask(task CreateTask) (string, bool) {
	if !validCreateTask(task) {
		return "", false
	}
	values := url.Values{}
	values.Set("cmd", task.Command)
	values.Set("place", task.Place)
	values.Set("type", task.Type)
	if task.Place == "remote" {
		values.Set("dir", task.WorkDir)
		values.Set("host", task.Host)
		values.Set("pass", task.Password)
		values.Set("port", strconv.Itoa(task.Port))
		values.Set("user", task.User)
	}
	out := LinkPrefix + createTaskID + "?" + values.Encode()
	if utf8.RuneCountInString(out) > maxBannerLinkRunes {
		return "", false
	}
	return out, true
}

func createTaskQuery(raw string) (map[string]string, bool) {
	fields := make(map[string]string)
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			return nil, false
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			return nil, false
		}
		keyRaw, errKey := url.QueryUnescape(part[:eq])
		valueRaw, errValue := url.QueryUnescape(part[eq+1:])
		if errKey != nil || errValue != nil {
			return nil, false
		}
		key := strings.ToLower(strings.TrimSpace(keyRaw))
		if key == "" {
			return nil, false
		}
		if _, exists := fields[key]; exists {
			return nil, false
		}
		if valueRaw == "" {
			return nil, false
		}
		fields[key] = valueRaw
	}
	return fields, true
}

func createTaskFromFields(fields map[string]string) (CreateTask, bool) {
	place := strings.ToLower(strings.TrimSpace(fields["place"]))
	kind := strings.ToLower(strings.TrimSpace(fields["type"]))
	command := strings.TrimSpace(fields["cmd"])
	if place == "" || kind == "" || command == "" {
		return CreateTask{}, false
	}
	allowed := map[string]struct{}{"place": {}, "type": {}, "cmd": {}}
	task := CreateTask{Place: place, Type: kind, Command: command}
	if place == "remote" {
		for _, key := range []string{"host", "port", "user", "pass", "dir"} {
			allowed[key] = struct{}{}
		}
		task.Host = strings.TrimSpace(fields["host"])
		task.User = strings.TrimSpace(fields["user"])
		task.Password = strings.TrimSpace(fields["pass"])
		task.WorkDir = strings.TrimSpace(fields["dir"])
		port, ok := createTaskPort(strings.TrimSpace(fields["port"]))
		if !ok {
			return CreateTask{}, false
		}
		task.Port = port
	}
	for key := range fields {
		if _, ok := allowed[key]; !ok {
			return CreateTask{}, false
		}
	}
	if !validCreateTask(task) {
		return CreateTask{}, false
	}
	return task, true
}

func validCreateTask(task CreateTask) bool {
	switch task.Place {
	case "local", "cloud", "remote":
	default:
		return false
	}
	switch task.Type {
	case "chat", "coding":
	default:
		return false
	}
	if task.Command == "" || createTaskHasControl(task.Command) {
		return false
	}
	if task.Place != "remote" {
		return task.Host == "" && task.Port == 0 && task.User == "" && task.Password == "" && task.WorkDir == ""
	}
	if task.Type != "coding" {
		return false
	}
	if task.Host == "" || task.User == "" || task.Password == "" || task.WorkDir == "" {
		return false
	}
	if task.Port < 1 || task.Port > 65535 {
		return false
	}
	if createTaskHasControl(task.Host) || createTaskHasControl(task.User) || createTaskHasControl(task.Password) || createTaskHasControl(task.WorkDir) {
		return false
	}
	if !createTaskHostOK(task.Host) {
		return false
	}
	return true
}

func createTaskPort(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func createTaskHasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func createTaskHostOK(host string) bool {
	if strings.Contains(host, "://") {
		return false
	}
	for _, r := range host {
		if unicode.IsSpace(r) {
			return false
		}
		switch r {
		case '/', '@', '?', '#', '\\':
			return false
		}
	}
	return true
}
