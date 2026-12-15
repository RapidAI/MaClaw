package plugin

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SDK sources live as .gosrc so this module does not compile them and
// `go test ./...` does not see a nested module. ExtractSDK writes real
// .go files plus a go.mod for github.com/RapidAI/maclaw-plugin-sdk.
//
//go:embed sdk
var sdkSources embed.FS

// sdkFileMap is the exact file set ExtractSDK writes. The embedded copy is
// the source of truth: a build refuses any extracted tree whose fingerprint
// differs from this map.
func sdkFileMap() (map[string][]byte, error) {
	files := map[string][]byte{
		"go.mod": []byte("module " + sdkModulePath + "\n\ngo 1.22\n"),
	}
	err := fs.WalkDir(sdkSources, "sdk", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, "sdk")
		rel = strings.TrimPrefix(rel, "/")
		rel = strings.TrimPrefix(rel, `\`)
		if rel == "" {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, ".gosrc") {
			rel = strings.TrimSuffix(rel, ".gosrc") + ".go"
		}
		blob, err := sdkSources.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = blob
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// ExtractSDK writes one build's SDK tree under parent and returns that directory.
// The caller deletes it when the build ends. It is not inside the plugin root.
func ExtractSDK(parent string) (string, error) {
	dir, err := os.MkdirTemp(parent, "maclaw-plugin-sdk-*")
	if err != nil {
		return "", err
	}
	files, err := sdkFileMap()
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
		if err := os.WriteFile(target, files[rel], 0o644); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	return dir, nil
}

// sdkEmbeddedFingerprint hashes the embedded SDK tree the same way
// SourceSHA256 hashes an extracted directory (relative path, newline, bytes).
func sdkEmbeddedFingerprint() (string, error) {
	files, err := sdkFileMap()
	if err != nil {
		return "", err
	}
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		if _, err := h.Write([]byte(rel)); err != nil {
			return "", err
		}
		if _, err := h.Write([]byte{'\n'}); err != nil {
			return "", err
		}
		if _, err := h.Write(files[rel]); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
