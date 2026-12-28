package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PrepareCatalogInstall unpacks a signed catalog zip and stops before compile.
// The trust record stays empty until ConfirmCatalogTrust. The frozen approved
// permissions are stored in data/plugin.db, which source_sha256 does not cover.
// A declared advanced name outside that list removes the staged tree.
func PrepareCatalogInstall(parent, scope string, zipBytes []byte, approvedRaw string, stopExisting ...func(name, scope string)) (PreparedInstall, error) {
	approved, err := ParseApprovedPermissions(approvedRaw)
	if err != nil {
		return PreparedInstall{}, err
	}
	scope = strings.TrimSpace(scope)
	if scope != string(ScopeUser) && scope != string(ScopeProject) {
		return PreparedInstall{}, fmt.Errorf("plugin install: scope must be user or project")
	}
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return PreparedInstall{}, fmt.Errorf("plugin install: empty catalog parent")
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return PreparedInstall{}, err
	}
	stage, err := os.MkdirTemp(parent, ".catalog-stage-")
	if err != nil {
		return PreparedInstall{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := unzipPluginBytes(zipBytes, stage, true); err != nil {
		return PreparedInstall{}, err
	}
	man, err := ParseManifestFile(filepath.Join(stage, "plugin.yaml"))
	if err != nil {
		return PreparedInstall{}, err
	}
	if man.Type != PluginTypeGoModule || strings.TrimSpace(man.Name) == "" {
		return PreparedInstall{}, fmt.Errorf("plugin install: catalog zip is not a go_module")
	}
	if st, statErr := os.Stat(filepath.Join(stage, "go.mod")); statErr != nil || st.IsDir() {
		return PreparedInstall{}, fmt.Errorf("plugin install: catalog zip is missing go.mod")
	}
	if err := safePluginDirName(man.Name); err != nil {
		return PreparedInstall{}, err
	}
	grants, err := IntersectDeclared(man.Permissions, approved)
	if err != nil {
		return PreparedInstall{}, err
	}
	dest := filepath.Join(parent, man.Name)
	if st, readErr := ReadModuleState(dest); readErr == nil && st.Status == StatusCompiling {
		return PreparedInstall{}, fmt.Errorf("plugin %s is compiling", man.Name)
	}
	if len(stopExisting) > 0 && stopExisting[0] != nil {
		stopExisting[0](man.Name, scope)
	}
	// Host records are not source. Strip any packaged legacy JSON or SQLite DB
	// so an archive cannot forge approved_permissions or skip compilation.
	for _, name := range []string{"build-record.json", "state.json"} {
		if err := os.Remove(filepath.Join(stage, name)); err != nil && !os.IsNotExist(err) {
			return PreparedInstall{}, err
		}
	}
	removeStagedPluginDB(stage)
	hash, err := SourceSHA256(stage)
	if err != nil {
		return PreparedInstall{}, err
	}
	// Move the previous install aside before replacing it. A failure while
	// swapping restores the old tree (source, binary, data) instead of
	// deleting it.
	var backup string
	if dirExists(dest) {
		backup = stage + ".backup"
		if err := os.Rename(dest, backup); err != nil {
			return PreparedInstall{}, fmt.Errorf("plugin install: could not move existing tree: %w", err)
		}
	}
	if err := os.Rename(stage, dest); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dest)
		}
		return PreparedInstall{}, err
	}
	cleanup = false
	if backup != "" {
		// An upgrade keeps the plugin's own data directory (runtime settings & KV).
		if dirExists(filepath.Join(backup, "data")) {
			destData := filepath.Join(dest, "data")
			if err := os.RemoveAll(destData); err != nil {
				restoreCatalogBackup(dest, stage, backup)
				cleanup = true
				return PreparedInstall{}, err
			}
			if err := os.Rename(filepath.Join(backup, "data"), destData); err != nil {
				restoreCatalogBackup(dest, stage, backup)
				cleanup = true
				return PreparedInstall{}, err
			}
			_ = clearBuildRecordSQLite(dest)
		}
	}
	if err := WriteModuleState(dest, ModuleState{
		Enabled:             false,
		Status:              StatusUntrusted,
		InstallChannel:      "catalog",
		ApprovedPermissions: append([]string(nil), approved...),
	}); err != nil {
		if backup != "" {
			restoreCatalogBackup(dest, stage, backup)
			cleanup = true
		}
		return PreparedInstall{}, err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return PreparedInstall{
		Name:          man.Name,
		Scope:         scope,
		Root:          dest,
		SourceSHA256:  hash,
		TrustRequired: true,
		Permissions:   grants,
		Status:        StatusUntrusted,
	}, nil
}

// restoreCatalogBackup moves the freshly unpacked tree back to stage so the
// deferred cleanup removes it, then puts the previous tree back at dest.
func restoreCatalogBackup(dest, stage, backup string) {
	if err := os.Rename(dest, stage); err == nil {
		_ = os.Rename(backup, dest)
		return
	}
	_ = os.RemoveAll(dest)
	_ = os.Rename(backup, dest)
}

// ConfirmCatalogTrust grants the intersection of the manifest and the frozen
// approved array, then marks the tree compiling. It does not compile.
// The local trust dialog must not call this.
func ConfirmCatalogTrust(root, scope, sourceSHA256 string, trust *TrustStore) (string, error) {
	if trust == nil {
		return "", fmt.Errorf("plugin trust: no store")
	}
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return "", err
	}
	st, err := ReadModuleState(root)
	if err != nil {
		return "", err
	}
	if st.InstallChannel != "catalog" {
		return "", fmt.Errorf("plugin trust: not a catalog install")
	}
	hash, err := SourceSHA256(root)
	if err != nil {
		return "", err
	}
	if hash != strings.TrimSpace(sourceSHA256) {
		return "", fmt.Errorf("plugin trust: source hash changed")
	}
	grants, err := IntersectDeclared(man.Permissions, st.ApprovedPermissions)
	if err != nil {
		return "", err
	}
	trust.GrantCatalog(scope, man.Name, hash, grants)
	st.Enabled = true
	st.Status = StatusCompiling
	st.TrustedSourceSHA256 = hash
	st.LastError = ""
	if err := WriteModuleState(root, st); err != nil {
		return "", err
	}
	return man.Name, nil
}
