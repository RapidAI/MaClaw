package gitforge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// PRUpdateOptions controls which fields of an existing pull/merge request are updated.
type PRUpdateOptions struct {
	Title   string
	Body    string
	HasBody bool
	State   string // open or closed
	Base    string // target branch
}

// PRReviewOptions submits a pull/merge request review, approval, or inline code comment.
type PRReviewOptions struct {
	Event    string // COMMENT (default), APPROVE, REQUEST_CHANGES
	Body     string
	FilePath string
	Line     int
}

// UpdatePR edits an existing pull request (GitHub) or merge request (GitLab):
// title, description/body, state (open/closed), and target base branch.
func (c *Client) UpdatePR(ctx context.Context, repo Repo, number string, opts PRUpdateOptions) (string, error) {
	number, err := issueNumber(number)
	if err != nil {
		return "", err
	}
	payload := map[string]any{}
	if title := strings.TrimSpace(opts.Title); title != "" {
		payload["title"] = title
	}
	if opts.HasBody {
		if repo.Service == GitLab {
			payload["description"] = opts.Body
		} else {
			payload["body"] = opts.Body
		}
	}
	if st := strings.ToLower(strings.TrimSpace(opts.State)); st != "" {
		switch st {
		case "open", "closed":
			if repo.Service == GitLab {
				if st == "closed" {
					payload["state_event"] = "close"
				} else {
					payload["state_event"] = "reopen"
				}
			} else {
				payload["state"] = st
			}
		default:
			return "", fmt.Errorf("state must be open or closed")
		}
	}
	if base := strings.TrimSpace(opts.Base); base != "" {
		if repo.Service == GitLab {
			payload["target_branch"] = base
		} else {
			payload["base"] = base
		}
	}
	if len(payload) == 0 {
		return "", fmt.Errorf("update_pr requires at least one of title, body, state, or base")
	}
	method := http.MethodPatch
	path := "/repos/" + repo.Path + "/pulls/" + number
	if repo.Service == GitLab {
		method = http.MethodPut
		path = "/projects/" + url.PathEscape(repo.Path) + "/merge_requests/" + number
	}
	raw, err := c.call(ctx, repo, method, path, payload)
	if err != nil {
		return "", err
	}
	var row map[string]any
	_ = json.Unmarshal(raw, &row)
	link := jsonString(row, "html_url")
	if link == "" {
		link = jsonString(row, "web_url")
	}
	title := jsonString(row, "title")
	state := jsonString(row, "state")
	return strings.TrimSpace(fmt.Sprintf("updated PR #%s (%s) %s\n%s", number, state, title, link)), nil
}

// ReviewPR submits a review or annotation on a pull request (GitHub) or merge
// request (GitLab). Event may be COMMENT (default), APPROVE, or REQUEST_CHANGES.
func (c *Client) ReviewPR(ctx context.Context, repo Repo, number string, opts PRReviewOptions) (string, error) {
	number, err := issueNumber(number)
	if err != nil {
		return "", err
	}
	event := strings.ToUpper(strings.TrimSpace(opts.Event))
	if event == "" {
		event = "COMMENT"
	}
	switch event {
	case "COMMENT", "APPROVE", "REQUEST_CHANGES":
	default:
		return "", fmt.Errorf("review_event must be COMMENT, APPROVE, or REQUEST_CHANGES")
	}
	body := strings.TrimSpace(opts.Body)
	filePath := strings.TrimSpace(opts.FilePath)
	if event == "REQUEST_CHANGES" && body == "" {
		return "", fmt.Errorf("body is required for REQUEST_CHANGES")
	}
	if event == "COMMENT" && body == "" {
		return "", fmt.Errorf("body is required for COMMENT review")
	}
	if opts.Line < 0 {
		return "", fmt.Errorf("line must be a positive integer")
	}
	if filePath != "" && opts.Line > 0 && body == "" {
		return "", fmt.Errorf("body is required for an inline code annotation")
	}
	if repo.Service == GitLab {
		basePath := "/projects/" + url.PathEscape(repo.Path) + "/merge_requests/" + number
		if event == "APPROVE" {
			if _, err := c.call(ctx, repo, http.MethodPost, basePath+"/approve", map[string]any{}); err != nil {
				return "", err
			}
			if body == "" {
				return fmt.Sprintf("approved MR !%s", number), nil
			}
		}
		noteBody := body
		if filePath != "" {
			loc := filePath
			if opts.Line > 0 {
				loc = fmt.Sprintf("%s:%d", filePath, opts.Line)
			}
			noteBody = fmt.Sprintf("[%s]\n%s", loc, body)
		}
		if event == "REQUEST_CHANGES" && !strings.HasPrefix(noteBody, "[Changes Requested]") {
			noteBody = "[Changes Requested] " + noteBody
		}
		raw, err := c.call(ctx, repo, http.MethodPost, basePath+"/notes", map[string]any{"body": noteBody})
		if err != nil {
			if event == "APPROVE" {
				return "", fmt.Errorf("approved MR !%s, but failed to post review note: %w", number, err)
			}
			return "", err
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return fmt.Sprintf("reviewed MR !%s (%s) note_id=%v", number, event, out["id"]), nil
	}

	payload := map[string]any{
		"event": event,
	}
	if filePath != "" && opts.Line > 0 {
		payload["comments"] = []map[string]any{
			{
				"path": filePath,
				"line": opts.Line,
				"side": "RIGHT",
				"body": body,
			},
		}
		if event != "COMMENT" {
			payload["body"] = body
		}
	} else if body != "" {
		if filePath != "" {
			payload["body"] = fmt.Sprintf("[%s]\n%s", filePath, body)
		} else {
			payload["body"] = body
		}
	}
	raw, err := c.call(ctx, repo, http.MethodPost, "/repos/"+repo.Path+"/pulls/"+number+"/reviews", payload)
	if err != nil {
		return "", err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	link := jsonString(out, "html_url")
	return strings.TrimSpace(fmt.Sprintf("reviewed PR #%s (%s)\n%s", number, event, link)), nil
}

// DeleteBranch deletes a remote branch on GitHub or GitLab.
func (c *Client) DeleteBranch(ctx context.Context, repo Repo, branch string) (string, error) {
	branch = strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	if branch == "" || branch == "HEAD" || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") || strings.Contains(branch, "//") || strings.ContainsAny(branch, "\r\n\x00 \t") {
		return "", fmt.Errorf("branch name is invalid")
	}
	if repo.Service == GitLab {
		path := "/projects/" + url.PathEscape(repo.Path) + "/repository/branches/" + url.PathEscape(branch)
		if _, err := c.call(ctx, repo, http.MethodDelete, path, nil); err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted branch %s on %s", branch, repo.Path), nil
	}
	// GitHub ref path preserves slashes between branch segments while escaping each segment.
	segments := strings.Split(branch, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	path := "/repos/" + repo.Path + "/git/refs/heads/" + strings.Join(segments, "/")
	if _, err := c.call(ctx, repo, http.MethodDelete, path, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("deleted branch %s on %s", branch, repo.Path), nil
}

// DeleteRepo permanently deletes a repository on GitHub or GitLab.
func (c *Client) DeleteRepo(ctx context.Context, repo Repo) (string, error) {
	path := "/repos/" + repo.Path
	if repo.Service == GitLab {
		path = "/projects/" + url.PathEscape(repo.Path)
	}
	if _, err := c.call(ctx, repo, http.MethodDelete, path, nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("deleted repository %s", repo.Path), nil
}
