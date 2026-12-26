package gitforge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// IssueListOptions filters and bounds an issue listing query.
type IssueListOptions struct {
	State    string
	Labels   string
	Assignee string
	Since    string
	Limit    int
}

// IssueUpdateOptions specifies fields to modify on an existing issue.
type IssueUpdateOptions struct {
	Title        string
	Body         string
	HasBody      bool
	State        string // "open" or "closed"
	Labels       []string
	HasLabels    bool
	AddLabels    []string
	RemoveLabels []string
	Assignees    []string
	HasAssignees bool
}

// ListIssues lists issues with optional state, label, assignee, and since
// filters, sorted by most recently updated first.
func (c *Client) ListIssues(ctx context.Context, repo Repo, opts IssueListOptions) (string, error) {
	state := normalizeState(repo.Service, opts.State)
	limit := opts.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	q := url.Values{}
	q.Set("state", state)
	q.Set("per_page", fmt.Sprint(limit))
	if labels := strings.TrimSpace(opts.Labels); labels != "" {
		q.Set("labels", labels)
	}
	if assignees := stripAtPrefixes(splitCSV(opts.Assignee)); len(assignees) > 0 {
		if repo.Service == GitLab {
			q.Set("assignee_username", assignees[0])
		} else {
			q.Set("assignee", assignees[0])
		}
	}
	var path string
	if repo.Service == GitLab {
		q.Set("order_by", "updated_at")
		q.Set("sort", "desc")
		if since := strings.TrimSpace(opts.Since); since != "" {
			q.Set("updated_after", since)
		}
		path = "/projects/" + url.PathEscape(repo.Path) + "/issues?" + q.Encode()
	} else {
		q.Set("sort", "updated")
		q.Set("direction", "desc")
		if since := strings.TrimSpace(opts.Since); since != "" {
			q.Set("since", since)
		}
		path = "/repos/" + repo.Path + "/issues?" + q.Encode()
	}
	body, err := c.call(ctx, repo, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var rows []map[string]any
	if err := json.Unmarshal(body, &rows); err != nil {
		return "", fmt.Errorf("%s issues: %w", repo.Service, err)
	}
	return formatIssueRows(repo, state, rows), nil
}

// SearchIssues searches issues in a repository by keyword, state, and labels.
func (c *Client) SearchIssues(ctx context.Context, repo Repo, query, state, labels string, limit int) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" && strings.TrimSpace(labels) == "" {
		return "", fmt.Errorf("search_issues requires query or labels")
	}
	if limit < 1 || limit > 50 {
		limit = 20
	}
	if repo.Service == GitLab {
		q := url.Values{}
		if query != "" {
			q.Set("search", query)
		}
		if st := strings.TrimSpace(state); st != "" {
			q.Set("state", normalizeState(GitLab, st))
		}
		if lb := strings.TrimSpace(labels); lb != "" {
			q.Set("labels", lb)
		}
		q.Set("order_by", "updated_at")
		q.Set("sort", "desc")
		q.Set("per_page", fmt.Sprint(limit))
		body, err := c.call(ctx, repo, http.MethodGet, "/projects/"+url.PathEscape(repo.Path)+"/issues?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		var rows []map[string]any
		if err := json.Unmarshal(body, &rows); err != nil {
			return "", fmt.Errorf("gitlab search_issues: %w", err)
		}
		return formatIssueRows(repo, "matching", rows), nil
	}
	parts := []string{"repo:" + repo.Path, "is:issue"}
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "open", "opened":
		parts = append(parts, "is:open")
	case "closed", "close":
		parts = append(parts, "is:closed")
	}
	for _, lb := range splitCSV(labels) {
		if strings.ContainsAny(lb, " \t\"") {
			parts = append(parts, fmt.Sprintf("label:%q", lb))
		} else {
			parts = append(parts, "label:"+lb)
		}
	}
	if query != "" {
		parts = append(parts, query)
	}
	q := url.Values{}
	q.Set("q", strings.Join(parts, " "))
	q.Set("sort", "updated")
	q.Set("order", "desc")
	q.Set("per_page", fmt.Sprint(limit))
	body, err := c.call(ctx, repo, http.MethodGet, "/search/issues?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("github search_issues: %w", err)
	}
	return formatIssueRows(repo, "matching", resp.Items), nil
}

// CreateIssue opens a new issue on GitHub or GitLab.
func (c *Client) CreateIssue(ctx context.Context, repo Repo, title, text string, labels, assignees []string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("create_issue requires title")
	}
	text = strings.TrimSpace(text)
	if len(text) > 16000 {
		return "", fmt.Errorf("issue body is too long")
	}
	var path string
	payload := map[string]any{"title": title}
	if repo.Service == GitLab {
		path = "/projects/" + url.PathEscape(repo.Path) + "/issues"
		if text != "" {
			payload["description"] = text
		}
		if len(labels) > 0 {
			payload["labels"] = strings.Join(labels, ",")
		}
		if len(assignees) > 0 {
			ids, err := c.resolveGitLabUserIDs(ctx, repo, assignees)
			if err != nil {
				return "", err
			}
			payload["assignee_ids"] = ids
		}
	} else {
		path = "/repos/" + repo.Path + "/issues"
		if text != "" {
			payload["body"] = text
		}
		if len(labels) > 0 {
			payload["labels"] = labels
		}
		if len(assignees) > 0 {
			payload["assignees"] = stripAtPrefixes(assignees)
		}
	}
	body, err := c.call(ctx, repo, http.MethodPost, path, payload)
	if err != nil {
		return "", err
	}
	var row map[string]any
	if err := json.Unmarshal(body, &row); err != nil {
		return "", fmt.Errorf("%s create_issue: %w", repo.Service, err)
	}
	num := jsonNumber(row, "number")
	if num == "" {
		num = jsonNumber(row, "iid")
	}
	link := jsonString(row, "html_url")
	if link == "" {
		link = jsonString(row, "web_url")
	}
	return fmt.Sprintf("created %s issue #%s %s\nurl: %s", repo.Service, num, oneLine(title, 180), link), nil
}

// UpdateIssue updates state (open/closed), title, body, labels, or assignees
// on an existing GitHub or GitLab issue.
func (c *Client) UpdateIssue(ctx context.Context, repo Repo, number string, opts IssueUpdateOptions) (string, error) {
	number, err := issueNumber(number)
	if err != nil {
		return "", err
	}
	state := strings.ToLower(strings.TrimSpace(opts.State))
	if state != "" && state != "open" && state != "closed" && state != "reopen" && state != "close" {
		return "", fmt.Errorf("update_issue state must be open or closed")
	}
	if repo.Service == GitLab {
		return c.updateGitLabIssue(ctx, repo, number, state, opts)
	}
	return c.updateGitHubIssue(ctx, repo, number, state, opts)
}

func (c *Client) updateGitHubIssue(ctx context.Context, repo Repo, number, state string, opts IssueUpdateOptions) (string, error) {
	payload := map[string]any{}
	if t := strings.TrimSpace(opts.Title); t != "" {
		payload["title"] = t
	}
	if opts.HasBody {
		payload["body"] = opts.Body
	}
	switch state {
	case "open", "reopen":
		payload["state"] = "open"
	case "closed", "close":
		payload["state"] = "closed"
	}
	if opts.HasLabels {
		labels := opts.Labels
		if labels == nil {
			labels = []string{}
		}
		payload["labels"] = labels
	}
	if opts.HasAssignees {
		payload["assignees"] = stripAtPrefixes(opts.Assignees)
	}
	if len(payload) == 0 && len(opts.AddLabels) == 0 && len(opts.RemoveLabels) == 0 {
		return "", fmt.Errorf("update_issue requires at least one field to update (state, title, body, labels, add_labels, remove_labels, or assignees)")
	}
	basePath := "/repos/" + repo.Path + "/issues/" + number
	var row map[string]any
	if len(payload) > 0 {
		body, err := c.call(ctx, repo, http.MethodPatch, basePath, payload)
		if err != nil {
			return "", err
		}
		_ = json.Unmarshal(body, &row)
	}
	if len(opts.AddLabels) > 0 {
		if _, err := c.call(ctx, repo, http.MethodPost, basePath+"/labels", map[string]any{"labels": opts.AddLabels}); err != nil {
			return "", err
		}
	}
	for _, lb := range opts.RemoveLabels {
		lb = strings.TrimSpace(lb)
		if lb == "" {
			continue
		}
		if _, err := c.call(ctx, repo, http.MethodDelete, basePath+"/labels/"+url.PathEscape(lb), nil); err != nil {
			// Removing a label that is already absent returns 404 on GitHub; treat as idempotent.
			if strings.Contains(err.Error(), "HTTP 404") {
				continue
			}
			return "", err
		}
	}
	if row == nil || len(opts.AddLabels) > 0 || len(opts.RemoveLabels) > 0 {
		if refreshed, err := c.call(ctx, repo, http.MethodGet, basePath, nil); err == nil {
			_ = json.Unmarshal(refreshed, &row)
		}
	}
	return formatUpdatedIssue(repo, number, row), nil
}

func (c *Client) updateGitLabIssue(ctx context.Context, repo Repo, number, state string, opts IssueUpdateOptions) (string, error) {
	payload := map[string]any{}
	if t := strings.TrimSpace(opts.Title); t != "" {
		payload["title"] = t
	}
	if opts.HasBody {
		payload["description"] = opts.Body
	}
	switch state {
	case "open", "reopen":
		payload["state_event"] = "reopen"
	case "closed", "close":
		payload["state_event"] = "close"
	}
	if opts.HasLabels {
		payload["labels"] = strings.Join(opts.Labels, ",")
	}
	if len(opts.AddLabels) > 0 {
		payload["add_labels"] = strings.Join(opts.AddLabels, ",")
	}
	if len(opts.RemoveLabels) > 0 {
		payload["remove_labels"] = strings.Join(opts.RemoveLabels, ",")
	}
	if opts.HasAssignees {
		if len(opts.Assignees) == 0 {
			payload["assignee_ids"] = []int64{}
		} else {
			ids, err := c.resolveGitLabUserIDs(ctx, repo, opts.Assignees)
			if err != nil {
				return "", err
			}
			payload["assignee_ids"] = ids
		}
	}
	if len(payload) == 0 {
		return "", fmt.Errorf("update_issue requires at least one field to update (state, title, body, labels, add_labels, remove_labels, or assignees)")
	}
	body, err := c.call(ctx, repo, http.MethodPut, "/projects/"+url.PathEscape(repo.Path)+"/issues/"+number, payload)
	if err != nil {
		return "", err
	}
	var row map[string]any
	_ = json.Unmarshal(body, &row)
	return formatUpdatedIssue(repo, number, row), nil
}

// EditComment edits an existing comment on a GitHub or GitLab issue.
func (c *Client) EditComment(ctx context.Context, repo Repo, number, commentID, text string) (string, error) {
	commentID, err := issueNumber(commentID)
	if err != nil {
		return "", fmt.Errorf("edit_comment requires a numeric comment_id: %w", err)
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 8000 {
		return "", fmt.Errorf("comment is empty or too long")
	}
	var method, path string
	if repo.Service == GitLab {
		number, err = issueNumber(number)
		if err != nil {
			return "", fmt.Errorf("gitlab edit_comment requires issue number: %w", err)
		}
		method = http.MethodPut
		path = "/projects/" + url.PathEscape(repo.Path) + "/issues/" + number + "/notes/" + commentID
	} else {
		method = http.MethodPatch
		path = "/repos/" + repo.Path + "/issues/comments/" + commentID
	}
	if _, err := c.call(ctx, repo, method, path, map[string]string{"body": text}); err != nil {
		return "", err
	}
	return fmt.Sprintf("updated comment %s on %s", commentID, repo.Web), nil
}

// ReactIssue adds an emoji reaction to an issue or (when commentID is set) to
// a specific issue comment.
func (c *Client) ReactIssue(ctx context.Context, repo Repo, number, commentID, reaction string) (string, error) {
	ghEmoji, glEmoji, ok := normalizeReaction(reaction)
	if !ok {
		return "", fmt.Errorf("reaction must be one of +1, -1, laugh, confused, heart, hooray, rocket, eyes")
	}
	commentID = strings.TrimSpace(commentID)
	if repo.Service == GitLab {
		number, err := issueNumber(number)
		if err != nil {
			return "", err
		}
		path := "/projects/" + url.PathEscape(repo.Path) + "/issues/" + number + "/award_emoji"
		if commentID != "" {
			cid, err := issueNumber(commentID)
			if err != nil {
				return "", fmt.Errorf("invalid comment_id: %w", err)
			}
			path = "/projects/" + url.PathEscape(repo.Path) + "/issues/" + number + "/notes/" + cid + "/award_emoji"
		}
		if _, err := c.call(ctx, repo, http.MethodPost, path, map[string]string{"name": glEmoji}); err != nil {
			// GitLab returns 404/422 "Award emoji has already been taken" if already reacted; treat as idempotent.
			if !strings.Contains(strings.ToLower(err.Error()), "already been taken") {
				return "", err
			}
		}
		return fmt.Sprintf("reacted %s on %s issue #%s", ghEmoji, repo.Web, number), nil
	}
	var path string
	if commentID != "" {
		cid, err := issueNumber(commentID)
		if err != nil {
			return "", fmt.Errorf("invalid comment_id: %w", err)
		}
		path = "/repos/" + repo.Path + "/issues/comments/" + cid + "/reactions"
	} else {
		num, err := issueNumber(number)
		if err != nil {
			return "", err
		}
		path = "/repos/" + repo.Path + "/issues/" + num + "/reactions"
	}
	if _, err := c.call(ctx, repo, http.MethodPost, path, map[string]string{"content": ghEmoji}); err != nil {
		return "", err
	}
	if commentID != "" {
		return fmt.Sprintf("reacted %s on %s comment %s", ghEmoji, repo.Web, commentID), nil
	}
	return fmt.Sprintf("reacted %s on %s issue #%s", ghEmoji, repo.Web, strings.TrimSpace(number)), nil
}

func normalizeReaction(raw string) (gh, gl string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "+1", "thumbsup", "thumbs_up", "👍":
		return "+1", "thumbsup", true
	case "-1", "thumbsdown", "thumbs_down", "👎":
		return "-1", "thumbsdown", true
	case "laugh", "smile", "😄":
		return "laugh", "smile", true
	case "confused", "😕":
		return "confused", "confused", true
	case "heart", "❤️", "❤":
		return "heart", "heart", true
	case "hooray", "tada", "🎉":
		return "hooray", "tada", true
	case "rocket", "🚀":
		return "rocket", "rocket", true
	case "eyes", "👀":
		return "eyes", "eyes", true
	default:
		return "", "", false
	}
}

func (c *Client) resolveGitLabUserIDs(ctx context.Context, repo Repo, usernames []string) ([]int64, error) {
	ids := make([]int64, 0, len(usernames))
	for _, u := range usernames {
		u = strings.TrimSpace(strings.TrimPrefix(u, "@"))
		if u == "" {
			continue
		}
		raw, err := c.call(ctx, repo, http.MethodGet, "/users?username="+url.QueryEscape(u), nil)
		if err != nil {
			return nil, fmt.Errorf("gitlab lookup user %q: %w", u, err)
		}
		var list []map[string]any
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("gitlab lookup user %q: %w", u, err)
		}
		var found int64
		for _, item := range list {
			if strings.EqualFold(jsonString(item, "username"), u) {
				if id, ok := item["id"].(float64); ok && id > 0 {
					found = int64(id)
					break
				}
			}
		}
		if found == 0 {
			return nil, fmt.Errorf("gitlab user %q not found", u)
		}
		ids = append(ids, found)
	}
	return ids, nil
}

func formatIssueRows(repo Repo, label string, rows []map[string]any) string {
	var b strings.Builder
	n := 0
	for _, row := range rows {
		if repo.Service != GitLab {
			if _, pr := row["pull_request"]; pr {
				continue
			}
		}
		n++
		num := jsonNumber(row, "number")
		if num == "" {
			num = jsonNumber(row, "iid")
		}
		st := jsonString(row, "state")
		title := oneLine(jsonString(row, "title"), 180)
		link := jsonString(row, "html_url")
		if link == "" {
			link = jsonString(row, "web_url")
		}
		updated := jsonString(row, "updated_at")
		author := nestedString(row, "user", "login")
		if author == "" {
			author = nestedString(row, "author", "username")
		}
		labels := extractLabelNames(row["labels"])
		assignees := extractAssigneeNames(row["assignees"])
		fmt.Fprintf(&b, "#%s %s\n%s\n", num, title, link)
		var meta []string
		if st != "" {
			meta = append(meta, "state="+st)
		}
		if author != "" {
			meta = append(meta, "author="+author)
		}
		if len(labels) > 0 {
			meta = append(meta, "labels="+strings.Join(labels, ","))
		}
		if len(assignees) > 0 {
			meta = append(meta, "assignees="+strings.Join(assignees, ","))
		}
		if comments := jsonNumber(row, "comments"); comments != "" {
			meta = append(meta, "comments="+comments)
		} else if notes := jsonNumber(row, "user_notes_count"); notes != "" {
			meta = append(meta, "comments="+notes)
		}
		if updated != "" {
			meta = append(meta, "updated="+updated)
		}
		if len(meta) > 0 {
			b.WriteString(strings.Join(meta, " | ") + "\n")
		}
		b.WriteByte('\n')
	}
	if n == 0 {
		return repo.Service + " " + repo.Path + " has no " + label + " issues"
	}
	return fmt.Sprintf("%s %s %d %s issues\n%s", repo.Service, repo.Path, n, label, b.String())
}

func formatUpdatedIssue(repo Repo, number string, row map[string]any) string {
	if row == nil {
		return fmt.Sprintf("updated %s issue #%s", repo.Service, number)
	}
	st := jsonString(row, "state")
	title := oneLine(jsonString(row, "title"), 180)
	link := jsonString(row, "html_url")
	if link == "" {
		link = jsonString(row, "web_url")
	}
	labels := extractLabelNames(row["labels"])
	assignees := extractAssigneeNames(row["assignees"])
	var b strings.Builder
	fmt.Fprintf(&b, "updated %s issue #%s [%s] %s", repo.Service, number, st, title)
	if len(labels) > 0 {
		fmt.Fprintf(&b, "\nlabels: %s", strings.Join(labels, ", "))
	}
	if len(assignees) > 0 {
		fmt.Fprintf(&b, "\nassignees: %s", strings.Join(assignees, ", "))
	}
	if link != "" {
		fmt.Fprintf(&b, "\nurl: %s", link)
	}
	return b.String()
}

func extractLabelNames(raw any) []string {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		switch v := item.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				out = append(out, s)
			}
		case map[string]any:
			if s := jsonString(v, "name"); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func extractAssigneeNames(raw any) []string {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if s := jsonString(m, "login"); s != "" {
			out = append(out, s)
		} else if s := jsonString(m, "username"); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func stripAtPrefixes(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n), "@")); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}
