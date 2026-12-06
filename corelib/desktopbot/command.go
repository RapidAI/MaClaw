package desktopbot

import (
	"regexp"
	"strings"
	"unicode"
)

// A person's message must never carry the command that produced it.
//
// A scheduled check runs on the far side of an ssh line, and the sentence
// that came back used to quote the whole line: the key path, the port, the
// host and the working directory included (2026-12-06, 小模型训练). The
// model is told to write the message without commands, and this is the
// backstop for whatever slips through: the command never reaches the person.
//
// StripCommandText removes command runs and the secrets around them. It is
// deliberately conservative about prose: a Chinese sentence, an English word
// without a path in it and a plain number all end a command run.

// commandWords start a shell command. A run begins at one of these.
var commandWords = map[string]bool{
	"ssh": true, "scp": true, "sftp": true, "sshpass": true, "ssh-keygen": true,
	"curl": true, "wget": true, "nc": true, "netcat": true, "telnet": true,
	"bash": true, "sh": true, "zsh": true, "fish": true, "dash": true, "source": true,
	"python": true, "python3": true, "pip": true, "pip3": true, "conda": true,
	"node": true, "npm": true, "npx": true, "yarn": true, "pnpm": true,
	"go": true, "cargo": true, "java": true, "mvn": true, "gradle": true,
	"git": true, "svn": true, "hg": true,
	"docker": true, "docker-compose": true, "podman": true, "kubectl": true, "helm": true,
	"systemctl": true, "service": true, "journalctl": true, "supervisorctl": true,
	"make": true, "cmake": true, "ninja": true,
	"ls": true, "cd": true, "pwd": true, "cat": true, "head": true, "tail": true,
	"grep": true, "egrep": true, "fgrep": true, "awk": true, "sed": true, "cut": true,
	"sort": true, "uniq": true, "wc": true, "diff": true, "less": true, "more": true,
	"find": true, "locate": true, "which": true, "whereis": true, "file": true,
	"ps": true, "top": true, "htop": true, "kill": true, "killall": true, "pkill": true,
	"mkdir": true, "rmdir": true, "rm": true, "cp": true, "mv": true, "ln": true,
	"chmod": true, "chown": true, "chgrp": true, "touch": true, "du": true, "df": true,
	"nohup": true, "tmux": true, "screen": true, "setsid": true, "watch": true,
	"export": true, "eval": true, "env": true, "xargs": true, "tee": true, "tr": true,
	"tar": true, "unzip": true, "zip": true,
	"jq": true, "yq": true, "rsync": true,
	"nvidia-smi": true, "torchrun": true, "accelerate": true, "deepspeed": true,
	"pytest": true, "vitest": true, "jest": true,
}

// commandToken matches one ASCII word that can be part of a command.
var commandToken = regexp.MustCompile(`[A-Za-z0-9_./~:$@*=\-]+`)

// fileNameToken matches a file name such as train_hn.py: a stem and an
// extension. A bare word that ends in a period is not one.
var fileNameToken = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9]{1,8}$`)

// The secrets a command carries, each on its own: a key path, a home
// directory path, a user@host pair and a host:port pair.
var (
	keyPathToken  = regexp.MustCompile(`(?i)[^\s'"()\[\]]*\.ssh[^\s'"()\[\]]*`)
	homePathToken = regexp.MustCompile(`~[^\s'"()\[\]]*/[^\s'"()\[\]]*`)
	userHostToken = regexp.MustCompile(`[^\s'"()\[\]]*@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	hostPortToken = regexp.MustCompile(`[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+:[0-9]{2,5}`)
)

// StripCommandText removes the command runs and the secrets in a sentence a
// person will read. The empty string means the sentence was only a command:
// there is nothing left to say.
func StripCommandText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		cleaned := stripCommandLine(line)
		if cleaned != "" {
			kept = append(kept, cleaned)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// stripCommandLine removes the command runs of one line.
func stripCommandLine(line string) string {
	rest := line
	for {
		start, ok := nextCommandStart(rest)
		if !ok {
			break
		}
		end := commandRunEnd(rest, start)
		rest = rest[:start] + rest[end:]
	}
	return tidySentence(stripSecrets(rest))
}

// nextCommandStart finds the first command word in a line.
func nextCommandStart(line string) (int, bool) {
	for _, loc := range commandToken.FindAllStringIndex(line, -1) {
		word := line[loc[0]:loc[1]]
		if commandWords[strings.ToLower(word)] {
			return loc[0], true
		}
	}
	return 0, false
}

// commandRunEnd returns the end of the run that starts at the given word.
// The run ends at the first token that is plainly prose. A quoted argument
// belongs to the run even when it holds spaces.
func commandRunEnd(line string, start int) int {
	idx := start
	lastWasFlag := false
	for idx < len(line) {
		// A quoted argument is part of the run when it follows it directly.
		if quote := line[idx]; quote == '\'' || quote == '"' {
			end := strings.IndexByte(line[idx+1:], quote)
			if end < 0 {
				return len(line)
			}
			idx = idx + 1 + end + 1
			lastWasFlag = false
			continue
		}
		loc := commandToken.FindStringIndex(line[idx:])
		if loc == nil {
			break
		}
		tokenStart := idx + loc[0]
		tokenEnd := idx + loc[1]
		word := line[tokenStart:tokenEnd]
		if tokenStart > start && !commandArgument(word, lastWasFlag) {
			break
		}
		lastWasFlag = strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "--")
		idx = tokenEnd
		// The next argument may be quoted. Prose between the run and the
		// quote ends the run: that quote belongs to the sentence.
		gap := idx
		for gap < len(line) && (line[gap] == ' ' || line[gap] == '\t') {
			gap++
		}
		if gap < len(line) && (line[gap] == '\'' || line[gap] == '"') && !hasCJK(line[idx:gap]) {
			idx = gap
		}
	}
	return idx
}

// hasCJK reports whether a text holds Chinese characters. Prose does; a
// command does not.
func hasCJK(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// commandArgument reports whether a token belongs to the command run.
func commandArgument(word string, lastWasFlag bool) bool {
	if lastWasFlag {
		return true
	}
	if strings.HasPrefix(word, "-") {
		return true
	}
	if strings.ContainsAny(word, "/=@~$*") {
		return true
	}
	return fileNameToken.MatchString(word)
}

// stripSecrets removes a key path, a home path and a host that survived the
// command removal.
func stripSecrets(line string) string {
	line = keyPathToken.ReplaceAllString(line, "")
	line = homePathToken.ReplaceAllString(line, "")
	line = userHostToken.ReplaceAllString(line, "")
	return hostPortToken.ReplaceAllString(line, "")
}

// tidySentence removes the punctuation a removed command left behind.
func tidySentence(text string) string {
	text = strings.TrimSpace(text)
	for {
		trimmed := strings.TrimRight(text, " \u3000:：,，;；、-—")
		if trimmed == text {
			break
		}
		text = trimmed
	}
	text = strings.TrimSpace(text)
	for strings.Contains(text, "  ") {
		text = strings.ReplaceAll(text, "  ", " ")
	}
	// A line that was nothing but a command leaves nothing behind.
	if text == "" || text == ":" || text == "：" {
		return ""
	}
	return text
}

// HasCommandText reports whether a sentence still carries a command or a
// secret. A host that shows this in a delivery has to fix the sentence, not
// the quote around it.
func HasCommandText(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if _, ok := nextCommandStart(text); ok {
		return true
	}
	return keyPathToken.MatchString(text) ||
		homePathToken.MatchString(text) ||
		userHostToken.MatchString(text) ||
		hostPortToken.MatchString(text)
}
