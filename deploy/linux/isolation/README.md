# desktopd 用户间微隔离宿主机部署清单（第 1 阶段）

本目录只提供宿主机侧模板，不替代 `docs/desktopd-user-microisolation.md` 的安全边界说明。
隔离开关 `DESKTOPD_USER_ISOLATION` 缺省关闭；打开前必须在维护窗口里完成下面的核对。

## 前提（打开 `DESKTOPD_USER_ISOLATION=on` 之前）

1. 内核模块可加载：`iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter`。
2. `ebtables -t nat -L PREROUTING --Lx` 可读（ARP 锁规则写在 nat 表）。旧版 `ebtables -L` 只看
   filter 表，不能用来判断；内核缺少 `ebtable_nat` 时开关会拒绝启动。
3. 固定桥网段 `172.30.0.0/24`（网关 `172.30.0.1`，`maclaw-desktops`）与
   `172.31.0.0/24`（网关 `172.31.0.1`，`maclaw-redroid`）没有被其它 Docker 网络或宿主机路由占用。
4. 发布绑定 `DESKTOPD_PUBLISH_BIND` 为空或 IPv4 回环（`127.0.0.1`）。
5. nft 桥后端当前不会被自动创建：仅当宿主机已预先建好 `bridge maclaw prerouting` 链时才会被
   探测接受；否则必须有可用的 ebtables nat。
6. 第 1 阶段不是完整租户安全边界：内核 4.15 没有 binderfs，redroid 仍以 `--privileged` 运行；
   完整边界需要内核 >= 5.4、binderfs、redroid 降权与 userns-remap（见设计文档第 3、4 段）。

## 安装模板

- `modules-load.d-maclaw-isolation.conf` → `/etc/modules-load.d/maclaw-isolation.conf`
- `sysctl.d-99-maclaw-isolation.conf` → `/etc/sysctl.d/99-maclaw-isolation.conf`
- 可选 `maclaw-desktopd-isolation.conf.example` →
  `/etc/systemd/system/maclaw-desktopd.service.d/10-isolation.conf`
  （路径按 `DESKTOPD_DEPLOY_DIR` 调整），然后 `systemctl daemon-reload`

## 维护窗口步骤

```sh
# 1) 只读预检：不改防火墙、不建桥、不写 sysctl
desktopd -isolation-preflight

# 2) 如预检提示模块/表缺失，先应用运行期基线（脚本或 ExecStartPre 也会做）
desktopd -isolation-boot
iptables -t raw -S PREROUTING
ip6tables -t filter -S
ebtables -t nat -L PREROUTING --Lx

# 3) 再跑一次预检，全部 required 项为 ok
desktopd -isolation-preflight
```

预检通过后，在 `.env` 里设置 `DESKTOPD_USER_ISOLATION=on` 并重启
`maclaw-desktopd`。进程会同步创建/检查两座桥、写下挂到 `INPUT` / `DOCKER-USER` /
`raw PREROUTING` / `ip6tables` 的规则并启动三监听代理；随后在后台串行迁移正在运行的容器，
HTTP API 与 `GET /v1/health` 在迁移期间保持可用。健康对象里的 `isolation.phase` 表示
`off` / `migrating` / `ready`，`pending_detail` 给出仍在迁移的容器与原因，
`redroid_privileged` 与 `binderfs_ok` 明示第 1 阶段的风险。

旧监听（`172.17.0.1:<port>`）会一直保留到预填的 pending 集合清空。后台重试 worker 会对
仍 pending 的容器按退避重试；可用 `isolation-pending` 详情与日志确认没有卡住的容器。

## 回退

- 把 `DESKTOPD_USER_ISOLATION` 改回未设置/非 `on` 并重启 `maclaw-desktopd`：进程会把仍在
  隔离桥上的容器迁回默认 `bridge`，迁移完成后删除自有链/跳转与 ARP 规则；
  两座桥都不存在时也会检查并清理残留的自有链。
- 如需手工清理：先确认没有容器仍挂在 `maclaw-desktops` / `maclaw-redroid`，再删除桥。
  不要直接清空 `DOCKER-USER`（里面可能有 Docker 自己的规则）。

## 可选：真实内核集成检查

在一次性 Linux 特权主机/虚拟机上（不要在共享生产宿主上运行）：

```sh
MACLAW_ISOLATION_IT=1 sudo -E desktopd/scripts/isolation_kernel_it.sh
```

脚本会加载所需模块、验证 raw / ip6 filter / ebtables nat 表可写，并在临时 dummy 接口上
插入、查询、删除与生产同形的源地址锁和 ARP 锁规则，最后清理临时对象。

第 2 阶段（内核 >= 5.4、binderfs、redroid 降权、userns-remap）的前置只读报告：

```sh
desktopd/scripts/isolation_phase2_check.sh
```

该脚本只读检查内核版本、binderfs 挂载、`dockremap` 的 subuid/subgid 以及现有
redroid 的 `--privileged` 状态；第 2 阶段仍需要单独的 device manifest 设计与维护窗口。
