package plugin

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SDK sources live as .gosrc so this module does not compile them and
// `go test ./...` does not see a nested module. ExtractSDK writes real
// .go files plus a go.mod for github.com/RapidAI/maclaw-plugin-sdk.
//
//go:embed sdk
var sdkSources embed.FS

// ExtractSDK writes one build's SDK tree under parent and returns that directory.
// The caller deletes it when the build ends. It is not inside the plugin root.
func ExtractSDK(parent string) (string, error) {
	dir, err := os.MkdirTemp(parent, "maclaw-plugin-sdk-*")
	if err != nil {
		return "", err
	}
	err = fs.WalkDir(sdkSources, "sdk", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(path, "sdk")
		rel = strings.TrimPrefix(rel, "/")
		rel = strings.TrimPrefix(rel, `\`)
		if rel == "" {
			return nil
		}
		rel = filepath.FromSlash(rel)
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasSuffix(target, ".gosrc") {
			target = strings.TrimSuffix(target, ".gosrc") + ".go"
		}
		blob, err := sdkSources.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, blob, 0o644)
	})
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	mod := "module " + sdkModulePath + "\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}
