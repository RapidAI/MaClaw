package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

func init() {
	agentservice.DesktopRepo = desktopRepoCall
}

// desktopRepoHTTP is the forge API client. Tests replace its transport.
var desktopRepoHTTP = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return fmt.Errorf("redirect refused")
	},
}

func desktopRepoCall(ctx context.Context, call agentservice.RepoCall) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	action := strings.ToLower(strings.TrimSpace(stringArg(call.Args, "action")))
	scope := agentruntime.Scope{
		TenantID:   strings.TrimSpace(call.TenantID),
		UserID:     desktop.BotDesktopUser(call.UserID, call.BotID),
		RunID:      strings.TrimSpace(call.RunID),
		SessionID:  strings.TrimSpace(call.SessionID),
		InstanceID: strings.TrimSpace(call.InstanceID),
	}
	desktopEnsureRepoAuth(scope.TenantID, desktopRepoBot(scope))
	ctx = withDesktopTurnText(ctx, call.UserText)
	resolveDesktopDangerAnswer(ctx, scope, call.UserText)
	if strings.TrimSpace(call.Phase) == "plan" && !repoPlanAction(action) {
		return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
	}
	switch action {
	case "connect":
		return desktopRepoConnect(ctx, scope, call.Args)
	case "repos":
		return desktopRepoRepos(ctx, scope, call.Args)
	case "grant":
		return desktopRepoGrant(scope, call.Args)
	case "create_repo":
		desktopRepoAwaitPendingAuth(ctx, desktopRepoBot(scope), repoService(stringArg(call.Args, "host")), 7*time.Second)
		dangerArgs := map[string]any{"command": repoDangerCommand("create_repo", call.Args)}
		if err := refuseDesktopDanger(ctx, scope, "create_repo", dangerArgs); err != nil {
			return "", err
		}
		out, err := desktopRepoCreate(ctx, scope, call.Args)
		if err != nil {
			refundDesktopDangerApproval(ctx, scope, "create_repo", dangerArgs)
		}
		return out, err
	case "whoami", "issues", "issue", "search_issues", "create_issue", "update_issue", "comment", "edit_comment", "react", "runs", "run_log", "request", "update_pr", "review_pr", "delete_branch", "delete_repo", "dispatch", "release", "merge":
		desktopRepoAwaitPendingAuth(ctx, desktopRepoBot(scope), repoService(stringArg(call.Args, "host")), 7*time.Second)
		var dangerArgs map[string]any
		dangerGated := action == "dispatch" || action == "release" || action == "merge" || action == "delete_repo"
		if dangerGated {
			if action == "release" {
				if call.Args == nil {
					call.Args = map[string]interface{}{}
				}
				if err := desktopRepoPinRelease(ctx, scope, call.Args); err != nil {
					return "", err
				}
			}
			dangerArgs = map[string]any{"command": repoDangerCommand(action, call.Args)}
			if err := refuseDesktopDanger(ctx, scope, action, dangerArgs); err != nil {
				return "", err
			}
		}
		out, err := desktopRepoAPI(ctx, scope, action, call.Args)
		if err != nil && dangerGated {
			refundDesktopDangerApproval(ctx, scope, action, dangerArgs)
		}
		if err == nil && (action == "release" || action == "dispatch") {
			desktopRecordForgePublishFact(scope.RunID, action, repoDangerCommand(action, call.Args))
		}
		return out, err
	case "pr":
		desktopRepoAwaitPendingAuth(ctx, desktopRepoBot(scope), repoService(stringArg(call.Args, "host")), 7*time.Second)
		dangerArgs := map[string]any{"command": repoDangerCommand("pr", call.Args)}
		if err := refuseDesktopDanger(ctx, scope, "pr", dangerArgs); err != nil {
			return "", err
		}
		out, err := desktopRepoPR(ctx, scope, call.Args)
		if err != nil {
			refundDesktopDangerApproval(ctx, scope, "pr", dangerArgs)
		}
		return out, err
	case "clone", "pull", "status", "commit", "push", "branch", "diff", "log", "sync":
		desktopRepoAwaitPendingAuth(ctx, desktopRepoBot(scope), repoService(stringArg(call.Args, "host")), 7*time.Second)
		if action == "push" {
			dest, destErr := desktopRepoDest(scope, stringArg(call.Args, "path"), "")
			if destErr != nil {
				return "", destErr
			}
			branch, branchErr := desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dest)+" rev-parse --abbrev-ref HEAD")
			if branchErr != nil {
				return "", branchErr
			}
			if _, commandErr := repoPushCommand(branch); commandErr != nil {
				return "", commandErr
			}
			// Normal non-force push via the structured repo tool is already
			// strictly scoped to repositories admitted by desktopRepoAdmit,
			// so it executes directly without forcing a redundant confirmation.
			// The model can pass another ref; the push uses the branch just read.
			args := cloneArgs(call.Args)
			args["ref"] = branch
			call.Args = args
		}
		out, err := desktopRepoGit(ctx, scope, action, call.Args)
		if err == nil && action == "push" {
			desktopRecordForgePublishFact(scope.RunID, "push", stringArg(call.Args, "ref"))
		}
		return out, err
	default:
		return "", fmt.Errorf("unknown repo action %s", action)
	}
}

func repoPlanAction(action string) bool {
	switch action {
	case "whoami", "issues", "issue", "search_issues", "status", "runs", "run_log", "request", "diff", "log", "connect", "repos", "grant":
		return true
	default:
		return false
	}
}

func repoPushCommand(branch string) (string, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" || branch == "HEAD" {
		return "", fmt.Errorf("checkout is not on a branch")
	}
	if len(branch) > 200 || strings.Contains(branch, "..") || strings.ContainsAny(branch, "\r\n\x00 '\"\\$`;|&<>") || strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("branch name is invalid")
	}
	return "git push origin " + branch, nil
}

const desktopForgePublishMaxRuns = 256

var (
	desktopForgePublishMu   sync.Mutex
	desktopForgePublishByID = map[string][]string{}
)

// desktopRecordForgePublishFact records a real host-observed forge publish
// (release, workflow dispatch, or git push) for runID so commitment
// verification sees direct publish_confirmed evidence without keyword matching.
func desktopRecordForgePublishFact(runID, action, target string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	var label string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "push":
		label = "已推送代码"
	case "release":
		label = "已发布 Release"
	case "dispatch":
		label = "已触发工作流"
	default:
		label = "已完成仓库操作 " + strings.TrimSpace(action)
	}
	if t := strings.TrimSpace(target); t != "" {
		label += " " + t
	}
	desktopForgePublishMu.Lock()
	defer desktopForgePublishMu.Unlock()
	if _, exists := desktopForgePublishByID[runID]; !exists && len(desktopForgePublishByID) >= desktopForgePublishMaxRuns {
		for k := range desktopForgePublishByID {
			delete(desktopForgePublishByID, k)
			break
		}
	}
	for _, existing := range desktopForgePublishByID[runID] {
		if existing == label {
			return
		}
	}
	desktopForgePublishByID[runID] = append(desktopForgePublishByID[runID], label)
}

func desktopForgePublishFacts(runID string) []string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	desktopForgePublishMu.Lock()
	defer desktopForgePublishMu.Unlock()
	src := desktopForgePublishByID[runID]
	if len(src) == 0 {
		return nil
	}
	out := make([]string, len(src))
	copy(out, src)
	return out
}

func repoDangerCommand(action string, args map[string]interface{}) string {
	repo := strings.TrimSpace(stringArg(args, "repo"))
	switch action {
	case "create_repo":
		target := strings.TrimSpace(stringArg(args, "repo"))
		if target == "" {
			target = strings.TrimSpace(stringArg(args, "name"))
		}
		if target == "" {
			target = "new repository"
		}
		vis := "public"
		if boolArg(args, "private") {
			vis = "private"
		}
		return target + " (" + vis + ")"
	case "dispatch":
		ref := strings.TrimSpace(stringArg(args, "ref"))
		if ref == "" {
			ref = "the default branch"
		}
		return repo + " @ " + ref
	case "release":
		tag := strings.TrimSpace(stringArg(args, "tag"))
		if tag == "" {
			tag = "a tag"
		}
		target := strings.TrimSpace(stringArg(args, "ref"))
		if target == "" {
			return repo + " " + tag + " @ default branch"
		}
		if branch := strings.TrimSpace(stringArg(args, "release_branch")); repoBranchLabel(branch) {
			return repo + " " + tag + " @ " + branch + " " + target
		}
		return repo + " " + tag + " @ " + target
	case "pr":
		head := strings.TrimSpace(stringArg(args, "ref"))
		if head == "" {
			head = "this branch"
		}
		return repo + " " + head
	case "merge":
		number := strings.TrimSpace(stringArg(args, "number"))
		if number == "" {
			number = "the open request"
		}
		return repo + " #" + number
	case "delete_repo":
		return "DELETE repository " + repo
	default:
		return repo
	}
}

func desktopRepoSecrets(scope agentruntime.Scope) (github, gitlab, gitlabHost string) {
	all := desktopSecretsForScope(scope)
	if all == nil {
		return "", "", ""
	}
	return all["GITHUB_TOKEN"], all["GITLAB_TOKEN"], all["GITLAB_HOST"]
}

func desktopRepoMissingToken(service string) error {
	name := gitforge.TokenEnv(service)
	return fmt.Errorf("还没有授权 %s。请先在 MaClaw 桌面端登录并授权给 MBot：[前往 GitHub / GitLab 连接](maclaw://nav/github)，或调用 action=connect 完成授权。回复用户时务必原样保留该链接，不要让他粘贴 token。", name)
}

func desktopRepoToken(service, github, gitlab string) (string, error) {
	if service == gitforge.GitLab {
		if strings.TrimSpace(gitlab) == "" {
			return "", desktopRepoMissingToken(service)
		}
		return gitlab, nil
	}
	if strings.TrimSpace(github) == "" {
		return "", desktopRepoMissingToken(gitforge.GitHub)
	}
	return github, nil
}

func desktopRepoAPI(ctx context.Context, scope agentruntime.Scope, action string, args map[string]interface{}) (string, error) {
	github, gitlab, gitlabHost := desktopRepoSecrets(scope)
	host := strings.ToLower(strings.TrimSpace(stringArg(args, "host")))
	repoArg := strings.TrimSpace(stringArg(args, "repo"))
	var repo gitforge.Repo
	var err error
	if action == "whoami" && repoArg == "" {
		if host == "" {
			host = gitforge.GitHub
			if github == "" && gitlab != "" {
				host = gitforge.GitLab
			}
		}
		repo, err = gitforge.Parse("maclaw/whoami", host, gitlabHost)
	} else {
		repo, err = gitforge.Parse(repoArg, host, gitlabHost)
	}
	if err != nil {
		return "", err
	}
	if repo.Service == gitforge.GitLab {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, false); ok && refreshed != "" {
			gitlab = refreshed
		}
	}
	token, err := desktopRepoToken(repo.Service, github, gitlab)
	if err != nil {
		return "", err
	}
	if action != "whoami" {
		if err := desktopRepoAdmit(scope, repo); err != nil {
			return "", err
		}
		desktopProjectNoteBindRepo(ctx, scope.TenantID, desktopRepoOwnerUser(scope), scope.SessionID, repo.Path)
	}
	runAPICall := func(tok string) (string, error) {
		client := desktopRepoClientFor(scope, tok, repo.Service, repo.API)
		switch action {
		case "whoami":
			return client.WhoAmI(ctx, repo)
		case "issues":
			return client.ListIssues(ctx, repo, gitforge.IssueListOptions{
				State:    stringArg(args, "state"),
				Labels:   stringArg(args, "labels"),
				Assignee: stringArg(args, "assignees"),
				Since:    stringArg(args, "since"),
				Limit:    repoLimit(args),
			})
		case "issue":
			return client.Issue(ctx, repo, stringArg(args, "number"))
		case "search_issues":
			return client.SearchIssues(ctx, repo, stringArg(args, "query"), stringArg(args, "state"), stringArg(args, "labels"), repoLimit(args))
		case "create_issue":
			title := strings.TrimSpace(stringArg(args, "title"))
			if title == "" {
				title = strings.TrimSpace(stringArg(args, "name"))
			}
			return client.CreateIssue(ctx, repo, title, stringArg(args, "body"), repoCSVArg(args, "labels"), repoCSVArg(args, "assignees"))
		case "update_issue":
			_, hasBody := args["body"]
			_, hasLabels := args["labels"]
			_, hasAssignees := args["assignees"]
			return client.UpdateIssue(ctx, repo, stringArg(args, "number"), gitforge.IssueUpdateOptions{
				Title:        stringArg(args, "title"),
				Body:         stringArg(args, "body"),
				HasBody:      hasBody,
				State:        stringArg(args, "state"),
				Labels:       repoCSVArg(args, "labels"),
				HasLabels:    hasLabels,
				AddLabels:    repoCSVArg(args, "add_labels"),
				RemoveLabels: repoCSVArg(args, "remove_labels"),
				Assignees:    repoCSVArg(args, "assignees"),
				HasAssignees: hasAssignees,
			})
		case "request":
			return client.Request(ctx, repo, stringArg(args, "number"))
		case "update_pr":
			_, hasBody := args["body"]
			title := stringArg(args, "title")
			if strings.TrimSpace(title) == "" {
				title = stringArg(args, "name")
			}
			return client.UpdatePR(ctx, repo, stringArg(args, "number"), gitforge.PRUpdateOptions{
				Title:   title,
				Body:    stringArg(args, "body"),
				HasBody: hasBody,
				State:   stringArg(args, "state"),
				Base:    stringArg(args, "base"),
			})
		case "review_pr":
			event := stringArg(args, "review_event")
			if strings.TrimSpace(event) == "" {
				event = stringArg(args, "event")
			}
			return client.ReviewPR(ctx, repo, stringArg(args, "number"), gitforge.PRReviewOptions{
				Event:    event,
				Body:     stringArg(args, "body"),
				FilePath: stringArg(args, "file_path"),
				Line:     srvScheduleIntArg(args, "line", 0),
			})
		case "delete_branch":
			branch := stringArg(args, "ref")
			if strings.TrimSpace(branch) == "" {
				branch = stringArg(args, "branch")
			}
			return client.DeleteBranch(ctx, repo, branch)
		case "delete_repo":
			return client.DeleteRepo(ctx, repo)
		case "comment":
			return client.Comment(ctx, repo, stringArg(args, "number"), stringArg(args, "body"))
		case "edit_comment":
			return client.EditComment(ctx, repo, stringArg(args, "number"), stringArg(args, "comment_id"), stringArg(args, "body"))
		case "react":
			return client.ReactIssue(ctx, repo, stringArg(args, "number"), stringArg(args, "comment_id"), stringArg(args, "reaction"))
		case "runs":
			return client.Runs(ctx, repo, stringArg(args, "ref"))
		case "merge":
			return client.Merge(ctx, repo, stringArg(args, "number"))
		case "run_log":
			return client.RunLog(ctx, repo, stringArg(args, "number"))
		case "dispatch":
			return client.Dispatch(ctx, repo, stringArg(args, "workflow"), stringArg(args, "ref"))
		case "release":
			return desktopRepoRelease(ctx, scope, client, repo, args)
		default:
			return "", fmt.Errorf("unknown repo action %s", action)
		}
	}
	text, err := runAPICall(token)
	if err != nil && repo.Service == gitforge.GitLab && isRepoUnauthorizedError(err) {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, true); ok && refreshed != "" {
			gitlab = refreshed
			text, err = runAPICall(refreshed)
		}
	}
	secrets := map[string]string{}
	if github != "" {
		secrets["GITHUB_TOKEN"] = github
	}
	if gitlab != "" {
		secrets["GITLAB_TOKEN"] = gitlab
	}
	if err != nil {
		return "", fmt.Errorf("%s", desktopScrubSecrets(err.Error(), secrets))
	}
	return desktopScrubSecrets(text, secrets), nil
}

func desktopRepoCreate(ctx context.Context, scope agentruntime.Scope, args map[string]interface{}) (string, error) {
	github, gitlab, gitlabHost := desktopRepoSecrets(scope)
	host := strings.ToLower(strings.TrimSpace(stringArg(args, "host")))
	rawRepo := strings.TrimSpace(stringArg(args, "repo"))
	rawName := strings.TrimSpace(stringArg(args, "name"))
	owner, name, inferredHost, err := parseCreateRepoTarget(rawRepo, rawName, gitlabHost)
	if err != nil {
		return "", err
	}
	if host == "" {
		host = inferredHost
	}
	if host == "" {
		host = gitforge.GitHub
		if github == "" && gitlab != "" {
			host = gitforge.GitLab
		}
	}
	repo, err := gitforge.Parse("maclaw/create", host, gitlabHost)
	if err != nil {
		return "", err
	}
	if repo.Service == gitforge.GitLab {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, false); ok && refreshed != "" {
			gitlab = refreshed
		}
	}
	token, err := desktopRepoToken(repo.Service, github, gitlab)
	if err != nil {
		return "", err
	}
	description := strings.TrimSpace(stringArg(args, "description"))
	private := boolArg(args, "private")
	autoInit := boolArg(args, "auto_init")
	runCreate := func(tok string) (string, string, string, error) {
		client := desktopRepoClientFor(scope, tok, repo.Service, repo.API)
		return client.CreateRepo(ctx, repo, owner, name, description, private, autoInit)
	}
	fullName, htmlURL, cloneURL, err := runCreate(token)
	if err != nil && repo.Service == gitforge.GitLab && isRepoUnauthorizedError(err) {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, true); ok && refreshed != "" {
			gitlab = refreshed
			fullName, htmlURL, cloneURL, err = runCreate(refreshed)
		}
	}
	secrets := map[string]string{}
	if github != "" {
		secrets["GITHUB_TOKEN"] = github
	}
	if gitlab != "" {
		secrets["GITLAB_TOKEN"] = gitlab
	}
	if err != nil {
		return "", fmt.Errorf("%s", desktopScrubSecrets(err.Error(), secrets))
	}
	if fullName != "" {
		desktopAddRepoGrant(desktopRepoBot(scope), repo.Service, fullName)
	}
	vis := "public"
	if private {
		vis = "private"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "created %s repository %s (%s)", repo.Service, fullName, vis)
	if htmlURL != "" {
		fmt.Fprintf(&b, "\nurl: %s", htmlURL)
	}
	if cloneURL != "" {
		fmt.Fprintf(&b, "\nclone_url: %s", cloneURL)
	}
	return desktopScrubSecrets(b.String(), secrets), nil
}

func parseCreateRepoTarget(rawRepo, rawName, gitlabHost string) (owner, name, host string, err error) {
	rawRepo = strings.TrimSpace(rawRepo)
	rawName = strings.TrimSpace(rawName)
	if rawRepo == "" {
		if rawName == "" {
			return "", "", "", fmt.Errorf("create_repo requires repo (owner/name or name) or name")
		}
		return "", rawName, "", nil
	}
	if strings.HasPrefix(rawRepo, "https://") || strings.HasPrefix(rawRepo, "http://") {
		u, parseErr := url.Parse(rawRepo)
		if parseErr != nil {
			return "", "", "", fmt.Errorf("invalid repo URL: %w", parseErr)
		}
		glHost := strings.TrimSpace(gitlabHost)
		if strings.HasPrefix(glHost, "https://") || strings.HasPrefix(glHost, "http://") {
			if parsedGL, err := url.Parse(glHost); err == nil {
				glHost = parsedGL.Hostname()
			}
		}
		if strings.EqualFold(u.Hostname(), "github.com") {
			host = gitforge.GitHub
		} else if (glHost != "" && strings.EqualFold(u.Hostname(), glHost)) || strings.Contains(strings.ToLower(u.Hostname()), "gitlab") {
			host = gitforge.GitLab
		}
		rawRepo = strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/")
	}
	rawRepo = strings.Trim(strings.TrimSuffix(rawRepo, ".git"), "/")
	if idx := strings.LastIndex(rawRepo, "/"); idx >= 0 {
		owner = strings.TrimSpace(rawRepo[:idx])
		name = strings.TrimSpace(rawRepo[idx+1:])
	} else {
		name = rawRepo
	}
	if name == "" {
		name = rawName
	}
	if name == "" {
		return "", "", "", fmt.Errorf("create_repo requires a non-empty repository name")
	}
	return owner, name, host, nil
}

func boolArg(args map[string]interface{}, key string) bool {
	if args == nil {
		return false
	}
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
	}
	return false
}

func repoLimit(args map[string]interface{}) int {
	n := srvScheduleIntArg(args, "limit", 20)
	if n < 1 || n > 50 {
		return 20
	}
	return n
}

func repoCSVArg(args map[string]interface{}, key string) []string {
	if args == nil {
		return nil
	}
	if list, ok := args[key].([]any); ok {
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	}
	raw := stringArg(args, key)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func desktopRepoGit(ctx context.Context, scope agentruntime.Scope, action string, args map[string]interface{}) (string, error) {
	github, gitlab, gitlabHost := desktopRepoSecrets(scope)
	host := strings.ToLower(strings.TrimSpace(stringArg(args, "host")))
	var repo gitforge.Repo
	var err error
	switch action {
	case "clone":
		repo, err = gitforge.Parse(stringArg(args, "repo"), host, gitlabHost)
		if err != nil {
			return "", err
		}
	case "pull", "push", "pushhead", "sync":
		dest, destErr := desktopRepoDest(scope, stringArg(args, "path"), "")
		if destErr != nil {
			return "", destErr
		}
		repo, err = desktopRepoOrigin(ctx, scope, dest, host, gitlabHost)
		if err != nil {
			return "", err
		}
		args = cloneArgs(args)
		args["path"] = dest
		if action == "sync" {
			base := stringArg(args, "base")
			if base == "" {
				base = stringArg(args, "ref")
			}
			if base == "" {
				line, lineErr := desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dest)+" symbolic-ref --short refs/remotes/origin/HEAD")
				if lineErr != nil || strings.TrimSpace(line) == "" {
					return "", fmt.Errorf("base branch is required")
				}
				base = strings.TrimPrefix(strings.TrimSpace(line), "origin/")
			}
			args["ref"] = base
		}
	}
	if err != nil {
		return "", err
	}
	tokenEnv := ""
	if action == "clone" || action == "pull" || action == "push" || action == "pushhead" || action == "sync" {
		if repo.Service == gitforge.GitLab {
			if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, false); ok && refreshed != "" {
				gitlab = refreshed
			}
		}
		if _, tokenErr := desktopRepoToken(repo.Service, github, gitlab); tokenErr != nil {
			return "", tokenErr
		}
		tokenEnv = gitforge.TokenEnv(repo.Service)
	}
	if repo.Path != "" {
		if err := desktopRepoAdmit(scope, repo); err != nil {
			return "", err
		}
		desktopProjectNoteBindRepo(ctx, scope.TenantID, desktopRepoOwnerUser(scope), scope.SessionID, repo.Path)
	}
	name := "repo"
	if repo.Name != "" {
		name = repo.Name
	}
	dest, err := desktopRepoDest(scope, stringArg(args, "path"), name)
	if err != nil {
		return "", err
	}
	script, err := gitforge.Script(action, repo, dest, stringArg(args, "ref"), stringArg(args, "message"), tokenEnv)
	if err != nil {
		return "", err
	}
	var names []string
	if tokenEnv != "" {
		names = []string{tokenEnv}
	}
	var text string
	if tokenEnv != "" && repo.Clone != "" {
		text, err = desktopRunContainerRepoScript(ctx, scope, repo.Clone, script, names)
		if err != nil && repo.Service == gitforge.GitLab && isRepoUnauthorizedError(fmt.Errorf("%s %s", text, err.Error())) {
			if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, true); ok && refreshed != "" {
				gitlab = refreshed
				text, err = desktopRunContainerRepoScript(ctx, scope, repo.Clone, script, names)
			}
		}
	} else {
		text, err = desktopContainerBashSecrets(ctx, scope, script, names)
	}
	secrets := map[string]string{}
	if github != "" {
		secrets["GITHUB_TOKEN"] = github
	}
	if gitlab != "" {
		secrets["GITLAB_TOKEN"] = gitlab
	}
	text = desktopScrubSecrets(text, secrets)
	if err != nil {
		if strings.TrimSpace(text) == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s", desktopScrubSecrets(text, secrets))
	}
	if action == "clone" || action == "pull" || action == "commit" || action == "push" || action == "branch" || action == "sync" {
		text = strings.TrimSpace(text) + "\ncheckout " + dest
	}
	return text, nil
}

func desktopRepoOrigin(ctx context.Context, scope agentruntime.Scope, dest, host, gitlabHost string) (gitforge.Repo, error) {
	text, err := desktopContainerBashSecrets(ctx, scope, "git -C "+bashSingleQuote(dest)+" remote get-url origin", nil)
	if err != nil {
		if strings.TrimSpace(text) == "" {
			text = err.Error()
		}
		return gitforge.Repo{}, fmt.Errorf("%s", strings.TrimSpace(text))
	}
	remote := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "(") {
			remote = line
		}
	}
	if remote == "" {
		return gitforge.Repo{}, fmt.Errorf("no origin in %s", dest)
	}
	return gitforge.Parse(remote, host, gitlabHost)
}

func desktopRepoDest(scope agentruntime.Scope, raw, name string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if strings.TrimSpace(name) == "" {
			return "", fmt.Errorf("path is empty")
		}
		root := desktopRunWorkDir(scope)
		if root == "" {
			_, bot := desktop.SplitDesktopUser(scope.UserID)
			if bot == "" {
				bot = "main"
			}
			root = path.Join("/home/desktop/work", desktopWorkdirSafe.ReplaceAllString(bot, "_"))
		}
		raw = path.Join(root, name)
	}
	return desktop.ContainerPath(raw)
}

func desktopRepoPinRelease(ctx context.Context, scope agentruntime.Scope, args map[string]interface{}) error {
	if strings.TrimSpace(stringArg(args, "ref")) != "" {
		return nil
	}
	dir, err := desktopRepoReleaseDir(scope, args)
	if err != nil || dir == "" {
		return err
	}
	sha, err := desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dir)+" rev-parse HEAD")
	if err != nil || !repoCommitSHA(sha) {
		return fmt.Errorf("release ref is required")
	}
	args["ref"] = sha
	branch, branchErr := desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dir)+" rev-parse --abbrev-ref HEAD")
	if branchErr == nil && repoBranchLabel(branch) {
		args["release_branch"] = branch
	}
	return nil
}

func desktopRepoReleaseDir(scope agentruntime.Scope, args map[string]interface{}) (string, error) {
	if strings.TrimSpace(stringArg(args, "path")) != "" {
		return desktopRepoDest(scope, stringArg(args, "path"), "")
	}
	asset := strings.TrimSpace(stringArg(args, "asset"))
	if asset == "" {
		return "", nil
	}
	file, _, err := desktopRepoAsset(asset)
	if err != nil {
		return "", err
	}
	dir := path.Dir(file)
	if dir == "" || dir == "." || dir == "/" {
		return "", fmt.Errorf("release ref is required")
	}
	return dir, nil
}

func repoCommitSHA(sha string) bool {
	if len(sha) != 40 {
		return false
	}
	for _, r := range sha {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func repoBranchLabel(branch string) bool {
	if branch == "" || branch == "HEAD" || len(branch) > 200 || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") || strings.ContainsAny(branch, "\r\n\x00 '\"\\$`;|&<>") {
		return false
	}
	return true
}

func desktopRepoRelease(ctx context.Context, scope agentruntime.Scope, client *gitforge.Client, repo gitforge.Repo, args map[string]interface{}) (string, error) {
	tag := stringArg(args, "tag")
	asset := strings.TrimSpace(stringArg(args, "asset"))
	var assetURL, assetName, file string
	if asset != "" && repo.Service == gitforge.GitLab {
		var err error
		file, assetName, err = desktopRepoAsset(asset)
		if err != nil {
			return "", err
		}
		assetURL, err = gitforge.PackageURL(repo, tag, assetName)
		if err != nil {
			return "", err
		}
		if err = desktopRepoCurl(ctx, scope, repo, file, assetURL, assetName); err != nil {
			return "", err
		}
	}
	ship, err := client.CreateRelease(ctx, repo, tag, stringArg(args, "name"), stringArg(args, "body"), stringArg(args, "ref"), assetURL, assetName)
	if err != nil {
		return "", err
	}
	text := ship.Summary
	if asset != "" && repo.Service == gitforge.GitHub {
		file, assetName, err = desktopRepoAsset(asset)
		if err != nil {
			return text + "\nasset failed: " + err.Error(), nil
		}
		if strings.TrimSpace(ship.Upload) == "" {
			return text + "\nasset failed: the release has no upload url", nil
		}
		upload := ship.Upload + "?name=" + url.QueryEscape(assetName)
		if err = desktopRepoCurl(ctx, scope, repo, file, upload, assetName); err != nil {
			return text + "\nasset failed: " + err.Error(), nil
		}
		text += "\nattached " + assetName
	}
	if asset != "" && repo.Service == gitforge.GitLab {
		text += "\nattached " + assetName
	}
	return text, nil
}

func desktopRepoPR(ctx context.Context, scope agentruntime.Scope, args map[string]interface{}) (string, error) {
	dest, err := desktopRepoDest(scope, stringArg(args, "path"), "")
	if err != nil {
		return "", err
	}
	args = cloneArgs(args)
	args["path"] = dest
	if ref := stringArg(args, "ref"); ref != "" {
		if _, err = desktopRepoGit(ctx, scope, "switch", args); err != nil {
			return "", err
		}
	}
	head, err := desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dest)+" rev-parse --abbrev-ref HEAD")
	if err != nil {
		return "", err
	}
	if head == "" || head == "HEAD" {
		return "", fmt.Errorf("checkout is not on a branch")
	}
	base := stringArg(args, "base")
	if base == "" {
		base, err = desktopRepoGitLine(ctx, scope, "git -C "+bashSingleQuote(dest)+" symbolic-ref --short refs/remotes/origin/HEAD")
		if err != nil {
			return "", fmt.Errorf("base branch is required")
		}
		base = strings.TrimPrefix(base, "origin/")
	}
	base = gitforge.TrackingBranch(base)
	if head == base {
		return "", fmt.Errorf("checkout is on %s, which is the base branch. action=branch first. nothing was pushed", head)
	}
	repo, err := desktopRepoOrigin(ctx, scope, dest, strings.ToLower(stringArg(args, "host")), desktopRepoHost(scope))
	if err != nil {
		return "", err
	}
	if err := desktopRepoAdmit(scope, repo); err != nil {
		return "", err
	}
	pushed, err := desktopRepoGit(ctx, scope, "pushhead", args)
	if err != nil {
		return "", err
	}
	github, gitlab, _ := desktopRepoSecrets(scope)
	if repo.Service == gitforge.GitLab {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, false); ok && refreshed != "" {
			gitlab = refreshed
		}
	}
	token, err := desktopRepoToken(repo.Service, github, gitlab)
	if err != nil {
		return "", err
	}
	title := stringArg(args, "name")
	if title == "" {
		title = stringArg(args, "message")
	}
	opened, err := desktopRepoClientFor(scope, token, repo.Service, repo.API).PullRequest(ctx, repo, head, base, title, stringArg(args, "body"))
	if err != nil && repo.Service == gitforge.GitLab && isRepoUnauthorizedError(err) {
		if refreshed, ok := desktopRefreshGitLabOAuth(ctx, scope, true); ok && refreshed != "" {
			gitlab = refreshed
			opened, err = desktopRepoClientFor(scope, refreshed, repo.Service, repo.API).PullRequest(ctx, repo, head, base, title, stringArg(args, "body"))
		}
	}
	if err != nil {
		return "", err
	}
	secrets := map[string]string{}
	if github != "" {
		secrets["GITHUB_TOKEN"] = github
	}
	if gitlab != "" {
		secrets["GITLAB_TOKEN"] = gitlab
	}
	return desktopScrubSecrets(strings.TrimSpace(pushed)+"\n"+opened, secrets), nil
}

func desktopRepoHost(scope agentruntime.Scope) string {
	_, _, host := desktopRepoSecrets(scope)
	return host
}

func desktopRepoGitLine(ctx context.Context, scope agentruntime.Scope, command string) (string, error) {
	text, err := desktopContainerBashSecrets(ctx, scope, command, nil)
	if err != nil {
		if strings.TrimSpace(text) == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s", strings.TrimSpace(text))
	}
	line := ""
	for _, part := range strings.Split(text, "\n") {
		part = strings.TrimSpace(part)
		if part != "" && !strings.HasPrefix(part, "(") {
			line = part
		}
	}
	return line, nil
}

func desktopRepoAsset(raw string) (string, string, error) {
	file, err := desktop.ContainerPath(raw)
	if err != nil {
		return "", "", err
	}
	name := path.Base(file)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return "", "", fmt.Errorf("asset name is invalid")
	}
	return file, name, nil
}

func desktopRepoCurl(ctx context.Context, scope agentruntime.Scope, repo gitforge.Repo, file, uploadURL, name string) error {
	if err := gitforge.AllowedUpload(repo, uploadURL); err != nil {
		return err
	}
	script, err := gitforge.UploadScript(repo.Service, gitforge.TokenEnv(repo.Service), file, uploadURL, name, repo.Service == gitforge.GitLab && desktopGitLabUsesBearer(desktopRepoBot(scope)))
	if err != nil {
		return err
	}
	text, err := desktopRunContainerRepoScript(ctx, scope, uploadURL, script, []string{gitforge.TokenEnv(repo.Service)})
	github, gitlab, _ := desktopRepoSecrets(scope)
	secrets := map[string]string{}
	if github != "" {
		secrets["GITHUB_TOKEN"] = github
	}
	if gitlab != "" {
		secrets["GITLAB_TOKEN"] = gitlab
	}
	if err != nil {
		if strings.TrimSpace(text) == "" {
			text = err.Error()
		}
		return fmt.Errorf("%s", desktopScrubSecrets(text, secrets))
	}
	return nil
}

func cloneArgs(args map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for key, value := range args {
		out[key] = value
	}
	return out
}
