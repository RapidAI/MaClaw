package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// Connect mode is the session-less variant of the ssh adapter: it must
// publish exactly when there is no runtime binding and no live session, so a
// turn that needs to open a connection always has a provider to plan or
// petition against.
// A dial that was refused for credentials is an executed attempt: it
// must not be reported as arguments_rejected, which would invite the
// model to re-issue the same password. Argument problems stay unexecuted
// so a corrected retry within the turn still works.
func TestSemanticSSHConnectDialFailureClassifiesAuthAsExecuted(t *testing.T) {
	auth := semanticSSHConnectDialFailure("SSH 连接失败: acquire ssh connection: ssh dial znsoft@192.168.1.201:22: ssh handshake to 192.168.1.201:22: ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain")
	if !strings.HasPrefix(auth, "[system rejected] trusted_ssh_auth_failed") {
		t.Fatalf("auth dial failure = %q, want executed trusted_ssh_auth_failed", auth)
	}
	if tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: auth}) {
		t.Fatalf("auth dial failure must consume the grant: %q", auth)
	}
	for _, authText := range []string{
		"SSH 连接失败: ssh dial znsoft@192.168.1.201:22: ssh handshake to 192.168.1.201:22: ssh: handshake failed",
		"SSH 连接失败: ssh dial znsoft@192.168.1.201:22: ssh: handshake failed: ssh: Permission denied (password)",
		"SSH 连接失败: ssh reconnect znsoft@192.168.1.201:22: ssh: handshake failed: ssh: unable to authenticate",
	} {
		if got := semanticSSHConnectDialFailure(authText); !strings.HasPrefix(got, "[system rejected] trusted_ssh_auth_failed") {
			t.Fatalf("auth dial failure %q = %q, want executed trusted_ssh_auth_failed", authText, got)
		}
	}
	for _, unexecuted := range []string{
		"错误: connect 需要 host 和 user 参数（或通过 label 引用已配置主机）",
		"SSH 连接失败: dial tcp 127.0.0.1:1: connect: connection refused",
	} {
		got := semanticSSHConnectDialFailure(unexecuted)
		if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
			t.Fatalf("dial failure %q = %q, want unexecuted arguments_rejected", unexecuted, got)
		}
	}
}

func TestCompactSSHPtyOutputDropsPaddingAndANSI(t *testing.T) {
	raw := "\x1b[?2004l\r=== UPTIME ===\n 03:35:30 up 18 min\n" +
		"tcp   LISTEN 0      511          0.0.0.0:80         0.0.0.0:*    users:((\"nginx\",pid=969,fd=21))                                                                                             \n" +
		"\x1b]0;root@racknerd: ~\x07root@racknerd:~#"
	got := compactSSHPtyOutput(raw)
	if strings.Contains(got, "\x1b") {
		t.Fatalf("ANSI left in output: %q", got)
	}
	var listen string
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "nginx") {
			listen = line
		}
	}
	if listen == "" || strings.HasSuffix(listen, " ") {
		t.Fatalf("trailing PTY padding left in place: %q", got)
	}
	if !strings.Contains(listen, "tcp   LISTEN") {
		t.Fatalf("column spacing inside the line was collapsed: %q", listen)
	}
	if !strings.Contains(got, "UPTIME") || !strings.Contains(got, "root@racknerd:~#") {
		t.Fatalf("metrics were removed: %q", got)
	}
}

func TestStripLeadingCommandEchoKeepsCommandOutput(t *testing.T) {
	command := `echo "=== UPTIME ==="; uptime; echo "=== DISK ==="; df -h /`
	echo := command
	if len(echo) > 40 {
		echo = command[:40] + "\n" + command[40:]
	}
	output := echo + "\n=== UPTIME ===\n 18 min\n=== DISK ===\n/dev/vda2 52%\nroot@host:~#"
	got := stripLeadingCommandEcho(output, command)
	if strings.Contains(got, `echo "=== UPTIME ==="`) {
		t.Fatalf("command echo still present: %q", got)
	}
	if !strings.Contains(got, "=== UPTIME ===") || !strings.Contains(got, "52%") || !strings.Contains(got, "root@host:~#") {
		t.Fatalf("command output was removed: %q", got)
	}

	prompted := "root@racknerd:~# " + command + "\nup 18 min\nroot@racknerd:~#"
	got = stripLeadingCommandEcho(prompted, command)
	if strings.Contains(got, "echo ") || !strings.Contains(got, "up 18 min") {
		t.Fatalf("prompted echo strip = %q", got)
	}

	plain := "up 18 min\nroot@host:~#"
	if stripLeadingCommandEcho(plain, command) != plain {
		t.Fatal("output that is not an echo must stay unchanged")
	}
}

func TestSSHConnectResultForFollowUpCommandDropsLoginPreview(t *testing.T) {
	raw := "SSH 连接成功\n会话 ID: ssh_1\n主机: root@api2.maclaw.top:22\n状态: running\n\n--- 初始输出 ---\n" +
		strings.Repeat("MOTD line\n", 40) + "root@host:~# for f in /tmp/maclaw_bg_*.pid; do echo MACLAW_ORPHAN; done\n"
	got := sshConnectResultForFollowUpCommand(raw)
	if strings.Contains(got, "初始输出") || strings.Contains(got, "MOTD") || strings.Contains(got, "MACLAW_ORPHAN") {
		t.Fatalf("login preview still attached: %q", got)
	}
	if !strings.Contains(got, "SSH 连接成功") || !strings.Contains(got, "ssh_1") {
		t.Fatalf("session header was removed: %q", got)
	}
	reused := "复用已有 SSH 会话\n会话 ID: ssh_1\n主机: root@api2:22\n状态: running\n\n最近输出: root@host:~# "
	if got := sshConnectResultForFollowUpCommand(reused); strings.Contains(got, "最近输出") || !strings.Contains(got, "ssh_1") {
		t.Fatalf("reused session preview = %q", got)
	}
	reconnected := "复用已有 SSH 会话（已自动重连）\n会话 ID: ssh_1\n主机: root@api2:22\n状态: running\n\n--- 重连后输出 ---\n" +
		strings.Repeat("MOTD line\n", 10)
	if got := sshConnectResultForFollowUpCommand(reconnected); strings.Contains(got, "重连后输出") || strings.Contains(got, "MOTD") || !strings.Contains(got, "ssh_1") {
		t.Fatalf("reconnect preview = %q", got)
	}
}

func TestSSHConnectResultDropsTheLegacyCloseHint(t *testing.T) {
	banner := "复用已有 SSH 会话\n会话 ID: ssh_1\n主机: root@h:22\n状态: running" + semanticSSHLegacyReuseHint
	got := semanticSSHGovernedConnectResult(banner)
	if strings.Contains(got, "action=close") || strings.Contains(got, "force_new") || !strings.Contains(got, "会话 ID: ssh_1") {
		t.Fatalf("governed banner = %q", got)
	}
	withOutput := "复用已有 SSH 会话\n会话 ID: ssh_1\n主机: root@h:22\n状态: running\n\n最近输出: hi" + semanticSSHLegacyReuseHint
	got = semanticSSHGovernedConnectResult(withOutput)
	if strings.Contains(got, "action=close") || strings.Contains(got, "force_new") || !strings.Contains(got, "最近输出: hi") || !strings.Contains(got, "ssh_1") {
		t.Fatalf("governed banner with output = %q", got)
	}
	followed := semanticSSHConnectCommandFollowUp(banner, "uptime ok")
	if strings.Contains(followed, "action=close") || strings.Contains(followed, "force_new") || !strings.Contains(followed, "ssh_1") || !strings.Contains(followed, "uptime ok") {
		t.Fatalf("follow-up = %q", followed)
	}
}

func TestSemanticSSHConnectDownloadResultLeadsWithTheCopy(t *testing.T) {
	connect := "SSH 连接成功\n会话 ID: ssh_1\n主机: gpu84\n状态: running\n\n--- 初始输出 ---\nMOTD"
	fail := "下载失败: stat remote /home/gpu84/out/a.pdf: no such file\nremote_path=/home/gpu84/out/a.pdf\nlocal_path=D:\\out\\a.pdf"
	got := semanticSSHConnectDownloadResult(connect, fail)
	if !strings.HasPrefix(got, "下载失败:") {
		t.Fatalf("copy failure must own the first line: %q", got)
	}
	if !strings.Contains(got, "ssh_1") || strings.Contains(got, "MOTD") {
		t.Fatalf("session id must remain and the login preview must not: %q", got)
	}
	ok := semanticSSHConnectDownloadResult(connect, "下载完成:\nremote_path=/a\nlocal_path=D:\\a\nlocal_bytes=1 sha256=ab")
	if !strings.HasPrefix(ok, "下载完成:") || !strings.Contains(ok, "会话 ID: ssh_1") {
		t.Fatalf("copy success must stay ahead of the session header: %q", ok)
	}
}

func TestSSHConnectFollowUpCommandOutcomeLeads(t *testing.T) {
	connect := "SSH 连接成功\n会话 ID: ssh_1\n主机: gpu84\n状态: running\n\n--- 初始输出 ---\nMOTD"
	timeout := semanticSSHConnectCommandFollowUp(connect, trustedSSHCommandResult("", errors.New("trusted_ssh_timeout"), time.Minute))
	if !semanticSelectionFailed(timeout) || semanticSelectionOutcomeUnknown(timeout) {
		t.Fatalf("timeout must be a settled failure, got %q", timeout)
	}
	if strings.HasPrefix(timeout, "SSH 连接成功") || !strings.Contains(timeout, "ssh_1") || strings.Contains(timeout, "MOTD") {
		t.Fatalf("timeout outcome = %q", timeout)
	}
	reconnected := "复用已有 SSH 会话（已自动重连）\n会话 ID: ssh_1\n主机: gpu84\n状态: running\n\n--- 重连后输出 ---\nMOTD"
	lost := semanticSSHConnectCommandFollowUp(reconnected, trustedSSHCommandResult("", errors.New("trusted_ssh_outcome_unobserved"), time.Minute))
	if !semanticSelectionOutcomeUnknown(lost) || semanticSelectionFailed(lost) {
		t.Fatalf("lost session must stay unknown, got %q", lost)
	}
	if strings.Contains(lost, "MOTD") || strings.Contains(lost, "重连后输出") || !strings.Contains(lost, "ssh_1") {
		t.Fatalf("lost session hid the id behind the reconnect preview: %q", lost)
	}
	for _, sample := range []string{
		"payload [voice_base64:aaaa]",
		"saved [file_base64:bbbb]",
	} {
		hidden := semanticSSHConnectCommandFollowUp(connect, trustedSSHCommandResult(sample, nil, time.Minute))
		if !semanticSelectionOutcomeUnknown(hidden) || semanticSelectionFailed(hidden) || strings.Contains(hidden, "MOTD") || strings.Contains(hidden, sample) {
			t.Fatalf("projected output %q = %q", sample, hidden)
		}
		if !strings.Contains(hidden, "ssh_1") {
			t.Fatalf("projected output dropped the session id: %q", hidden)
		}
	}
	// Remote logs often mention reconnecting or auto-retry; stdout must not be
	// mistaken for an unknown transport outcome or block later SSH commands.
	for _, logLine := range []string{
		"nginx: reconnecting to upstream",
		"botnode: hub ws auto-retry enabled",
	} {
		res := semanticSSHConnectCommandFollowUp(connect, trustedSSHCommandResult(logLine, nil, time.Minute))
		if semanticSelectionFailed(res) || semanticSelectionOutcomeUnknown(res) {
			t.Fatalf("log output %q must stay a normal result, got %q", logLine, res)
		}
		if !strings.Contains(res, logLine) || !strings.Contains(res, "ssh_1") {
			t.Fatalf("log output %q dropped text or session id: %q", logLine, res)
		}
	}
	ok := semanticSSHConnectCommandFollowUp(connect, trustedSSHCommandResult("up 18 min", nil, time.Minute))
	if semanticSelectionFailed(ok) || semanticSelectionOutcomeUnknown(ok) || !strings.HasPrefix(ok, "SSH 连接成功") {
		t.Fatalf("normal follow-up = %q", ok)
	}
	if !strings.Contains(ok, "ssh_1") || !strings.Contains(ok, "up 18 min") || strings.Contains(ok, "MOTD") || !strings.Contains(ok, toolresult.CommandOutputMarker) {
		t.Fatalf("normal follow-up dropped the command or kept the login preview: %q", ok)
	}
}

func TestSemanticTrustedSSHConnectPublishedGate(t *testing.T) {
	if semanticTrustedSSHConnectPublished(nil, "") {
		t.Fatal("nil handler must not publish connect mode")
	}
	h := &IMMessageHandler{registry: NewToolRegistry()}
	if !semanticTrustedSSHConnectPublished(h, "") {
		t.Fatal("session-less handler without runtime binding must publish connect mode")
	}
	if semanticTrustedSSHPublished(h, "") {
		t.Fatal("same handler must not publish exec mode without a bound session")
	}
	h.semanticTrustedSSH = func(string, string) (string, error) { return "", nil }
	if semanticTrustedSSHConnectPublished(h, "") {
		t.Fatal("runtime-bound handler must not publish connect mode")
	}
	if !semanticTrustedSSHPublished(h, "") {
		t.Fatal("runtime-bound handler must publish exec mode")
	}
}

func TestSemanticSSHSchemaModeDetection(t *testing.T) {
	if semanticSSHSchemaIsConnectMode(semanticTrustedSSHInvocationSchema()) {
		t.Fatal("exec schema must not be detected as connect mode")
	}
	if !semanticSSHSchemaIsConnectMode(semanticTrustedSSHConnectSchema()) {
		t.Fatal("connect schema must be detected as connect mode")
	}
	if semanticSSHSchemaIsConnectMode(nil) {
		t.Fatal("nil schema must report exec mode (wash stays conservative)")
	}
	if semanticSSHSchemaMode(semanticTrustedSSHSelectSchema(nil)) != "select" {
		t.Fatal("select schema must keep session_id and host together")
	}
	if semanticSSHSchemaIsConnectMode(semanticTrustedSSHSelectSchema([]string{"ssh_1", "ssh_2"})) {
		t.Fatal("select schema must not use the connect wash")
	}
}

func TestSemanticSSHDownloadReceiptAndLocalDestination(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(filePath, []byte("gpu84-report"), 0o600); err != nil {
		t.Fatal(err)
	}
	receipt := semanticSSHDownloadReceipt("/home/gpu84/out/report.pdf", filePath, "1 个文件, 12 B, 耗时 1ms (12 B/s)")
	if !strings.HasPrefix(receipt, "下载完成:\n") || !strings.Contains(receipt, "local_bytes=12") || !strings.Contains(receipt, "sha256=") {
		t.Fatalf("receipt = %s", receipt)
	}
	if mismatch := semanticSSHDownloadReceiptBytes("/home/gpu84/out/report.pdf", filePath, "1 个文件, 12 B", 11); !strings.HasPrefix(mismatch, "下载失败:") || strings.Contains(mismatch, "sha256=") {
		t.Fatalf("size mismatch must not look complete: %s", mismatch)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	copied := &remote.SFTPTransferResult{
		Files: 1, Bytes: 12,
		Written: []remote.SFTPWrittenFile{{Path: filePath, Bytes: 12}},
	}
	sum := semanticSSHDownloadReceiptTransfer("/home/gpu84/out", dir, copied)
	if !strings.HasPrefix(sum, "下载完成:\n") || !strings.Contains(sum, "file=report.pdf") || !strings.Contains(sum, "sha256=") {
		t.Fatalf("directory receipt must hash the files this transfer wrote: %s", sum)
	}
	if strings.Contains(sum, "notes.txt") || strings.Contains(sum, "\nlocal_bytes=") {
		t.Fatalf("files already in the folder are not part of this copy: %s", sum)
	}
	short := &remote.SFTPTransferResult{
		Files: 1, Bytes: 1,
		Written: []remote.SFTPWrittenFile{{Path: filePath, Bytes: 12}},
	}
	if got := semanticSSHDownloadReceiptTransfer("/home/gpu84/out", dir, short); !strings.HasPrefix(got, "下载失败:") {
		t.Fatalf("written bytes must match the transfer: %s", got)
	}
	dest := semanticSSHLocalDestination("/home/gpu84/out/report.pdf", dir)
	if dest != filepath.Join(dir, "report.pdf") {
		t.Fatalf("directory destination = %s", dest)
	}
	missingDir := filepath.Join(dir, "newdir") + string(os.PathSeparator)
	resolved, err := (*IMMessageHandler)(nil).resolveTrustedSSHLocalPath("user-1", missingDir)
	if err != nil {
		t.Fatal(err)
	}
	if dest = semanticSSHLocalDestination("/home/gpu84/out/report.pdf", resolved); dest != filepath.Join(dir, "newdir", "report.pdf") {
		t.Fatalf("trailing separator on a new directory = %s", dest)
	}
	explicit := filepath.Join(dir, "newdir", "other.pdf")
	resolved, err = (*IMMessageHandler)(nil).resolveTrustedSSHLocalPath("user-1", explicit)
	if err != nil {
		t.Fatal(err)
	}
	if dest = semanticSSHLocalDestination("/home/gpu84/out/report.pdf", resolved); dest != explicit {
		t.Fatalf("explicit file destination changed: %s", dest)
	}
	cleanedRemote, err := semanticSSHRemotePath("/home/gpu84/out/../out/report.pdf")
	if err != nil || cleanedRemote != "/home/gpu84/out/report.pdf" {
		t.Fatalf("remote path = %q err=%v", cleanedRemote, err)
	}
	if _, rootErr := semanticSSHRemotePath("/"); rootErr == nil {
		t.Fatal("the remote filesystem root is not a document copy")
	}
	homeFile, err := semanticSSHRemotePath("~/out/../out/report.pdf")
	if err != nil || homeFile != "~/out/report.pdf" {
		t.Fatalf("login-home path = %q err=%v", homeFile, err)
	}
	// path.Clean("~/foo/../../etc/passwd") drops the tilde. The copy must keep
	// it so expansion resolves ".." against the login home, as scp does.
	escaped, err := semanticSSHRemotePath("~/foo/../../etc/passwd")
	if err != nil || escaped != "~/../etc/passwd" {
		t.Fatalf("home-relative parent = %q err=%v", escaped, err)
	}
	if got, err := semanticSSHRemotePath("~"); err != nil || got != "~" {
		t.Fatalf("login home = %q err=%v", got, err)
	}
	if _, err := semanticSSHRemotePath("~gpu84/out/a.pdf"); !errors.Is(err, errSemanticSSHRemoteHomeUser) {
		t.Fatalf("~otheruser must be refused before execution: %v", err)
	}
	if dest = semanticSSHLocalDestination("~", dir); dest != dir {
		t.Fatalf("login home must not become a local file named ~: %s", dest)
	}
	if dest = semanticSSHLocalDestination("/home/gpu84", dir); dest != filepath.Join(dir, "gpu84") {
		t.Fatalf("expanded home keeps its directory name: %s", dest)
	}
	partial := filepath.Join(dir, "partial")
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := remote.MarkIncompleteDownload(partial, "/home/gpu84/out", "/data/home/gpu84/out"); err != nil {
		t.Fatal(err)
	}
	if dest = semanticSSHLocalDestination("/home/gpu84/out", partial); dest != partial {
		t.Fatalf("unfinished directory copy must keep the same folder: %s", dest)
	}
	if dest = semanticSSHLocalDestination("/data/home/gpu84/out", partial+string(os.PathSeparator)); dest != partial {
		t.Fatalf("resolved directory must keep the same folder: %s", dest)
	}
	if dest = semanticSSHLocalDestination("/data/out/report.pdf", partial+string(os.PathSeparator)); dest != filepath.Join(partial, "report.pdf") {
		t.Fatalf("another file still lands inside the unfinished folder: %s", dest)
	}
	props, _ := semanticTrustedSSHInvocationSchema()["properties"].(map[string]interface{})
	if _, ok := props["remote_path"]; !ok {
		t.Fatal("exec schema must publish remote_path")
	}
	if _, ok := props["local_path"]; !ok {
		t.Fatal("exec schema must publish local_path")
	}
	connectProps, _ := semanticTrustedSSHConnectSchema()["properties"].(map[string]interface{})
	if _, ok := connectProps["remote_path"]; !ok || connectProps["host"] == nil {
		t.Fatal("connect schema must publish host and remote_path together")
	}
}

func TestSemanticTrustedSSHTimeoutBudget(t *testing.T) {
	command, timeout, remotePath, localPath, err := semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command": "apt-get upgrade -y",
	})
	if err != nil || command != "apt-get upgrade -y" || timeout != semanticTrustedSSHCommandTimeout || remotePath != "" || localPath != "" {
		t.Fatalf("default wait = %s err=%v command=%q remote=%q local=%q", timeout, err, command, remotePath, localPath)
	}
	if semanticTrustedSSHCommandTimeout != semanticTrustedShellMaxTimeout {
		t.Fatalf("remote command lifetime %s must stay the safety cap %s", semanticTrustedSSHCommandTimeout, semanticTrustedShellMaxTimeout)
	}
	_, timeout, _, _, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command":         "sleep 45",
		"timeout_seconds": float64(90),
	})
	if err != nil || timeout != 90*time.Second {
		t.Fatalf("explicit wait = %s err=%v", timeout, err)
	}
	_, timeout, _, _, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command":         "apt-get upgrade -y",
		"timeout_seconds": float64(9999),
	})
	if err != nil || timeout != semanticTrustedShellMaxTimeout {
		t.Fatalf("over-max wait = %s err=%v, want %s", timeout, err, semanticTrustedShellMaxTimeout)
	}
	if _, _, _, _, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command":         "true",
		"timeout_seconds": float64(0),
	}); err == nil {
		t.Fatal("zero timeout must be rejected")
	}
	if _, _, _, _, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command":      "true",
		"wait_seconds": float64(120),
	}); err == nil {
		t.Fatal("wait_seconds must stay rejected")
	}
	_, _, remotePath, localPath, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"remote_path": "/home/gpu84/out/report.pdf",
		"local_path":  `D:\out\report.pdf`,
	})
	if err != nil || remotePath != "/home/gpu84/out/report.pdf" || localPath != `D:\out\report.pdf` {
		t.Fatalf("download shape = remote %q local %q err=%v", remotePath, localPath, err)
	}
	if _, _, _, _, err = semanticTrustedSSHArgsAllowed(map[string]interface{}{
		"command":     "cat /home/gpu84/out/report.pdf",
		"remote_path": "/home/gpu84/out/report.pdf",
		"local_path":  `D:\out\report.pdf`,
	}); err == nil || !strings.Contains(err.Error(), "trusted_ssh_conflicting_fields") {
		t.Fatal("command mixed with a file copy must be rejected")
	}

	authorization, err := tool.NewParameterAuthorization(semanticTrustedSSHInvocationSchema())
	if err != nil {
		t.Fatalf("authorize schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	cb := &sharedAgentLoopCallbacks{semanticSurface: &semanticCallSurface{
		plan:             tool.ToolPlan{ID: "plan-ssh", Selections: []tool.PlannedSelection{selection}},
		parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: semanticTrustedSSHInvocationSchema()},
	}}
	canonical, err := cb.semanticCanonicalArguments(selection, `{"command":"sleep 45","timeout":"90"}`)
	if err != nil {
		t.Fatalf("timeout alias must be admitted: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(canonical.CanonicalJSON, &admitted); err != nil {
		t.Fatalf("canonical json: %v", err)
	}
	if admitted["timeout_seconds"] != float64(90) {
		t.Fatalf("admitted timeout = %#v", admitted)
	}
	if _, err := cb.semanticCanonicalArguments(selection, `{"command":"sleep 45","wait_seconds":120}`); err == nil {
		t.Fatal("wait_seconds must still fail canonicalization")
	}
	if !strings.Contains(remoteSSHTimeoutHint(30*time.Second), "timeout_seconds") {
		t.Fatal("a short wait must tell the model it can raise timeout_seconds")
	}
	if hint := remoteSSHTimeoutHint(0); !strings.Contains(hint, "600") || strings.Contains(hint, "timeout_seconds") {
		t.Fatalf("safety-cap hint = %q", hint)
	}
}

func TestSemanticTrustedSSHConnectArgsValidation(t *testing.T) {
	if _, err := semanticTrustedSSHConnectArgsAllowed(map[string]interface{}{"user": "root"}); err == nil {
		t.Fatal("missing host must be rejected")
	}
	blankUser, err := semanticTrustedSSHConnectArgsAllowed(map[string]interface{}{"host": "h", "user": "  "})
	if err != nil {
		t.Fatalf("blank user is filled from OpenSSH config, got %v", err)
	}
	if _, ok := blankUser["user"]; ok {
		t.Fatal("blank user must be omitted so OpenSSH config can fill it")
	}
	args, err := semanticTrustedSSHConnectArgsAllowed(map[string]interface{}{"host": "h", "user": "root", "password": "x", "port": float64(22)})
	if err != nil {
		t.Fatalf("valid connect args rejected: %v", err)
	}
	if args["host"] != "h" {
		t.Fatalf("connect args must pass through: %#v", args)
	}
}

// The admission-time wash is mode-aware: exec mode strips legacy decoration,
// connect mode must receive host/user/password untouched.
func TestSemanticSSHAdmissionWashRespectsSchemaMode(t *testing.T) {
	selectionFor := func(t *testing.T, schema map[string]interface{}) tool.PlannedSelection {
		t.Helper()
		authorization, err := tool.NewParameterAuthorization(schema)
		if err != nil {
			t.Fatalf("authorize schema: %v", err)
		}
		return tool.PlannedSelection{
			ID:                     "sel-ssh",
			AdapterName:            semanticTrustedSSHAdapter,
			FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
			ParameterAuthorization: authorization,
		}
	}
	surfaceFor := func(t *testing.T, schema map[string]interface{}) (*sharedAgentLoopCallbacks, tool.PlannedSelection) {
		t.Helper()
		selection := selectionFor(t, schema)
		return &sharedAgentLoopCallbacks{semanticSurface: &semanticCallSurface{
			plan:             tool.ToolPlan{ID: "plan-ssh", Selections: []tool.PlannedSelection{selection}},
			parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: schema},
		}}, selection
	}

	execCB, execSelection := surfaceFor(t, semanticTrustedSSHInvocationSchema())
	canonical, err := execCB.semanticCanonicalArguments(execSelection, `{"action":"exec","command":"df -h","session_id":"ssh_root@h:22_1"}`)
	if err != nil {
		t.Fatalf("exec-shaped legacy args must wash clean: %v", err)
	}
	if got := string(canonical.CanonicalJSON); strings.Contains(got, "session_id") {
		t.Fatalf("exec mode must strip session_id: %s", got)
	}

	canonical, err = execCB.semanticCanonicalArguments(execSelection, `{"action":"download","source_path":"/home/gpu84/out/a.pdf","local_path":"D:\\out\\a.pdf","session_id":"ssh_1"}`)
	if err != nil {
		t.Fatalf("download-shaped legacy args must wash clean: %v", err)
	}
	if got := string(canonical.CanonicalJSON); !strings.Contains(got, "/home/gpu84/out/a.pdf") || strings.Contains(got, "source_path") || strings.Contains(got, "session_id") {
		t.Fatalf("exec mode must admit the file copy and drop source_path: %s", got)
	}

	connectCB, connectSelection := surfaceFor(t, semanticTrustedSSHConnectSchema())
	canonical, err = connectCB.semanticCanonicalArguments(connectSelection, `{"host":"h","user":"root","password":"s3cret"}`)
	if err != nil {
		t.Fatalf("connect args must be admitted in connect mode: %v", err)
	}
	got := string(canonical.CanonicalJSON)
	if !strings.Contains(got, "s3cret") || !strings.Contains(got, "host") {
		t.Fatalf("connect mode must keep connection fields: %s", got)
	}
}

// The 11:04 production turn: the tree channel 502'd, the verdict stayed
// degraded, and the petition re-plan died on the resolver floor — the model
// answered "SSH 工具不在可用工具列表". A degraded classification carrying an
// ssh signal must now plan the connect surface (provider-bounded), so the
// petition rescue and planned surface both work despite the classifier.
func TestIMSemanticDegradedSSHPlansViaFloorExemption(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	degraded := &intent.ClassificationResult{
		Primary:    intent.LabelUnknown,
		Confidence: 0.30,
		Degraded:   true,
		Reason:     "tree classification unavailable (l2=ssh conf=0.79)",
		Secondary:  []intent.IntentLabel{intent.LabelSSH},
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user", "连接驱网服务器，查看状态", "desktop", "root", "turn", degraded)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("degraded ssh must plan via the floor exemption handled=%v err=%v", handled, err)
	}
	assertPlanHasSSHConnectSelection(t, prepared.plan)
}

// TestSSHAvailabilityIndependentOfClassifierAndSession is the executable
// form of the design invariant learned across the 2026-09-18 production
// incidents: ssh reachability must NEVER depend on classifier health or on
// session state. The semantic migration made availability depend on UIC
// confidence, degradation flags, provider publication, and grant machinery
// all at once while withdrawing the always-on legacy surface — each
// dependency became a separate outage (quota exhaustion, missing connect
// path, resolver-floor refusal, surface-less petition dead-end) and each was
// repaired with one compensating layer. This test pins the four scenarios
// together so a change to any single layer cannot silently void the whole
// guarantee.
func TestSSHAvailabilityIndependentOfClassifierAndSession(t *testing.T) {
	// Scenario 1: confident LabelSSH, no session → managed connect surface
	// (planner gate + connect-mode provider publication).
	t.Run("confident unbound plans connect surface", func(t *testing.T) {
		h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSSH)}
		registerBuiltinTools(h.registry, h)
		defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
			"user-1", "do it", "lansenger", "root-inv-s1", "turn-inv-s1",
			&intent.ClassificationResult{Primary: intent.LabelSSH, Confidence: .98, ToolNames: []string{"ssh"}})
		if err != nil || !handled || surface == nil {
			t.Fatalf("scenario 1 surface handled=%v err=%v", handled, err)
		}
		assertPlanHasSSHConnectSelection(t, surface.plan)
		assertSurfaceRendersSSHConnectSchema(t, defs)
	})

	// Scenario 2: degraded classification that carries an ssh signal → the
	// resolver-floor exemption plans the connect surface anyway.
	t.Run("degraded ssh signal plans via floor exemption", func(t *testing.T) {
		h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSSH)}
		registerBuiltinTools(h.registry, h)
		defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
			"user-1", "连接驱网服务器", "desktop", "root-inv-s2", "turn-inv-s2",
			&intent.ClassificationResult{
				Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true,
				Reason:    "tree classification unavailable (l2=ssh conf=0.79)",
				Secondary: []intent.IntentLabel{intent.LabelSSH},
			})
		if err != nil || !handled || surface == nil {
			t.Fatalf("scenario 2 surface handled=%v err=%v", handled, err)
		}
		assertPlanHasSSHConnectSelection(t, surface.plan)
		assertSurfaceRendersSSHConnectSchema(t, defs)
	})

	// Scenario 3: degraded classification WITHOUT an ssh label → surface-less
	// fallback turn; the model's direct ssh call is rescued by the legacy
	// overlay petition (grant + survives the request rebuild).
	t.Run("surface-less fallback turn rescued by petition", func(t *testing.T) {
		h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSearch)}
		h.semanticTrustedWebSearch = func(userID, query string) (string, error) { return "found: " + query, nil }
		registerBuiltinTools(h.registry, h)
		_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
			"user-1", "连接驱网服务器", "desktop", "root-inv-s3", "turn-inv-s3",
			&intent.ClassificationResult{Primary: intent.LabelUnknown, Confidence: 0.30, Degraded: true, Reason: "tree classification unavailable"})
		if err != nil || handled || surface != nil {
			t.Fatalf("scenario 3 fixture must be surface-less handled=%v err=%v", handled, err)
		}
		cb := &sharedAgentLoopCallbacks{handler: h, platform: "desktop", userText: "连接驱网服务器"}
		granted, message := cb.PetitionToolCall("ssh")
		if !granted || !strings.Contains(message, "action") {
			t.Fatalf("scenario 3 petition granted=%v message=%q", granted, message)
		}
		rebuilt := cb.BuildToolsForModelRequest("连接驱网服务器", 1)
		found := false
		for _, def := range rebuilt {
			if extractToolName(def) == "ssh" {
				found = true
			}
		}
		if !found {
			t.Fatalf("scenario 3 overlay must survive rebuild: %v", agentLoopToolNamesForLog(rebuilt))
		}
	})

	// Scenario 4: routing-miss fallback that keeps the LabelSSH
	// classification (non-degraded) → leftover exposes the builtin legacy ssh
	// tool. This is the pre-migration surface and remains the backstop when
	// neither managed mode can publish (e.g. several ambiguous live sessions).
	t.Run("leftover keeps builtin ssh for non-degraded labelssh miss", func(t *testing.T) {
		h := leftoverSSHCatalogHandler(t)
		ctx := &LoopContext{
			Runtime: RuntimeContext{
				SemanticIntent: &intent.ClassificationResult{
					Primary: intent.LabelSSH, Confidence: 0.95, ToolNames: []string{"ssh"},
				},
				RoutingMissFallback: true,
			},
		}
		set := h.prepareAgentLoopTools("desktop-user", "restart the remote service", ctx, agentLoopPhase{})
		if !toolListContainsName(set.Tools, "ssh") {
			t.Fatalf("scenario 4 leftover must expose builtin ssh, got %v", agentLoopToolNamesForLog(set.Tools))
		}
	})
}

// The definitive regression for the 11:04 production failure: a degraded turn
// whose classification does NOT carry an ssh label (tree 502'd before the
// verdict) starts with a lookup-only surface; the model's direct ssh call
// must be rescued by the petition expansion — which is only possible because
// the re-plan passes the degraded floor exemption and the session-less
// catalog publishes the connect provider.
func TestSemanticToolCallPetitionRescuesDegradedTurnSSH(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSearch)}
	h.semanticTrustedWebSearch = func(userID, query string) (string, error) { return "found: " + query, nil }
	registerBuiltinTools(h.registry, h)
	degraded := &intent.ClassificationResult{
		Primary:    intent.LabelUnknown,
		Confidence: 0.30,
		Degraded:   true,
		Reason:     "tree classification unavailable",
	}
	// A degraded turn without an ssh label is a routing miss: no managed
	// surface at all — exactly the production fallback state at 11:04.
	_, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "连接驱网服务器，查看状态", "desktop", "root-ssh-petition", "turn-ssh-petition", degraded)
	if err != nil || handled || surface != nil {
		t.Fatalf("fixture must be a surface-less fallback turn handled=%v err=%v", handled, err)
	}
	cb := &sharedAgentLoopCallbacks{handler: h, platform: "desktop", userText: "连接驱网服务器，查看状态"}
	granted, message := cb.PetitionToolCall("ssh")
	if !granted || !strings.Contains(message, "ssh") || !strings.Contains(message, "授权") {
		t.Fatalf("surface-less ssh petition must be granted, granted=%v message=%q", granted, message)
	}
	if !strings.Contains(message, "[ssh-rescue:legacy_overlay]") {
		t.Fatalf("rescue message must carry the §B4 layer token: %q", message)
	}
	// The overlay must appear in the callback tool list for the re-issued call.
	found := false
	for _, def := range cb.tools {
		if extractToolName(def) == "ssh" {
			found = true
		}
	}
	if !found {
		t.Fatalf("legacy ssh overlay missing from tools %v", agentLoopToolNamesForLog(cb.tools))
	}
	// The effectful petition budget is spent by the rescue.
	if !cb.semanticEffectfulPetitionConsumed {
		t.Fatal("legacy ssh petition must spend the effectful budget")
	}
	// The successor request rebuilds the tool surface from policy — the
	// overlay must survive that rebuild or the re-issued call is denied again.
	rebuilt := cb.BuildToolsForModelRequest("连接驱网服务器，查看状态", 1)
	found = false
	for _, def := range rebuilt {
		if extractToolName(def) == "ssh" {
			found = true
		}
	}
	if !found {
		t.Fatalf("legacy ssh overlay must survive the request rebuild: %v", agentLoopToolNamesForLog(rebuilt))
	}
	// A second petition in the same turn is denied.
	if again, _ := cb.PetitionToolCall("ssh"); again {
		t.Fatal("second ssh petition must be denied within one turn")
	}
}

// TestDiscoverySSHPetitionWithSeveralLiveSessionsPlansSelect is the
// 2026-12-02 router-root failure: a discovery turn already owns a managed
// surface, and this principal has several live sessions. The catalog publishes
// the select provider, so the petition plans it instead of dying as
// "no governed candidate".
func TestDiscoverySSHPetitionWithSeveralLiveSessionsPlansSelect(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "连上那台机器", discovery)
	cb.userID = "user-several"
	cb.handler.sshCatalogBoundCount = func(string) int { return 2 }
	if mode := semanticSSHCatalogMode(cb.handler, "user-1"); mode != "select" {
		t.Fatalf("catalog mode = %s, want select", mode)
	}
	notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted || strings.Contains(notes, "未装载") || !strings.Contains(notes, "[ssh-rescue:petition_expand]") {
		t.Fatalf("sole ssh did not load the select provider: admitted=%v notes=%q", admitted, notes)
	}
	if strings.Contains(notes, "multi_session") || strings.Contains(notes, "legacy_overlay") {
		t.Fatalf("several sessions must stay on the managed provider: %q", notes)
	}
	if cb.semanticEffectfulPetitionConsumed {
		t.Fatal("discovery must not spend the effectful petition budget")
	}
	next := cb.BuildToolsForModelRequest("连上", 2)
	props := sshToolParameterProperties(t, next)
	if _, ok := props["session_id"]; !ok {
		t.Fatalf("select schema = %v", props)
	}
	if _, ok := props["host"]; !ok {
		t.Fatalf("select schema must admit host: %v", props)
	}
	if _, ok := props["action"]; ok {
		t.Fatalf("select schema must not be the builtin action tool: %v", props)
	}
	if !cb.IsToolAllowed("ssh") {
		t.Fatal("select ssh must be callable")
	}
	if status := semanticToolsSearchStatus(cb, "ssh"); status != "[已在当前工具面]" {
		t.Fatalf("status=%s", status)
	}
	if granted, message := cb.PetitionToolCall("bash"); !granted {
		t.Fatalf("bash after the ssh petition granted=%v message=%q", granted, message)
	}
}

func TestSeveralLiveSessionsPlanSelectSSH(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSSH)}
	registerBuiltinTools(h.registry, h)
	h.sshCatalogBoundCount = func(string) int { return 2 }
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "连上那台机器", "desktop", "root-ssh-select", "turn-ssh-select",
		&intent.ClassificationResult{Primary: intent.LabelSSH, Confidence: .98, ToolNames: []string{"ssh"}},
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("several live sessions must plan select handled=%v err=%v", handled, err)
	}
	found := false
	for _, selection := range surface.plan.Selections {
		if selection.FitProof.MatchedCapability != tool.CapabilityShellExecuteRemoteHost {
			continue
		}
		found = true
		if selection.Provider.ImplementationID != semanticTrustedSSHSelectImplementation {
			t.Fatalf("implementation=%q, want %s", selection.Provider.ImplementationID, semanticTrustedSSHSelectImplementation)
		}
	}
	if !found {
		t.Fatal("plan must include the shell.execute.remote_host selection")
	}
	props := sshToolParameterProperties(t, defs)
	if _, ok := props["session_id"]; !ok || props["host"] == nil {
		t.Fatalf("select schema = %v", props)
	}
	if _, ok := props["action"]; ok {
		t.Fatalf("select schema must not be the builtin action tool: %v", props)
	}
}

func TestSemanticSSHSelectWashKeepsTheNamedSession(t *testing.T) {
	washed, err := semanticSSHInvocationArgsMode(`{"action":"exec","session_id":"ssh_1","command":"uptime"}`, "select")
	if err != nil {
		t.Fatalf("named exec wash: %v", err)
	}
	got := parseWashedArgs(t, washed)
	if got["session_id"] != "ssh_1" || got["command"] != "uptime" {
		t.Fatalf("select wash = %#v", got)
	}
	if _, ok := got["action"]; ok {
		t.Fatalf("action must be dropped: %#v", got)
	}
	washed, err = semanticSSHInvocationArgsMode(`{"action":"connect","host":"192.168.1.1","user":"root","password":"x"}`, "select")
	if err != nil {
		t.Fatalf("select connect wash: %v", err)
	}
	got = parseWashedArgs(t, washed)
	if got["host"] != "192.168.1.1" || got["user"] != "root" || got["password"] != "x" {
		t.Fatalf("select connect wash = %#v", got)
	}
	if _, ok := got["action"]; ok {
		t.Fatalf("action must be dropped: %#v", got)
	}
	if _, err = semanticSSHInvocationArgsMode(`{"session_id":"ssh_1","host":"h","command":"uptime"}`, "select"); err == nil || !strings.Contains(err.Error(), "trusted_ssh_select_conflict") {
		t.Fatalf("both targets must be refused: %v", err)
	}
	if _, err = semanticSSHInvocationArgsMode(`{"command":"uptime"}`, "select"); err == nil || !strings.Contains(err.Error(), "trusted_ssh_select_target_required") {
		t.Fatalf("neither target must be refused: %v", err)
	}
	if _, err = semanticSSHInvocationArgsMode(`{"session_id":"ssh_1"}`, "select"); err == nil || !strings.Contains(err.Error(), "trusted_ssh_call_shape") {
		t.Fatalf("session without a command must be refused: %v", err)
	}
	// The schema lists password because a host call needs it. A session_id
	// call cannot use it, and the exec checker rejects leftover keys after
	// the schema has accepted them. The wash drops them first.
	legacy := `{"session_id":"ssh_1","command":"uptime","password":"x","user":"root","port":22,"force_new":true}`
	washed, err = semanticSSHInvocationArgsMode(legacy, "select")
	if err != nil {
		t.Fatalf("named session with connect decoration: %v", err)
	}
	got = parseWashedArgs(t, washed)
	if got["session_id"] != "ssh_1" || got["command"] != "uptime" {
		t.Fatalf("decoration wash = %#v", got)
	}
	for _, key := range []string{"password", "user", "port", "force_new", "host"} {
		if _, ok := got[key]; ok {
			t.Fatalf("select session call kept %s: %#v", key, got)
		}
	}
	authorization, err := tool.NewParameterAuthorization(semanticTrustedSSHSelectSchema(nil))
	if err != nil {
		t.Fatalf("authorize select schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh-select",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	cb := &sharedAgentLoopCallbacks{semanticSurface: &semanticCallSurface{
		parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: semanticTrustedSSHSelectSchema(nil)},
	}}
	canonical, err := cb.semanticCanonicalArguments(selection, legacy)
	if err != nil {
		t.Fatalf("named session must canonicalize after the wash: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(canonical.CanonicalJSON, &admitted); err != nil {
		t.Fatalf("canonical json: %v", err)
	}
	if admitted["session_id"] != "ssh_1" || admitted["command"] != "uptime" || admitted["password"] != nil {
		t.Fatalf("canonical select args = %#v", admitted)
	}
}

func TestTrustedSSHOwnedSessionRejectsAForeignID(t *testing.T) {
	mine := &remote.SSHManagedSession{ID: "ssh_1", OwnerID: "principal-a"}
	got, err := trustedSSHOwnedSession(mine, true, "principal-a", "ssh_1")
	if err != nil || got != mine {
		t.Fatalf("owned session = %v err=%v", got, err)
	}
	if _, err = trustedSSHOwnedSession(mine, true, "principal-b", "ssh_1"); err == nil || !strings.Contains(err.Error(), "trusted_ssh_session_unavailable") {
		t.Fatalf("foreign session err=%v", err)
	}
	if _, err = trustedSSHOwnedSession(mine, true, "principal-a", "ssh_2"); err == nil {
		t.Fatal("a different id must not resolve")
	}
	if _, err = trustedSSHOwnedSession(nil, false, "principal-a", "ssh_1"); err == nil {
		t.Fatal("a missing session must not resolve")
	}
}

// One live session still publishes the command-only exec adapter. Select
// mode must not replace that path.
func TestDiscoverySSHPetitionWithOneLiveSessionStaysManagedExec(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "连上那台机器", discovery)
	cb.handler.sshCatalogBoundCount = func(string) int { return 1 }
	notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted || strings.Contains(notes, "未装载") || !strings.Contains(notes, "[ssh-rescue:petition_expand]") {
		t.Fatalf("admitted=%v notes=%q", admitted, notes)
	}
	if strings.Contains(notes, "multi_session") || strings.Contains(notes, "legacy_overlay") {
		t.Fatalf("one session must stay on the managed adapter: %q", notes)
	}
	next := cb.BuildToolsForModelRequest("连上", 2)
	props := sshToolParameterProperties(t, next)
	if _, ok := props["command"]; !ok {
		t.Fatalf("exec schema = %v", props)
	}
	if _, ok := props["action"]; ok {
		t.Fatalf("exec schema must not be the builtin action tool: %v", props)
	}
	if _, ok := props["host"]; !ok {
		t.Fatalf("exec schema must keep host for a released session: %v", props)
	}
	for _, definition := range next {
		function, _ := definition["function"].(map[string]interface{})
		if function["name"] != "ssh" {
			continue
		}
		params, _ := function["parameters"].(map[string]interface{})
		if semanticSSHSchemaRequires(params, "host") || semanticSSHSchemaMode(params) != "exec" {
			t.Fatalf("one live session must stay exec, not connect: %v", params)
		}
		description, _ := function["description"].(string)
		if !strings.Contains(description, "released") || strings.Contains(description, "Host is required") {
			t.Fatalf("exec cue = %q", description)
		}
	}
}

func TestSemanticSSHExecWashKeepsHostAfterTheBindingIsReleased(t *testing.T) {
	schema := semanticTrustedSSHInvocationSchema()
	if semanticSSHSchemaMode(schema) != "exec" {
		t.Fatal("optional host must stay on the exec wash")
	}
	authorization, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatalf("authorize schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{sshMgr: remote.NewSSHSessionManager(nil)},
		userID:  "principal-a",
		semanticSurface: &semanticCallSurface{
			parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: schema},
		},
	}
	canonical, err := cb.semanticCanonicalArguments(selection, `{"action":"connect","host":"192.168.1.1","user":"root","password":"x","command":"uptime","force_new":true,"session_id":"ssh_old"}`)
	if err != nil {
		t.Fatalf("released binding must admit host: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(canonical.CanonicalJSON, &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted["host"] != "192.168.1.1" || admitted["user"] != "root" || admitted["command"] != "uptime" || admitted["password"] != "x" {
		t.Fatalf("released connect fields = %#v", admitted)
	}
	for _, key := range []string{"action", "force_new", "session_id"} {
		if _, ok := admitted[key]; ok {
			t.Fatalf("released call kept %s: %#v", key, admitted)
		}
	}
	if _, err := cb.semanticCanonicalArguments(selection, `{"action":"connect"}`); err == nil || !strings.Contains(err.Error(), "trusted_ssh_connect_host_required") || strings.Contains(err.Error(), "already_bound") {
		t.Fatalf("connect without host after release = %v", err)
	}

	cb.handler.semanticTrustedSSH = func(string, string) (string, error) { return "", nil }
	bound, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"root","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("bound session must still wash: %v", err)
	}
	if got := string(bound.CanonicalJSON); strings.Contains(got, "host") || strings.Contains(got, "192.168.1.1") || strings.Contains(got, "password") || !strings.Contains(got, "uptime") {
		t.Fatalf("bound exec must strip host: %s", got)
	}
}

// One live session used to swallow every host, so a second machine could
// not be opened until the first was closed. The same endpoint still runs
// on the bound session. A different host, user, or port is a connect
// beside it. A runtime hook has no endpoint and still strips.
func TestSemanticSSHExecWashOpensADifferentEndpoint(t *testing.T) {
	const owner = "principal-a"
	schema := semanticTrustedSSHInvocationSchema()
	authorization, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatalf("authorize schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	newCallbacks := func(alive bool) *sharedAgentLoopCallbacks {
		mgr := remote.NewSSHSessionManager(nil)
		noteHeldSSHSession(mgr, owner, "ssh_root@192.168.1.1:22_1", "192.168.1.1", "root", 22, alive)
		return &sharedAgentLoopCallbacks{
			handler: &IMMessageHandler{sshMgr: mgr},
			userID:  owner,
			semanticSurface: &semanticCallSurface{
				parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: schema},
			},
		}
	}
	cb := newCallbacks(true)
	if got := trustedSSHSingleBoundSession(cb.handler, owner); got == nil || got.ID != "ssh_root@192.168.1.1:22_1" {
		t.Fatalf("live session = %v", got)
	}

	same := []string{
		`{"host":"192.168.1.1","user":"root","password":"x","command":"uptime","action":"connect","force_new":true}`,
		`{"host":"192.168.1.1","command":"uptime"}`,
		`{"host":"[192.168.1.1]","user":"root","command":"uptime"}`,
		`{"host":"192.168.1.1","user":"root","port":22,"command":"uptime"}`,
		`{"command":"uptime"}`,
	}
	for _, raw := range same {
		canonical, err := cb.semanticCanonicalArguments(selection, raw)
		if err != nil {
			t.Fatalf("same endpoint %s: %v", raw, err)
		}
		got := string(canonical.CanonicalJSON)
		if strings.Contains(got, "host") || strings.Contains(got, "192.168.1.1") || strings.Contains(got, "password") || !strings.Contains(got, "uptime") {
			t.Fatalf("same endpoint must stay on the bound session: %s -> %s", raw, got)
		}
	}

	otherHost, err := cb.semanticCanonicalArguments(selection, `{"action":"connect","host":"192.168.1.2","user":"root","password":"x","port":22,"command":"uptime","force_new":true,"session_id":"ssh_old"}`)
	if err != nil {
		t.Fatalf("different host: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(otherHost.CanonicalJSON, &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted["host"] != "192.168.1.2" || admitted["user"] != "root" || admitted["password"] != "x" || admitted["command"] != "uptime" {
		t.Fatalf("different host fields = %#v", admitted)
	}
	if port, ok := admitted["port"].(float64); !ok || int(port) != 22 {
		t.Fatalf("different host port = %#v", admitted["port"])
	}
	for _, key := range []string{"action", "force_new", "session_id"} {
		if _, ok := admitted[key]; ok {
			t.Fatalf("different host kept %s: %#v", key, admitted)
		}
	}
	if sessions := cb.handler.sshMgr.List(); len(sessions) != 1 || sessions[0].ID != "ssh_root@192.168.1.1:22_1" {
		t.Fatalf("the bound session must stay: %#v", sessionIDs(sessions))
	}

	otherUser, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"other","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("different user: %v", err)
	}
	if got := string(otherUser.CanonicalJSON); !strings.Contains(got, `"user":"other"`) || !strings.Contains(got, "192.168.1.1") {
		t.Fatalf("different user must open its own endpoint: %s", got)
	}
	otherPort, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"root","port":2222,"command":"uptime"}`)
	if err != nil {
		t.Fatalf("different port: %v", err)
	}
	if got := string(otherPort.CanonicalJSON); !strings.Contains(got, "2222") || !strings.Contains(got, "192.168.1.1") {
		t.Fatalf("different port must open its own endpoint: %s", got)
	}

	dead := newCallbacks(false)
	if trustedSSHSingleBoundSession(dead.handler, owner) != nil {
		t.Fatal("a dead session must not count as the live binding")
	}
	if trustedSSHRecoverableBoundSession(dead.handler, owner) == nil {
		t.Fatal("a dead session is still this principal's binding")
	}
	kept, err := dead.semanticCanonicalArguments(selection, `{"host":"192.168.1.2","user":"root","command":"uptime"}`)
	if err != nil {
		t.Fatalf("dead binding, different host: %v", err)
	}
	if got := string(kept.CanonicalJSON); !strings.Contains(got, "192.168.1.2") {
		t.Fatalf("a dead binding must not swallow another host: %s", got)
	}
	stripped, err := dead.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"root","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("dead binding, same host: %v", err)
	}
	if got := string(stripped.CanonicalJSON); strings.Contains(got, "host") || strings.Contains(got, "192.168.1.1") || !strings.Contains(got, "uptime") {
		t.Fatalf("the same endpoint on a dead binding stays a re-dial of that session: %s", got)
	}

	cb.handler.semanticTrustedSSH = func(string, string) (string, error) { return "", nil }
	hooked, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.2","user":"root","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("runtime hook: %v", err)
	}
	if got := string(hooked.CanonicalJSON); strings.Contains(got, "host") || strings.Contains(got, "192.168.1.2") || !strings.Contains(got, "uptime") {
		t.Fatalf("a runtime hook has no endpoint to compare and must strip host: %s", got)
	}
}

// Two sessions stay on the exec schema until the next catalog build.
// A host that matches one runs on it. A host that matches none is a
// connect beside them. A call with no host, or a host shared by two
// logins, is refused before execution. A repeated label cannot pull the
// new host back onto the session that owns that label.
func TestSemanticSSHExecWashWithTwoSessionsStaysOnTheMatchedEndpoint(t *testing.T) {
	const owner = "principal-a"
	schema := semanticTrustedSSHInvocationSchema()
	authorization, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatalf("authorize schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, owner, "ssh_root@192.168.1.1:22_1", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(mgr, owner, "ssh_root@192.168.1.2:22_1", "192.168.1.2", "root", 22, true)
	labelHeldSSHSession(mgr, "ssh_root@192.168.1.1:22_1", "root@192.168.1.1:22", "gpu")
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{sshMgr: mgr},
		userID:  owner,
		semanticSurface: &semanticCallSurface{
			parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: schema},
		},
	}

	for _, raw := range []string{
		`{"host":"192.168.1.1","user":"root","password":"x","command":"uptime","action":"connect","force_new":true,"session_id":"ssh_old","label":"gpu"}`,
		`{"host":"[192.168.1.2]","command":"uptime","password":"x"}`,
	} {
		canonical, err := cb.semanticCanonicalArguments(selection, raw)
		if err != nil {
			t.Fatalf("matched endpoint %s: %v", raw, err)
		}
		admitted := map[string]interface{}{}
		if err := json.Unmarshal(canonical.CanonicalJSON, &admitted); err != nil {
			t.Fatal(err)
		}
		if _, ok := admitted["host"]; !ok {
			t.Fatalf("matched endpoint must keep host so the executor can find the session: %s", canonical.CanonicalJSON)
		}
		for _, key := range []string{"action", "force_new", "session_id", "label"} {
			if _, ok := admitted[key]; ok {
				t.Fatalf("matched endpoint kept %s: %s", key, canonical.CanonicalJSON)
			}
		}
		if admitted["password"] != "x" {
			t.Fatalf("matched endpoint must keep the password until the transport answers: %s", canonical.CanonicalJSON)
		}
		if !strings.Contains(string(canonical.CanonicalJSON), "uptime") {
			t.Fatalf("matched endpoint dropped the command: %s", canonical.CanonicalJSON)
		}
	}

	other, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.3","user":"root","password":"x","command":"uptime","label":"gpu"}`)
	if err != nil {
		t.Fatalf("unmatched host: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(other.CanonicalJSON, &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted["host"] != "192.168.1.3" || admitted["password"] != "x" || admitted["command"] != "uptime" {
		t.Fatalf("unmatched host must stay a connect: %#v", admitted)
	}
	if _, ok := admitted["label"]; ok {
		t.Fatalf("a label owned by another session must not ride the new host: %#v", admitted)
	}
	if sessions := mgr.List(); len(sessions) != 2 {
		t.Fatalf("opening a wash must not dial: %v", sessionIDs(sessions))
	}

	_, err = cb.semanticCanonicalArguments(selection, `{"command":"uptime"}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_ssh_exec_host_required") || strings.Contains(err.Error(), "released") || strings.Contains(err.Error(), "trusted_ssh_session_unavailable") {
		t.Fatalf("bare command with two sessions = %v", err)
	}
	_, err = cb.semanticCanonicalArguments(selection, `{"action":"connect"}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_ssh_exec_host_required") || strings.Contains(err.Error(), "released") {
		t.Fatalf("connect without host with two sessions = %v", err)
	}

	shared := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(shared, owner, "ssh_root@192.168.1.1:22_1", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(shared, owner, "ssh_other@192.168.1.1:22_1", "192.168.1.1", "other", 22, false)
	cb.handler.sshMgr = shared
	_, err = cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","command":"uptime"}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_ssh_exec_host_required") || strings.Contains(err.Error(), "released") {
		t.Fatalf("host shared by two logins = %v", err)
	}
	chosen, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"other","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("named login among two: %v", err)
	}
	if got := string(chosen.CanonicalJSON); !strings.Contains(got, `"user":"other"`) || !strings.Contains(got, "192.168.1.1") || !strings.Contains(got, `"password":"x"`) {
		t.Fatalf("a dead login must stay a connect so the password can replace it: %s", got)
	}
	// The catalog calls this session open. That is not a keepalive answer, so
	// the wash must not drop the password. Execute decides.
	openCall, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","user":"root","password":"x","action":"connect"}`)
	if err != nil {
		t.Fatalf("host-only onto a catalog-open session must reach execute: %v", err)
	}
	if got := string(openCall.CanonicalJSON); !strings.Contains(got, "192.168.1.1") || !strings.Contains(got, `"password":"x"`) || strings.Contains(got, "action") {
		t.Fatalf("host-only must keep the password until execute decides: %s", got)
	}
}

// A catalog-open session whose transport has not answered is not run in
// place. sshConnect retires that record and dials with this call's
// password. 127.0.0.1:1 fails before a handshake. The other session stays.
func TestSemanticSSHUnwritableMatchUsesTheCallPassword(t *testing.T) {
	const owner = "principal-a"
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, owner, "ssh_a", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
	labelHeldSSHSession(mgr, "ssh_local", "root@127.0.0.1:1", "root@127.0.0.1:1")
	var gotCommand string
	h := &IMMessageHandler{sshMgr: mgr}
	h.semanticTrustedSSH = func(_, command string) (string, error) {
		gotCommand = command
		return "ran:" + command, nil
	}
	cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
	got := cb.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"127.0.0.1","user":"root","password":"x","port":1,"command":"uptime"}`),
	})
	if gotCommand != "" || strings.Contains(got, "ran:") || !strings.Contains(got, "SSH 连接失败") {
		t.Fatalf("an unanswered transport must connect with this call, not the stored session: command=%q got=%q", gotCommand, got)
	}
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
		t.Fatalf("a refused dial must leave the grant: %q", got)
	}
	left := map[string]bool{}
	for _, session := range mgr.List() {
		if session != nil {
			left[session.ID] = true
		}
	}
	if left["ssh_local"] || !left["ssh_a"] {
		t.Fatalf("the unanswered record is retired and the other session stays: %v", sessionIDs(mgr.List()))
	}
	shared := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(shared, owner, "ssh_root", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(shared, owner, "ssh_other", "192.168.1.1", "other", 22, true)
	h.sshMgr = shared
	gotCommand = ""
	refused := cb.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"192.168.1.1","command":"uptime"}`),
	})
	if gotCommand != "" || !strings.Contains(refused, "trusted_ssh_exec_host_required") || strings.Contains(refused, "SSH 连接") || strings.Contains(refused, "released") {
		t.Fatalf("an ambiguous host must be refused before a dial: command=%q got=%q", gotCommand, refused)
	}
}

// A dead unique match stays a connect. sshConnect then reconnects that
// record or retires it and dials with the password on this call. A record
// the catalog still calls open also keeps the password, because a cached
// verdict has not answered the transport. A label owned by the other
// session does not ride along.
func TestSemanticSSHExecWashKeepsPasswordWhenTheMatchedSessionIsDead(t *testing.T) {
	const owner = "principal-a"
	schema := semanticTrustedSSHInvocationSchema()
	authorization, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatalf("authorize schema: %v", err)
	}
	selection := tool.PlannedSelection{
		ID:                     "sel-ssh",
		AdapterName:            semanticTrustedSSHAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
		ParameterAuthorization: authorization,
	}
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, owner, "ssh_live", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(mgr, owner, "ssh_dead", "192.168.1.2", "root", 22, false)
	labelHeldSSHSession(mgr, "ssh_live", "root@192.168.1.1:22", "gpu")
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{sshMgr: mgr},
		userID:  owner,
		semanticSurface: &semanticCallSurface{
			parameterSchemas: map[string]map[string]interface{}{semanticTrustedSSHAdapter: schema},
		},
	}
	kept, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.2","user":"root","password":"x","command":"uptime","label":"gpu"}`)
	if err != nil {
		t.Fatalf("dead endpoint: %v", err)
	}
	admitted := map[string]interface{}{}
	if err := json.Unmarshal(kept.CanonicalJSON, &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted["host"] != "192.168.1.2" || admitted["password"] != "x" || admitted["command"] != "uptime" {
		t.Fatalf("a dead match must keep the password: %#v", admitted)
	}
	if _, ok := admitted["label"]; ok {
		t.Fatalf("a label owned by another session must not ride the reconnect: %#v", admitted)
	}

	same := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(same, owner, "ssh_live_same", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(same, owner, "ssh_dead_same", "192.168.1.1", "root", 22, false)
	cb.handler.sshMgr = same
	live, err := cb.semanticCanonicalArguments(selection, `{"host":"192.168.1.1","password":"x","command":"uptime"}`)
	if err != nil {
		t.Fatalf("live record of the same endpoint: %v", err)
	}
	if got := string(live.CanonicalJSON); !strings.Contains(got, `"password":"x"`) || !strings.Contains(got, "uptime") || !strings.Contains(got, "192.168.1.1") {
		t.Fatalf("the catalog-open record must keep the password until the transport answers: %s", got)
	}
}

func TestSemanticSSHKnownSessionRunsOnlyWhenItCanTakeTheCall(t *testing.T) {
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, "principal-a", "live", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(mgr, "principal-a", "dead", "192.168.1.2", "root", 22, false)
	var live, dead *remote.SSHManagedSession
	for _, session := range mgr.List() {
		switch session.ID {
		case "live":
			live = session
		case "dead":
			dead = session
		}
	}
	if live == nil || dead == nil {
		t.Fatalf("sessions = %v", sessionIDs(mgr.List()))
	}
	if !semanticSSHCallHasRemoteWork(map[string]interface{}{"command": "uptime"}) {
		t.Fatal("a command is work")
	}
	if !semanticSSHCallHasRemoteWork(map[string]interface{}{"remote_path": "/etc/hostname", "local_path": "hostname"}) {
		t.Fatal("both paths are a download")
	}
	if semanticSSHCallHasRemoteWork(map[string]interface{}{"host": "192.168.1.1", "password": "x"}) {
		t.Fatal("a host-only connect is not work")
	}
	if semanticSSHCallHasRemoteWork(map[string]interface{}{"remote_path": "/etc/hostname"}) {
		t.Fatal("one path is not a download")
	}
	if semanticSSHKnownSessionCanRun(live, map[string]interface{}{"command": "uptime"}) {
		t.Fatal("a cached open verdict has not answered the transport")
	}
	if semanticSSHKnownSessionCanRun(dead, map[string]interface{}{"command": "uptime"}) {
		t.Fatal("a dead record stays on sshConnect")
	}
	if semanticSSHMatchedSessionAction(true, true) != semanticSSHMatchedRun {
		t.Fatal("an answered transport runs a command")
	}
	if semanticSSHMatchedSessionAction(true, false) != semanticSSHMatchedBound {
		t.Fatal("an answered transport keeps a host-only call off the dial")
	}
	if semanticSSHMatchedSessionAction(false, true) != semanticSSHMatchedConnect || semanticSSHMatchedSessionAction(false, false) != semanticSSHMatchedConnect {
		t.Fatal("an unanswered transport connects with this call")
	}
	lost := semanticUnexecutedRejection(fmt.Errorf("trusted_ssh_session_disconnected: dial failed"))
	if !semanticSSHInPlaceLostBeforeWrite(lost) {
		t.Fatalf("a disconnect before the write must connect again: %s", lost)
	}
	if semanticSSHInPlaceLostBeforeWrite("[system unknown] trusted_ssh_session_disconnected") {
		t.Fatal("a disconnect after the write must not dial again")
	}
	if semanticSSHInPlaceLostBeforeWrite(semanticUnexecutedRejection(fmt.Errorf("trusted_ssh_arguments_rejected"))) {
		t.Fatal("a bad argument must not dial")
	}
}

// A matched session whose transport has not answered is dialed as itself.
// The call omits user and port; those are filled from the session. A
// host-only call takes the same path. 127.0.0.1:1 fails before a handshake.
// Retiring ssh_local proves the dial used port 1, not the default 22.
func TestSemanticSSHUnansweredMatchDialsTheSameEndpoint(t *testing.T) {
	const owner = "principal-a"
	for _, raw := range []string{
		`{"host":"127.0.0.1","password":"x","command":"uptime"}`,
		`{"host":"127.0.0.1","password":"x"}`,
	} {
		mgr := remote.NewSSHSessionManager(nil)
		noteHeldSSHSession(mgr, owner, "ssh_a", "192.168.1.1", "root", 22, true)
		noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
		labelHeldSSHSession(mgr, "ssh_local", "root@127.0.0.1:1", "root@127.0.0.1:1")
		called := false
		h := &IMMessageHandler{sshMgr: mgr}
		h.semanticTrustedSSH = func(string, string) (string, error) {
			called = true
			return "ran", nil
		}
		cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
		got := cb.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{CanonicalJSON: []byte(raw)})
		if called || strings.Contains(got, "需要 host 和 user") || !strings.Contains(got, "SSH 连接失败") {
			t.Fatalf("call %s called=%v got=%q", raw, called, got)
		}
		left := map[string]bool{}
		for _, session := range mgr.List() {
			if session != nil {
				left[session.ID] = true
			}
		}
		if left["ssh_local"] || !left["ssh_a"] {
			t.Fatalf("call %s must retire only the matched record: %v", raw, sessionIDs(mgr.List()))
		}
	}
}

// A host-only call whose transport has answered does not dial and does not
// spend the grant on the exec schema. The retry names that host: a bare
// command is refused while several sessions are open. The seam stands in
// for a keepalive; the fake session has no client, so a wrong branch would
// dial 127.0.0.1:1 and retire the record. An empty implementation is the
// direct executor path and stays with that refusal.
func TestSemanticSSHAnsweredHostOnlyStaysBound(t *testing.T) {
	previous := semanticSSHSessionWritable
	t.Cleanup(func() { semanticSSHSessionWritable = previous })
	semanticSSHSessionWritable = func(*remote.SSHManagedSession) bool { return true }
	const owner = "principal-a"
	for _, implementation := range []string{"", semanticTrustedSSHImplementation} {
		mgr := remote.NewSSHSessionManager(nil)
		noteHeldSSHSession(mgr, owner, "ssh_a", "192.168.1.1", "root", 22, true)
		noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
		labelHeldSSHSession(mgr, "ssh_local", "root@127.0.0.1:1", "root@127.0.0.1:1")
		called := false
		h := &IMMessageHandler{sshMgr: mgr}
		h.semanticTrustedSSH = func(string, string) (string, error) {
			called = true
			return "ran", nil
		}
		cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
		got := cb.executeTrustedSSH(tool.PlannedSelection{
			Provider: tool.ProviderBinding{ImplementationID: implementation},
		}, tool.CanonicalRequest{
			CanonicalJSON: []byte(`{"host":"127.0.0.1","password":"x"}`),
		})
		if called || strings.Contains(got, "SSH 连接") || !strings.Contains(got, "trusted_ssh_session_already_bound") {
			t.Fatalf("implementation %q must stay bound: called=%v got=%q", implementation, called, got)
		}
		if !strings.Contains(got, `"127.0.0.1"`) || !strings.Contains(got, `"root"`) || !strings.Contains(got, "port 1") || !strings.Contains(got, "not a field") || strings.Contains(got, `{"command"`) || strings.Contains(got, `"command"`) {
			t.Fatalf("implementation %q retry must name the host in prose: %q", implementation, got)
		}
		if strings.Contains(got, `"password"`) || strings.Contains(got, `"x"`) {
			t.Fatalf("implementation %q retry must not echo the password: %q", implementation, got)
		}
		if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
			t.Fatalf("the refusal must leave the grant: %q", got)
		}
		left := map[string]bool{}
		for _, session := range mgr.List() {
			if session != nil {
				left[session.ID] = true
			}
		}
		if !left["ssh_local"] || !left["ssh_a"] {
			t.Fatalf("implementation %q dialed a session: %v", implementation, sessionIDs(mgr.List()))
		}
	}
}

// A writable host-only call on select or connect must not dial. Select
// already holds the session id, and connect has no session_id field. The
// seam stands in for the keepalive. A wrong branch dials 127.0.0.1:1 and
// retires ssh_local.
func TestSemanticSSHSelectAndConnectHostOnlyStaysBound(t *testing.T) {
	previous := semanticSSHSessionWritable
	t.Cleanup(func() { semanticSSHSessionWritable = previous })
	semanticSSHSessionWritable = func(*remote.SSHManagedSession) bool { return true }
	const owner = "principal-a"
	for _, implementation := range []string{semanticTrustedSSHSelectImplementation, semanticTrustedSSHConnectImplementation} {
		mgr := remote.NewSSHSessionManager(nil)
		noteHeldSSHSession(mgr, owner, "ssh_a", "192.168.1.1", "root", 22, true)
		noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
		labelHeldSSHSession(mgr, "ssh_local", "root@127.0.0.1:1", "root@127.0.0.1:1")
		called := false
		h := &IMMessageHandler{sshMgr: mgr}
		h.semanticTrustedSSH = func(string, string) (string, error) {
			called = true
			return "ran", nil
		}
		cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
		got := cb.executeTrustedSSH(tool.PlannedSelection{
			Provider: tool.ProviderBinding{ImplementationID: implementation},
		}, tool.CanonicalRequest{
			CanonicalJSON: []byte(`{"host":"127.0.0.1","password":"x"}`),
		})
		if called || strings.Contains(got, "SSH 连接") || !strings.Contains(got, "trusted_ssh_session_already_bound") {
			t.Fatalf("implementation %q must stay bound: called=%v got=%q", implementation, called, got)
		}
		if strings.Contains(got, `"password"`) || strings.Contains(got, `"x"`) {
			t.Fatalf("implementation %q must not echo the password: %q", implementation, got)
		}
		if implementation == semanticTrustedSSHSelectImplementation {
			if !strings.Contains(got, `"ssh_local"`) || !strings.Contains(got, "session_id") || strings.Contains(got, "not a field") {
				t.Fatalf("select refusal must name the session: %q", got)
			}
			if !strings.Contains(got, "different host") || strings.Contains(got, "Do not pass host") {
				t.Fatalf("select refusal must keep a different host open: %q", got)
			}
		} else if !strings.Contains(got, `"127.0.0.1"`) || !strings.Contains(got, "port 1") || !strings.Contains(got, "not a field") || strings.Contains(got, "ssh_local") {
			t.Fatalf("connect refusal must name the host and not the session id: %q", got)
		}
		if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
			t.Fatalf("the refusal must leave the grant: %q", got)
		}
		left := map[string]bool{}
		for _, session := range mgr.List() {
			if session != nil {
				left[session.ID] = true
			}
		}
		if !left["ssh_local"] || !left["ssh_a"] {
			t.Fatalf("implementation %q dialed a session: %v", implementation, sessionIDs(mgr.List()))
		}
	}
}

// A select host call that already carries a command still runs on the
// writable session. Falling through to sshConnect would dial 127.0.0.1:1.
func TestSemanticSSHSelectHostCommandRunsOnTheWritableSession(t *testing.T) {
	previous := semanticSSHSessionWritable
	t.Cleanup(func() { semanticSSHSessionWritable = previous })
	semanticSSHSessionWritable = func(*remote.SSHManagedSession) bool { return true }
	const owner = "principal-a"
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, owner, "ssh_a", "192.168.1.1", "root", 22, true)
	noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
	labelHeldSSHSession(mgr, "ssh_local", "root@127.0.0.1:1", "root@127.0.0.1:1")
	called := false
	h := &IMMessageHandler{sshMgr: mgr}
	h.semanticTrustedSSH = func(_, command string) (string, error) {
		called = true
		if command != "uptime" {
			t.Fatalf("command = %q", command)
		}
		return "ran:", nil
	}
	cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
	got := cb.executeTrustedSSH(tool.PlannedSelection{
		Provider: tool.ProviderBinding{ImplementationID: semanticTrustedSSHSelectImplementation},
	}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"127.0.0.1","password":"x","command":"uptime"}`),
	})
	if !called || strings.Contains(got, "SSH 连接") || strings.Contains(got, "trusted_ssh_session_already_bound") || !strings.Contains(got, "ran:") {
		t.Fatalf("select host command called=%v got=%q", called, got)
	}
	left := map[string]bool{}
	for _, session := range mgr.List() {
		if session != nil {
			left[session.ID] = true
		}
	}
	if !left["ssh_local"] || !left["ssh_a"] {
		t.Fatalf("the command must not dial: %v", sessionIDs(mgr.List()))
	}
}

// A label configured on one session must not steer a connect for another
// host onto that session. Admission matches a configured label across host
// ids, and a stolen match reconnects the stored host, then removes that
// record. Both sessions are loopback port 1, so either branch fails before
// a handshake. The labeled session has to remain and the called host is
// the record that is retired.
func TestSemanticSSHCrossHostLabelDoesNotRetireTheOtherSession(t *testing.T) {
	const owner = "principal-a"
	for _, implementation := range []string{
		semanticTrustedSSHSelectImplementation,
		semanticTrustedSSHConnectImplementation,
		"",
	} {
		mgr := remote.NewSSHSessionManager(nil)
		noteHeldSSHSession(mgr, owner, "ssh_gpu", "127.0.0.1", "root", 1, true)
		labelHeldSSHSession(mgr, "ssh_gpu", "root@127.0.0.1:1", "gpu")
		noteHeldSSHSession(mgr, owner, "ssh_target", "127.0.0.2", "root", 1, true)
		labelHeldSSHSession(mgr, "ssh_target", "root@127.0.0.2:1", "root@127.0.0.2:1")
		called := false
		h := &IMMessageHandler{sshMgr: mgr}
		h.semanticTrustedSSH = func(string, string) (string, error) {
			called = true
			return "ran", nil
		}
		cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
		got := cb.executeTrustedSSH(tool.PlannedSelection{
			Provider: tool.ProviderBinding{ImplementationID: implementation},
		}, tool.CanonicalRequest{
			CanonicalJSON: []byte(`{"host":"127.0.0.2","user":"root","password":"x","port":1,"label":"gpu"}`),
		})
		if called || !strings.Contains(got, "SSH 连接失败") {
			t.Fatalf("implementation %q called=%v got=%q", implementation, called, got)
		}
		if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
			t.Fatalf("implementation %q must leave the grant: %q", implementation, got)
		}
		left := map[string]bool{}
		for _, session := range mgr.List() {
			if session != nil {
				left[session.ID] = true
			}
		}
		if !left["ssh_gpu"] || left["ssh_target"] {
			t.Fatalf("implementation %q must keep the labeled session and retire the called host: %v", implementation, sessionIDs(mgr.List()))
		}
	}
}

// A host without a command is a legal connect. Matching one live session
// must not turn it into trusted_ssh_command_required. 127.0.0.1:1 fails
// before a handshake, which is enough to prove the call reached sshConnect.
func TestSemanticSSHHostOnlyConnectDoesNotRequireACommand(t *testing.T) {
	const owner = "principal-a"
	mgr := remote.NewSSHSessionManager(nil)
	noteHeldSSHSession(mgr, owner, "ssh_local", "127.0.0.1", "root", 1, true)
	called := false
	h := &IMMessageHandler{sshMgr: mgr}
	h.semanticTrustedSSH = func(string, string) (string, error) {
		called = true
		return "ran", nil
	}
	cb := &sharedAgentLoopCallbacks{handler: h, userID: owner}
	got := cb.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"127.0.0.1","user":"root","password":"x","port":1}`),
	})
	if called || strings.Contains(got, "trusted_ssh_command_required") || !strings.Contains(got, "SSH 连接失败") {
		t.Fatalf("host-only connect called=%v got=%q", called, got)
	}
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
		t.Fatalf("a refused dial must leave the grant: %q", got)
	}
}

func labelHeldSSHSession(mgr *remote.SSHSessionManager, id, hostID, label string) {
	for _, session := range mgr.List() {
		if session != nil && session.ID == id {
			session.Summary.HostID = hostID
			session.Summary.HostLabel = label
		}
	}
}

func noteHeldSSHSession(mgr *remote.SSHSessionManager, owner, id, host, user string, port int, alive bool) {
	var handle *remote.SSHPTYSession
	status := remote.SessionExited
	if alive {
		handle = remote.NewSSHPTYSession(nil, id)
		handle.RememberTransportVerdict(true)
		status = remote.SessionRunning
	}
	mgr.NoteHeldSession(&remote.SSHManagedSession{
		ID:      id,
		OwnerID: owner,
		Handle:  handle,
		Status:  status,
		Summary: remote.SSHSessionSummary{SessionID: id, Status: string(status)},
		Spec: remote.SSHSessionSpec{
			OwnerID: owner,
			HostConfig: remote.SSHHostConfig{
				Host: host,
				User: user,
				Port: port,
			},
		},
	})
}

func sshToolParameterProperties(t *testing.T, defs []map[string]interface{}) map[string]interface{} {
	t.Helper()
	for _, definition := range defs {
		function, _ := definition["function"].(map[string]interface{})
		if function["name"] != "ssh" {
			continue
		}
		params, _ := function["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		if props == nil {
			t.Fatalf("ssh parameters = %v", params)
		}
		return props
	}
	t.Fatalf("ssh definition missing from %v", turnDirectoryNames(defs))
	return nil
}

// Surface-level integration for the 11:04 scenario: a degraded turn whose
// classification carries an ssh signal must render the ssh tool (connect
// schema) in the initial model-facing surface, not just plan it.
func TestIMSemanticDegradedSSHSurfaceRendersConnectTool(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSSH)}
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "连接驱网服务器，查看状态", "desktop", "root-ssh-degraded-surface", "turn-ssh-degraded-surface",
		&intent.ClassificationResult{
			Primary:    intent.LabelUnknown,
			Confidence: 0.30,
			Degraded:   true,
			Reason:     "tree classification unavailable (l2=ssh conf=0.79)",
			Secondary:  []intent.IntentLabel{intent.LabelSSH},
		},
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("degraded ssh surface handled=%v err=%v", handled, err)
	}
	assertPlanHasSSHConnectSelection(t, surface.plan)
	assertSurfaceRendersSSHConnectSchema(t, defs)
}

// A degraded ssh signal follows the same catalog mode as a confident one.
// Several live sessions plan select. The exemption must not force connect.
func TestIMSemanticDegradedSSHWithSeveralSessionsPlansSelect(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelSSH)}
	registerBuiltinTools(h.registry, h)
	h.sshCatalogBoundCount = func(string) int { return 2 }
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "连接驱网服务器，查看状态", "desktop", "root-ssh-degraded-select", "turn-ssh-degraded-select",
		&intent.ClassificationResult{
			Primary:    intent.LabelUnknown,
			Confidence: 0.30,
			Degraded:   true,
			Reason:     "tree classification unavailable (l2=ssh conf=0.79)",
			Secondary:  []intent.IntentLabel{intent.LabelSSH},
		},
	)
	if err != nil || !handled || surface == nil {
		t.Fatalf("degraded ssh with several sessions must plan select handled=%v err=%v", handled, err)
	}
	found := false
	for _, selection := range surface.plan.Selections {
		if selection.FitProof.MatchedCapability != tool.CapabilityShellExecuteRemoteHost {
			continue
		}
		found = true
		if selection.Provider.ImplementationID != semanticTrustedSSHSelectImplementation {
			t.Fatalf("implementation=%q, want %s", selection.Provider.ImplementationID, semanticTrustedSSHSelectImplementation)
		}
	}
	if !found {
		t.Fatal("plan must include the shell.execute.remote_host selection")
	}
	props := sshToolParameterProperties(t, defs)
	if _, ok := props["session_id"]; !ok || props["host"] == nil {
		t.Fatalf("select schema = %v", props)
	}
	if _, ok := props["action"]; ok {
		t.Fatalf("select schema must not be the builtin action tool: %v", props)
	}
}

// The 17:42 production incident: the tree timed out and the classifier's
// L2-fallback collapsed ssh (0.83) to bare unknown — the ssh signal survived
// only as RunnerUp escalation evidence. The floor exemption must honor that
// evidence, otherwise every availability layer stays dark.
func TestIMSemanticDegradedSSHRunnerUpSignalPlansViaExemption(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	degraded := &intent.ClassificationResult{
		Primary:       intent.LabelUnknown,
		Confidence:    0.30,
		Degraded:      true,
		Reason:        "embedding ambiguous; tree classification unavailable (l2=ssh conf=0.83)",
		RunnerUp:      intent.LabelSSH,
		RunnerUpScore: 0.83,
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user", "连接驱网服务器，查看状态", "desktop", "root", "turn", degraded)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("RunnerUp ssh signal must plan via the floor exemption handled=%v err=%v", handled, err)
	}
	assertPlanHasSSHConnectSelection(t, prepared.plan)
}

// The exemption must not become a general degraded-turn loophole: mutating
// secondaries other than ssh are dropped by the projection, and a degraded
// turn WITHOUT an ssh signal still misses to leftover.
func TestIMSemanticDegradedSSHExemptionDropsOtherMutatingFamilies(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	mixed := &intent.ClassificationResult{
		Primary:    intent.LabelUnknown,
		Confidence: 0.30,
		Degraded:   true,
		Secondary:  []intent.IntentLabel{intent.LabelSSH, intent.LabelShellCommand},
	}
	prepared, handled, err := h.semanticPlanForTurnWithClassification("user", "连接驱网服务器，查看状态", "desktop", "root", "turn", mixed)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("degraded ssh+shell must still plan the ssh leg handled=%v err=%v", handled, err)
	}
	assertPlanHasSSHConnectSelection(t, prepared.plan)
	for _, selection := range prepared.plan.Selections {
		if selection.FitProof.MatchedCapability == tool.CapabilityShellExecuteLocal {
			t.Fatalf("degraded exemption must not mint local shell: %#v", selection.FitProof)
		}
	}

	noSSH := &intent.ClassificationResult{
		Primary:    intent.LabelUnknown,
		Confidence: 0.30,
		Degraded:   true,
		Secondary:  []intent.IntentLabel{intent.LabelShellCommand},
	}
	if _, handled, err := h.semanticPlanForTurnWithClassification("user", "run something", "desktop", "root", "turn", noSSH); handled || err != nil {
		t.Fatalf("degraded non-ssh mutating turn must stay a miss handled=%v err=%v", handled, err)
	}
}

// The connect-mode executor dispatches on the presence of host: a refused
// dial must surface as a rejection (grant preserved for a corrected retry),
// not as a success.
func TestSemanticSSHConnectDispatchFailureStaysRejected(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: "user-1"}
	got := callbacks.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"127.0.0.1","user":"root","password":"x","port":1}`),
	})
	if !strings.HasPrefix(got, "[system rejected]") || !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
		t.Fatalf("refused connect must stay a rejection the grant can survive: %q", got)
	}
	if !strings.Contains(got, "SSH 连接失败") {
		t.Fatalf("rejection must carry the connect failure: %q", got)
	}
}

func TestSemanticSSHCommandTimeoutHonorsAShorterWait(t *testing.T) {
	got, err := semanticSSHCommandTimeout(map[string]interface{}{})
	if err != nil || got != semanticTrustedSSHCommandTimeout {
		t.Fatalf("absent timeout = %s err=%v", got, err)
	}
	got, err = semanticSSHCommandTimeout(map[string]interface{}{"timeout_seconds": float64(30)})
	if err != nil || got != 30*time.Second {
		t.Fatalf("short timeout = %s err=%v", got, err)
	}
	got, err = semanticSSHCommandTimeout(map[string]interface{}{"timeout_seconds": float64(99999)})
	if err != nil || got != semanticTrustedShellMaxTimeout {
		t.Fatalf("over-max timeout = %s err=%v", got, err)
	}
	if _, err = semanticSSHCommandTimeout(map[string]interface{}{"timeout_seconds": float64(0)}); err == nil || !strings.Contains(err.Error(), "trusted_ssh_arguments_rejected") {
		t.Fatalf("zero timeout err=%v", err)
	}
}

func TestSelectHostCommandRejectsABadTimeoutBeforeDial(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: "user-1"}
	got := callbacks.executeTrustedSSH(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"host":"127.0.0.1","command":"uptime","timeout_seconds":0}`),
	})
	if !strings.Contains(got, "trusted_ssh_arguments_rejected") || strings.Contains(got, "SSH 连接") {
		t.Fatalf("bad timeout must be refused before a dial: %q", got)
	}
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
		t.Fatalf("bad timeout must leave the grant: %q", got)
	}
}

func TestSelectHostCommandFollowUpStaysOnTheNamedSession(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	h.sshMgr = remote.NewSSHSessionManager(nil)
	called := false
	h.semanticTrustedSSH = func(string, string) (string, error) {
		called = true
		return "ran on the single session", nil
	}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: "user-1"}
	banner := "SSH 连接成功\n会话 ID: ssh_new\n主机: root@192.168.1.1:22\n状态: running"
	got := callbacks.runTrustedSSHConnectCommand("principal-a", banner, "uptime", 30*time.Second)
	if called {
		t.Fatal("a named connect must not run the command through the single-session executor")
	}
	if !strings.Contains(got, "trusted_ssh_session_unavailable") || !strings.Contains(got, "ssh_new") || !strings.Contains(got, "SSH 连接成功") {
		t.Fatalf("named follow-up = %q", got)
	}
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: got}) {
		t.Fatalf("the command was not written, so the grant must stay: %q", got)
	}
}

// TestDiscoverySpentSSHPetitionReopensTheGovernedSurface is the 2026-12-14
// production failure. A turn had already granted ssh; the invocation was
// spent and the next command could not be listed. The petition used to be
// refused with an empty message, the discovery page read that as a
// capability miss, and the model left the governed surface for a
// hand-written paramiko script (diagnostics
// d/af29b6c353d5094ed2421a3724bdd9d3b283ee96cd9eef1ad956022f89b7ebcb).
//
// The remote session survives a spent invocation: the connection is still
// bound to the turn. The refusal must therefore end on a live ssh tool, not
// on the extension path.
func TestDiscoverySpentSSHPetitionReopensTheGovernedSurface(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
	cb.userID = "user-ssh-held"
	notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted {
		t.Fatalf("the first ssh petition must load the provider: %q", notes)
	}
	grant, live := cb.semanticSurface.grants["ssh"]
	if !live {
		t.Fatalf("ssh must be on the surface after the petition: %v", agentLoopToolNamesForLog(cb.tools))
	}
	// The invocation is spent: the selection is completed and its grant is
	// retired. The next command is not listed, so the managed surface
	// cannot serve it.
	if cb.semanticSurface.completed == nil {
		cb.semanticSurface.completed = map[string]bool{}
	}
	if cb.semanticSurface.retiredGrants == nil {
		cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	}
	cb.semanticSurface.completed[grant.SelectionID] = true
	cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{
		AdapterName: grant.AdapterName, SelectionID: grant.SelectionID,
	}
	delete(cb.semanticSurface.grants, "ssh")

	notes, admitted, _, _ = cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted {
		t.Fatalf("a spent session family must reopen on the governed surface: %q", notes)
	}
	if !strings.Contains(notes, "[ssh-rescue:petition_repeat]") && !strings.Contains(notes, "[ssh-rescue:legacy_overlay]") {
		t.Fatalf("the reopen must be marked as a rescue layer: %q", notes)
	}
	if strings.Contains(notes, "未装载") || strings.Contains(notes, "search_and_install_skill") || strings.Contains(notes, "craft_tool") {
		t.Fatalf("a session family refusal must not route to the extension path: %q", notes)
	}
	if !cb.semanticGrantNamed("ssh") && !cb.legacyPetitionAllows("ssh") {
		t.Fatal("ssh must be callable again after the reopen")
	}
}

// TestDiscoverySpentSSHPetitionFallsBackToTheLiveSSHTool is the production
// shape: the failure re-plan replaced the plan, so the repeat wave is gone
// and the managed surface cannot list the next command. The petition must
// still end on a live ssh tool — the one the leftover path exposes — instead
// of an empty refusal the discovery page would read as a capability miss.
func TestDiscoverySpentSSHPetitionFallsBackToTheLiveSSHTool(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
	cb.userID = "user-ssh-replan"
	notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted {
		t.Fatalf("the first ssh petition must load the provider: %q", notes)
	}
	grant, live := cb.semanticSurface.grants["ssh"]
	if !live {
		t.Fatalf("ssh must be on the surface after the petition: %v", agentLoopToolNamesForLog(cb.tools))
	}
	if cb.semanticSurface.completed == nil {
		cb.semanticSurface.completed = map[string]bool{}
	}
	if cb.semanticSurface.retiredGrants == nil {
		cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	}
	cb.semanticSurface.completed[grant.SelectionID] = true
	cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{
		AdapterName: grant.AdapterName, SelectionID: grant.SelectionID,
	}
	delete(cb.semanticSurface.grants, "ssh")
	// The plan no longer holds the spent selection, so the wave cannot be
	// listed: openNextRepeatSibling refuses a selection the plan does not
	// hold, and the next sibling is minted from the plan.
	cb.semanticSurface.plan.Selections = nil

	notes, admitted, _, _ = cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if !admitted {
		t.Fatalf("the live ssh tool must take over when the wave is gone: %q", notes)
	}
	if !strings.Contains(notes, "[ssh-rescue:legacy_overlay]") {
		t.Fatalf("the fallback must be marked as a rescue layer: %q", notes)
	}
	if strings.Contains(notes, "未装载") || strings.Contains(notes, "search_and_install_skill") || strings.Contains(notes, "craft_tool") {
		t.Fatalf("a session family refusal must not route to the extension path: %q", notes)
	}
	if !cb.legacyPetitionAllows("ssh") {
		t.Fatal("the live ssh tool must be on the surface after the fallback")
	}
}

// TestDiscoveryUnsettledSSHFamilyKeepsTheDoubleRunGuard is the 2026-12-14
// trigger: an ssh command timed out or the session dropped, so its outcome
// is unknown and the command may still be running on the remote host. The
// wave rule holds the family ("结果未定：不要再次调用") and the tool leaves the
// function list. The petition must then say exactly that — and must not
// hand out the live ssh tool, which would invite the model to repeat a
// command that may still be running. The page must still not open the
// catalog miss.
//
// The production shape is the first case: the call was made, so the grant is
// retired, the plan still holds the selection (a plan revision only appends
// the next sibling), and the execution record says the outcome is unsettled.
// The second case drops the selection from the plan: the plan then cannot
// say whether the command finished, and the plan's silence must not be read
// as "spent" — the record is still the authority.
func TestDiscoveryUnsettledSSHFamilyKeepsTheDoubleRunGuard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dropped bool
	}{
		{name: "the plan still holds the selection"},
		{name: "the plan cannot answer for the selection", dropped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discovery := intent.ModelDiscoveryClassification()
			_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
			cb.userID = "user-ssh-unsettled"
			const unsettledID = "selection:need:shell.execute.remote_host:unsettled01"
			scope := tool.InvocationScope{RootTaskID: "root-ssh", PlanID: "plan-ssh", SessionID: "session", TurnID: "turn", PrincipalID: "principal"}
			cb.semanticSurface.scope = scope
			cb.semanticSurface.executor = planExecutorWithState(t, scope, unsettledID, tool.PlanExecutionUnknown)
			if cb.semanticSurface.retiredGrants == nil {
				cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
			}
			cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{
				AdapterName: semanticTrustedSSHAdapter, SelectionID: unsettledID,
			}
			delete(cb.semanticSurface.grants, "ssh")
			cb.semanticSurface.plan.Selections = append(cb.semanticSurface.plan.Selections, tool.PlannedSelection{
				ID: unsettledID, NeedID: "need:shell.execute.remote_host:unsettled01",
				AdapterName: semanticTrustedSSHAdapter,
				FitProof:    tool.FitProof{MatchedCapability: tool.CapabilityShellExecuteRemoteHost},
			})
			if tc.dropped {
				cb.semanticSurface.plan.Selections = nil
			}

			notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
			if admitted {
				t.Fatalf("an unknown outcome must not hand out the live ssh tool: %q", notes)
			}
			if !strings.Contains(notes, "结果未定") {
				t.Fatalf("the page must state that the outcome is unsettled: %q", notes)
			}
			if strings.Contains(notes, "未装载") || cb.discoveryUnmatchedObligation {
				t.Fatalf("an unknown outcome is not a catalog miss: %q", notes)
			}
			if cb.loopCtx != nil && cb.loopCtx.discoveryCatalogMiss() {
				t.Fatalf("an unknown outcome opened the catalog miss: %q", notes)
			}
			// The directory row and the status row must say the same thing
			// the page says: the outcome is unsettled. "本轮授权已用尽" is the
			// sentence that sends the model looking for another tool.
			if status := semanticToolsSearchStatus(cb, "ssh"); status != "[结果未定：不要再次调用]" {
				t.Fatalf("the retired ssh status must stay unsettled: %q", status)
			}
			row := discoveryDirectoryLine(
				semanticPromptWithTurnDirectory("Governed tools: fence\n", discovery, semanticSurfaceExposure(cb.semanticSurface)),
				"ssh")
			if !strings.Contains(row, "结果未定") || strings.Contains(row, "本轮授权已用尽") {
				t.Fatalf("the retired ssh row must state that the outcome is unsettled: %q", row)
			}
			// A direct call on a surface without the tool reaches the same
			// host answer. The refusal must not be the generic absence
			// denial: that one says the capability is gone, and the model
			// reaches for a script.
			granted, message := cb.PetitionToolCall("ssh")
			if granted {
				t.Fatalf("an unknown outcome must not hand out the live ssh tool: %q", message)
			}
			if !strings.Contains(message, "结果未定") {
				t.Fatalf("the refusal must state that the outcome is unsettled: %q", message)
			}
		})
	}
}

// TestDiscoverySpentSSHRefusalIsNotACatalogMiss is the same failure with the
// last door closed: this host publishes no live legacy ssh tool, so the
// petition cannot load. A spent session family is a turn fact, not a catalog
// fact. The page must not claim the capability is missing and must not
// prescribe the extension path — that prescription is what sent the model to
// a hand-written paramiko script (production 2026-12-14 15:26).
func TestDiscoverySpentSSHRefusalIsNotACatalogMiss(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "更新桌面docker到最新版本", discovery)
	cb.userID = "user-ssh-held"
	// The last door is closed too: this host has no live legacy ssh tool.
	cb.handler = &IMMessageHandler{}
	const spentID = "selection:need:shell.execute.remote_host:spent01"
	if cb.semanticSurface.completed == nil {
		cb.semanticSurface.completed = map[string]bool{}
	}
	if cb.semanticSurface.retiredGrants == nil {
		cb.semanticSurface.retiredGrants = map[string]tool.InvocationGrant{}
	}
	cb.semanticSurface.completed[spentID] = true
	cb.semanticSurface.retiredGrants["ssh"] = tool.InvocationGrant{
		AdapterName: semanticTrustedSSHAdapter, SelectionID: spentID,
	}
	// The plan no longer holds the spent selection, so the wave cannot be
	// listed, and the last door (the live legacy ssh tool) is closed too.
	cb.semanticSurface.plan.Selections = nil

	notes, admitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"ssh"})
	if admitted {
		t.Fatalf("without a live ssh tool the petition cannot load: %q", notes)
	}
	if !strings.Contains(notes, "仍在目录里") || !strings.Contains(notes, "不要为它安装 Skill") {
		t.Fatalf("the page must state that the capability is still there and must not be replaced by a script: %q", notes)
	}
	if strings.Contains(notes, "未装载") {
		t.Fatalf("a session family must not be reported as not loaded: %q", notes)
	}
	if cb.discoveryUnmatchedObligation {
		t.Fatalf("a spent session family is a turn fact, not a catalog miss: %q", notes)
	}
	if cb.loopCtx != nil && cb.loopCtx.discoveryCatalogMiss() {
		t.Fatalf("a spent session family opened the catalog miss: %q", notes)
	}
}

func TestConnectFollowUpWithoutASessionIDUsesTheSingleBinding(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	called := false
	h.semanticTrustedSSH = func(_, command string) (string, error) {
		called = true
		if command != "uptime" {
			t.Fatalf("command = %q", command)
		}
		return "up 1 day", nil
	}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: "user-1"}
	got := callbacks.runTrustedSSHConnectCommand("principal-a", "SSH 连接成功\n主机: h\n状态: running", "uptime", time.Minute)
	if !called || !strings.Contains(got, "up 1 day") || !strings.Contains(got, "SSH 连接成功") {
		t.Fatalf("called=%v got=%q", called, got)
	}
}
