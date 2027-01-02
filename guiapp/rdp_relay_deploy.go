package guiapp

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
)

const rdpRelayInstallEvent = "rdprelay:install:progress"

// RDPRelayInstallRequest contains transient SSH credentials for one-click install.
// Passwords are kept in memory only and never persisted or logged.
type RDPRelayInstallRequest struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	User      string `json:"user"`
	Password  string `json:"password"`
	Name      string `json:"name,omitempty"`
	RelayPort int    `json:"relay_port,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
	MaxRooms  int    `json:"max_rooms,omitempty"`
	TLSMode   string `json:"tls_mode,omitempty"`
}

// RDPRelayInstallResult is returned to the UI after Agent install + auto-register.
type RDPRelayInstallResult struct {
	Status           string        `json:"status"` // succeeded | installed_register_failed | failed
	RelayURL         string        `json:"relay_url,omitempty"`
	RegisterPassword string        `json:"register_password,omitempty"`
	Relay            *RDPRelayView `json:"relay,omitempty"`
	Error            string        `json:"error,omitempty"`
}

// rdpRelayOpsAgentHook overrides RunOpsAgent in unit tests. Production leaves it nil.
var rdpRelayOpsAgentHook func(a *App, job OpsAgentJob) (string, error)

// rdpRelayInstallPrompt mirrors botNodePrompt in bot_node_deploy.go, pointing
// the agent directly at <HUB_URL>/docs/rdprelay.
func rdpRelayInstallPrompt(hubURL string, req RDPRelayInstallRequest, registerPassword string) string {
	var b strings.Builder
	b.WriteString("用 ssh 登录下面这台 Linux 服务器，按安装文档安装并启动独立的 maclaw-rdprelay 服务。\n\n")
	b.WriteString("这不是安装 Hub 或 Bot 节点，不要修改 desktopd、botnode 或 maclawsrv，也不要自己调用 Hub 注册接口。安装并自检通过后，由客户端自动注册为当前用户的私有 Relay。\n\n")
	fmt.Fprintf(&b, "服务器：\n- 地址：%s\n- 端口：%d\n- 用户：%s\n- 密码：%s\n\n",
		req.Host, req.Port, req.User, req.Password)
	fmt.Fprintf(&b, "安装文档：%s/docs/rdprelay\n", strings.TrimRight(hubURL, "/"))
	fmt.Fprintf(&b, "HUB_URL=%s\n", strings.TrimRight(hubURL, "/"))
	fmt.Fprintf(&b, "RELAY_PORT=%d\n", req.RelayPort)
	fmt.Fprintf(&b, "PUBLIC_URL=%s\n", req.PublicURL)
	fmt.Fprintf(&b, "MAX_ROOMS=%d\n", req.MaxRooms)
	fmt.Fprintf(&b, "TLS_MODE=%s\n", req.TLSMode)
	fmt.Fprintf(&b, "REGISTER_PASSWORD=%s\n", registerPassword)
	b.WriteString("\n安全要求：严禁在终端回显、日志或回复中打印 SSH 密码或 REGISTER_PASSWORD。\n")
	b.WriteString("如果 /var/lib/maclaw-rdprelay/rdprelay.db 已存在，保留既有身份与密码，不要覆盖初始化。\n")
	b.WriteString("完成后最后一行必须输出 `RDPRELAY_INSTALL: OK`；失败则输出 `RDPRELAY_INSTALL: FAILED <原因>`。\n")
	return b.String()
}

// StartRDPRelaySSHInstall generates a high-entropy register password locally,
// invokes RunOpsAgent (exact same pattern as bot_node_deploy.go) to install
// maclaw-rdprelay via SSH using <HUB_URL>/docs/rdprelay, and automatically
// registers it as the user's private relay on Hub.
func (a *App) StartRDPRelaySSHInstall(req RDPRelayInstallRequest) (*RDPRelayInstallResult, error) {
	req.Host = strings.TrimSpace(req.Host)
	req.User = strings.TrimSpace(req.User)
	if req.Host == "" || req.User == "" || req.Password == "" {
		return nil, errors.New("请完整填写服务器 IP、SSH 用户名和 SSH 密码")
	}
	if req.Port <= 0 {
		req.Port = 22
	}
	if req.RelayPort <= 0 {
		req.RelayPort = 19200
	}
	if req.MaxRooms <= 0 {
		req.MaxRooms = 32
	}
	if strings.TrimSpace(req.TLSMode) == "" {
		req.TLSMode = "selfsigned"
	}
	if strings.TrimSpace(req.PublicURL) == "" {
		scheme := "https"
		if strings.EqualFold(req.TLSMode, "none") {
			scheme = "http"
		}
		req.PublicURL = fmt.Sprintf("%s://%s:%d", scheme, req.Host, req.RelayPort)
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = fmt.Sprintf("Relay (%s)", req.Host)
	}

	hub, _, _, err := a.remoteControlLogin()
	if err != nil {
		return nil, err
	}
	regPwd, err := rdprelay.GeneratePassword()
	if err != nil {
		return nil, err
	}

	emit := func(stage, msg string) {
		a.emitEvent(rdpRelayInstallEvent, map[string]any{
			"stage":   stage,
			"message": OpsScrub(msg),
			"host":    req.Host,
		})
	}

	label := fmt.Sprintf("rdprelay-%s:%d", req.Host, req.Port)
	registerEphemeralSSHHost(corelib.SSHHostEntry{
		Label: label, Host: req.Host, Port: req.Port, User: req.User,
		AuthMethod: "password", Password: req.Password,
	})
	defer unregisterEphemeralSSHHost(label)

	emit("preparing", "正在生成高强度注册密码并启动安装 Agent…")

	var installedView *RDPRelayView
	var lastRegErr error
	job := OpsAgentJob{
		Name:    "部署 RDP Relay · " + req.User + "@" + req.Host,
		Display: fmt.Sprintf("%s@%s", req.User, req.Host),
		Prompt:  rdpRelayInstallPrompt(hub, req, regPwd),
		Marker:  "RDPRELAY_INSTALL",
		Budget:  30 * time.Minute,
		Every:   30 * time.Second,
		Log: func(step, detail string) {
			emit("installing", step+": "+detail)
		},
		OnWaiting: func(string) {
			emit("registering", "Agent 已结束，正在自动注册到 Hub…")
		},
		Probe: func(agentDone bool, verdict string) error {
			if agentDone && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(verdict)), "FAILED") {
				return errors.New(strings.TrimSpace(verdict))
			}
			if !agentDone {
				return errors.New("正在安装")
			}
			v, regErr := a.RegisterRDPRelay(req.PublicURL, req.Name, regPwd)
			if regErr != nil {
				lastRegErr = regErr
				return regErr
			}
			installedView = v
			return nil
		},
		Fatal: func(err error) bool {
			return err != nil && !strings.Contains(err.Error(), "正在")
		},
	}

	if rdpRelayOpsAgentHook != nil {
		_, err = rdpRelayOpsAgentHook(a, job)
	} else {
		_, err = RunOpsAgent(a, job)
	}
	if err != nil {
		if lastRegErr != nil {
			emit("register_failed", lastRegErr.Error())
			return &RDPRelayInstallResult{
				Status:           "installed_register_failed",
				RelayURL:         req.PublicURL,
				RegisterPassword: regPwd,
				Error:            fmt.Sprintf("Relay 服务已在服务器启动，但 Hub 暂时无法访问 %s（请检查云安全组端口 %d）：%v", req.PublicURL, req.RelayPort, lastRegErr),
			}, nil
		}
		return &RDPRelayInstallResult{
			Status: "failed",
			Error:  OpsScrub(err.Error()),
		}, nil
	}

	emit("succeeded", "已自动注册为您的私有 Relay")
	return &RDPRelayInstallResult{
		Status:           "succeeded",
		RelayURL:         req.PublicURL,
		RegisterPassword: regPwd,
		Relay:            installedView,
	}, nil
}
