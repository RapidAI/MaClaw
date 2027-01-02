# MaClaw 独立 RDP Relay 服务安装与升级运行手册

这份说明给 Linux 服务器上的安装 Agent（以及手工部署公有 Relay 的管理员）。

- **定位**：`maclaw-rdprelay` 是 MaClaw 远程桌面（MRDP/3）的独立二进制中继服务，与 Hub 内置默认通道共享 `corelib/rdprelay` 核心引擎，纯 Go 静态编译（`CGO_ENABLED=0`），**不需要 Docker，不需要 Python**。
- **边界**：这不是安装 Hub，也不是安装 Bot 节点（`desktopd` / `botnode` / `maclaw-srv`）。**不要修改 `/etc/maclaw/desktopd.env`、`botnode.json` 或 `maclawsrv.env`，也不要自己调用 Hub 的注册接口**；安装完成后由发起安装的桌面客户端自动将其注册为当前用户的私有 Relay。
- **密钥保密**：**严禁**在终端回显、日志或对话输出中打印 SSH 密码或 `REGISTER_PASSWORD`。

## 0. 环境要求

- Linux `x86_64`（`GOARCH=amd64`）或 `aarch64`（`GOARCH=arm64`），`systemd`
- `root` 或具备免密/密码 `sudo` 权限的用户
- `git`、`curl`、`tar`
- Go 1.26 或更新版本（若缺失则自动安装到 `/usr/local/go`，来源 `https://go.dev/dl/` 或 `https://golang.google.cn/dl/`）
- 对外放行 `RELAY_PORT`（默认 TCP `19200`）；若服务器位于云厂商（阿里云/腾讯云/AWS 等），同时需在**安全组/防火墙**放行该 TCP 端口

## 1. 参数约定

调用方会提供以下参数：

- `HUB_URL`：当前登录的 Hub 地址（无末尾斜杠，例如 `https://hub.example.com`）
- `RELAY_PORT`：Relay 监听端口（默认 `19200`）
- `PUBLIC_URL`：外部可访问地址（默认 `https://<服务器公网IP或域名>:<RELAY_PORT>`）
- `MAX_ROOMS`：最大并发房间数（默认 `32`）
- `TLS_MODE`：`selfsigned`（默认，纯 IP 场景自动生成自签名 ECDSA 证书并由客户端钉扎指纹）、`custom`（自有证书/反代场景）或 `none`
- `REGISTER_PASSWORD`：由客户端本地生成的高熵注册密码（最短 12 位）

## 2. 获取配套源码到 `/opt/maclaw-src`

优先对齐 `HUB_URL/version` 的构建号选择源码 tag；若 Hub 未提供版本信息则拉取最新 Release tag 或 `main` 分支：

```sh
set -eu
mkdir -p /opt/maclaw-src /opt/maclaw-rdprelay /etc/maclaw /var/lib/maclaw-rdprelay
if [ ! -d /opt/maclaw-src/.git ]; then
  git clone --depth 1 https://github.com/RapidAI/MaClaw.git /opt/maclaw-src
else
  git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src fetch --depth 1 origin main
  git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src reset --hard FETCH_HEAD
fi
```

## 3. 编译并原子安装 `maclaw-rdprelay`

```sh
set -eu
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *) echo "RDPRELAY_INSTALL: FAILED unsupported arch $ARCH"; exit 1 ;;
esac

GO_BIN="/usr/local/go/bin/go"
if [ ! -x "$GO_BIN" ]; then
  GO_BIN="$(command -v go || true)"
fi
if [ -z "$GO_BIN" ]; then
  echo "RDPRELAY_INSTALL: FAILED go compiler not found"
  exit 1
fi

cd /opt/maclaw-src
export CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" GOTOOLCHAIN=local
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
if ! "$GO_BIN" build -buildvcs=false -ldflags "-s -w" -o /opt/maclaw-rdprelay/maclaw-rdprelay.new ./cmd/maclaw-rdprelay; then
  export GOPROXY="https://proxy.golang.org,direct"
  "$GO_BIN" build -buildvcs=false -ldflags "-s -w" -o /opt/maclaw-rdprelay/maclaw-rdprelay.new ./cmd/maclaw-rdprelay
fi
chmod 0755 /opt/maclaw-rdprelay/maclaw-rdprelay.new
mv -f /opt/maclaw-rdprelay/maclaw-rdprelay.new /opt/maclaw-rdprelay/maclaw-rdprelay
```

## 4. 初始化节点数据库与配置（幂等保护）

**重要**：如果 `/var/lib/maclaw-rdprelay/rdprelay.db` **已经存在**，默认**不要**重新初始化或覆盖密码（否则会冲掉既有 `relay_node_id` 与证书指纹，导致已绑定该节点的共享用户掉线）。仅在首次安装或用户显式要求重置（`--force-reset`）时执行 `init`：

```sh
set -eu
RELAY_PORT="${RELAY_PORT:-19200}"
MAX_ROOMS="${MAX_ROOMS:-32}"
TLS_MODE="${TLS_MODE:-selfsigned}"
DB_PATH="/var/lib/maclaw-rdprelay/rdprelay.db"

if [ ! -f "$DB_PATH" ]; then
  printf '%s' "$REGISTER_PASSWORD" | /opt/maclaw-rdprelay/maclaw-rdprelay init \
    --db "$DB_PATH" \
    --password-stdin
fi

cat > /etc/maclaw/rdprelay.env <<EOF
RDPRELAY_DB=$DB_PATH
RDPRELAY_LISTEN_ADDR=:$RELAY_PORT
RDPRELAY_MAX_ROOMS=$MAX_ROOMS
RDPRELAY_TLS_MODE=$TLS_MODE
EOF
chmod 0600 /etc/maclaw/rdprelay.env
```

## 5. 配置 systemd 服务与防火墙

```sh
set -eu
cat > /etc/systemd/system/maclaw-rdprelay.service <<'EOF'
[Unit]
Description=MaClaw Standalone MRDP/3 Relay Service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/maclaw/rdprelay.env
ExecStart=/opt/maclaw-rdprelay/maclaw-rdprelay serve
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable maclaw-rdprelay
systemctl reset-failed maclaw-rdprelay || true
systemctl restart maclaw-rdprelay

if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
  ufw allow "${RELAY_PORT:-19200}/tcp" || true
elif command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld; then
  firewall-cmd --permanent --add-port="${RELAY_PORT:-19200}/tcp" || true
  firewall-cmd --reload || true
fi
```

## 6. 健康自检与结果协议标记

按 `TLS_MODE` 检查本机健康端点：

- `selfsigned`（默认）：
  ```sh
  curl -fsSLk --max-time 5 "https://127.0.0.1:${RELAY_PORT:-19200}/healthz" | grep -q '"ok":true'
  ```
- `none`：
  ```sh
  curl -fsSL --max-time 5 "http://127.0.0.1:${RELAY_PORT:-19200}/healthz" | grep -q '"ok":true'
  ```
- `custom`：
  ```sh
  curl -fsSLk --max-time 5 "https://127.0.0.1:${RELAY_PORT:-19200}/healthz" | grep -q '"ok":true'
  ```

完成后，**最后一行**必须严格输出固定标记之一：

- 首次安装成功：`RDPRELAY_INSTALL: OK`
- 升级成功：`RDPRELAY_UPGRADE: OK`
- 失败：`RDPRELAY_INSTALL: FAILED <简要原因>`
