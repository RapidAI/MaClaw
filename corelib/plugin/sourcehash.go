package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Directories that never enter source_sha256 and are not copied into the sandbox.
var sourceHashSkipDirs = map[string]bool{
	"bin":   true,
	"cache": true,
	"data":  true,
	"logs":  true,
	".git":  true,
}

// Host-written files at the install root. The same names inside a subdirectory still hash.
var sourceHashSkipRootFiles = map[string]bool{
	"build-record.json": true,
	"state.json":        true,
}

// SourceSHA256 hashes every file under root except the skip list.
// Each file contributes its slash-separated relative path, a newline, and the raw bytes.
func SourceSHA256(root string) (string, error) {
	var rels []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", rel)
		}
		top := rel
		if i := strings.IndexByte(rel, '/'); i >= 0 {
			top = rel[:i]
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", rel)
		}
		if d.IsDir() {
			if sourceHashSkipDirs[top] || top == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if sourceHashSkipDirs[top] {
			return nil
		}
		if !strings.Contains(rel, "/") && sourceHashSkipRootFiles[rel] {
			return nil
		}
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		if _, err := io.WriteString(h, rel); err != nil {
			return "", err
		}
		if _, err := h.Write([]byte{'\n'}); err != nil {
			return "", err
		}
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(h, f)
		f.Close()
		if copyErr != nil {
			return "", copyErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// RejectNonGoSources fails closed when the hashed tree contains C, asm, or syso files.
func RejectNonGoSources(root string) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		top := rel
		if i := strings.IndexByte(rel, '/'); i >= 0 {
			top = rel[:i]
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", rel)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", rel)
		}
		if d.IsDir() {
			if rel != "." && sourceHashSkipDirs[top] {
				return filepath.SkipDir
			}
			return nil
		}
		if sourceHashSkipDirs[top] {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".c", ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx", ".m", ".mm", ".s", ".sx", ".syso", ".swig", ".swigcxx":
			return &NonGoSourceError{Path: rel}
		}
		return nil
	})
}

// NonGoSourceError is a pure-Go rejection.
type NonGoSourceError struct {
	Path string
}

func (e *NonGoSourceError) Error() string {
	return "go_module source is not pure Go: " + e.Path
}
