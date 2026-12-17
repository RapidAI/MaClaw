# desktopd 用户之间微隔离（无虚拟机）

| 项 | 值 |
|---|---|
| 作者 | （待填） |
| 日期 | 2026-12-05 |
| 状态 | 第 1 阶段已在 desktopd 实现（`DESKTOPD_USER_ISOLATION` 缺省关闭）；2026-12-17 完成 v4 加固，2026-12-18 起模块/sysctl/持久化/iptables/ip6tables/ebtables/nft 与桥漂移由 desktopd 自动维护（见「自动维护（2026-12-18）」）。第 3 段 userns-remap 支持 redroid 自动 `--userns=host`，但 dockerd 配置/卷 chown 仍需维护窗口；第 4 段 redroid 降权未实施。 |
| 决策来源 | `docs/desktopd-user-microisolation.md`（已评审草案）。本文把那些决定对照当前代码写成可实施设计。代码与草案冲突时，以代码为准，并在文中点明。 |
| 范围 | `desktopd`、`corelib/desktop`、`desktopd/image/desktop_supervisor.py`。不改 Hub 协议，不改 GUI。 |

## Overview

同一个 Docker 宿主机上，不同账号的 Linux 桌面、无头 workspace 和 redroid 今天都接在默认 `bridge` 上，容器之间可以互拨。文件已经按账号分卷，网络和宿主机身份没有。本设计不加虚拟机，也不把同一个人的 bot 拆成多个 Linux 容器。它用两座 `icc=false` 的桥把 Linux 和 redroid 分开，从 Linux 桌面和 workspace 摘掉 `NET_RAW`（挡 ARP，不挡 `IP_FREEBIND`），并在两座桥的宿主机 veth 上锁 IPv4 源地址；redroid 口还要锁 ARP。IPv6 链路本地要靠 `br_netfilter` 把帧送进 ip6tables，不能假设 `DOCKER-USER` 已经存在。`MACLAW-INPUT` 丢掉到宿主机管理口的新连接（用户态 docker-proxy 的发夹走这里，不走 `FORWARD`）。公网出站保留：Android 大量连接不读 `http_proxy`，apt 对自动选出的公网镜像（`deb.debian.org` 或 `mirrors.tencent.com`）还有 `DIRECT` 例外。

匿名出站代理继续不带密钥，不绑 `0.0.0.0`。一个 `ForwardProxy`、多个监听、一张模式表。每次开关为 on 的进程启动都先听原来的网关和两座桥的网关。pending 是本进程里的活集合：只算正在跑、并且仍在错误网络上、veth 没锁上、或代理没写上的容器。停着的桌面和手机关不进这个集合，sweep 也不把它们开机。集合变空才关掉旧监听；后来的唤醒做完一只，就在同一进程里把它拿掉。手机要 sweep 的四条加上 `redroidProxyURL()` 那次写入才算做完，不能只凭锁和代理；双宿主留在集合里。不另存「已经搬完」的文件。发布地址在隔离打开时必须是回环。redroid 在宿主机内核还没有 binderfs 之前继续 `--privileged`；那之前它逃出容器就是宿主机 root，网络规则只在逃出之前有效。pending 和回退计数出现在已有的 `GET /v1/health` 里。

## Background & Motivation

### 现网宿主（记录在案，不是这次重新登录核对的）

`docs/desktopd-agent-computer-architecture.md` 文首（2026-10-19 只读核对）写明：现网是 `dockerd.mypapers.top`，腾讯云 `SA2.LARGE8`，北京五区，Ubuntu 18.04，内核 4.15，4 vCPU，约 7.6 GiB。这台机器自己是 KVM 客户机，客机里没有 `/dev/kvm`，CPU 标志里没有 `svm`，也没有 `kvm` 模块。Firecracker 不在这台机器上实施，也不用软件仿真顶上。因此本方案不引入 Firecracker、Kata、gVisor 或任何需要 `/dev/kvm` 的运行时。

内核 4.15 还有两件和后文有关的事实，同样来自那份记录和内核版本，而不是这次在机器上复测：

- binderfs 从 Linux 5.0 才有。Ubuntu 18.04 的 HWE 内核是 5.4，够用。在那之前 redroid 只能 `--privileged`。
- 4.15 默认是 cgroup v1。`--privileged` 容器可以写 `release_agent`，也可以通过可见的宿主机磁盘设备挂载宿主文件系统。两条都是宿主机 root。

### 今天的边界（对照代码）

一个账号一个 Linux 容器。名字是 `maclaw-desktop-` 加上 `UserKey`：`tenant`、一个 NUL、`user` 的 SHA-256 前 8 字节的十六进制（`corelib/desktop/desktop.go` `UserKey`，`desktopd/service.go` `containerName`）。`desktop_mode=isolated` 不另起容器。`Spec.BotID` 的注释写明：UserID 是主人，容器是主人的，只有 X 屏幕是 bot 的。`desktopd/botshare.go` 开头同样写：一个主人的容器放主人的屏幕和每个 isolated bot 的屏幕。

卷已经按账号分开（`UserMounts` = `PackageMounts` + `PrivateMounts`）：

| 卷 | 容器内路径 | 函数 |
|---|---|---|
| `maclaw-usr-<key>`、`maclaw-etc-<key>`、`maclaw-dpkg-<key>`、`maclaw-apt-<key>` | `/usr`、`/etc`、`/var/lib/dpkg`、`/var/lib/apt` | `PackageMounts` |
| `maclaw-desktops-<key>`、`maclaw-home-<key>`、`maclaw-opt-<key>`、`maclaw-local-<key>` | `/desktops`、`/home/desktop`、`/opt`、`/usr/local` | `PrivateMounts` |

无头 workspace `maclaw-work-<key>`（`ensureWorkspaceLocked`）挂同一批卷。桌面睡着时 bash 和文件走这里。它的标签是 `maclaw.work.*`，不是 `maclaw.tenant` / `maclaw.user`。回收器只按 `label=maclaw.tenant` 扫（`reaper.go`），所以 workspace 不会被当成桌面停掉。

redroid 是另一个容器：`maclaw-redroid-<botkey>`，一个 Android bot 一个，数据卷 `/data`（`RedroidContainerName`、`RedroidRunArgs`）。它不挂 Linux 那八块卷。

三条长寿命路径的 `docker run` 都没有 `--network`，因此落在默认 `bridge` 上，ICC 开着：

| 容器 | 创建点 | 今天的限制 | 今天没有的 |
|---|---|---|---|
| `maclaw-desktop-*` | `Service.runContainer` | `--memory`、`--cpus`、`--shm-size`、`--restart unless-stopped`。没有 `--privileged`，没有 `--cap-add` | `--network`、`--cap-drop`、`--pids-limit`、IPv6 sysctl |
| `maclaw-work-*` | `ensureWorkspaceLocked` | 同一套内存/CPU 和代理环境，`--restart no`，不发布端口。注释写明 no extra capabilities | 同上，另外今天不写 `maclaw.desktop-proxy`，重建只看镜像和包装包卷 |
| `maclaw-redroid-*` | `RedroidRunArgs` | `--privileged`，`--publish` 只绑 adb（`publishBind`，空则 `127.0.0.1`） | `--network`。重建只看机型、镜像、adb 端口（`redroidRecreateReason`）。代理是开机后 `applyRedroidProxy` 用 adb 写的 |

Docker 默认能力集包含 `NET_RAW`，不包含 `NET_ADMIN` 和 `SYS_ADMIN`（moby 的默认 capability 列表；本仓库的 Linux `docker run` 没有把这两项加回去）。所以 Linux 侧要摘的只有 `NET_RAW`。redroid 的 `--privileged` 打开全部能力并让宿主机 `/dev` 可见，`NET_RAW` 摘不掉。

容器内 CDP/noVNC 门禁听 `0.0.0.0`（`desktop_supervisor.py` `serve_gate`：`server.bind(("0.0.0.0", listen_port))`）。`desktopd/file_case_test.go` 把这个绑定钉住。docker-proxy 拨的是容器在桥上的地址，改成 `127.0.0.1` 之后宿主机打不开画面。发布侧默认 `127.0.0.1`。`ParsePublishBind` 拒绝 `0.0.0.0`、公网地址和非 IPv4；它允许 RFC1918（`publish.go`，`publish_case_test.go` 用 `10.1.2.3` 断言成功）。`PublishBind` 今天不是重建条件（`service.go` 字段注释）：已经按 `0.0.0.0` 发布的旧容器会一直这样，直到别的原因把它换掉。

Chromium 在容器里以 root 启动，带 `--no-sandbox`（`browser_argv`）。`browser_test_type_flags` 的注释说明这是容器内 root 所必需的。本方案不改浏览器的 uid，也不把它当成网络隔离的替代。

出站代理是另一条路。`DESKTOPD_DESKTOP_PROXY_URL` 必须是带端口的 `http://` 私网地址（`DesktopProxyBind`）。`main.go` 用它做匿名监听的唯一绑定，并拒绝通配。模式存在 `ProxyModeStore`，由连接的来源 IP 决定 `proxy` / `direct` / `smart`（缺省 `smart`）。未知 IP 不得套用别人的模式（`modeForIP`）。`DesktopContainerIPs` 把 `maclaw-desktop-*` 和 `maclaw-work-*` 的地址记到主人的桌面容器名下。它不看 `maclaw-redroid-*`。因此今天手机流量即使走到这个代理，也只会落到缺省模式，不会落到主人显式选择的模式。redroid 的系统代理由 `applyRedroidProxy` → `RedroidSetProxyADBArgs` 写入 Android，不写容器环境，所以换代理不重建手机容器。

短命的卷复制容器已经是 `--network none`（`computer_ops.go` `resetModeVolumes` 的 `docker run --rm --network none`）。它们没有网卡，不进下面的桥。

宿主机上的管理面：desktopd API 默认 `:18081`（`DESKTOPD_ADDR`），带密钥的转发代理默认 `:18082`（`DefaultForwardProxyAddr`）。dockerd 管理口是本机套接字。腾讯云元数据名字 `metadata.tencentyun.com` 会解析到链路本地地址（代码注释写的是 169.254 这一类；字面量 `169.254.169.254` 已在 `proxyTargetAllowed` 里拒绝）。名字要等拨号时解析才拒绝，不走代理的 TCP 不受这一层管。

### 痛点

1. 账号 A 的桌面可以拨号到账号 B 的桥地址加门禁端口。门禁有 Bearer，但未认证连接已经能打到 gate，认证失败之前占用线程；同桥还可以对 B 的其它端口做同样的事。
2. 容器可以拨号到宿主机上桌面容器能路由到的本机地址（desktopd、dockerd 的 TCP 端口若存在、元数据）。`ParsePublishBind` 的注释写明：Docker 的发布规则会绕过宿主机防火墙。发布若绑在局域网地址上，DNAT 或 docker-proxy 能把这种拨号送进另一个容器。
3. `--privileged` 的 redroid 和 Linux 桌面在同一座二层网上时，可以伪造 ARP、改桥的 FDB，也可以把源地址改成另一台手机，从而在「只看来源 IP」的匿名代理上冒用别人的出站模式。
4. IPv4 的 `icc=false` 不管 IPv6 链路本地。桥在二层转发 ethertype `0x86DD`。这些帧只有加载了 `br_netfilter` 且 `net.bridge.bridge-nf-call-ip6tables=1` 时才进 ip6tables。`docker network create --ipv6=false` 不会为这座网络建 ip6tables 隔离；守护进程关掉 IPv6 时，`ip6tables -S DOCKER-USER` 经常是错误而不是空链。容器 sysctl 和桥设备自己的 `disable_ipv6` 都挡不住这件事。

## Goals & Non-Goals

### Goals

- 一个 Linux 桌面或 workspace 不能拨号到另一个账号的画面端口，也不能对新连接拨号到宿主机管理口、dockerd 或元数据地址。
- 它仍能走自己桥网关上的匿名代理，仍能按 apt 的 `DIRECT` 例外访问自动选出的公网镜像（`deb.debian.org` 或 `mirrors.tencent.com`）。`DESKTOPD_DESKTOP_PROXY_URL` 没设置时，公网直连兜底保持，这和监听失败不是同一件事。
- 一台还没有逃出容器的手机不能拨号到 Linux 桌面，也不能把另一台手机的源地址或 ARP 身份变成自己的。
- 同一个人的 bot 继续共用一个 Linux 容器、同一个 Linux 用户、同一份浏览器登录和 `~/素材`。
- 第 1 段重建容器时不改卷的属主。卷复制容器继续 `--network none`。
- 隔离可以回退：容器接回默认 `bridge`，删掉本方案的防火墙规则，代理绑回原来的网关。卷不动。

### Non-Goals

下列各项是已经否决的做法，不是「以后再看」的备选。实施时不要把它们加回来。

- 不引入 Firecracker、Kata、gVisor 或其它虚拟机。记录在案的宿主没有 `/dev/kvm`。
- 不把同一个人的 bot 拆成多个 Linux 容器。`desktop_mode=isolated` 仍是主人容器里的另一块 X 屏幕。
- 不把容器内 `serve_gate` 改绑 `127.0.0.1`。
- 不把发布地址改成 `0.0.0.0` 或公网。隔离打开时也不接受局域网发布地址。关着隔离时，`ParsePublishBind` 现有的 RFC1918 契约不动。
- 不加 `--security-opt no-new-privileges`。镜像用 `sudo` 跑 apt。`write_sudoers_proxy_env` 写 `etc/sudoers.d/maclaw-proxy-env`，内容是 `Defaults env_keep += "http_proxy https_proxy ..."`，让 `sudo` 的 `env_reset` 留下代理变量。`no-new-privileges` 会让 `sudo` 的 setuid 失效。
- 不在代理开着时丢掉全部 `FORWARD`。公网转发保持。
- 不把 `NET_ADMIN`、`SYS_ADMIN` 写成 Linux 桌面「还要再摘的能力」。默认集里没有它们。Linux 桌面和 workspace 只 `--cap-drop NET_RAW`。
- 不在没给 redroid `--userns=host` 的情况下打开 dockerd 范围的 `userns-remap`。同一个账号的桌面和 workspace 挂同一批卷，必须同一边：都走映射，或都 `--userns=host`。还没迁的其它账号可以暂时 `--userns=host`。redroid 要宿主机设备。映射是整个 dockerd 的一个 `dockremap`，不是每个账号一段。
- 不把 Linux 和 redroid 放在同一座桥上。privileged 容器可以 ARP 欺骗并污染 FDB。
- 不在第 1 段给 redroid 加 `--pids-limit`。4096 只加在 Linux 桌面和 workspace 上。
- 不把 redroid 换代理或换桥写成 `docker rm`。网络搬迁是 `network connect` / `network disconnect`。只有容器正在跑、并且发布出来的 adb 映射陈旧时，才允许对这一只 `docker restart`（卷和 `/data` 不动）。停着的手机没有 adbd，`docker port` 仍可能打印保存的映射，这不是映射陈旧，不得为此重启。任何 adb 之前先 `lockRedroidVeth`。开机等待在短探测之前，上限 `RedroidFirstBootWait`；等待之前的 10 秒失败不得中止打开。短探测是等待之后的 `RedroidADBConnectArgs`（10 秒、`redroidConnectOK`），不能代替四条，也不是「调用过 `connectRedroidADB`」。`applyRedroidProxy` 在四条之后，用 `redroidProxyURL()`。不调用仍会在返回前写代理的旧 `connectRedroidADB`。不因为 inspect 里只剩一座网、或只因为锁成功并且写了 `redroidProxyURL()`，就当成已经搬完。已经在目标网上不是跳过 restart 和这次写入的理由。双宿主留在 pending。
- 不在第 1 段 `chown` 卷。用户命名空间是单独的维护窗口（第 3 段）。
- 不改门禁令牌、不改 desktopd API 令牌的权限模型。令牌仍然管着全部账号。
- 不宣称第 1 段能挡住已经逃出 redroid 的宿主机 root。那是第 4 段，而且依赖内核升级。

## Key Decisions

1. **两座桥，不一座。** `maclaw-desktops`（`br-maclaw`）只放 Linux 桌面和 workspace；`maclaw-redroid`（`br-redroid`）只放手机和平板。同一座二层网上，privileged redroid 可以伪造 ARP。分桥之后伪造帧到不了 Linux 桌面。
2. **Linux 摘 `NET_RAW`，IPv4 源地址另用宿主机锁。** `--cap-drop NET_RAW` 去掉 `AF_PACKET` / `SOCK_RAW`，同桥桌面不能伪造 ARP，也不能改自己的 MAC（`SIOCSIFHWADDR` 要 `NET_ADMIN`，默认集里没有）。它不能阻止 `IP_FREEBIND`：从 Linux 2.4 起这个套接字选项没有能力检查，进程可以 `bind` 一个非本机地址，发出源地址是别人桥地址的包。同子网的严格 `rp_filter` 不会丢掉这种包，回程接口就是进来的那块桥。Key Decision 5 里「来回在同一块网卡上」只说明代理回包不会被反向路径过滤丢掉，不是源地址 ACL。所以 `br-maclaw` 的每个 veth 做与 redroid 相同的宿主机 `raw PREROUTING` physdev 源地址锁，只允许 Docker 分给该口的 IPv4。Linux 口不加 ARP 锁、不加 `isolated`。`ping` 会失效。Chromium 和 apt 不依赖 `NET_RAW`。workspace 用同一条。匿名代理是 TCP，`modeForIP` 在 accept 之后才看源地址；没有 ARP 欺骗时 SYN-ACK 送到受害者的 MAC，受害者 RST，所以只靠 `NET_RAW` 多半挡得住「冒用别人的代理模式」。它挡不住单向伪造的数据报。不要把后一句写成已经被 `NET_RAW` 收住。
3. **redroid 的源地址和 ARP 锁在任何 adb 之前装上。** `isolated on` 只阻止隔离口之间互访，不阻止对桥的宿主机口发 ARP 或伪造 IPv4，匿名代理就听在宿主机口上。`learning off` 停的是 FDB 学习，不是宿主机邻居缓存。真正的控制是 ARP 规则和 `raw PREROUTING` 源地址规则，而且它们认的是容器说不了名字的宿主机 veth。`lockRedroidVeth(container)` 在 `runRedroid` 返回前调用。已经存在的手机不走 `runRedroid`：`network disconnect` 成功之后，以及一次换掉 veth 的 `docker restart` 之后，都先 `lockRedroidVeth`，再做任何 adb。`openRedroidUnlocked`（`redroid.go`）在 `runRedroid` 或 `docker start`（`!current.Running`）之后，以及容器已经在跑的那一支，今天都会落到同一个 `connectRedroidADB`。该函数在 `redroidBootWait`（等于 `RedroidFirstBootWait`，3 分钟）里重试 connect、用 `RedroidWaitBootADBArgs` 等到 `boot_completed`、设方向，然后在返回前调用 `applyRedroidProxy`，主机是 `s.desktopProxy()`。开关打开后不得再调用这个未拆开的函数：sweep 里正在跑的手机，和打开的两支，走 Key Decision 7 的同一段。`connectRedroidADB` 拆开，开机等待（connect 重试、`RedroidWaitBootADBArgs`、方向，预算仍是 `RedroidFirstBootWait`）留在 helper 里，helper 不再调用 `applyRedroidProxy`。写代理只在四条之后，由调用方执行，主机是 `redroidProxyURL()`。开关关闭时，打开仍在这次等待之后写代理，`redroidProxyURL()` 等于 `desktopProxy()`，结果与今天相同。`refreshRedroidProxiesOnce` 仍直接调用 `applyRedroidProxy`，它面对的是已经开机的手机，不代替搬迁顺序，也不充当第三条事实。对不上唯一一个 master 为 `br-redroid` 的对端，就不算搬完，留在 pending，不写 Android 的代理。20 秒循环只修补 dockerd 重建出来的 veth，不代替这次同步调用。`bootWatcher.once` 仍然只对 `maclaw-desktop-` exec `desktop_supervisor.py boot`。
4. **IPv6 必须进 ip6tables 的 FORWARD，不能只写一条没人跳的链。** `--ipv6=false` 加上容器 `--sysctl net.ipv6.conf.all.disable_ipv6=1` 仍然要有：前者不分配 IPv6 子网，后者让守规矩的栈不要先发 IPv6。privileged 容器能把 sysctl 改回 0，桥设备的 `disable_ipv6` 也不阻止二层转发。打开隔离前要确认 `br_netfilter` 已加载，并把 `net.bridge.bridge-nf-call-ip6tables` 写成 1（写失败则退出）。ip6tables 的 `FORWARD` 第一条必须是跳进 `DOCKER-USER`；Docker 没建这条链或这条跳转时由 desktopd 建。全丢规则放在这条会被走到的链里。探测 IPv4 的 `iptables -S DOCKER-USER` 并宣布「ip6tables 用同一族」不够。同一套二进制不等于同一条包路径。验收要在记录中的 4.15 宿主上把容器 `disable_ipv6` 改回 0，再证明它 TCP 不到另一容器的 `fe80::`。PR 1 的规则文本比对不能单独作为打开开关的依据。
5. **匿名代理是一个 `ForwardProxy`、多个监听、一张模式表。** 稳态的新监听只绑两座桥的网关，永不绑 `0.0.0.0`。端口沿用 `DESKTOPD_DESKTOP_PROXY_URL`（现有例子是 18083）。Linux 的 `HTTP_PROXY` 用 `br-maclaw` 的网关，redroid 的 `applyRedroidProxy` 用 `br-redroid` 的网关（`redroidProxyURL()`），这样回包和请求在同一块网卡上。`ProxyModeStore.attach` 已经能挂多个 `*ForwardProxy`，`Set` 会在每一个上关隧道；两个对象只要共享 `Modes` 和 `Upstreams`，模式选择不会裂开。选一个对象是为了少改：一份 `tunnel` 映射、一次 `Stop`，不是唯一正确的结构。实现把今天的单个 `listener` 改成切片，每个地址一个 `Serve` 协程，共用一个 `*http.Server`（当前 Go 上 `Shutdown`/`Close` 能停掉这些 `Serve`）。测试里拨 `p.listener.Addr()` 的地方改为指定下标。不要同时又做两个 `ForwardProxy`。每次开关为 on 的进程启动都先听旧网关和两个新网关。旧监听是否还在，只看本进程的 pending 活集合（Key Decision 7），不看一份扫完就冻结的计数。不持久化「搬迁已完成」。
6. **redroid 的桥地址记到主人的桌面容器名下。** 否则手机不会走主人的 `proxy` / `direct` / `smart`，源地址伪造也没有「变成另一个账号的模式」这个后果（未知 IP 已经落到缺省 `smart`）。映射加上之后，端口锁才是这个威胁的对策。未知 IP 继续不得套用别人的模式。
7. **正在跑的容器必须离开默认桥；停着的不开机。** 只 `network connect` 不 `disconnect`，容器有两张网卡，旁路还在。桌面和 workspace 的两条网络原因互斥，并且在 PR 3 写明，不只写在 PR 5。开关不是 `on`：`recreateReason` 和 `ensureWorkspaceLocked` 保持今天的检查。只挂默认桥的容器不重建，没有 `maclaw.desktop-proxy` 的 workspace 不 `rm`，不调用 `lockBridgeVethSource`，也不装 `raw PREROUTING`。开关为 `on`：原因才是网络集合不是恰好 `{maclaw-desktops}`，或代理标签不等于 `desktopProxy()`（`br-maclaw` 的网关）。空的 workspace 标签就是这个不符，新容器写入该标签。开关在回退之后关掉：唯一新增的原因是仍在 `maclaw-desktops` 上（不在默认桥），不得同时给出 `not on maclaw-desktops`。已经只在默认桥上的仍不重建。这条用于正在跑的 sweep，以及下次合法唤醒 / `ensureWorkspaceLocked`，仍不对停着的容器 `docker start`。redroid 不为此 `rm`，也不把网络或代理写进 `redroidRecreateReason`。`main.go` 把 `EnforceWakeReason` 设为 true。`requireWakeToStart`（`sleep.go`）只放行 `bot-desktop` 和 `human-wake`。`createUnlocked` 在 `recreateReason` 非空时、`installImage` 之前就调用它（`create-recreate`），容器被删掉之后、`runContainer` 之前再调用一次（`create-run`），容器存在但没在跑时、`docker start` 之前再调用一次（`create-start`）。sweep 的 spec 没有唤醒原因。直接调用会得到 `ErrWakeDenied`，正在跑的桌面留在 `bridge` 上，pending 到不了 0，旧监听不关。给每只 spec 填 `human-wake` 会放行，同时把停着的桌面 `docker run` 起来。

正在跑且需要重建的桌面仍走 `createUnlocked` 整段，包括 `keepUserLayer`。放行只给未导出字段 `Spec.sweepRunningRecreate`（无 json 标签，HTTP 写不进去）。只有 `sweepRecreateRunningDesktop` 在 inspect 看到 `State.Running` 之后把它设上。`createUnlocked` 在拆容器之前计算 `runningRecreate := spec.sweepRunningRecreate && current.Running`。只有这个局部变量跳过同一次调用里的 `create-recreate` 和随后的 `create-run`：重建会把容器删掉，第二次检查否则仍会拒绝。`create-start` 不读这个字段。字段设了但容器没在跑，`runningRecreate` 为假，仍然返回 `ErrWakeDenied`，不 `docker start`。不增加第三种公开的 `WakeReason`，也不把 `EnforceWakeReason` 关掉。

停着的桌面不进 pending，也不启动。下次带 `bot-desktop` 或 `human-wake` 的唤醒走 `ensureUnlocked`：`recreateReason` 非空就先 `requireWakeToStart`，再 `createUnlocked`，不会对旧容器 `docker start`。开关不是 `on` 且容器只挂默认桥时，这条网络原因为空，短路仍在，不会拆掉再以不带 `--network` 的 argv 建回去。停着的 workspace 同样不启动。开关为 `on` 时，`ensureWorkspaceLocked` 在 `docker start` 之前看网络和代理标签，空标签是不符。开关不是 `on` 时不看空标签：没有 `maclaw.desktop-proxy` 不 `rm`。开关关掉且 workspace 仍在 `maclaw-desktops` 上时，只看「不在默认桥」，不得同时是 `not on maclaw-desktops`。停着的 redroid 可以在停着的时候先 `network connect maclaw-redroid`，再 `network disconnect` 其它网。connect 成功时，下次 `openRedroidUnlocked` 的 `docker start` 已经在 `maclaw-redroid` 上。connect 没成功时它仍只挂在 `bridge` 上，而且不在 pending。下次打开不得先拆这唯一的网，要走下面那一段先 connect 再 disconnect 的修理。它没有 adbd。`docker port` 仍可能打印保存的映射，这不是「映射陈旧」，不得因为 adb 连不上就 `docker restart`。

pending 是本进程里的容器名集合，不是扫完就冻结的计数。成员只有正在跑、并且仍在错误网络上、veth 没锁上、或代理没写上的容器。后来的唤醒做完一只，就在同一进程里把它拿掉。手机的「做完」是 sweep 的四条加上 `redroidProxyURL()` 那次写入，不是「锁成功并且写了代理」。双宿主留在集合里。sweep 这一遍结束之后，集合空则关旧监听，非空则留着。之后每次集合变化都按同一条再判断，包括后来的唤醒把最后一只做完。全是停着的容器时集合为空，旧监听关掉。这些停着的容器仍挂在默认桥上，但没有 veth，不互拨。`icc=false` 盖不住还留在默认桥上的正在跑的桌面，所以那些必须在 sweep 里搬走。不另存「搬迁已完成」文件。进程重启先绑旧监听，再重新数这个集合。

正在跑的 redroid 与后来的 `openRedroidUnlocked`（`docker start` 和已经在跑的两支）是同一段，不是两套顺序。容器已经在跑：sweep 不把停着的手机 `docker start`，打开可以先 `docker start`。若还没有 `maclaw-redroid`，先 connect，再 disconnect 其它网。然后 `lockRedroidVeth`，集合已经恰好也要锁。锁失败或集合不是恰好 `{maclaw-redroid}`，就返回，不做后面的 adb，不写代理，名字留在 pending。正在跑且发布的 adb 映射陈旧时，`docker restart`（卷和 `/data` 不动），再锁一次，然后才做任何 adb。停着的手机不得因为 `docker port` 仍打印保存的映射就重启。接着跑拆出来的开机等待，上限 `RedroidFirstBootWait`。这次等待之前的 10 秒探测不得中止打开：刚 `docker start` 的手机 adbd 还没起来，短探测失败是预期。等待结束之后才评四条。第三条是 `RedroidADBConnectArgs`（10 秒、`redroidConnectOK`），不是开机等待本身，也不是「调用过 `connectRedroidADB`」。四条都成立才 `applyRedroidProxy`（`redroidProxyURL()`）：网络集合恰好一座、`docker port` 仍有 adb、这次短 connect 成功、默认路由经过新网关。任一失败就返回，不写代理，名字留在 pending。只有四条成立并且这次写入用的是 `redroidProxyURL()`，才从 pending 拿掉。只锁上、或只写了代理、或仍双宿主，都不拿掉。已经在 `maclaw-redroid` 上不是跳过第二次 sweep 的理由：映射陈旧仍要 restart，四条或代理没过仍要再写。

8. **发布保持回环，隔离打开时强制。** `ParsePublishBind` 今天允许 RFC1918。局域网发布会让容器把包送到宿主机地址，Docker 再 DNAT 或用 docker-proxy 送进别的容器。防火墙会挡这条路，但发布绑回环之后这条路的目标根本不存在，规则写错也开不了。隔离关闭时不收紧现有契约，避免打断已经合法使用内网绑定的部署。
9. **防火墙用 Docker 正在用的那个 IPv4 后端，并且周期重装跳转。** 转发规则放进 Docker 保留的 IPv4 `DOCKER-USER`。本机入站用自己的 `MACLAW-INPUT`，从 `INPUT` 跳进来。不另起一套 nft 规则去和 Docker 的 IPv4 链错开。Docker 重载通常不清 `DOCKER-USER` 里面的规则，但它不拥有 `MACLAW-INPUT`。`iptables-restore`、ufw、重启机器都会拆掉 `INPUT` 上的跳转；18.04 这一代 dockerd 重启时也曾重建 filter 表，而 desktopd 进程还在。20 秒对账按校验和重装这些链和跳转，没变不打日志。只在进程启动时写一次是不够的。
10. **公网转发保留，私网和管理口丢掉。用户态发夹不走 `FORWARD`。** 不在代理开着时 `DROP` 全部 `FORWARD`。`DOCKER-USER` 丢掉的是：两座桥之间、到 `169.254.0.0/16`（与 `isBlockedPublicIP` 一样盖住整个链路本地，包括 `169.254.169.254` 和腾讯云元数据用的 `169.254.0.23`）、到其余私网和 CGNAT 的新连接。发布端口的 DNAT 通常是 `! -i <bridge>`，同桥容器发出的包不会被这条 DNAT 改写。缺省的 userland proxy 在 `INPUT` 里 `accept`，再从宿主机拨进目标容器；第二条腿是本机发出的，`MACLAW-ISOLATION` 看不见。所以发夹只靠 `MACLAW-INPUT` 加上回环发布。本桥网关的代理端口是 `INPUT` 上的例外，不是 `FORWARD` 的例外。只简化成 `DOCKER-USER` 会把发夹留开。
11. **第 1 段不 chown。第 3 段是一次 dockerd 维护窗口，不是按账号翻转守护进程开关。** `userns-remap` 是整个 dockerd 的一个映射用户（常见是 `/etc/subuid` 里的 `dockremap`），不是每个 MaClaw 账号一段。容器里的 uid 0 都变成同一个宿主机 uid（常见从 100000 起）。打开这个开关会作用于下一次启动的、没有 `--userns=host` 的每一个容器。redroid 必须先用带 `--userns=host` 的 argv 重建（`/data` 保留），再重启 dockerd。同一个账号的桌面和 workspace 必须同进同出，因为它们挂同一批八块卷；这句话不是「未迁移的账号也禁止 `--userns=host`」。还没迁的账号要么在同一窗口迁完，要么显式 `--userns=host` 直到轮到它们。chown 用宿主机命名空间（或 `--userns=host`）的 `cp`/`chown`，公式是 `host_uid = file_uid + subuid_base`，对卷上每一个 uid 都加，包括 apt 建出来的系统用户，不能 `chown -R <base>` 把所有文件收成一个 uid，也不能在已经 remap 的容器里再加一次。逃出之后不再是宿主机 root；若它还能打开 `/var/lib/docker/volumes`，同一个映射 uid 仍然读得到所有按这个基址改过属主的卷。第 3 段不把账号在磁盘上彼此隔开。
12. **第 4 段以前，redroid 逃逸等于宿主机 root。** 网络策略只在逃出之前成立。降权前提是宿主机内核 ≥ 5.4（18.04 HWE 即可），用 binderfs 和具体设备节点替换 `--privileged` 和整份 `/dev`。这份设备清单现在还不存在：binderfs、ashmem、`androidboot.redroid_gpu_mode=guest` 实际打开的 GPU 节点，以及 `RedroidVirtualCameraPath`（`/dev/video100`）若它是宿主机节点。PR 7 先阻塞，另写设计再改 argv。低于 5.4 继续 `--privileged`，不半降权。
13. **进程数 4096，只给 Linux。** 一个账号里有多块 bot 屏幕，Chromium 进程数会上去。今天的 `docker run` 没有 `--pids-limit`（等于守护进程的缺省，通常是不限制）。1024 对多屏偏紧。redroid 不加，避免在还没看过真实 `maclaw-gui` 能力之前顺手收紧 privileged 容器。
14. **开关缺省关闭。** `DESKTOPD_USER_ISOLATION=on` 才建桥、写规则、换监听、改容器 argv。未设置或其它值不改今天的 argv，不重建已经只在默认桥上的容器，不因为 workspace 没有 `maclaw.desktop-proxy` 而 `rm`，也不调用 `lockBridgeVethSource`。唯一的例外是回退：开关关掉且容器仍只挂在 `maclaw-desktops` 上时，重建原因只有「不在默认桥」，不得同时是 `not on maclaw-desktops`。生产在第 1 段的 sweep 合并之前不要打开。

## Proposed Design

### 总图

```mermaid
flowchart TB
  subgraph host [宿主机]
    API["desktopd :18081 带令牌"]
    AUTH["带密钥的转发代理 :18082"]
    FP["一个 ForwardProxy<br/>两监听，一张模式表"]
    IN["MACLAW-INPUT"]
    DU["DOCKER-USER"]
  end

  subgraph brL [br-maclaw / maclaw-desktops<br/>icc=false ipv6=false]
    D1["maclaw-desktop 账号 A<br/>cap-drop NET_RAW<br/>pids 4096<br/>veth 只锁 IPv4 源"]
    W1["maclaw-work 账号 A"]
    D2["maclaw-desktop 账号 B"]
  end

  subgraph brR [br-redroid / maclaw-redroid<br/>icc=false ipv6=false]
    R1["maclaw-redroid bot A1<br/>privileged"]
    R2["maclaw-redroid bot B1<br/>宿主机 veth：isolated<br/>learning off，静态 FDB<br/>源地址 / ARP 锁"]
  end

  NONE["卷复制容器<br/>network none"]

  D1 -->|"只允许网关:代理端口"| FP
  W1 --> FP
  R1 -->|"本桥网关，adb 写入"| FP
  D1 -.->|"FORWARD 丢掉"| D2
  D1 -.->|"FORWARD 丢掉"| R1
  R1 -.->|"端口锁丢掉伪造源"| R2
  D1 -.->|"INPUT 丢掉"| API
  D1 -.->|"FORWARD 丢掉 169.254.0.0/16"| META["元数据"]
  FP -->|"公网：代理或 DIRECT"| NET["公网"]
  D1 -->|"apt DIRECT / 代理未起时的兜底"| NET
  R1 -->|"不读 http_proxy 的应用"| NET
  NONE --- host
```

### 第 1 段：两座桥

#### 网络对象

隔离打开时，desktopd 在接受 API 之前确保这两座网络存在。已存在则核对选项，选项漂移就拒绝打开隔离并保持旧容器不动（不要删掉一座还有容器的网络来「修正」）。

```text
docker network create
  --driver bridge
  --ipv6=false
  -o com.docker.network.bridge.enable_icc=false
  -o com.docker.network.bridge.enable_ip_masquerade=true
  -o com.docker.network.bridge.name=br-maclaw
  maclaw-desktops
```

`br-redroid` / `maclaw-redroid` 同一组选项。不写死子网。默认桥通常已经占了 `172.17.0.0/16`，下一座空闲池可能是 `172.18` 或别的；网关以 `docker network inspect` 的 `IPAM.Config.Gateway` 为准。日志打出名字、网关、子网。

另外在宿主机上，按「宿主机防火墙」那一节的顺序：

- 加载 `br_netfilter`，把 `net.bridge.bridge-nf-call-ip6tables` 写成 1。写失败则退出。没有这一步，桥上的 ethertype `0x86DD` 根本不进 ip6tables。
- ip6tables 的 `FORWARD` 第一条必须跳进 `DOCKER-USER`。Docker 因为 `--ipv6=false` 常常没建这条链，也没这条跳转；没有就由 desktopd 建。全丢规则放在从这里跳进去的 `MACLAW-ISOLATION6`，不放在一条没人跳的链里。
- `sysctl net.ipv6.conf.br-maclaw.disable_ipv6=1` 和 `br-redroid` 的同一项。这只关掉桥接口自己的 IPv6，不阻止二层转发。容器 sysctl 同样只是纵深：privileged 能改回去。

`enable_ip_masquerade=true` 必须留着。apt 的 `DIRECT` 例外和 Android 里不读 `http_proxy` 的连接都靠这座桥做源地址转换出去。

#### 容器参数

Linux 桌面（`runContainer`）和 workspace（`ensureWorkspaceLocked`）在开关打开时追加：

```text
--network maclaw-desktops
--cap-drop NET_RAW
--pids-limit 4096
--sysctl net.ipv6.conf.all.disable_ipv6=1
--sysctl net.ipv6.conf.default.disable_ipv6=1
```

代理环境仍由 `s.desktopProxy()` 填。开关为 `on` 时，返回值的主机换成 `br-maclaw` 的网关，端口不变；标签仍是已有的 `maclaw.desktop-proxy`（`desktopProxyLabel`）。workspace 今天不写这个标签。只有开关为 `on` 时才写，并且只有那时空标签才算代理不符。开关不是 `on` 时不写，没有这个标签也不构成重建。不要给 workspace 加 `maclaw.tenant`，否则 `reaper.go` 会把它当成桌面，去 `exec desktop_supervisor.py idle`。

workspace 继续不发布端口，继续 `--restart no`。桌面继续 `--restart unless-stopped`。两者都不加 `no-new-privileges`，都不加 `NET_ADMIN` / `SYS_ADMIN` 的 drop（那些能力本来就不在默认集里）。

redroid 不在 `RedroidRunArgs` 的位置参数上加一档，避免改现有调用和「argv 里必须出现这些子串」的测试。在 `RedroidResolved` 上加字段，零值保持今天的 argv：

```go
// Network 为空时不传 --network，容器留在 Docker 默认桥上。
// 隔离打开时传入 maclaw-redroid，同时加上 IPv6 sysctl。
// 不在这里 --cap-drop，也不加 --pids-limit：--privileged 会使 cap-drop 无效。
Network string
// UsernsHost 只在第 3 段置位，用来传 --userns=host。
UsernsHost bool
```

`runRedroid` 在开关打开时填 `Network: "maclaw-redroid"`。第 3 段之前 `UsernsHost` 保持 false。

没有 `NET_RAW` 的 Linux 容器改不了 `disable_ipv6`（那要 `NET_ADMIN`）。redroid 改得了。redroid 的 IPv6 边界是「帧真的进了 ip6tables」之后的全丢规则，不是这条 sysctl，也不是「ip6tables 二进制和 IPv4 同一族」。sysctl 仍然要加，让守规矩的栈不要先发出 IPv6。只有开关为 `on` 时，`runContainer` 和 workspace 创建返回前才调用下面的 IPv4 源地址锁；锁失败时画面可以起来，但 pending 不清，见搬迁。开关不是 `on` 时不调用 `lockBridgeVethSource`，也不装 `raw PREROUTING`。pending 和旧监听要到 PR 5 才存在，开关关闭的创建不得因为锁失败留下 pending。

#### 为什么重建条件必须看「恰好这一座网」

今天：

- `recreateReason`（`service.go`）看私有卷、包装包卷、shm、镜像、`maclaw.desktop-proxy`。不看网络。`createUnlocked` 和 `ensureUnlocked` 都走它。睡眠路径里 `ensureWithoutExclusiveGate` 在「正在跑且没有重建原因」时短路。
- `ensureWorkspaceLocked` 只在镜像标签或包装包卷不对时 `rm -f`。代理变了，停着的 workspace 被 `docker start` 起来，环境还是旧的。
- `redroidRecreateReason` 只看机型、镜像、adb 端口。注释写明代理变化不重建。

`inspect` 的格式要带上网络名列表（`NetworkSettings.Networks` 的键）。开关为 `on` 时，判定是「集合恰好等于 `{maclaw-desktops}`」，不是「包含 `maclaw-desktops`」。多出来的 `bridge` 就是旁路。

两条网络原因互斥。PR 3 写明，PR 5 的 sweep 和回退只选用其中当时生效的一条：

- 开关不是 `on`，并且容器不在 `maclaw-desktops` 上（还没开过，或已经回到默认桥）：`recreateReason` 和 `ensureWorkspaceLocked` 保持今天的检查。只挂 `bridge` 的桌面不产生网络原因，不重建。workspace 没有 `maclaw.desktop-proxy` 也不 `rm`，随后的 `docker start` 与今天相同。不调用 `lockBridgeVethSource`。若这时仍给出 `not on maclaw-desktops`，`runContainer` 又不传 `--network`，新容器回到默认桥，原因仍为真，`ensureWithoutExclusiveGate` 也不再短路，会一直拆。
- 开关为 `on`：原因是网络集合不是恰好 `{maclaw-desktops}`，或代理标签不等于 `desktopProxy()`（`br-maclaw` 的网关）。空的 workspace 标签就是这个不符，新容器写入该标签。`ensureWorkspaceLocked` 在 `docker start` 之前做这次判断。创建返回前调用 `lockBridgeVethSource`。锁失败时画面可以起来，名字留在 pending（记账随 PR 5），ensure 仍可返回。
- 开关在回退之后关掉：唯一新增的原因是「仍在 `maclaw-desktops` 上」（不在默认桥）。不得同时给出 `not on maclaw-desktops`。已经只在默认桥上的不重建。没有代理标签、也不在 `maclaw-desktops` 上的 workspace 不 `rm`。这条用于正在跑的 sweep，以及下次合法唤醒 / `ensureWorkspaceLocked`，仍不对停着的容器 `docker start`。回退创建不调用 `lockBridgeVethSource`。

桌面在开关为 `on` 时的原因用现有日志句式（`recreating %s (%s); private volumes are kept`）：

- `not on maclaw-desktops`
- 已有的 `desktop proxy changed from ... to ...`（网关替换会自然触发）

回退、开关关掉、集合恰好只有 `maclaw-desktops` 时，原因字符串是「不在默认桥」。测试不得同时看到 `not on maclaw-desktops`。

workspace 在开关为 `on` 时同样两条。它今天没有代理标签。第一次打开隔离之后，停着的 workspace 会在下次 `ensureWorkspaceLocked` 里因为标签为空而重建，判定在 `docker start` 之前。这只在开关为 `on` 时期望发生。开关不是 `on` 时，空标签不构成重建。sweep 不把停着的 workspace 拉起来。登录在卷上，不在容器可写层里。正在跑的桌面 sweep 必须走 `createUnlocked` 的整段，不能只做 flush、stop、`rm`、`runContainer`。`service.go` 里的顺序是：inspect、`recreateReason`、`requireWakeToStart`、`installImage`（拆之前）、打日志、`flushBrowser`、`stopContainer`、`keepUserLayer`（`docker commit` 成 `maclaw-desktop-user-<key>:state`，在 `rm` 之前）、需要时 `migrateLiveFiles`、`docker rm -f`、`runContainer`。可写层里还没进八块卷的包装包和 supervisor 状态靠这次 commit。`requireWakeToStart` 这一步对「已经在跑」的 sweep 用 Key Decision 7 的 `sweepRunningRecreate` 跳过同一次调用里的 `create-recreate` 和 `create-run`；停着的桌面不进入这条路径。workspace 的 `rm -f` 不 commit，它用桌面的镜像 id，没有这个洞。`ensureWithoutExclusiveGate`（`sleep.go`）在「正在跑且 `recreateReason` 为空」时短路。开关不是 `on` 且容器只在 `bridge` 上时，网络原因保持为空，这条短路仍在。只有开关为 `on` 的「不是恰好 `{maclaw-desktops}`」，或开关关掉后的「仍在 `maclaw-desktops`」，才会让下次合法唤醒重建。手写的 `docker start` 仍能绕过它，所以不要另加一条不看 `recreateReason` 的 start。

三支测试钉住互斥（`migration_test.go` / `workspace_test.go`，归 PR 3，PR 5 引用同一条）：开关关闭且网络只有 `bridge`，网络原因为空，不 `rm` workspace；开关打开且集合是其它任何值，原因是 `not on maclaw-desktops`；开关关闭且网络只有 `maclaw-desktops`，原因是离开该桥，并且不同时是 `not on maclaw-desktops`。

redroid 不把这些写成 `redroidRecreateReason`。见下面的搬迁。

`docker run --network none` 的卷复制不改（`computer_ops.go`）。

#### 代理：一个进程，两个监听

`ForwardProxy` 今天只有一个 `listener` 字段，`Start` 用一个 `http.Server.Serve`（`forwardproxy.go`）。测试拨 `p.listener.Addr()`。改成一个对象上的切片，不要同时又做两个 `ForwardProxy`：

```go
// Addrs 非空时听其中每一个；否则听 Addr，保持今天的单监听。
// 匿名桌面代理在隔离打开时传入两座桥的网关:端口，搬迁没完成时再加旧网关。
Addrs []string

// listeners 取代单个 listener。每个地址一个 Serve 协程，共用同一个 *http.Server。
// Shutdown / Close 只调一次，停掉这些 Serve。测试改为按下标取 Addr，不再用 p.listener.Addr()。
listeners []net.Listener
```

`ProxyModeStore.attach` 已经能挂上多个 `*ForwardProxy`，`Set` 会在每一个上关隧道。两个对象只要共享 `Modes` 和 `Upstreams`，模式选择不会裂开。选一个对象是为了少改（一份 `tunnel` 映射、一次 `Stop`），不是因为两套对象会把上游或模式拆开。带密钥的 `:18082` 代理不变，仍然是另一个 `ForwardProxy`，它不挂这张模式表。

一个必须听的地址 `Listen` 失败，就关掉已经打开的，返回错误。`DESKTOPD_DESKTOP_PROXY_URL` 没设置时今天就不听匿名端口，隔离打开后也一样，不把「没配置」当成 `Fatalf`。URL 已设置而旧网关或任一新网关绑不上，才退出（见「失败时的姿态」）。

`DesktopProxyBind` 继续验证操作者写的 URL：scheme `http`、显式端口，`ip.IsPrivate()`（RFC1918，外加 IPv6 ULA），拒绝主机名、回环、公网、缺端口。它并不要求 IPv4。隔离打开时这个函数的返回值不再当作绑定地址，也不要把「接受 ULA」抄进网关校验。新的纯函数：

```go
// IsolationProxyURL 保留 raw 的 scheme 和端口，把主机换成 gateway。
// raw 仍然必须先通过 DesktopProxyBind。
// gateway 必须 To4() 非 nil 且 IsPrivate()，拒绝 0.0.0.0 和 IPv6。
func IsolationProxyURL(raw, gateway string) (string, error)
```

`Service` 上保留两个有效 URL，而不是让 `desktopProxy()` 继续返回一个值：

- `desktopProxy()`：Linux 桌面和 workspace 的环境与标签。开关关掉时等于今天。打开时等于 `IsolationProxyURL(配置, br-maclaw 网关)`。
- `redroidProxyURL()`：只给 `redroidProxyHostPort` / `applyRedroidProxy`。打开时主机是 `br-redroid` 的网关。

面板里的 `Egress.DesktopProxyURL` 仍是操作者配置的那一条（含端口，主机可以还是 `172.17.0.1`）。替换发生在注入容器之前。`desktopProxy()` 优先读面板（`EgressSource.Get`），监听却只在进程启动时从环境变量绑一次。隔离把主机换成网关、端口留着配置值，所以面板若在开关打开后改了端口，重建出来的容器会指向一个没人听的端口。开关为 on 时，拒绝这次面板改端口；或者先把两座网关（旧监听若还在，连它一起）重绑到新端口，再允许重建。不要只改注入进容器的 URL。

启动日志写明：配置 URL、Linux 监听、redroid 监听、旧网关是仍在听还是这一轮已经关掉。不要把上游代理的密钥打进这行。

`DesktopContainerIPs` 增加第三前缀 `maclaw-redroid-`。`ownerDesktopContainer` 对这个前缀：读该容器的 `maclaw.tenant` 和 `maclaw.user`，用已有的 `SplitDesktopUser` 取出主人，再 `containerName(tenant, owner)`。这样手机和主人的 workspace 一样，模式记在 `maclaw-desktop-<ownerkey>` 下。`modeForIP` 的「未知 IP → 缺省模式，绝不套用别人的模式」不动。`Set` 已经会按这张表关掉对应隧道；redroid 的地址一旦进表，主人切换模式时手机会一起断开重拨。

对账周期仍是 `proxyModeRefreshGap`（5s）加上强制刷新。网络搬迁改了 IP 之后，下一次未知源或一次强制 `refresh` 会跟上。sweep 在搬完一个容器后强制刷新一次。

#### 搬迁

新建参数不够。已经在跑的容器不会因为进程重启就离开默认桥。`unless-stopped` 的桌面和 redroid 会在 dockerd 起来时回到它们创建时所在的网络。workspace 是 `--restart no`，下次 `ensureWorkspaceLocked` 才出现。

开关打开时的 sweep 串行。宿主是 4 vCPU / 7.6 GiB 这一档，不能并行冷启动多台 Chromium。串行是因为机器小，不是因为所有容器共用一把锁。锁按键分开：

- 桌面和它的 workspace：`withUserContext(tenant, owner)`。键是 `tenantID + "\x00" + userID`（`service.go` 的 `userGate`）。workspace 在这把锁里面再进已有的 `workspaceGates`，和 bash 同一条路径。调用方本来就被要求先持有用户锁。
- 每一台 redroid：`withUserContext(tenant, BotDesktopUser(owner, botID))`。`BotDesktopUser` 是 `owner + "::desk::" + bot`（`corelib/desktop/botdesktop.go` 的 `BotUserSep`）。`openRedroidSession` 拿的就是这把，不是主人那把。不要把 redroid 锁嵌进主人锁，也不要反序再嵌，免得和以后的调用者 ABBA。

这样 `openRedroidUnlocked` 不能在 sweep 正在 `network disconnect` 时另起一只 `docker run` 回到默认桥。精确的网络集合仍然是成功条件，但没有这把锁它不和创建者串行。第二次 sweep 拿同样的锁。开关为 `on` 时，桌面和 workspace 的网络已经恰好是 `{maclaw-desktops}`、并且代理标签等于 `desktopProxy()` 的，跳过。开关关掉时，已经只在默认桥上的同样跳过，不因为「不在 `maclaw-desktops`」再拆。redroid 已经在 `maclaw-redroid` 上不是跳过理由：发布的 adb 映射陈旧仍要 `docker restart` 再锁，四条或 `redroidProxyURL()` 没写上仍要再走开机等待、短探测和写代理。20 秒循环只补被 dockerd 换掉的 veth，不 restart，也不写代理。

下面这套是每一次开关为 on 的进程启动，包括「上一轮已经搬完」之后的重启。开关不是 on 时不跑「不是恰好 `{maclaw-desktops}`」这一套；开关关掉后的回退只使用「仍在 `maclaw-desktops`」这一条，见回退。不另存「搬迁已完成」文件。pending 是本进程的容器名集合。启动时清空再数，不读上次留在内存里的零。后来的唤醒做完一只，就从集合里拿掉。手机按本步第 4 条的四条和 `redroidProxyURL()`，不能只凭锁和代理。

1. URL 已设置时，先听两个新网关，再听旧网关。此时不要关旧的。URL 未设置则一个匿名端口都不绑，见失败姿态。
2. 只对 `State.Running` 的 `maclaw-desktop-*`：若网络不是恰好 `{maclaw-desktops}` 或代理标签不是新 URL，调用 `sweepRecreateRunningDesktop`。它确认正在跑，设上 `sweepRunningRecreate`，再走 `createUnlocked` 整段（含 `installImage` 和 `keepUserLayer`，并按 Key Decision 7 跳过同一次调用里的两次 `requireWakeToStart`）。新容器只有一座网。创建返回前做 `br-maclaw` 的 IPv4 源地址锁。锁不上：容器可以留下（画面已经起来），名字留在 pending，20 秒对账再试。不要把它算成已经锁好。停着的桌面不调用 `createUnlocked`，不进 pending，不 `docker start`。下次带 `bot-desktop` 或 `human-wake` 的 `ensureUnlocked` 看到开关为 on 的 `recreateReason`（不是恰好 `{maclaw-desktops}`，或代理标签不等于 `desktopProxy()`）再重建。开关不是 on 时，只挂默认桥的这一条为空。历史上发布在 `0.0.0.0` 的停着的桌面也等到那一次；正在跑的这一次重建收成回环。
3. 只对正在跑的 `maclaw-work-*` 做同样的重建，判定本来就该放在 `docker start` 之前。workspace 不 commit 可写层，也不走 `requireWakeToStart`。源地址锁失败把这只正在跑的 workspace 留在 pending，不挡住这次 ensure 的返回。停着的 workspace 不 `rm`、不 `docker run`。开关仍为 on 时，下次 `ensureWorkspaceLocked` 在 `docker start` 之前因网络或空的代理标签重建，免得把旧环境拉起来。开关不是 on 时，空标签不 `rm`。
4. 对每个 `maclaw-redroid-*`：不 `rm`。持 `BotDesktopUser` 那把锁。`docker network connect maclaw-redroid <name>`，再 `docker network disconnect bridge <name>`。顺序不能反：先拆掉旧桥会让容器在空窗里没有地址。停着的手机到此为止。它没有 adbd，不得调用 adb，也不得 `docker restart`。`docker port` 打印保存的映射不算映射陈旧。disconnect 失败只打日志；它还没在跑，不进 pending。容器已经在跑之后，sweep 里的正在跑的手机，和 `openRedroidUnlocked` 的 `docker start` 分支、已经在跑的分支，走同一段，不再各写一套。打开可以先 `docker start`（已有的 `requireWakeToStart`）；sweep 不把停着的手机开机。今天这个函数在两支之后都会调用未拆开的 `connectRedroidADB`（`redroid.go` 约 281–329 行）：它在 `RedroidFirstBootWait` 内等到 `boot_completed`，并在返回前用 `desktopProxy()` 调用 `applyRedroidProxy`。开关打开后不调用这个未拆开的函数。顺序只有这一条：若还没有 `maclaw-redroid`，先 `network connect`，再拆掉其它每一座网，不得先拆掉唯一的 `bridge`。然后 `lockRedroidVeth`，集合事先已经恰好也要锁。锁失败，或集合不是恰好 `{maclaw-redroid}`，就返回，不做后面的 adb，不写代理，名字留在 pending。正在跑且发布的 adb 映射陈旧（常见是 disconnect 之后 docker-proxy 还指着旧地址）时，`docker restart` 这一只，卷和 `/data` 不动，然后再次 `lockRedroidVeth`，在任何 adb 之前。停着的手机不得因为 `docker port` 仍打印保存的映射就重启。然后才跑拆出来的开机等待，上限 `RedroidFirstBootWait`。这次等待之前的 10 秒探测不得中止打开，也不得中止正在跑的手机的这一段：刚 `docker start` 的 adbd 还没起来，短探测失败是预期，要等开机。等待结束之后才评四条。第三条是 `RedroidADBConnectArgs`，用和 `refreshRedroidProxiesOnce` 同一档的短超时（10 秒），看 `redroidConnectOK`。它不是开机等待本身，也不是「调用过 `connectRedroidADB`」。四条是：网络集合恰好 `{maclaw-redroid}`；`docker port` 仍能看到 adb；这次短 connect 成功；容器默认路由经过 `br-redroid` 的网关。四条都成立才 `applyRedroidProxy`（`redroidProxyURL()`）。任一失败就返回，不写 Android 的代理，名字留在 pending，也不要起一个「政策已经装上」的计时器。只有四条成立并且这次写入用的是 `redroidProxyURL()`，才从 pending 拿掉。只锁上再写上代理不能拿掉。双宿主（`bridge` 的 veth 还在）即使锁了 `br-redroid` 并写了代理，也留在 pending，旧监听不因此关掉。已经在 `maclaw-redroid` 上的正在跑的手机，第二次 sweep 不因此跳过：映射陈旧仍要 restart 再锁，四条或代理没写上仍要再等开机、再评短探测、再写代理。
5. sweep 这一遍结束时看 pending 集合。空则关掉旧网关上的匿名监听，非空则留着。之后每次集合变化都按这一条再判断：后来的唤醒把最后一只做完，同一进程里关掉旧监听；集合又变成非空，就把旧监听绑回来。判断只看这个集合，不另存标记。稳态是集合为空之后只剩两个新监听。重启时若正在跑的容器都已经在新桥上并且锁和代理都写上了，旧监听会先绑上再关掉。集合非空就留着旧监听，避免还在默认桥上的 `HTTP_PROXY` 指到一个空地址（apt 的 `DIRECT` 和 Android 不走代理的连接这时仍然通，看起来会像「只有代理坏了」）。全是停着的容器时集合为空，旧监听关掉。
6. 卷复制容器不在此列。

只 connect 不 disconnect 是必须检测的失败，不是成功。桌面和 workspace 用重建而不是 connect，是因为环境变量和 `--cap-drop` 改不了正在跑的容器。redroid 的代理不在环境里。正在跑的手机走上面那一段，包括拆开之后的开机等待；不调用仍会在返回前写代理的 `connectRedroidADB`。停着的手机只改网络成员，不 `docker start`，也不因为 `docker port` 仍打印映射而 `docker restart`。映射陈旧只在容器正在跑时才 `docker restart`，不用 `rm`。

正在跑的桌面重建会断一次画面。登录卷还在。`PublishBind` 若是回环，这次重建把正在跑、历史上发布在 `0.0.0.0` 的旧容器收成回环（字段注释说这种旧容器要等别的重建才会换）。

停着的桌面没有 veth，不构成互拨，也不进 pending。开关为 on 时，下次唤醒走 `ensureUnlocked`：`recreateReason` 非空（不是恰好 `{maclaw-desktops}`，或代理标签不符）时先 `requireWakeToStart`（这次 spec 上有 `bot-desktop` 或 `human-wake`），再 `createUnlocked`，不会对旧容器 `docker start`。开关不是 on 且只挂默认桥时，不因网络原因走进这条重建。做完之后若网络和源地址锁都好，从 pending 集合里拿掉这个名字（它本来也不在里面，拿掉是空操作）。锁失败则把这个已经在跑的名字放进集合。不要另写一条绕过 `recreateReason` 的 start。停着的容器留给下次合法唤醒，不是把替代 C 当成正在跑的容器的唯一路径。

#### 宿主机防火墙

先探测 IPv4 后端。对机器上实际存在的 `iptables`、`iptables-nft`、`iptables-legacy` 执行 `-S DOCKER-USER`。选中能看见这条链的那个。两个都看不见，或者两个看见的内容不一致：拒绝打开隔离。不要在 Docker 没用的后端里写一套看起来存在、实际不生效的规则。这只选定 IPv4 的 filter 和 raw。不要据此宣布「ip6tables 用同一族，所以包会走到」。同一套二进制不是同一条包路径。

IPv6 单独做，写失败或建不成就退出，不要降级成只靠容器 sysctl：

1. `br_netfilter` 必须已加载。没有则加载，失败则退出。
2. `net.bridge.bridge-nf-call-ip6tables=1`。写失败则退出。桥在二层转发 ethertype `0x86DD`，只有这个 sysctl 打开时帧才进 ip6tables。
3. 用与 IPv4 选定后端同一代的 ip6tables 二进制（legacy 对 legacy，nft 对 nft），但是要亲眼看到链：`FORWARD` 的第一条是跳进 `DOCKER-USER`。`--ipv6=false` 经常既没有这条链也没有这条跳转，`ip6tables -S DOCKER-USER` 是错误而不是空链。没有就建。建不成则退出。
4. 在这条 `DOCKER-USER` 的最前面跳进 `MACLAW-ISOLATION6`。该链：从 `brL` 或 `brR` 进来的 IPv6 全部 `DROP`，其余 `RETURN`。不给公网 IPv6 开洞。

转发放在 IPv4 `DOCKER-USER` 里跳进 `MACLAW-ISOLATION`，本机入站在 `INPUT` 的最前面跳进 `MACLAW-INPUT`。Docker 重载通常不清 `DOCKER-USER` 里面的规则，但它不拥有 `MACLAW-INPUT`。`iptables-restore`、ufw reload、重启机器，以及 18.04 这一代 dockerd 重启，都可以在 desktopd 还活着时拆掉 `INPUT` 上的跳转、换掉 veth。所以除了每次进程启动重写，还要有 20 秒对账：对 `MACLAW-INPUT`、`MACLAW-ISOLATION`、`MACLAW-ISOLATION6`、IPv4/IPv6 的 `INPUT` 与 `DOCKER-USER` 跳转、`raw PREROUTING` 跳转、以及每条 veth 的源地址和 ARP 规则做校验和。变了就重装，并打一行日志。没变不打。只在进程启动时写一次不够。

用户态 docker-proxy 的发夹不走 `MACLAW-ISOLATION`。发布端口的 DNAT 通常是 `! -i <bridge>`，同桥容器发出的包不会被这条 DNAT 改写。缺省开着的 userland proxy 在 `INPUT` 里 accept，再从宿主机拨进目标容器；第二条腿是本机发出的。发夹只靠 `MACLAW-INPUT`，再加上发布绑回环。私网 `FORWARD` 丢弃看不见这条路。不要把规则简化成只写 `DOCKER-USER`。

下面用 `brL` / `brR` 表示两座桥，`gwL` / `gwR` 表示网关，`port` 表示代理端口。`ESTABLISHED,RELATED` 放在丢弃之前。

`MACLAW-INPUT`（只处理从这两座桥和 `docker0` 进来的包，其它 `RETURN`）：

1. 从 `brL` 或 `brR` 进来、状态 `ESTABLISHED,RELATED`：`RETURN`。
2. 从 `brL` 进来、目标 `gwL`、TCP `port`：`RETURN`。`brR` 对 `gwR` 同样。
3. 从 `brL` 或 `brR` 进来、目标是本机的其它新连接：`DROP`。这包含 desktopd `:18081`、带密钥代理 `:18082`、宿主机局域网地址、宿主机公网地址。
4. 从 `docker0` 进来、目标是 `gwL` 或 `gwR`：`DROP`。防止还没搬完的容器绕到新代理。不丢 `docker0` 到其它本机地址，这台机器上可能还有不属于 desktopd 的容器。
5. `RETURN`。

`MACLAW-ISOLATION`（从 `DOCKER-USER` 跳入，看的是 DNAT 之后的目标）：

1. `ESTABLISHED,RELATED`：`RETURN`。
2. 从 `brL` 到 `brR`，或从 `brR` 到 `brL`：`DROP`。
3. 从 `brL` 或 `brR` 进来、目标 `169.254.0.0/16`：`DROP`。同时盖住 `169.254.169.254` 和腾讯云元数据用的链路本地地址。
4. 从这两座桥进来、目标 `10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`100.64.0.0/10`：`DROP`。发给本桥网关的包是 `INPUT`，不会走到这里，所以代理端口不用在转发链上开洞。Docker 发布端口的 DNAT 发生在 `PREROUTING`，转到这里时目标已经是另一个容器的私网地址，会被这条丢掉。这是局域网发布地址的第二道，不是唯一一道。
5. 其余（公网）`RETURN`，后面仍由 Docker 自己的 `MASQUERADE` 出去。

`MACLAW-ISOLATION6` 只经过上面第 4 步那条跳转才算数。从 `brL` 或 `brR` 进来的 IPv6 全部 `DROP`，其余 `RETURN`。不给公网 IPv6 开洞。容器 sysctl 和桥设备 `disable_ipv6` 挡不住 privileged 把栈打开之后的二层转发。

代理没起来时不放宽私网和链路本地那几条。公网 `RETURN` 本来就在，直连兜底还在。管理口和元数据仍然丢。URL 未设置时，`MACLAW-INPUT` 不写代理端口的 `RETURN`，因为没有这个监听。

规则不写进 `iptables-persistent` 的另一份副本，避免两处漂移。进程是这些链的唯一作者。重启机器之后、desktopd 还没起来的那段时间，链是空的。`icc=false` 写在 Docker 网络对象里，dockerd 自己会恢复，所以这段时间里同桥互拨仍然是关的；宿主机管理口和元数据要等 desktopd 把 `MACLAW-INPUT` 装上。这是接受的窗口，见 Rollout。

#### redroid 端口锁

`icc=false` 和分桥挡的是正常转发。privileged 容器仍能在 `br-redroid` 上伪造另一台手机的源地址和 ARP。模式表只看来源 IP。Linux 地址今天已经在 `DesktopContainerIPs` 里，所以 `br-maclaw` 也不能只靠摘掉 `NET_RAW`。

`lockRedroidVeth(container)` 在 `runRedroid` 返回前调用。搬迁和已有容器的打开都不走 `runRedroid`。sweep 里正在跑的手机，和 `openRedroidUnlocked` 的两支，在容器已经在跑之后走搬迁第 4 步的同一段：缺 `maclaw-redroid` 就先 connect，再拆其它网；不论集合事先是否恰好都先锁。锁失败或集合不是恰好 `{maclaw-redroid}`，就返回，不做 adb，不写代理，名字留在 pending。正在跑且发布的 adb 映射陈旧时先 `docker restart`（卷和 `/data` 不动），再锁一次，然后才做任何 adb。停着的手机不因此重启。然后是拆出来的开机等待（上限 `RedroidFirstBootWait`）。`connectRedroidADB` 不再在这段等待结束时写代理。等待之前的 10 秒探测不得中止打开。等待结束之后才用 `RedroidADBConnectArgs`（10 秒、`redroidConnectOK`）评第三条；这条不是开机等待，也不是「调用过 helper」。`applyRedroidProxy` 只在四条之后，并且读 `redroidProxyURL()`。四条失败就不写，留在 pending。对不上唯一一个 master 为 `br-redroid` 的对端，就不算搬完，不要先把代理写进 Android，也不要另起一个「政策计时器」把它标成已经锁好。只锁上再写上代理，不能把名字拿出 pending。已经在目标网上不是跳过 restart 和这次写入的理由。20 秒循环只修补 dockerd 重建出来的 veth，不代替这次同步调用。循环和 `StartBootWatcher` 同一节拍（`main.go` 是 20s，第一轮在进入等待之前就跑），但是单独列 `name=^maclaw-redroid-` 或 `label=maclaw.desktop_kind=redroid`。不要塞进 `bootWatcher.once`：那个循环只列 `maclaw-desktop-`，然后 `exec desktop_supervisor.py boot`，对 redroid exec 会失败。停着的容器没有 veth，循环跳过它们，也不为了补锁去 `docker start`。

发现 veth 只走宿主机。用 `docker inspect` 的容器 pid 和 `maclaw-redroid` 的 `MacAddress` / `IPAddress`，再在宿主机 netns 里用 iflink 对上 master 为 `br-redroid` 的接口。不采用容器里打印的接口名。privileged 容器可以改名、可以多造网卡；对不上唯一一个 master 为 `br-redroid` 的对端时，记失败并保持 `isolation_pending` 风格的计数，不要猜一个 veth。

对那个宿主机接口：

```text
bridge link set dev <veth> isolated on learning off
bridge fdb replace <容器 MAC> dev <veth> master static
```

`isolated on` 使这个口只能和未隔离的口通信，手机口之间不转发。它不阻止对桥的宿主机口发 ARP 或伪造 IPv4，匿名代理就听在宿主机口上。`learning off` 停的是 FDB 学习，不是宿主机邻居缓存；之后必须有静态 FDB，否则宿主机发给容器的单播没有人收。

源地址锁写在桥的 prerouting，不写在 `FORWARD`：

- IPv4：同一 iptables 后端的 `raw PREROUTING`，`physdev` 匹配这个 veth，源地址不是 Docker 分给该容器的地址就 `DROP`。发给网关的包走这条，不走 `FORWARD`。
- ARP：`ebtables` 或 nft bridge prerouting（跟 IPv4 后端同一代：legacy 配 ebtables，nft 配 nft bridge）。该口上 ARP 的发送方 IP 和发送方 MAC 必须是 Docker 记录的那一对，否则丢。两个后端都不存在则拒绝打开隔离。Ubuntu 18.04 不一定装了 ebtables。`isolated on` 代替不了这条。

容器重建、dockerd 重启都会换 veth。20 秒对账把「接口、isolated、learning、FDB、源地址规则、ARP 规则」放进同一份校验和。没变不打日志。变了就补，并打一行：容器名、veth、IP、MAC，不打业务内容。

`br-maclaw` 的每个 veth 做同样的 IPv4 `raw PREROUTING` physdev 源地址锁，只允许 Docker 分给该口的地址。调用点只在开关为 `on` 时：`runContainer` 和 workspace 创建返回前，外加同一份 20 秒对账。开关不是 `on` 时不调用 `lockBridgeVethSource`。Linux 口不加 ARP 锁、不加 `isolated`、不加 `learning off`：`--cap-drop NET_RAW` 已经去掉 `AF_PACKET` / `SOCK_RAW`，改 MAC 还要默认集里没有的 `NET_ADMIN`。源地址锁补的是 `IP_FREEBIND`。这个套接字选项从 Linux 2.4 起就没有能力检查，4.15 上有。进程可以 `bind` 一个非本机 IPv4，发出源地址是同桥另一只容器的包。同子网的严格 `rp_filter` 不会丢掉它，回程接口就是进来的那块桥。Key Decision 5 里「来回在同一块网卡上」只说明代理回包不会被反向路径过滤丢掉，不是源地址 ACL。

匿名代理是 TCP，`modeForIP` 在 accept 之后才看源地址。没有 ARP 欺骗时，SYN-ACK 送到受害者的 MAC，受害者 RST，所以只靠 `NET_RAW` 多半挡得住「冒用别人的代理模式」。它挡不住单向伪造的数据报。不要把后一句写成已经被 `NET_RAW` 收住。Linux 地址本来就在模式表里，这条锁不是等 redroid 进表之后才有意义。锁失败时桌面可以已经起来，pending 留着，对账再试。

生产验收不能停在规则文本上。在记录中的 4.15 宿主上：redroid A 用 B 的 IP 和 MAC 去连代理，代理日志不得把这条连接记成 B。Linux 一侧用 `IP_FREEBIND` 把源地址写成同桥另一只容器的 IPv4，包要在 `raw PREROUTING` 被丢掉。

#### 包路径

```mermaid
sequenceDiagram
  participant A as 桌面 A br-maclaw
  participant FW as MACLAW-INPUT / DOCKER-USER
  participant P as ForwardProxy gwL:port
  participant B as 桌面 B
  participant M as 169.254.0.0/16

  A->>FW: TCP gwL:port
  FW->>P: INPUT 放行
  P->>P: 按源 IP 查主人的模式
  A->>FW: TCP 桌面 B 的桥地址:门禁
  FW-->>A: FORWARD 私网目标，丢
  A->>FW: TCP 169.254.0.23:80
  FW-->>A: FORWARD 链路本地，丢
  A->>FW: TCP 宿主机公网地址:18081
  FW-->>A: INPUT 非代理端口，丢
  Note over A,M: apt 对 deb.debian.org 或 mirrors.tencent.com 的 DIRECT，目标是公网，FORWARD RETURN，再 NAT
  Note over FW,P: 发夹是 INPUT 里的 docker-proxy，MACLAW-ISOLATION 看不见
```

#### 失败时的姿态

`DESKTOPD_USER_ISOLATION` 不是 `on`：一行都不改，包括代理绑定。

是 `on` 时按下表，不要把「URL 没设置」和「监听失败」合成一条 `Fatalf`。今天 `main.go` 对非法 URL 是 `log.Fatalf`，对监听失败只打日志并让桌面直连。隔离打开之后，直连加上默认桥会把操作者以为已经打开的隔离变成公网裸奔，所以表里的退出项是退出；URL 未设置是现成的支持模式，保持直连，但桥和防火墙仍然要装。

| 前提 | 姿态 |
|---|---|
| 桥不存在且建不出来，或已有桥的选项漂移 | `Fatalf`。不删还有容器的网络 |
| IPv4 后端看不见 `DOCKER-USER`，或两个后端内容不一致 | `Fatalf` |
| `br_netfilter` 加载失败，`bridge-nf-call-ip6tables` 写不成 1，或 ip6tables `FORWARD` → `DOCKER-USER` 建不出来 | `Fatalf` |
| ebtables 和 nft bridge 都没有 | `Fatalf` |
| 发布绑定不是 IPv4 回环 | `Fatalf` |
| 网关不是 `To4()` 且 `IsPrivate()` 的地址，或是 `0.0.0.0` | `Fatalf` |
| 规则或跳转安装失败，或两座桥的 `disable_ipv6` 写失败 | `Fatalf` |
| `DESKTOPD_DESKTOP_PROXY_URL` 已设置，但旧网关或任一新网关绑不上 | `Fatalf` |
| `DESKTOPD_DESKTOP_PROXY_URL` 未设置 | 不退出。建桥、装防火墙，不绑匿名端口，容器代理环境留空，`MACLAW-INPUT` 不写代理例外 |
| sweep 里一只正在跑的容器失败，或它的 veth 对不上 | 记日志，名字留在 pending，继续下一个。不 `Fatalf`。停着的桌面、workspace、redroid 不因此开机，也不进 pending |

sweep 结束以及之后每次集合变化，都按 pending 是否为空决定旧网关监听还在不在。进程不退出，否则一次坏容器会让所有桌面起不来。停着的容器被 `requireWakeToStart` 拒绝不是 sweep 的失败：sweep 根本不调用那条路径。计数在 `GET /v1/health` 的 `isolation` 对象里，也在 pending 不为零时的周期日志里。不要另做一套管理 API。

### 第 2 段：进程数

和要求第 1 段一起提交，不单独改行为。`--pids-limit 4096` 只出现在 Linux 桌面和 workspace 的 argv 里，且只在开关打开时。redroid 的 argv 不出现这个标志。

不在这一段扩大 cap-drop。真实的 `maclaw-gui` 容器上 `CapAdd` / `CapDrop` 还没有作为本设计的输入量过；默认集已经满足「没有 `NET_ADMIN` / `SYS_ADMIN`」这个前提。以后若要再摘，单独开设计，不要顺手加进第 1 段的重建。

4096 的理由：一个容器里是主人屏幕加多块 bot 屏幕，每块有 Chromium 和观看编码（`botshare.go` 的注释）。1024 偏紧。不限制则一个账号可以耗尽宿主机 pid。4096 对这台 4 vCPU 的机器是上限而不是目标占用。

### 第 3 段：用户命名空间

一次 dockerd 维护窗口，不是按账号翻转守护进程开关。第 1 段的代码路径里不调用 `chown`，也不打开 `userns-remap`。PR 6 在下面这套步骤能让操作者照着跑之前不要开始。

`userns-remap` 是整个 dockerd 的一个映射用户（`/etc/subuid` 里常见的 `dockremap`），不是每个 MaClaw 账号一段。容器里的 uid 0 都变成同一个宿主机 uid（常见从 100000 起）。窗口开始前要确认这一段覆盖容器 uid 0 到 65535。不要按账号去加映射，守护进程不会去查。打开这个开关会作用于下一次启动的、没有 `--userns=host` 的每一个容器。现有 redroid 的创建配置里没有 `--userns=host`；`RedroidResolved.UsernsHost` 只影响以后的 `docker run`。先重启 dockerd 的话，手机会以映射 uid 起来，privileged 设备坏掉，`/data` 看起来像属主错了。

窗口里的顺序：

1. 先给 redroid 的 argv 加上 `--userns=host`，就地重建每一台手机，保留 `/data`。这一步在重启 dockerd 之前做完。
2. 同一个账号的桌面和 workspace 必须同进同出，它们挂同一批八块卷。还没迁的账号要么在这一窗口里一起迁，要么显式 `--userns=host` 直到轮到它们。只给一个账号 chown、却让守护进程开关对所有人生效，会让还没迁的卷（宿主机 uid 0）在映射容器里变成 nobody；先 chown 再翻开关，则这个账号自己的未映射容器（uid 0）会对不上已经加成基址的文件。
3. 停掉要迁的桌面和 workspace。八块卷先整份复制。复制还在时可以整卷换回。chown 用宿主机命名空间，或 `docker run --userns=host` 的 `cp`/`chown`。公式是 `host_uid = file_uid + subuid_base`，对卷上每一个 uid 都加，包括 apt 建出来的系统用户。不能 `chown -R <base>` 把所有文件收成一个 uid。Chromium 以 root 跑（`--no-sandbox`），包装包卷上仍有别的 uid。
4. 不要用 `resetModeVolumes` 那条 `docker run --rm --network none` 来做这次 chown。它没有 userns 覆盖。remap 打开之后，容器里的 `chown 100000` 会被再加一次基址。在映射过的命名空间里复制，也会把错误的 id 留下来。
5. 不改 redroid 的 `/data`。它留在 host userns，属主仍是宿主机 uid。
6. 状态镜像 `maclaw-desktop-user-<key>:state` 是镜像不是卷。Docker 对镜像层按 userns 解释 uid。不要对镜像 `chown`。
7. 上面都做完再改 dockerd 配置并重启 dockerd。新用户没有旧卷，不用迁。
8. 保持默认 seccomp，不加 `no-new-privileges`。目标是容器里不能再 `unshare` 出用户命名空间。4.15 上这只 dockerd 的默认 profile 是否已经拒绝 `CLONE_NEWUSER`，本文没有复测。窗口开始时先测；若默认 profile 允许，加一份只多禁这条的 seccomp，仍然不要 `no-new-privileges`。

这一段之后，Linux 容器逃出到宿主机时不再是宿主机 root。那个 uid 是整台 dockerd 共用的。它若还能打开 `/var/lib/docker/volumes`，就读得到所有按同一基址改过属主的卷。第 3 段不把账号在磁盘上彼此隔开。redroid 仍是宿主机 root，直到第 4 段。4.15 上的用户命名空间本身有过漏洞，所以内核升级仍然要做。

### 第 4 段：redroid 降权

前提是宿主机内核到 5.4。在 4.15 上继续 `--privileged`，不要用残缺的设备节点假装已经降权。

目标仍然是去掉 `--privileged` 和整份 `/dev`。今天 `RedroidRunArgs` 是 `--privileged`，因为 binder/ashmem；`RedroidVirtualCameraPath` 是 `/dev/video100`；启动参数里有 `androidboot.redroid_gpu_mode=guest`。仓库里没有一份可以填进 argv 的设备清单。PR 7 标成阻塞：先另写设计，列出 binderfs、ashmem、guest 模式实际打开的 GPU 节点，以及 `/dev/video100` 若它是宿主机节点。没有这份清单就不要改 `RedroidRunArgs`。内核低于 5.4 必须保持今天的 `--privileged`，不允许半降权。

网络政策在降权之前只对「还在容器里」的手机有效。逃出之后它能改宿主机防火墙，第 1 段对它失效。这一段不在第 1 段的开关里实施。内核没到 5.4 时，降权函数拒绝执行。

### 做完第 1 段之后仍然成立的事

- 同一个人的 bot 仍共享浏览器登录和 `~/素材`。
- 共享内核上的漏洞，在第 3 段之前，Linux 容器逃出仍是宿主机 root。摘掉 `NET_RAW` 和 `icc=false` 不是用户命名空间。
- desktopd 的 API 令牌仍然管着全部账号。本方案不把令牌拆成按账号。
- 若有人在隔离关着时把 `DESKTOPD_PUBLISH_BIND` 设成局域网地址，那是现有契约。一旦打开隔离，进程会拒绝启动，而不是悄悄继续。
- 容器内门禁仍是 `0.0.0.0`。宿主机经 `127.0.0.1` 的发布端口打开 noVNC。

## API / Interface Changes

没有新的 Hub 或 GUI API。容器外的行为变化都在 desktopd 进程内。

### 环境

| 变量 | 变化 |
|---|---|
| `DESKTOPD_USER_ISOLATION` | 新。只有 `on` 启用第 1、2 段。缺省关闭。 |
| `DESKTOPD_DESKTOP_PROXY_URL` | 语义不变：仍须通过 `DesktopProxyBind`。开关打开时，它的主机不再是监听地址，只提供 scheme 和端口。 |
| `DESKTOPD_PUBLISH_BIND` | 开关关闭时契约不变。开关打开时，值必须是 IPv4 回环，否则进程退出。 |
| `DESKTOPD_PROXY` / `DESKTOPD_PROXY_ADDR` | 带密钥的那只代理不变。 |

### Go

```go
// desktopd/isolation.go（新）
func IsolationEnabled(raw string) bool
func IsolationProxyURL(configured, gateway string) (string, error)

// 渲染规则，测试只比较 argv，不在开发机上执行 iptables。
// 文本比对不能单独作为打开开关的依据，见验收里的 fe80、发夹和源地址伪造。
func IsolationFilterRules(brLinux, brRedroid, gwLinux, gwRedroid, port string) [][]string
func IsolationInputRules(...) [][]string
func IsolationIP6DropRules(brLinux, brRedroid string) [][]string

// 同步装上。对不上唯一 veth 就返回错误，调用方留 pending。
func lockRedroidVeth(container string) error
func lockBridgeVethSource(bridge, container string) error

// desktopd/forwardproxy.go
// ProxyConfig.Addrs：非空则多监听。Addr 仍是单监听的旧字段。
// listeners []net.Listener 取代单个 listener。不新增第二个匿名 ForwardProxy。

// desktopd/service.go
func (s *Service) desktopProxy() string      // Linux，可能已换网关
func (s *Service) redroidProxyURL() string   // redroid 网关；关着时等于 desktopProxy()
// applyRedroidProxy 只读 redroidProxyURL()，不再读 desktopProxy()。
// connectRedroidADB 拆开：开机等待不再调用 applyRedroidProxy。
// 搬迁和打开在四条之后才写。refreshRedroidProxiesOnce 仍直接调用它。

// Spec.sweepRunningRecreate 未导出，无 json 标签。
// 仅 sweepRecreateRunningDesktop 在确认 State.Running 之后设置。
// createUnlocked 用 spec.sweepRunningRecreate && current.Running
// 跳过同一次调用的 create-recreate 与 create-run。
// create-start 不读它。HTTP 的 WakeReason 仍然只有 bot-desktop 和 human-wake。

// corelib/desktop/redroid.go
type RedroidResolved struct {
    // 既有字段不动
    Network    string // 空 = 不传 --network
    UsernsHost bool   // 第 3 段才用
}
```

`recreateReason` 的两条网络原因互斥，由开关决定，不改变它对其它字段的顺序：卷、shm、镜像先于代理，网络放在代理旁边。开关不是 `on`：不增加 `not on maclaw-desktops`；只挂 `bridge` 时网络原因为空，没有 `maclaw.desktop-proxy` 的 workspace 不 `rm`。开关为 `on`：集合不是恰好 `{maclaw-desktops}` 时原因字符串是 `not on maclaw-desktops`；代理标签不等于 `desktopProxy()`（`br-maclaw` 网关）时用已有的代理变化句。开关关掉且集合恰好只有 `maclaw-desktops`：只给出「不在默认桥」，不得同时给出 `not on maclaw-desktops`。测试可以精确匹配这三句。

`inspectFormat` 增加网络名。`parseInspect` 把它们放进 `containerState`。名字里不会有 `|`（Docker 网络名不允许）。

### 容器标签

workspace 增加已有常量 `maclaw.desktop-proxy`。不增加 `maclaw.tenant`。

不新增持久化文件。模式仍在 `stateDir/proxy_modes.json`。防火墙规则不另存一份 JSON。

### Python

`serve_gate`、`apt_proxy_text`、`write_sudoers_proxy_env`、`browser_argv` 不改。隔离不依赖它们的行为变化。`DIRECT` 例外继续只对选中的那一个 mirror host。

## Data Model Changes

没有数据库和卷格式迁移。不新增「搬迁已完成」文件。pending 和 `isolation_rollback_pending` 是进程内的容器名集合，每次启动清空再数。同一进程里，后来的唤醒做完一只就把名字拿掉；集合变化时重新决定旧监听还在不在。手机要四条事实和 `redroidProxyURL()` 的写入都成立才算做完。双宿主不拿掉。操作者从 `GET /v1/health` 读它们的个数，见 Observability。停着的容器不在集合里。

第 1 段：

- Docker 网络对象 `maclaw-desktops`、`maclaw-redroid` 是新状态，存在 dockerd 里。
- 开关为 `on` 时，桌面已有的 `maclaw.desktop-proxy` 从 `http://172.17.0.1:<port>` 变成 `http://<br-maclaw 网关>:<port>`，既有的「代理变了」会重建。开关不是 `on` 时这个值不变，不因此重建。workspace 在开关为 `on` 之前没有这个标签；空标签只在开关为 `on` 时算不符。
- 卷名不变，属主不变。

第 3 段（另窗口）：

- 每个要迁的账号，八块卷先复制为旁路卷（命名在实施时定，必须能从原卷名看出来，并且回退时整卷换回）。
- `/etc/subuid` 里只有 dockerd 的那一个 `dockremap` 基址。本文不按 MaClaw 用户发明 uid 段。确认这一段盖住容器 uid 0..65535。
- 属主换算是 `host_uid = file_uid + subuid_base`，每个 uid 一次，在宿主机命名空间里做。
- redroid 数据卷不复制、不 chown。状态镜像不 chown。

回退第 1 段不删除卷，不恢复标签以外的容器字段。回退第 3 段用复制卷换回宿主机 uid 布局，redroid 保持 `--userns=host`，然后再关掉 `userns-remap` 并重启 dockerd。不要在映射容器里做一次减法 chown。

## Alternatives Considered

### 已否决，不再比较 trade-off 之后采纳

Firecracker / Kata / gVisor、按 bot 拆 Linux 容器、门禁改绑回环、`no-new-privileges`、代理开启时丢掉全部 `FORWARD`、再摘 `NET_ADMIN`/`SYS_ADMIN`、不给 redroid `--userns=host` 就开 userns-remap、Linux 与 redroid 一座桥、redroid 加 pids-limit、第 1 段 chown、redroid 为换代理而重建。理由见 Non-Goals 和 Key Decisions。下面只写还值得留在设计记录里的两条不同实现。

### 替代 A：一座桥加上每个 veth 都做端口锁，包括 Linux

把所有容器放在 `maclaw-desktops`，对每一个 veth 做 `isolated on`、静态 FDB 和源地址锁，从而省掉第二座桥和 redroid 的单独网关。

不采纳。本设计已经在两座桥上都做 IPv4 源地址锁，所以「Linux 不需要锁」不再是分桥的理由。不采纳是因为 privileged redroid 和 Linux 桌面仍会在同一广播域：它能发 ARP、改 MAC，`isolated` 也挡不住对宿主机口的伪造。端口锁还依赖宿主机规则没被逃出的容器改掉。分桥之后，即使对账还没跑，redroid 的帧也到不了 `br-maclaw`。Linux 口不加 `isolated`，只加源地址锁，见端口锁一节。两座桥的代价是两个网关和两个监听，模式表仍然是一张，可以接受。

### 替代 B：只把匿名代理绑到回环，容器用 socat 或 sidecar 转进去

让代理只听 `127.0.0.1`，从根上消灭「桥上的匿名开放代理」。容器不能访问宿主机回环（`DesktopProxyBind` 的注释就是这个事实），所以还得在每个网络命名空间里放一个转发进程，或者给每个容器加 `--network host`。

不采纳。`--network host` 直接拆掉容器网络隔离。每容器一个 sidecar 等于又拆运行单元，和「一个账号一个 Linux 容器」冲突，也要改 supervisor。现有模型是：匿名、但只在桥网关上可达，再由防火墙保证别的本机端口不可达。本设计把「只在桥网关上」从「一个地址」收成「两座桥各自的网关」，不改变信任模型。

### 替代 C：打开隔离后懒重建，不 sweep

只改 `recreateReason`，等下次打开桌面再搬。实现更小，正在看的画面不会被进程重启打断。

不采纳作为唯一路径。稳态要求旧网关不再监听。若先摘掉 `172.17.0.1` 的监听、又要等用户下次打开，这段时间里正在跑的旧容器的 `HTTP_PROXY` 指向一个没有进程的地址，Chromium 出站失败，而直连兜底和 apt `DIRECT` 还在，排障时会看成「代理坏了」。sweep 把正在跑的容器收成一次串行维护，并且在 pending 集合非空时保留旧监听。停着的桌面和手机没有 veth，留给下次合法唤醒，这不是把本替代当成正在跑的容器的唯一路径。懒重建仍然留着，用来抓住 sweep 漏掉的、停着等到下次唤醒的、以及之后新建的容器。

## Security & Privacy Considerations

### 信任边界

| 攻击者 | 第 1 段之前 | 第 1 段之后 | 第 3 段之后 | 第 4 段之后 |
|---|---|---|---|---|
| 另一个账号的 Linux 容器 | 能拨桥地址和宿主机可路由地址 | 不能拨其它容器、管理口、元数据；能出公网 | 逃逸后不是宿主机 root，但是整台 dockerd 共用的那个映射 uid。它若能打开 `/var/lib/docker/volumes`，读得到所有按同一基址改过属主的卷 | 同左 |
| 另一个账号的 redroid，尚未逃出 | 能 ARP 欺骗整座默认桥，能冒用源地址 | 到不了 Linux 桥；同桥源地址/ARP 被宿主机丢掉 | 仍是 host userns 的 privileged | 不再 privileged |
| 已经逃出的 redroid | 宿主机 root | 仍是宿主机 root，并能改防火墙 | 同左 | 应不再具备 release_agent / 整盘 `/dev` |
| 持有 desktopd API 令牌的人 | 全部账号 | 不变 | 不变 | 不变 |
| 能把 `DESKTOPD_PUBLISH_BIND` 写成局域网地址的操作者 | 容器可能绕回发布端口 | 进程拒绝把隔离打开 | 同左 | 同左 |

### 具体威胁和对策

1. **同桥互拨画面端口。** `icc=false` 由 Docker 装进它自己的隔离链；我们的 `DOCKER-USER` 再丢私网目标，防止 DNAT 绕回来。严重度：高。残余：规则还没装上的启动窗口，见 Rollout。
2. **局域网发布地址的发夹。** Docker 的 DNAT 通常是 `! -i <bridge>`，同桥发出的包不会被改写。用户态 docker-proxy 在 `INPUT` accept，再从宿主机拨进目标容器，第二条腿不走 `MACLAW-ISOLATION`。发夹只靠 `MACLAW-INPUT`，再加上发布绑回环。私网 `FORWARD` 丢弃看不见它。严重度：高。`INPUT` 跳转被拆掉时，20 秒对账装回去。对策不依赖操作者记得看文档。
3. **源地址冒用出站模式。** 模式表按 IP 认账号。Linux 地址今天就在表里。`--cap-drop NET_RAW` 挡住 ARP 和原始套接字，挡不住 `IP_FREEBIND`。两座桥的 veth 都用宿主机 `raw PREROUTING` 锁 Docker 分到的 IPv4；redroid 再锁 ARP。同子网 `rp_filter` 不是这把锁。没有 ARP 欺骗时，TCP 的 SYN-ACK 会被受害者 RST，所以代理模式这一条多半已经被 `NET_RAW` 挡住；单向伪造的数据报没有。严重度：高。未知 IP 仍然只得到缺省 `smart`，不会得到别人的 `direct` 或 `proxy`。
4. **IPv6 链路本地绕过 IPv4 ICC。** 先让 `br_netfilter` 把帧送进 ip6tables，并保证 `FORWARD` 跳进 `DOCKER-USER`，再全丢这两座桥的 IPv6。容器 sysctl 和桥上 `disable_ipv6` 只是纵深。严重度：中。privileged 可以改 sysctl，所以不能只写 sysctl。只建一条没人跳的链等于没做。
5. **元数据和宿主机管理口。** 代理层已经拒绝字面私网和解析到私网的名字（`proxyTargetAllowed`、拨号时的解析）。不走代理的 TCP（apt `DIRECT` 只该打到选中的公网镜像，Android 应用，以及任何自己 `connect` 的进程）靠防火墙。严重度：高。`169.254.0.0/16` 比只写 `169.254.169.254/32` 宽，是故意的。
6. **逃出的 privileged 容器改防火墙。** 第 1 段不缓解。严重度：高。缓解在第 4 段，且有内核前提。文档和启动日志都要说「redroid 隔离只在容器内成立」。
7. **匿名代理被绑到 `0.0.0.0`。** `DesktopProxyBind` 已经拒绝非私网。新的监听地址来自 `docker network inspect` 的网关，还必须再查一次 `IsPrivate`。探测到 `0.0.0.0` 就退出。严重度：高。
8. **`docker0` 在正在跑的容器搬走之前仍能互拨。** 不修改默认桥的 ICC，避免伤到同机其它容器。窗口的长度等于这些正在跑的容器还留在 pending 里的时间。旧监听在这个集合非空时还在，所以它们的代理不会先黑。停着的容器没有 veth，不在这个窗口里互拨。开关为 `on` 时，下次合法唤醒经 `recreateReason` 的「不是恰好 `{maclaw-desktops}`」离开默认桥。开关不是 `on` 时，只挂默认桥的不因此重建。严重度：中，仅在打开开关的那一次。
9. **令牌和登录。** 本方案不读、不搬浏览器 profile 的内容。重建前的 `flushBrowser` 是已有行为。日志不包含代理密钥、门禁令牌、页面内容。模式文件权限保持现有的 `0o600`。
10. **sudoers。** 本方案不改 `SUDOERS_PROXY_ENV`。它只 `env_keep`，不是 `NOPASSWD` 的扩大。不要为了「加固」删掉它，否则 `sudo apt` 丢失代理，supervisor 会改走 `DIRECT`，看起来像隔离把出站弄断了。

### 隐私

不新增跨账号的数据聚合。模式表本来就是按容器名存的。redroid IP 映射只用 tenant 和主人 id，不用 bot 的画面内容。防火墙日志只打容器名、地址和规则动作。

## Observability

沿用 desktopd 现有的 `log.Printf` 前缀，不新接 Prometheus，也不新开管理 API。`GET /v1/health`（`desktopd/http.go`，Bearer 鉴权）今天已经返回 `ok`、`proxy`（`SnapshotProxyMetrics`）、`component`、`version`、`protocol_version`、`commit`、`built_at`、`version_info`。开关打开后在同一份 JSON 里加：

```json
"isolation": {
  "enabled": true,
  "pending": 0,
  "rollback_pending": 0,
  "legacy_listener": false
}
```

操作者看 pending 看这个字段。周期日志仍然打，避免只靠一次 HTTP。需要人能从日志和这次健康检查回答「隔离到底有没有生效」。

| 事件 | 日志 | 级别 |
|---|---|---|
| 开关关闭 | `[desktopd] user isolation off` 一次 | info |
| 桥已就绪 | 名字、id、网关、子网、`icc=false`、`ipv6=false` | info |
| 后端选定 | `iptables` 还是 `iptables-nft`，以及 `DOCKER-USER` 可见 | info |
| 规则重写 | 条数，不打整表；失败打命令的退出码 | info / error |
| 代理替换 | 配置主机 → `gwL:port` 与 `gwR:port`；旧监听关闭或仍因 pending 保留 | info |
| 桌面/workspace 重建 | 已有句式，原因含 `not on maclaw-desktops` 或代理标签 | info |
| redroid 搬迁 | connect、disconnect、`applyRedroidProxy` 成功或失败；容器名 | info / error |
| veth 对账 | 仅在签名变化时：容器、veth、IP、MAC | info |
| sweep | 开始、每个用户结束、pending 数 | info |
| 打开隔离失败 | `Fatalf` 的原因，包含失败姿态表里的每一项，不要只写「桥或监听」 | fatal |
| 健康检查 | `isolation.pending` / `rollback_pending` / `legacy_listener` 与上一行计数一致 | info |

每 20s 的对账如果没有变化，不打日志，避免刷盘。pending 不为零时，每轮打一行计数，直到为零。

这一版不新增 Prometheus。上面两个计数字段就是当前接口。若以后要加指标，名字用 `desktopd_isolation_pending_containers` 和 `desktopd_isolation_veth_repairs_total` 就够，那不是现在的 API。告警条件：开关为 on 且 pending 在 30 分钟后仍大于 0，或者 `Fatalf` 导致进程起不来（systemd 已经会重启失败的单元）。

验收时要能人工核对的事，和草案一致，并补上代码能钉住的部分：

- 桌面 A 连接桌面 B 的网桥地址加门禁端口，失败。
- 桌面 A 连接宿主机 `:18081`，失败。连接自己网关的代理端口，成功。
- 桌面 A 连接 `169.254.169.254` 和 `169.254.0.23`，失败。按 apt 的 `DIRECT` 例外访问 `deb.debian.org` 或 `mirrors.tencent.com`，成功。sources 仍指向 `mirrors.tencentyun.com` 而失败，是 supervisor 现有行为：这个内网名经常落到链路本地或 RFC1918，本防火墙和 `isBlockedPublicIP`（整个 `169.254.0.0/16`，再加 CGNAT）都会拒绝。不要把它当成隔离把 apt 弄出了洞。
- 把容器的 `disable_ipv6` 改回 0 之后，它 TCP 不到另一容器的 `fe80::`。在记录中的 4.15 宿主上做。PR 1 的规则文本比对不算这条通过，也不能单独作为打开开关的依据。
- 在非回环地址上发布一只测试容器。`MACLAW-INPUT` 的跳转还在时，同桥另一容器连这个发布端口被拒绝。`iptables -D INPUT` 拆掉这条跳转之后，20 秒对账把它装回去，再测一次仍被拒绝。
- redroid A 连接 Linux 桌面 B 的网桥地址，失败。
- redroid A 把源地址和 MAC 都改成 redroid B 再连代理，连接在桥上被丢掉，模式日志里不是 B。只比对 ebtables argv 不算通过。
- Linux 容器用 `IP_FREEBIND` 把源地址写成同桥另一只容器的 IPv4，包在 `raw PREROUTING` 被丢掉。
- 第二次启动时若还有正在跑的容器在 `bridge` 上，监听集合里仍有旧网关。第二次启动且 pending 集合为空时，旧网关被关掉。只有停着的桌面和手机时集合也是空的，旧网关被关掉，并且没有 `docker start`、没有对手机的 `docker restart`。
- 一只正在跑、veth 没锁上的手机留在 pending 里，旧监听还在。sweep 和后来的打开用同一段：先接上缺失的 `maclaw-redroid`，再拆其它网，不论集合事先是否恰好 `{maclaw-redroid}` 都先 `lockRedroidVeth`。锁失败或集合不是恰好这一座时，不做 adb，不写代理，名字仍在 pending，旧监听还在。停着且 connect 失败、仍只挂在 `bridge` 上的手机，下次打开也是先 connect 再拆，不得先拆掉这唯一的网，也不得因为 `docker port` 仍打印映射就 `docker restart`。正在跑且映射陈旧的，在开机等待之前 `docker restart` 并再锁。刚 `docker start` 的手机，等待之前的 10 秒探测失败不中止打开。等待（上限 `RedroidFirstBootWait`）之后才评四条；第三条是 10 秒的 `RedroidADBConnectArgs` / `redroidConnectOK`，不是这次等待。四条失败不调用 `applyRedroidProxy`，pending 留下。双宿主即使锁了 `br-redroid` 的 veth 并写了代理，pending 也不变 0。已经在 `maclaw-redroid` 上但四条或代理没过的手机，第二次 sweep 不跳过。只有四条成立并且这次写入用的是 `redroidProxyURL()`，同一进程里才把名字拿掉；若它是最后一只，旧监听关掉。
- `EnforceWakeReason` 为 true、`WakeReason` 为空时，对停着的桌面调用 `createUnlocked` 返回 `ErrWakeDenied` 且不 `docker start`。`sweepRunningRecreate` 只有在 `State.Running` 时才让同一次 `create-recreate` / `create-run` 通过。
- `GET /v1/health` 的 `isolation.pending` 与日志计数一致。
- 卷复制容器的 argv 仍含 `--network none`。
- 宿主机经 `127.0.0.1` 打开 noVNC。容器里 `serve_gate` 仍是 `0.0.0.0`（现有测试）。
- `docker inspect` 里正在跑的三类长寿命容器的 `Networks` 只有一座新桥，没有 `bridge`。停着的容器可以仍挂在默认桥上，直到下次合法唤醒。
- 桌面睡眠后、开关为 `on` 时新拉起的 workspace，`HTTP_PROXY` 和 `maclaw.desktop-proxy` 是 `br-maclaw` 的网关。开关不是 `on` 时，没有这个标签的 workspace 不被 `rm`。
- 三条互斥：开关关闭且网络只有 `bridge`，网络原因为空，不 `rm` workspace；开关打开且集合不是恰好 `{maclaw-desktops}`，原因是 `not on maclaw-desktops`；开关关闭且网络只有 `maclaw-desktops`，原因是离开该桥，并且不同时是 `not on maclaw-desktops`。
- redroid 的 `settings get global http_proxy` 是 `br-redroid` 的网关，而不是 Linux 那座。

开发机是 Windows 时，测试只比较 argv 和规则文本，不调用本机 iptables。

## Rollout Plan

### 阶段

| 阶段 | 开关 | 行为 |
|---|---|---|
| 合并第 1 段的 PR（含 PR 3 的 argv 与重建条件），环境变量仍未设置 | 关 | 与今天一致。不追加 `--network` / `--cap-drop` / `--pids-limit` / sysctl。`recreateReason` 和 `ensureWorkspaceLocked` 不加「不在 `maclaw-desktops`」：只挂默认桥的容器不重建，没有 `maclaw.desktop-proxy` 的 workspace 不 `rm`。不调用 `lockBridgeVethSource`，不装 `raw PREROUTING`，没有 pending。单测覆盖这三条互斥原因，以及 argv 和规则文本。 |
| 维护窗口，打开 `DESKTOPD_USER_ISOLATION=on` | 开 | 建桥、装规则、先听旧网关和两个新网关、串行 sweep。只重建正在跑的桌面和 workspace。停着的不开机。pending 集合为空后关闭旧监听，后来做完最后一只时同一进程里也关。正在跑的画面会断一次。以后每次重启重复这套，不读「已经搬完」标记。 |
| 第 3 段 | 与第 1 段开关无关 | 一次 dockerd 窗口。先给 redroid `--userns=host` 并保留 `/data`，再在宿主机命名空间里按基址 chown，最后才重启 dockerd。 |
| 第 4 段 | 无关 | 另写带设备清单的设计之后。内核低于 5.4 拒绝执行，保持 `--privileged`。 |

不要在 sweep 代码合并之前在生产打开开关。只合并了「建桥和防火墙」时打开开关，不会搬容器，操作者会以为已经隔离。`main.go` 在实施完成前若检测到开关为 on 但 sweep 入口不存在，应直接失败。最后一支把 sweep 接上的 PR 去掉这个闸。

### 打开当天的顺序

1. 确认 `DESKTOPD_PUBLISH_BIND` 为空或 `127.0.0.1`。若是局域网地址，先改回环并接受「观看走现有隧道」，再打开隔离。空值本来就是回环。
2. 确认 `DESKTOPD_DESKTOP_PROXY_URL` 要么未设置（直连，不绑匿名端口），要么仍是 `DesktopProxyBind` 接受的 URL。端口会保留。未设置不是启动失败。
3. 重启 desktopd。进程在听 API 之前装规则，并先绑旧网关和两个新网关。失败则 systemd 重启，容器仍在旧桥上，因为 sweep 还没开始改它们。这是安全的失败方向。崩溃在 sweep 半中间之后再启动，也要重新绑旧网关，不能只绑两个新网关。
4. 看 `GET /v1/health` 的 `isolation.pending`。它只数正在跑、还没搬完或还没锁上的容器，所以会从正在使用的台数降到 0，而不是停在「睡眠桌面的个数」。日志里同一数字。期间旧网关仍在听，已搬的容器用新网关，还在默认桥上跑着的用旧网关。停着的桌面和手机保持关机。
5. pending 集合为空之后，`ss` 或 `legacy_listener: false` 确认匿名代理不再绑在旧网关。若 sweep 结束时还有正在跑的没做完，后来的唤醒做完最后一只，同一次进程里也会关掉。下一次进程启动仍会先绑再关，这是预期，不是搬迁没做完。
6. 抽一台 Linux 和一台 redroid 做上一节的核对，包括 fe80、发夹跳转被拆掉之后的修复、以及源地址伪造。不要对全部账号做互拨扫描以外的写操作。

串行 sweep 的时间：每台正在使用的 Linux 桌面一次 Chromium 冷启动。按这台机器的尺寸，一次一台。redroid 用 `BotDesktopUser` 那把锁，不嵌在主人锁里。它和该用户的 Linux 重建不要并行，是因为 4 vCPU / 7.6 GiB，不是因为两把锁是同一把。

### 回退

1. 环境变量改回非 `on`，重启 desktopd。
2. 启动路径在开关关闭时，只搬正在跑的容器。还在 `maclaw-desktops` 上并且正在跑的桌面和 workspace 走 `createUnlocked` 整段重建回默认桥（不写 `--network`，即今天的 argv），用同一个 `sweepRunningRecreate` 跳过 `requireWakeToStart`。代理标签和 `HTTP_PROXY` 回到 `DesktopProxyBind` 的原始 URL。停着的桌面和 workspace 不启动。开关关掉之后，唯一新增的网络原因是仍在 `maclaw-desktops` 上的容器「不在默认桥」。不得同时给出 `not on maclaw-desktops`。已经只在默认桥上的桌面不重建。没有 `maclaw.desktop-proxy`、也不在 `maclaw-desktops` 上的 workspace 不 `rm`。不调用 `lockBridgeVethSource`。下次合法唤醒或下次 `ensureWorkspaceLocked` 只重建仍在该桥上的，不会对旧容器直接 `docker start`。停着的容器不因此开机。redroid 不 `rm`：`network connect bridge`，再 `network disconnect maclaw-redroid`。停着的手机到此为止，不 adb，不 `docker restart`。正在跑的回退用同一段的反向网络（先 connect `bridge`，再 disconnect `maclaw-redroid`），不装 `lockRedroidVeth`；第 3 步删掉旧 veth 上的规则。映射陈旧且正在跑时，在开机等待之前 `docker restart` 这一只，卷和 `/data` 不动。然后跑拆出来的开机等待。等待之前的 10 秒探测不得中止。等待之后才评四条：网络集合恰好默认桥一座、`docker port` 仍有 adb、10 秒 `RedroidADBConnectArgs` / `redroidConnectOK`、默认路由经过 `docker0` 的网关。四条之后才 `applyRedroidProxy`（开关关掉时 `redroidProxyURL()` 等于 `desktopProxy()`）。不调用仍会在返回前写代理的旧 `connectRedroidADB`。不要对还路由不到的地址写代理。已经在默认桥上但四条或代理没写上的，第二次不跳过。
3. 容器都搬回之后，删除 `MACLAW-INPUT`、`MACLAW-ISOLATION`、`MACLAW-ISOLATION6`，以及 IPv4/IPv6 的 `DOCKER-USER` / `INPUT` / `raw PREROUTING` 上指向它们的跳转。若 `FORWARD` → `DOCKER-USER` 的 ip6tables 跳转是我们建的、Docker 自己没有别的规则，一并去掉我们加的那条，不要清空 Docker 后来放进 `DOCKER-USER` 的其它规则。删掉两座桥 veth 上我们加的源地址规则和 redroid 的 ebtables/nft 规则。
4. 匿名监听只绑原始 URL。
5. 卷不动。网络对象可以留着，没有容器之后再 `network rm`。不要在还有容器时删桥。

回退使用和 sweep 相同的两把锁，一次一台，不并行冷启动。回退到一半时，已回退的在默认桥，未回退的在新桥；防火墙若先拆掉，两座桥之间的 `DROP` 会消失，但它们本来就不在同一座二层网上，互拨仍要经过 `FORWARD`。回退代码在拆规则之前完成正在跑的容器的搬回。若一只正在跑的搬回失败，保留规则，名字留在 `isolation_rollback_pending`，并出现在 `GET /v1/health`。停着的容器不进这个集合。不要因为网络集合看起来对了、正在跑的手机的 adb 却只在日志里失败，就把这个名字拿掉。停着的手机 adb 连不上是因为它没在跑，不是搬回失败。

### 第 3、4 段的回退

第 3 段：停桌面，用快照卷换回宿主机 uid 布局。redroid 保持 `--userns=host`。然后再关掉 `userns-remap` 并重启 dockerd。不要在已经映射的容器里做减法 chown。快照在下一次成功启动之后再保留至少一个维护周期，不在同一天删除。remap 关掉之后，`--userns=host` 和守护进程缺省一致，可以在下一次手机重建时拿掉。

第 4 段：把 `--privileged` 加回 `RedroidRunArgs` 的无条件位置（今天的样子），内核降级不在本设计的回退范围内。

## Open Questions

1. **现网 `.env` 里的 `DESKTOPD_PUBLISH_BIND` 是不是已经是回环。** 仓库样例（`hub/internal/httpapi/self_desktopd.md`、`botnode.md`）写的是 `127.0.0.1`。若生产有局域网绑定，打开隔离会被拒绝启动。需要操作者确认，而不是代码去猜。
2. **4.15 上这只 dockerd 的默认 seccomp 是否拒绝 `unshare(CLONE_NEWUSER)`。** 第 3 段窗口里先测。本文不把它写成已经测过。
3. **确认唯一的 `dockremap` 段盖住容器 uid 0..65535。** 不要按 MaClaw 用户各分一段，守护进程不会查。第 3 段之前看 `/etc/subuid` 里这一段，不够就扩大这一个基址，而不是按账号加行。
4. **iptables 后端。** 18.04 上常见的是 legacy，也有装了 nft 替代的。实施时探测，不在文档里写死。探测失败的姿态已经定为进程退出。IPv6 要单独看到 `FORWARD` 跳进 `DOCKER-USER`，不能从 IPv4 后端的名字推断包路径。
5. **已决：ARP 后端缺失则拒绝打开。** 探测 ebtables 或 nft bridge，跟 IPv4 后端同一代。Ubuntu 18.04 不一定装了 ebtables。要不要写进安装包由实施 PR 决定，但不能在两者都没有时继续。这不再是「也许可以打开隔离」的问题。
6. **启动窗口要不要做成 systemd oneshot。** 规则在接口不存在时也可以先插入，但容器是 docker.service 拉起来的，会早于 desktopd。`icc=false` 覆盖同桥互拨；重启机器之后、desktopd 还没起来之前，管理口窗口等于进程启动时间。desktopd 已经在跑、iptables 或 dockerd 却被重载的那段，由 20 秒校验和重装补上，不靠 oneshot。第一版不阻塞在这个单元上。
7. **CGNAT `100.64.0.0/10` 是否会误伤某条合法的直连。** 代理层已经把 CGNAT 当私网拒绝（`isBlockedPublicIP`）。防火墙与之对齐。若有人把上游代理放在 CGNAT 地址上，那是上游配置错误：容器应该访问桥网关，而不是直接访问上游。验收 apt 时用 `deb.debian.org` 或 `mirrors.tencent.com`，不要用 `mirrors.tencentyun.com` 来判断防火墙有没有把公网丢了。

## References

- `docs/desktopd-user-microisolation.md`：已评审的短草案。本文的决定与它一致；代码核对后的修正写在 Key Decisions 和 Proposed Design 里（`ParsePublishBind` 允许 RFC1918、workspace 今天没有代理标签、`DesktopContainerIPs` 今天不含 redroid、IPv6 要 `br_netfilter` 和一条真的会被走到的 ip6tables 跳转、腾讯云元数据不是只有 `169.254.169.254`）。审查还改正了：`NET_RAW` 不挡 `IP_FREEBIND`、veth 锁必须在任何 adb 之前装上、`MACLAW-INPUT` 要周期重装、sweep 的锁键和 `keepUserLayer`、正在跑的 redroid 只用 `RedroidADBConnectArgs` 核对、userns-remap 是整个守护进程一个基址、未设置的代理 URL 不是 `Fatalf`、每次启动都先听旧网关。`createUnlocked` 在 `EnforceWakeReason` 打开时不能直接被 sweep 调用。
- `docs/desktopd-agent-computer-architecture.md` 文首「部署决定：Firecracker 和 Temporal 是多机方案」（2026-10-19）：无 `/dev/kvm`，内核 4.15，Ubuntu 18.04。
- `docs/desktop-gui-v2.md`：发布绑定与「容器内 gate 仍是 `0.0.0.0`」。
- `desktopd/service.go`：`runContainer`、`recreateReason`、`createUnlocked`（`keepUserLayer` 在 `rm` 之前）、`withUserContext`、`desktopProxy`、`containerName`、`PublishBind` 注释。
- `desktopd/workspace.go`：`ensureWorkspaceLocked`、`workspaceGates`。
- `desktopd/redroid.go`：`redroidRecreateReason`、`connectRedroidADB`（今天在 `RedroidFirstBootWait` 之后、返回前用 `desktopProxy()` 调用 `applyRedroidProxy`；设计把它拆开，开机等待不再写代理）、`applyRedroidProxy`、`openRedroidUnlocked` 的 `docker start` 和已经在跑的两支、`openRedroidSession` 的锁。
- `desktopd/sleep.go`：`requireWakeToStart`、`ensureUnlocked`、`ensureWithoutExclusiveGate`。`AllowedWakeReason` 只有 `bot-desktop` 和 `human-wake`。
- `desktopd/cmd/desktopd/main.go`：`EnforceWakeReason = true`、桌面代理启动、`StartBootWatcher(ctx, 20*time.Second)`。
- `desktopd/http.go`：`GET /v1/health`。
- `corelib/desktop/redroid.go`：`RedroidRunArgs`、`RedroidADBConnectArgs`、`RedroidFirstBootWait`（3 分钟）。
- `corelib/desktop/desktop.go`：`UserMounts`、`PrivateMounts`、`PackageMounts`、`UserKey`。
- `corelib/desktop/botdesktop.go`：`BotUserSep`（`::desk::`）、`BotDesktopUser`。
- `corelib/websearch/public_client.go`：`isBlockedPublicIP`。
- `desktopd/forwardproxy.go`：`DesktopProxyBind`、`ForwardProxy.Start`、`proxyTargetAllowed`。
- `desktopd/proxymode.go`：`DesktopContainerIPs`、`modeForIP`、`ownerDesktopContainer`。
- `desktopd/publish.go`：`ParsePublishBind`。
- `desktopd/bootwatch.go`：只扫 `maclaw-desktop-`。
- `desktopd/computer_ops.go`：`resetModeVolumes` 的 `--network none`。
- `desktopd/image/desktop_supervisor.py`：`serve_gate`、`apt_proxy_text`、`write_sudoers_proxy_env`、`browser_argv`。
- `desktopd/reaper.go`：按 `maclaw.tenant` 回收，workspace 不能带这个标签。
- Docker 默认能力集含 `NET_RAW`、不含 `NET_ADMIN` / `SYS_ADMIN`（moby `oci/caps` 的默认列表）。本仓库 Linux `docker run` 没有 `--cap-add` 这两项；redroid 用 `--privileged` 另算。

## Risks

| 风险 | 严重度 | 缓解 |
|---|---|---|
| sweep 重建正在使用的桌面，画面中断 | 中 | 维护窗口。只重建 `State.Running` 的桌面，持主人锁并走 `createUnlocked`（含 `keepUserLayer`），用 `sweepRunningRecreate` 过 `requireWakeToStart`。停着的不开机。pending 集合非空时不摘旧代理。 |
| 开关关闭时仍用「不在 `maclaw-desktops`」重建，和回退的「离开该桥」叠在一起 | 高 | 两条网络原因互斥，PR 3 写明。开关不是 `on`：今天的检查，只挂默认桥的不重建，空代理标签的 workspace 不 `rm`，不调用 `lockBridgeVethSource`。开关为 `on`：不是恰好 `{maclaw-desktops}`，或标签不等于 `desktopProxy()`。回退之后开关关掉：唯一新原因是仍在 `maclaw-desktops` 上，不得同时给出 `not on maclaw-desktops`。 |
| 规则写在 Docker 没用的 iptables 后端上，或 IPv6 链没人跳 | 高 | IPv4 探测 `DOCKER-USER`。IPv6 要求 `br_netfilter` 和 `FORWARD` 跳转。失败则进程退出。 |
| 只 connect 不 disconnect，或先拆掉唯一的网；等待之前的短探测把刚开机的手机判失败；未拆开的 `connectRedroidADB` 在四条之前写代理；映射陈旧却不 restart；已经在目标网上就跳过第二次 sweep；锁加上代理就把双宿主清出 pending；停着的手机被 adb 失败重启 | 高 | 先 connect `maclaw-redroid`，再拆其它网，再锁。映射陈旧且正在跑，在开机等待之前 `docker restart` 并再锁。然后才是 `RedroidFirstBootWait`。四条在等待之后，第三条是 10 秒 `RedroidADBConnectArgs`。`applyRedroidProxy`（`redroidProxyURL()`）只在四条之后。失败不写代理，留在 pending。已经在 `maclaw-redroid` 上不是跳过 restart 和写入的理由。停着的手机只改网络成员。 |
| privileged redroid 改掉容器内 IPv6 sysctl | 中 | 帧经 `br_netfilter` 进入 ip6tables 后丢掉。只写 sysctl 或一条没人跳的链不算。 |
| 逃出的 redroid 清掉宿主机规则 | 高 | 第 1 段明确不承诺。日志和本文都写「只在容器内」。第 4 段另做，而且 PR 7 先阻塞。20 秒对账只能补回 desktopd 还活着时被拆掉的跳转，补不了已经是宿主机 root 的改写。 |
| 第 3 段按账号 chown，或在映射容器里再加一次基址 | 高 | 一次 dockerd 窗口，一个 `dockremap` 基址。宿主机命名空间里 `host_uid = file_uid + subuid_base`。先整卷复制。第 1 段禁止 chown。 |
| 4096 pid 仍不够多屏 Chromium | 低 | 先上 4096。真不够再改数字，不要回到不限制，也不要顺手改 redroid。 |
| 启动后规则还没装上，或 desktopd 活着时 `INPUT` 跳转被拆掉 | 中 | 重启机器到 desktopd 起来之前，规则是空的；`icc=false` 写在网络对象上，同桥互拨仍然关。desktopd 起来之后，20 秒对账按校验和重装 `MACLAW-INPUT` 和其余跳转。不另存一份 iptables-persistent。 |

## v4 加固实现（2026-12-17）

本节记录在现网只读核对（内核 4.15、desktopd 12969、隔离开关关闭、`iptables` legacy、模块未加载、无 ebtables nat）之后，对第 1 阶段代码做的 P0/P1 加固。开关仍缺省关闭，宿主机前置条件不满足时启用会明确拒绝而不是半安装。

### 迁移与旧监听

- **pending 预填**：`preseedIsolationPending` 在代理监听建立后、后台 sweep 之前，用 `docker ps` 把正在运行的 `maclaw-desktop-*`、`maclaw-work-*`、`maclaw-redroid-*` 全部预填进 pending（原因 `migrating`）。列表失败时置 `isolationPreseedUncertain`，旧监听保持打开，直到后续三类 `docker ps` 都成功。
- **旧监听延迟关闭**：`noteIsolationPending` 用 `effectivePendingLocked` 计数；sweep 运行中或预填不确定时，即使显式 pending 暂时归零也不会关闭 `172.17.0.1:<port>`。sweep 结束且 pending 为空才关闭（`IsolationLegacyListenerOpen` 语义不变）。
- **完成条件校验**：桌面/workspace 只有在网络集合恰好为 `{maclaw-desktops}` 且 veth 源地址锁成功后才清 pending（`ensureLinuxIsolationLocked`、`sweepRecreateRunningDesktop`、`repairOneClass`）；reconciler 的 veth 检查带网络字段，网络字段缺失时不臆断清除。redroid 仍只由 `placeRunningRedroid` 在四条事实与代理写入之后 `clear-pending`。

### 异步 sweep 与健康检查

- **后台 sweep**：`EnableUserIsolation` 同步完成模块加载、桥/规则/监听与预填，然后 `startIsolationSweep` 在后台 goroutine 里串行迁移并 single-flight；HTTP API 与 `GET /v1/health` 在迁移期间保持可达。`WaitIsolationSweep` 供测试/关停等待。
- **健康字段**：`isolation` 新增 `phase`（`off` / `migrating` / `ready`）、`pending_detail`（容器名→原因）、`redroid_privileged`（第 1 阶段恒为 true）与 `binderfs_ok`。原字段保持不变。
- **pending 重试 worker**：`startIsolationPendingRetry` 每 60 秒在 pending 非空时触发一次 single-flight 重试；按容器指数退避 30 秒起、上限 5 分钟，成功后删除重试状态，失败保留原因（网络连接/断开、veth 锁、开机等待、代理写入、事实不全、重建失败、workspace 重建失败等）。容器已停止/消失时从 pending 移除。

### 启动路径立即锁 veth

- 桌面：`createUnlocked` 启动已存在容器后立即 `ensureLinuxIsolationLocked`（已运行且 pending 时也重试；新建走 `runContainer`）。
- 休眠/唤醒：`sleep.ensureUnlocked` 启动后立即锁；已运行且 pending 时补锁。
- workspace：`ensureWorkspaceLocked` 启动已存在容器后立即锁；已运行且 pending 时（sweep/重试路径）补锁。
- bootwatch：`bootWatcher.once` 在新观察到容器启动、执行 boot 前先锁 `br-maclaw` veth；失败记 pending，不阻断 boot。
- redroid 打开路径保持原契约：`runRedroid` 在返回前锁 veth，`placeRunningRedroid` 在四条事实后清 pending。

### 预检、内核模块、固定网段与清理

- **模块与探测**：启用前对 `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat` 执行 `modprobe`（`br_netfilter` 仍单独判别并写入失败姿态表）；IPv4 探测额外要求 `iptables -t raw -S PREROUTING` 可读；ARP 探测为 `ebtables -t nat -L PREROUTING --Lx` 或 `nft list ruleset`。nft 桥后端选中后由 `ensureIsolationNftChain` 自动创建 `table bridge maclaw` 与 `chain prerouting`（失败回退 ebtables），对账时链丢失自动重建，不再需要预建链。
- **固定桥地址**：`maclaw-desktops` 为 `172.30.0.0/24` / 网关 `172.30.0.1`，`maclaw-redroid` 为 `172.31.0.0/24` / 网关 `172.31.0.1`（避开 172.17/16 与现网 172.21/20）。`IsolationNetworkCreateArgs` 写入 `--subnet`/`--gateway`；发现旧桥选项或网段/网关漂移时 `ensureIsolationBridgeTracked` 自动断开容器、删除旧桥并按固定参数重建，不再要求维护窗口手工移除。
- **失败清理所有权**：`ensureIsolationBridgeTracked` 记录本次新建的桥；启用失败时只删除本次新建的桥，并且仅在尝试安装规则后回退自有防火墙链/跳转，不删除既有桥或 Docker 自有规则。
- **入口与模板**：`desktopd -isolation-boot` 与 `-isolation-preflight` 仅保留为显式诊断命令；启用本身自动完成模块加载、sysctl、持久化与规则安装。启用/对账自动维护 `/etc/modules-load.d/maclaw-isolation.conf` 与 `/etc/sysctl.d/99-maclaw-isolation.conf`（仅内容变化时原子替换）。模板位于 `deploy/linux/isolation/`，只是离线参考；宿主机维护窗口与 AI 运维步骤见 `deploy/linux/isolation/README.md`。

### 对账与 P1

- **veth 签名缓存**：`lockVethDetail` 把 `veth|ip|mac|ifindex` 记为已锁签名，签名未变时 redroid 跳过 `bridge link set` / `bridge fdb replace`，源地址锁与 ARP 规则仍做幂等 `-C`/`-A` 校验；veth inspect 模板附带网络名供完成校验。
- **陈旧规则裁剪**：每次对账先 `pruneStaleIsolationRules` 读取 `/sys/class/net`，删除 `--physdev-in`/`-i`/`iifname` 指向已不存在 veth 的 raw 源地址规则与 ebtables/nft ARP 规则，仍在的 veth 不动。
- **端口单一来源**：`IsolationBotProxyPorts` 改为由 `botproxy.go` 的 `botProxyPortMin/Max` 生成。
- **回退残留清理**：`SweepIsolationRollback` 在两座桥都不存在时仍检查自有链/跳转是否残留（`isolationFirewallResidual`），有残留则只清理自有对象；Docker 的 ip6 `FORWARD` 跳转保护条件不变。

### 验证与限制

- 开发机（Windows）已跑 `MACLAW_TEST_MODELS=off go test ./desktopd -run TestIsolation -count=1`，覆盖原有隔离行为测试与新增 `isolation_v4_test.go`（pending 预填/旧监听、异步 sweep 与 health 可达、ARP nat 探测、IPv4 raw 探测、预检/启动基线、固定桥与失败清理、无桥残留清理、陈旧规则裁剪、重试退避、锁 veth 精确网络校验、启动即锁、health 字段）。
- 真实内核验证不能由字符串断言替代：需在一次性 Linux 特权机执行 `MACLAW_ISOLATION_IT=1 sudo -E desktopd/scripts/isolation_kernel_it.sh`（脚本额外验证 nft 可用时的 bridge 表/链与 ARP 规则形态）。2026-12-18 对现网 4.15.0-213-generic 做了只读核对：`modprobe -n` 可解析 `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter` 且 .ko 均存在，`br_netfilter` 已加载，`iptables/ip6tables/ebtables` 存在、`nft` 不存在；当时未加载模块（只读），打开开关后由 desktopd 自动 `modprobe` 并验证表可用。
- 第 1 阶段仍不是完整多租户边界：内核 4.15 无 binderfs、redroid 仍 `--privileged`（health 的 `redroid_privileged` 明示），完整边界需要内核 >= 5.4、binderfs、redroid 降权与 userns-remap（第 3、4 段）。desktopd 已自动挂载 binderfs（`ensureBinderFS`）、在检测到 `daemon.json` 的 `userns-remap` 或 `DESKTOPD_REDROID_USERNS_HOST=on` 时为 redroid 追加 `--userns=host`；内核升级、卷快照 chown、dockerd 重启与 redroid 去 `--privileged` 的设备清单不能由程序自动完成，操作方式写在 `deploy/linux/isolation/README.md`「第 2/3 阶段宿主机操作」供 AI 工具执行，只读脚本 `desktopd/scripts/isolation_phase2_check.sh` 用于前置核对。

## 自动维护（2026-12-18）

程序自己负责第 1 阶段宿主机的防火墙与内核前置，不要求管理员或用户执行模板复制、modprobe、sysctl、nft 建表/建链或 `-isolation-boot`：

- **启动**：`EnableUserIsolation` 仍同步加载五个模块、写 `net.bridge.bridge-nf-call-ip6tables=1` 与两座桥的 `disable_ipv6=1`、建桥、安装四张表和跳转、启动监听，然后后台 sweep；规则安装成功后自动写 `/etc/modules-load.d/maclaw-isolation.conf` 与 `/etc/sysctl.d/99-maclaw-isolation.conf`（`ensureIsolationBootPersistence`，仅内容变化时经 `.maclaw-tmp` 原子替换）。
- **20 秒对账自愈**：`reconcileIsolation` 每轮在规则校验前执行 `ensureIsolationKernelBaseline`：缺失模块重新 `modprobe`，`/proc/sys` 中 bridge-nf-call-ip6tables 或两座桥 disable_ipv6 漂移时重写，并修复持久化文件；错误只在内容变化时记录一次。规则侧继续按 `iptables -C` 补缺失链/跳转并裁剪陈旧 veth 规则。
- **nft 桥后端**：`probeARPBackend` 改为只读探测 `ebtables nat` 或 `nft list ruleset`；启用用 `prepareARPBackend`，选中 nft 时由 `ensureIsolationNftChain` 自动创建 `table bridge maclaw` 与 `chain prerouting`（`type filter hook prerouting priority 0; policy accept;`），创建失败自动回退另一种后端；对账每轮确保链仍在，丢失即重建。
- **桥漂移自动修复**：启用/重启自检时 `EnableUserIsolation` 调用 `ensureIsolationBridgeTracked`，发现已有桥选项或固定网段/网关漂移时，自动 `network disconnect -f` 摘掉桥上容器、`network rm` 并按固定参数重建，随后由启用流程的 sweep 搬回运行中的容器；不再需要维护窗口手工删旧桥。
- **第 3 段衔接**：`runRedroid` 在 `daemon.json` 含非空 `userns-remap` 或 `DESKTOPD_REDROID_USERNS_HOST=on` 时自动为新建 redroid 追加 `--userns=host`；binderfs 仍由既有 `ensureBinderFS` 自动挂载。内核升级、卷快照 chown、dockerd 配置与重启、redroid 去 `--privileged` 的设备清单属于宿主机维护窗口，操作步骤写在 `deploy/linux/isolation/README.md`（AI 工具可直接按序执行）。
- **验证**：新增 `desktopd/isolation_auto_test.go` 覆盖 nft 自动建表建链/复用/失败回退/对账重建、持久化与修复、内核基线重载模块与 sysctl、桥漂移自动重建、userns-remap 检测；`desktopd/scripts/isolation_kernel_it.sh` 增加可选 nft 表链形态检查。

## PR Plan

开关在全部第 1 段 PR 合并并且 sweep 接上之前，生产保持关闭。每一支 PR 在开关关闭时都不改变现网 argv，也不重建已经只在默认桥上的容器，也不因为 workspace 没有 `maclaw.desktop-proxy` 而 `rm`。开发机上的测试是规则文本和 `docker` argv 的字符串断言，好让 Windows 开发机不用 iptables。这些断言不能代替验收里要在 4.15 宿主上做的 fe80、发夹修复和源地址伪造，也不能单独作为打开开关的依据。

### PR 1 — 隔离开关、桥和防火墙的纯渲染

- 标题：`desktopd: render user-isolation bridges and firewall rules`
- 文件：新 `desktopd/isolation.go`、`desktopd/isolation_test.go`；`desktopd/cmd/desktopd/main.go` 只在开关为 on 且后续 sweep 尚未接上时失败（闸），开关为 off 时无行为变化。
- 依赖：无。
- 内容：`IsolationEnabled`、网络 create 的 argv、`IsolationFilterRules` / `IsolationInputRules` / `IsolationIP6DropRules`。IPv6 规则文本必须包含：加载 `br_netfilter`、写 `net.bridge.bridge-nf-call-ip6tables=1`、ip6tables `FORWARD` 第一条跳进 `DOCKER-USER`（没有就建）、再跳进 `MACLAW-ISOLATION6`。不要写「和 IPv4 同一族所以会生效」。失败姿态表里这一支拥有的项做成可测的纯函数：桥选项漂移、IPv4 后端不一致、ip6tables 跳转建不成、ebtables 和 nft bridge 都没有、发布绑定不是回环、网关不是 `To4()` 且 `IsPrivate()`、规则安装失败、桥 sysctl 写失败，都是退出；这些函数返回错误，由闸在开关为 on 时变成进程退出。不调用真实 docker、不修改容器。校验和函数在这里，便于单测「规则变了才要重装」；20 秒循环本身接到 PR 5，因为在那之前闸不允许开关为 on。字符串比对不是生产闸。

### PR 2 — 一个 ForwardProxy 多个监听，以及网关替换

- 标题：`desktopd: bind the anonymous proxy to both isolation gateways`
- 文件：`desktopd/forwardproxy.go`、`desktopd/forwardproxy_test.go`、`desktopd/cmd/desktopd/main.go`、`desktopd/service.go`（`desktopProxy` / `redroidProxyURL`）、`desktopd/proxymode.go`（redroid IP 映射）、对应测试。
- 依赖：PR 1 的 `IsolationProxyURL` 和网关发现函数。
- 内容：一个对象。`ProxyConfig.Addrs` 加上 `listeners []net.Listener`，每个地址一个 `Serve` 协程，共用同一个 `*http.Server`，`Shutdown` / `Close` 一次。测试不再拨 `p.listener.Addr()`，改为按下标取地址。不要同时又做两个 `ForwardProxy`。两个对象共享 `Modes` 和 `Upstreams` 并不会拆开模式选择；选一个对象只是少改。`IsolationProxyURL` 要求 `To4()` 且 `IsPrivate()`，拒绝 `0.0.0.0`，不接受 `DesktopProxyBind` 已经接受的 IPv6 ULA。开关关闭时仍然只听 `DesktopProxyBind` 的那个地址，现有 `TestDesktopProxyBind` 语义不变。开关打开且 URL 已设置时，Linux 与 redroid 使用各自网关；URL 未设置则不绑匿名端口，不 `Fatalf`。URL 已设置而必须的监听失败才退出。`applyRedroidProxy` 在这一支改为读 `redroidProxyURL()`，开关关掉时该函数等于 `desktopProxy()`。`refreshRedroidProxiesOnce` 仍直接调用它。本支不改「何时写」：今天的 `connectRedroidADB` 仍会在返回前写代理，把这次写入移到四条之后是 PR 4。开关打开后，后来的打开若写代理，主机是 `br-redroid` 而不是 `br-maclaw`。这一支只换写入的主机，不搬容器，也不关旧监听。开关打开仍走 PR 1 的闸。面板在开关为 on 时改代理端口：拒绝，或先重绑两座网关再允许重建。`DesktopContainerIPs` 把 `maclaw-redroid-*` 记到主人的 `maclaw-desktop-*`。

### PR 3 — Linux 桌面和 workspace 的 argv 与重建条件

- 标题：`desktopd: place desktop and workspace containers on maclaw-desktops`
- 文件：`desktopd/service.go`（`runContainer`、`recreateReason`、`inspectFormat`、`parseInspect`）、`desktopd/workspace.go`、`desktopd/migration_test.go`、`desktopd/workspace_test.go`、`desktopd/desktopproxy_test.go`。
- 依赖：PR 2 的 `desktopProxy()` 替换结果。开关关闭时 `desktopProxy()` 与今天相同，所以本 PR 在开关关闭时不得追加 `--network` / `--cap-drop` / `--pids-limit` / sysctl，也不得调用 `lockBridgeVethSource`。
- 内容：开关打开时追加第 1 段的 Linux 参数和 `--pids-limit 4096`。两条网络原因在本 PR 互斥，不只留到 PR 5。开关不是 `on`：`recreateReason` 和 `ensureWorkspaceLocked` 保持今天的检查。只挂 `bridge` 的容器不重建，没有 `maclaw.desktop-proxy` 的 workspace 不 `rm`，不调用 `lockBridgeVethSource`，也不装 `raw PREROUTING`。pending 还没出现，锁失败不得发明 pending。开关为 `on`：原因是集合不是恰好 `{maclaw-desktops}`（不是「包含」），或代理标签不等于 `desktopProxy()`（`br-maclaw` 的网关）。空的 workspace 标签就是这个不符，新容器写入该标签，不写 `maclaw.tenant`。`ensureWorkspaceLocked` 在 `docker start` 之前做这次判断。开关在回退之后关掉：唯一新增的原因是仍在 `maclaw-desktops` 上（不在默认桥），不得同时给出 `not on maclaw-desktops`；已经只在默认桥上的不重建；空标签本身不 `rm`。三支测试：开关关闭且只有 `bridge`，网络原因为空且不 `rm` workspace；开关打开且集合是其它任何值，原因是 `not on maclaw-desktops`；开关关闭且只有 `maclaw-desktops`，原因是离开该桥，并且不同时是 `not on maclaw-desktops`。断言卷复制 argv 仍含 `--network none`（若该断言还没有，补在 `computer_ops_test.go`，只读现有字符串）。本 PR 不宣称 `--cap-drop NET_RAW` 挡住了 `IP_FREEBIND`。源地址锁的调用点只在开关为 `on` 时写在 `runContainer` 和 workspace 创建返回前，函数体在 PR 4；锁失败时 pending 留下（记账随 PR 5），ensure 仍可返回画面。不要在这一支里 chown。

### PR 4 — redroid 搬上网桥并同步锁 veth

- 标题：`desktopd: move redroid onto maclaw-redroid and lock veths`
- 文件：`corelib/desktop/redroid.go`、`corelib/desktop/redroid_test.go`、`desktopd/redroid.go`、`desktopd/redroid_test.go`、新 `desktopd/redroid_veth.go` 与测试。20 秒修补循环放在 `main.go` 旁边，不放进 `bootwatch.go` 的 `once`。
- 依赖：PR 1 的规则渲染，PR 2 的 `redroidProxyURL()`。源地址锁函数由本 PR 提供，PR 3 只在开关为 `on` 时，在 `runContainer` 和 workspace 创建返回前调用它。开关不是 `on` 时不调用，也不装 `raw PREROUTING`。两支一起评审时以调用真的接上为准，不要在 PR 3 里留一个「函数不存在则跳过」。
- 内容：`RedroidResolved.Network` 为空时 argv 与今天一致（现有 `TestRedroidRunArgs` 不改语义）。非空时追加 `--network` 和 IPv6 sysctl，不追加 `--pids-limit`、`--cap-drop`、`--userns`。`UsernsHost` 保持 false，留到 PR 6。`lockRedroidVeth` 在 `runRedroid` 返回前调用。本支把 `connectRedroidADB` 拆开：开机等待（connect 重试、`RedroidWaitBootADBArgs`、方向，预算 `RedroidFirstBootWait`）不再调用 `applyRedroidProxy`。开关关闭时，打开仍在这次等待之后写代理，主机经 `redroidProxyURL()` 等于 `desktopProxy()`。开关打开时，`docker start` 和已经在跑的两支在容器跑起来之后走与 PR 5 相同的一段：缺 `maclaw-redroid` 先 connect 再拆其它网；不论集合是否已经恰好都先 `lockRedroidVeth`。锁失败或集合不是恰好 `{maclaw-redroid}` 就返回，不做 adb，不写代理，名字留在 pending。正在跑且发布的 adb 映射陈旧时，`docker restart`（卷和 `/data` 不动）后再锁，然后才做任何 adb。然后开机等待。等待之前的 10 秒探测不得中止打开。等待之后才用 `RedroidADBConnectArgs`（10 秒、`redroidConnectOK`）评第三条。四条都成立才 `applyRedroidProxy`（PR 2 的 `redroidProxyURL()`）。四条失败不写代理。这一支不把 sweep 接上，但打开不得调用仍会在返回前写代理的旧函数，也不得把短探测放在开机等待之前当成失败。对不上唯一 veth 就返回错误，调用方留 pending，不把手机标成已搬完，也不写代理。`lockBridgeVethSource` 覆盖 `br-maclaw` 和 `br-redroid` 的 IPv4 源地址，Linux 的调用只在开关为 `on`；redroid 另外 `isolated on`、`learning off`、静态 FDB 和 ARP。20 秒循环只修补 dockerd 换过的 veth，不 `docker start` 停着的手机。不把 redroid 塞进 `bootWatcher.once`。`redroidRecreateReason` 不增加代理或网络原因。ARP 后端缺失的退出已经在 PR 1。生产上的伪造源验收不由本 PR 的 argv 测试代替。

### PR 5 — 串行 sweep、每次启动的旧监听、健康检查和回退

- 标题：`desktopd: sweep existing containers onto isolation bridges`
- 文件：新 `desktopd/isolation_sweep.go` 与测试、`desktopd/cmd/desktopd/main.go`（去掉 PR 1 的闸，改为真的调用 sweep，并启动 20 秒防火墙校验和循环）、`desktopd/http.go`（`GET /v1/health` 增加 `isolation`）、回退路径。
- 依赖：PR 3 和 PR 4。
- 内容：锁按键。桌面和 workspace 是 `withUserContext(tenant, owner)`（`tenant + "\x00" + user`），workspace 再进已有的 `workspaceGates`。每台 redroid 是 `withUserContext(tenant, BotDesktopUser(owner, bot))`，即 `owner + "::desk::" + bot`，不嵌在主人锁里。开关为 `on` 时，只重建正在跑、并且网络不是恰好 `{maclaw-desktops}` 或代理标签不等于 `desktopProxy()` 的桌面：`sweepRecreateRunningDesktop` 确认 `State.Running`，设未导出的 `sweepRunningRecreate`，再走 `createUnlocked` 整段，包括拆之前的 `installImage` 和 `rm` 之前的 `keepUserLayer`。`createUnlocked` 仅当 `spec.sweepRunningRecreate && current.Running` 时跳过同一次调用的 `create-recreate` 和 `create-run`。不给 spec 填 `human-wake`，不把 `EnforceWakeReason` 设成 false。停着的桌面不调用 `createUnlocked`，不进 pending。开关为 `on` 时，正在跑的 workspace 同样重建，不 commit。停着的在开关为 `on` 时留给 `ensureWorkspaceLocked`，在 `docker start` 之前按「不是恰好 `{maclaw-desktops}` 或代理标签不等于 `desktopProxy()`」判断，空标签算不符。开关关掉时，停着的只在仍挂 `maclaw-desktops` 时按「不在默认桥」重建，空标签不 `rm`，已经只在 `bridge` 上的不重建。redroid：停着的先 `network connect maclaw-redroid` 再 `network disconnect` 其它网，不 adb，不 `docker restart`。connect 失败则仍只在 `bridge` 上，不进 pending。正在跑的手机和 `openRedroidUnlocked` 的两支走同一段，使用 PR 4 拆开的开机等待，不调用仍会在返回前写代理的 `connectRedroidADB`。先 connect `maclaw-redroid`（若还没有）再 disconnect 其它网，然后 `lockRedroidVeth`，集合已经恰好也要锁。锁失败或集合不是恰好 `{maclaw-redroid}` 就返回，不做 adb，不写代理，名字留在 pending。正在跑且发布的 adb 映射陈旧时，在开机等待之前 `docker restart`（禁止 `rm`，卷和 `/data` 不动），再锁一次，然后才做任何 adb。停着的不因此重启。然后开机等待，上限 `RedroidFirstBootWait`。等待之前的 10 秒探测不得中止这一段。等待之后才评四条：恰好一座网、`docker port` 仍有 adb、10 秒 `RedroidADBConnectArgs` / `redroidConnectOK`（不是开机等待本身）、默认路由经过新网关。四条都成立才 `applyRedroidProxy`（`redroidProxyURL()`）。任一失败不写代理。veth 对不上的正在跑的手机留在 pending，不写代理。只锁上再写代理不能拿掉；双宿主留着。已经在 `maclaw-redroid` 上不是跳过第二次 sweep 的理由：映射陈旧仍要 restart，四条或代理没写上仍要再等、再探测、再写。开关关掉时，唯一新增的网络原因是仍在 `maclaw-desktops` 上（不在默认桥），不得同时给出 `not on maclaw-desktops`。已经只在默认桥上的桌面不重建，没有 `maclaw.desktop-proxy` 的 workspace 不 `rm`。这条互斥在 PR 3 写明，本支的 sweep 按当时的开关选用其中一条。回退同样只搬正在跑的，并使用同一个未导出字段。不调用 `lockBridgeVethSource`。回退的正在跑的手机用同一段的反向网络，不装 veth 锁：映射陈旧则先 `docker restart`，再开机等待，再评四条（第三条仍是 10 秒 `RedroidADBConnectArgs`），然后才 `applyRedroidProxy`。已经在默认桥上但四条或代理没写上的不跳过。停着的不重启。pending 是容器名集合。后来的唤醒做完一只就拿掉。手机的完成条件是 sweep 的四条加上 `redroidProxyURL()` 的写入，不是锁加上代理。sweep 结束以及每次集合变化：空则关旧监听，非空则保持或绑回。不写「搬迁已完成」文件。测试引用 PR 3 的三条互斥：开关关闭且只有 `bridge` 时网络原因为空且不 `rm` workspace；开关打开且集合是其它值时原因是 `not on maclaw-desktops`；开关关闭且只有 `maclaw-desktops` 时是离开该桥，并且不同时是 `not on maclaw-desktops`。另测：第二次 `Start` 仍有正在跑的容器在 `bridge` 上时，监听集合含旧地址；第二次 `Start` 且集合为空时关掉它；只有停着的桌面和手机时集合为空、旧监听关掉、没有 `docker start` 也没有对手机的 `docker restart`；`EnforceWakeReason` 打开且没有唤醒原因时，停着的桌面得到 `ErrWakeDenied`，正在跑的桌面经 `sweepRunningRecreate` 重建；停着且只在 `bridge` 上的手机，下次打开先 connect `maclaw-redroid` 再拆 `bridge`，不得因为 `docker port` 仍打印映射就 `docker restart`；集合已经恰好 `{maclaw-redroid}` 的打开仍然先锁；锁失败或集合不是恰好这一座时不做 adb、不写代理，名字留在 pending；刚 `docker start` 的手机，等待之前的 10 秒探测失败不中止打开；映射陈旧的正在跑的手机在 `RedroidFirstBootWait` 之前 `docker restart` 并再锁；等待之后的第三条是 10 秒 `RedroidADBConnectArgs`，四条失败不调用 `applyRedroidProxy`；已经在 `maclaw-redroid` 上但代理没写上的手机，第二次 sweep 不跳过，映射陈旧仍 restart，四条之后才写 `redroidProxyURL()`；双宿主在锁和代理之后 pending 仍大于 0，旧监听不关；四条和这次 `redroidProxyURL()` 写入都成立时，同一进程里 pending 变为 0 并关掉旧监听。`isolation` 对象含 `enabled`、`pending`、`rollback_pending`、`legacy_listener`。周期日志保留。不新增 Prometheus。失败的正在跑的容器留下名字，不 `Fatalf` 整个进程。这一支还启动 20 秒防火墙校验和循环，并去掉 PR 1 的闸。合并之后，生产才可以在维护窗口打开开关。

### PR 6 — 第 3 段用户命名空间（独立窗口，不跟第 1 段一起开）

- 标题：`desktopd: userns-remap for linux desktops, host userns for redroid`
- 文件：操作者能照着跑的步骤（dockerd 配置不在 Go 进程里自动改）、`RedroidResolved.UsernsHost`、卷快照与宿主机命名空间里的 chown 工具、`corelib/desktop` 测试。第 1 段的代码路径在这个 PR 之前没有 chown。
- 依赖：第 1 段已在生产打开并稳定。与 PR 5 没有编译期依赖。步骤没写成可执行的操作顺序之前不要开始。
- 内容：一次 dockerd 窗口，一个 `dockremap` 基址，不按 MaClaw 用户分段。重启 dockerd 之前：redroid argv 加上 `--userns=host`，就地重建并保留 `/data`；要迁的桌面和 workspace 先整卷复制，在宿主机命名空间（或 `--userns=host`）里做 `host_uid = file_uid + subuid_base`，每个 uid 一次，禁止 `chown -R <base>`，禁止用 remap 之后的 `resetModeVolumes` 容器再 chown 一次。同一个账号的桌面和 workspace 一起迁。还没迁的账号显式 `--userns=host`，或在同一窗口迁完。不 chown 状态镜像，不 chown redroid `/data`。默认 seccomp；若探测到允许嵌套 userns，加窄 seccomp，不加 `no-new-privileges`。回退是换回快照卷，不是在映射容器里做减法。不在日常重启里自动 chown。

### PR 7 — 第 4 段 redroid 降权（阻塞，先另写设计）

- 标题：`desktopd: drop redroid privileged mode on binderfs kernels`
- 状态：阻塞。本文不提供可实施的 argv 改动。
- 文件：等新设计列出设备之后才动 `corelib/desktop/redroid.go` 和 `desktopd/redroid.go`。
- 依赖：一份设备清单，外加宿主机内核 ≥ 5.4。清单至少包括 binderfs、ashmem、`androidboot.redroid_gpu_mode=guest` 实际打开的 GPU 节点，以及 `/dev/video100` 若它是宿主机节点。
- 内容：没有这份清单就不要改 `RedroidRunArgs`。内核低于 5.4 继续今天的 `--privileged`，不半降权。降权之后第 1 段的网络锁仍然留下，变成纵深，而不是唯一边界。不在这一支里重新引入虚拟机。
