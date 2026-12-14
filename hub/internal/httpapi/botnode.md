# Bot 节点：从源码到运行

这份说明给 Linux 机器上的 agent。节点注册进的是某一台 Hub 上的某一个租户。调用方给你这些值：

- `HUB_URL`：要注册进去的那台 Hub。不要带路径，不要带末尾斜杠。例如 `https://hub.example.com`。不要用文档页面自己的地址，除非调用方写明就是这台。
- `ENROLL_CODE`：这台 Hub 的管理员发给调用方的一次性注册码。码只属于发码的那个租户。节点进入的是 `HUB_URL` 上的这个租户，不是别的 Hub，也不是别的租户。
- `WITH_SRV`：`1` 同时安装 MaClawSrv，`0` 只安装 desktopd。两种都要安装并注册 botnode。
- `NODE_ACCESS`：`private` 或 `public`。`private` 是私有节点，只出站连 Hub。`public` 是公网节点，另外要 `PUBLIC_URL` 和 `PUBLIC_HOST`。

注册码由那台 Hub 的管理员在管理台发给调用方，再交给你。不要自己向 Hub 申请注册码。码 3 小时内有效，用过即废。Hub 重启后，还没用掉的码也会失效。

这台机器给多个用户共用。不要把它登记成某一个人的桌面。

不要把注册码、`DESKTOPD_TOKEN`、`MACLAW_ADMIN_SECRET`、`MACLAW_TOKEN_SECRET`、`node_secret`、`hub_token` 写进 git，也不要在回复里复述。不要把 18080 或 18081 直接暴露到公网。Hub 访问这台机器走 botnode 的出站隧道。公网节点的浏览器地址是 `PUBLIC_URL`，由反向代理转到本机，不是把 18081 绑到公网网卡。

调用方指定下面两种选择之一。两种都要安装并注册 botnode。

- **同时安装 MaClawSrv 和 desktopd**：`WITH_SRV=1`。编译并安装 desktopd、MaClawSrv、botnode。desktopd 和 botnode 的步骤都要做，另外做第 7 节和第 9 节。
- **只安装 desktopd**：`WITH_SRV=0`。编译并安装 desktopd 和 botnode。不要编译、不要配置、不要启动 MaClawSrv。跳过第 7 节和第 9 节。`BOTNODE_SRV_ADDR=off`。

## 0. 权限

写 `/etc`、`/opt`、systemd，以及访问 Docker 套接字，都要 root。登录用户不是 root 时：调用方说明可以 sudo，就用 sudo，密码用登录密码。调用方说明不能 sudo，就停下来。

下面命令按 root 来写。换了一条 shell 之后，变量就没了。每条新 shell 先重新赋值 `WITH_SRV`、`HUB_URL`、`ENROLL_CODE`、`NODE_ACCESS`。公网节点还要重新赋值 `PUBLIC_URL` 和 `PUBLIC_HOST`。不要 echo。`DESKTOPD_TOKEN` 和 `MACLAW_ADMIN_SECRET` 从文件读，不要打印。

## 1. Hub 要先开着 Bot 节点

用仓库里的 `start.sh` 或 `run-systemd.sh` 启动时，环境里没写 `HUB_EDGE_NODES` 会默认打开。`edge.env` 里写成 `off` 才会关掉。

没走这两个脚本、进程环境里也没有 `HUB_EDGE_NODES=on`（或 `1` / `true` / `yes`）时，注册接口不存在。botnode 看到的是普通 404，不是 JSON。注册码还没用掉。改完环境要重启 Hub 进程。重启会丢掉当时还在进行的对话。

注册码 3 小时内有效。安装开始前就可以向管理员要。健康检查通过之前不要把码写进环境，也不要启动 botnode。超过 3 小时还没用掉，就停下来要一张新码，不要用旧码重试。

## 2. 这台机器要有的东西

- Linux x86_64 或 aarch64，systemd
- Docker，并且当前用户是 root 或可以 sudo
- 内核提供 binderfs（主线 Linux 5.0 起，内核配置 `CONFIG_ANDROID_BINDERFS`），第 5 节会把它挂到 `/dev/binderfs`。要在这台节点上跑 `android_tablet` / `android_phone` 的 bot 就必须有；内核没有 binderfs 的机器只能跑 Linux 桌面
- Git、curl、Go 1.26 或更新、openssl。写配置时用 `base64`（coreutils）或 `openssl`，二选一即可
- 出站能访问 `HUB_URL`

宿主机不用安装 Python。desktopd、MaClawSrv、botnode 都是 Go 程序，编译、安装、注册、平时运行都不调用宿主机上的 `python3`。旧系统装不上 Python 3 也照样装，不要为了这份安装去装 Python。

桌面里的 Python 在 Docker 镜像 `maclaw-gui:2` 里面，不在宿主机上。镜像里有 `python3` 和 `/desktop_supervisor.py`。用户打开桌面之后，容器里用它管画面、浏览器和文档。第 3 节构建或拉取镜像时，缺的是镜像里的 python3，不是宿主机的。宿主机上 `python3: command not found` 是正常的。

`uname -m` 是 aarch64 或 arm64 时，编译用 `GOARCH=arm64`。x86_64 或 amd64 用 `GOARCH=amd64`。

没有 Go 1.26 时，第 4 节会安装官方 Go 1.26.0 到 `/usr/local/go`。不要用发行版的 `golang` 包，那个版本不够。`go version` 已经是 1.26 或更新时，用 PATH 里的 `go`。

安装时不要构建镜像，源码还没下载。本机没有 `maclaw-gui:2` 时，desktopd 第一次建桌面会从 `ghcr.io/rapidai/maclaw-gui:2` 拉取并打上本地 tag。只有那次拉取失败，才执行第 3 节末尾的构建，而且两条里只跑一条。

## 3. 下载源码

远程是 `https://github.com/RapidAI/MaClaw.git` 时只更新。半截目录或别的远程先清掉再 clone。只动 `/opt/maclaw-src`。

```sh
origin=$(git -C /opt/maclaw-src remote get-url origin 2>/dev/null || true)
case "$origin" in
  https://github.com/RapidAI/MaClaw|https://github.com/RapidAI/MaClaw.git) ;;
  *) rm -rf /opt/maclaw-src ;;
esac
if [ -d /opt/maclaw-src/.git ]; then
  git -C /opt/maclaw-src fetch --depth 1 origin main || exit 1
  git -C /opt/maclaw-src reset --hard FETCH_HEAD || exit 1
else
  rm -rf /opt/maclaw-src
  git clone --depth 1 --branch main https://github.com/RapidAI/MaClaw.git /opt/maclaw-src || exit 1
fi
```

不要换远程地址。浅克隆不要用 `git pull`。

安装过程到这里就停，不要构建镜像。只有以后建桌面时拉不到 `ghcr.io/rapidai/maclaw-gui:2`，才执行下面两条里的一条，不要两条都跑：

```sh
docker build -f /opt/maclaw-src/desktopd/image/Dockerfile.v2 -t maclaw-gui:2 /opt/maclaw-src/desktopd/image
```

基础镜像也拉不到时，改用这一条：

```sh
docker build -f /opt/maclaw-src/desktopd/image/Dockerfile.v2 --build-arg BASE_IMAGE=mirror.ccs.tencentyun.com/library/debian:bookworm --build-arg APT_MIRROR=mirrors.tencentyun.com -t maclaw-gui:2 /opt/maclaw-src/desktopd/image
```

## 4. 编译

先建目录，再编译。输出路径的父目录不会自动创建。sqlite 用纯 Go 驱动，`CGO_ENABLED=0`。

```sh
mkdir -p /opt/maclaw-node /var/lib/maclaw/desktopd /var/lib/maclaw/srv /etc/maclaw
cd /opt/maclaw-src || exit 1
case "${WITH_SRV}" in 1|existing|0) ;; *) echo "set WITH_SRV=1, WITH_SRV=existing or WITH_SRV=0"; exit 1 ;; esac
go_ok() { go version 2>/dev/null | grep -Eq 'go1\.(2[6-9]|[3-9][0-9])'; }
if ! go_ok; then
  export PATH="/usr/local/go/bin:${PATH}"
fi
if ! go_ok; then
  command -v curl >/dev/null || { echo "curl is required to install Go"; exit 1; }
  case "$(uname -m)" in
    aarch64|arm64) goarch=arm64 ;;
    x86_64|amd64) goarch=amd64 ;;
    *) echo "unsupported arch: $(uname -m)"; exit 1 ;;
  esac
  tmp=$(mktemp) || exit 1
  if ! curl -fsSL --connect-timeout 15 --max-time 300 -o "$tmp" "https://go.dev/dl/go1.26.0.linux-${goarch}.tar.gz" \
    && ! curl -fsSL --connect-timeout 15 --max-time 300 -o "$tmp" "https://golang.google.cn/dl/go1.26.0.linux-${goarch}.tar.gz"; then
    rm -f "$tmp"
    exit 1
  fi
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$tmp" || exit 1
  rm -f "$tmp"
  export PATH="/usr/local/go/bin:${PATH}"
fi
if ! go_ok; then
  echo "Go 1.26 or newer is required"
  exit 1
fi
export CGO_ENABLED=0
export GOOS=linux
export GOTOOLCHAIN=local
export GOPROXY=https://goproxy.cn,direct
case "$(uname -m)" in
  aarch64|arm64) export GOARCH=arm64 ;;
  x86_64|amd64) export GOARCH=amd64 ;;
  *) echo "unsupported arch: $(uname -m)"; exit 1 ;;
esac
go build -ldflags "-s -w" -o /opt/maclaw-node/desktopd ./desktopd/cmd/desktopd || exit 1
go build -ldflags "-s -w" -o /opt/maclaw-node/botnode ./cmd/botnode || exit 1
if [ "$WITH_SRV" = "1" ]; then
  go build -ldflags "-s -w" -o /opt/maclaw-node/maclawsrv ./MaClawSrv || exit 1
fi
```

`GOTOOLCHAIN=local` 让这次编译用刚装上的 Go，不要再从网上下载另一套工具链。模块下不来时，把 `GOPROXY` 改成 `https://proxy.golang.org,direct` 再执行这一节。

`WITH_SRV=existing` 表示这台机器上已经装好 MaClawSrv：这一节只编译 desktopd 和 botnode，**不要编译 maclawsrv，也不要覆盖 `/opt/maclaw-node/maclawsrv`**。已经装好的那台就是这台节点的服务，不要再放一份。

## 5. 安装 desktopd

生成只放在这台机器上的令牌。这个值既是 desktopd 的 API 钥匙，也是注册时交给 Hub 的 `desktopd_key`。Hub 用它经隧道调用本机 desktopd。

文件里已经有 `DESKTOPD_TOKEN` 时沿用同一把，不要另生成。换钥匙只走最后一节。

```sh
umask 077
DESKTOPD_TOKEN=
if [ -f /etc/maclaw/desktopd.env ]; then
  DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
fi
if [ -z "$DESKTOPD_TOKEN" ]; then
  DESKTOPD_TOKEN=$(openssl rand -hex 32) || exit 1
fi
if [ -z "$DESKTOPD_TOKEN" ]; then
  echo "DESKTOPD_TOKEN is empty"
  exit 1
fi
printf 'DESKTOPD_TOKEN=%s\n' "$DESKTOPD_TOKEN" > /etc/maclaw/desktopd.env
```

先看 `NODE_ACCESS`。两种都写上 `DESKTOPD_HUB_LINK=off`：隧道只由 botnode 建立，desktopd 自己不去连 Hub。这一行没写，或者写成 `off` 以外的值，desktopd 都会自己等注册，桌面建不出来。健康检查这时仍然是通过的。已经在跑的进程要 `systemctl restart maclaw-desktopd` 才会读到新环境。开会话若仍报 `waiting for its hub link`，先核对这一行是最后一次赋值，再考虑是不是旧源码：更新 `/opt/maclaw-src` 后重新编译 desktopd 再重启。不要给 desktopd 配 Hub 地址或注册码。

`DESKTOPD_PUBLISH_BIND` 只能是本机回环或内网地址。写成 `0.0.0.0` 或公网地址时 desktopd 拒绝启动。18081 不要直接对公网开放。

### 私有节点

`NODE_ACCESS=private` 时用下面这一支整文件换掉 `/etc/maclaw/desktopd.env`。只追加会把上一支留下的行留在文件里，systemd 仍认先前的 `DESKTOPD_INTRANET`。这是内网桌面，访问地址由 Hub 隧道提供。不要写 `DESKTOPD_ADVERTISE_HOST`，也不要写 `DESKTOPD_PUBLIC_URL`。

```sh
if [ -z "$DESKTOPD_TOKEN" ] && [ -f /etc/maclaw/desktopd.env ]; then
  DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
fi
if [ -z "$DESKTOPD_TOKEN" ]; then
  echo "DESKTOPD_TOKEN is empty"
  exit 1
fi
cat > /etc/maclaw/desktopd.env <<EOF
DESKTOPD_TOKEN=${DESKTOPD_TOKEN}
DESKTOPD_ADDR=127.0.0.1:18081
DESKTOPD_PUBLISH_BIND=127.0.0.1
DESKTOPD_STATE_DIR=/var/lib/maclaw/desktopd
DESKTOPD_INTRANET=1
DESKTOPD_HUB_LINK=off
EOF
chmod 600 /etc/maclaw/desktopd.env
```

### 公网节点

`NODE_ACCESS=public` 时用下面这一支整文件换掉 `/etc/maclaw/desktopd.env`。不要写 `DESKTOPD_INTRANET`。文件里留下这一行时，desktopd 会忽略对外地址，画面地址又变回内网。

`PUBLIC_URL` 是浏览器能打开的地址，例如 `https://desktop.example.com`。`PUBLIC_HOST` 是它的主机名，不带端口和路径，例如 `desktop.example.com`。同一条 shell 里先赋值，不要 echo。反向代理监听 `PUBLIC_URL`，把 `/v1/` 转到 `http://127.0.0.1:18081`。Hub 调 API 仍走 botnode 隧道，不要在管理台把节点服务地址改成 `PUBLIC_URL`。

```sh
case "$NODE_ACCESS" in public) ;; *) echo "this block is only for NODE_ACCESS=public"; exit 1 ;; esac
if [ -z "$PUBLIC_URL" ] || [ -z "$PUBLIC_HOST" ]; then
  echo "PUBLIC_URL and PUBLIC_HOST are required for a public node"
  exit 1
fi
if [ -z "$DESKTOPD_TOKEN" ] && [ -f /etc/maclaw/desktopd.env ]; then
  DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
fi
if [ -z "$DESKTOPD_TOKEN" ]; then
  echo "DESKTOPD_TOKEN is empty"
  exit 1
fi
cat > /etc/maclaw/desktopd.env <<EOF
DESKTOPD_TOKEN=${DESKTOPD_TOKEN}
DESKTOPD_ADDR=127.0.0.1:18081
DESKTOPD_PUBLISH_BIND=127.0.0.1
DESKTOPD_STATE_DIR=/var/lib/maclaw/desktopd
DESKTOPD_HUB_LINK=off
DESKTOPD_PUBLIC_URL=${PUBLIC_URL}
DESKTOPD_ADVERTISE_HOST=${PUBLIC_HOST}
EOF
chmod 600 /etc/maclaw/desktopd.env
```

已经装过 desktopd、只是接错了 Hub 或选错了私有/公网时，再跑上面对应的那一支。它会留下原来的 `DESKTOPD_TOKEN`，并换掉其余行。然后 `systemctl restart maclaw-desktopd`。健康检查通过之后才写注册码。状态文件里已经有 `node_id` 时不要再注册，也不要删这个文件。

### Android 手机 / 平板：配置 binder

节点上要开 `android_tablet` 或 `android_phone` 的 bot 时，宿主机内核必须提供 binderfs，并且挂到 `/dev/binderfs`。desktopd 建安卓容器前会把这份 binderfs 绑进容器的 `/dev/binderfs`，Android 的 init 会在容器里挂上 binderfs，并创建 binder / hwbinder / vndbinder 设备节点。没有它，每个 Android 进程一启动就退出，设备永远不报 `boot_completed`，画面一直是黑的。

desktopd 建容器时会补挂一次（宿主机已有就不动），但内核没有 binderfs 时它只能报错。安装时先配好，不要等到用户打开手机 bot 才发现。每次安装 desktopd 都做这一小节；调用方明确说这节点只跑 Linux 桌面时才可以跳过。

```sh
grep -qE '^[^#]*[[:space:]]/dev/binderfs[[:space:]]' /etc/fstab || {
  if [ -s /etc/fstab ] && [ -n "$(tail -c 1 /etc/fstab)" ]; then
    printf '\n' >> /etc/fstab
  fi
  printf 'none /dev/binderfs binder defaults,nofail,x-systemd.before=docker.service 0 0\n' >> /etc/fstab
}
systemctl daemon-reload || exit 1
command -v modprobe >/dev/null && { modprobe binder_linux 2>/dev/null || true; }
mkdir -p /dev/binderfs || exit 1
if ! mountpoint -q /dev/binderfs; then
  if ! mount -t binder none /dev/binderfs; then
    echo "binderfs mount failed; Android bots cannot run on this host"
    exit 1
  fi
fi
grep -qE '^[^ ]+ /dev/binderfs binder ' /proc/self/mounts || {
  echo "/dev/binderfs is not a binderfs mount"
  exit 1
}
```

fstab 那一行是给开机用的：`x-systemd.before=docker.service` 让挂载排在 docker 之前，宿主机重启后 Docker 用 `unless-stopped` 拉起已有安卓容器时，`/dev/binderfs` 已经挂好。`nofail` 保证这一行挂不上时只记一次失败，不把机器带进 emergency。上面手工执行的 `mount -t binder none /dev/binderfs` 立刻补齐当前这次安装用的挂载。

`mount` 报 `unknown filesystem type 'binder'` 时，先看是不是模块包没装：Ubuntu 的 `binder_linux` 常在附加内核模块包里，`apt-get install -y linux-modules-extra-$(uname -r)` 之后再重跑这一小节。装不上，或系统里没有这个包，就按这个内核没有 binderfs 处理。

这时停下来告诉调用方：这台节点只能跑 Linux 桌面，安卓 bot 在这里起不来。不要换成别的挂载方式硬上，也不要在这台机器上开安卓桌面。fstab 那一行留着不会挡 Linux 桌面启动；以后补上内核支持，重启后它自己就生效。

写入 `/etc/systemd/system/maclaw-desktopd.service`：

```ini
[Unit]
Description=MaClaw desktopd
After=docker.service
Requires=docker.service

[Service]
EnvironmentFile=/etc/maclaw/desktopd.env
ExecStart=/opt/maclaw-node/desktopd
Restart=on-failure
WorkingDirectory=/var/lib/maclaw/desktopd

[Install]
WantedBy=multi-user.target
```

```sh
systemctl enable --now docker || exit 1
systemctl daemon-reload
systemctl enable maclaw-desktopd || exit 1
systemctl reset-failed maclaw-desktopd || true
if ! systemctl restart maclaw-desktopd; then
  systemctl stop maclaw-desktopd
  echo "maclaw-desktopd did not start; see journalctl -u maclaw-desktopd"
  exit 1
fi
command -v curl >/dev/null || { echo "curl is required"; exit 1; }
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
i=0
until curl -fsS --max-time 2 -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/health; do
  i=$((i+1))
  if [ "$i" -ge 15 ]; then
    echo "desktopd health check failed; see journalctl -u maclaw-desktopd"
    exit 1
  fi
  sleep 1
done
```

最后一行应打印包含 `"ok":true` 的 JSON。401 表示令牌和 `.env` 不一致。健康检查没通过之前，不要写注册码，也不要启动 botnode。

## 6. 这时再要注册码

desktopd 健康检查通过之后再发注册码。管理员登录的是 `HUB_URL` 这台 Hub 的管理台，不是别的 Hub。打开 MBot管理，在「MBot 节点」那一节填写节点名称（不超过 80 个字符），点「生成内网注册码」。私有节点和公网节点用的是同一张码。页面上会写：把注册码交给 agent，3 小时内有效，只能用一次。码是 16 位十六进制，大小写都行。码登记的是这台 Hub 上的一个租户。安装一开始就可以向这台 Hub 的管理员要这张码；健康检查通过之前不要把它写进环境，也不要启动 botnode。

按钮若提示「这个租户还不能自建节点」或「这个租户的节点数已到上限」，先让管理员改限额。不要反复点。换密钥不受这个上限限制。

调用方如果在编译前已经拿到码，等健康检查通过后立刻用。启动 botnode 时码已经过期、输错或用过，就停下来，向管理员要新码。不要用旧码反复重试。

`/var/lib/maclaw/botnode.json` 里已经有 `node_id` 时，botnode 不再读取注册码。这不是新装。不要删这个文件，除非管理员明确要换密钥（见最后一节）。

## 7. 安装 MaClawSrv 的环境

只安装 desktopd 时跳过这一节。

`WITH_SRV=existing` 时也**不要执行下面的写入**，那会把 Hub 已经认过的身份换掉。这一节只做核对：

```sh
if [ "${WITH_SRV}" = "existing" ]; then
  for f in /opt/maclaw-node/maclawsrv /opt/maclaw-node/bin/maclawsrv; do
    if [ -x "$f" ]; then echo "maclawsrv: $f"; break; fi
  done
  admin=$(sed -n 's/^MACLAW_ADMIN_SECRET=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1 | tr -d '[:space:]')
  token=$(sed -n 's/^MACLAW_TOKEN_SECRET=//p' /etc/maclaw/maclawsrv.env 2>/dev/null | tail -n 1 | tr -d '[:space:]')
  if [ -z "$admin" ] || [ -z "$token" ]; then
    echo "maclawsrv.env has no MACLAW_ADMIN_SECRET or MACLAW_TOKEN_SECRET"
    exit 1
  fi
  echo "reusing the installed MaClawSrv"
  exit 0
fi
```

核对不通过就停下来报失败：**不要生成新的密钥**，换一把等于让 Hub 认不出这台节点的服务。令牌（`MACLAW_DESKTOP_API_TOKEN`）缺失不用管，Hub 会自己写进来。

先写出环境。Hub 地址和桌面令牌注册成功后由 Hub 自己写进来（第 9 节），这里先把其余项写好；令牌已有就沿用，没有就先空着，Hub 会补上。srv 可以先启动，Hub 的下发是主动打过来的。文件里已经有管理员密钥、签名密钥或 `MACLAW_DESKTOP_API_TOKEN` 时沿用，不要另生成，也不要清掉令牌。同一项有多行时用最后一行，systemd 也认最后一行；把几行拼在一起会换成另一把钥匙。换了管理员密钥而 botnode 环境里还是旧的，隧道上的管理调用会对不上。

```sh
umask 077
read_env() {
  if [ -f "$1" ]; then
    sed -n "s/^${2}=//p" "$1" | tail -n 1 | tr -d '[:space:]'
  fi
  return 0
}
HUB_URL=$(printf '%s' "$HUB_URL" | tr -d '[:space:]')
if [ -z "$HUB_URL" ]; then echo "HUB_URL is empty"; exit 1; fi
MACLAW_ADMIN_SECRET=$(read_env /etc/maclaw/maclawsrv.env MACLAW_ADMIN_SECRET)
MACLAW_TOKEN_SECRET=$(read_env /etc/maclaw/maclawsrv.env MACLAW_TOKEN_SECRET)
MACLAW_DESKTOP_API_TOKEN=$(read_env /etc/maclaw/maclawsrv.env MACLAW_DESKTOP_API_TOKEN)
if [ -z "$MACLAW_ADMIN_SECRET" ]; then
  MACLAW_ADMIN_SECRET=$(openssl rand -hex 32) || exit 1
fi
if [ -z "$MACLAW_TOKEN_SECRET" ]; then
  MACLAW_TOKEN_SECRET=$(openssl rand -hex 32) || exit 1
fi
if [ -z "$MACLAW_ADMIN_SECRET" ] || [ -z "$MACLAW_TOKEN_SECRET" ]; then
  echo "openssl did not produce MaClawSrv secrets"
  exit 1
fi
mkdir -p /var/lib/maclaw/srv
{
  printf 'MACLAW_HTTP_ADDR=127.0.0.1:18080\n'
  printf 'MACLAW_HUB_URL=%s\n' "$HUB_URL"
  printf 'MACLAW_ENV_FILE=/etc/maclaw/maclawsrv.env\n'
  printf 'MACLAW_ADMIN_SECRET=%s\n' "$MACLAW_ADMIN_SECRET"
  printf 'MACLAW_TOKEN_SECRET=%s\n' "$MACLAW_TOKEN_SECRET"
  printf 'MACLAW_DATA_ROOT=/var/lib/maclaw/srv\n'
  # 没有令牌时就不写这一行：空令牌会让桌面工具报「连接未配置」。
  if [ -n "$MACLAW_DESKTOP_API_TOKEN" ]; then
    printf 'MACLAW_DESKTOP_API_TOKEN=%s\n' "$MACLAW_DESKTOP_API_TOKEN"
  fi
} > /etc/maclaw/maclawsrv.env
chmod 600 /etc/maclaw/maclawsrv.env
```

`MACLAW_ADMIN_SECRET` 至少 24 个字符，`MACLAW_TOKEN_SECRET` 至少 32 个字符。上面缺哪把才生成，各 64 个十六进制字符。缺 `MACLAW_TOKEN_SECRET` 时 MaClawSrv 拒绝启动。监听地址是本机回环，不必再设 `MACLAW_ALLOW_INSECURE_HTTP`。

`MACLAW_ENV_FILE` 告诉这台 srv 自己的环境文件在哪里。注册成功后 Hub 会把这台 srv 的 Hub 地址和桌面令牌写进这个文件，Hub 管理台的「系统设置 → maclawsrv 接入」里能看到下发状态。少了这一行，Hub 找不到文件，下发会失败并把原因留在管理台上。

## 8. 注册并保持隧道

`botnode` 用注册码向 Hub 换长期密钥，把结果写入 `/var/lib/maclaw/botnode.json`（权限 600），然后连上 `GET /api/v1/edge/link`。连接是出站 WebSocket。本机是隧道的服务端：Hub 每开一条流，第一行是 `desktopd` 或 `srv`，本机只转发到配置的本机地址，其它目标直接关掉。

空的 `BOTNODE_SRV_ADDR` 会被当成 `127.0.0.1:18080`。只安装 desktopd 时必须写成 `off`（或 `-`），并且不要写 `BOTNODE_SRV_ADMIN`。

先确认这同一条 shell 里 `WITH_SRV`、`HUB_URL`、`ENROLL_CODE` 已经赋值。不要 echo。下面只写一次 `botnode.env`：`WITH_SRV=1` 装新的 MaClawSrv，`WITH_SRV=existing` 用机器上已经装好的那台，否则 `BOTNODE_SRV_ADDR=off`。不要再写第二份把前一份盖掉。

```sh
umask 077
case "${WITH_SRV}" in 1|existing|0) ;; *) echo "set WITH_SRV=1, WITH_SRV=existing or WITH_SRV=0"; exit 1 ;; esac
HUB_URL=$(printf '%s' "$HUB_URL" | tr -d '[:space:]')
ENROLL_CODE=$(printf '%s' "$ENROLL_CODE" | tr -d '[:space:]')
DESKTOPD_TOKEN=
if [ -f /etc/maclaw/desktopd.env ]; then
  DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
fi
if [ -z "$HUB_URL" ] || [ -z "$ENROLL_CODE" ] || [ -z "$DESKTOPD_TOKEN" ]; then
  echo "HUB_URL, ENROLL_CODE, or DESKTOPD_TOKEN is empty"
  exit 1
fi
if [ "$WITH_SRV" = "1" ] || [ "$WITH_SRV" = "existing" ]; then
  MACLAW_ADMIN_SECRET=
  if [ -f /etc/maclaw/maclawsrv.env ]; then
    MACLAW_ADMIN_SECRET=$(sed -n 's/^MACLAW_ADMIN_SECRET=//p' /etc/maclaw/maclawsrv.env | tail -n 1 | tr -d '[:space:]')
  fi
  if [ -z "$MACLAW_ADMIN_SECRET" ]; then
    echo "maclawsrv.env has no MACLAW_ADMIN_SECRET"
    exit 1
  fi
  cat > /etc/maclaw/botnode.env <<EOF
BOTNODE_HUB_URL=${HUB_URL}
BOTNODE_ENROLL_CODE=${ENROLL_CODE}
BOTNODE_STATE=/var/lib/maclaw/botnode.json
BOTNODE_DESKTOPD_ADDR=127.0.0.1:18081
BOTNODE_SRV_ADDR=127.0.0.1:18080
BOTNODE_DESKTOPD_ENV=/etc/maclaw/desktopd.env
BOTNODE_SRV_ADMIN=${MACLAW_ADMIN_SECRET}
EOF
else
  cat > /etc/maclaw/botnode.env <<EOF
BOTNODE_HUB_URL=${HUB_URL}
BOTNODE_ENROLL_CODE=${ENROLL_CODE}
BOTNODE_STATE=/var/lib/maclaw/botnode.json
BOTNODE_DESKTOPD_ADDR=127.0.0.1:18081
BOTNODE_SRV_ADDR=off
BOTNODE_DESKTOPD_ENV=/etc/maclaw/desktopd.env
EOF
fi
chmod 600 /etc/maclaw/botnode.env
```

写入 `/etc/systemd/system/maclaw-botnode.service`：

```ini
[Unit]
Description=MaClaw bot node
After=maclaw-desktopd.service
PartOf=maclaw-desktopd.service
StartLimitIntervalSec=0

[Service]
EnvironmentFile=/etc/maclaw/botnode.env
ExecStart=/opt/maclaw-node/botnode
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

```sh
systemctl daemon-reload
systemctl enable maclaw-botnode || exit 1
systemctl reset-failed maclaw-botnode || true
if ! systemctl restart maclaw-botnode; then
  systemctl stop maclaw-botnode
  echo "maclaw-botnode did not start; see journalctl -u maclaw-botnode"
  exit 1
fi
i=0
until grep -Eq '"node_id"[[:space:]]*:[[:space:]]*"[^"]+"' /var/lib/maclaw/botnode.json 2>/dev/null; do
  i=$((i+1))
  if [ "$i" -ge 30 ]; then
    systemctl stop maclaw-botnode
    echo "botnode did not enroll; see journalctl -u maclaw-botnode"
    exit 1
  fi
  sleep 2
done
```

`restart` 返回时注册往往还没写完。上面等到状态文件里有 `node_id`，最多约一分钟。超时会停掉服务，避免用旧码一直重试。失败时看 `journalctl -u maclaw-botnode`。不要把日志里的密钥贴出来。

单元是 `Restart=always`，并且关掉了启动次数限制，所以失败会一直重试。改环境前先 `systemctl stop maclaw-botnode`，改完后执行 `systemctl reset-failed maclaw-botnode`，再 `systemctl restart maclaw-botnode`。只改文件不会换掉进程已经读入的码；不停的话会用旧码一直重试。没清掉失败状态时，systemd 会拒绝再次启动。

- 404 或 `edge nodes are disabled`：Hub 没开内网节点，或开了但没重启。注册码还没用掉。让管理员改完再启动本服务。
- `enrollment code is invalid`：码过期、输错，或已经用过。让管理员重新生成，改 `BOTNODE_ENROLL_CODE` 后再启动。不要复用旧码。
- `issue a new code`：Hub 没能记下桌面服务，这张码已经用掉。让管理员再发一张新码。
- `这个租户的节点数已到上限` 或 `这个租户还不能自建节点`：码还没用掉。让管理员改限额后再启动。

成功之后状态文件里有 `node_id`、`node_secret`、`hub_token`，以及 `hub_url`。之后重启 botnode 会直接用已保存的密钥连隧道，不再读取注册码。`BOTNODE_HUB_URL` 必须指向状态文件里的那台 Hub。默认端口写不写、主机名大小写，都还是这一台。主机、协议、非默认端口或路径不同就不要改这份状态文件，也不要为此重新注册。

## 9. 启动 MaClawSrv，让 Hub 把地址和令牌写进来

只安装 desktopd 时跳过这一节。`WITH_SRV=existing` 时**不要重写 `/etc/maclaw/maclawsrv.env`**（第 7 节的密钥必须原样留着），只确认 `maclaw-srv` 的单元在、已 enable，必要时重启它。

注册成功后 Hub 已经拿到了这台 srv 的 Hub 地址和桌面令牌。srv 起来之后，隧道建立时 Hub 会主动把这两项写进 `/etc/maclaw/maclawsrv.env`；srv 收到后立刻生效，不必再重启。管理台的「系统设置 → maclawsrv 接入」里能看到这台 srv 的下发状态和失败原因。

下面的手工写入是兜底：Hub 版本较旧、或自动下发失败时才需要做，做完效果一样。先收紧新建文件的权限。这个脚本不把令牌打到终端：

```sh
umask 077
tok=$(sed -n 's/.*"hub_token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /var/lib/maclaw/botnode.json | head -n 1)
if [ -z "$tok" ]; then echo "hub_token missing"; exit 1; fi
p=/etc/maclaw/maclawsrv.env
tmp=$(mktemp) || exit 1
seen=0
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in
    MACLAW_DESKTOP_API_TOKEN=*) printf 'MACLAW_DESKTOP_API_TOKEN=%s\n' "$tok"; seen=1 ;;
    *) printf '%s\n' "$line" ;;
  esac
done < "$p" > "$tmp"
[ "$seen" -eq 1 ] || printf 'MACLAW_DESKTOP_API_TOKEN=%s\n' "$tok" >> "$tmp"
chmod 600 "$tmp" || exit 1
mv "$tmp" "$p"
```

`MACLAW_DESKTOP_API_TOKEN` 必须是状态文件里的 `hub_token`，不要填 Hub 的全局桌面 API 令牌。这把 `hub_token` 只能访问发码的那个租户。做手工写入时要在启动 maclaw-srv 之前完成；走自动下发时这一步可以跳过，srv 先起来，Hub 会自己写进来。

写入 `/etc/systemd/system/maclaw-srv.service`：

```ini
[Unit]
Description=MaClaw srv
After=network-online.target

[Service]
EnvironmentFile=/etc/maclaw/maclawsrv.env
ExecStart=/opt/maclaw-node/maclawsrv
Restart=on-failure
WorkingDirectory=/var/lib/maclaw

[Install]
WantedBy=multi-user.target
```

```sh
systemctl daemon-reload
systemctl enable maclaw-srv || exit 1
systemctl reset-failed maclaw-srv || true
if ! systemctl restart maclaw-srv; then
  systemctl stop maclaw-srv
  echo "maclaw-srv did not start; see journalctl -u maclaw-srv"
  exit 1
fi
```

## 10. 管理员在 Hub 上收尾

注册成功后，Hub 会在发码的那个租户下记一条桌面服务。地址是内部占位名 `http://desktopd.<节点 id>.node.invalid`。Hub 经 botnode 隧道访问这个名字。管理员不要改成公网 URL，也不要清掉节点。公网节点的 `PUBLIC_URL` 只给浏览器开画面，不写进这条服务地址。在 MBot管理的「分配」里把需要电脑的用户、部门或全局指到这条服务。

没有分配之前，用户的 bot 不会用到这台桌面。

## 11. 确认

在这台机器上。健康检查从文件读令牌：

```sh
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
curl -fsS -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/health
```

节点要跑安卓 bot 时，再确认 binderfs 和 desktopd 都看见了：

```sh
grep -qE '^[^ ]+ /dev/binderfs binder ' /proc/self/mounts || exit 1
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
curl -fsS -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/capabilities \
  | grep -q '"binder":{"available":true' || exit 1
```

`grep` 那条要成功，说明内核的 binderfs 真的挂在 `/dev/binderfs`。`curl` 那条是 desktopd 自己的判断，`binder.available` 应为 `true`，`path` 是 `/dev/binderfs`。`desktop_types` 里的安卓项仍可能是 `supported:false`：安卓镜像还没拉到、主机还没有 adb 时都会这样，`reason` 会写明缺的是哪一件。

同时安装了 MaClawSrv 时：

```sh
systemctl is-active maclaw-desktopd maclaw-srv maclaw-botnode
```

只安装了 desktopd 时，不要启用 `maclaw-srv`：

```sh
systemctl is-active maclaw-desktopd maclaw-botnode
```

确认状态文件里有节点 id，且不打印密钥。通过后删掉环境文件里的一次性注册码，再重启 botnode。状态文件还在时，重启不会再读注册码：

```sh
grep -Eq '"node_id"[[:space:]]*:[[:space:]]*"[^"]+"' /var/lib/maclaw/botnode.json || exit 1
sed -i '/^BOTNODE_ENROLL_CODE=/d' /etc/maclaw/botnode.env || exit 1
systemctl reset-failed maclaw-botnode || true
systemctl restart maclaw-botnode || exit 1
```

同时安装了 MaClawSrv 时，再确认令牌已经写入、且不打印它：

```sh
grep -Eq '^MACLAW_DESKTOP_API_TOKEN=.+' /etc/maclaw/maclawsrv.env
```

走自动下发时，Hub 是 srv 起来之后才把令牌写进去的，刚启动的几秒内可能还查不到，这时等一会儿再查，不要重新注册。

`botnode` 的日志里不应出现注册码或令牌。隧道断开后进程会自己重连。已经写入 `botnode.json` 的节点不受 Hub 重启影响，等 Hub 起来后隧道会重连。

## 要换密钥

找到这台已经在线的节点，点它旁边的「轮换密钥」。不要点「生成内网注册码」：那会再登记一台新节点，也不会作废这台的旧密钥。

停掉 `maclaw-botnode`，删掉 `/var/lib/maclaw/botnode.json`。确认步骤可能已经删掉 `BOTNODE_ENROLL_CODE` 这一行，所以先去掉旧行再写上轮换码，不要把码打到终端：

```sh
ENROLL_CODE=$(printf '%s' "$ENROLL_CODE" | tr -d '[:space:]')
if [ -z "$ENROLL_CODE" ]; then echo "ENROLL_CODE is empty"; exit 1; fi
systemctl stop maclaw-botnode || exit 1
rm -f /var/lib/maclaw/botnode.json || exit 1
sed -i '/^BOTNODE_ENROLL_CODE=/d' /etc/maclaw/botnode.env || exit 1
printf 'BOTNODE_ENROLL_CODE=%s\n' "$ENROLL_CODE" >> /etc/maclaw/botnode.env || exit 1
chmod 600 /etc/maclaw/botnode.env || exit 1
systemctl reset-failed maclaw-botnode || true
systemctl start maclaw-botnode || exit 1
```

轮换成功后节点 id 不变，旧密钥作废。上面先删掉状态文件，botnode 才会读这次的轮换码。

同时装了 MaClawSrv 时，轮换会换掉 `hub_token`，旧令牌马上失效。Hub 会把新令牌自动写回 srv 的环境；没写进去时再执行第 9 节的写入，然后 `systemctl restart maclaw-srv`。

轮换失败并出现 `issue a new code` 时，再点一次这台节点的「轮换密钥」。不要改去点「生成内网注册码」。
