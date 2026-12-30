package agentservice

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

// RepoCall is one desktop-bot request to GitHub or GitLab. Args never carry
// a token. MaClawSrv reads GITHUB_TOKEN, GITLAB_TOKEN, and GITLAB_HOST from
// the bot secret store.
type RepoCall struct {
	TenantID   string
	UserID     string
	BotID      string
	RunID      string
	SessionID  string
	InstanceID string
	Phase      string
	UserText   string
	Args       map[string]interface{}
}

// DesktopRepo runs the repo tool. MaClawSrv installs it. A nil hook means
// this process is not the desktop-bot service.
var DesktopRepo func(ctx context.Context, call RepoCall) (string, error)

func (c *coreAgentCallbacks) executeRepo(args map[string]interface{}) string {
	if c == nil || !c.botUsesContainer() {
		return "Error: repo is the desktop bot's GitHub and GitLab tool"
	}
	if DesktopRepo == nil {
		return "Error: repo is not connected on this service"
	}
	tenant, user, bound := c.desktopPersonAccount()
	if !bound {
		return "Error: this bot's desktop is the person's cloud desktop, and that account is not bound"
	}
	phase := ""
	userText := c.userText
	if c.messageMetadata != nil {
		phase = c.messageMetadata["bot_phase"]
		if strings.TrimSpace(userText) == restartNoticeContinue {
			if orig := strings.TrimSpace(c.messageMetadata["bot_task"]); orig != "" {
				userText = orig
			}
		}
	}
	text, err := DesktopRepo(c.parentContext(), RepoCall{
		TenantID:   tenant,
		UserID:     user,
		BotID:      c.botID,
		RunID:      c.runID,
		SessionID:  strings.TrimSpace(c.session.ID),
		InstanceID: strings.TrimSpace(c.instance.ID),
		Phase:      phase,
		UserText:   userText,
		Args:       args,
	})
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if text != "" {
			msg = strings.TrimSpace(text)
		}
		if !strings.HasPrefix(strings.ToLower(msg), "error:") {
			msg = "Error: " + msg
		}
		return msg
	}
	return text
}

func (c *coreAgentCallbacks) withRepoTool(tools []map[string]interface{}) []map[string]interface{} {
	if c == nil || DesktopRepo == nil || !c.botUsesContainer() {
		return tools
	}
	for _, tool := range tools {
		if nameOf(tool) == "repo" {
			return tools
		}
	}
	out := make([]map[string]interface{}, len(tools)+1)
	copy(out, tools)
	out[len(tools)] = repoToolDefinition()
	return out
}

func nameOf(tool map[string]interface{}) string {
	return tooldef.Name(tool)
}

func repoToolDefinition() map[string]interface{} {
	return functionToolDefinition("repo",
		"GitHub and GitLab for this desktop bot. Use it when the person asks you to develop, triage/monitor issues, review/edit PRs, manage branches, fix a bug, or ship. If it is not authorized, action=connect and send the person that link. They approve organizations and scopes on the provider page. Then action=repos, they choose repositories, and action=grant saves that choice. Never ask for or print a token. A finished authorization is kept for this bot across restarts. A self-hosted GitLab uses the saved GITLAB_HOST. Read: whoami, issues (supports state, labels, assignees, since ISO-8601, limit; sorted by updated desc), issue (returns metadata + up to 20 chronological comments with id and timestamp), search_issues (query/state/labels), status, diff, log, runs, run_log, request. Issue & PR management: create_issue (title, body, labels, assignees), update_issue (number + any of state=open|closed, title, body, labels, add_labels, remove_labels, assignees), comment (number, body — works on issues and PRs), edit_comment (comment_id, body; GitLab also needs number), react (number, optional comment_id, reaction=+1|-1|laugh|confused|heart|hooray|rocket|eyes), update_pr (number + any of title, body, state=open|closed, base), review_pr (number, review_event=COMMENT|APPROVE|REQUEST_CHANGES, body, optional file_path + line for inline code annotation). Work: create_repo, delete_repo, clone, pull, branch, delete_branch (ref=branch name), commit, push, sync. create_repo creates a new repository under the authorized account or organization (pass repo=owner/name or name, optional private=true/false, description, auto_init=false) and automatically grants this bot access to the created repository. pr pushes the current branch and opens the pull or merge request, or keeps the one already open for that branch. runs with ref shows that branch's pipelines. request reads that pull or merge request: whether it can merge, and the review comments. sync fetches the base branch and merges it into the current branch without pushing. merge lands the open request. release with asset attaches a built file up to 64MB. create_repo, delete_repo, pr, merge, dispatch, and release ask the person before they run. Reproduce and edit in the checkout with the desktop tool, then run the project's own tests. Do not browse the forge yourself. To keep watching issues, call bot_schedule (use issues with since/labels, inspect comments to avoid duplicate replies, and comment/label/react/close as needed).",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action":        map[string]interface{}{"type": "string", "enum": []string{"connect", "repos", "grant", "whoami", "create_repo", "delete_repo", "issues", "issue", "search_issues", "create_issue", "update_issue", "comment", "edit_comment", "react", "clone", "pull", "status", "diff", "log", "branch", "delete_branch", "commit", "push", "sync", "pr", "request", "update_pr", "review_pr", "merge", "runs", "run_log", "dispatch", "release"}, "description": "what to do"},
				"host":          map[string]interface{}{"type": "string", "enum": []string{"github", "gitlab"}, "description": "github or gitlab. Required when repo is owner/name rather than a URL."},
				"repo":          map[string]interface{}{"type": "string", "description": "owner/name, group/sub/name, or an https URL. No token in the URL. For create_repo, owner/name or just name."},
				"path":          map[string]interface{}{"type": "string", "description": "Checkout directory inside this desktop. Empty on clone uses this run's project folder."},
				"ref":           map[string]interface{}{"type": "string", "description": "Branch or tag. branch creates it. delete_branch deletes that remote branch. pr switches to it before pushing. runs limits pipelines to it. clone and dispatch use it too. release without a ref tags the current checkout commit."},
				"base":          map[string]interface{}{"type": "string", "description": "pr/update_pr: target branch to merge into. sync: branch to fetch and merge into the current one. Empty uses the remote default."},
				"number":        map[string]interface{}{"type": "string", "description": "Issue number for issue, update_issue, comment, edit_comment (GitLab), and react; pull/merge request number for request, update_pr, review_pr, and merge; pipeline id for run_log."},
				"comment_id":    map[string]interface{}{"type": "string", "description": "Numeric comment/note id (shown as [id=...] in action=issue) for edit_comment or reacting to a specific comment."},
				"title":         map[string]interface{}{"type": "string", "description": "Title for create_issue, update_issue, or update_pr."},
				"body":          map[string]interface{}{"type": "string", "description": "Body text for create_issue, update_issue, update_pr, comment, edit_comment, review_pr, or release notes."},
				"review_event":  map[string]interface{}{"type": "string", "enum": []string{"COMMENT", "APPROVE", "REQUEST_CHANGES"}, "description": "review_pr: review verdict (default COMMENT)."},
				"file_path":     map[string]interface{}{"type": "string", "description": "review_pr: optional file path in the PR diff for an inline code annotation."},
				"line":          map[string]interface{}{"type": "integer", "description": "review_pr: optional 1-based line number in file_path for an inline code annotation."},
				"labels":        map[string]interface{}{"type": "string", "description": "Comma-separated label names: filter for issues/search_issues, initial labels for create_issue, or full replacement label list for update_issue."},
				"add_labels":    map[string]interface{}{"type": "string", "description": "update_issue: comma-separated label names to add without removing existing labels."},
				"remove_labels": map[string]interface{}{"type": "string", "description": "update_issue: comma-separated label names to remove."},
				"assignees":     map[string]interface{}{"type": "string", "description": "Comma-separated usernames: assignee filter for issues (single username), or assignees for create_issue / update_issue."},
				"since":         map[string]interface{}{"type": "string", "description": "issues: ISO-8601 timestamp (e.g. 2026-12-26T00:00:00Z) to return only issues updated at or after that time."},
				"query":         map[string]interface{}{"type": "string", "description": "search_issues: search keywords (e.g. crash, login error)."},
				"reaction":      map[string]interface{}{"type": "string", "enum": []string{"+1", "-1", "laugh", "confused", "heart", "hooray", "rocket", "eyes"}, "description": "react: emoji reaction to add to the issue or comment."},
				"limit":         map[string]interface{}{"type": "integer", "description": "issues / search_issues: maximum number of items to return (1-50, default 20)."},
				"message":       map[string]interface{}{"type": "string", "description": "commit message. commit stops when a secret file such as .env or a private key would be included. .env.example is allowed."},
				"workflow":      map[string]interface{}{"type": "string", "description": "GitHub workflow file, such as ci.yml. GitLab dispatch ignores it and starts a pipeline on ref."},
				"tag":           map[string]interface{}{"type": "string", "description": "Release tag, such as v1.2.0."},
				"name":          map[string]interface{}{"type": "string", "description": "Repository name for create_repo (if repo is omitted), release title, or the pull request title. Defaults to the tag, or to message for a pull request."},
				"description":   map[string]interface{}{"type": "string", "description": "create_repo: optional short repository description."},
				"private":       map[string]interface{}{"type": "boolean", "description": "create_repo: true for a private repository, false (default) for public."},
				"auto_init":     map[string]interface{}{"type": "boolean", "description": "create_repo: true to initialize with a README commit, false (default) for an empty repo ready for git push."},
				"asset":         map[string]interface{}{"type": "string", "description": "release: built package file inside the checkout, up to 64MB. It is attached to the release."},
				"state":         map[string]interface{}{"type": "string", "enum": []string{"open", "closed", "all"}, "description": "issues/search_issues filter (default open), or target state (open/closed) for update_issue / update_pr."},
				"scopes":        map[string]interface{}{"type": "string", "description": "connect: space-separated scopes the person will approve. Empty uses the full development set. GitHub: read:user, repo, public_repo, workflow, read:org, delete_repo. GitLab: read_user, api, read_api, read_repository, write_repository."},
				"repos":         map[string]interface{}{"type": "string", "description": "grant: owner/name list separated by commas, or * for every repository this authorization can see."},
			},
			"required": []string{"action"},
		},
	)
}
