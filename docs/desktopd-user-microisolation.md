# desktopd 用户之间微隔离

状态：**设计，未实施**。不引入虚拟机、gVisor 或 Kata。现网宿主机没有 `/dev/kvm`（见 `docs/desktopd-agent-computer-architecture.md` 文首部署决定），Firecracker 不在本方案里。

隔离的对象是不同账号。同一个人的 bot 继续共用一个 Linux 容器、同一个 Linux 用户 `desktop`、同一份浏览器登录和 `~/素材`。`desktop_mode=isolated` 只是这个容器里的另一块 X 屏幕，不另起容器。

## 现在的边界

一个账号一个 Linux 容器，名字是 `maclaw-desktop-` 加上 `UserKey`（`tenant\0user` 的 SHA-256 前 8 字节）。私有卷是 `/desktops`、`/home/desktop`、`/opt`、`/usr/local`，包装包卷是 `/usr`、`/etc`、`/var/lib/dpkg`、`/var/lib/apt`（`corelib/desktop.UserMounts`）。不同账号的文件已经分开。

还缺的是网络和宿主机身份：

| 容器 | 谁创建 | 今天的网络和能力 |
|---|---|---|
| Linux 桌面 `maclaw-desktop-*` | `Service.runContainer` | 默认 bridge。只限制内存、CPU、shm。Docker 默认能力里有 `NET_RAW`，没有 `NET_ADMIN` 和 `SYS_ADMIN` |
| 无头 workspace `maclaw-work-*` | `ensureWorkspaceLocked` | 同一批卷、同一套代理环境。桌面睡着时 bash 和文件走这里。标签是 `maclaw.work.*`，不进桌面回收 |
| redroid `maclaw-redroid-*` | `RedroidRunArgs` | `--privileged`，宿主机 `/dev` 可见。一个 Android bot 一个容器。adb 发布到 `127.0.0.1` |

三条路径都没有 `--network`。默认 bridge 的容器互通是开的。容器里的 CDP/noVNC 门禁听 `0.0.0.0`（`serve_gate`）。发布地址默认 `127.0.0.1`（`ParsePublishBind`）。Chromium 在容器里以 root 跑，并带 `--no-sandbox`。

出站代理是另一件事。`DESKTOPD_DESKTOP_PROXY_URL` 必须是私网网关地址，匿名监听只绑在那里。代理按来源 IP 决定 `proxy` / `direct` / `smart`，所以切换模式不改容器环境、不重建容器。`DesktopContainerIPs` 把 workspace 的地址记到主人的桌面容器名下。redroid 的系统代理由 `applyRedroidProxy` 写进 Android，不写容器环境。

短命的卷复制容器已经是 `--network none`（`computer_ops.go` 的 reset 备份）。它们不进下面的桥。

## 不做什么

- 不把同一个人的 bot 拆成多个 Linux 容器。
- 不把门禁改绑 `127.0.0.1`。docker-proxy 连的是容器的网桥地址，改了之后宿主机打不开画面。
- 不把发布地址改成 `0.0.0.0` 或公网。`ParsePublishBind` 已经拒绝。若改成局域网地址，容器可以绕回宿主机上的发布端口，桥上的隔离挡不住。本方案要求发布保持回环。
- 不加 `--security-opt no-new-privileges`。镜像用 `sudo` 跑 apt，supervisor 写了 `sudoers.d` 把代理环境留住。这项会让 `sudo` 失效。
- 不在代理开着时丢掉全部 `FORWARD`。Android 里很多连接不读 `http_proxy`。apt 对选中的镜像会写 `Acquire::http::Proxy::<host> "DIRECT"`（`apt_proxy_text`）。公网转发保持。
- 不把 `SYS_ADMIN`、`NET_ADMIN` 写成「还要再摘掉的能力」。默认能力里本来就没有它们。Linux 桌面要摘的是 `NET_RAW`。
- 不开 dockerd 范围的 `userns-remap` 而不给 redroid `--userns=host`。redroid 要宿主机设备，用户命名空间会把它弄坏。桌面和 workspace 挂同一批卷，必须在同一个用户命名空间里。

## 目标

一个 Linux 桌面或 workspace 不能拨号到另一个账号的画面端口，也不能拨号到宿主机上的 desktopd 管理口、dockerd 或元数据地址。它仍能走自己的代理，仍能按 apt 的 `DIRECT` 例外访问公网镜像。

一台还没有逃出容器的手机不能拨号到 Linux 桌面，也不能把另一台手机的流量或代理身份领到自己这边。逃出之后它仍等同于宿主机 root。那是第 4 段要收的，不在网络规则里假装已经收住。

## 第 1 段：两座桥

`br-maclaw` 只放 Linux 桌面和 workspace。`br-redroid` 只放手机和平板。网络名 `maclaw-desktops`、`maclaw-redroid`。两座都设置：

```
com.docker.network.bridge.enable_icc=false
com.docker.network.bridge.enable_ip_masquerade=true
com.docker.network.bridge.name=br-maclaw    # 或 br-redroid
--ipv6=false
```

IPv4 的 `icc=false` 挡不住 IPv6 链路本地地址，所以两座桥都关掉 IPv6。容器参数里再加 `--sysctl net.ipv6.conf.all.disable_ipv6=1`。

为什么分两座桥：redroid 是 `--privileged`，`NET_RAW` 摘不掉。它和 Linux 桌面在同一座二层网上时，可以伪造 ARP、改写桥的转发表。分桥之后，手机容器的网卡不在 `br-maclaw` 上，伪造帧到不了 Linux 桌面。

Linux 桌面和 workspace 加上 `--cap-drop NET_RAW`。没有原始套接字，同桥的桌面就不能伪造 ARP，也不能把别人的地址写成自己的源地址。`ping` 会失效。Chromium 和 apt 不依赖它。workspace 与桌面用同一条，避免桌面睡着之后走一条更松的路。

### 代理听两座桥的网关

匿名代理继续不带密钥，但只绑两座桥的网关，例如 `172.18.0.1:18083` 和 `172.19.0.1:18083`。不绑 `0.0.0.0`。一个 `ForwardProxy` 两个监听，共用同一份模式表和上游，否则按来源 IP 选路会裂成两套。

隔离打开时，`DESKTOPD_DESKTOP_PROXY_URL` 里的主机地址改由 desktopd 换成对应网关，端口沿用原 URL（缺省 18083）。旧的 `172.17.0.1` 不再作为监听地址。启动日志写明替换结果。Linux 容器的 `HTTP_PROXY` 用 `br-maclaw` 的网关，redroid 的 `applyRedroidProxy` 用 `br-redroid` 的网关。来回路径在同一块网卡上，反向路径过滤不会丢掉。

桌面容器的 `maclaw.desktop-proxy` 标签因此变化，现有的 `recreateReason` 会在下次打开时重建。这是期望行为，登录卷还在。

### 搬迁

新建参数不够。今天这三类容器的重建条件都不会因为「不在新桥上」而重建：

- 桌面 `recreateReason` 看卷、shm、镜像名、代理标签。
- workspace 只看镜像和包装包卷，不看代理标签。代理换了，睡着的 workspace 仍连着旧网关。
- redroid 只看机型、镜像和 adb 端口。代理是开机后用 adb 写的。

搬迁要显式做，并且做完必须离开默认 `bridge`。只 `network connect` 不拆掉旧桥，容器有两张网卡，旁路还在。

- 桌面和 workspace：重建条件加上「不在 `maclaw-desktops`」和「代理标签不是本桥网关」。重建沿用现有卷，不改文件属主。
- redroid：不把换代理写成重建。单独做一次 `network connect maclaw-redroid`，再 `network disconnect bridge`，然后 `applyRedroidProxy`。`/data` 卷不动。

`docker run --network none` 的卷复制保持原样。

### 宿主机防火墙

用这台机器上 Docker 正在用的那个 iptables 后端（`iptables --version` 先看），这样规则和 Docker 的链在一起。Docker 重载时会改自己的链，转发规则放进它保留的 `DOCKER-USER`。本机入站用自己的 `MACLAW-INPUT`，从 `INPUT` 跳进来，启动时先清空再写，做到可重复执行。

对 `br-maclaw` 和 `br-redroid` 各自：

1. `INPUT`：从该桥进来、状态是 `ESTABLISHED,RELATED` 的放行。新连接只放行目标为本桥网关、TCP 端口为代理端口的包。其余从该桥进来、目标是本机的包丢掉。从 `docker0` 绕到这个网关地址的包同样丢掉。
2. `DOCKER-USER`：两座桥之间的转发丢掉。目标是 `169.254.169.254/32`、其余链路本地和私网（本桥网关除外）的新连接丢掉。公网转发放行。相关、已建立的连接放行，放在丢弃规则前面。

代理没起来时维持今天的直连兜底，第 2 条里的公网放行本来就在。第 1 条仍然丢掉到本机管理口和元数据的新连接。

### redroid 桥上的端口锁

`icc=false` 和分桥挡的是正常转发。privileged 容器仍能在 `br-redroid` 上伪造另一台手机的源地址。代理只看来源 IP，伪造会变成另一个账号的出站模式。

desktopd 在 redroid 容器起来之后、在已有容器被接到新桥之后，立刻在宿主机侧处理它的 veth。这些标志在宿主机网桥上，容器里改不掉：

- `isolated on`：这个口只能和未隔离的口通信，手机口之间不转发。
- `learning off`，并写入该口 MAC 的静态 FDB。否则关学习之后，宿主机发给容器的单播没人收。
- 在桥的 prerouting 上锁源地址，不要只写 `FORWARD`。发给网关的包是本机交付，不走 `FORWARD`。IPv4 源地址和 ARP 的发送方地址都必须是 Docker 分给这个容器的地址，否则丢掉。

对账放在现有的周期扫描旁边（同类事情见 `bootwatch`）。容器重建、dockerd 重启都会换 veth，扫到就补。Linux 桥不需要这套，因为 `NET_RAW` 已经摘掉。

### 这一段做完可以核对的事

- 桌面 A 连接桌面 B 的网桥地址加门禁端口，失败。
- 桌面 A 连接宿主机管理口，失败。连接自己网关的代理端口，成功。
- 桌面 A 连接 `169.254.169.254`，失败。按 apt 的 `DIRECT` 例外访问公网镜像，成功。
- redroid A 连接 Linux 桌面 B 的网桥地址，失败。
- redroid A 把源地址改成 redroid B 的地址再连代理，连接被桥丢掉，不记成 B 的模式。
- 卷复制容器仍然 `--network none`。
- 宿主机经 `127.0.0.1` 的发布端口打开 noVNC。容器里门禁仍是 `0.0.0.0`。
- `docker inspect` 里这三类长寿命容器的网络只有一座新桥，没有 `bridge`。
- 桌面睡眠后新拉起的 workspace，代理环境是 `br-maclaw` 的网关。

回退：容器接回默认 `bridge` 并拆掉新桥，删掉 `MACLAW-INPUT` 和 `DOCKER-USER` 里本方案的规则，代理绑回原来的网关。卷不动。

## 第 2 段：进程数

Linux 桌面和 workspace 加上 `--pids-limit 4096`。一个账号里有多块 bot 屏幕，Chromium 的进程数会上去，1024 偏紧。redroid 不加。

能力改动停在第 1 段的 `NET_RAW`。其余等一台真实的 `maclaw-gui` 上看过实际能力再动。

## 第 3 段：用户命名空间

与第 1 段分开做，单独一个维护窗口。第 1 段重建容器时不改卷的属主。

dockerd 打开 `userns-remap`。Linux 桌面和 workspace 使用映射后的根。redroid 的 `docker run` 显式 `--userns=host`。默认 seccomp 保持，容器里不能再嵌套用户命名空间。

已有卷里的文件属主是宿主机 uid。映射打开之后，容器里的 root 和 `desktop` 对不上这些文件，浏览器登录会看起来像丢了。一次一个用户：桌面和 workspace 都停掉，四块私有卷和四块包装包卷先整份复制，再按 `/etc/subuid` 的起始偏移改属主，然后才启动。复制还在时可以改回去。新用户没有旧卷，不用迁。

这一段之后，Linux 容器逃出到宿主机时是映射过的普通 uid。redroid 仍是宿主机 root，直到第 4 段。

4.15 上的用户命名空间本身有过漏洞。第 4 段的内核升级仍然要做。第 3 段的价值是：在升级之前，Linux 桌面的逃逸不再直接是宿主机 root。

## 第 4 段：redroid 降权

前提是宿主机内核到 5.4（Ubuntu 18.04 的 HWE 即可）。binderfs 从 Linux 5.0 才有。4.15 上 redroid 只能继续 `--privileged`。

降权之后用 binderfs 和具体的设备节点，去掉 `--privileged` 和整份 `/dev`。在那之前，手机容器等同于宿主机 root。cgroup v1 的 `release_agent`，或者挂载宿主机磁盘，都能出去。出去之后它能改宿主机上的防火墙。第 1 段对它只在逃出之前有效。

## 改哪些代码

| 位置 | 改动 |
|---|---|
| `desktopd/service.go` `runContainer`、`recreateReason` | `--network maclaw-desktops`、`--cap-drop NET_RAW`、IPv6 sysctl；重建条件加上网络 |
| `desktopd/workspace.go` `ensureWorkspaceLocked` | 与桌面同一组网络、`NET_RAW`、pids、代理标签 |
| `corelib/desktop/redroid.go` `RedroidRunArgs` | 增加网络参数。空字符串保持今天的默认桥，现有 argv 测试不用改语义。隔离打开时传入 `maclaw-redroid`，并带 `--userns=host`（第 3 段） |
| `desktopd/cmd/desktopd/main.go` 与 `forwardproxy.go` | 建桥、写防火墙、一个代理两个监听；隔离打开时用网关替换代理 URL 的主机 |
| 新的对账，挂在 `bootwatch` 同类周期上 | 只处理 `br-redroid` 的 veth：隔离、关学习、静态 FDB、源地址 |
| redroid 打开路径 | 搬迁时拆掉默认桥，并再执行 `applyRedroidProxy` |

第 2 段的 `--pids-limit` 可以和第 1 段一起提交。第 3 段和第 4 段各自独立。

## 做完之后仍然成立的事

同一个人的 bot 仍共享浏览器登录和 `~/素材`。共享内核上的漏洞，在第 3 段之前，Linux 容器逃出仍是宿主机 root。desktopd 的 API 令牌仍然管着全部账号。发布地址若被改成局域网 IP，绕回发布端口的路会重新打开。
