package botforge

import (
	"strings"
	"testing"
)

func TestNormalizeReposTrimsAndDropsDuplicates(t *testing.T) {
	got := NormalizeRepos([]string{" RapidAI/MaClaw ", "", "rapidai/maclaw", "RapidAI/RapidOCR"})
	if len(got) != 2 {
		t.Fatalf("repos = %#v", got)
	}
	if got[0] != "RapidAI/MaClaw" || got[1] != "RapidAI/RapidOCR" {
		t.Fatalf("repos = %#v", got)
	}
}

func TestNormalizeReposKeepsAnEmptyApprovalEmpty(t *testing.T) {
	if got := NormalizeRepos(nil); len(got) != 0 {
		t.Fatalf("repos = %#v", got)
	}
	if got := NormalizeRepos([]string{"  "}); len(got) != 0 {
		t.Fatalf("repos = %#v", got)
	}
}

func TestValidRepoScope(t *testing.T) {
	cases := []struct {
		repo string
		ok   bool
	}{
		{repo: "*", ok: true},
		{repo: "RapidAI/MaClaw", ok: true},
		{repo: "group/sub/project", ok: true},
		{repo: "", ok: false},
		{repo: "RapidAI/", ok: false},
		{repo: "/MaClaw", ok: false},
		{repo: "RapidAI/../secret", ok: false},
		{repo: strings.Repeat("x", 201), ok: false},
	}
	for _, tc := range cases {
		if got := ValidRepoScope(tc.repo); got != tc.ok {
			t.Fatalf("ValidRepoScope(%q) = %v, want %v", tc.repo, got, tc.ok)
		}
	}
}

func TestRepoScopeAllowsAll(t *testing.T) {
	if !RepoScopeAllowsAll(nil) {
		t.Fatal("an empty approval must cover the whole login")
	}
	if !RepoScopeAllowsAll([]string{"*"}) {
		t.Fatal("the every-repository marker must cover the whole login")
	}
	if RepoScopeAllowsAll([]string{"RapidAI/MaClaw"}) {
		t.Fatal("a named repository must not cover the whole login")
	}
}

func TestRepoScopeAllows(t *testing.T) {
	repos := []string{"RapidAI/MaClaw"}
	if !RepoScopeAllows(repos, "RapidAI/MaClaw") {
		t.Fatal("the approved repository was refused")
	}
	if !RepoScopeAllows(repos, "rapidai/maclaw") {
		t.Fatal("the comparison must ignore case")
	}
	if RepoScopeAllows(repos, "RapidAI/RapidOCR") {
		t.Fatal("a repository outside the approval was allowed")
	}
	if RepoScopeAllows(repos, "") {
		t.Fatal("an empty repository was allowed")
	}
	if !RepoScopeAllows(nil, "RapidAI/RapidOCR") {
		t.Fatal("an empty approval must allow every repository")
	}
}

func TestGrantOfCarriesTheApprovedScope(t *testing.T) {
	grant := GrantOf(SyncRequest{
		Service: GitHub, Host: "https://github.com", Login: "alice", Token: "secret-value",
		Repos: []string{" RapidAI/MaClaw ", "RapidAI/MaClaw"},
	}, "2026-12-10T03:00:00Z")
	if len(grant.Repos) != 1 || grant.Repos[0] != "RapidAI/MaClaw" {
		t.Fatalf("repos = %#v", grant.Repos)
	}
	if grant.Granted != true || grant.UpdatedAt != "2026-12-10T03:00:00Z" {
		t.Fatalf("grant = %#v", grant)
	}
}
