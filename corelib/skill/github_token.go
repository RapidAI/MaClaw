package skill

// github_token.go previously resolved a built-in default GitHub API token.
// Automatic token injection has been disabled to avoid consuming GitHub API
// rate-limit quota on public read/search requests.

// RegisterGitHubTokenProvider is retained as a no-op for API compatibility.
func RegisterGitHubTokenProvider(fn func() string) {}

// ResolveGitHubToken returns an empty string so public GitHub requests run
// without consuming any GitHub token quota.
func ResolveGitHubToken() string {
	return ""
}
