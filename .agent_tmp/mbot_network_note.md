
## MBot 出网路由：两级设置、回退链与 per-bot 路由的现实边界 (2026-12-06)

- 两级设置：账号默认（该账号所有 MBot 共用）与每个 MBot 覆盖。词表在 `corelib/desktop/network.go`
  （`default`/`direct`/`smart`/`proxy`/`custom`/`relay`）；解析顺序 *bot 覆盖 → 账号 → 租户默认 → 内置 smart*。
- 降级链由 Hub 编排、desktopd 执行：链首是所选路由，其后依次是账号、租户默认、内置默认；
  create/session 也带同一组字段（`fallback_routes` 数组），desktopd 按顺序试，
  **relay 连不上（人没运行 / grant 过期）或 custom 代理服务器不可达**才换下一条，
  **目标站本身不可达不换路由**（502 视为目标失败）。
- 读路径不铸 relay 凭据：`pool.RouteChain` 不带凭据，只有推送路径 `NetworkChain` 铸造，
  否则轮询 GUI 会每次轮询铸一份 24h grant。
- **每个 MBot 的独立路由目前无法生效**（设计边界，不是 bug）：desktopd 的出口按**源 IP** 判定容器
  （`containerForIP`），而隔离 bot 的显示跑在**账号自己的容器**里（同一个源 IP），redroid 容器也被
  `redroidOwnerDesktop` 归到账号的容器键 —— 按 `owner::desk::bot` 推下去的路由会变成"死条目"
  （写进 `proxy_modes.json`，但没有任何容器的 IP 映射到它）。
- 因此 desktopd **主动拒绝**这类路由：`POST /v1/desktops/proxy-mode` 对带 bot 段的 user_id 返回
  `{"applied":false,"reason":"shared_container"}` 且**不存储**；create/session 同理跳过。
  Hub 把这个回答原样带到 GUI（`applied=false` + `reason`），GUI 用本地化文案说明
  "这个 MBot 的流量跟账号一起出去"，不再谎称已生效。
- 账号级路由不受影响：它推给**账号自己的容器**，账号下的所有 bot（共享桌面 / 隔离 bot / redroid）
  都从那个容器出网，所以账号默认对全账号生效。
- 要真正做到 per-bot 出口，必须给 bot **独立的网络身份**（独立 IP / netns，或独立代理入口 +
  supervisor 按 display 注入代理），只改查表键无效。
- 租户默认改动后，Hub 会把新链推给**能点名的账号**（`rec.ProxyModes` 的键、user 级 assignment、
  server 的 owner），并发推送（上限 `tenantRouteRepushLimit` = 32），管理端响应返回 `reapplied`；
  点不到名的账号（部门/全局 assignment 覆盖）保留旧链，下一次 desktop session 重建时生效。
