package plugin

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

const (
	pluginLogTailBytes    = 16 * 1024
	pluginCompileLogCap   = 1 << 20
	pluginCompileFailTail = 2 * 1024
	pluginLogRotateAt     = 1 << 20
)

// pluginLogForce lets a test write logs. Production always writes.
// Ordinary tests stay quiet so they do not touch the operator's maclaw.log.
var pluginLogForce bool

// pluginLogDirOverride redirects the host log directory in tests.
var pluginLogDirOverride string

var pluginLogMu sync.Mutex

var (
	bearerValueRE  = regexp.MustCompile(`(?i)\bbearer\s+\S+`)
	assignSecretRE = regexp.MustCompile(`(?i)"?(authorization|api[_-]?key|token|password|secret)"?\s*[:=]\s*"?[^\s",;}]+"?`)
)

// pluginLog is one go_module's log destinations.
// The host file is logs/plugins/<scope>-<name>.log. The install file is
// logs/sidecar.log. Summaries are one line in maclaw.log and carry no
// arguments, results, or environment.
type pluginLog struct {
	root  string
	scope string
	name  string
}

func pluginLogsAllowed() bool {
	if testing.Testing() && !pluginLogForce {
		return false
	}
	return true
}

func pluginLogsDir() string {
	if dir := strings.TrimSpace(pluginLogDirOverride); dir != "" {
		return dir
	}
	return corelib.MaclawLogsDir()
}

func safeLogToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "unknown"
	}
	return out
}

func (p pluginLog) hostPath() string {
	if strings.TrimSpace(p.name) == "" {
		return ""
	}
	return filepath.Join(pluginLogsDir(), "plugins", safeLogToken(p.scope)+"-"+safeLogToken(p.name)+".log")
}

func (p pluginLog) sidecarPath() string {
	if strings.TrimSpace(p.root) == "" {
		return ""
	}
	return filepath.Join(p.root, "logs", "sidecar.log")
}

func redactPluginLog(s string) string {
	s = bearerValueRE.ReplaceAllString(s, "Bearer [redacted]")
	return assignSecretRE.ReplaceAllString(s, "$1=[redacted]")
}

func notePluginPhase(p pluginLog, phase, status string, durationMS int64, pid, exitCode int) {
	if !pluginLogsAllowed() || strings.TrimSpace(p.name) == "" {
		return
	}
	line := "[plugin] name=" + safeLogToken(p.name) +
		" scope=" + safeLogToken(p.scope) +
		" phase=" + phase +
		" duration_ms=" + strconv.FormatInt(durationMS, 10) +
		" pid=" + strconv.Itoa(pid) +
		" exit=" + strconv.Itoa(exitCode) +
		" status=" + status
	_ = appendPluginLog(filepath.Join(pluginLogsDir(), "maclaw.log"), line)
}

func notePluginBuild(opt CompileOptions, output string, failed bool, durationMS int64, status string) {
	p := pluginLog{root: opt.Root, scope: opt.Scope, name: opt.Name}
	if strings.TrimSpace(status) == "" {
		status = "build_failed"
	}
	notePluginPhase(p, "build", status, durationMS, 0, 0)
	if !pluginLogsAllowed() || output == "" {
		return
	}
	body := output
	if failed {
		if len(body) > pluginCompileFailTail {
			body = body[len(body)-pluginCompileFailTail:]
		}
	} else if len(body) > pluginCompileLogCap {
		body = body[:pluginCompileLogCap]
	}
	block := time.Now().UTC().Format(time.RFC3339) + " build\n" + body
	if path := p.sidecarPath(); path != "" {
		_ = appendPluginLog(path, block)
	}
	if path := p.hostPath(); path != "" {
		_ = appendPluginLog(path, block)
	}
}

func (p pluginLog) protocol(reason string) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return
	}
	p.detail("protocol", reason)
}

func (p pluginLog) stderrLine(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	p.detail("stderr", line)
}

func (p pluginLog) detail(kind, text string) {
	if !pluginLogsAllowed() {
		return
	}
	line := time.Now().UTC().Format(time.RFC3339) + " " + kind + " " + text
	if path := p.sidecarPath(); path != "" {
		_ = appendPluginLog(path, line)
	}
	if path := p.hostPath(); path != "" {
		_ = appendPluginLog(path, line)
	}
}

func appendPluginLog(path, text string) error {
	if path == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text = redactPluginLog(text)
	pluginLogMu.Lock()
	defer pluginLogMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if st, err := os.Stat(path); err == nil && st.Size() >= pluginLogRotateAt {
		rolled := path + ".1"
		_ = os.Remove(rolled)
		_ = os.Rename(path, rolled)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}

func copyPluginStderr(p pluginLog, r io.Reader) {
	sc := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 256*1024)
	for sc.Scan() {
		p.stderrLine(sc.Text())
	}
}

func readLogTail(path string, n int) string {
	blob, err := os.ReadFile(path)
	if err != nil || len(blob) == 0 {
		return ""
	}
	if len(blob) > n {
		blob = blob[len(blob)-n:]
	}
	return string(blob)
}

func notePluginStop(lp *LivePlugin) {
	if lp == nil {
		return
	}
	pid := 0
	if lp.cmd != nil && lp.cmd.Process != nil {
		pid = lp.cmd.Process.Pid
	}
	notePluginPhase(pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}, "stop", "stopped", 0, pid, 0)
}
