package guiapp

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

func TestFileCompanionRemoteFileTargetRewritesGitHubBlob(t *testing.T) {
	const in = "https://github.com/anthropics/formal-math/blob/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf"
	const want = "https://github.com/anthropics/formal-math/raw/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf"
	got, name, ok := fileCompanionRemoteFileTarget(in)
	if !ok || got != want || name != "01-quasi-polynomial-quantum-algorithms.pdf" {
		t.Fatalf("target=%q name=%q ok=%v", got, name, ok)
	}
	plain, plainName, plainOK := fileCompanionRemoteFileTarget(in + "?plain=1")
	if !plainOK || plain != want || plainName != name {
		t.Fatalf("plain target=%q name=%q ok=%v", plain, plainName, plainOK)
	}
	bare, _, bareOK := fileCompanionRemoteFileTarget(strings.TrimPrefix(in, "https://"))
	if !bareOK || bare != want {
		t.Fatalf("schemeless target=%q ok=%v", bare, bareOK)
	}
	rawAlready, rawName, rawOK := fileCompanionRemoteFileTarget(want)
	if !rawOK || rawAlready != want || rawName != name {
		t.Fatalf("raw target=%q name=%q ok=%v", rawAlready, rawName, rawOK)
	}
	www, wwwName, wwwOK := fileCompanionRemoteFileTarget("https://www.github.com/anthropics/formal-math/blob/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf")
	if !wwwOK || www != want || wwwName != name {
		t.Fatalf("www target=%q name=%q ok=%v", www, wwwName, wwwOK)
	}
	rawHost := "https://raw.githubusercontent.com/anthropics/formal-math/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf"
	fromRaw, rawHostName, rawHostOK := fileCompanionRemoteFileTarget(rawHost)
	if !rawHostOK || fromRaw != want || rawHostName != name {
		t.Fatalf("raw host target=%q name=%q ok=%v", fromRaw, rawHostName, rawHostOK)
	}
	tokened := "https://raw.githubusercontent.com/owner/repo/main/paper.pdf?token=abc"
	tokenURL, tokenName, tokenOK := fileCompanionRemoteFileTarget(tokened)
	if !tokenOK || tokenName != "paper.pdf" || tokenURL != "https://github.com/owner/repo/raw/main/paper.pdf?token=abc" {
		t.Fatalf("token target=%q name=%q ok=%v", tokenURL, tokenName, tokenOK)
	}
	rawPlain := "https://raw.githubusercontent.com/owner/repo/main/paper.pdf?plain=1&token=abc"
	rawPlainURL, rawPlainName, rawPlainOK := fileCompanionRemoteFileTarget(rawPlain)
	if !rawPlainOK || rawPlainName != "paper.pdf" || rawPlainURL != "https://github.com/owner/repo/raw/main/paper.pdf?token=abc" {
		t.Fatalf("raw host plain target=%q name=%q ok=%v", rawPlainURL, rawPlainName, rawPlainOK)
	}
	rawToken := "https://github.com/owner/repo/raw/main/paper.pdf?token=abc"
	rawTokenURL, rawTokenName, rawTokenOK := fileCompanionRemoteFileTarget(rawToken)
	if !rawTokenOK || rawTokenName != "paper.pdf" || rawTokenURL != rawToken {
		t.Fatalf("github raw token target=%q name=%q ok=%v", rawTokenURL, rawTokenName, rawTokenOK)
	}
	signedRaw := "https://github.com/owner/repo/raw/main/paper.pdf?X-Amz-Signature=abc%2Bdef&token=a+b"
	signedURL, _, signedOK := fileCompanionRemoteFileTarget(signedRaw)
	if !signedOK || signedURL != signedRaw {
		t.Fatalf("signed raw target=%q ok=%v", signedURL, signedOK)
	}
	blobToken := "https://github.com/owner/repo/blob/main/paper.pdf?plain=1&token=abc"
	blobTokenURL, blobTokenName, blobTokenOK := fileCompanionRemoteFileTarget(blobToken)
	if !blobTokenOK || blobTokenName != "paper.pdf" || blobTokenURL != "https://github.com/owner/repo/raw/main/paper.pdf?token=abc" {
		t.Fatalf("blob token target=%q name=%q ok=%v", blobTokenURL, blobTokenName, blobTokenOK)
	}
	blobTokenTail := "https://github.com/owner/repo/blob/main/paper.pdf?token=abc&plain=1"
	blobTailURL, _, blobTailOK := fileCompanionRemoteFileTarget(blobTokenTail)
	if !blobTailOK || blobTailURL != "https://github.com/owner/repo/raw/main/paper.pdf?token=abc" {
		t.Fatalf("blob token tail target=%q ok=%v", blobTailURL, blobTailOK)
	}
}

func TestFileCompanionRemoteFileTargetKeepsDirectAndReleaseURLs(t *testing.T) {
	signed := "https://CDN.Example.com/files/paper.pdf?X-Amz-Signature=abc#page=2"
	got, name, ok := fileCompanionRemoteFileTarget(signed)
	if !ok || name != "paper.pdf" || got != "https://cdn.example.com/files/paper.pdf?X-Amz-Signature=abc" {
		t.Fatalf("signed target=%q name=%q ok=%v", got, name, ok)
	}
	release := "https://github.com/owner/repo/releases/download/v1.0/paper.pdf"
	got, name, ok = fileCompanionRemoteFileTarget(release)
	if !ok || got != release || name != "paper.pdf" {
		t.Fatalf("release target=%q name=%q ok=%v", got, name, ok)
	}
	lab := "https://gitlab.com/group/sub/proj/-/blob/main/dir/note.docx"
	got, name, ok = fileCompanionRemoteFileTarget(lab)
	if !ok || name != "note.docx" || got != "https://gitlab.com/group/sub/proj/-/raw/main/dir/note.docx" {
		t.Fatalf("gitlab target=%q name=%q ok=%v", got, name, ok)
	}
	wwwLab := "https://www.gitlab.com/group/proj/-/blob/main/note.docx?ref_type=heads"
	got, name, ok = fileCompanionRemoteFileTarget(wwwLab)
	if !ok || name != "note.docx" || got != "https://gitlab.com/group/proj/-/raw/main/note.docx?ref_type=heads" {
		t.Fatalf("www gitlab target=%q name=%q ok=%v", got, name, ok)
	}
	hosted := "http://GitLab.Example.com:8443/group/proj/-/blob/main/note.docx?ref_type=heads"
	got, name, ok = fileCompanionRemoteFileTarget(hosted)
	if !ok || name != "note.docx" || got != "http://gitlab.example.com:8443/group/proj/-/raw/main/note.docx?ref_type=heads" {
		t.Fatalf("hosted gitlab target=%q name=%q ok=%v", got, name, ok)
	}
	nested := "https://example.com/files/dir%2Fpaper.pdf"
	got, name, ok = fileCompanionRemoteFileTarget(nested)
	if !ok || name != "paper.pdf" || got != nested {
		t.Fatalf("encoded slash target=%q name=%q ok=%v", got, name, ok)
	}
}

func TestFileCompanionRemoteFileTargetLeavesPagesAlone(t *testing.T) {
	for _, raw := range []string{
		"",
		"2510.16079",
		"https://arxiv.org/pdf/2510.16079.pdf",
		"https://www.youtube.com/watch?v=abc",
		"https://example.com/article",
		"https://example.com/page.html",
		"https://github.com/anthropics/formal-math",
		"https://github.com/anthropics/formal-math/blob/main/README",
		"file:///C:/papers/a.pdf",
		"not a url",
	} {
		if _, _, ok := fileCompanionRemoteFileTarget(raw); ok {
			t.Fatalf("%q was treated as a file", raw)
		}
	}
}

func TestFileCompanionOpenRemoteFileDownloadsGitHubBlobAndReuses(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })

	const in = "https://github.com/anthropics/formal-math/blob/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf"
	const wantURL = "https://github.com/anthropics/formal-math/raw/main/lattices/papers/01-quasi-polynomial-quantum-algorithms.pdf"
	hits := 0
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		hits++
		if rawURL != wantURL {
			t.Fatalf("fetch url=%q", rawURL)
		}
		if !opts.PublicNetworkOnly || !opts.DocumentDownload || opts.HubDownload != nil || opts.SavePath == "" {
			t.Fatalf("opts=%+v", opts)
		}
		if opts.MaxBytes != maxWebFetchDownloadBytes || opts.TimeoutS != arxivDownloadTimeoutS {
			t.Fatalf("document limits max=%d timeout=%d", opts.MaxBytes, opts.TimeoutS)
		}
		body := []byte("%PDF-1.4\n% paper\n")
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/pdf", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })

	prevProbe := companionRemoteFileProbeHook
	companionRemoteFileProbeHook = func(string, int64) bool { return true }
	t.Cleanup(func() { companionRemoteFileProbeHook = prevProbe })

	app := &App{}
	got, err := app.FileCompanionOpenRemoteFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "01-quasi-polynomial-quantum-algorithms.pdf" {
		t.Fatalf("path=%q", got)
	}
	onDisk, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !fileIsPDF(got) || !strings.Contains(string(onDisk), "paper") {
		t.Fatalf("body=%q", onDisk)
	}
	opened, err := app.FileCompanionOpenReference(wantURL)
	if err != nil {
		t.Fatal(err)
	}
	if opened.Kind != "file" || opened.Path != got || hits != 1 {
		t.Fatalf("opened=%+v hits=%d", opened, hits)
	}
}

func TestFileCompanionOpenRemoteFileRejectsAnHTMLPage(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		body := []byte("<!DOCTYPE html><html><body>blob</body></html>")
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "text/html; charset=utf-8", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })

	_, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/files/paper.pdf")
	if err == nil || err.Error() != "下载失败：这个地址打开的是网页，不是文件" {
		t.Fatalf("err=%v", err)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, entry := range entries {
		walk := filepath.Join(dir, entry.Name())
		filepath.Walk(walk, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && !strings.HasSuffix(path, ".part") {
				t.Fatalf("left %s", path)
			}
			return nil
		})
	}
}

func TestFileCompanionOpenRemoteFileReportsMissingAndPrivate(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		return nil, errors.New(`Get "https://example.com/missing.pdf": 404 Not Found`)
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })

	_, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/missing.pdf")
	if err == nil || err.Error() != "下载失败：找不到这个文件（404）" {
		t.Fatalf("err=%v", err)
	}
	called := false
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		called = true
		return nil, errors.New("should not fetch")
	}
	_, err = (&App{}).FileCompanionOpenRemoteFile("http://127.0.0.1/secret.pdf")
	if err == nil || err.Error() != "这个地址不能下载" || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
	_, err = (&App{}).FileCompanionOpenRemoteFile("https://example.com/page")
	if err == nil || err.Error() != "请填写文件链接" {
		t.Fatalf("err=%v", err)
	}
}

func TestFileCompanionOpenRemoteFileAcceptsDocx(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		body := []byte{'P', 'K', 3, 4, 0, 1, 2}
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/octet-stream", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	got, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/brief.DOCX")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "brief.DOCX" {
		t.Fatalf("path=%q", got)
	}
}

func TestFileCompanionRemoteFileNameKeepsWholeRunes(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		body := []byte("%PDF-1.4\n% paper\n")
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/pdf", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })

	name := strings.Repeat("论", 80) + ".pdf"
	got, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/docs/" + url.PathEscape(name))
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(got)
	if !utf8.ValidString(base) || len(base) > 180 || !strings.HasSuffix(base, ".pdf") {
		t.Fatalf("name=%q bytes=%d", base, len(base))
	}
	stem := strings.TrimSuffix(base, ".pdf")
	for _, r := range stem {
		if r != '论' {
			t.Fatalf("split a rune in %q", base)
		}
	}
}

func TestFileCompanionRemoteReuseDecision(t *testing.T) {
	if !companionRemoteReuseDecision(200, 10, 10, nil) {
		t.Fatal("matching length should reuse")
	}
	if companionRemoteReuseDecision(200, 11, 10, nil) {
		t.Fatal("changed length should download")
	}
	if companionRemoteReuseDecision(200, -1, 10, nil) {
		t.Fatal("unknown length should download")
	}
	if companionRemoteReuseDecision(404, 0, 10, nil) || companionRemoteReuseDecision(410, 0, 10, nil) {
		t.Fatal("HEAD 404 or 410 must download; it is not proof the file is gone")
	}
	if !companionRemoteReuseDecision(403, 0, 10, nil) {
		t.Fatal("a refusal should keep the cached copy")
	}
	if companionRemoteReuseDecision(405, 0, 10, nil) {
		t.Fatal("a host without HEAD should download")
	}
	if !companionRemoteReuseDecision(0, 0, 10, errors.New("dial")) {
		t.Fatal("a transport error should keep the cached copy")
	}
}

func TestFileCompanionOpenRemoteFileReplacesAChangedFile(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	body := []byte("%PDF-1.4\n% one\n")
	hits := 0
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		hits++
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/pdf", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	prevProbe := companionRemoteFileProbeHook
	companionRemoteFileProbeHook = func(string, int64) bool { return false }
	t.Cleanup(func() { companionRemoteFileProbeHook = prevProbe })

	const raw = "https://example.com/files/paper.pdf"
	first, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	body = []byte("%PDF-1.4\n% two-two\n")
	second, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	if second != first || hits != 2 {
		t.Fatalf("path %q -> %q hits=%d", first, second, hits)
	}
	onDisk, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "two-two") {
		t.Fatalf("body=%q", onDisk)
	}
}

func TestFileCompanionOpenRemoteFileDropsAMissingCachedFile(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	hits := 0
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		hits++
		if hits > 1 {
			return nil, errors.New(`Get "https://example.com/files/paper.pdf": 404 Not Found`)
		}
		if err := os.WriteFile(opts.SavePath, []byte("%PDF-1.4\n% one\n"), 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/pdf", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	prevProbe := companionRemoteFileProbeHook
	companionRemoteFileProbeHook = func(string, int64) bool { return false }
	t.Cleanup(func() { companionRemoteFileProbeHook = prevProbe })

	const raw = "https://example.com/files/paper.pdf"
	first, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&App{}).FileCompanionOpenRemoteFile(raw)
	if err == nil || err.Error() != "下载失败：找不到这个文件（404）" || hits != 2 {
		t.Fatalf("err=%v hits=%d", err, hits)
	}
	if _, statErr := os.Stat(first); !os.IsNotExist(statErr) {
		t.Fatalf("cached file remained: %v", statErr)
	}
}

func TestFileCompanionOpenRemoteFileKeepsTheCopyWhenTheRecheckFails(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	hits := 0
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		hits++
		if hits > 1 {
			return nil, errors.New(`Get "https://example.com/files/paper.pdf": context deadline exceeded`)
		}
		if err := os.WriteFile(opts.SavePath, []byte("%PDF-1.4\n% one\n"), 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "application/pdf", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	prevProbe := companionRemoteFileProbeHook
	companionRemoteFileProbeHook = func(string, int64) bool { return false }
	t.Cleanup(func() { companionRemoteFileProbeHook = prevProbe })

	const raw = "https://example.com/files/paper.pdf"
	first, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil || second != first || hits != 2 {
		t.Fatalf("second=%q err=%v hits=%d", second, err, hits)
	}
	onDisk, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "one") {
		t.Fatalf("body=%q", onDisk)
	}
}

func TestFileCompanionOpenRemoteFileKeepsTheCopyWhenTheNewBodyIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	hits := 0
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		hits++
		body := []byte("%PDF-1.4\n% one\n")
		if hits > 1 {
			body = []byte("<!DOCTYPE html><html><body>%PDF-1.4</body></html>")
		}
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		kind := "application/pdf"
		if hits > 1 {
			kind = "text/html; charset=utf-8"
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: kind, SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	prevProbe := companionRemoteFileProbeHook
	companionRemoteFileProbeHook = func(string, int64) bool { return false }
	t.Cleanup(func() { companionRemoteFileProbeHook = prevProbe })

	const raw = "https://example.com/files/paper.pdf"
	first, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	second, err := (&App{}).FileCompanionOpenRemoteFile(raw)
	if err != nil || second != first || hits != 2 {
		t.Fatalf("second=%q err=%v hits=%d", second, err, hits)
	}
	onDisk, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "one") || strings.Contains(string(onDisk), "<html>") {
		t.Fatalf("body=%q", onDisk)
	}
	filepath.Walk(dir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr == nil && info != nil && !info.IsDir() && path != second {
			t.Fatalf("left %s", path)
		}
		return nil
	})
}

func TestFileCompanionOpenRemoteFileRejectsHTMLThatMentionsPDF(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		body := []byte("<!DOCTYPE html><html><body>%PDF-1.7 not a file</body></html>")
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "text/html", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	_, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/files/paper.pdf")
	if err == nil || err.Error() != "下载失败：这个地址打开的是网页，不是文件" {
		t.Fatalf("err=%v", err)
	}
}

func TestFileCompanionOpenRemoteFileRejectsAGitLFSPointer(t *testing.T) {
	dir := t.TempDir()
	prevDir := arxivPaperDirHook
	arxivPaperDirHook = func() (string, error) { return dir, nil }
	t.Cleanup(func() { arxivPaperDirHook = prevDir })
	prevFetch := paperFetchHook
	paperFetchHook = func(ctx context.Context, rawURL string, opts *websearch.FetchOptions) (*websearch.FetchResult, error) {
		body := []byte("version https://git-lfs.github.com/spec/v1\noid sha256:aa\nsize 4\n")
		if err := os.WriteFile(opts.SavePath, body, 0o644); err != nil {
			return nil, err
		}
		return &websearch.FetchResult{URL: rawURL, ContentType: "text/plain", SavedTo: opts.SavePath}, nil
	}
	t.Cleanup(func() { paperFetchHook = prevFetch })
	_, err := (&App{}).FileCompanionOpenRemoteFile("https://example.com/notes.md")
	if err == nil || err.Error() != "下载失败：没有拿到文件" {
		t.Fatalf("err=%v", err)
	}
}
