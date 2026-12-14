package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 节点上的 MaClawSrv 从哪来。用户装的机器常常已经跑着一台 srv——
// 那种机器默认就用它，别再装一份。
const (
	// botNodeSrvSourceAuto 是没指定时的默认：先探测，探到能用的就用已装的那台。
	botNodeSrvSourceAuto = "auto"
	// botNodeSrvSourceExisting 用机器上已经装好的 srv，不编译也不覆盖。
	botNodeSrvSourceExisting = "existing"
	// botNodeSrvSourceInstall 装一台新的。
	botNodeSrvSourceInstall = "install"
	// botNodeSrvSourceNone 这台节点不跑 srv。
	botNodeSrvSourceNone = "none"
)

// BotNodeSrvProbe 是安装前在这台机器上读到的东西。
// 这里只报"有没有"，不报密钥：探测结果会显示在界面上。
type BotNodeSrvProbe struct {
	// Installed 说机器上有一台可执行的 maclawsrv。
	Installed bool `json:"installed"`
	// Active 说 maclaw-srv 单元正在跑。
	Active bool `json:"active"`
	// Version 是最近一次启动打出来的版本串（空是没读到）。
	Version string `json:"version"`
	// BinaryPath 是这台 srv 的二进制位置。
	BinaryPath string `json:"binary_path"`
	// HasSecret 说 env 里有 MACLAW_ADMIN_SECRET。Hub 用它校验节点这台 srv，
	// 没有它就没法把这台 srv 认成节点的服务。
	HasSecret bool `json:"has_secret"`
	// HasTokenSecret 说 env 里有 MACLAW_TOKEN_SECRET，缺了 srv 起不来。
	HasTokenSecret bool `json:"has_token_secret"`
	// DataRoot 是这台 srv 的数据目录。
	DataRoot string `json:"data_root"`
	// NodeID 非空表示这台机器已经注册过了。
	NodeID string `json:"node_id"`
	// Desktopd 说这台机器上已经装好 desktopd。
	Desktopd bool `json:"desktopd"`
}

// botNodeSrvProbeScript reads what the machine already has. POSIX tools only:
// the host has no Python. It prints booleans, never a secret.
const botNodeSrvProbeScript = `srv_bin=""
for p in /opt/maclaw-node/maclawsrv /opt/maclaw-node/bin/maclawsrv; do
  if [ -x "$p" ]; then srv_bin="$p"; break; fi
done
installed=false
if [ -n "$srv_bin" ]; then installed=true; fi
srv_active=false
if [ "$(systemctl is-active maclaw-srv 2>/dev/null || true)" = "active" ]; then srv_active=true; fi
has_secret=false
has_token_secret=false
data_root=""
if [ -f /etc/maclaw/maclawsrv.env ]; then
  if [ -n "$(sed -n 's/^MACLAW_ADMIN_SECRET=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1 | tr -d '[:space:]')" ]; then has_secret=true; fi
  if [ -n "$(sed -n 's/^MACLAW_TOKEN_SECRET=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1 | tr -d '[:space:]')" ]; then has_token_secret=true; fi
  data_root=$(sed -n 's/^MACLAW_DATA_ROOT=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1 | tr -d '[:space:]' | tr -d '"')
fi
version=$(journalctl -u maclaw-srv --no-pager -n 40 2>/dev/null | sed -n 's/.*version=\([^ ]*\).*/\1/p' | tail -n 1 | tr -d '"')
node_id=""
if [ -f /var/lib/maclaw/botnode.json ]; then
  node_id=$(sed -n 's/.*"node_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /var/lib/maclaw/botnode.json 2>/dev/null | head -n 1)
fi
desktopd=false
if [ -f /etc/maclaw/desktopd.env ]; then
  if [ -n "$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env 2>/dev/null | tail -n 1 | tr -d '[:space:]')" ]; then desktopd=true; fi
fi
printf '{"installed":%s,"active":%s,"version":"%s","binary_path":"%s","has_secret":%s,"has_token_secret":%s,"data_root":"%s","node_id":"%s","desktopd":%s}\n' "$installed" "$srv_active" "$version" "$srv_bin" "$has_secret" "$has_token_secret" "$data_root" "$node_id" "$desktopd"
`

// parseBotNodeSrvProbe reads the probe line. An empty line means the machine
// told us nothing, and nothing is not an installed srv.
func parseBotNodeSrvProbe(line string) (BotNodeSrvProbe, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return BotNodeSrvProbe{}, fmt.Errorf("读不到这台机器上的 MaClawSrv 状态")
	}
	var probe BotNodeSrvProbe
	if err := json.Unmarshal([]byte(line), &probe); err != nil {
		return BotNodeSrvProbe{}, fmt.Errorf("读不懂这台机器上的 MaClawSrv 状态")
	}
	return probe, nil
}

// probeBotNodeSrvConn reads the machine over the open SSH connection.
func (a *App) probeBotNodeSrvConn(conn *desktopNodeSSH, password string, privilege desktopNodePrivilege) (BotNodeSrvProbe, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := conn.run(ctx, botNodeSrvProbeScript, privilege, password)
	if err != nil {
		return BotNodeSrvProbe{}, fmt.Errorf("读不到这台机器上的 MaClawSrv 状态: %s", scrubDesktopNodeDetail(err.Error()))
	}
	return parseBotNodeSrvProbe(lastLine(out))
}

// ProbeBotNodeSrv reads what a machine already has. It only reads.
func (a *App) ProbeBotNodeSrv(host string, port int, user, password string) (BotNodeSrvProbe, error) {
	host = strings.TrimSpace(host)
	user = strings.TrimSpace(user)
	if host == "" || user == "" || password == "" {
		return BotNodeSrvProbe{}, fmt.Errorf("先填 IP、SSH 用户和密码")
	}
	if port <= 0 {
		port = 22
	}
	conn, err := dialDesktopNodeSSH(host, port, user, password, "")
	if err != nil {
		return BotNodeSrvProbe{}, fmt.Errorf("SSH 连接失败: %v", err)
	}
	defer conn.Close()
	// The env file is root-only, so the probe needs the same rights the
	// install will have. Without them it still sees the binary and the
	// unit, just not the secret.
	privilege, privErr := chooseBotNodePrivilege(conn, true)
	if privErr != nil {
		privilege = desktopNodePrivilege{}
	}
	return a.probeBotNodeSrvConn(conn, password, privilege)
}

// botNodeSrvSourceFor decides which srv this node serves.
//
// "auto" is the new default and the user's own expectation: a machine that
// already runs a MaClawSrv keeps running it. An explicit "existing" is
// refused when there is nothing to reuse, because silently installing a
// different srv would change the machine behind the user's back.
//
// An empty request is an older client that only knows the with_srv switch;
// it keeps the old meaning exactly.
func botNodeSrvSourceFor(requested string, legacyWithSrv bool, probe BotNodeSrvProbe, probeErr error) (string, error) {
	switch strings.TrimSpace(requested) {
	case botNodeSrvSourceNone:
		return botNodeSrvSourceNone, nil
	case botNodeSrvSourceExisting:
		if probeErr != nil {
			return "", probeErr
		}
		if !probe.Installed {
			return "", fmt.Errorf("这台机器上没有 MaClawSrv，改成「安装新的」或先装一台")
		}
		if !probe.HasSecret {
			return "", fmt.Errorf("这台机器上的 MaClawSrv 没有 MACLAW_ADMIN_SECRET，Hub 认不出它，改成「安装新的」")
		}
		return botNodeSrvSourceExisting, nil
	case botNodeSrvSourceInstall:
		return botNodeSrvSourceInstall, nil
	case botNodeSrvSourceAuto:
		// Reuse what is there when it can serve the Hub. Nothing there
		// means nothing is installed: a node without a srv is a valid
		// node, and installing one is the user's explicit choice.
		if probeErr == nil && probe.Installed && probe.HasSecret {
			return botNodeSrvSourceExisting, nil
		}
		return botNodeSrvSourceNone, nil
	}
	if legacyWithSrv {
		return botNodeSrvSourceInstall, nil
	}
	return botNodeSrvSourceNone, nil
}

// botNodeSrvSourceOf reads the source off a record. Records written before
// this field existed only know whether a srv was wanted.
func botNodeSrvSourceOf(rec BotNodeRecord) string {
	switch strings.TrimSpace(rec.SrvSource) {
	case botNodeSrvSourceExisting, botNodeSrvSourceInstall, botNodeSrvSourceNone:
		return strings.TrimSpace(rec.SrvSource)
	}
	if rec.WithSrv {
		return botNodeSrvSourceInstall
	}
	return botNodeSrvSourceNone
}

// botNodeSrvSourceMode is the WITH_SRV value the installer writes.
// The runbook reads it: 1 installs a srv, existing reuses one, 0 runs none.
func botNodeSrvSourceMode(source string) string {
	switch strings.TrimSpace(source) {
	case botNodeSrvSourceExisting:
		return botNodeSrvSourceExisting
	case botNodeSrvSourceNone:
		return "0"
	}
	return "1"
}
