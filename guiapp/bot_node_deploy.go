package guiapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// A bot node installed from the tools page. The enroll code belongs to one
// tenant on one Hub. HubURL names that Hub; the code names the tenant.
// Access is private (intranet tunnel) or public (a browser-facing URL in
// front of the same tunnel). After desktopd is healthy, botnode exchanges
// the code and writes node_id. The SSH password and the enroll code are
// not stored.

const (
	botNodeFile  = "bot_nodes.json"
	botNodeEvent = "bot-nodes-changed"

	botNodeStatusDeploying    = "deploying"
	botNodeStatusRegistering  = "registering"
	botNodeStatusInitializing = "initializing"
	botNodeStatusUpgrading    = "upgrading"
	botNodeStatusReady        = "ready"
	botNodeStatusFailed       = "failed"
)

// BotNodeDeployRequest is the tools-page form. EnrollCode is the 16-hex
// code an admin generates on HubURL under Bot 节点. It is used once, after
// desktopd is healthy, to register this machine into that Hub's tenant.
// Access is "private" or "public". Public also needs PublicURL.
type BotNodeDeployRequest struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	CanSudo  bool   `json:"can_sudo"`
	WithSrv  bool   `json:"with_srv"`
	// SrvSource says which MaClawSrv the node serves: "existing" reuses
	// the one already installed on that machine, "install" puts a new one
	// there, "none" runs no srv. Empty is auto: probe the machine and
	// reuse what is already there.
	SrvSource            string `json:"srv_source"`
	HubURL               string `json:"hub_url"`
	Access               string `json:"access"`
	PublicURL            string `json:"public_url"`
	EnrollCode           string `json:"enroll_code"`
	AdminUser            string `json:"admin_user"`
	AdminPassword        string `json:"admin_password"`
	AdminPasswordConfirm string `json:"admin_password_confirm"`
}

// BotNodeEnrollRequest retries registration with a new code. A code lasts
// three hours and is spent on the first enroll attempt. An expired or used
// code must not be retried. HubURL, when set, replaces the Hub stored on
// the record. Access, when set, is "private" or "public".
type BotNodeEnrollRequest struct {
	ID                   string `json:"id"`
	Password             string `json:"password"`
	EnrollCode           string `json:"enroll_code"`
	HubURL               string `json:"hub_url"`
	Access               string `json:"access"`
	PublicURL            string `json:"public_url"`
	AdminUser            string `json:"admin_user"`
	AdminPassword        string `json:"admin_password"`
	AdminPasswordConfirm string `json:"admin_password_confirm"`
}

// BotNodeUpgradeRequest updates desktopd, botnode, and (when installed)
// MaClawSrv on an already-registered node without re-enrolling or resetting
// secrets or admin accounts. Password is the SSH login and is not stored.
type BotNodeUpgradeRequest struct {
	ID       string `json:"id"`
	Password string `json:"password"`
}

// BotNodeRecord is one private node this GUI asked an agent to install.
type BotNodeRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	HostKey string `json:"host_key,omitempty"`
	CanSudo bool   `json:"can_sudo,omitempty"`
	WithSrv bool   `json:"with_srv,omitempty"`
	// SrvSource is the resolved source: which MaClawSrv this node serves.
	SrvSource string `json:"srv_source,omitempty"`
	// SrvVersion is the version of the srv this node reuses, when it reuses one.
	SrvVersion   string `json:"srv_version,omitempty"`
	HubURL       string `json:"hub_url,omitempty"`
	Public       bool   `json:"public,omitempty"`
	PublicURL    string `json:"public_url,omitempty"`
	NodeID       string `json:"node_id,omitempty"`
	AdminUser    string `json:"admin_user,omitempty"`
	AdminReady   bool   `json:"admin_ready,omitempty"`
	Status       string `json:"status"`
	Message      string `json:"message,omitempty"`
	TaskPath     string `json:"task_path,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	JobStartedAt string `json:"job_started_at,omitempty"`
}

var botNodeMu sync.Mutex

var botNodeJobs sync.Map

func claimBotNodeJob(id string) bool {
	_, loaded := botNodeJobs.LoadOrStore(id, struct{}{})
	return !loaded
}

func releaseBotNodeJob(id string) { botNodeJobs.Delete(id) }

func botNodeJobLive(id string) bool {
	_, ok := botNodeJobs.Load(id)
	return ok
}

func (a *App) botNodePath() string {
	dir := ""
	if a != nil {
		dir = a.GetDataDir()
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".maclaw")
	}
	return filepath.Join(dir, botNodeFile)
}

func (a *App) loadBotNodes() ([]BotNodeRecord, error) {
	path := a.botNodePath()
	return loadBotNodesSQLite(filepath.Dir(path), path)
}

func (a *App) saveBotNodes(records []BotNodeRecord) error {
	path := a.botNodePath()
	err := saveBotNodesSQLite(filepath.Dir(path), records)
	botNodeJobCache.clear()
	return err
}

// ListBotNodes returns private-node installs. A record left busy by a crash
// is marked failed so the same machine can be started again.
func (a *App) ListBotNodes() ([]BotNodeRecord, error) {
	botNodeMu.Lock()
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		return nil, err
	}
	records, repaired := settleBotNodeJobs(records)
	if repaired {
		err = a.saveBotNodes(records)
	}
	botNodeMu.Unlock()
	if err != nil {
		return nil, err
	}
	if repaired {
		a.emitEvent(botNodeEvent, "")
	}
	return records, nil
}

// ClearBotNodeResult drops one finished install from the list.
func (a *App) ClearBotNodeResult(id string) error {
	botNodeMu.Lock()
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		return err
	}
	next := records[:0]
	for _, rec := range records {
		if rec.ID == id && !botNodeBusy(rec.Status) {
			continue
		}
		next = append(next, rec)
	}
	err = a.saveBotNodes(next)
	botNodeMu.Unlock()
	if err != nil {
		return err
	}
	a.emitEvent(botNodeEvent, "")
	return nil
}

func botNodeBusy(status string) bool {
	return status == botNodeStatusDeploying || status == botNodeStatusRegistering || status == botNodeStatusInitializing || status == botNodeStatusUpgrading
}

func botNodeHostBusy(records []BotNodeRecord, exceptID, host string, port int) bool {
	if port <= 0 {
		port = 22
	}
	for _, old := range records {
		oldPort := old.Port
		if oldPort <= 0 {
			oldPort = 22
		}
		if old.ID != exceptID && old.Host == host && oldPort == port && botNodeBusy(old.Status) {
			return true
		}
	}
	return false
}

func settleBotNodeJobs(records []BotNodeRecord) ([]BotNodeRecord, bool) {
	changed := false
	now := time.Now().UTC().Format(time.RFC3339)
	for i := range records {
		if botNodeBusy(records[i].Status) && !botNodeJobLive(records[i].ID) {
			switch records[i].Status {
			case botNodeStatusInitializing:
				records[i].Message = "上次的管理员初始化已中断，请再初始化一次"
			case botNodeStatusUpgrading:
				records[i].Message = "上次更新已中断，请重新更新"
			default:
				records[i].Message = "上次部署已中断，请重新开始"
			}
			records[i].Status = botNodeStatusFailed
			records[i].JobStartedAt = ""
			records[i].UpdatedAt = now
			changed = true
		}
	}
	return records, changed
}

func (a *App) listLocalBotNodeJobs() []LocalDesktopJob {
	botNodeMu.Lock()
	jobs, repaired, err := a.botNodeJobsLocked()
	botNodeMu.Unlock()
	if err != nil {
		return nil
	}
	if repaired {
		a.emitEvent(botNodeEvent, "")
	}
	return jobs
}

func (a *App) botNodeJobsLocked() ([]LocalDesktopJob, bool, error) {
	path := a.botNodePath()
	info, missing, statErr := statForJobCache(path)
	if statErr == nil {
		if jobs, ok := botNodeJobCache.reuse(path, info, missing, botNodeJobLive); ok {
			return jobs, false, nil
		}
	}
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeJobCache.clear()
		return nil, false, err
	}
	var repaired bool
	records, repaired = settleBotNodeJobs(records)
	if repaired {
		if err := a.saveBotNodes(records); err != nil {
			botNodeJobCache.clear()
			return nil, false, err
		}
	}
	jobs, busy := botNodeJobsFrom(records)
	botNodeJobCache.remember(path, jobs, busy)
	return cloneLocalDesktopJobs(jobs), repaired, nil
}

func botNodeJobsFrom(records []BotNodeRecord) ([]LocalDesktopJob, []string) {
	out := make([]LocalDesktopJob, 0)
	var busy []string
	for _, rec := range records {
		if !botNodeBusy(rec.Status) {
			continue
		}
		busy = append(busy, rec.ID)
		started := rec.JobStartedAt
		if started == "" {
			started = rec.UpdatedAt
		}
		titlePrefix := "部署 MBot 节点 · "
		if rec.Status == botNodeStatusUpgrading {
			titlePrefix = "更新 MBot 节点 · "
		}
		out = append(out, LocalDesktopJob{
			ID:        rec.ID,
			Title:     titlePrefix + rec.User + "@" + rec.Host,
			Status:    rec.Status,
			StartedAt: started,
		})
	}
	return out, busy
}

// DeployBotNode installs desktopd (and optionally MaClawSrv) and registers
// the machine into the tenant that issued the enroll code on req.HubURL.
func (a *App) DeployBotNode(req BotNodeDeployRequest) (*BotNodeRecord, error) {
	req.Host = strings.TrimSpace(req.Host)
	req.User = strings.TrimSpace(req.User)
	req.Name = strings.TrimSpace(req.Name)
	if req.Port <= 0 {
		req.Port = 22
	}
	code, err := botNodeEnrollCode(req.EnrollCode)
	if err != nil {
		return nil, err
	}
	if req.Host == "" || req.User == "" || req.Password == "" {
		return nil, fmt.Errorf("请填写 IP、用户名、密码和注册码")
	}
	if req.Port > 65535 || strings.ContainsAny(req.Host, " /@\\") || strings.ContainsAny(req.User, " :/@\\'\"") {
		return nil, fmt.Errorf("SSH 地址或用户名无效")
	}
	if utf8.RuneCountInString(req.Name) > 80 {
		return nil, fmt.Errorf("名称不能超过 80 个字")
	}
	if req.Name == "" {
		req.Name = req.User + "@" + req.Host
	}
	public, publicURL, err := botNodeAccess(req.Access, req.PublicURL)
	if err != nil {
		return nil, err
	}
	docHub, err := a.resolveBotNodeHub(req.HubURL, "")
	if err != nil {
		return nil, err
	}
	adminUser, err := botNodeAdminAccount(req.AdminUser, req.AdminPassword, req.AdminPasswordConfirm, req.WithSrv)
	if err != nil {
		return nil, err
	}
	conn, err := dialDesktopNodeSSH(req.Host, req.Port, req.User, req.Password, "")
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败: %v", err)
	}
	privilege, privErr := chooseBotNodePrivilege(conn, req.CanSudo)
	hostKey := conn.hostKey
	// The machine may already run a MaClawSrv. Reusing it is the default:
	// installing a second one changes a machine behind the user's back.
	srvSource := botNodeSrvSourceInstall
	var srvProbe BotNodeSrvProbe
	if privErr == nil {
		probe, probeErr := a.probeBotNodeSrvConn(conn, req.Password, privilege)
		srvProbe = probe
		resolved, sourceErr := botNodeSrvSourceFor(req.SrvSource, req.WithSrv, probe, probeErr)
		if sourceErr != nil {
			conn.Close()
			return nil, sourceErr
		}
		srvSource = resolved
	}
	conn.Close()
	if privErr != nil {
		return nil, privErr
	}
	idRaw := make([]byte, 4)
	if _, err := rand.Read(idRaw); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rec := BotNodeRecord{
		ID:           "bn_" + hex.EncodeToString(idRaw),
		Name:         req.Name,
		Host:         req.Host,
		Port:         req.Port,
		User:         req.User,
		HostKey:      hostKey,
		CanSudo:      req.CanSudo,
		WithSrv:      srvSource != botNodeSrvSourceNone,
		SrvSource:    srvSource,
		SrvVersion:   srvProbe.Version,
		HubURL:       docHub,
		Public:       public,
		PublicURL:    publicURL,
		AdminUser:    adminUser,
		Status:       botNodeStatusDeploying,
		Message:      "agent 正在安装，desktopd 健康后再向 Hub 注册",
		JobStartedAt: now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := a.insertBotNode(rec); err != nil {
		return nil, err
	}
	go a.runBotNode(rec, req.Password, privilege, code, false, adminUser, req.AdminPassword)
	out := rec
	return &out, nil
}

// RegisterBotNode sends a new enroll code after desktopd is already installed.
// The previous code is not reused.
func (a *App) RegisterBotNode(req BotNodeEnrollRequest) (*BotNodeRecord, error) {
	code, err := botNodeEnrollCode(req.EnrollCode)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Password) == "" {
		return nil, fmt.Errorf("请填写 SSH 密码和新的注册码")
	}
	updateAccess := strings.TrimSpace(req.Access) != ""
	var public bool
	var publicURL string
	if updateAccess {
		public, publicURL, err = botNodeAccess(req.Access, req.PublicURL)
		if err != nil {
			return nil, err
		}
	}
	botNodeMu.Lock()
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		return nil, err
	}
	var rec BotNodeRecord
	found := false
	for _, old := range records {
		if old.ID == strings.TrimSpace(req.ID) {
			rec = old
			found = true
			break
		}
	}
	botNodeMu.Unlock()
	if !found {
		return nil, fmt.Errorf("找不到这台 Bot 节点")
	}
	docHub, err := a.resolveBotNodeHub(req.HubURL, rec.HubURL)
	if err != nil {
		return nil, err
	}
	adminUser, adminPassword, err := botNodeOptionalAdmin(req.AdminUser, req.AdminPassword, req.AdminPasswordConfirm, rec.WithSrv)
	if err != nil {
		return nil, err
	}
	if rec.NodeID != "" {
		return nil, fmt.Errorf("这台机器已经注册到 Hub")
	}
	if botNodeBusy(rec.Status) && botNodeJobLive(rec.ID) {
		return nil, fmt.Errorf("这台机器正在安装 Bot 节点")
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
	records, settled := settleBotNodeJobs(records)
	updated := false
	for i := range records {
		if records[i].ID != rec.ID {
			continue
		}
		if records[i].NodeID != "" {
			if settled {
				_ = a.saveBotNodes(records)
			}
			botNodeMu.Unlock()
			releaseBotNodeJob(rec.ID)
			if settled {
				a.emitEvent(botNodeEvent, "")
			}
			return nil, fmt.Errorf("这台机器已经注册到 Hub")
		}
		if botNodeHostBusy(records, rec.ID, rec.Host, rec.Port) {
			if settled {
				_ = a.saveBotNodes(records)
			}
			botNodeMu.Unlock()
			releaseBotNodeJob(rec.ID)
			if settled {
				a.emitEvent(botNodeEvent, "")
			}
			return nil, fmt.Errorf("这台机器正在安装 Bot 节点")
		}
		records[i].Status = botNodeStatusRegistering
		records[i].Message = "正在用新注册码向 Hub 注册"
		records[i].HubURL = docHub
		if updateAccess {
			records[i].Public = public
			records[i].PublicURL = publicURL
		}
		if adminUser != "" {
			records[i].AdminUser = adminUser
		}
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
	go a.runBotNode(rec, req.Password, privilege, code, true, adminUser, adminPassword)
	out := rec
	return &out, nil
}

// UpgradeBotNode launches an ops agent to rebuild and restart desktopd,
// botnode, and (when configured) MaClawSrv on an already-registered node.
// Existing Hub registration, tokens, env files, and admin accounts stay intact.
func (a *App) UpgradeBotNode(req BotNodeUpgradeRequest) (*BotNodeRecord, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return nil, fmt.Errorf("找不到这台 Bot 节点")
	}
	if req.Password == "" {
		return nil, fmt.Errorf("请填写 SSH 密码")
	}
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
	if strings.TrimSpace(rec.NodeID) == "" {
		return nil, fmt.Errorf("这台机器还没有注册到 Hub，请先完成安装和注册")
	}
	if botNodeBusy(rec.Status) && botNodeJobLive(rec.ID) {
		return nil, fmt.Errorf("这台机器正在执行任务")
	}
	docHub, err := a.resolveBotNodeHub("", rec.HubURL)
	if err != nil {
		return nil, err
	}
	port := rec.Port
	if port <= 0 {
		port = 22
	}
	conn, err := dialDesktopNodeSSH(rec.Host, port, rec.User, req.Password, rec.HostKey)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败: %v", err)
	}
	hostKey := conn.hostKey
	privilege, privErr := chooseBotNodePrivilege(conn, rec.CanSudo)
	conn.Close()
	if privErr != nil {
		return nil, privErr
	}
	if !claimBotNodeJob(rec.ID) {
		return nil, fmt.Errorf("这台机器正在执行任务")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	botNodeMu.Lock()
	records, err = a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		releaseBotNodeJob(rec.ID)
		return nil, err
	}
	records, settled := settleBotNodeJobs(records)
	updated := false
	for i := range records {
		if records[i].ID != rec.ID {
			continue
		}
		if strings.TrimSpace(records[i].NodeID) == "" {
			if settled {
				_ = a.saveBotNodes(records)
			}
			botNodeMu.Unlock()
			releaseBotNodeJob(rec.ID)
			if settled {
				a.emitEvent(botNodeEvent, "")
			}
			return nil, fmt.Errorf("这台机器还没有注册到 Hub，请先完成安装和注册")
		}
		if botNodeHostBusy(records, rec.ID, rec.Host, port) {
			if settled {
				_ = a.saveBotNodes(records)
			}
			botNodeMu.Unlock()
			releaseBotNodeJob(rec.ID)
			if settled {
				a.emitEvent(botNodeEvent, "")
			}
			return nil, fmt.Errorf("这台机器正在执行任务")
		}
		records[i].Status = botNodeStatusUpgrading
		records[i].Message = "agent 正在更新节点软件"
		records[i].HubURL = docHub
		if records[i].HostKey == "" && hostKey != "" {
			records[i].HostKey = hostKey
		}
		if records[i].Port <= 0 {
			records[i].Port = port
		}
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
	go a.runBotNodeUpgrade(rec, req.Password, privilege)
	out := rec
	return &out, nil
}

func (a *App) insertBotNode(rec BotNodeRecord) error {
	if !claimBotNodeJob(rec.ID) {
		return fmt.Errorf("这台机器正在安装 Bot 节点")
	}
	botNodeMu.Lock()
	records, err := a.loadBotNodes()
	if err != nil {
		botNodeMu.Unlock()
		releaseBotNodeJob(rec.ID)
		return err
	}
	records, repaired := settleBotNodeJobs(records)
	if botNodeHostBusy(records, rec.ID, rec.Host, rec.Port) {
		if repaired {
			if err := a.saveBotNodes(records); err != nil {
				botNodeMu.Unlock()
				releaseBotNodeJob(rec.ID)
				return err
			}
		}
		botNodeMu.Unlock()
		releaseBotNodeJob(rec.ID)
		if repaired {
			a.emitEvent(botNodeEvent, "")
		}
		return fmt.Errorf("这台机器正在安装 Bot 节点")
	}
	records = append(records, rec)
	err = a.saveBotNodes(records)
	botNodeMu.Unlock()
	if err != nil {
		releaseBotNodeJob(rec.ID)
		return err
	}
	a.emitEvent(botNodeEvent, "")
	return nil
}

// resolveBotNodeHub uses the address typed on the form. A retry with an
// empty address keeps the Hub already stored on the record. Only a blank
// install with nothing stored falls back to the Hub this desktop is
// connected to.
func (a *App) resolveBotNodeHub(explicit, stored string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return botNodeHubAddress(explicit)
	}
	if strings.TrimSpace(stored) != "" {
		return botNodeHubAddress(stored)
	}
	return a.botNodeHubURL()
}

func (a *App) botNodeHubURL() (string, error) {
	docHub, _, hubErr := a.getHubCredentials()
	docHub = strings.TrimRight(strings.TrimSpace(docHub), "/")
	if docHub == "" {
		if hubErr != nil {
			return "", fmt.Errorf("请填写 Hub 地址。这台电脑也还没有连接 Hub: %v", hubErr)
		}
		return "", fmt.Errorf("请填写 Hub 地址")
	}
	return botNodeHubAddress(docHub)
}

// botNodeHubAddress checks the Hub the node will register with. The enroll
// code is only valid on that Hub, for the tenant that issued it.
func botNodeHubAddress(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", fmt.Errorf("Hub 地址必须是 http:// 或 https:// 开头，例如 https://hub.example.com")
	}
	if u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", fmt.Errorf("Hub 地址只写到主机，不要带路径或参数")
	}
	u.Path = ""
	return u.String(), nil
}

// botNodeSameHub reports whether both addresses are the same Hub. botnode
// uses the same comparison before it will keep a saved node secret.
func botNodeSameHub(a, b string) bool {
	return edgelink.SameHubURL(a, b)
}

func botNodeURLPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// botNodeAccess is private (intranet tunnel) or public (same tunnel, plus a
// browser-facing URL). An empty access is private.
func botNodeAccess(access, publicURL string) (bool, string, error) {
	switch strings.ToLower(strings.TrimSpace(access)) {
	case "", "private", "intranet":
		return false, "", nil
	case "public":
		parsed, err := botNodePublicURL(publicURL)
		if err != nil {
			return false, "", err
		}
		return true, parsed, nil
	default:
		return false, "", fmt.Errorf("接入方式只能是私有或公网")
	}
}

func botNodePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", fmt.Errorf("公网节点要填写对外地址，以 http:// 或 https:// 开头")
	}
	if strings.Contains(u.Path, "..") || strings.Contains(u.Path, `\`) {
		return "", fmt.Errorf("公网节点要填写对外地址，以 http:// 或 https:// 开头")
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

func botNodePublicHost(publicURL string) string {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// botNodeSamePublicURL compares the browser address. The default port may
// be written on only one side. The path stays significant.
func botNodeSamePublicURL(a, b string) bool {
	left, leftErr := url.Parse(strings.TrimSpace(a))
	right, rightErr := url.Parse(strings.TrimSpace(b))
	if leftErr != nil || rightErr != nil || left.Host == "" || right.Host == "" {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Hostname(), right.Hostname()) &&
		botNodeURLPort(left) == botNodeURLPort(right) &&
		strings.TrimRight(left.Path, "/") == strings.TrimRight(right.Path, "/") &&
		left.RawQuery == right.RawQuery
}

func botNodeEnrollCode(code string) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) != 16 || strings.Trim(code, "0123456789ABCDEF") != "" {
		return "", fmt.Errorf("注册码无效。向 Hub 管理员要 16 位注册码")
	}
	return code, nil
}

func chooseBotNodePrivilege(conn *desktopNodeSSH, canSudo bool) (desktopNodePrivilege, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := conn.exec(ctx, "id -u", ""); err == nil && strings.TrimSpace(out) == "0" {
		return desktopNodePrivilege{root: true}, nil
	}
	if !canSudo {
		return desktopNodePrivilege{}, fmt.Errorf("登录用户不是 root。这台机器可以 sudo 时请勾选")
	}
	if out, err := conn.exec(ctx, "sudo -S -p '' id -u", conn.password+"\n"); err == nil && strings.TrimSpace(lastLine(out)) == "0" {
		return desktopNodePrivilege{sudo: true}, nil
	}
	return desktopNodePrivilege{}, fmt.Errorf("这个密码不能 sudo 到 root")
}

func (a *App) runBotNode(rec BotNodeRecord, password string, privilege desktopNodePrivilege, code string, enrollOnly bool, adminUser, adminPassword string) {
	defer releaseBotNodeJob(rec.ID)
	label := "maclaw-botnode-" + strings.TrimPrefix(rec.ID, "bn_")
	registerEphemeralSSHHost(corelib.SSHHostEntry{
		Label: label, Host: rec.Host, Port: rec.Port, User: rec.User,
		AuthMethod: "password", Password: password,
	})
	defer unregisterEphemeralSSHHost(label)
	display := botNodeDisplay(rec.User, rec.Host)
	var registeredID string
	_, err := RunOpsAgent(a, OpsAgentJob{
		Name:    "部署 MBot 节点 · " + rec.User + "@" + rec.Host,
		Display: display,
		Prompt:  botNodePrompt(rec, password, privilege, code, enrollOnly),
		Marker:  "BOTNODE_INSTALL",
		Budget:  90 * time.Minute,
		Every:   45 * time.Second,
		Log:     func(step, detail string) { a.botNodeMessage(rec.ID, step+": "+detail) },
		OnTask: func(projectPath string) {
			a.updateBotNode(rec.ID, func(r *BotNodeRecord) { r.TaskPath = projectPath })
		},
		OnWaiting: func(string) {
			a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
				r.Status = botNodeStatusRegistering
				r.Message = "agent 已结束，等待向 Hub 注册"
			})
		},
		Probe: func(agentDone bool, verdict string) error {
			if agentDone && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(verdict)), "FAILED") {
				return errors.New(strings.TrimSpace(verdict))
			}
			id, err := a.probeBotNode(rec, password, privilege, agentDone)
			if err == nil {
				registeredID = id
			}
			return err
		},
		Fatal: func(err error) bool {
			return err != nil && !strings.Contains(err.Error(), "正在")
		},
	})
	if err != nil {
		a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
			r.Status = botNodeStatusFailed
			r.Message = OpsScrub(err.Error())
			r.JobStartedAt = ""
		})
		return
	}
	if adminPassword != "" {
		a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
			if registeredID != "" {
				r.NodeID = registeredID
			}
			if adminUser != "" {
				r.AdminUser = adminUser
			}
			r.Status = botNodeStatusInitializing
			r.Message = "正在初始化管理员账号"
		})
		if initErr := a.initBotNodeAdmin(rec, password, privilege, adminUser, adminPassword); initErr != nil {
			a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
				r.Status = botNodeStatusFailed
				if registeredID != "" {
					r.NodeID = registeredID
				}
				r.AdminUser = adminUser
				r.AdminReady = false
				r.Message = "已注册到 Hub。" + OpsScrub(initErr.Error())
				r.JobStartedAt = ""
			})
			return
		}
	}
	a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
		r.Status = botNodeStatusReady
		if registeredID != "" {
			r.NodeID = registeredID
		}
		if adminUser != "" {
			r.AdminUser = adminUser
		}
		r.AdminReady = adminPassword != ""
		if adminPassword != "" {
			r.Message = "已安装并注册到 Hub，管理员账号已初始化"
		} else {
			r.Message = "已安装并注册到 Hub"
		}
		r.JobStartedAt = ""
	})
}

func (a *App) runBotNodeUpgrade(rec BotNodeRecord, password string, privilege desktopNodePrivilege) {
	defer releaseBotNodeJob(rec.ID)
	label := "maclaw-botnode-" + strings.TrimPrefix(rec.ID, "bn_")
	registerEphemeralSSHHost(corelib.SSHHostEntry{
		Label: label, Host: rec.Host, Port: rec.Port, User: rec.User,
		AuthMethod: "password", Password: password,
	})
	defer unregisterEphemeralSSHHost(label)
	display := botNodeUpgradeDisplay(rec.User, rec.Host)
	var verifiedID string
	_, err := RunOpsAgent(a, OpsAgentJob{
		Name:    "更新 MBot 节点 · " + rec.User + "@" + rec.Host,
		Display: display,
		Prompt:  botNodeUpgradePrompt(rec, password, privilege),
		Marker:  "BOTNODE_UPGRADE",
		Budget:  90 * time.Minute,
		Every:   45 * time.Second,
		Log:     func(step, detail string) { a.botNodeMessage(rec.ID, step+": "+detail) },
		OnTask: func(projectPath string) {
			a.updateBotNode(rec.ID, func(r *BotNodeRecord) { r.TaskPath = projectPath })
		},
		OnWaiting: func(string) {
			a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
				r.Message = "agent 已结束，正在验证节点服务状态"
			})
		},
		Probe: func(agentDone bool, verdict string) error {
			if !agentDone {
				return fmt.Errorf("Bot 节点正在更新")
			}
			if err := botNodeUpgradeVerdictError(verdict); err != nil {
				return err
			}
			id, err := a.probeBotNode(rec, password, privilege, true)
			if err != nil {
				return botNodeUpgradeProbeError(err)
			}
			if err := botNodeUpgradeVerifyNodeID(rec.NodeID, id); err != nil {
				return err
			}
			verifiedID = id
			return nil
		},
		Fatal: func(err error) bool {
			return err != nil && (errors.Is(err, errBotNodeUpgradeFatal) || !strings.Contains(err.Error(), "正在"))
		},
	})
	if err != nil {
		a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
			r.Status = botNodeStatusFailed
			r.Message = OpsScrub(err.Error())
			r.JobStartedAt = ""
		})
		return
	}
	a.updateBotNode(rec.ID, func(r *BotNodeRecord) {
		r.Status = botNodeStatusReady
		if verifiedID != "" {
			r.NodeID = verifiedID
		}
		r.Message = "已更新并运行正常"
		r.JobStartedAt = ""
	})
}

func botNodeDisplay(user, host string) string {
	return fmt.Sprintf("〔Bot 节点〕在 %s@%s 上安装并注册到 Hub", user, host)
}

func botNodeUpgradeDisplay(user, host string) string {
	return fmt.Sprintf("〔Bot 节点〕更新 %s@%s 上的节点软件", user, host)
}

var errBotNodeUpgradeFatal = errors.New("botnode upgrade failed")

type botNodeUpgradeFatalError struct {
	msg string
}

func (e botNodeUpgradeFatalError) Error() string { return e.msg }
func (e botNodeUpgradeFatalError) Unwrap() error { return errBotNodeUpgradeFatal }

func botNodeUpgradeVerdictError(verdict string) error {
	trimmed := strings.TrimSpace(verdict)
	upper := strings.ToUpper(trimmed)
	if upper == "OK" {
		return nil
	}
	if strings.HasPrefix(upper, "OK") {
		next, _ := utf8.DecodeRuneInString(trimmed[2:])
		if !unicode.IsLetter(next) && !unicode.IsDigit(next) && next != '_' {
			return nil
		}
	}
	if trimmed == "" {
		return botNodeUpgradeFatalError{msg: "更新未完成: agent 未返回 BOTNODE_UPGRADE: OK 结论，请查看任务日志"}
	}
	if strings.HasPrefix(upper, "FAILED") {
		return botNodeUpgradeFatalError{msg: trimmed}
	}
	return botNodeUpgradeFatalError{msg: "更新未完成: " + trimmed}
}

func botNodeUpgradeProbeError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	msg = strings.Replace(msg, "Bot 节点正在安装", "Bot 节点正在重启验证", 1)
	msg = strings.Replace(msg, "注册失败:", "更新后验证失败:", 1)
	return errors.New(msg)
}

func botNodeUpgradeVerifyNodeID(expected, got string) error {
	expected = strings.TrimSpace(expected)
	got = strings.TrimSpace(got)
	if expected != "" && got != "" && expected != got {
		return botNodeUpgradeFatalError{msg: fmt.Sprintf("更新失败: 节点 ID 从 %s 变成了 %s，请检查 /var/lib/maclaw/botnode.json", expected, got)}
	}
	return nil
}

func (a *App) probeBotNode(rec BotNodeRecord, password string, privilege desktopNodePrivilege, agentDone bool) (string, error) {
	conn, err := dialDesktopNodeSSH(rec.Host, rec.Port, rec.User, password, rec.HostKey)
	if err != nil {
		return "", fmt.Errorf("Bot 节点正在安装，SSH 暂不可用")
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, _ := conn.run(ctx, botNodeProbeCommand(), privilege, password)
	nodeID, enrollLeft, err := botNodeProbeDecision(lastLine(out), rec.WithSrv, rec.HubURL, rec.Public, rec.PublicURL, agentDone)
	if err != nil || !enrollLeft {
		return nodeID, err
	}
	// The code is spent once node_id exists. Leave it out of the env file.
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cleanCancel()
	_, _ = conn.run(cleanCtx, "sed -i '/^BOTNODE_ENROLL_CODE=/d' /etc/maclaw/botnode.env", privilege, password)
	return nodeID, nil
}

func botNodeProbeDecision(line string, withSrv bool, hubURL string, public bool, publicURL string, agentDone bool) (string, bool, error) {
	var parsed struct {
		Desktopd      bool   `json:"desktopd"`
		NodeID        string `json:"node_id"`
		HubURL        string `json:"hub_url"`
		Botnode       bool   `json:"botnode"`
		EnrollLeft    bool   `json:"enroll_left"`
		Srv           bool   `json:"srv"`
		SrvToken      bool   `json:"srv_token"`
		Intranet      bool   `json:"intranet"`
		PublicURL     string `json:"public_url"`
		AdvertiseHost string `json:"advertise_host"`
		HubLinkOff    bool   `json:"hub_link_off"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &parsed) != nil || !parsed.Desktopd {
		return "", false, fmt.Errorf("Bot 节点正在安装")
	}
	nodeID := strings.TrimSpace(parsed.NodeID)
	if nodeID == "" {
		if agentDone {
			return "", false, fmt.Errorf("注册失败: 还没有向 Hub 注册")
		}
		return "", false, fmt.Errorf("Bot 节点正在注册")
	}
	want := strings.TrimSpace(hubURL)
	got := strings.TrimSpace(parsed.HubURL)
	if want != "" && got != "" && !botNodeSameHub(want, got) {
		return "", false, fmt.Errorf("注册失败: 节点连的不是指定的 Hub")
	}
	if err := botNodeAccessConfigured(parsed.Intranet, parsed.PublicURL, parsed.AdvertiseHost, public, publicURL); err != nil {
		if agentDone {
			return "", false, fmt.Errorf("注册失败: %s", err.Error())
		}
		return "", false, fmt.Errorf("Bot 节点正在按接入方式改配置")
	}
	// desktopd dials its own Hub link unless this is exactly off. Health
	// still returns ok, then an intranet session waits forever for an
	// enrollment this installer never sends.
	if !parsed.HubLinkOff {
		if agentDone {
			return "", false, fmt.Errorf("注册失败: 要 DESKTOPD_HUB_LINK=off，否则 desktopd 会自己连 Hub")
		}
		return "", false, fmt.Errorf("Bot 节点正在按接入方式改配置")
	}
	// systemctl restart returns while the unit is still activating. That is
	// not a failed registration; ending the job here would drop SSH mid-restart.
	if !parsed.Botnode || (withSrv && (!parsed.Srv || !parsed.SrvToken)) {
		return "", false, fmt.Errorf("Bot 节点正在收尾")
	}
	if !agentDone {
		if parsed.EnrollLeft {
			return "", false, fmt.Errorf("Bot 节点正在注册")
		}
		return "", false, fmt.Errorf("Bot 节点正在收尾")
	}
	return nodeID, parsed.EnrollLeft, nil
}

// botNodeAccessConfigured checks the desktopd env the probe just read.
// Private is the intranet flag and no advertised address. Public is the
// browser URL the operator typed, and the intranet flag must be absent:
// desktopd ignores DESKTOPD_PUBLIC_URL while that flag is set.
func botNodeAccessConfigured(intranet bool, gotURL, gotHost string, wantPublic bool, wantURL string) error {
	gotURL = strings.TrimSpace(gotURL)
	gotHost = strings.TrimSpace(gotHost)
	if !wantPublic {
		if intranet && gotURL == "" && gotHost == "" {
			return nil
		}
		return fmt.Errorf("私有节点要 DESKTOPD_INTRANET=1，并且不能留对外地址")
	}
	want, err := botNodePublicURL(wantURL)
	if err != nil {
		return err
	}
	got, gotErr := botNodePublicURL(gotURL)
	if intranet || gotErr != nil || !botNodeSamePublicURL(got, want) || !strings.EqualFold(gotHost, botNodePublicHost(want)) {
		return fmt.Errorf("公网节点的对外地址还不是 %s", want)
	}
	return nil
}

// botNodeProbeScript checks a finished install with POSIX tools. The host
// does not need Python; the desktop's python3 is inside the maclaw-gui image.
const botNodeProbeScript = `token=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '"' | tr -d "'")
desktopd=false
if [ -n "$token" ]; then
  body=$(curl -fsS -m 5 -H "Authorization: Bearer $token" http://127.0.0.1:18081/v1/health 2>/dev/null | tr -d '[:space:]' || true)
  case "$body" in
    *'"ok":true'*) desktopd=true ;;
  esac
fi
node_id=$(sed -n 's/.*"node_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /var/lib/maclaw/botnode.json 2>/dev/null | head -n 1)
hub_url=$(sed -n 's/.*"hub_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /var/lib/maclaw/botnode.json 2>/dev/null | head -n 1)
enroll=$(sed -n 's/^BOTNODE_ENROLL_CODE=//p' /etc/maclaw/botnode.env 2>/dev/null | tail -n 1)
srv_token=$(sed -n 's/^MACLAW_DESKTOP_API_TOKEN=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1)
if [ "$(systemctl is-active maclaw-botnode 2>/dev/null || true)" = "active" ]; then botnode=true; else botnode=false; fi
if [ "$(systemctl is-active maclaw-srv 2>/dev/null || true)" = "active" ]; then srv=true; else srv=false; fi
if [ -n "$enroll" ]; then enroll_left=true; else enroll_left=false; fi
if [ -n "$srv_token" ]; then has_token=true; else has_token=false; fi
intranet=false
raw_intranet=$(sed -n 's/^DESKTOPD_INTRANET=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]' | tr 'A-Z' 'a-z')
case "$raw_intranet" in 1|true|on|yes) intranet=true ;; esac
hub_link_off=false
raw_hub_link=$(sed -n 's/^DESKTOPD_HUB_LINK=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]' | tr 'A-Z' 'a-z')
case "$raw_hub_link" in off) hub_link_off=true ;; esac
public_url=$(sed -n 's/^DESKTOPD_PUBLIC_URL=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '"' | tr -d "'")
advertise=$(sed -n 's/^DESKTOPD_ADVERTISE_HOST=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '"' | tr -d "'")
printf '{"desktopd":%s,"node_id":"%s","hub_url":"%s","botnode":%s,"enroll_left":%s,"srv":%s,"srv_token":%s,"intranet":%s,"public_url":"%s","advertise_host":"%s","hub_link_off":%s}\n' "$desktopd" "$node_id" "$hub_url" "$botnode" "$enroll_left" "$srv" "$has_token" "$intranet" "$public_url" "$advertise" "$hub_link_off"
`

func botNodeProbeCommand() string {
	return botNodeProbeScript
}

func (a *App) updateBotNode(id string, fn func(*BotNodeRecord)) {
	botNodeMu.Lock()
	defer botNodeMu.Unlock()
	records, err := a.loadBotNodes()
	if err != nil {
		return
	}
	for i := range records {
		if records[i].ID != id {
			continue
		}
		fn(&records[i])
		records[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = a.saveBotNodes(records)
		a.emitEvent(botNodeEvent, "")
		return
	}
}

func (a *App) botNodeMessage(id, message string) {
	message = OpsScrub(strings.TrimSpace(message))
	if message == "" {
		return
	}
	a.updateBotNode(id, func(r *BotNodeRecord) { r.Message = message })
}

func botNodePrompt(rec BotNodeRecord, password string, privilege desktopNodePrivilege, code string, enrollOnly bool) string {
	var b strings.Builder
	if enrollOnly {
		b.WriteString("用 ssh 登录下面这台 Linux 服务器。desktopd 应该已经装好。先按 NODE_ACCESS 重写 desktopd.env 并重启 desktopd。/var/lib/maclaw/botnode.json 里还没有 node_id 时，才用新的注册码向 HUB_URL 上发码的那个租户注册。已经有 node_id 就不要再注册，不要删文件，也不要用旧码重试。\n\n")
	} else {
		b.WriteString("用 ssh 登录下面这台 Linux 服务器，按安装文档安装 Bot 节点，并让 botnode 用注册码向 HUB_URL 上发码的那个租户注册。\n\n")
	}
	b.WriteString("这不是安装 Hub，不要向 Hub Center 注册，也不要登记成某一个人的桌面。注册码只在 HUB_URL 这台 Hub 上有效，租户由发码的管理员决定。不要改去连别的 Hub。\n\n")
	fmt.Fprintf(&b, "服务器：\n- 地址：%s\n- 端口：%d\n- 用户：%s\n- 密码：%s\n- 提权：%s\n\n",
		rec.Host, rec.Port, rec.User, password, desktopNodePrivilegeLine(privilege, "安装"))
	fmt.Fprintf(&b, "安装文档：%s/docs/botnode\n", rec.HubURL)
	fmt.Fprintf(&b, "HUB_URL=%s\n", rec.HubURL)
	switch botNodeSrvSourceOf(rec) {
	case botNodeSrvSourceExisting:
		b.WriteString("WITH_SRV=existing\n")
	case botNodeSrvSourceNone:
		b.WriteString("WITH_SRV=0\n")
	default:
		b.WriteString("WITH_SRV=1\n")
	}
	if rec.Public {
		b.WriteString("NODE_ACCESS=public\n")
		fmt.Fprintf(&b, "PUBLIC_URL=%s\n", rec.PublicURL)
		fmt.Fprintf(&b, "PUBLIC_HOST=%s\n", botNodePublicHost(rec.PublicURL))
	} else {
		b.WriteString("NODE_ACCESS=private\n")
	}
	fmt.Fprintf(&b, "ENROLL_CODE=%s\n", code)
	b.WriteString("\n按文档第二部分「Bot 节点」第 5 节里 NODE_ACCESS 对应的那一支整文件换掉 desktopd.env，保留 DESKTOPD_TOKEN，不要在旧行后面追加。private 不要写 DESKTOPD_PUBLIC_URL 或 DESKTOPD_ADVERTISE_HOST。public 不要写 DESKTOPD_INTRANET。两种都要写上 DESKTOPD_HUB_LINK=off。这一行没写时 desktopd 仍会自己连 Hub，注册只走 botnode。\n")
	b.WriteString("注册方式：botnode 用 ENROLL_CODE 向 HUB_URL 这台 Hub 换长期密钥，节点进入发码的那个租户。成功的标志是 /var/lib/maclaw/botnode.json 里有 node_id，并且 hub_url 指向 HUB_URL 这台 Hub。默认端口不同仍是这一台。不要自己调用发码接口。\n")
	b.WriteString("desktopd 的健康检查还没返回 \"ok\":true 之前，不要写 BOTNODE_ENROLL_CODE，也不要启动 maclaw-botnode。码过期、输错或已经用过就停下来，最后一行写失败原因，不要用旧码反复重试。\n")
	b.WriteString("状态文件里已经有 node_id 时不要删文件。注册成功后删掉环境里的 BOTNODE_ENROLL_CODE，再重启 botnode。\n")
	switch botNodeSrvSourceOf(rec) {
	case botNodeSrvSourceExisting:
		b.WriteString("这次 WITH_SRV=existing：这台机器上已经装好 MaClawSrv")
		if version := strings.TrimSpace(rec.SrvVersion); version != "" {
			b.WriteString("（" + version + "）")
		}
		b.WriteString("，**不要编译、不要安装、不要覆盖它，也不要改写 /etc/maclaw/maclawsrv.env 里的 MACLAW_ADMIN_SECRET 和 MACLAW_TOKEN_SECRET**。第二部分第 4 节只编译 desktopd 和 botnode；第 7 节只做核对：env 里必须有 MACLAW_ADMIN_SECRET 和 MACLAW_TOKEN_SECRET，缺了就停下来报失败，不要自己生成新的（那会把 Hub 已经认过的身份换掉）；第 8 节照做，它会把现有的 MACLAW_ADMIN_SECRET 写进 BOTNODE_SRV_ADMIN；第 9 节确认 maclaw-srv 的单元在、已 enable、必要时重启。不要把 BOTNODE_SRV_ADDR 写成 off。\n")
	case botNodeSrvSourceNone:
		b.WriteString("这次 WITH_SRV=0：跳过第 7 节和第 9 节，BOTNODE_SRV_ADDR=off。\n")
	default:
		b.WriteString("这次 WITH_SRV=1：先做第 7 节，等 node_id 出现后再做第 9 节。hub_token 写入 MACLAW_DESKTOP_API_TOKEN 之前不要启动 maclaw-srv。不要把 BOTNODE_SRV_ADDR 写成 off。\n")
	}
	if rec.Public {
		b.WriteString("公网节点按文档写 DESKTOPD_PUBLIC_URL 和 DESKTOPD_ADVERTISE_HOST，值用上面的 PUBLIC_URL 和 PUBLIC_HOST。不要写 DESKTOPD_INTRANET。18081 仍只监听本机。\n")
	} else {
		b.WriteString("私有节点不要设置 DESKTOPD_ADVERTISE_HOST 或 DESKTOPD_PUBLIC_URL。\n")
	}
	b.WriteString("不要用 /data/soft。不要打印注册码、node_secret 或 hub_token。\n")
	b.WriteString("管理账号由安装程序在结束后初始化。不要调用 /admin/api/setup，也不要调用 MaClawSrv 的 bootstrap/initialize，不要生成或打印管理员密码。\n")
	b.WriteString("完成后最后一行输出 `BOTNODE_INSTALL: OK`；失败则输出 `BOTNODE_INSTALL: FAILED <原因>`。\n")
	return b.String()
}

func botNodeUpgradePrompt(rec BotNodeRecord, password string, privilege desktopNodePrivilege) string {
	var b strings.Builder
	b.WriteString("用 ssh 登录下面这台 Linux 服务器，更新这台已安装 Bot 节点上的相关软件到最新代码。这是更新，不是新安装，不要重新注册。\n\n")
	b.WriteString("这不是安装 Hub，不要向 Hub Center 注册，也不要登记成某一个人的桌面。不要改去连别的 Hub。\n\n")
	fmt.Fprintf(&b, "服务器：\n- 地址：%s\n- 端口：%d\n- 用户：%s\n- 密码：%s\n- 提权：%s\n\n",
		rec.Host, rec.Port, rec.User, password, desktopNodePrivilegeLine(privilege, "更新"))
	fmt.Fprintf(&b, "安装文档：%s/docs/botnode\n", rec.HubURL)
	fmt.Fprintf(&b, "HUB_URL=%s\n", rec.HubURL)
	if nodeID := strings.TrimSpace(rec.NodeID); nodeID != "" {
		fmt.Fprintf(&b, "NODE_ID=%s\n", nodeID)
	}
	srvSource := botNodeSrvSourceOf(rec)
	switch srvSource {
	case botNodeSrvSourceExisting:
		b.WriteString("WITH_SRV=existing\n")
	case botNodeSrvSourceNone:
		b.WriteString("WITH_SRV=0\n")
	default:
		b.WriteString("WITH_SRV=1\n")
	}
	if rec.Public {
		b.WriteString("NODE_ACCESS=public\n")
		fmt.Fprintf(&b, "PUBLIC_URL=%s\n", rec.PublicURL)
		fmt.Fprintf(&b, "PUBLIC_HOST=%s\n", botNodePublicHost(rec.PublicURL))
	} else {
		b.WriteString("NODE_ACCESS=private\n")
	}
	b.WriteString("\n按下面步骤更新：\n")
	b.WriteString("1. 更新源码：按文档第二部分第 3 节更新 /opt/maclaw-src（使用 git -c safe.directory=/opt/maclaw-src 浅拉取 origin main 并 reset --hard FETCH_HEAD）。不要换远程地址，不要用 /data/soft。\n")
	b.WriteString("2. 重新编译二进制：按文档第二部分第 4 节（优先使用 /usr/local/go/bin/go 并确保 Go >= 1.26，设置 CGO_ENABLED=0 GOOS=linux GOTOOLCHAIN=local，加 -buildvcs=false -ldflags \"-s -w\"；模块先走 https://goproxy.cn,direct，失败再切 https://proxy.golang.org,direct）。先编译到临时文件（如 .new）再 mv -f 原子替换目标二进制，避免运行中进程报 text file busy：\n")
	b.WriteString("   - 必须更新 desktopd（./desktopd/cmd/desktopd -> /opt/maclaw-node/desktopd）和 botnode（./cmd/botnode -> /opt/maclaw-node/botnode）。\n")
	switch srvSource {
	case botNodeSrvSourceExisting:
		b.WriteString("   - 这次 WITH_SRV=existing：检查 maclaw-srv.service 的 ExecStart 实际二进制路径（如 /opt/maclaw-node/maclawsrv 或 /opt/maclaw-node/bin/maclawsrv），一并编译 ./MaClawSrv 并原子替换该二进制；不要改写 /etc/maclaw/maclawsrv.env 里的 MACLAW_ADMIN_SECRET、MACLAW_TOKEN_SECRET 和其他配置。\n")
	case botNodeSrvSourceNone:
		b.WriteString("   - 这次 WITH_SRV=0：不要编译、不要安装、不要启动 MaClawSrv。\n")
	default:
		b.WriteString("   - 这次 WITH_SRV=1：一并编译 ./MaClawSrv 并原子替换 /opt/maclaw-node/maclawsrv。\n")
	}
	b.WriteString("3. 桌面镜像 maclaw-gui:2：如果本机已有 maclaw-gui:2 镜像，可尝试 docker pull ghcr.io/rapidai/maclaw-gui:2 && docker tag ghcr.io/rapidai/maclaw-gui:2 maclaw-gui:2 拉取最新镜像；拉取失败时保留现有镜像即可，不要阻断更新。严禁删除或重建已有桌面容器和用户数据（不要 docker rm）。\n")
	b.WriteString("4. 严格保留现有配置与注册状态：保留 /var/lib/maclaw/botnode.json（node_id、node_secret、hub_token）、/etc/maclaw/desktopd.env（DESKTOPD_TOKEN 与接入配置、DESKTOPD_HUB_LINK=off）、/etc/maclaw/botnode.env、/etc/maclaw/maclawsrv.env（若有）以及 /var/lib/maclaw/desktopd 和 /var/lib/maclaw/srv 数据。不要重新注册，不要调用发码接口，不要写入 BOTNODE_ENROLL_CODE，不要删除状态文件，也不要调用 /admin/api/setup 或 MaClawSrv 的 bootstrap/initialize。\n")
	b.WriteString("5. 重启服务并验证：\n")
	b.WriteString("   - systemctl reset-failed maclaw-desktopd maclaw-botnode || true\n")
	b.WriteString("   - systemctl restart maclaw-desktopd，等待 http://127.0.0.1:18081/v1/health 返回 \"ok\":true（若开启了微隔离，同时等待 isolation.phase 为 ready 且 pending 为 0）。\n")
	b.WriteString("   - systemctl restart maclaw-botnode，确认 maclaw-botnode 为 active，且 /var/lib/maclaw/botnode.json 里原有 node_id 未改变。\n")
	if srvSource != botNodeSrvSourceNone {
		b.WriteString("   - systemctl reset-failed maclaw-srv || true && systemctl restart maclaw-srv，确认 maclaw-srv 为 active 且 /etc/maclaw/maclawsrv.env 保留了 MACLAW_DESKTOP_API_TOKEN。\n")
	}
	b.WriteString("不要打印密码、DESKTOPD_TOKEN、MACLAW_ADMIN_SECRET、MACLAW_TOKEN_SECRET、node_secret 或 hub_token。\n")
	b.WriteString("完成后最后一行输出 `BOTNODE_UPGRADE: OK`；失败则输出 `BOTNODE_UPGRADE: FAILED <原因>`。\n")
	return b.String()
}
