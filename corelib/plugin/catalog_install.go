package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PrepareCatalogInstall unpacks a signed catalog zip and stops before compile.
// The trust record stays empty until ConfirmCatalogTrust. The frozen approved
// array is stored in state.json, which source_sha256 does not cover.
// A declared advanced name outside that array removes the staged tree.
func PrepareCatalogInstall(parent, scope string, zipBytes []byte, approvedRaw string) (PreparedInstall, error) {
	approved, err := ParseApprovedPermissions(approvedRaw)
	if err != nil {
		return PreparedInstall{}, err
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
	grants, err := IntersectDeclared(man.Permissions, approved)
	if err != nil {
		return PreparedInstall{}, err
	}
	dest := filepath.Join(parent, man.Name)
	if err := os.RemoveAll(dest); err != nil {
		return PreparedInstall{}, err
	}
	if err := os.Rename(stage, dest); err != nil {
		return PreparedInstall{}, err
	}
	cleanup = false
	if err := WriteModuleState(dest, ModuleState{
		Enabled:             false,
		Status:              StatusUntrusted,
		InstallChannel:      "catalog",
		ApprovedPermissions: append([]string(nil), approved...),
	}); err != nil {
		_ = os.RemoveAll(dest)
		return PreparedInstall{}, err
	}
	hash, err := SourceSHA256(dest)
	if err != nil {
		_ = os.RemoveAll(dest)
		return PreparedInstall{}, err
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
