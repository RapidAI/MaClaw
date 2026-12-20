package sshtool

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// SSHConnect establishes a new SSH connection or reuses an existing one.
func SSHConnect(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	if mgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	// Work on a shallow copy: label resolution back-fills port/auth_method/
	// key_path/fingerprint into the map, and the caller's args are the model's
	// original tool call — audit logs and replays must see the model's intent,
	// not the resolved values.
	args = shallowCopyStringInterfaceMap(args)

	host := strArg(args, "host")
	user := strArg(args, "user")
	label := strArg(args, "label")
	password := strArg(args, "password")
	passphrase := strArg(args, "passphrase")

	// Resolve pre-configured host by label.
	if (host == "" || user == "") && label != "" {
		var hosts []corelib.SSHHostEntry
		if deps.HostLoader != nil {
			hosts = deps.HostLoader()
		}
		if entry := ResolveSSHHostByLabel(hosts, label); entry != nil {
			host = entry.Host
			user = entry.User
			// The entry's secrets are applied to local variables and never
			// written back into args: those are the model's tool call and
			// may be replayed or logged.
			if password == "" {
				password = entry.Password
			}
			if passphrase == "" {
				passphrase = entry.Passphrase
			}
			if args["port"] == nil && entry.Port > 0 {
				args["port"] = float64(entry.Port)
			}
			if strArg(args, "auth_method") == "" && entry.AuthMethod != "" {
				args["auth_method"] = entry.AuthMethod
			}
			if strArg(args, "key_path") == "" && entry.KeyPath != "" {
				args["key_path"] = entry.KeyPath
			}
			if strArg(args, "host_key_fingerprint") == "" && entry.HostKeyFingerprint != "" {
				args["host_key_fingerprint"] = entry.HostKeyFingerprint
			}
			label = entry.Label
		}
	}

	port := 0
	if _, ok := args["port"]; ok {
		port = intArg(args, "port", 0)
	}
	cfg := remote.SSHHostConfig{
		Host:               host,
		User:               user,
		Port:               port,
		AuthMethod:         strArg(args, "auth_method"),
		KeyPath:            strArg(args, "key_path"),
		Password:           password,
		Passphrase:         passphrase,
		Label:              label,
		HostKeyFingerprint: strArg(args, "host_key_fingerprint"),
	}
	cfg, resolveErr := remote.ApplyOpenSSHClientConfig(cfg)
	if resolveErr != nil {
		return "SSH 连接失败: " + resolveErr.Error()
	}
	cfg.Defaults()
	host, user = cfg.Host, cfg.User

	if host == "" || user == "" {
		return "错误: connect 需要 host 和 user 参数（或通过 label 引用已配置主机）"
	}

	captureHostKey, _ := args["capture_host_key"].(bool)
	if captureHostKey && cfg.HostKeyFingerprint == "" {
		// SSHSessionManager resolves this marker during the same authenticated
		// handshake, then replaces it with the captured pin before it creates
		// the session or enters the connection in the pool.
		cfg.HostKeyFingerprintCapture = func(string) {}
	}

	// One connect decides and dials. The flight covers this endpoint, its
	// configured label, and the open session those would attach, so a
	// host-only connect and a label connect cannot both reconnect it.
	// force_new is the only request that skips the open session.
	targetID := cfg.SSHHostID()
	label = cfg.Label
	forceNew, _ := args["force_new"].(bool)
	capturing := captureHostKey && strings.TrimSpace(cfg.HostKeyFingerprint) == ""
	var result string
	mgr.DoExclusiveConnect(ownerID, targetID, label, cfg.HostKeyFingerprint, capturing, func() {
		if !forceNew {
			existing, reconnected, retiredID, reconnectErr := mgr.AttachOpenSession(targetID, label, ownerID, cfg.HostKeyFingerprint, capturing)
			if retiredID != "" && deps.OnClosed != nil {
				deps.OnClosed(retiredID)
			}
			if reconnectErr != nil {
				// The replacement already attempted this endpoint with the
				// stored credentials. Dialing again with the caller's
				// credentials would fail the same way and count as a second
				// authentication failure against the server; report the one
				// attempt instead. The hint uses this call's cfg so a wrong
				// password supplied now is named, not the stored one.
				result = sshConnectFailureMessage(cfg, reconnectErr)
				return
			}
			if existing != nil {
				if deps.OnConnected != nil {
					deps.OnConnected(existing, existing.HostConfig())
				}
				if !reconnected {
					summary := existing.GetSummary()
					result = fmt.Sprintf("复用已有 SSH 会话（无需重连）\n会话 ID: %s\n主机: %s\n状态: %s\n\n"+
						"请直接 exec，session_id=%s。不要重复 connect。若该会话 exec 持续无响应，再 close 后 connect 或 connect 传 force_new=true。",
						existing.ID, summary.HostID, summary.Status, existing.ID)
					if summary.LastOutput != "" {
						result += "\n\n最近输出: " + summary.LastOutput
					}
					return
				}
				time.Sleep(2 * time.Second)
				if deps.BGTaskMgr != nil {
					deps.BGTaskMgr.RediscoverOrphanTasksForOwner(existing.ID, ownerID)
				}
				preview := strings.Join(existing.PreviewTail(10), "\n")
				result = fmt.Sprintf("复用已有 SSH 会话（已自动重连）\n会话 ID: %s\n主机: %s\n状态: %s",
					existing.ID, targetID, runningSessionStatusLabel())
				if preview != "" {
					result += "\n\n--- 重连后输出 ---\n" + preview
				}
				return
			}
		}
		result = sshDialNewSession(deps, mgr, cfg, args, ownerID, captureHostKey)
	})
	return result
}

// sshConnectFailureMessage renders one failed connect attempt. Both a
// retired session's replacement and a fresh dial go through it, so the
// credential hint names the cfg the caller supplied.
func sshConnectFailureMessage(cfg remote.SSHHostConfig, err error) string {
	errMsg := fmt.Sprintf("SSH 连接失败: %v", err)
	if classifySSHError(err) == sshErrorAuthentication {
		if cfg.Password == "" {
			errMsg += "\n\n认证失败且未提供密码。请使用 password 参数重试，例如：\nssh connect host=... user=... port=... password=<密码> auth_method=password"
		} else {
			errMsg += "\n\n已提供密码但认证仍失败，请检查密码是否正确"
			if cfg.User == "root" {
				// Production incident: a "PasswordAuthentication yes" server
				// still refused root password auth — PermitRootLogin governs
				// root separately, and auth.log names the exact refusal.
				errMsg += "\n\nroot 登录还需检查服务端：sshd_config 的 PermitRootLogin / AllowUsers，以及 /var/log/auth.log 中的确切拒绝原因（Failed password = 密码错误；not allowed = 策略禁止 root 密码登录）"
			}
		}
	}
	return errMsg
}

func sshDialNewSession(deps SSHToolDeps, mgr *remote.SSHSessionManager, cfg remote.SSHHostConfig, args map[string]interface{}, ownerID string, captureHostKey bool) string {
	spec := remote.SSHSessionSpec{
		HostConfig:     cfg,
		InitialCommand: strArg(args, "initial_command"),
		Cols:           120,
		Rows:           40,
		OwnerID:        ownerID,
	}

	session, err := mgr.Create(spec)
	if err != nil {
		return sshConnectFailureMessage(cfg, err)
	}
	if captureHostKey && cfg.HostKeyFingerprint == "" {
		// Create resolves the capture before starting the PTY. The background
		// loop must release and reconnect with that same pin.
		cfg = session.HostConfig()
		if cfg.HostKeyFingerprint == "" {
			mgr.RemoveSession(session.ID)
			return "SSH 连接失败：未能确认服务器主机标识"
		}
	}

	if deps.OnConnected != nil {
		deps.OnConnected(session, cfg)
	}

	// Wait for shell init.
	time.Sleep(2 * time.Second)

	// Scan the remote server for orphan background tasks: ones still running
	// but missing from the local registry. Runs synchronously after shell
	// init so it cannot race the next exec on the PTY.
	activeTasks := 0
	if deps.BGTaskMgr != nil {
		deps.BGTaskMgr.RediscoverOrphanTasksForOwner(session.ID, ownerID)
		for _, t := range deps.BGTaskMgr.ListTasksForOwner(ownerID) {
			if t.Status.IsActive() {
				activeTasks++
			}
		}
	}

	preview := strings.Join(session.PreviewTail(20), "\n")

	result := fmt.Sprintf("SSH 连接成功\n会话 ID: %s\n主机: %s\n状态: %s\n\n"+
		"会话管理:\n"+
		"- 后续命令请用 exec，session_id=%s（不要再次 connect）\n"+
		"- 下方「初始输出」仅为 shell 横幅/预览（最多约 20 行），不是命令完整结果；不完整也禁止重连\n"+
		"- 查状态示例: ssh(action=exec, session_id=%s, command=\"uptime; free -h; df -h /\" , wait_seconds=15)\n"+
		"- 需要多个检查时复用同一 session_id；结束后 close",
		session.ID, cfg.SSHHostID(), runningSessionStatusLabel(), session.ID, session.ID)
	if activeTasks > 0 {
		result += fmt.Sprintf("\n\n该服务器有 %d 个后台任务仍在运行，请先用 list_tasks 查看再决定是否需要新建任务。", activeTasks)
	}
	if preview != "" {
		result += "\n\n--- 初始输出（预览，可忽略不全）---\n" + preview
	}
	return result
}

// SSHExec executes a command on an existing SSH session.
func SSHExec(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	if mgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	sessionID := strArg(args, "session_id")
	command := strArg(args, "command")
	if sessionID == "" || command == "" {
		return "错误: exec 需要 session_id 和 command 参数"
	}
	if reason := foreignSessionReason(mgr, sessionID, ownerID); reason != "" {
		return reason
	}

	// Commands with nested quotes, heredoc markers or backticks tend to break
	// under PTY line-by-line transmission; wrap them in a base64 eval so no
	// shell escaping is involved at all.
	actualCommand := command
	if needsBase64Wrapping(command) {
		b64 := base64.StdEncoding.EncodeToString([]byte(command))
		actualCommand = fmt.Sprintf("eval \"$(echo '%s' | base64 -d)\"", b64)
	}

	waitSec := 15
	if w := intArg(args, "wait_seconds", 0); w > 0 {
		waitSec = w
	}
	if remote.IsLongRunningCommand(command) && waitSec <= 30 && deps.BGTaskMgr != nil {
		return SSHExecBackground(deps, args)
	}

	session, ok := mgr.Get(sessionID)
	if !ok {
		return fmt.Sprintf("错误: SSH 会话 %s 不存在", sessionID)
	}

	reconnectNote := ""

	status, _ := mgr.GetSessionStatus(sessionID)
	sessionDead := status == remote.SessionExited || status == remote.SessionError

	if sessionDead {
		if err := mgr.ReconnectByID(sessionID); err != nil {
			return fmt.Sprintf("SSH 会话已断开，自动重连失败: %v\n\n建议使用 ssh(action=close, session_id=%s) 关闭此会话，然后重新 connect", err, sessionID)
		}
		reconnectNote = "连接已断开并自动重连\n"
		time.Sleep(2 * time.Second)
	}

	if deps.OnConnected != nil {
		deps.OnConnected(session, session.HostConfig())
	}
	handleBefore := session.PTY()
	linesBefore := session.LineCount()

	if sessionDead {
		if err := mgr.WriteInput(sessionID, actualCommand); err != nil {
			return fmt.Sprintf("%s发送命令失败: %v", reconnectNote, err)
		}
	} else {
		reconnected, err := mgr.WriteInputChecked(sessionID, actualCommand)
		if err != nil {
			return fmt.Sprintf("发送命令失败: %v", err)
		}
		if reconnected {
			reconnectNote = "连接已断开并自动重连\n"
			time.Sleep(2 * time.Second)
		}
	}
	// A swapped PTY restarted the preview buffer at zero; a stale absolute
	// baseline would silently hide the reply.
	if session.PTY() != handleBefore {
		linesBefore = session.LineCount()
	}

	if waitSec > 600 {
		waitSec = 600
	}
	maxWait := time.Duration(waitSec) * time.Second

	newLines, status := mgr.WaitForOutput(sessionID, linesBefore, maxWait)
	output := strings.Join(newLines, "\n")

	hasOutput := false
	for _, line := range newLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "[maclaw]") {
			hasOutput = true
			break
		}
	}
	if hasOutput {
		mgr.RecordExecSuccess(sessionID)
	} else {
		failCount := mgr.RecordExecFailure(sessionID)
		if failCount >= 3 {
			responsive := mgr.CheckShellResponsive(sessionID)
			if !responsive {
				mgr.RemoveSession(sessionID)
				if deps.OnClosed != nil {
					deps.OnClosed(sessionID)
				}
				return fmt.Sprintf("SSH 会话 %s 连续 %d 次执行无响应，shell 可能被挂起的进程锁住。\n"+
					"已自动关闭此会话。请使用 ssh(action=connect, ...) 重新建立连接。\n\n"+
					"如果远程服务器上有挂起的进程（如 sqlite3），重连后可用 `kill` 命令清理",
					sessionID, failCount)
			}
			mgr.RecordExecSuccess(sessionID)
			output = "(前几次命令无响应，已发送 Ctrl+C 恢复 shell。请重新执行命令)"
		}
	}

	if output == "" {
		output = "(无新输出)"
	} else {
		// The agent projector owns the size bound and can spill the original.
		// Cutting head/tail here dropped the middle and could split a rune.
		output = remote.StripLeadingCommandEcho(remote.CompactPtyOutput(output), actualCommand)
		if output == "" {
			output = "(无新输出)"
		}
	}

	if deps.OnExecIteration != nil {
		deps.OnExecIteration(sessionID)
	}

	return fmt.Sprintf("%s[%s] 状态: %s\n$ %s\n%s", reconnectNote, sessionID, string(status), command, output)
}

// shallowCopyStringInterfaceMap copies the top level of a tool-args map.
func shallowCopyStringInterfaceMap(args map[string]interface{}) map[string]interface{} {
	if args == nil {
		return map[string]interface{}{}
	}
	out := make(map[string]interface{}, len(args)+4)
	for k, v := range args {
		out[k] = v
	}
	return out
}

// needsBase64Wrapping reports whether a command is likely to break under
// PTY line-by-line transmission:
// - Both single AND double quotes (nesting makes quoting impossible)
// - Multi-line command with quotes (PTY sends line-by-line, shell may partially execute)
// - Backticks (command substitution, interacts with PTY echo)
func needsBase64Wrapping(command string) bool {
	hasSingle := strings.Contains(command, "'")
	hasDouble := strings.Contains(command, "\"")

	if hasSingle && hasDouble {
		return true
	}
	if strings.Count(command, "\n") > 2 && (hasSingle || hasDouble) {
		return true
	}
	if strings.Contains(command, "`") && (hasSingle || hasDouble) {
		return true
	}
	return false
}

// SSHExecBackground runs a long-running command in the background via nohup.
func SSHExecBackground(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	bgMgr := deps.BGTaskMgr
	if mgr == nil || bgMgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	sessionID := strArg(args, "session_id")
	command := strArg(args, "command")
	if sessionID == "" || command == "" {
		return "错误: exec_background 需要 session_id 和 command 参数"
	}
	if reason := foreignSessionReason(mgr, sessionID, ownerID); reason != "" {
		return reason
	}

	status, _ := mgr.GetSessionStatus(sessionID)
	if status == remote.SessionExited || status == remote.SessionError {
		if err := mgr.ReconnectByID(sessionID); err != nil {
			return fmt.Sprintf("SSH 会话已断开，自动重连失败: %v", err)
		}
		time.Sleep(2 * time.Second)
	}

	if session, ok := mgr.Get(sessionID); ok && deps.OnConnected != nil {
		deps.OnConnected(session, session.HostConfig())
	}

	task, err := bgMgr.SubmitWithOwner(sessionID, command, strArg(args, "task_role"), ownerID)
	if err != nil {
		return fmt.Sprintf("提交后台任务失败: %v", err)
	}

	if deps.OnExecIteration != nil {
		deps.OnExecIteration(sessionID)
	}
	if deps.OnBackgroundTaskSubmitted != nil {
		deps.OnBackgroundTaskSubmitted(task.TaskID, ownerID)
	}

	if task.Reused {
		elapsed := time.Since(task.StartedAt).Round(time.Second)
		return fmt.Sprintf("检测到相同命令的任务已在运行，复用已有任务（避免重复创建）\n"+
			"任务 ID: %s\n"+
			"命令: %s\n"+
			"PID: %s\n"+
			"已运行: %s\n\n"+
			"使用 check_task (task_id=%s) 查看进度",
			task.TaskID, task.Command, task.PID, elapsed, task.TaskID)
	}

	return fmt.Sprintf("后台任务已提交\n"+
		"任务 ID: %s\n"+
		"命令: %s\n"+
		"日志文件: %s\n"+
		"PID: %s\n"+
		"状态: "+runningSessionStatusLabel()+"\n\n"+
		"使用 check_task (task_id=%s) 查看进度\n"+
		"使用 kill_task (task_id=%s) 终止任务\n"+
		"SSH 断连不影响任务执行，重连后可继续查看",
		task.TaskID, task.Command, task.LogFile, task.PID, task.TaskID, task.TaskID)
}

// SSHCheckTask checks the status and latest log output of a background task.
func SSHCheckTask(deps SSHToolDeps, args map[string]interface{}) string {
	if deps.BGTaskMgr == nil {
		return "错误: 无后台任务"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	taskID := strArg(args, "task_id")
	if taskID == "" {
		return "错误: check_task 需要 task_id 参数"
	}

	tailLines := intArg(args, "tail_lines", 50)

	result, err := deps.BGTaskMgr.CheckTaskForOwner(taskID, tailLines, ownerID)
	if err != nil {
		return fmt.Sprintf("check_task failed: %v%s", err, sshBackgroundTaskSnapshot(deps.BGTaskMgr, taskID, ownerID))
	}

	if deps.OnTasksChanged != nil {
		deps.OnTasksChanged()
	}
	return formatSSHBackgroundTaskStatus(result)
}

// SSHListTasks lists all background tasks.
func SSHListTasks(deps SSHToolDeps) string {
	if deps.BGTaskMgr == nil {
		return "当前无后台任务"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	tasks := deps.BGTaskMgr.ListTasksForOwner(ownerID)
	if len(tasks) == 0 {
		return "当前无后台任务"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("后台任务（%d 个）:\n", len(tasks)))
	for _, t := range tasks {
		elapsed := time.Since(t.StartedAt).Round(time.Second)
		statusStr := string(t.Status)
		// 对于从磁盘恢复且超过 2 分钟未验证的 running 任务，标注状态待验证
		if t.Status.IsActive() && !t.LastCheck.IsZero() && time.Since(t.LastCheck) > 2*time.Minute {
			statusStr += " (状态待验证，请用 check_task 确认)"
		}
		sb.WriteString(fmt.Sprintf("  - %s | PID: %s | 状态: %s | 已运行: %s\n    命令: %s\n",
			t.TaskID, t.PID, statusStr, elapsed, t.Command))
		if strings.TrimSpace(t.MirrorFile) != "" {
			sb.WriteString(fmt.Sprintf("    local_mirror: %s\n", t.MirrorFile))
		}
	}
	return sb.String()
}

// SSHKillTask terminates a background task.
func SSHKillTask(deps SSHToolDeps, args map[string]interface{}) string {
	if deps.BGTaskMgr == nil {
		return "错误: 无后台任务"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	taskID := strArg(args, "task_id")
	if taskID == "" {
		return "错误: kill_task 需要 task_id 参数"
	}

	if err := deps.BGTaskMgr.KillTaskForOwner(taskID, ownerID); err != nil {
		return fmt.Sprintf("终止任务失败: %v", err)
	}
	if deps.OnTasksChanged != nil {
		deps.OnTasksChanged()
	}
	return fmt.Sprintf("后台任务 %s 已终止", taskID)
}

// SSHSudoPrepare pre-acquires a sudo token via PTY interaction.
func SSHSudoPrepare(deps SSHToolDeps, args map[string]interface{}) string {
	if deps.BGTaskMgr == nil {
		return "错误: 后台任务管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	sessionID := strArg(args, "session_id")
	if sessionID == "" {
		return "错误: sudo_prepare 需要 session_id 参数"
	}
	if reason := foreignSessionReason(deps.Manager, sessionID, ownerID); reason != "" {
		return reason
	}

	// EnsureSudoToken's message already carries the success/failure detail.
	_, msg := deps.BGTaskMgr.EnsureSudoToken(sessionID)
	return msg
}

// SSHUpload uploads a local file/directory to the remote server via SFTP.
func SSHUpload(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	if mgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}
	sessionID := strArg(args, "session_id")
	localPath := strArg(args, "local_path")
	remotePath := strArg(args, "remote_path")
	if sessionID == "" || localPath == "" || remotePath == "" {
		return "错误: upload 需要 session_id、local_path 和 remote_path 参数"
	}
	if reason := foreignSessionReason(mgr, sessionID, ownerID); reason != "" {
		return reason
	}
	if deps.ResolveLocalPath != nil {
		resolved, rerr := deps.ResolveLocalPath(localPath)
		if rerr != nil {
			return "上传失败: " + rerr.Error()
		}
		localPath = resolved
	}
	result, err := mgr.SFTPTransfer(sessionID, "upload", localPath, remotePath)
	if err != nil {
		return fmt.Sprintf("上传失败: %v", err)
	}
	return fmt.Sprintf("上传完成: %s → %s\n%s", localPath, remotePath, result)
}

// SSHDownload downloads a remote file/directory to local via SFTP.
func SSHDownload(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	if mgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}
	sessionID := strArg(args, "session_id")
	localPath := strArg(args, "local_path")
	remotePath := strArg(args, "remote_path")
	if sessionID == "" || localPath == "" || remotePath == "" {
		return "错误: download 需要 session_id、local_path 和 remote_path 参数"
	}
	if reason := foreignSessionReason(mgr, sessionID, ownerID); reason != "" {
		return reason
	}
	if deps.ResolveLocalPath != nil {
		resolved, rerr := deps.ResolveLocalPath(localPath)
		if rerr != nil {
			return "下载失败: " + rerr.Error()
		}
		localPath = resolved
	}
	result, err := mgr.SFTPTransfer(sessionID, "download", localPath, remotePath)
	if err != nil {
		return fmt.Sprintf("下载失败: %v", err)
	}
	return fmt.Sprintf("下载完成: %s → %s\n%s", remotePath, localPath, result)
}

// SSHList lists all active SSH sessions visible to this owner.
func SSHList(deps SSHToolDeps) string {
	mgr := deps.Manager
	if mgr == nil {
		return "当前无活跃 SSH 会话"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}
	scoped := strings.TrimSpace(ownerID) != ""

	sessions := mgr.List()
	var visible []*remote.SSHManagedSession
	for _, s := range sessions {
		if s == nil || (scoped && !remote.SSHSessionOwnerMatches(s.OwnerID, ownerID)) {
			continue
		}
		visible = append(visible, s)
	}
	if len(visible) == 0 {
		return "当前无活跃 SSH 会话"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("SSH 会话（%d 个）:\n", len(visible)))
	for _, s := range visible {
		summary := s.GetSummary()
		sb.WriteString(fmt.Sprintf("  - %s | %s | 状态: %s\n",
			s.ID, summary.HostLabel, summary.Status))
	}

	poolStats := mgr.Pool().Stats()
	if scoped {
		visibleHosts := make(map[string]struct{}, len(visible))
		for _, s := range visible {
			if hostID := s.GetSummary().HostID; hostID != "" {
				visibleHosts[hostID] = struct{}{}
			}
		}
		for hostID := range poolStats {
			if _, ok := visibleHosts[hostID]; !ok {
				delete(poolStats, hostID)
			}
		}
	}
	if len(poolStats) > 0 {
		sb.WriteString("连接池:\n")
		for hostID, ref := range poolStats {
			sb.WriteString(fmt.Sprintf("  - %s (引用: %d)\n", hostID, ref))
		}
	}
	return sb.String()
}

// SSHClose closes a single SSH session.
func SSHClose(deps SSHToolDeps, args map[string]interface{}) string {
	mgr := deps.Manager
	if mgr == nil {
		return "错误: SSH 会话管理器未初始化"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}

	sessionID := strArg(args, "session_id")
	if sessionID == "" {
		return "错误: close 需要 session_id 参数"
	}
	if reason := foreignSessionReason(mgr, sessionID, ownerID); reason != "" {
		return reason
	}

	_ = mgr.Kill(sessionID)
	mgr.RemoveSession(sessionID)

	if deps.OnClosed != nil {
		deps.OnClosed(sessionID)
	}

	return fmt.Sprintf("SSH 会话 %s 已关闭", sessionID)
}

// SSHCloseAll closes all running SSH sessions visible to this owner.
func SSHCloseAll(deps SSHToolDeps) string {
	mgr := deps.Manager
	if mgr == nil {
		return "当前无 SSH 会话"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}
	scoped := strings.TrimSpace(ownerID) != ""

	sessions := mgr.List()
	running := make([]*remote.SSHManagedSession, 0, len(sessions))
	for _, s := range sessions {
		if s == nil || (scoped && !remote.SSHSessionOwnerMatches(s.OwnerID, ownerID)) {
			continue
		}
		summary := s.GetSummary()
		if isRunningSessionStatus(summary.Status) {
			running = append(running, s)
		}
	}
	if len(running) == 0 {
		return "当前无运行中的 SSH 会话"
	}
	for _, s := range running {
		_ = mgr.Kill(s.ID)
		mgr.RemoveSession(s.ID)
		if deps.OnClosed != nil {
			deps.OnClosed(s.ID)
		}
	}
	return fmt.Sprintf("已关闭 %d 个 SSH 会话", len(running))
}
