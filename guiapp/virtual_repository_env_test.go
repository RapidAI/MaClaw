package guiapp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVirtualRepositoryEnvVarValidationAndMerge(t *testing.T) {
	t.Run("valid cmake and build vars", func(t *testing.T) {
		v, err := normalizeVirtualRepositoryEnvVar(VirtualRepositoryEnvVar{
			Name:        "CMAKE_INSTALL_PREFIX",
			Path:        "/opt/mousika/install",
			Description: "CMake install dir",
		}, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if v.Name != "CMAKE_INSTALL_PREFIX" || v.Path != "/opt/mousika/install" {
			t.Fatalf("unexpected normalized value: %+v", v)
		}
	})

	t.Run("rejects invalid name and blocked system vars", func(t *testing.T) {
		if _, err := normalizeVirtualRepositoryEnvVar(VirtualRepositoryEnvVar{Name: "123BAD", Path: "/tmp/a"}, false); err == nil {
			t.Fatal("expected invalid identifier to fail")
		}
		for _, blocked := range []string{"PATH", "path", "HOME", "LD_PRELOAD", "GIT_SSH_COMMAND"} {
			if _, err := normalizeVirtualRepositoryEnvVar(VirtualRepositoryEnvVar{Name: blocked, Path: "/tmp/a"}, false); err == nil {
				t.Fatalf("expected blocked var %q to fail", blocked)
			}
		}
		if _, err := normalizeVirtualRepositoryEnvVar(VirtualRepositoryEnvVar{Name: "CMAKE_PREFIX_PATH", Path: "/opt/a\nb"}, false); err == nil {
			t.Fatal("expected newline in path to fail")
		}
	})

	t.Run("mergeCodingExtraEnv overlays without mutating base", func(t *testing.T) {
		base := []string{"FOO=old", "CMAKE_INSTALL_PREFIX=/old/prefix"}
		baseCopy := append([]string(nil), base...)
		merged := mergeCodingExtraEnv(base, map[string]string{
			"CMAKE_INSTALL_PREFIX": "/new/prefix",
			"VCPKG_ROOT":           "/opt/vcpkg",
			"PATH":                 "/evil", // must be ignored
		})
		if base[1] != baseCopy[1] {
			t.Fatal("base slice was mutated")
		}
		joined := strings.Join(merged, "\n")
		if !strings.Contains(joined, "CMAKE_INSTALL_PREFIX=/new/prefix") {
			t.Fatalf("expected overwritten CMAKE_INSTALL_PREFIX, got:\n%s", joined)
		}
		if !strings.Contains(joined, "VCPKG_ROOT=/opt/vcpkg") {
			t.Fatalf("expected appended VCPKG_ROOT, got:\n%s", joined)
		}
		if strings.Contains(joined, "PATH=/evil") {
			t.Fatalf("blocked PATH must not be injected, got:\n%s", joined)
		}
	})

	t.Run("wrapRemoteCommandWithExtraEnv handles quotes and tilde", func(t *testing.T) {
		got := wrapRemoteCommandWithExtraEnv("cmake --build build", map[string]string{
			"CMAKE_INSTALL_PREFIX": "~/install/mousika",
			"MY_CUSTOM_DIR":        "/srv/it's/dir",
		})
		want := `export CMAKE_INSTALL_PREFIX="$HOME"'/install/mousika' MY_CUSTOM_DIR='/srv/it'\''s/dir'; cmake --build build`
		if got != want {
			t.Fatalf("wrapRemoteCommandWithExtraEnv =\n  %s\nwant:\n  %s", got, want)
		}
	})

	t.Run("LoopContext propagates ExtraEnv into Context", func(t *testing.T) {
		lc := NewLoopContext("test-vrepo-env", 5, nil)
		lc.SetExtraEnv(map[string]string{"CMAKE_INSTALL_PREFIX": "/opt/install"})
		ctx, cancel := lc.Context()
		defer cancel()
		got := codingExtraEnvFromContext(ctx)
		if got["CMAKE_INSTALL_PREFIX"] != "/opt/install" {
			t.Fatalf("expected CMAKE_INSTALL_PREFIX from LoopContext.Context(), got %+v", got)
		}
		// Ensure context helper works with background context too.
		ctx2 := withCodingExtraEnv(context.Background(), map[string]string{"VCPKG_ROOT": "/vcpkg"})
		if codingExtraEnvFromContext(ctx2)["VCPKG_ROOT"] != "/vcpkg" {
			t.Fatal("expected VCPKG_ROOT from withCodingExtraEnv")
		}
	})
}

func TestVirtualRepositoryEnvVarCRUDAndMappingEditPreservesEnvVars(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	rootDir := filepath.Join(t.TempDir(), "vrepo-root")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}

	app := &App{}
	createdJSON, err := app.SaveVirtualRepository(mustJSON(t, VirtualRepository{
		Version:  1,
		Name:     "mousika-env-test",
		RootPath: rootDir,
		Nodes:    []VirtualRepositoryNode{},
	}))
	if err != nil {
		t.Fatalf("SaveVirtualRepository failed: %v", err)
	}
	var created VirtualRepository
	if err := json.Unmarshal([]byte(createdJSON), &created); err != nil {
		t.Fatalf("unmarshal created repo: %v", err)
	}

	// Save a variable mapping on the default local mapping.
	savePayload := mustJSON(t, virtualRepositoryEnvVarRequest{
		RepositoryID: created.ID,
		MappingID:    virtualRepositoryLegacyDefaultMappingID,
		EnvVar: VirtualRepositoryEnvVar{
			Name:        "CMAKE_INSTALL_PREFIX",
			Path:        filepath.Join(tempHome, "install", "mousika"),
			Description: "Install prefix",
		},
	})
	mappingsJSON, err := app.SaveVirtualRepositoryEnvVar(savePayload)
	if err != nil {
		t.Fatalf("SaveVirtualRepositoryEnvVar failed: %v", err)
	}
	var mappings []VirtualRepositoryMapping
	if err := json.Unmarshal([]byte(mappingsJSON), &mappings); err != nil {
		t.Fatalf("unmarshal mappings: %v", err)
	}
	if len(mappings) != 1 || len(mappings[0].EnvVars) != 1 {
		t.Fatalf("expected 1 mapping with 1 env var, got %+v", mappings)
	}
	if mappings[0].EnvVars[0].Name != "CMAKE_INSTALL_PREFIX" {
		t.Fatalf("unexpected env var: %+v", mappings[0].EnvVars[0])
	}

	// Editing the machine mapping label must NOT wipe its env_vars.
	updatePayload := mustJSON(t, virtualRepositoryMappingRequest{
		RepositoryID: created.ID,
		Mapping: VirtualRepositoryMapping{
			ID:        mappings[0].ID,
			Label:     "Renamed Local",
			Kind:      virtualRepositoryMappingKindLocal,
			RootPath:  mappings[0].RootPath,
			IsDefault: true,
		},
	})
	updatedJSON, err := app.UpdateVirtualRepositoryMapping(updatePayload)
	if err != nil {
		t.Fatalf("UpdateVirtualRepositoryMapping failed: %v", err)
	}
	var updatedMappings []VirtualRepositoryMapping
	if err := json.Unmarshal([]byte(updatedJSON), &updatedMappings); err != nil {
		t.Fatalf("unmarshal updated mappings: %v", err)
	}
	if len(updatedMappings) != 1 || len(updatedMappings[0].EnvVars) != 1 || updatedMappings[0].EnvVars[0].Name != "CMAKE_INSTALL_PREFIX" {
		t.Fatalf("UpdateVirtualRepositoryMapping wiped env_vars: %+v", updatedMappings)
	}

	// Dynamic resolver returns the saved variable.
	resolved := app.resolveVirtualRepositoryTaskEnvVars(created.ID, virtualRepositoryLegacyDefaultMappingID)
	if len(resolved) != 1 || resolved[0].Name != "CMAKE_INSTALL_PREFIX" {
		t.Fatalf("resolveVirtualRepositoryTaskEnvVars returned %+v", resolved)
	}

	// Rename variable via original_name.
	renamePayload := mustJSON(t, virtualRepositoryEnvVarRequest{
		RepositoryID: created.ID,
		MappingID:    virtualRepositoryLegacyDefaultMappingID,
		OriginalName: "CMAKE_INSTALL_PREFIX",
		EnvVar: VirtualRepositoryEnvVar{
			Name: "CMAKE_PREFIX_PATH",
			Path: filepath.Join(tempHome, "deps"),
		},
	})
	if _, err := app.SaveVirtualRepositoryEnvVar(renamePayload); err != nil {
		t.Fatalf("rename env var failed: %v", err)
	}
	resolved = app.resolveVirtualRepositoryTaskEnvVars(created.ID, virtualRepositoryLegacyDefaultMappingID)
	if len(resolved) != 1 || resolved[0].Name != "CMAKE_PREFIX_PATH" {
		t.Fatalf("expected renamed env var CMAKE_PREFIX_PATH, got %+v", resolved)
	}

	// Delete variable.
	if _, err := app.DeleteVirtualRepositoryEnvVar(created.ID, virtualRepositoryLegacyDefaultMappingID, "CMAKE_PREFIX_PATH"); err != nil {
		t.Fatalf("DeleteVirtualRepositoryEnvVar failed: %v", err)
	}
	if got := app.resolveVirtualRepositoryTaskEnvVars(created.ID, virtualRepositoryLegacyDefaultMappingID); len(got) != 0 {
		t.Fatalf("expected 0 env vars after delete, got %+v", got)
	}

	// Keep runtime import referenced on all OSes.
	_ = runtime.GOOS
}

func TestVirtualRepositorySyncAllowsAccountCredentialBindingsAndEnvVars(t *testing.T) {
	pkg := virtualRepositorySyncPackage{
		Version: virtualRepositorySyncVersion,
		Repositories: map[string]virtualRepositorySyncRepo{
			"repo-1": {
				Location: "local",
				Repository: VirtualRepository{
					Version: 1,
					ID:      "repo-1",
					Name:    "mousika",
					Nodes:   []VirtualRepositoryNode{},
				},
			},
		},
		Mappings: map[string]virtualRepositorySyncMapping{
			"repo-1/ssh-1": {
				RepositoryID: "repo-1",
				MappingID:    "ssh-1",
				Label:        "Build Linux",
				RootPath:     "/srv/mousika",
				Host:         "10.0.0.12",
				Port:         22,
				User:         "dev",
				EnvVars: []VirtualRepositoryEnvVar{
					{Name: "CMAKE_INSTALL_PREFIX", Path: "/opt/mousika/install"},
				},
			},
		},
		Credentials: map[string]virtualRepositorySyncCred{},
		Bindings: map[string]string{
			"repo-1:node-1": virtualRepositoryAccountGitHubID,
		},
		SSHSecrets: map[string]string{},
	}
	if err := validateVirtualRepositorySyncPackage(pkg); err != nil {
		t.Fatalf("expected valid v3 sync package with env_vars and account:github binding, got: %v", err)
	}
}

func TestPruneRepositoryCredentialBindingsPreservesAccountCredentials(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)

	app := &App{}
	bindings := repositoryCredentialBindingFile{
		Version: 1,
		Bindings: map[string]string{
			"repo-1:node-git":    virtualRepositoryAccountGitHubID,
			"repo-1:node-gitlab": virtualRepositoryAccountGitLabID,
			"repo-1:node-svn":    virtualRepositoryAccountGitHubID, // invalid for svn; must be pruned
		},
	}
	if err := writeJSONFile(app.repositoryCredentialBindingsPath(), bindings); err != nil {
		t.Fatalf("write bindings: %v", err)
	}
	repo := &VirtualRepository{
		ID: "repo-1",
		Nodes: []VirtualRepositoryNode{
			{ID: "node-git", Kind: "repository", Repository: &VirtualRepositoryBinding{Kind: "git"}},
			{ID: "node-gitlab", Kind: "repository", Repository: &VirtualRepositoryBinding{Kind: "git"}},
			{ID: "node-svn", Kind: "repository", Repository: &VirtualRepositoryBinding{Kind: "svn"}},
		},
	}
	virtualRepositoryStateMu.Lock()
	err := app.pruneRepositoryCredentialBindingsLocked(repo)
	virtualRepositoryStateMu.Unlock()
	if err != nil {
		t.Fatalf("pruneRepositoryCredentialBindingsLocked failed: %v", err)
	}
	after, err := app.loadRepositoryCredentialBindings()
	if err != nil {
		t.Fatalf("reload bindings: %v", err)
	}
	if after.Bindings["repo-1:node-git"] != virtualRepositoryAccountGitHubID {
		t.Fatalf("account:github binding on git node was unexpectedly pruned: %+v", after.Bindings)
	}
	if after.Bindings["repo-1:node-gitlab"] != virtualRepositoryAccountGitLabID {
		t.Fatalf("account:gitlab binding on git node was unexpectedly pruned: %+v", after.Bindings)
	}
	if _, exists := after.Bindings["repo-1:node-svn"]; exists {
		t.Fatalf("account:github binding on svn node should have been pruned: %+v", after.Bindings)
	}
}

func TestVirtualRepositoryTaskMetaTagsRoundTrip(t *testing.T) {
	tags := append([]string{"management", "coding_dev"}, buildVirtualRepositoryTaskMetaTags("repo_abc", "map_123")...)
	repoID, mappingID := parseVirtualRepositoryTaskMetaTags(tags)
	if repoID != "repo_abc" || mappingID != "map_123" {
		t.Fatalf("parseVirtualRepositoryTaskMetaTags(%v) = (%q, %q), want (repo_abc, map_123)", tags, repoID, mappingID)
	}
	refreshed := append(tags, buildVirtualRepositoryTaskMetaTags("repo_new", "map_new")...)
	repoID, mappingID = parseVirtualRepositoryTaskMetaTags(refreshed)
	if repoID != "repo_new" || mappingID != "map_new" {
		t.Fatalf("parseVirtualRepositoryTaskMetaTags(refreshed) = (%q, %q), want (repo_new, map_new)", repoID, mappingID)
	}
	emptyRepo, emptyMapping := parseVirtualRepositoryTaskMetaTags([]string{"management", "coding_dev"})
	if emptyRepo != "" || emptyMapping != "" {
		t.Fatalf("expected empty ids for unrelated tags, got (%q, %q)", emptyRepo, emptyMapping)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return string(data)
}
