# MaClaw 安装运行手册：自装内网桌面与 Bot 节点

这份说明给 Linux 机器上的 agent。全文分为两部分，章节号各自从 0 开始；先确认调用方交给你的任务，只执行对应那一部分，不要混用两套流程。

- **桌面客户端发起的一键安装 / 更新**：调用方给 `HUB_URL` 和安装选择（只安装 desktopd / 一并安装 desktopd 和 MaClawSrv / 更新），没有 `ENROLL_CODE`。不要安装 botnode，也不要自己向 Hub 注册；客户端会在 desktopd 健康之后自己注册。看第一部分「自装内网桌面」。
- **Bot 节点**：调用方给 `HUB_URL`、`ENROLL_CODE`、`WITH_SRV`、`NODE_ACCESS`。这台机器要安装 desktopd、botnode（以及可选的 MaClawSrv），并注册到某台 Hub 上的某一个租户。看第二部分「Bot 节点：从源码到运行」。

原 `/docs/self-desktopd` 已合并到本页：访问旧地址会跳转到 `/docs/botnode`；以本页为准。

# 第一部分：自装内网桌面

这份说明给桌面客户端发起的一键安装。调用方会给你当前登录的 Hub 地址（下面写成 `HUB_URL`）以及这次的安装选择。`HUB_URL` 不要带路径，不要带末尾斜杠。不要用文档里的示例域名，也不要用别的 Hub。

不要把 `DESKTOPD_TOKEN`、`MACLAW_ADMIN_SECRET`、`MACLAW_TOKEN_SECRET`、`hub_token` 写进 git，也不要发到对话里。不要把 18080 或 18081 暴露到公网；18081 只在内网放行，桌面客户端会直连它。不要安装 botnode，也不要自己向 Hub 注册。客户端在 desktopd 健康之后自己注册。

调用方指定下面两种选择之一。

## 0. 这台机器要有的东西

- Linux x86_64 或 aarch64，systemd
- 能访问 Docker 的 root，或可以 sudo
- 要打开用户间微隔离时，内核需提供 `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter` 模块，以及 `iptables`、`ip6tables` 和 `ebtables` 或 `nft` 之一；常见发行版内核自带，desktopd 自动加载和维护，不需要手工执行防火墙或内核命令
- git、curl、tar。写配置时用 `base64`（coreutils）或 `openssl`，二选一即可
- Go 1.26 或更新版本。没有就装到 `/usr/local/go`（https://go.dev/dl/ 或 https://golang.google.cn/dl/）
- 出站能访问 `HUB_URL`
- 能得到镜像 `maclaw-gui:2`。拉不到时，下面的安装脚本会在这台机器上构建

宿主机不用安装 Python。desktopd 和 MaClawSrv 都是 Go 程序，安装、注册、平时运行都不调用宿主机上的 `python3`。旧系统装不上 Python 3 也照样装这台桌面服务，不要为了安装去装 Python。

桌面里的 Python 在 Docker 镜像 `maclaw-gui:2` 里面，不在宿主机上。镜像里有 `python3` 和 `/desktop_supervisor.py`。打开一个桌面后，容器里用它管画面、浏览器和文档。安装脚本检查「镜像里有没有 python3」时，是 `docker run` 进容器看的。宿主机上 `python3: command not found` 是正常的，不要据此判断安装失败。

`uname -m` 是 aarch64 时，编译用 `GOARCH=arm64`。x86_64 用 `GOARCH=amd64`。

## 1. 源码

源码的 tag 不能比当前 Hub 老。Hub 的 `GET /version` 里 `version` 是它的构建号、`commit` 是它的代码提交。装上去的 desktopd 要跟 Hub 配套：Hub 比 desktopd 新的时候，旧的 desktopd 接不上 Hub 现在的协议，隔离桌面、H.264 画面流这些直接没有，桌面上会是一片黑。

取 tag 的顺序：

1. 在仓库的 tag 里取构建号 ≥ Hub 构建号的最大那个。构建号是版本号的最后一段，`V8.6.0.12842` 的构建号是 `12842`。
2. 找不到就取最新的那个 tag，再用 GitHub 的 compare 接口确认 Hub 的提交在它里面（`status` 是 `ahead` 或 `identical`）。发版流水线只推代码不推 tag 时，Hub 的构建号会跑在所有 tag 前面，靠这一条兜住。
3. 两条都不满足就停：这时 Hub 比仓库里任何一个 tag 都新，装出来的 desktopd 与 Hub 不配套。不要退回 `main`，也不要拿比 Hub 老的 Release 硬装。

Hub 的 `/version` 取不到（Hub 太旧、没有这个接口、网络不通），只能用最新一个 Release 的 tag，并在日志里说明没有校验版本。tag 保持接口返回的大小写。

```sh
hub_build=""
hub_commit=""
if [ -n "${HUB_URL:-}" ]; then
  hub_ver=$(curl -fsSL --max-time 15 "$HUB_URL/version" 2>/dev/null)
  hub_build=$(printf '%s' "$hub_ver" | grep -oE '"version"[[:space:]]*:[[:space:]]*"[0-9]+"' | head -n 1 | sed -n 's/.*"\([0-9][0-9]*\)"$/\1/p')
  hub_commit=$(printf '%s' "$hub_ver" | grep -oE '"commit"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n 1 | sed -n 's/.*"\([^"]*\)"$/\1/p' | sed 's/-dirty$//')
fi
release_tag=$(curl -fsSL --max-time 20 -H "Accept: application/vnd.github+json" -H "User-Agent: maclaw-desktop-install" https://api.github.com/repos/RapidAI/MaClaw/releases/latest | grep -oE '"tag_name"[[:space:]]*:[[:space:]]*"[^"]*"' | head -n 1 | sed -n 's/.*"\([^"]*\)"$/\1/p')
if [ -z "$release_tag" ]; then
  rel=$(curl -fsSL --max-time 20 -o /dev/null -w '%{url_effective}' https://github.com/RapidAI/MaClaw/releases/latest || true)
  release_tag=${rel##*/}
  if [ "$release_tag" = "latest" ]; then
    release_tag=""
  fi
fi
case "$release_tag" in
  "") ;;
  *[!A-Za-z0-9._-]*) release_tag="" ;;
esac
tag_builds=$(git ls-remote --tags https://github.com/RapidAI/MaClaw.git \
  | awk '$2 !~ /\^\{\}$/ { sub("^refs/tags/", "", $2); print $2 }' \
  | grep -E '^[Vv]?[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' \
  | while IFS= read -r t; do
      [ -n "$t" ] || continue
      printf '%s %s\n' "$(printf '%s' "$t" | sed -n 's/.*\.\([0-9][0-9]*\)$/\1/p')" "$t"
    done \
  | sort -n -k1,1)
tag=""
if [ -z "$hub_build" ]; then
  echo "warning: hub version unknown, using the latest release tag"
  tag="$release_tag"
  if [ -n "$tag" ]; then
    printf 'source tag: %s (latest release)\n' "$tag"
  fi
else
  tag=$(printf '%s\n' "$tag_builds" | awk -v min="$hub_build" '$1 >= min { last = $2 } END { if (last != "") print last }')
  if [ -n "$tag" ]; then
    printf 'source tag: %s (build >= hub build %s)\n' "$tag" "$hub_build"
  elif [ -n "$hub_commit" ]; then
    newest=$(printf '%s\n' "$tag_builds" | tail -n 1 | cut -d' ' -f2)
    if [ -n "$newest" ]; then
      rel_status=$(curl -fsSL --max-time 20 -H "Accept: application/vnd.github+json" -H "User-Agent: maclaw-desktop-install" "https://api.github.com/repos/RapidAI/MaClaw/compare/${hub_commit}...${newest}" 2>/dev/null | grep -oE '"status"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n 1 | sed -n 's/.*"\([^"]*\)"$/\1/p')
      case "$rel_status" in
        ahead|identical)
          tag="$newest"
          printf 'source tag: %s (contains hub commit %s)\n' "$tag" "$hub_commit"
          ;;
        *) echo "hub commit $hub_commit is not in tag $newest" ;;
      esac
    fi
  fi
fi
if [ -z "$tag" ]; then
  echo "no source tag at or above hub build $hub_build"
  exit 1
fi
case "$tag" in
  *[!A-Za-z0-9._-]*) echo "bad release tag"; exit 1 ;;
esac
origin=$(git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src remote get-url origin 2>/dev/null || true)
case "$origin" in
  https://github.com/RapidAI/MaClaw|https://github.com/RapidAI/MaClaw.git) ;;
  "") ;;
  *) rm -rf /opt/maclaw-src || exit 1 ;;
esac
if [ -d /opt/maclaw-src/.git ]; then
  git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src fetch --depth 1 origin "+refs/tags/${tag}:refs/tags/${tag}" || exit 1
else
  cloned=0
  attempt=1
  while [ "$attempt" -le 3 ]; do
    rm -rf /opt/maclaw-src || exit 1
    if git clone --depth 1 --branch "$tag" https://github.com/RapidAI/MaClaw.git /opt/maclaw-src; then
      cloned=1
      break
    fi
    echo "clone failed (attempt $attempt/3)"
    attempt=$((attempt + 1))
    sleep 10
  done
  if [ "$cloned" != "1" ]; then
    echo "clone failed after 3 attempts"
    exit 1
  fi
  git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src fetch --depth 1 origin "+refs/tags/${tag}:refs/tags/${tag}" || exit 1
fi
git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src reset --hard "refs/tags/${tag}^{}" || exit 1
head=$(git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src rev-parse HEAD) || exit 1
want=$(git -c safe.directory=/opt/maclaw-src -C /opt/maclaw-src rev-parse "refs/tags/${tag}^{}") || exit 1
if [ "$head" != "$want" ]; then
  echo "checkout is not the release tag"
  exit 1
fi
```

不要换远程地址。目录属主和当前用户不一致时，git 会拒绝更新，所以上面的命令带了 `safe.directory=/opt/maclaw-src`。已有的 tag 用 `+` 强制更新，避免第二次安装被「would clobber existing tag」拦住。`reset` 指向这个 tag 剥开后的提交，不要用 `FETCH_HEAD`：浅克隆里它可能仍是旧的 `main`。核对 `HEAD` 和这个提交一致后再编译。没有 tag 时停下来，不要改去拉 `main`。克隆会因为链路抖动中断，脚本重试三次，三次都失败才停；这时先查这台机器到 GitHub 的连通性，不要改去拉 `main`。Hub 的构建号变了以后要推一个同名 tag（`V<版本>.<构建号>`），否则新装会停在「no source tag at or above hub build」这一步。

编译时加 `-buildvcs=false`。Go 自己会调用 git 读取版本信息，不会带上面的 `safe.directory`，目录属主不一致时编译会失败。

## 2. 只安装 desktopd

安装目录是 `/data/soft/maclaw_desktopd`，监听 `:18081`（所有网卡；内网可达，桌面客户端直连画面和截图就走这个端口），systemd 服务名 `maclaw-desktopd`。

在仓库根目录打包。`GOTOOLCHAIN=local` 用本机的 Go，不要再从网上下载另一套工具链。模块先走 `https://goproxy.cn,direct` 和 `sum.golang.google.cn`，失败再改用 `https://proxy.golang.org,direct` 和 `sum.golang.org`。安装包里的镜像目录是整个 `desktopd/image`，包含 `theme/`。Dockerfile 会 COPY `theme/` 下的文件；只拷贝几个散文件时，主机构建会在 COPY 失败。

```sh
rm -rf /tmp/maclaw_desktopd_deploy/stage || exit 1
mkdir -p /tmp/maclaw_desktopd_deploy/stage/bin /tmp/maclaw_desktopd_deploy/stage/image
cd /opt/maclaw-src || exit 1
if [ -x /usr/local/go/bin/go ]; then
  go_bin=/usr/local/go/bin/go
else
  go_bin=$(command -v go) || { echo "Go 1.26 or newer is required"; exit 1; }
fi
export CGO_ENABLED=0
export GOOS=linux
export GOTOOLCHAIN=local
export GOPROXY=https://goproxy.cn,direct
export GOSUMDB=sum.golang.google.cn
case "$(uname -m)" in
  aarch64|arm64) export GOARCH=arm64 ;;
  x86_64|amd64) export GOARCH=amd64 ;;
  *) echo "unsupported arch: $(uname -m)"; exit 1 ;;
esac
if ! "$go_bin" build -buildvcs=false -ldflags "-s -w" -o /tmp/maclaw_desktopd_deploy/stage/bin/desktopd ./desktopd/cmd/desktopd; then
  export GOPROXY=https://proxy.golang.org,direct
  export GOSUMDB=sum.golang.org
  "$go_bin" build -buildvcs=false -ldflags "-s -w" -o /tmp/maclaw_desktopd_deploy/stage/bin/desktopd ./desktopd/cmd/desktopd || exit 1
fi
cp -R desktopd/image/. /tmp/maclaw_desktopd_deploy/stage/image/
find /tmp/maclaw_desktopd_deploy/stage/image -type d -name __pycache__ -exec rm -rf {} + || true
tar -czf /tmp/maclaw_desktopd_deploy/desktopd-deploy.tar.gz -C /tmp/maclaw_desktopd_deploy/stage .
cp desktopd/remote_deploy.sh /tmp/maclaw_desktopd_deploy/
```

`/usr/local/go/bin/go` 不存在、但 PATH 里的 `go version` 已是 1.26 或更新时，上面的脚本会改用 PATH 里的 `go`。

以 root 运行安装脚本。耗时可能很长：

```sh
REMOTE_TMP_DIR=/tmp/maclaw_desktopd_deploy \
DESKTOPD_DEPLOY_DIR=/data/soft/maclaw_desktopd \
DESKTOPD_BIND_ADDR=:18081 \
DESKTOPD_PORT=18081 \
DESKTOPD_INTRANET=1 \
DESKTOPD_IMAGE_FROM=auto \
sh /tmp/maclaw_desktopd_deploy/remote_deploy.sh
```

不要设置 `DESKTOPD_ADVERTISE_HOST`，也不要设置 `DESKTOPD_PUBLIC_URL`。这是内网桌面，访问地址由 Hub 隧道提供。

若脚本因为缺少 `DESKTOPD_ADVERTISE_HOST` 退出，说明脚本还是旧版。不要填这台机器的 IP 或域名，也不要改 `.env`。只把该变量设成回环地址 `127.0.0.1` 再运行一次，让旧脚本通过。客户端随后会删掉它。

脚本会生成 `/data/soft/maclaw_desktopd/.env`，权限 600。装完后这个文件里要有：

```
DESKTOPD_ADDR=:18081
DESKTOPD_TOKEN=<脚本生成，不要回显>
DESKTOPD_STATE_DIR=/data/soft/maclaw_desktopd/state
DESKTOPD_INTRANET=1
```

不要留下 `DESKTOPD_ADVERTISE_HOST` 或 `DESKTOPD_PUBLIC_URL`。`DESKTOPD_PUBLISH_BIND` 如果要写，只能是 `127.0.0.1`。

### 用户间微隔离（调用方要求或机器多人共用时）

`remote_deploy.sh` 不会写 `DESKTOPD_USER_ISOLATION`。调用方要求打开用户间微隔离，或这台机器会给多个用户共用时，在维护窗口把 `DESKTOPD_USER_ISOLATION=on` 写进 `/data/soft/maclaw_desktopd/.env` 并重启。开关只认小写 `on`，`ON`、`yes`、`1` 都等于没开。打开隔离要求 `DESKTOPD_PUBLISH_BIND` 为空或 `127.0.0.1`（上面已经要求），写内网地址时 desktopd 会拒绝启动。重启会把正在运行的桌面容器迁移到隔离网络；已经开过隔离的机器只需确认 `phase` 为 `ready`，不要重复追加这一行。

```sh
envfile=/data/soft/maclaw_desktopd/.env
if grep -q '^DESKTOPD_USER_ISOLATION=' "$envfile"; then
  sed -i 's/^DESKTOPD_USER_ISOLATION=.*/DESKTOPD_USER_ISOLATION=on/' "$envfile" || exit 1
else
  if [ -s "$envfile" ] && [ -n "$(tail -c 1 "$envfile" 2>/dev/null)" ]; then
    printf '\n' >> "$envfile" || exit 1
  fi
  printf 'DESKTOPD_USER_ISOLATION=on\n' >> "$envfile" || exit 1
fi
chmod 600 "$envfile" || exit 1
systemctl restart maclaw-desktopd || exit 1
i=0
while :; do
  health=$(sh -c '. /data/soft/maclaw_desktopd/.env; curl -fsS --max-time 2 -H "Authorization: Bearer $DESKTOPD_TOKEN" http://127.0.0.1:18081/v1/health' 2>/dev/null || true)
  if printf '%s' "$health" | grep -q '"enabled":true' \
    && printf '%s' "$health" | grep -q '"phase":"ready"' \
    && printf '%s' "$health" | grep -Eq '"pending":0([,}]|$)'; then
    break
  fi
  i=$((i+1))
  if [ "$i" -ge 90 ]; then
    echo "desktopd isolation is not ready; see journalctl -u maclaw-desktopd"
    exit 1
  fi
  sleep 2
done
```

打开后，宿主机上的运行时依赖都由 desktopd 自动维护，**不要手工执行 `iptables`、`ip6tables`、`ebtables`、`nft`、`modprobe`、`sysctl`**，也不要手工复制 `/opt/maclaw-src/deploy/linux/isolation/` 下的模板、建删 `maclaw-desktops`（`172.30.0.0/24`，网关 `172.30.0.1`）与 `maclaw-redroid`（`172.31.0.0/24`，网关 `172.31.0.1`）两座桥。desktopd 自动加载和持久化模块与 sysctl（`/etc/modules-load.d/maclaw-isolation.conf`、`/etc/sysctl.d/99-maclaw-isolation.conf`）、自动维护 iptables/ip6tables/ebtables 自有链与跳转，或在 nft 里自动创建 `table bridge maclaw` 的 `chain prerouting`，每 20 秒一轮对账补齐 Docker 重启、防火墙重载或机器重启拆掉的规则，桥漂移时自动断开容器、删桥重建并迁回。`desktopd -isolation-boot` 与 `desktopd -isolation-preflight` 不是启用前提，只是诊断命令。

启用或重启后看 `/v1/health` 的 `isolation` 对象：`phase` 从 `migrating` 变成 `ready`、`pending` 回到 0 才算完成，旧监听之后自动关闭；`pending_detail` 列出卡住的容器和原因，`redroid_privileged:true` 是当前阶段正常状态，`binderfs_ok` 表示 `/dev/binderfs` 是否可用。失败时看 `journalctl -u maclaw-desktopd`（或 `/data/soft/maclaw_desktopd/logs/desktopd.log`）里的 `isolation` / `user isolation:` 行。常见拒绝原因是发布绑定不是 IPv4 回环、固定网段与宿主机路由冲突（停止并告诉调用方，不要手改路由）或内核缺模块；不要手工插规则绕过。

关闭或回退：把 `DESKTOPD_USER_ISOLATION` 改回未设置或非 `on`，再 `systemctl restart maclaw-desktopd`。desktopd 会自动把容器迁回默认 `bridge` 并删掉自有防火墙链和跳转；不需要手工清 `DOCKER-USER`，也不要求删持久化文件。还有容器挂在隔离桥上时不要手删桥。

后续阶段的宿主加固 desktopd 不能自动完成：内核升级到 5.4 或更新、按 `host_uid = file_uid + 100000` 迁移卷属主并给 dockerd 加 `userns-remap`、redroid 去 `--privileged`。这些只在调用方要求且处于维护窗口时，按源码里 `/opt/maclaw-src/deploy/linux/isolation/README.md` 与 `/opt/maclaw-src/docs/desktopd-user-microisolation.md` 的步骤执行，先跑只读报告：

```sh
bash /opt/maclaw-src/desktopd/scripts/isolation_phase2_check.sh
```

desktopd 已自动检测 `/etc/docker/daemon.json` 的 `userns-remap`（或 `DESKTOPD_REDROID_USERNS_HOST=on`），之后新建的 redroid 会自动带 `--userns=host`；在设备清单实测完成前不要手工去掉 redroid 的 `--privileged`。

防火墙放行至内网：18081 是桌面客户端直连 desktopd 的端口（屏幕画面、截图和文件直连都走它），不要把这个端口映射到公网。

确认：

```sh
systemctl is-active maclaw-desktopd
sh -c '. /data/soft/maclaw_desktopd/.env; curl -fsS -H "Authorization: Bearer $DESKTOPD_TOKEN" http://127.0.0.1:18081/v1/health'
```

最后一行应包含 `"ok":true`。不要把令牌打出来。如果打开了微隔离，同一份输出的 `isolation` 里还应有 `"enabled":true`、`"phase":"ready"` 和 `"pending":0`（刚启用或重启后先等它从 `migrating` 变成 `ready`）。健康之后停在这里。客户端读取这份 `.env` 并自己注册。

这次选择是「只安装 desktopd」时，不要编译 MaClawSrv，不要做第 3 节。

## 3. 一并安装 MaClawSrv

先做完第 2 节。然后只编译 MaClawSrv，不要创建 .env，不要生成密钥，不要写 systemd 单元，不要启动服务：

```sh
mkdir -p /data/soft/maclaw_srv/bin /data/soft/maclaw_srv/data /data/soft/maclaw_srv/logs
cd /opt/maclaw-src || exit 1
if [ -x /usr/local/go/bin/go ]; then
  go_bin=/usr/local/go/bin/go
else
  go_bin=$(command -v go) || { echo "Go 1.26 or newer is required"; exit 1; }
fi
export CGO_ENABLED=0
export GOOS=linux
export GOTOOLCHAIN=local
export GOPROXY=https://goproxy.cn,direct
export GOSUMDB=sum.golang.google.cn
case "$(uname -m)" in
  aarch64|arm64) export GOARCH=arm64 ;;
  x86_64|amd64) export GOARCH=amd64 ;;
  *) echo "unsupported arch: $(uname -m)"; exit 1 ;;
esac
if ! "$go_bin" build -buildvcs=false -ldflags "-s -w" -o /data/soft/maclaw_srv/bin/maclawsrv ./MaClawSrv; then
  export GOPROXY=https://proxy.golang.org,direct
  export GOSUMDB=sum.golang.org
  "$go_bin" build -buildvcs=false -ldflags "-s -w" -o /data/soft/maclaw_srv/bin/maclawsrv ./MaClawSrv || exit 1
fi
test -x /data/soft/maclaw_srv/bin/maclawsrv
```

客户端在注册成功后写入 `/data/soft/maclaw_srv/.env`（权限 600）并启动 `maclawsrv.service`。这份配置是：

```
MACLAW_HTTP_ADDR=127.0.0.1:18080
MACLAW_HUB_URL=<HUB_URL>
MACLAW_ADMIN_SECRET=<至少 24 个字符>
MACLAW_TOKEN_SECRET=<至少 32 个字符>
MACLAW_DATA_ROOT=/data/soft/maclaw_srv/data
MACLAW_ALLOW_INSECURE_HTTP=true
MACLAW_DESKTOP_API_TOKEN=<desktopd 注册后得到的 hub_token>
```

`MACLAW_DESKTOP_API_TOKEN` 必须是这次注册签发的 `hub_token`，不要填 Hub 的全局桌面 API 令牌。缺 `MACLAW_TOKEN_SECRET` 时 MaClawSrv 拒绝启动。监听地址是本机回环。

这次选择是「一并安装 desktopd 和 MaClawSrv」时做到 `test -x` 成功即可，不要替客户端写上面的环境文件。

## 4. 更新

这是更新已经在运行的安装，不是新安装。保留：

- `/data/soft/maclaw_desktopd/.env` 里的 `DESKTOPD_TOKEN` 和其他配置（包括已有的 `DESKTOPD_USER_ISOLATION=on`）
- `/data/soft/maclaw_desktopd/state`（里面有这台 desktopd 自己保存的 Hub 连接）
- 已有桌面容器和用户数据。不要 `docker rm` 它们

按第 1 节选源码（tag 的构建号不能比 Hub 老），再按第 2 节重新打包。安装脚本改用 `DESKTOPD_IMAGE_FROM=build`，并仍然带 `DESKTOPD_INTRANET=1`。不要设置对外地址。脚本会保留已有 `.env`，所以里面原有的 `DESKTOPD_USER_ISOLATION=on` 会原样留下；不要删这个文件，也不要手工删隔离桥。

健康检查通过之后，才写入调用方给的完成标记。之前开着微隔离时，要先确认更新后 `isolation.phase` 回到 `ready`、`pending` 为 0（更新会重启 desktopd，运行中的容器会先经过 `migrating`）。之前没开、调用方现在要求打开时，按第 2 节的微隔离小节在维护窗口写入并重启。调用方没给标记就不要写。

要让桌面客户端直连这台桌面，`.env` 里的 `DESKTOPD_ADDR` 不能是回环地址：旧安装写的 `127.0.0.1:18081` 要改成 `:18081`，再 `systemctl restart maclaw-desktopd`，并在防火墙对内网放行 18081。

这台机器已经有 MaClawSrv 时，只重新编译替换 `/data/soft/maclaw_srv/bin/maclawsrv`，保留已有 `.env` 和密钥，不要重新生成，不要重启到一个空配置上。没有 MaClawSrv 时不要顺便装上。

不要重新注册，也不要注销。

# 第二部分：Bot 节点：从源码到运行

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
- 内核提供微隔离需要的模块 `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter`，以及 `iptables`、`ip6tables` 和 `ebtables` 或 `nft` 之一。常见 Linux 发行版内核自带这些模块；desktopd 启用微隔离时自动加载模块、设置 sysctl 并维护规则，不需要手工执行 `modprobe`、`sysctl`、`iptables`、`ebtables` 或 `nft`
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

这台机器多人共用，所以下面两支都会写入 `DESKTOPD_USER_ISOLATION=on`，打开用户间微隔离。隔离只认小写 `on`：`ON`、`yes`、`1` 都等于没开。打开隔离时 `DESKTOPD_PUBLISH_BIND` 必须为空或 `127.0.0.1`，写成内网地址 desktopd 也会拒绝启动；两支已经写成 `127.0.0.1`。宿主机上的依赖和规则都由 desktopd 自动维护，见后面的“用户间微隔离”小节。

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
DESKTOPD_USER_ISOLATION=on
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
DESKTOPD_USER_ISOLATION=on
DESKTOPD_PUBLIC_URL=${PUBLIC_URL}
DESKTOPD_ADVERTISE_HOST=${PUBLIC_HOST}
EOF
chmod 600 /etc/maclaw/desktopd.env
```

已经装过 desktopd、只是接错了 Hub 或选错了私有/公网时，再跑上面对应的那一支。它会留下原来的 `DESKTOPD_TOKEN`，并换掉其余行。然后 `systemctl restart maclaw-desktopd`。机器上已经有运行中的桌面容器时，重启后它们会先迁移到隔离网络，等健康检查里的 `isolation.phase` 变成 `ready` 再继续。健康检查通过之后才写注册码。状态文件里已经有 `node_id` 时不要再注册，也不要删这个文件。

### 用户间微隔离（desktopd 自动维护）

`DESKTOPD_USER_ISOLATION=on` 打开后，宿主机上的运行时依赖全部由 desktopd 自己维护，不要手工执行下面的操作：

- 内核模块：自动 `modprobe` `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter`；20 秒一轮的对账发现模块消失会重新加载。
- sysctl 与重启持久化：自动设置 `net.bridge.bridge-nf-call-ip6tables=1` 和两座隔离桥的 `net.ipv6.conf.<桥>.disable_ipv6=1`，并维护 `/etc/modules-load.d/maclaw-isolation.conf` 与 `/etc/sysctl.d/99-maclaw-isolation.conf`（内容变化时才原子替换）。不要手工复制 `/opt/maclaw-src/deploy/linux/isolation/` 下的模板文件。
- 防火墙：自动创建并维护自有链 `MACLAW-INPUT`、`MACLAW-ISOLATION`、`MACLAW-ISOLATION-RAW`、`MACLAW-ISOLATION6` 及跳转；根据主机后端自动选择 iptables/ip6tables/ebtables，或自动在 nft 里创建 `table bridge maclaw` 与 `chain prerouting`（建链失败会自动退回 ebtables）。Docker 重启、`iptables-restore`、ufw 或机器重启拆掉的规则，由每 20 秒一轮的对账自动补回。
- 固定桥与漂移修复：自动创建 `maclaw-desktops`（`172.30.0.0/24`，网关 `172.30.0.1`）和 `maclaw-redroid`（`172.31.0.0/24`，网关 `172.31.0.1`）。桥的选项、网段或网关漂移时，desktopd 自动断开其上的容器、删除旧桥并按固定参数重建，随后把运行中的容器迁回；不要手工 `docker network rm` 或 `docker network create` 这两座桥。
- 已有运行中的桌面容器时，重启 desktopd 后容器在后台迁移：`isolation.phase` 先是 `migrating`，`pending` 归零后变成 `ready`，旧监听随后自动关闭。新机器首次启用时没有旧容器，通常直接是 `ready`。

不要在宿主机上手工执行 `iptables`、`ip6tables`、`ebtables`、`nft`、`modprobe`、`sysctl`，也不要手工插规则、删链或改跳转；`desktopd -isolation-boot` 和 `desktopd -isolation-preflight` 不是启用前提，只是诊断命令。规则缺失时等下一轮对账自动修复；要排查看日志：

```sh
journalctl -u maclaw-desktopd --no-pager -n 200 | grep -i isolation || true
```

启用失败时 desktopd 会拒绝启动，日志里有 `user isolation: ...`。常见原因和处置：`publish bind is not an IPv4 loopback` 表示 `DESKTOPD_PUBLISH_BIND` 不是 IPv4 回环（改成 `127.0.0.1` 或留空后重启）；固定网段冲突表示宿主机已有路由覆盖了 `172.30.0.0/24` 或 `172.31.0.0/24`（停止并告诉调用方，不要手改路由）；缺内核模块时按第 2 节确认内核。不要靠手工插规则绕过启动失败。

`GET /v1/health` 返回的 `isolation` 对象里：`enabled` 表示隔离开关是否生效，`phase` 是 `off` / `migrating` / `ready`，`pending` 是还没迁移完的容器数，`pending_detail` 列出卡住的容器和原因，`rollback_pending` 是回退时还没迁回的容器数，`legacy_listener` 表示旧监听是否还开着。`redroid_privileged:true` 是当前阶段的正常状态（安卓容器还没有去掉 `--privileged`），`binderfs_ok` 表示宿主机的 `/dev/binderfs` 是否可用。

关闭或回退：把 `DESKTOPD_USER_ISOLATION` 改回未设置或非 `on`，再 `systemctl restart maclaw-desktopd`。desktopd 会把运行中的容器迁回默认 `bridge` 并自动删掉自己的防火墙链和跳转；不需要手工清 `DOCKER-USER`，也不需要删 `/etc/modules-load.d/maclaw-isolation.conf` 或 `/etc/sysctl.d/99-maclaw-isolation.conf`。还有容器挂在隔离桥上时不要手工删桥。

### 微隔离的后续宿主加固（只在维护窗口做）

上面是第 1 阶段（网络隔离），desktopd 自动维护。下面这些 desktopd 不能替你做，只在调用方明确要求、并且处于维护窗口时按源码文档执行。开始前先读 `/opt/maclaw-src/deploy/linux/isolation/README.md` 与 `/opt/maclaw-src/docs/desktopd-user-microisolation.md`，并先跑只读报告：

```sh
bash /opt/maclaw-src/desktopd/scripts/isolation_phase2_check.sh
```

- 内核升级到 5.4 或更新（Ubuntu 18.04 装 HWE 内核）并重启；重启后确认 `uname -r` 满足要求且只读报告的 `kernel` 项通过。
- binderfs：第 5 节 Android 小节已经配置开机挂载；desktopd 启动 redroid 或修复时也会自动补挂 `/dev/binderfs`。内核没有 binderfs 时 redroid 保持 `--privileged`，不要半降权。
- userns-remap（第 3 阶段）：desktopd 会自动检测 `/etc/docker/daemon.json` 的 `userns-remap`，设置了 `DESKTOPD_REDROID_USERNS_HOST=on` 时也按已开启处理；之后新建的 redroid 自动带 `--userns=host`。改 dockerd 配置、整卷快照、按 `host_uid = file_uid + 100000` 对每个 uid chown 桌面与 workspace 卷、重启 dockerd，都会影响运行中的桌面，只能在维护窗口按上面两份文档逐项做：先停桌面，再快照和 chown，最后改 `/etc/docker/daemon.json` 并重启 dockerd；不要 `chown -R 100000`，也不要在已映射的容器里 chown。
- redroid 去 `--privileged`（第 4 阶段）：当前仍保留，需要实测设备清单；清单完成前不要手工移除 `--privileged`。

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
i=0
while :; do
  health=$(curl -fsS --max-time 2 -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/health 2>/dev/null || true)
  if printf '%s' "$health" | grep -q '"enabled":true' \
    && printf '%s' "$health" | grep -q '"phase":"ready"' \
    && printf '%s' "$health" | grep -Eq '"pending":0([,}]|$)'; then
    break
  fi
  i=$((i+1))
  if [ "$i" -ge 90 ]; then
    echo "desktopd isolation is not ready; see journalctl -u maclaw-desktopd"
    exit 1
  fi
  sleep 2
done
```

第一条循环应打印包含 `"ok":true` 的 JSON。401 表示令牌和 `.env` 不一致。第二条循环等微隔离就绪：`isolation.enabled` 为 `true`、`phase` 为 `ready`、`pending` 为 `0`，最多等约 3 分钟；刚启用或机器上已有运行中的容器时会先经过 `migrating`。任一条没通过都不要写注册码、不要启动 botnode，先看 `journalctl -u maclaw-desktopd`，不要手工建桥或写防火墙规则。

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

已经按只装 srv 的步骤注册过的机器后来补装了 desktopd，不用重新发码，也不要删 `botnode.json`：把 `BOTNODE_DESKTOPD_ADDR=127.0.0.1:18081` 和 `BOTNODE_DESKTOPD_ENV=/etc/maclaw/desktopd.env` 写进 `/etc/maclaw/botnode.env`，等 desktopd 健康检查通过后重启 botnode。Hub 的隧道探活确认 desktopd 健康后会自动把节点升级成「srv + desktopd」并补建桌面服务记录（Hub 日志 `[edge] adopted desktopd node=`）。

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

再确认微隔离已经就绪（用同一份令牌，不打印令牌）：

```sh
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
h=$(curl -fsS -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/health) || exit 1
printf '%s' "$h" | grep -q '"enabled":true' || exit 1
printf '%s' "$h" | grep -q '"phase":"ready"' || exit 1
printf '%s' "$h" | grep -Eq '"pending":0([,}]|$)' || exit 1
```

节点要跑安卓 bot 时，再确认 binderfs 和 desktopd 都看见了：

```sh
grep -qE '^[^ ]+ /dev/binderfs binder ' /proc/self/mounts || exit 1
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
curl -fsS -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/capabilities \
  | grep -q '"binder":{"available":true' || exit 1
```

`grep` 那条要成功，说明内核的 binderfs 真的挂在 `/dev/binderfs`。`curl` 那条是 desktopd 自己的判断，`binder.available` 应为 `true`，`path` 是 `/dev/binderfs`。`desktop_types` 里的安卓项仍可能是 `supported:false`：安卓镜像还没拉到、主机还没有 adb 时都会这样，`reason` 会写明缺的是哪一件。

### macOS（iDroid）：只在 ARM64 Linux 节点

macOS 桌面是 `desktop_type=macos` 的 iDroid 容器，不是 Linux XFCE，也不是 PocketNT Windows。镜像 `maclaw-macos:1` 只发布 `linux/arm64`。适用范围只限 ARM64 Linux，内核不低于 5.13，且内核支持 LSE。x86_64 服务器、Windows 主机和没有该镜像的 ARM64 节点都会在 `desktop_types` 里报 `supported:false`，Hub 不会把 macOS 会话派过去。

计算和存储分开：镜像内 `/opt/idroid` 是上游运行时，包含 `docker/entrypoint.sh`、`fetch-firmware.py`、`vnc_server.py`、`guest-mac` 和 `gpu/bin/gpu-host`，`fwprep` 与 `ikernel` 在 `/usr/local/bin`。desktopd 只把共享只读层挂到 `/opt/idroid-shared`，绝不挂载覆盖 `/opt/idroid`。宿主机布局与容器内绝对路径对齐为 `<root>/rootfs-base/{root,firmware,.ready}`。标记不存在时，宿主机加锁，用同一镜像按上游链路准备固件：只把宿主机 `<root>/rootfs-base` 挂到 `/opt/idroid-shared/rootfs-base`，不再嵌套挂载 `firmware` 和 `root`。目录里事先已有本地 `*.ipsw` 时执行 `fwprep install -local-ipsw`，否则先跑 `fetch-firmware.py --device MacBookAir10,1`，随后直接 `fwprep install -firmware <firmware> -root <guest> -ikernel /usr/local/bin/ikernel -device MacBookAir10,1`，不再查找下载出来的 `*.ipsw`。成功后 `rootfs-base/root` 有 `.system-volume` 和 `private/var/.data-volume`，`rootfs-base/firmware` 保留 `DeviceTree.*.im4p`，desktopd 再原子写入 `rootfs-base/.ready`。每个 Bot 的数据在卷 `maclaw-macos-data-<key>` 的 `/var/lib/maclaw/macos/state/<key>`，`IDROID_DATA` 指向它；overlay 的 lower 只有 `/opt/idroid-shared/rootfs-base/root`，不含合并点自身，upper/work 在同一数据目录，合并点就是 `mac/root`。release、stop 和 sleep 只停容器并卸载 overlay，状态卷保留。共享根可用 `DESKTOPD_MACOS_ROOT` 覆盖，宿主机默认 `/opt/idroid`，容器内只读挂载点固定为 `/opt/idroid-shared`。画面由镜像内置 `vnc_server.py` 留在容器内 `5900`。基础镜像继承 `27042/tcp`、`27043/tcp`、`5900/tcp`、`6080/tcp`、`8080/tcp`，Docker `FROM` 无法取消暴露；真正发布只由 desktopd 的 `--publish 127.0.0.1::6080/tcp` 控制，`5900`、`8080` 和 `27042` 不发布。镜像入口是 `tini -- /usr/local/bin/maclaw-macos-entry`。它在执行 `/opt/idroid/docker/entrypoint.sh` 之前，把共享层以可写 overlayfs 挂到 `$IDROID_DATA/mac/root`（`lowerdir` 不含 `ro,`，也不自引用 guest），把 `DeviceTree.*.im4p` 复制到 `$IDROID_DATA/mac/firmware/`，并在独立会话后台启动 `setsid -f websockify --web=/usr/share/novnc 0.0.0.0:6080 127.0.0.1:5900`。`-f` 让 util-linux 2.41 在调用者已是进程组组长时立即返回，避免 fork 后 `do_wait` 卡住、到不了 `exec entrypoint.sh`。`docker run` 不替换入口，也不传位置参数。用户 key 只通过 `MACLAW_MACOS_KEY` 传入，否则上游脚本会用它替换 `/sbin/launchd`。`EnsureMacOS` 不在容器启动后再套 overlay。固件准备容器只挂宿主机 `rootfs-base` 到容器内 `/opt/idroid-shared/rootfs-base`，避免相对挂载盖住上游入口，也避免嵌套卷挡住父目录里刚写好的固件。启动必须带 `--platform linux/arm64`、`-t`、`IDROID_DEVICE=MacBookAir10,1`、`IDROID_PROFILE=a1`、`--security-opt seccomp=unconfined`、`--security-opt apparmor=unconfined`、`--cap-add SYS_ADMIN`、`--memory-swap` 和 `--oom-score-adj=500`，绝不加 `--privileged`，发布地址只允许 `127.0.0.1`。没有 TTY 时 iDroid 早期启动会卡住。`/v1/capabilities` 只在 `runtime.GOARCH == "arm64"` 且 Linux 内核不低于 5.13、镜像就绪时报告 `macos.supported=true`；amd64 宿主机报告 `supported=false`，原因是 `requires arm64 Linux host`。

节点要跑 macOS bot 时，确认架构和能力：

```sh
docker version --format '{{.Server.Arch}}' | grep -Eq '^(arm64|aarch64)$' || exit 1
DESKTOPD_TOKEN=$(sed -n 's/^DESKTOPD_TOKEN=//p' /etc/maclaw/desktopd.env | tail -n 1 | tr -d '[:space:]')
curl -fsS -H "Authorization: Bearer ${DESKTOPD_TOKEN}" http://127.0.0.1:18081/v1/capabilities \
  | grep -q '"type":"macos","supported":true' || exit 1
```

资源按每 Bot 预留 6–9 GB 内存。磁盘大约是一份 25 GB 的共享只读 `rootfs-base`，再加上每个 Bot 自己的 `mac/root` overlay，不要按 Bot 数重复计算那 25 GB。`DESKTOPD_MACOS_ROOT` 是宿主机共享根，默认 `/opt/idroid`，只读挂到容器内 `/opt/idroid-shared`。不要把环境变量设成容器挂载点，也不要挂载覆盖镜像运行时 `/opt/idroid`。

`supported` 不是 `true` 时看 `reason`：不是 ARM64 Linux、内核低于 5.13，或镜像 `maclaw-macos:1` 还没拉到。镜像来自 `ghcr.io/rapidai/maclaw-macos:1`，由 `.github/workflows/macos-image.yml` 在 `ubuntu-24.04-arm` 上构建。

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
