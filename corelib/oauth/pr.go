package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ForgePRInfo is the normalized representation of a GitHub Pull Request or
// GitLab Merge Request.
type ForgePRInfo struct {
	Number       int    `json:"number"`
	NodeID       string `json:"node_id,omitempty"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	State        string `json:"state"` // "open" | "closed" | "merged"
	Draft        bool   `json:"draft"`
	HeadBranch   string `json:"head_branch,omitempty"`
	BaseBranch   string `json:"base_branch,omitempty"`
	Mergeable    string `json:"mergeable,omitempty"`     // "mergeable" | "conflicting" | "unknown"
	ChecksStatus string `json:"checks_status,omitempty"` // "passing" | "failing" | "pending" | "none"
	ReviewStatus string `json:"review_status,omitempty"` // "approved" | "changes_requested" | "required" | "none"
}

// ForgePRCreateRequest holds parameters for opening a PR/MR.
type ForgePRCreateRequest struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Draft bool   `json:"draft"`
}

// ForgePRMergeRequest holds parameters for merging a PR/MR.
type ForgePRMergeRequest struct {
	Number       int    `json:"number"`
	Method       string `json:"method,omitempty"` // "squash" | "merge" | "rebase"
	DeleteBranch bool   `json:"delete_branch,omitempty"`
	HeadBranch   string `json:"head_branch,omitempty"`
	Title        string `json:"title,omitempty"`
}

// ForgePRMergeResult reports the outcome of a merge attempt.
type ForgePRMergeResult struct {
	Merged  bool   `json:"merged"`
	SHA     string `json:"sha,omitempty"`
	Message string `json:"message,omitempty"`
}

// --- GitHub Pull Requests ---

func githubPRRequest(ctx context.Context, method, endpoint, token string, payload any) (int, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("github pr: encode request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("github pr: create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")

	resp, err := DoNoFollow(req)
	if err != nil {
		return 0, nil, fmt.Errorf("github pr: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("github pr: read response: %w", err)
	}
	return resp.StatusCode, body, nil
}

func githubAPIErrorMessage(status int, body []byte) string {
	var parsed struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		msg := strings.TrimSpace(parsed.Message)
		if len(parsed.Errors) > 0 && strings.TrimSpace(parsed.Errors[0].Message) != "" {
			if msg != "" {
				return msg + ": " + strings.TrimSpace(parsed.Errors[0].Message)
			}
			return strings.TrimSpace(parsed.Errors[0].Message)
		}
		if msg != "" {
			return msg
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

type githubPRPayload struct {
	Number    int    `json:"number"`
	NodeID    string `json:"node_id"`
	Title     string `json:"title"`
	HTMLURL   string `json:"html_url"`
	State     string `json:"state"`
	Draft     bool   `json:"draft"`
	Merged    bool   `json:"merged"`
	MergedAt  string `json:"merged_at"`
	Mergeable *bool  `json:"mergeable"`
	Head      struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (p githubPRPayload) toForgePR() ForgePRInfo {
	state := strings.ToLower(strings.TrimSpace(p.State))
	if p.Merged || strings.TrimSpace(p.MergedAt) != "" {
		state = "merged"
	} else if state == "" {
		state = "open"
	}
	mergeable := "unknown"
	if p.Mergeable != nil {
		if *p.Mergeable {
			mergeable = "mergeable"
		} else {
			mergeable = "conflicting"
		}
	}
	return ForgePRInfo{
		Number:     p.Number,
		NodeID:     p.NodeID,
		Title:      p.Title,
		URL:        p.HTMLURL,
		State:      state,
		Draft:      p.Draft,
		HeadBranch: p.Head.Ref,
		BaseBranch: p.Base.Ref,
		Mergeable:  mergeable,
	}
}

func splitGitHubOwnerRepo(repo string) (string, string, error) {
	parts := strings.Split(strings.Trim(strings.TrimSpace(repo), "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid github repository: %s", repo)
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git"), nil
}

// FindGitHubPRByHead finds the best matching PR for headBranch (preferring an
// open PR over a recently merged/closed one).
func FindGitHubPRByHead(ctx context.Context, apiBase, token, repo, headBranch string) (*ForgePRInfo, error) {
	owner, name, err := splitGitHubOwnerRepo(repo)
	if err != nil {
		return nil, err
	}
	headBranch = strings.TrimSpace(headBranch)
	if headBranch == "" {
		return nil, nil
	}
	if strings.TrimSpace(apiBase) == "" {
		apiBase = GitHubAPIBase
	}
	base := strings.TrimRight(apiBase, "/")
	query := url.Values{
		"state":    {"all"},
		"head":     {owner + ":" + headBranch},
		"per_page": {"10"},
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls?%s", base, url.PathEscape(owner), url.PathEscape(name), query.Encode())
	status, body, err := githubPRRequest(ctx, http.MethodGet, endpoint, token, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("github find pr: %s", githubAPIErrorMessage(status, body))
	}
	var list []githubPRPayload
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("github find pr: parse response: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	chosen := list[0]
	for _, item := range list {
		if strings.EqualFold(item.State, "open") {
			chosen = item
			break
		}
	}
	// Fetch single PR to populate mergeable & merged fields accurately.
	detailURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", base, url.PathEscape(owner), url.PathEscape(name), chosen.Number)
	if dStatus, dBody, dErr := githubPRRequest(ctx, http.MethodGet, detailURL, token, nil); dErr == nil && dStatus == http.StatusOK {
		var detail githubPRPayload
		if json.Unmarshal(dBody, &detail) == nil && detail.Number > 0 {
			chosen = detail
		}
	}
	info := chosen.toForgePR()
	return &info, nil
}

// CreateGitHubPR creates a pull request on GitHub.
func CreateGitHubPR(ctx context.Context, apiBase, token, repo string, req ForgePRCreateRequest) (*ForgePRInfo, error) {
	owner, name, err := splitGitHubOwnerRepo(repo)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(apiBase) == "" {
		apiBase = GitHubAPIBase
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Head)
	}
	payload := map[string]any{
		"title": title,
		"body":  strings.TrimSpace(req.Body),
		"head":  strings.TrimSpace(req.Head),
		"base":  strings.TrimSpace(req.Base),
		"draft": req.Draft,
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls", strings.TrimRight(apiBase, "/"), url.PathEscape(owner), url.PathEscape(name))
	status, body, err := githubPRRequest(ctx, http.MethodPost, endpoint, token, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, fmt.Errorf("github create pr: %s", githubAPIErrorMessage(status, body))
	}
	var created githubPRPayload
	if err := json.Unmarshal(body, &created); err != nil {
		return nil, fmt.Errorf("github create pr: parse response: %w", err)
	}
	info := created.toForgePR()
	return &info, nil
}

// MarkGitHubPRReady converts a draft GitHub pull request to ready for review
// via the GraphQL mutation (REST API has no undraft endpoint).
func MarkGitHubPRReady(ctx context.Context, apiBase, token, repo string, number int) (*ForgePRInfo, error) {
	owner, name, err := splitGitHubOwnerRepo(repo)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, fmt.Errorf("invalid pull request number")
	}
	if strings.TrimSpace(apiBase) == "" {
		apiBase = GitHubAPIBase
	}
	base := strings.TrimRight(apiBase, "/")
	detailURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", base, url.PathEscape(owner), url.PathEscape(name), number)
	status, body, err := githubPRRequest(ctx, http.MethodGet, detailURL, token, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("github ready pr: %s", githubAPIErrorMessage(status, body))
	}
	var detail githubPRPayload
	if err := json.Unmarshal(body, &detail); err != nil {
		return nil, fmt.Errorf("github ready pr: parse response: %w", err)
	}
	if !detail.Draft {
		info := detail.toForgePR()
		return &info, nil
	}
	if strings.TrimSpace(detail.NodeID) == "" {
		return nil, fmt.Errorf("github ready pr: missing pull request node_id")
	}
	gqlURL := base + "/graphql"
	gqlPayload := map[string]any{
		"query": `mutation($id: ID!) { markPullRequestReadyForReview(input: { pullRequestId: $id }) { pullRequest { number isDraft } } }`,
		"variables": map[string]any{
			"id": detail.NodeID,
		},
	}
	gStatus, gBody, gErr := githubPRRequest(ctx, http.MethodPost, gqlURL, token, gqlPayload)
	if gErr != nil {
		return nil, gErr
	}
	if gStatus != http.StatusOK {
		return nil, fmt.Errorf("github ready pr: %s", githubAPIErrorMessage(gStatus, gBody))
	}
	var gqlResp struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(gBody, &gqlResp) == nil && len(gqlResp.Errors) > 0 {
		return nil, fmt.Errorf("github ready pr: %s", strings.TrimSpace(gqlResp.Errors[0].Message))
	}
	detail.Draft = false
	info := detail.toForgePR()
	return &info, nil
}

// MergeGitHubPR merges a GitHub pull request and optionally deletes its head
// branch.
func MergeGitHubPR(ctx context.Context, apiBase, token, repo string, req ForgePRMergeRequest) (*ForgePRMergeResult, error) {
	owner, name, err := splitGitHubOwnerRepo(repo)
	if err != nil {
		return nil, err
	}
	if req.Number <= 0 {
		return nil, fmt.Errorf("invalid pull request number")
	}
	if strings.TrimSpace(apiBase) == "" {
		apiBase = GitHubAPIBase
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	switch method {
	case "merge", "squash", "rebase":
	default:
		method = "squash"
	}
	payload := map[string]any{
		"merge_method": method,
	}
	if strings.TrimSpace(req.Title) != "" {
		payload["commit_title"] = strings.TrimSpace(req.Title)
	}
	base := strings.TrimRight(apiBase, "/")
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/merge", base, url.PathEscape(owner), url.PathEscape(name), req.Number)
	status, body, err := githubPRRequest(ctx, http.MethodPut, endpoint, token, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("github merge pr: %s", githubAPIErrorMessage(status, body))
	}
	var parsed struct {
		SHA     string `json:"sha"`
		Merged  bool   `json:"merged"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("github merge pr: parse response: %w", err)
	}
	if req.DeleteBranch && parsed.Merged && strings.TrimSpace(req.HeadBranch) != "" {
		refURL := fmt.Sprintf("%s/repos/%s/%s/git/refs/heads/%s", base, url.PathEscape(owner), url.PathEscape(name), encodeGitRefPath(req.HeadBranch))
		_, _, _ = githubPRRequest(ctx, http.MethodDelete, refURL, token, nil)
	}
	return &ForgePRMergeResult{
		Merged:  parsed.Merged,
		SHA:     parsed.SHA,
		Message: parsed.Message,
	}, nil
}

func encodeGitRefPath(ref string) string {
	parts := strings.Split(strings.Trim(strings.TrimSpace(ref), "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// --- GitLab Merge Requests ---

func gitlabPRRequest(ctx context.Context, method, origin, token, path string, payload any) (int, []byte, error) {
	base := strings.TrimSuffix(strings.TrimSpace(origin), "/")
	if base == "" {
		base = GitLabDefaultOrigin
	}
	endpoint := base + "/api/v4/" + strings.TrimLeft(path, "/")
	var bodyReader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("gitlab mr: encode request: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("gitlab mr: create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", strings.TrimSpace(token))
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")

	resp, err := DoNoFollow(req)
	if err != nil {
		return 0, nil, fmt.Errorf("gitlab mr: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("gitlab mr: read response: %w", err)
	}
	return resp.StatusCode, body, nil
}

type gitlabMRPayload struct {
	IID                 int    `json:"iid"`
	Title               string `json:"title"`
	WebURL              string `json:"web_url"`
	State               string `json:"state"`
	Draft               bool   `json:"draft"`
	WorkInProgress      bool   `json:"work_in_progress"`
	SourceBranch        string `json:"source_branch"`
	TargetBranch        string `json:"target_branch"`
	HasConflicts        bool   `json:"has_conflicts"`
	DetailedMergeStatus string `json:"detailed_merge_status"`
}

func (m gitlabMRPayload) toForgePR() ForgePRInfo {
	state := strings.ToLower(strings.TrimSpace(m.State))
	switch state {
	case "opened":
		state = "open"
	case "merged":
		state = "merged"
	case "closed":
		state = "closed"
	default:
		if state == "" {
			state = "open"
		}
	}
	title := strings.TrimSpace(m.Title)
	draft := m.Draft || m.WorkInProgress ||
		strings.HasPrefix(title, "Draft:") ||
		strings.HasPrefix(title, "WIP:")
	mergeable := "unknown"
	if m.HasConflicts {
		mergeable = "conflicting"
	} else if m.DetailedMergeStatus == "mergeable" {
		mergeable = "mergeable"
	}
	return ForgePRInfo{
		Number:     m.IID,
		Title:      title,
		URL:        m.WebURL,
		State:      state,
		Draft:      draft,
		HeadBranch: m.SourceBranch,
		BaseBranch: m.TargetBranch,
		Mergeable:  mergeable,
	}
}

func gitlabAPIErrorMessage(status int, body []byte) string {
	var parsed struct {
		Message any `json:"message"`
		Error   any `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if s := formatGitLabErrorValue(parsed.Message); s != "" {
			return s
		}
		if s := formatGitLabErrorValue(parsed.Error); s != "" {
			return s
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

func formatGitLabErrorValue(v any) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		return strings.Join(parts, "; ")
	default:
		return ""
	}
}

func gitlabEncodedProject(repo string) string {
	cleaned := strings.Trim(strings.TrimSpace(repo), "/")
	cleaned = strings.TrimSuffix(cleaned, ".git")
	cleaned = strings.Trim(cleaned, "/")
	return url.PathEscape(cleaned)
}

// FindGitLabMRByHead finds the best matching MR for sourceBranch.
func FindGitLabMRByHead(ctx context.Context, origin, token, repo, sourceBranch string) (*ForgePRInfo, error) {
	sourceBranch = strings.TrimSpace(sourceBranch)
	if sourceBranch == "" {
		return nil, nil
	}
	encodedRepo := gitlabEncodedProject(repo)
	query := url.Values{
		"state":         {"all"},
		"source_branch": {sourceBranch},
		"per_page":      {"10"},
	}
	path := fmt.Sprintf("projects/%s/merge_requests?%s", encodedRepo, query.Encode())
	status, body, err := gitlabPRRequest(ctx, http.MethodGet, origin, token, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("gitlab find mr: %s", gitlabAPIErrorMessage(status, body))
	}
	var list []gitlabMRPayload
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("gitlab find mr: parse response: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	chosen := list[0]
	for _, item := range list {
		if strings.EqualFold(item.State, "opened") {
			chosen = item
			break
		}
	}
	info := chosen.toForgePR()
	return &info, nil
}

// CreateGitLabMR creates a merge request on GitLab.
func CreateGitLabMR(ctx context.Context, origin, token, repo string, req ForgePRCreateRequest) (*ForgePRInfo, error) {
	encodedRepo := gitlabEncodedProject(repo)
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Head)
	}
	if req.Draft && !strings.HasPrefix(title, "Draft:") && !strings.HasPrefix(title, "WIP:") {
		title = "Draft: " + title
	}
	payload := map[string]any{
		"source_branch": strings.TrimSpace(req.Head),
		"target_branch": strings.TrimSpace(req.Base),
		"title":         title,
		"description":   strings.TrimSpace(req.Body),
	}
	path := fmt.Sprintf("projects/%s/merge_requests", encodedRepo)
	status, body, err := gitlabPRRequest(ctx, http.MethodPost, origin, token, path, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, fmt.Errorf("gitlab create mr: %s", gitlabAPIErrorMessage(status, body))
	}
	var created gitlabMRPayload
	if err := json.Unmarshal(body, &created); err != nil {
		return nil, fmt.Errorf("gitlab create mr: parse response: %w", err)
	}
	info := created.toForgePR()
	return &info, nil
}

// MarkGitLabMRReady strips the Draft/WIP prefix from a GitLab merge request.
func MarkGitLabMRReady(ctx context.Context, origin, token, repo string, iid int) (*ForgePRInfo, error) {
	if iid <= 0 {
		return nil, fmt.Errorf("invalid merge request iid")
	}
	encodedRepo := gitlabEncodedProject(repo)
	path := fmt.Sprintf("projects/%s/merge_requests/%d", encodedRepo, iid)
	status, body, err := gitlabPRRequest(ctx, http.MethodGet, origin, token, path, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("gitlab ready mr: %s", gitlabAPIErrorMessage(status, body))
	}
	var current gitlabMRPayload
	if err := json.Unmarshal(body, &current); err != nil {
		return nil, fmt.Errorf("gitlab ready mr: parse response: %w", err)
	}
	title := strings.TrimSpace(current.Title)
	for {
		trimmed := title
		for _, prefix := range []string{"Draft:", "WIP:", "[Draft]", "[WIP]"} {
			if strings.HasPrefix(trimmed, prefix) {
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			}
		}
		if trimmed == title {
			break
		}
		title = trimmed
	}
	if title == "" {
		title = strings.TrimSpace(current.SourceBranch)
	}
	uStatus, uBody, uErr := gitlabPRRequest(ctx, http.MethodPut, origin, token, path, map[string]any{
		"title": title,
	})
	if uErr != nil {
		return nil, uErr
	}
	if uStatus != http.StatusOK {
		return nil, fmt.Errorf("gitlab ready mr: %s", gitlabAPIErrorMessage(uStatus, uBody))
	}
	var updated gitlabMRPayload
	if err := json.Unmarshal(uBody, &updated); err != nil {
		return nil, fmt.Errorf("gitlab ready mr: parse response: %w", err)
	}
	info := updated.toForgePR()
	return &info, nil
}

// MergeGitLabMR merges a GitLab merge request and optionally removes the
// source branch.
func MergeGitLabMR(ctx context.Context, origin, token, repo string, req ForgePRMergeRequest) (*ForgePRMergeResult, error) {
	if req.Number <= 0 {
		return nil, fmt.Errorf("invalid merge request iid")
	}
	encodedRepo := gitlabEncodedProject(repo)
	method := strings.ToLower(strings.TrimSpace(req.Method))
	payload := map[string]any{
		"squash":                      method == "squash" || method == "",
		"should_remove_source_branch": req.DeleteBranch,
	}
	path := fmt.Sprintf("projects/%s/merge_requests/%d/merge", encodedRepo, req.Number)
	status, body, err := gitlabPRRequest(ctx, http.MethodPut, origin, token, path, payload)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("gitlab merge mr: %s", gitlabAPIErrorMessage(status, body))
	}
	var merged struct {
		State          string `json:"state"`
		MergeCommitSHA string `json:"merge_commit_sha"`
		SquashCommit   string `json:"squash_commit_sha"`
	}
	if err := json.Unmarshal(body, &merged); err != nil {
		return nil, fmt.Errorf("gitlab merge mr: parse response: %w", err)
	}
	sha := merged.MergeCommitSHA
	if sha == "" {
		sha = merged.SquashCommit
	}
	return &ForgePRMergeResult{
		Merged: strings.EqualFold(merged.State, "merged"),
		SHA:    sha,
	}, nil
}
