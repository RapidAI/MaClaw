package desktopd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakePocketNT struct {
	release PocketNTRelease
	body    []byte
	err     error
}

func (f fakePocketNT) Latest(context.Context) (PocketNTRelease, error) {
	if f.err != nil {
		return PocketNTRelease{}, f.err
	}
	return f.release, nil
}

func (f fakePocketNT) Download(_ context.Context, release PocketNTRelease, dest string) error {
	sum := sha256.Sum256(f.body)
	if hex.EncodeToString(sum[:]) != release.SHA256 {
		return os.ErrInvalid
	}
	return os.WriteFile(dest, f.body, 0o644)
}

func TestSelectPocketNTAssetRejectsMirrors(t *testing.T) {
	body := pocketNTReleaseJSON{TagName: "v0.6.1", Assets: []pocketNTAsset{{
		Name: "PocketNT-0.6.1-linux-x64.tar.gz", Digest: "sha256:" + stringsRepeat('a', 64),
		BrowserDownloadURL: "https://example.invalid/PocketNT-0.6.1-linux-x64.tar.gz",
	}}}
	if _, err := selectPocketNTAsset(body, "amd64"); err == nil {
		t.Fatal("mirror accepted")
	}
	body.Assets[0].BrowserDownloadURL = "https://github.com/everettjf/PocketNT/releases/download/v0.6.1/PocketNT-0.6.1-linux-x64.tar.gz"
	got, err := selectPocketNTAsset(body, "amd64")
	if err != nil || got.Arch != "x64" || got.Version != "0.6.1" {
		t.Fatalf("asset = %+v %v", got, err)
	}
}

func TestPocketNTUpdateReplacesLowerOnly(t *testing.T) {
	archive := pocketNTArchive(t, map[string]string{"PocketNT-0.6.1/setup.sh": "#!/bin/sh\n"})
	sum := sha256.Sum256(archive)
	root := t.TempDir()
	upper := filepath.Join(root, "users", "alice", "upper", "keep.txt")
	if err := os.MkdirAll(filepath.Dir(upper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(upper, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &Service{PocketNTRoot: filepath.Join(root, "lower"), PocketNT: fakePocketNT{
		release: PocketNTRelease{
			Version: "0.6.1", Asset: "PocketNT-0.6.1-linux-x64.tar.gz",
			URL:    "https://github.com/everettjf/PocketNT/releases/download/v0.6.1/PocketNT-0.6.1-linux-x64.tar.gz",
			SHA256: hex.EncodeToString(sum[:]), Arch: "x64", Size: int64(len(archive)),
		},
		body: archive,
	}, PocketNTSmoke: func(context.Context, string, string) error { return nil }}
	status, err := svc.PocketNTUpdate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.Installed != "0.6.1" || status.Update {
		t.Fatalf("status = %+v", status)
	}
	releaseDir := filepath.Join(root, "lower", "releases", "0.6.1")
	if _, err := os.Stat(filepath.Join(releaseDir, "setup.sh")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "lower", "rootfs-base")); err != nil || !info.IsDir() {
		t.Fatalf("rootfs-base missing after install: %v", err)
	}
	if err := wantPocketNTCurrent(filepath.Join(root, "lower"), "0.6.1"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(upper)
	if err != nil || string(raw) != "mine" {
		t.Fatalf("upper changed: %q %v", raw, err)
	}
	checked, err := svc.PocketNTCheck(context.Background())
	if err != nil || checked.Update {
		t.Fatalf("check = %+v %v", checked, err)
	}
}

func TestPocketNTSmokeFailureRollsBackCurrent(t *testing.T) {
	oldArchive := pocketNTArchive(t, map[string]string{"PocketNT-0.6.0/setup.sh": "#!/bin/sh\n"})
	oldSum := sha256.Sum256(oldArchive)
	root := t.TempDir()
	svc := &Service{PocketNTRoot: filepath.Join(root, "lower"), PocketNT: fakePocketNT{
		release: PocketNTRelease{
			Version: "0.6.0", Asset: "PocketNT-0.6.0-linux-x64.tar.gz",
			URL:    "https://github.com/everettjf/PocketNT/releases/download/v0.6.0/PocketNT-0.6.0-linux-x64.tar.gz",
			SHA256: hex.EncodeToString(oldSum[:]), Arch: "x64", Size: int64(len(oldArchive)),
		},
		body: oldArchive,
	}, PocketNTSmoke: func(context.Context, string, string) error { return nil }}
	if _, err := svc.PocketNTUpdate(context.Background()); err != nil {
		t.Fatal(err)
	}
	next := pocketNTArchive(t, map[string]string{"PocketNT-0.6.1/setup.sh": "#!/bin/sh\n"})
	nextSum := sha256.Sum256(next)
	svc.PocketNT = fakePocketNT{
		release: PocketNTRelease{
			Version: "0.6.1", Asset: "PocketNT-0.6.1-linux-x64.tar.gz",
			URL:    "https://github.com/everettjf/PocketNT/releases/download/v0.6.1/PocketNT-0.6.1-linux-x64.tar.gz",
			SHA256: hex.EncodeToString(nextSum[:]), Arch: "x64", Size: int64(len(next)),
		},
		body: next,
	}
	svc.PocketNTSmoke = func(context.Context, string, string) error { return errors.New("cmd.exe /c ver failed") }
	if _, err := svc.PocketNTUpdate(context.Background()); err == nil {
		t.Fatal("smoke failure was accepted")
	}
	if err := wantPocketNTCurrent(filepath.Join(root, "lower"), "0.6.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "lower", "releases", "0.6.1")); !os.IsNotExist(err) {
		t.Fatalf("failed release kept: %v", err)
	}
	if svc.pocketNTInstalled() != "0.6.0" {
		t.Fatalf("installed = %s", svc.pocketNTInstalled())
	}
}

func TestEnsureLatestForCreateFallsBackWithoutBlocking(t *testing.T) {
	archive := pocketNTArchive(t, map[string]string{"PocketNT-0.6.0/setup.sh": "#!/bin/sh\n"})
	sum := sha256.Sum256(archive)
	root := t.TempDir()
	svc := &Service{PocketNTRoot: filepath.Join(root, "lower"), PocketNT: fakePocketNT{
		release: PocketNTRelease{
			Version: "0.6.0", Asset: "PocketNT-0.6.0-linux-x64.tar.gz",
			URL:    "https://github.com/everettjf/PocketNT/releases/download/v0.6.0/PocketNT-0.6.0-linux-x64.tar.gz",
			SHA256: hex.EncodeToString(sum[:]), Arch: "x64", Size: int64(len(archive)),
		},
		body: archive,
	}, PocketNTSmoke: func(context.Context, string, string) error { return nil }}
	if _, err := svc.PocketNTUpdate(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.PocketNT = fakePocketNT{err: context.DeadlineExceeded}
	started := time.Now()
	got, err := svc.EnsureLatestForCreate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != "0.6.0" {
		t.Fatalf("fallback = %s", got)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("create waited %s for an update", time.Since(started))
	}
	if err := wantPocketNTCurrent(filepath.Join(root, "lower"), "0.6.0"); err != nil {
		t.Fatal(err)
	}
}

func wantPocketNTCurrent(root, version string) error {
	got, err := readPocketNTCurrent(filepath.Join(root, "current"))
	if err != nil {
		return err
	}
	releaseDir := filepath.Join(root, "releases", version)
	if !samePocketNTTarget(root, got, releaseDir, filepath.Join("releases", version)) {
		return fmt.Errorf("current -> %s, want %s", got, version)
	}
	return nil
}

func pocketNTArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var raw bytes.Buffer
	gzipWriter := gzip.NewWriter(&raw)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, body := range files {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func stringsRepeat(b byte, n int) string {
	return string(bytes.Repeat([]byte{b}, n))
}

func TestExtractPocketNTAllowsRelativeSymlink(t *testing.T) {
	var raw bytes.Buffer
	gzipWriter := gzip.NewWriter(&raw)
	tarWriter := tar.NewWriter(gzipWriter)
	body := []byte("payload")
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "PocketNT-0.6.1/rootfs/bin", Mode: 0o644, Size: int64(len(body)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "PocketNT-0.6.1/bin", Typeflag: tar.TypeSymlink, Linkname: "rootfs/bin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil || gzipWriter.Close() != nil {
		t.Fatal("archive")
	}
	root := t.TempDir()
	if err := extractPocketNTBytes(raw.Bytes(), root); err != nil {
		if errors.Is(err, os.ErrPermission) || strings.Contains(err.Error(), "A required privilege is not held") {
			t.Skip("creating a symlink needs SeCreateSymbolicLinkPrivilege")
		}
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "tree", "bin"))
	if err != nil || string(got) != string(body) {
		t.Fatalf("relative symlink body=%q err=%v", got, err)
	}
}

func TestExtractPocketNTAllowsSymlinkBeforeTarget(t *testing.T) {
	var raw bytes.Buffer
	gzipWriter := gzip.NewWriter(&raw)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "PocketNT-0.6.1/pntsound", Typeflag: tar.TypeSymlink, Linkname: "pocketnt-desktop",
	}); err != nil {
		t.Fatal(err)
	}
	body := []byte("desktop")
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "PocketNT-0.6.1/pocketnt-desktop", Mode: 0o755, Size: int64(len(body)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil || gzipWriter.Close() != nil {
		t.Fatal("archive")
	}
	root := t.TempDir()
	if err := extractPocketNTBytes(raw.Bytes(), root); err != nil {
		if errors.Is(err, os.ErrPermission) || strings.Contains(err.Error(), "A required privilege is not held") {
			t.Skip("creating a symlink needs SeCreateSymbolicLinkPrivilege")
		}
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "tree", "pntsound"))
	if err != nil || string(got) != string(body) {
		t.Fatalf("forward symlink body=%q err=%v", got, err)
	}
}

func TestExtractPocketNTRejectsHardAndDanglingLinks(t *testing.T) {
	hard := archivePocketNT(t, &tar.Header{
		Name: "PocketNT-0.6.1/alias", Typeflag: tar.TypeLink, Linkname: "PocketNT-0.6.1/bin",
	})
	if err := extractPocketNTBytes(hard, t.TempDir()); err == nil || !strings.Contains(err.Error(), "hard link") {
		t.Fatalf("hard link err=%v", err)
	}
	dangling := archivePocketNT(t, &tar.Header{
		Name: "PocketNT-0.6.1/pntsound", Typeflag: tar.TypeSymlink, Linkname: "missing-desktop",
	})
	if err := extractPocketNTBytes(dangling, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("dangling symlink err=%v", err)
	}
}

func TestExtractPocketNTRejectsASymlinkChainAndDirectoryLink(t *testing.T) {
	chain := archivePocketNT(t,
		&tar.Header{Name: "PocketNT-0.6.1/outside", Typeflag: tar.TypeSymlink, Linkname: "../outside"},
		&tar.Header{Name: "PocketNT-0.6.1/hop", Typeflag: tar.TypeSymlink, Linkname: "outside"},
		&tar.Header{Name: "PocketNT-0.6.1/final", Typeflag: tar.TypeSymlink, Linkname: "hop"},
	)
	if err := extractPocketNTBytes(chain, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("chain err=%v", err)
	}
	directory := archivePocketNT(t, &tar.Header{
		Name: "PocketNT-0.6.1/bin", Typeflag: tar.TypeSymlink, Linkname: "rootfs",
	})
	if err := extractPocketNTBytes(directory, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("directory symlink err=%v", err)
	}
}


func archivePocketNT(t *testing.T, headers ...*tar.Header) []byte {
	t.Helper()
	var raw bytes.Buffer
	gzipWriter := gzip.NewWriter(&raw)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, header := range headers {
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil || gzipWriter.Close() != nil {
		t.Fatal("archive")
	}
	return raw.Bytes()
}

func TestExtractPocketNTRejectsLinks(t *testing.T) {
	var raw bytes.Buffer
	gzipWriter := gzip.NewWriter(&raw)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "PocketNT-0.6.1/escape", Typeflag: tar.TypeSymlink, Linkname: "/tmp/escape",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil || gzipWriter.Close() != nil {
		t.Fatal("archive")
	}
	root := t.TempDir()
	if err := extractPocketNTBytes(raw.Bytes(), root); err == nil {
		t.Fatal("symlink archive extracted")
	}
}

func extractPocketNTBytes(archive []byte, root string) error {
	file, err := os.CreateTemp(root, "archive-")
	if err != nil {
		return err
	}
	name := file.Name()
	if _, err := file.Write(archive); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	defer os.Remove(name)
	return extractPocketNT(name, filepath.Join(root, "tree"))
}
