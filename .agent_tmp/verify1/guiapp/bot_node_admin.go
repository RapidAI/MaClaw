package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The install form collects one admin account. After desktopd (and MaClawSrv,
// when requested) is up, the GUI initializes that account over SSH. The
// password is not written into the agent prompt or the saved record.
//
// Both panels hash the password with bcrypt, which refuses more than 72
// bytes. desktopd used to advertise 8–128 and then fail the hash with 500.
// MaClawSrv still requires at least 10 bytes
// (POST /api/v1/admin/bootstrap/initialize). The username follows MaClawSrv:
// 3–64 of [a-z0-9._-], so the same value lands on both panels. desktopd
// stores the username as given, so this normalizes to lowercase before
// either call.

const (
	botNodeAdminPassMin        = 8
	botNodeAdminPassMinWithSrv = 10
	botNodeAdminPassMax        = 72
)

// BotNodeAdminInitRequest retries the management-account setup after the
// node is already registered. Password is the SSH login. The admin password
// is entered twice and is not stored.
type BotNodeAdminInitRequest struct {
	ID                   string `json:"id"`
	Password             string `json:"password"`
	AdminUser            string `json:"admin_user"`
	AdminPassword        string `json:"admin_password"`
	AdminPasswordConfirm string `json:"admin_password_confirm"`
}

// botNodeAdminAccount checks the account the operator typed. An empty
// username becomes admin. The two password fields must match.
func botNodeAdminAccount(username, password, confirm string, withSrv bool) (string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		username = "admin"
	}
	if utf8.RuneCountInString(username) < 3 || utf8.RuneCountInString(username) > 64 {
		return "", fmt.Errorf("管理员用户名需要 3 到 64 位，只能用小写字母、数字、点、横线和下划线")
	}
	for _, r := range username {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return "", fmt.Errorf("管理员用户名需要 3 到 64 位，只能用小写字母、数字、点、横线和下划线")
	}
	if password == "" {
		return "", fmt.Errorf("请填写管理员密码，并再输入一次")
	}
	if confirm == "" {
		return "", fmt.Errorf("请再输入一次管理员密码")
	}
	if password != confirm {
		return "", fmt.Errorf("两次输入的管理员密码不一致")
	}
	if strings.ContainsAny(password, "\r\n\x00") {
		return "", fmt.Errorf("管理员密码不能包含换行")
	}
	if len(password) > botNodeAdminPassMax {
		return "", fmt.Errorf("管理员密码不能超过 72 个字节")
	}
	minLen := botNodeAdminPassMin
	if withSrv {
		minLen = botNodeAdminPassMinWithSrv
	}
	if len(password) < minLen {
		return "", fmt.Errorf("管理员密码至少 %d 位", minLen)
	}
	return username, nil
}

// botNodeOptionalAdmin validates an account when either password field is
// set. Both empty means this call does not initialize (a registration retry
// that predates the fields).
func botNodeOptionalAdmin(username, password, confirm string, withSrv bool) (string, string, error) {
	if password == "" && confirm == "" {
		return "", "", nil
	}
	user, err := botNodeAdminAccount(username, password, confirm, withSrv)
	if err != nil {
		return "", "", err
	}
	return user, password, nil
}

const (
	botNodeDesktopAdminBase = "http://127.0.0.1:18081"
	botNodeSrvAdminBase     = "http://127.0.0.1:18080"
)

// botNodeAdminRetryGap is the first pause between attempts when nothing is
// listening yet. A refused connect returns immediately. Later pauses double,
// up to botNodeAdminRetryGapMax. Tests set the first pause to zero.
//
// systemctl reports maclaw-srv active as soon as the process is forked
// (Type=simple). bindServicePort runs near the start of main, and Serve runs
// only after knowledge and semantic startup. A connect in that window is
// already in the accept queue; that attempt stays open instead of being
// retried. See botNodeAdminClient.
var (
	botNodeAdminRetryGap    = 400 * time.Millisecond
	botNodeAdminRetryGapMax = 5 * time.Second
	botNodeAdminMaxAttempts = 8
)

type botNodeAdminCreds struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type botNodeAdminInitBody struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	SetupToken string `json:"setup_token,omitempty"`
}

// botNodeAdminApply posts the account through an HTTP client. Production
// uses the SSH direct-tcpip client, so the peer is loopback on the machine
// and the password never enters a remote shell. The response body is
// discarded: a MaClawSrv login body contains a session token.
func botNodeAdminApply(ctx context.Context, client *http.Client, desktopBase, srvBase, username, password, setupToken string, tokenRead, withSrv bool) error {
	creds := botNodeAdminCreds{Username: username, Password: password}
	codes := map[string]string{}
	code, err := botNodeAdminPost(ctx, client, strings.TrimRight(desktopBase, "/")+"/admin/api/setup", creds)
	codes["desktopd"] = botNodeAdminCode(code, err)
	if codes["desktopd"] == "409" {
		login, loginErr := botNodeAdminPost(ctx, client, strings.TrimRight(desktopBase, "/")+"/admin/api/login", creds)
		codes["desktopd_login"] = botNodeAdminCode(login, loginErr)
	}
	if err := botNodeAdminCodeError("desktopd", codes, "desktopd 管理面板"); err != nil {
		return err
	}
	if !withSrv {
		return nil
	}
	body := botNodeAdminInitBody{Username: username, Password: password, SetupToken: setupToken}
	code, err = botNodeAdminPost(ctx, client, strings.TrimRight(srvBase, "/")+"/api/v1/admin/bootstrap/initialize", body)
	codes["srv"] = botNodeAdminCode(code, err)
	if codes["srv"] == "401" {
		if !tokenRead {
			return fmt.Errorf("MaClawSrv 需要初始化令牌，但没有读到 /etc/maclaw/maclawsrv.env")
		}
		return fmt.Errorf("MaClawSrv 拒绝了初始化令牌")
	}
	if codes["srv"] == "409" {
		login, loginErr := botNodeAdminPost(ctx, client, strings.TrimRight(srvBase, "/")+"/api/v1/admin/auth/login", creds)
		codes["srv_login"] = botNodeAdminCode(login, loginErr)
	}
	return botNodeAdminCodeError("srv", codes, "MaClawSrv")
}

func botNodeAdminCode(code int, err error) string {
	if botNodeAdminSendFinished(err) {
		return "timeout"
	}
	if err != nil || code == 0 {
		return "000"
	}
	return strconv.Itoa(code)
}

// botNodeAdminSendFinished reports that this POST must not be repeated.
// A timeout means the body may already be buffered in the peer's accept
// queue, so Serve can still create the admin account after this attempt
// has failed. A refused connection never reached the process.
func botNodeAdminSendFinished(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var timedOut interface{ Timeout() bool }
	return errors.As(err, &timedOut) && timedOut.Timeout()
}

// botNodeAdminClient drops Client.Timeout. The SSH loopback client is created
// with a 60 second timeout. MaClawSrv binds its port at the start of main and
// calls Serve only after knowledge and semantic startup, so a connected POST
// sits in the accept backlog until then. The server's read deadlines start at
// Accept, and the buffered bytes stay readable. Closing the socket on a 20
// second client timeout lets Serve create the account after the installer has
// counted the attempt as a failure; a later try with another password then
// does not match. The request context is the only deadline.
func botNodeAdminClient(client *http.Client) *http.Client {
	if client == nil || client.Timeout == 0 {
		return client
	}
	detached := *client
	detached.Timeout = 0
	return &detached
}

func botNodeAdminGrowGap(gap time.Duration) time.Duration {
	if gap <= 0 {
		return 0
	}
	gap *= 2
	if gap > botNodeAdminRetryGapMax {
		return botNodeAdminRetryGapMax
	}
	return gap
}

func botNodeAdminWait(ctx context.Context, gap time.Duration) error {
	if gap <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(gap)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func botNodeAdminPost(ctx context.Context, client *http.Client, url string, payload any) (int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	client = botNodeAdminClient(client)
	gap := botNodeAdminRetryGap
	var last error
	for attempt := 0; attempt < botNodeAdminMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if attempt > 0 {
			if err := botNodeAdminWait(ctx, gap); err != nil {
				return 0, err
			}
			gap = botNodeAdminGrowGap(gap)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			last = err
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if botNodeAdminSendFinished(err) {
				return 0, err
			}
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			last = fmt.Errorf("http %d", resp.StatusCode)
			continue
		default:
			return resp.StatusCode, nil
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return 0, last
}

func botNodeAdminCodeError(name string, codes map[string]string, label string) error {
	switch codes[name] {
	case "200", "201":
		return nil
	case "409":
		switch codes[name+"_login"] {
		case "200", "201":
			return nil
		case "401", "403":
			return fmt.Errorf("%s已经有管理员账号，这次的密码对不上", label)
		case "429":
			return fmt.Errorf("%s登录尝试太频繁，稍后再初始化", label)
		case "", "000", "timeout":
			return fmt.Errorf("%s已经有管理员账号，但这次登录没有完成", label)
		default:
			return fmt.Errorf("%s已经有管理员账号，但没能用这次的密码登录", label)
		}
	case "400":
		return fmt.Errorf("%s拒绝了这个管理员账号", label)
	case "403":
		return fmt.Errorf("%s只允许在服务器本机初始化管理员", label)
	case "429":
		return fmt.Errorf("%s登录尝试太频繁，稍后再初始化", label)
	case "timeout":
		return fmt.Errorf("%s没有在限时内完成管理员初始化", label)
	case "", "000":
		return fmt.Errorf("%s还没有起来，管理员账号没有初始化", label)
	default:
		return fmt.Errorf("%s管理员账号没有初始化", label)
	}
}

func (a *App) initBotNodeAdmin(rec BotNodeRecord, sshPassword string, privilege desktopNodePrivilege, adminUser, adminPassword string) error {
	conn, err := dialDesktopNodeSSH(rec.Host, rec.Port, rec.User, sshPassword, rec.HostKey)
	if err != nil {
		return fmt.Errorf("连不上这台服务器，管理员账号没有初始化")
	}
	defer conn.Close()
	token := ""
	tokenRead := true
	if rec.WithSrv {
		token, tokenRead = botNodeAdminReadSetupToken(conn, privilege, sshPassword)
	}
	client := conn.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	return botNodeAdminApply(ctx, client, botNodeDesktopAdminBase, botNodeSrvAdminBase, adminUser, adminPassword, token, tokenRead, rec.WithSrv)
}

const (
	botNodeAdminTokenBegin = "__MACLAW_SETUP_TOKEN_BEGIN__"
	botNodeAdminTokenEnd   = "__MACLAW_SETUP_TOKEN_END__"
)

// botNodeAdminTokenCommand prints only MACLAW_ADMIN_SETUP_TOKEN, between
// markers. The file is mode 600. A bare `sed | tail` exits 0 when sed cannot
// read it, which used to look like "no token configured" and then fail
// initialize as a rejected token. Text outside the markers (a sudo banner on
// stdout) is not the token. The command contains no secret.
func botNodeAdminTokenCommand() string {
	return `f=/etc/maclaw/maclawsrv.env
[ -r "$f" ] || exit 1
printf '%s\n' ` + botNodeAdminTokenBegin + `
sed -n 's/^MACLAW_ADMIN_SETUP_TOKEN=//p' "$f" | tail -n 1
printf '%s\n' ` + botNodeAdminTokenEnd + `
`
}

func botNodeAdminReadSetupToken(conn *desktopNodeSSH, privilege desktopNodePrivilege, sshPassword string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := conn.run(ctx, botNodeAdminTokenCommand(), privilege, sshPassword)
	if err != nil {
		return "", false
	}
	return botNodeAdminToken(out)
}

func botNodeAdminToken(out string) (string, bool) {
	out = strings.ReplaceAll(out, "\r\n", "\n")
	begin := strings.Index(out, botNodeAdminTokenBegin)
	if begin < 0 {
		return "", false
	}
	rest := out[begin+len(botNodeAdminTokenBegin):]
	end := strings.Index(rest, botNodeAdminTokenEnd)
	if end < 0 {
		return "", false
	}
	token := ""
	for _, line := range strings.Split(rest[:end], "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			token = line
		}
	}
	return botNodeAdminUnquote(token), true
}

func botNodeAdminUnquote(token string) string {
	if len(token) >= 2 {
		if (token[0] == '"' && token[len(token)-1] == '"') || (token[0] == '\'' && token[len(token)-1] == '\'') {
			token = strings.TrimSpace(token[1 : len(token)-1])
		}
	}
	return token
}

// InitBotNodeAdmin sets the management account on a node that is already
// registered. The install keeps going when this step fails; this is the retry.
func (a *App) InitBotNodeAdmin(req BotNodeAdminInitRequest) (*BotNodeRecord, error) {
	if strings.TrimSpace(req.Password) == "" {
		return nil, fmt.Errorf("请填写 SSH 密码")
	}
	id := strings.TrimSpace(req.ID)
	botNodeMu.Lock()
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		return nil, err
	}
	var rec BotNodeRecord
	found := false
	for _, old := range records {
		if old.ID == id {
			rec = old
			found = true
			break
		}
	}
	botNodeMu.Unlock()
	if !found {
		return nil, fmt.Errorf("找不到这台 Bot 节点")
	}
	if rec.NodeID == "" {
		return nil, fmt.Errorf("这台机器还没有注册到 Hub")
	}
	if rec.AdminReady {
		return nil, fmt.Errorf("管理员账号已经初始化")
	}
	if botNodeBusy(rec.Status) && botNodeJobLive(rec.ID) {
		return nil, fmt.Errorf("这台机器正在安装 Bot 节点")
	}
	adminUser, err := botNodeAdminAccount(req.AdminUser, req.AdminPassword, req.AdminPasswordConfirm, rec.WithSrv)
	if err != nil {
		return nil, err
	}
	conn, err := dialDesktopNodeSSH(rec.Host, rec.Port, rec.User, req.Password, rec.HostKey)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败: %v", err)
	}
	privilege, privErr := chooseBotNodePrivilege(conn, rec.CanSudo)
	conn.Close()
	if privErr != nil {
		return nil, privErr
	}
	if !claimBotNodeJob(rec.ID) {
		return nil, fmt.Errorf("这台机器正在安装 Bot 节点")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	botNodeMu.Lock()
	records, err = a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		releaseBotNodeJob(rec.ID)
		return nil, err
	}
	updated := false
	for i := range records {
		if records[i].ID != rec.ID {
			continue
		}
		if records[i].AdminReady {
			botNodeMu.Unlock()
			releaseBotNodeJob(rec.ID)
			return nil, fmt.Errorf("管理员账号已经初始化")
		}
		records[i].Status = botNodeStatusInitializing
		records[i].Message = "正在初始化管理员账号"
		records[i].AdminUser = adminUser
		records[i].JobStartedAt = now
		records[i].UpdatedAt = now
		rec = records[i]
		updated = true
		break
	}
	if !updated {
		botNodeMu.Unlock()
		releaseBotNodeJob(rec.ID)
		return nil, fmt.Errorf("找不到这台 Bot 节点")
	}
	err = a.saveBotNodes(records)
	botNodeMu.Unlock()
	if err != nil {
		releaseBotNodeJob(rec.ID)
		return nil, err
	}
	a.emitEvent(botNodeEvent, "")
	go a.finishBotNodeAdmin(rec, req.Password, privilege, adminUser, req.AdminPassword)
	out := rec
	return &out, nil
}

func (a *App) finishBotNodeAdmin(rec BotNodeRecord, sshPassword string, privilege desktopNodePrivilege, adminUser, adminPassword string) {
	defer releaseBotNodeJob(rec.ID)
	err := a.initBotNodeAdmin(rec, sshPassword, privilege, adminUser, adminPassword)
	a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
		r.AdminUser = adminUser
		r.JobStartedAt = ""
		if err != nil {
			r.Status = botNodeStatusFailed
			r.AdminReady = false
			r.Message = "管理员账号没有初始化。" + OpsScrub(err.Error())
			return
		}
		r.Status = botNodeStatusReady
		r.AdminReady = true
		r.Message = "管理员账号已初始化"
	})
}
