package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
)

// desktopForgeScope is the repository scope the person approved for one
// forge service. It travels with the owner's credential, which no bot can
// write, so the range a bot works in is the person's decision and not the
// bot's.
type desktopForgeScope struct {
	// granted reports that the owner granted this service to the team. A
	// service without a team grant has no team scope: the bot's own
	// device-code choice decides on its own.
	granted bool
	// broken reports that the team grant exists but cannot be read. A gate
	// that opens on a broken file is not a gate, so a broken grant closes
	// the range instead of widening it.
	broken bool
	// all reports that the person approved every repository the credential
	// can see.
	all bool
	// repos holds the approved repository paths, lowercased.
	repos map[string]bool
	// names holds the approved repository paths as the person typed them.
	names []string
}

// desktopOwnerForgeScope is the approved scope that applies to this bot's
// service. A grant that is missing is not the same as a grant that cannot be
// read: the first leaves the bot's own choice in place, the second closes
// the range until the person repairs it.
func desktopOwnerForgeScope(scope agentruntime.Scope, service string) desktopForgeScope {
	out := desktopForgeScope{repos: map[string]bool{}}
	tenant, user := desktopOwnerForgeAccount(scope)
	path, err := desktopForgeSecretPath(tenant, user, service)
	if err != nil {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out
		}
		out.granted = true
		out.broken = true
		return out
	}
	file, ok := parseForgeSecretFile(raw)
	if !ok {
		out.granted = true
		out.broken = true
		return out
	}
	out.granted = true
	out.all = botforge.RepoScopeAllowsAll(file.Repos)
	for _, repo := range file.Repos {
		repo = strings.TrimSpace(repo)
		if repo == "" || repo == botforge.RepoScopeAll {
			continue
		}
		out.repos[strings.ToLower(repo)] = true
		out.names = append(out.names, repo)
	}
	sort.Strings(out.names)
	return out
}

// allows reports whether one repository is inside the approved scope. A
// service without a team grant allows everything, because the bot picked
// its repositories with the person in the conversation.
func (s desktopForgeScope) allows(path string) bool {
	if !s.granted {
		return true
	}
	if s.broken {
		return false
	}
	if s.all {
		return true
	}
	return s.repos[strings.ToLower(strings.TrimSpace(path))]
}

// scopeText names the repositories the team may work in.
func (s desktopForgeScope) scopeText() string {
	if !s.granted {
		return ""
	}
	if s.all {
		return "这个登录能看到的全部仓库"
	}
	if len(s.names) == 0 {
		return "（还没有批准任何仓库）"
	}
	return strings.Join(s.names, ", ")
}

// desktopRepoScopeError refuses a repository outside the approved scope. The
// message names the approved range, so the bot reports the person's limit
// instead of silently working somewhere else.
func desktopRepoScopeError(path string, scope desktopForgeScope) error {
	if scope.broken {
		return fmt.Errorf("这个人的团队授权文件读不出来，范围先按关闭处理。让这个人在桌面端「MBot 管理 → 权限」里重新授权一次")
	}
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("这个人的团队授权里还没有批准任何仓库。让这个人在桌面端「MBot 管理 → 权限」里先选定仓库，bot 不能自己扩大范围")
	}
	return fmt.Errorf("仓库 %s 不在这个人的团队授权范围里，只能用：%s", path, scope.scopeText())
}
