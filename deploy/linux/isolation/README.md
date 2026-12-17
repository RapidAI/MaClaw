# desktopd 用户间微隔离宿主机部署与 AI 运维清单（第 1 阶段）

本目录是宿主机参考模板与运维说明；**第 1 阶段的运行期依赖由 desktopd 自动维护**，正常启用、重启、对账不要求管理员手工复制模板、加载模块、创建 nft 表/链或执行 `-isolation-boot` / `-isolation-preflight`。安全边界说明见 `docs/desktopd-user-microisolation.md`。

隔离开关 `DESKTOPD_USER_ISOLATION` 缺省关闭。打开开关是唯一需要人工决定的动作（会触发正在运行容器的网络迁移，必须在维护窗口做）。

## desktopd 自动维护（不需要管理员/用户处理）

- **内核模块**：启用时对 `iptable_raw`、`ip6table_filter`、`ebtable_filter`、`ebtable_nat`、`br_netfilter` 自动 `modprobe`；20 秒对账每轮检查 `/sys/module/<name>`，缺失时自动重新加载。
- **sysctl**：启用时自动写 `net.bridge.bridge-nf-call-ip6tables=1` 与两座桥的 `net.ipv6.conf.<dev>.disable_ipv6=1`；对账每轮读 `/proc/sys`，漂移时自动重写。
- **重启持久化**：自动维护 `/etc/modules-load.d/maclaw-isolation.conf` 与 `/etc/sysctl.d/99-maclaw-isolation.conf`（仅内容变化时通过临时文件原子替换），机器重启由 systemd 自动加载；本目录的同名模板只是离线参考，不需要手工复制。
- **iptables / ip6tables / ebtables**：自动创建 `MACLAW-INPUT`、`MACLAW-ISOLATION`、`MACLAW-ISOLATION-RAW`、`MACLAW-ISOLATION6` 与各处跳转，首次启用先建 `MACLAW-ISOLATION6` 再插 IPv6 跳转；20 秒对账用 `iptables -C` 逐条检查、只补缺失链/跳转，并清理指向已消失 veth 的陈旧源地址锁与 ARP 规则。Docker 重启、`iptables-restore`、ufw 或重启机器拆掉的规则会被对账自动补回。
- **nft 桥后端**：`iptables-nft` 主机或没有可用 ebtables nat 时自动选 nft；desktopd 自动创建 `table bridge maclaw` 与 `chain prerouting`（`type filter hook prerouting priority 0; policy accept;`），对账时链丢失会自动重建；nft 创建失败自动回退 ebtables（两者都不可用才拒绝启用）。
- **固定桥与漂移修复**：自动创建 `maclaw-desktops`（`172.30.0.0/24` 网关 `172.30.0.1`）与 `maclaw-redroid`（`172.31.0.0/24` 网关 `172.31.0.1`）；启用/重启自检发现旧桥选项或网段/网关漂移时，自动断开其上的容器、删除旧桥并按固定参数重建（随后由启用流程的 sweep 把运行中的容器搬回，停着的容器在下次唤醒时接入/重建），不需要手工 `docker network rm`。
- **失败清理**：启用失败只回滚本次新建的桥与本次尝试的防火墙，不删除既有桥或 Docker 自有规则。

`desktopd -isolation-preflight` 与 `desktopd -isolation-boot` 仍保留为只读诊断/显式基线命令，但**不是启用前提**。

## 打开第 1 阶段（维护窗口，AI 工具可按序执行）

1. 只读确认发布绑定为 IPv4 回环（`DESKTOPD_PUBLISH_BIND` 为空或 `127.0.0.1`），并备份 `.env`、`docker ps -a`、`ip -4 route show`、`ip -4 addr show`。
2. 可选只读预检（不写入任何状态）：
   ```sh
   desktopd -isolation-preflight
   ```
   注意：只读预检不会 `modprobe`，也不会写 sysctl。在模块尚未加载的新主机上，`module:*` 项为 ok，但 `iptables:filter+raw` / `ip6tables:filter` / `arp-backend` / `sysctl:bridge-nf-call-ip6tables` 可能暂时为 FAIL；这是只读预检的预期限制，启用时 desktopd 会自动加载模块、写 sysctl 并验证（不需要先手工执行 `-isolation-boot`）。`module:*` 失败（内核模块文件缺失）、`subnet:isolation-bridges` 冲突或发布绑定非 IPv4 回环仍会真正阻止启用。nft 只要求 `nft list ruleset` 可用（表/链会自动创建）。
3. 在 `.env` 写入 `DESKTOPD_USER_ISOLATION=on`，重启 `maclaw-desktopd`。进程会同步完成模块/sysctl/持久化/建桥/规则/监听，然后在后台迁移正在运行的容器；HTTP API 与 `GET /v1/health` 在迁移期间保持可用。
4. 观察 `GET /v1/health`：`isolation.phase` 从 `migrating` 变为 `ready`，`pending` 降到 0，`redroid_privileged` / `binderfs_ok` 明示第 1 阶段风险。旧监听（`172.17.0.1:<port>`）在 pending 清空后自动关闭。
5. 不要手工执行 `iptables`、`ip6tables`、`ebtables`、`nft`、`modprobe` 或 `sysctl`；若发现缺失，等待下一轮 20 秒对账或看 desktopd 日志中的 `isolation kernel baseline` / `isolation reinstall` 错误。

## 回退

- 把 `DESKTOPD_USER_ISOLATION` 改回未设置/非 `on` 并重启 `maclaw-desktopd`：程序把仍在隔离桥上的运行中容器迁回默认 `bridge`，迁移完成后自动删除自有 iptables/ip6tables 链、跳转与 ARP 规则；两座桥都不存在时也会检查并清理残留自有链。desktopd 自建的 nft `table bridge maclaw` 空表链保留无害，下次启用会复用。
- 程序不需要管理员手工清空 `DOCKER-USER`（只删除自己插入的跳转，不动 Docker 规则），也不要求手工删除 `/etc/modules-load.d` / `/etc/sysctl.d` 下的自动维护文件（无隔离规则时它们不产生防火墙效果）。
- 回退完成且确认没有容器挂在隔离桥上后，如需移除网络对象可执行 `docker network rm maclaw-desktops maclaw-redroid`；不要在还有容器时删桥。

## 一次性特权 Linux 主机/VM 真实内核集成检查

真实内核验证不能由单测替代。在**一次性、非共享生产**的特权 Linux 主机/VM 上执行：

```sh
MACLAW_ISOLATION_IT=1 sudo -E desktopd/scripts/isolation_kernel_it.sh
```

脚本会加载所需模块、验证 raw / ip6 filter / ebtables nat 表可写、在临时 dummy 接口上插入/查询/删除与生产同形的源地址锁和 ARP 锁规则，并在 nft 存在时验证 bridge 表/链与 ARP 规则的自动创建形态；退出时清理临时对象。

## 第 2/3 阶段宿主机操作（程序不能自动完成的部分，供 AI 工具执行）

以下操作需要内核升级/重启、dockerd 配置变更或设备清单设计，无法由 desktopd 在运行中自动完成；按维护窗口执行。先运行只读前置报告：

```sh
desktopd/scripts/isolation_phase2_check.sh
```

### A. 内核 >= 5.4（Ubuntu 18.04 维护窗口）

1. 备份当前内核与启动项：`uname -r; dpkg -l 'linux-*' > /tmp/kernel-pkgs.before`。
2. 安装 HWE 内核：`apt-get update && apt-get install -y linux-generic-hwe-18.04`。
3. 重启：`reboot`，回连后确认 `uname -r` 主次版本 >= 5.4，`desktopd/scripts/isolation_phase2_check.sh` 的 kernel 项 PASS。
4. 回退：从 GRUB 选择旧内核启动；不要卸载旧内核直到新内核稳定运行一个维护周期。

### B. binderfs

内核 >= 5.0 且配置 `CONFIG_ANDROID_BINDERFS` 时，desktopd 在启动 redroid / 修复流程中会自动执行 `ensureBinderFS` 挂载 `/dev/binderfs`，不需要手工 mount；`isolation_phase2_check.sh` 的 binderfs 项应 PASS。若内核不支持 binderfs，redroid 保持 `--privileged`，不得半降权。

### C. userns-remap（第 3 段，独立维护窗口）

desktopd 已自动完成的部分：检测 `/etc/docker/daemon.json` 的 `userns-remap` 或环境变量 `DESKTOPD_REDROID_USERNS_HOST=on` 后，新建 redroid 自动携带 `--userns=host`（保留宿主设备与 `/data` 属主）。注意这是第 3 段的已知妥协：`--userns=host` 的 redroid 不受 dockerd userns-remap 约束（它仍是 `--privileged`），其边界要等 D 段去掉 `--privileged` 后才成立；Linux 桌面与 workspace 仍走映射。

AI 工具执行顺序（先读完 docs/desktopd-user-microisolation.md 第 3 段原则）：

1. 确认已满足 A、B 与 `isolation_phase2_check.sh` 全部 PASS；记录 `docker ps -a` 与卷清单。
2. 确保 `/etc/subuid` 与 `/etc/subgid` 只有一段 `dockremap:100000:65536`（覆盖容器 uid 0..65535）。
3. 在 `.env` 写入 `DESKTOPD_REDROID_USERNS_HOST=on` 并重启 desktopd，使之后新建的 redroid argv 带 `--userns=host`；逐台重建 redroid（保留 `/data` 卷、先停后重建），确认重建后的容器 `HostConfig.UsernsMode=host`。
4. 对每个要迁移的账号：停桌面与 workspace，整卷快照；在宿主机命名空间按 `host_uid = file_uid + 100000` 对每个 uid 做 chown（禁止 `chown -R 100000`，禁止在 remap 后的容器里再 chown）。
5. 在 `/etc/docker/daemon.json` 增加 `"userns-remap": "dockremap"`，在维护窗口重启 dockerd；确认 `docker info` 显示 userns 且 redroid 仍能启动、桌面挂卷属主正常。
6. 回退：停桌面，用卷快照换回宿主机 uid 布局，redroid 保持 `--userns=host`，移除 `userns-remap` 后重启 dockerd；不要在已映射容器里做减法 chown。

### D. redroid 去 `--privileged`（第 4 段，阻塞中）

当前 `RedroidRunArgs` 仍带 `--privileged`。去掉它需要一份实测设备清单（binderfs、ashmem、`androidboot.redroid_gpu_mode=guest` 实际打开的 GPU 节点、`/dev/video100` 若为宿主机节点）并在内核 >= 5.4 主机验证；在清单与实测完成前，AI 工具不得自动移除 `--privileged`。`isolation_phase2_check.sh` 只做只读报告。
