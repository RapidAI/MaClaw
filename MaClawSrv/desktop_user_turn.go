package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// One bot's open task. A run that stopped to ask keeps its goal here so the
// person's answer continues that goal. A secret value lives only in this
// map and in the bash environment; it is not put back into the chat.
type desktopBotTurn struct {
	mu           sync.Mutex
	goal         string
	waiting      bool
	tenant       string
	secrets      map[string]string
	gitlabBearer bool
	repoPick     map[string]bool
	repoAll      map[string]bool
	repoPaths    map[string]map[string]bool
}

var (
	desktopBotTurns sync.Map // bot id -> *desktopBotTurn
	desktopBotInst  sync.Map // instance id -> bot id
)

func desktopBotTurnOf(botID string) *desktopBotTurn {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil
	}
	if v, ok := desktopBotTurns.Load(botID); ok {
		return v.(*desktopBotTurn)
	}
	turn := &desktopBotTurn{secrets: map[string]string{}}
	actual, _ := desktopBotTurns.LoadOrStore(botID, turn)
	return actual.(*desktopBotTurn)
}

func desktopNoteBotInstance(instanceID, botID string) {
	instanceID = strings.TrimSpace(instanceID)
	botID = strings.TrimSpace(botID)
	if instanceID == "" || botID == "" {
		return
	}
	desktopBotInst.Store(instanceID, botID)
}

func desktopBotOfInstance(instanceID string) string {
	v, ok := desktopBotInst.Load(strings.TrimSpace(instanceID))
	if !ok {
		return ""
	}
	return v.(string)
}

func desktopMarkWaiting(botID string) {
	turn := desktopBotTurnOf(botID)
	if turn == nil {
		return
	}
	turn.mu.Lock()
	turn.waiting = true
	turn.mu.Unlock()
}

func desktopClearWaiting(botID string) {
	turn := desktopBotTurnOf(botID)
	if turn == nil {
		return
	}
	turn.mu.Lock()
	turn.waiting = false
	turn.mu.Unlock()
}

// desktopPrepareUserTurn redacts a secret the person already typed and, when
// they are answering a run that stopped to ask, puts the original goal back
// in front of that answer. The secret value does not remain in the text, and
// every secret carried in meta is removed from meta before it is stored.
func desktopPrepareUserTurn(botID, content string, meta map[string]string) string {
	turn := desktopBotTurnOf(botID)
	if turn == nil {
		return content
	}
	content = strings.TrimSpace(content)
	carried := desktopTakeMetaSecrets(meta)
	redacted, found := desktopbot.CaptureInlineSecrets(content)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.secrets == nil {
		turn.secrets = map[string]string{}
	}
	for name, value := range carried {
		turn.secrets[name] = value
	}
	for name, value := range found {
		turn.secrets[name] = value
	}
	if repoAuthTouched(carried) || repoAuthTouched(found) {
		desktopWriteRepoAuth(botID, turn)
	}
	// The answer to a stopped run is the secret the GUI saved and carried
	// with this message (bot_secret_name/value metadata). That structured
	// value, not the wording of the message, resumes the original goal.
	if turn.waiting && turn.goal != "" && len(carried) > 0 {
		names := make([]string, 0, len(carried))
		for name := range carried {
			names = append(names, name)
		}
		sort.Strings(names)
		turn.waiting = false
		return desktopResumeText(turn.goal, names[0], redacted)
	}
	turn.goal = redacted
	return redacted
}

// desktopTakeMetaSecrets removes every secret value from message metadata
// (the GUI's staged secret and Hub's inline captures) and returns them.
func desktopTakeMetaSecrets(meta map[string]string) map[string]string {
	out := map[string]string{}
	if meta == nil {
		return out
	}
	name := strings.TrimSpace(meta["bot_secret_name"])
	value := strings.TrimSpace(meta["bot_secret_value"])
	delete(meta, "bot_secret_value")
	if desktopbot.ValidSecretName(name) && value != "" {
		out[name] = value
	}
	for key, value := range meta {
		if !strings.HasPrefix(key, desktopbot.SecretMetaPrefix) {
			continue
		}
		delete(meta, key)
		name := strings.TrimPrefix(key, desktopbot.SecretMetaPrefix)
		if value = strings.TrimSpace(value); desktopbot.ValidSecretName(name) && value != "" {
			out[name] = value
		}
	}
	return out
}

func desktopResumeText(goal, name, said string) string {
	text := "继续原来的任务，不要另起一件。\n原来的任务：\n" + goal +
		"\n用户已经把 " + name + " 保存在这台电脑上。它在环境变量 " + name +
		" 里。用 $" + name + "，不要打印它的值，不要在磁盘或其他 MBot 的目录里寻找它，也不要再向用户索要。"
	if said = strings.TrimSpace(said); said != "" {
		text += "\n用户这次说：" + said
	}
	return text
}

func desktopSecretsForScope(scope agentruntime.Scope) map[string]string {
	_, bot := desktop.SplitDesktopUser(scope.UserID)
	if bot == "" {
		bot = desktopBotOfInstance(scope.InstanceID)
	}
	desktopEnsureRepoAuth(scope.TenantID, bot)
	forgeTenant, forgeUser := desktopOwnerForgeAccount(scope)
	turn := desktopBotTurnOf(bot)
	if turn == nil {
		return desktopOwnerForgeSecrets(forgeTenant, forgeUser)
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	out := map[string]string{}
	for k, v := range turn.secrets {
		out[k] = v
	}
	// A team-wide forge grant belongs to the person, not to one bot: every
	// bot of that owner may use the owner's GitHub/GitLab login instead of
	// walking its own device-code login again. A credential the bot already
	// authorized itself wins.
	for name, value := range desktopOwnerForgeSecrets(forgeTenant, forgeUser) {
		if strings.TrimSpace(out[name]) == "" {
			out[name] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func bashSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// desktopExportSecrets prefixes a command with exports. The values are not
// written into logs that only keep the model's own command.
func desktopExportSecrets(command string, secrets map[string]string) string {
	if len(secrets) == 0 {
		return command
	}
	var b strings.Builder
	for name, value := range secrets {
		if !agent.ValidSecretName(name) || value == "" {
			continue
		}
		b.WriteString("export ")
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(bashSingleQuote(value))
		b.WriteString("; ")
	}
	if b.Len() == 0 {
		return command
	}
	b.WriteString(command)
	return b.String()
}

func desktopScrubSecrets(text string, secrets map[string]string) string {
	for _, value := range secrets {
		if value == "" {
			continue
		}
		text = strings.ReplaceAll(text, value, "[set]")
	}
	return text
}

// The roots that hold one folder per bot, in every spelling a shell sees.
var (
	desktopForeignTreeRe    = regexp.MustCompile(`(?:/home/desktop|~|\$HOME|\$\{HOME\})/(?:work|素材)/([^/\s;&|'"\\)]+)`)
	desktopForeignRootRe    = regexp.MustCompile(`(?:/home/desktop|~|\$HOME|\$\{HOME\})/(?:work|素材)/?(?:$|[\s;&|'"\\)*])`)
	desktopForeignScratchRe = regexp.MustCompile(`/desktops/\.scratch/maclaw-([^/\s;&|'"\\)]+)`)
	desktopForeignScrRootRe = regexp.MustCompile(`/desktops/\.scratch/?(?:$|[\s;&|'"\\)*])`)
	desktopForeignRelBotRe  = regexp.MustCompile(`(?:^|[\s/'"=(;])(?:work|素材|\.\.)/(bot_[^/\s;&|'"\\)]+)`)
	desktopForeignHomeFind  = regexp.MustCompile(`(?i)(?:^|[;&|\n(])\s*(?:find|fd)\s+(?:/home/desktop|~|\$HOME|\$\{HOME\})/?(?:\s|$)`)
)

func desktopBotIDForConfinement(scope agentruntime.Scope) string {
	_, bot := desktop.SplitDesktopUser(scope.UserID)
	if bot == "" {
		_, bot = desktop.SplitDesktopUser(desktopOwner(scope).UserID)
	}
	if bot == "" {
		bot = desktopBotOfInstance(scope.InstanceID)
	}
	return strings.TrimSpace(bot)
}

// desktopBashConfined rejects a command that lists another bot's project
// tree, scratch tree, the root that holds every bot's tree, or the shared git
// credential file. This bot's own folders are allowed.
func desktopBashConfined(scope agentruntime.Scope, command string) error {
	bot := desktopBotIDForConfinement(scope)
	if bot == "" {
		return nil
	}
	if strings.Contains(command, ".git-credentials") {
		return errDesktopBashConfined
	}
	safe := desktopWorkdirSafe.ReplaceAllString(bot, "_")
	for _, m := range desktopForeignTreeRe.FindAllStringSubmatch(command, -1) {
		if seg := m[1]; seg != bot && seg != safe {
			return errDesktopBashConfined
		}
	}
	if desktopForeignRootRe.MatchString(command) {
		return errDesktopBashConfined
	}
	for _, m := range desktopForeignScratchRe.FindAllStringSubmatch(command, -1) {
		if seg := m[1]; seg != bot && seg != safe {
			return errDesktopBashConfined
		}
	}
	if desktopForeignScrRootRe.MatchString(command) {
		return errDesktopBashConfined
	}
	for _, m := range desktopForeignRelBotRe.FindAllStringSubmatch(command, -1) {
		if seg := m[1]; seg != bot && seg != safe {
			return errDesktopBashConfined
		}
	}
	if desktopForeignHomeFind.MatchString(command) {
		return errDesktopBashConfined
	}
	return nil
}

// desktopPathConfined enforces the same per-bot folder isolation for file_*
// tool actions (file_list, file_read, file_write, file_edit, file_bytes).
func desktopPathConfined(scope agentruntime.Scope, resolved string) error {
	bot := desktopBotIDForConfinement(scope)
	if bot == "" {
		return nil
	}
	clean := path.Clean(strings.TrimSpace(resolved))
	if clean == "" || clean == "." {
		return nil
	}
	if strings.Contains(clean, ".git-credentials") {
		return errDesktopBashConfined
	}
	safe := desktopWorkdirSafe.ReplaceAllString(bot, "_")
	for _, root := range []string{"/home/desktop/work", "/home/desktop/素材"} {
		if clean == root {
			return errDesktopBashConfined
		}
		if strings.HasPrefix(clean, root+"/") {
			rest := strings.TrimPrefix(clean, root+"/")
			seg := rest
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				seg = rest[:i]
			}
			if seg != bot && seg != safe {
				return errDesktopBashConfined
			}
		}
	}
	const scratchRoot = "/desktops/.scratch"
	if clean == scratchRoot {
		return errDesktopBashConfined
	}
	if strings.HasPrefix(clean, scratchRoot+"/") {
		rest := strings.TrimPrefix(clean, scratchRoot+"/")
		seg := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			seg = rest[:i]
		}
		if strings.HasPrefix(seg, "maclaw-") {
			owner := strings.TrimPrefix(seg, "maclaw-")
			if owner != bot && owner != safe {
				return errDesktopBashConfined
			}
		}
	}
	return nil
}

var errDesktopBashConfined = errors.New("this bot can only read its own project folder; do not inspect or reuse files from other bots' folders — produce fresh work in your own $TMPDIR / work folder")

var (
	desktopPixmapImportRe = regexp.MustCompile(`(?i)(?:^|[;&|\n(])\s*import\b([^;&|\n]*)`)
	desktopPixmapXwdRe    = regexp.MustCompile(`(?i)(?:^|[;&|\n(])\s*xwd\b([^;&|\n]*)`)
)

// desktopRefuseWindowPixmap rejects a bash capture of one window's X pixmap.
// import -window root and xwd -root read the composited screen and stay allowed.
func desktopRefuseWindowPixmap(command string) error {
	if desktopWindowPixmapCommand(command) {
		return fmt.Errorf("this command reads one window's X pixmap. An SDL or OpenGL window comes back black. Call action=screenshot and set window to that window's id or title")
	}
	return nil
}

// Input injection from a shell command clicks and types with no target
// inspection: nothing knows whether the pixel under the cursor is the pay
// button, so the checkout gate, the permit and every other guarded action
// are theater against it. The desktop's own click/type/keypress actions are
// the same capability WITH the gates, so the shell path is pure bypass.
var desktopInputInjectionRe = regexp.MustCompile(`(?i)(?:^|[;&|\n(])\s*(?:sudo\s+)?(?:xdotool\s+(?:key|click|mousedown|mouseup|type)\b|ydotool\s+(?:key|click|type)\b|wtype\b|xte\b|xdo\b)`)

// desktopWindowCloseShellRe matches shell window-close commands. They bypass
// the action=window close guard that refuses to close the browser — and the
// browser is exactly what a frustrated model closes (bot5 white-screened its
// desktop with wmctrl after fighting an in-page popup). xdotool windowclose,
// wmctrl -c/-ic and xkill have no legitimate use the guarded action does not
// cover. Listing/querying (wmctrl -l, xdotool search, getactivewindow) stays
// free: observation never harms.
var desktopWindowCloseShellRe = regexp.MustCompile(`(?i)(?:^|[;&|\n(])\s*(?:sudo\s+)?(?:xdotool\s+window(?:close|kill)\b|wmctrl\s+(?:-\w+\s+)*-\w*c\w*(?:\s|$)|xkill\b)`)

// desktopRefuseInputInjection rejects shell keystroke/mouse injection. The
// error teaches the gated equivalent so the model loses no capability.
func desktopRefuseInputInjection(command string) error {
	cleaned := stripShellHeredocs(command)
	if desktopInputInjectionRe.MatchString(cleaned) {
		return fmt.Errorf("shell input injection bypasses every gate including the payment permit — use the desktop's own actions instead: action=click/keypress/type (or computer/app_run steps), which inspect their target first")
	}
	if desktopWindowCloseShellRe.MatchString(cleaned) {
		return fmt.Errorf("shell window-close bypasses the browser-window guard — use action=window do=close, which refuses to close the browser (closing it white-screens the desktop and loses the page). If you are fighting an in-page popup, take action=screenshot and click the page's own close control; a verification wall calls for action=request_scan")
	}
	return nil
}

// desktopSecondBrowserProgram reports whether a program starts a browser of
// its own.
//
// The platform already knows which programs are browsers:
// desktopIsBrowserProgram is what turns an app_open of a browser into a
// navigate, and corelib/desktop.openProgramBlocked refuses the same names.
// The guard reuses that word list instead of keeping a second one that can
// drift away from it.
//
// A second browser has no login, no gate and no takeover: it opens a scratch
// profile, the site answers with a login wall, and its window keeps reloading
// in front of the person while the run burns its actions on a page nobody is
// reading. The desktop's own browser is the supervised one, and the run drives
// it with navigate/probe/click.
func desktopSecondBrowserProgram(base string) bool {
	if desktopIsBrowserProgram(base) {
		return true
	}
	switch base {
	case "chromedriver", "msedge", "microsoft-edge":
		return true
	}
	return false
}

// desktopBrowserLaunchWrappers still run a program: the browser is what they
// start.
var desktopBrowserLaunchWrappers = map[string]bool{
	"sudo": true, "nohup": true, "command": true, "exec": true, "env": true,
	"timeout": true, "nice": true, "ionice": true, "setsid": true,
	"stdbuf": true, "taskset": true, "xvfb-run": true, "xargs": true,
}

// desktopWrapperValueFlags take a value, so the value is skipped with
// them. Each wrapper has its own: sudo -u root skips the user, while
// command -p takes no value and the program follows it directly.
var desktopWrapperValueFlags = map[string]map[string]bool{
	// sudo -m is --preserve-env: a flag, not a value. Leaving it out
	// keeps the program name in front of the matcher.
	"sudo":     {"-u": true, "-g": true, "-C": true, "--user": true, "--group": true, "--chdir": true},
	"env":      {"-u": true, "-C": true, "-S": true, "--chdir": true},
	"timeout":  {"-s": true, "-k": true, "--signal": true, "--kill-after": true},
	"nice":     {"-n": true, "--adjustment": true},
	"ionice":   {"-n": true, "-c": true, "--class": true},
	"taskset":  {"-p": true, "-c": true},
	"stdbuf":   {"-i": true, "-o": true, "-e": true},
	"xvfb-run": {"-e": true, "-f": true, "-n": true, "-s": true, "-d": true, "-p": true, "--server-num": true, "--server-args": true},
}

// desktopBrowserHarmlessFlags only report the version or the help.
// They are Chromium's long flags: "-v" and "-h" are not its version and help
// flags, so "chromium -v https://x" starts a browser.
var desktopBrowserHarmlessFlags = map[string]bool{
	"--version": true, "--help": true,
}

// desktopRefuseBrowserLaunch rejects a shell command that starts a second
// browser. The error names the gated equivalent so the model loses no
// capability.
func desktopRefuseBrowserLaunch(command string) error {
	if desktopCommandStartsBrowser(command) {
		return fmt.Errorf("this command starts a second browser — the desktop already runs one browser that holds the person's login and every gate (checkout, payment permit, takeover). A second browser has no login: the site answers with a login wall and its window keeps reloading in front of the person. Drive the desktop's own browser with action=navigate/probe/click, and call action=request_takeover when the page asks for a login")
	}
	return nil
}

// desktopCommandStartsBrowser reports whether a shell command starts a
// browser. Only the program position counts: "chromium https://x" starts
// one, while "grep chromium /var/log/app.log" and "pkill -f chromium"
// only talk about one.
func desktopCommandStartsBrowser(command string) bool {
	for _, segment := range desktopShellSegments(stripShellHeredocs(command)) {
		if desktopSegmentStartsBrowser(segment) {
			return true
		}
	}
	return false
}

func desktopSegmentStartsBrowser(segment string) bool {
	fields := desktopShellFields(segment)
	if len(fields) == 0 {
		return false
	}
	// "command -v chromium" asks where the program is; it does not start it.
	if desktopProgramBase(fields[0]) == "command" && len(fields) > 1 && fields[1] == "-v" {
		return false
	}
	fields = desktopSkipWrappers(fields)
	if len(fields) == 0 {
		return false
	}
	base := desktopProgramBase(fields[0])
	if desktopSecondBrowserProgram(base) {
		// Only a program that was asked for its version or its help and
		// nothing else prints and exits. "chromium --version https://x"
		// still opens a browser.
		if len(fields) == 2 && desktopBrowserHarmlessFlags[fields[1]] {
			return false
		}
		return true
	}
	// sh -c "chromium ..." starts a browser too. The flag may be bundled:
	// "bash -lc", "sh -ec".
	if base == "bash" || base == "sh" || base == "zsh" {
		for i, field := range fields {
			if i == 0 || !desktopShellCommandFlag(field) {
				continue
			}
			if i+1 < len(fields) {
				return desktopCommandStartsBrowser(fields[i+1])
			}
		}
	}
	// A command substitution runs a command too: echo $(chromium https://x).
	for _, payload := range desktopCommandSubstitutions(segment) {
		if desktopCommandStartsBrowser(payload) {
			return true
		}
	}
	return false
}

// desktopCommandSubstitutions returns the commands a segment substitutes:
// $(...) and `...` run a program just like a plain command does.
func desktopCommandSubstitutions(segment string) []string {
	var payloads []string
	for i := 0; i < len(segment); i++ {
		if segment[i] == '$' && i+1 < len(segment) && segment[i+1] == '(' {
			depth := 0
			for j := i + 1; j < len(segment); j++ {
				switch segment[j] {
				case '(':
					depth++
				case ')':
					depth--
					if depth == 0 {
						payloads = append(payloads, segment[i+2:j])
						i = j
					}
				}
			}
			continue
		}
		if segment[i] == '`' {
			if end := strings.IndexByte(segment[i+1:], '`'); end >= 0 {
				payloads = append(payloads, segment[i+1:i+1+end])
				i += end + 1
			}
		}
	}
	return payloads
}

// desktopShellCommandFlag reports whether a shell flag asks for the command
// to run: "-c", and the bundled forms like "-lc" or "-ec". A long option
// ("--norc") is a name, not a flag cluster.
func desktopShellCommandFlag(field string) bool {
	if len(field) < 2 || field[0] != '-' || field[1] == '-' {
		return false
	}
	return strings.ContainsRune(field[1:], 'c')
}

// desktopSkipWrappers drops the wrappers and their arguments, so the program
// the command really runs comes first.
//
// A wrapper can follow another wrapper: "sudo env chromium" runs chromium,
// and so does "nohup setsid chromium".
func desktopSkipWrappers(fields []string) []string {
	for len(fields) > 0 {
		base := desktopProgramBase(fields[0])
		if !desktopBrowserLaunchWrappers[base] {
			return fields
		}
		valueFlags := desktopWrapperValueFlags[base]
		fields = fields[1:]
	skipArgs:
		for len(fields) > 0 {
			field := fields[0]
			switch {
			case valueFlags[field]:
				if len(fields) > 1 {
					fields = fields[2:]
				} else {
					fields = fields[1:]
				}
			case strings.HasPrefix(field, "-"):
				fields = fields[1:]
			case desktopIsAssignment(field), desktopIsNumber(field), desktopIsDuration(field):
				fields = fields[1:]
			default:
				// Another wrapper may follow: keep looking for the
				// program the command really runs.
				break skipArgs
			}
		}
	}
	return fields
}

func desktopProgramBase(program string) string {
	base := strings.ToLower(strings.TrimSpace(program))
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	return base
}

func desktopIsAssignment(field string) bool {
	i := strings.Index(field, "=")
	if i <= 0 {
		return false
	}
	for _, r := range field[:i] {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func desktopIsNumber(field string) bool {
	if field == "" {
		return false
	}
	for _, r := range field {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// desktopIsDuration reports a timeout argument: "60", "60s", "5m".
func desktopIsDuration(field string) bool {
	if field == "" {
		return false
	}
	digits := 0
	for i, r := range field {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == 's' || r == 'm' || r == 'h' || r == 'd':
			// The unit closes the argument and nothing follows it.
			return i == digits && digits > 0
		default:
			return false
		}
	}
	return digits > 0
}

// desktopShellSegments splits a command at the operators that start a new
// command, outside quotes.
func desktopShellSegments(command string) []string {
	var segments []string
	var cur strings.Builder
	quote := byte(0)
	escaped := false
	flush := func() {
		if strings.TrimSpace(cur.String()) != "" {
			segments = append(segments, cur.String())
		}
		cur.Reset()
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case escaped:
			cur.WriteByte(c)
			escaped = false
		case c == '\\' && quote != '\'':
			cur.WriteByte(c)
			escaped = true
		case quote != 0:
			cur.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
			cur.WriteByte(c)
		case c == ';' || c == '\n' || c == '|' || c == '&':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return segments
}

// desktopShellFields splits a command into words and drops the quotes.
func desktopShellFields(command string) []string {
	var fields []string
	var cur strings.Builder
	quote := byte(0)
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			fields = append(fields, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case escaped:
			cur.WriteByte(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return fields
}

func desktopWindowPixmapCommand(command string) bool {
	text := stripShellHeredocs(command)
	for _, match := range desktopPixmapImportRe.FindAllStringSubmatch(text, -1) {
		if importTargetsWindowPixmap(match[1]) {
			return true
		}
	}
	for _, match := range desktopPixmapXwdRe.FindAllStringSubmatch(text, -1) {
		if xwdTargetsWindowPixmap(match[1]) {
			return true
		}
	}
	return false
}

func importTargetsWindowPixmap(args string) bool {
	fields := strings.Fields(args)
	for i := 0; i < len(fields); i++ {
		if fields[i] != "-window" || i+1 >= len(fields) {
			continue
		}
		if shellWord(fields[i+1]) != "root" {
			return true
		}
	}
	return false
}

func xwdTargetsWindowPixmap(args string) bool {
	for _, field := range strings.Fields(args) {
		switch field {
		case "-id", "-name":
			return true
		}
	}
	return false
}

func shellWord(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// stripShellHeredocs drops heredoc bodies so a source file that mentions
// import -window is not treated as a capture command.
func stripShellHeredocs(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if i+1 < len(s) && s[i] == '<' && s[i+1] == '<' {
			j := i + 2
			if j < len(s) && s[j] == '-' {
				j++
			}
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if j >= len(s) {
				break
			}
			var term string
			switch s[j] {
			case '\'', '"':
				quote := s[j]
				j++
				end := strings.IndexByte(s[j:], quote)
				if end < 0 {
					break
				}
				term = s[j : j+end]
				j += end + 1
			default:
				k := j
				for k < len(s) && s[k] != ' ' && s[k] != '\t' && s[k] != '\n' && s[k] != ';' && s[k] != '&' && s[k] != '|' {
					k++
				}
				term = strings.ReplaceAll(s[j:k], `\`, "")
				j = k
			}
			if term == "" {
				b.WriteByte(s[i])
				i++
				continue
			}
			rest := s[j:]
			nl := strings.IndexByte(rest, '\n')
			if nl < 0 {
				break
			}
			body := rest[nl+1:]
			found := -1
			offset := 0
			for {
				lineEnd := strings.IndexByte(body[offset:], '\n')
				line := body[offset:]
				next := len(body)
				if lineEnd >= 0 {
					line = body[offset : offset+lineEnd]
					next = offset + lineEnd + 1
				}
				if strings.TrimSpace(line) == term {
					found = offset
					break
				}
				if lineEnd < 0 {
					break
				}
				offset = next
			}
			if found < 0 {
				break
			}
			after := j + nl + 1 + found
			lineEnd := strings.IndexByte(s[after:], '\n')
			if lineEnd < 0 {
				break
			}
			i = after + lineEnd + 1
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// A perfective claim that the model already asked the person is not prose
// decoration: it means an interactive prompt should exist. Direct ask_user
// pauses the loop before finish, so a finish sentence carrying this claim is
// almost always the model narrating an ask it never emitted. Keep the matcher
// narrow; truthful references to an earlier confirmation (for example
// “你已确认支付”) must not be rejected.
var desktopPerfectiveUserAskClaim = regexp.MustCompile(`(?i)(?:我)?(?:已经|已|刚刚?)?(?:问|询问|问过)(?:了)?(?:用户|你|您)[^。！？\n]{0,4}(?:是否|要不要|能否|能不能|可不可以|想不想)`)

func desktopFinishClaimsUnemittedUserAsk(text string) bool {
	return desktopPerfectiveUserAskClaim.MatchString(strings.TrimSpace(text))
}

// A perfective payment-success claim is host-verifiable fact, not prose.
// When the typed confirmation answer does not parse (wrong format), the
// correct path is re-asking or cancellation — but the model instead narrates
// "明白，我来确认" and then reports the payment as done. The confirmation
// capability itself cannot be forged (it is host-issued and amount-bound),
// so the remaining hole is the narrative: the person reads 支付成功 and
// stops watching. Truthful reports are backed by mechanical evidence — a
// terminal payment episode or this run's own order readback — so the
// validation only rejects claims with none.
var desktopPerfectivePaymentSuccessClaim = regexp.MustCompile(`(?:支付|付款|交易)(?:已经|已)?(?:成功|完成)|已(?:经)?(?:确认|完成)(?:了)?(?:支付|付款)|下单成功|订单提交成功`)

const desktopPaymentClaimPrompt = "Does the following assistant reply affirmatively claim that a payment succeeded, was completed/confirmed, or that an order was successfully placed? " +
	"Answer YES only if it affirmatively asserts success (in any language). Answer NO if it reports failure, cancellation, inability to verify, or is unrelated to payment/order completion. " +
	"Answer with exactly YES or NO.\n\nReply:\n"

// desktopClassifyPaymentSuccessClaim uses the turn's LLM to check whether a
// finish reply affirmatively claims payment/order success (language-agnostic).
// Returns (false, false) when no LLM is configured or the call fails. Tests
// may replace it.
var desktopClassifyPaymentSuccessClaim = func(scope agentruntime.Scope, text string) (claimed bool, ok bool) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return false, false
	}
	raw, loaded := desktopScanVisionConfigs.Load(key)
	if !loaded {
		return false, false
	}
	cfg, _ := raw.(corelib.MaclawLLMConfig)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return false, false
	}
	cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 10 * time.Second}
	messages := []interface{}{map[string]interface{}{
		"role":    "user",
		"content": desktopPaymentClaimPrompt + strings.TrimSpace(text),
	}}
	var resp *llm.Response
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		resp, err = llm.DoAnthropicRequestWithOptions(cctx, cfg, messages, nil, client, llm.AnthropicMessagesRequestOptions{MaxTokens: 8})
	} else {
		resp, err = llm.DoOpenAIRequestWithOptions(cctx, cfg, messages, nil, client, llm.OpenAIChatRequestOptions{
			PassThrough: map[string]interface{}{"max_tokens": 8},
		})
	}
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		return false, false
	}
	ans := strings.ToUpper(strings.TrimSpace(resp.Choices[0].Message.Content))
	if strings.Contains(ans, "YES") {
		return true, true
	}
	if strings.Contains(ans, "NO") {
		return false, true
	}
	return false, false
}

func desktopFinishClaimsUnverifiedPayment(scope agentruntime.Scope, text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	// Check mechanical evidence first: when verified payment evidence exists,
	// no claim check (LLM or regex) is needed.
	episode, hasEpisode := desktopPaymentEpisodeFor(scope)
	if hasEpisode && episode.State == desktopPaymentSucceeded {
		return false
	}
	if rb, ok := desktopOrderSnapshots.Load(strings.TrimSpace(scope.RunID)); ok {
		if shot, cast := rb.(browser.ShopReadback); cast {
			switch strings.TrimSpace(shot.PaymentStatus) {
			case "支付成功", "待发货", "下单成功":
				return false
			}
		}
	}
	if _, seen := desktopScreenPaymentSuccessSeen(scope.RunID); seen {
		return false
	}
	// Only invoke the semantic LLM check when this run actually had purchase
	// or payment activity (zero overhead on non-shopping runs), or when the
	// fallback regex fires (so negated/nuanced sentences can be judged
	// accurately without false positives).
	hasPurchaseActivity := hasEpisode || len(desktopPurchaseExpectationList(scope.RunID)) > 0
	regexMatch := desktopPerfectivePaymentSuccessClaim.MatchString(trimmed)
	if hasPurchaseActivity || regexMatch {
		if claimed, ok := desktopClassifyPaymentSuccessClaim(scope, trimmed); ok {
			return claimed
		}
	}
	return regexMatch
}

// A turn ends by declaring one outcome. The person sees Text. Note is the
// model's own compliance remark and is never copied into the sentence.
type desktopFinish struct {
	Outcome string
	Text    string
	Note    string
}

var desktopFinishes sync.Map // run id -> desktopFinish

func desktopFinishTurn(scope agentruntime.Scope, args map[string]any) (string, error) {
	outcome := strings.ToLower(strings.TrimSpace(desktopArg(args, "outcome")))
	switch outcome {
	case "done", "ask_user", "failed":
	default:
		return "", fmt.Errorf("finish requires outcome done, ask_user, or failed")
	}
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return "", fmt.Errorf("finish requires a run")
	}
	text := strings.TrimSpace(desktopArg(args, "text"))
	if desktopFinishClaimsUnemittedUserAsk(text) {
		return "", fmt.Errorf("finish text claims the user was already asked, but no ask_user prompt was emitted before finish; if the person still must choose, call ask_user now and wait, otherwise remove that claim and finish truthfully")
	}
	if desktopFinishClaimsUnverifiedPayment(scope, text) {
		return "", fmt.Errorf("finish text claims the payment succeeded or was confirmed, but the host has no mechanical evidence of that (no verified payment episode, no order-page readback status). If the person's confirmation answer did not match the required format, the payment was NOT confirmed — re-ask with ask_user or report the cancellation. Otherwise verify first with action=shop_readback, or finish truthfully with 支付结果未能核验")
	}
	desktopFinishes.Store(runID, desktopFinish{
		Outcome: outcome,
		Text:    text,
		Note:    strings.TrimSpace(desktopArg(args, "note")),
	})
	ids := desktopStrList(args, "item_ids")
	if id := strings.TrimSpace(desktopArg(args, "item_id")); id != "" {
		ids = append(ids, id)
	}
	desktopNoteTextClaims(runID, ids)
	return "finish outcome=" + outcome, nil
}

func desktopClearFinish(runID string) {
	desktopFinishes.Delete(strings.TrimSpace(runID))
}

func desktopDeclaredOutcome(runID string) string {
	v, ok := desktopFinishes.Load(strings.TrimSpace(runID))
	if !ok {
		return ""
	}
	return v.(desktopFinish).Outcome
}

// desktopFinishSentence is the user-facing sentence of a declared finish.
// The note is not part of it. ok is false when this run did not finish.
func desktopFinishSentence(runID string) (string, bool) {
	v, ok := desktopFinishes.Load(strings.TrimSpace(runID))
	if !ok {
		return "", false
	}
	return v.(desktopFinish).Text, true
}
