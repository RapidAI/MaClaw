# Hub / HubCenter 界面风格统一与极简专业化改进设计方案（v4 终审定稿版）

> **日期**：2026-12-31（v2 深度代码 Review 修订）  
> **设计目标**：对标参考图（极简纯白专业控制台风格）—— **简洁、清晰、明了、风格统一**  
> **覆盖范围**：`hub/web/*` 与 `hubcenter/web/*` 全量 Web 界面（优先核心 Admin 控制台，随后推进开发者中心、市场、门户与工具子页）

---

## 一、深度代码 Review 发现与 v1→v2 关键设计修订

在对 `hub/web/*`、`hubcenter/web/*`、Go 静态路由注册以及现有自动化契约测试进行逐行 Review 后，发现以下 **4 项关键工程事实**，并据此对初版方案进行了架构级修订：

| 编号 | 深度 Review 发现的代码事实 | v1 初版偏差 | v2 修订后的最优设计 |
|---|---|---|---|
| **R1** | **可折叠 `.nav-group` 与 `Ctrl+K` 侧栏搜索两边均已完整实现**：Hub（`professional.css:1285-1331`、`admin-ui.js:550-830`）与 HubCenter（`admin-responsive.css:493-539`、`admin-core.js:890-1051`）均已内置 `.nav-group` / `.nav-group-label` / `.is-collapsed` / `.is-force-open` / `.nav-group-filter-miss`、`localStorage` 记忆与移动端抽屉；且 HubCenter 有 5 个功能模块（`latex-template-admin.js`、`notification-admin.js`、`problem-reports-tab.js`、`user-management.js`、`user-rankings-tab.js`）会动态向 `.nav-group[data-nav-group]` 注入菜单按钮。 | 误以为缺少折叠能力，计划重写侧栏折叠 JS。 | **零重写折叠引擎**：完全复用既有折叠、搜索与抽屉状态机，保留 `data-nav-group` 动态注入契约，仅做极简视觉轻量化改造（去 `<small>` 副标题、去 32px 图标方框与左侧蓝条、改为单行 36px 浅灰选中态）。 |
| **R2** | **HubCenter Go 路由与静态契约测试强绑定 `/pro-ui.css`**：`hubcenter/internal/httpapi/static.go:158-177` 仅注册 `GET /pro-ui.css` 与 `/i18n/lang.js`；`admin_page_static_test.go` 强制断言加载顺序 `pro-ui.css < admin-shell.css < admin-responsive.css`、禁止内联 `<style>`/`style=`/`style.cssText`、禁止在 `.item-title`/`h3::after`/`h3::before`/`.head h3` 等选择器使用 `background:` 简写（`assertNoBackgroundShorthand`）；`static_test.go` 校验全站子页引用 `/pro-ui.css`。 | 拟新建 `/shared/console-ui.css` 并调整加载顺序，会直接击穿现有 Go 路由与多条测试契约。 | **复用 `/pro-ui.css` 作为双端唯一共享基座**：直接将 `hubcenter/web/pro-ui.css` 升级为极简设计系统基座（遵守 `background-color:` 规范），并在 `hub/internal/httpapi/router.go` 镜像注册 `GET /pro-ui.css`（指向 `hub/web/pro-ui.css`），通过校验脚本保证双端 `pro-ui.css` 逐字节同源。 |
| **R3** | **CSS 级联失控的真正根因**：Hub `index.html`（L20–75）残留 55 行压缩内联旧粉红样式（含 L60 `#e95f73`、L73 `#fff0f2`），逼迫 `professional.css`（206KB）堆砌 `!important`；HubCenter `pro-ui.css` 排在最前却写满 `!important`（如 `min-width:44px !important`、`white-space:nowrap !important`），导致 `admin-shell.css:648` 与 `admin-responsive.css:211,234` 出现真实布局故障。 | 仅笼统提出“减少 `!important`”，未给出不破坏加载顺序的解耦路径。 | **正序清源、零 `!important` 基座**：`pro-ui.css` 只定义 `:root` Token 与干净的基础原语（禁止对 `button`/`.item`/`input` 加 `!important`）；彻底剥离 `hub/web/admin/index.html` 内联旧粉红视觉规则与 `admin-shell.css` 旧粉红 `:root`，在不反转加载顺序的前提下从根源消除样式互咬。 |
| **R4** | **既有单测与部署同步红线**：Hub 存在 `validate-admin-modules.js`（校验 ASCII-only、脚本顺序、懒加载模块与导出符号）、`check-admin.ps1`、`tenant-login-brand.test.js`（强依赖 `.brand-mark` / `.brand-mark-logo`）、`notification-nav.test.js`，以及 `build/deploy/stage/hub/web/admin/index.html` 同步要求。 | 验证清单偏概括，缺少对 `check-admin.ps1`、`admin_page_static_test.go` 与租户 Logo 契约的精确约束。 | 将上述全部 Go/Node 测试与同步路径纳入强制验收门禁，并确保顶栏改造 100% 兼容 `.brand-mark` / `.admin-side-toggle` / `.admin-side-expand-btn` 既有 DOM 契约。 |

---


---

## 一点五、第二轮深度代码 Review（v3 → v4 关键排雷与架构定稿）

针对 v3 布局方案，进一步逐行核查了 `hub/web/admin/index.html`（L253–420）、`hubcenter/web/admin/index.html`（L1–105）、`hub/web/admin/validate-admin-modules.js`（L201–360）及 `hubcenter/web/admin/assets/js/admin-core.js`（L870–1000），排除了 **4 处极易在落地时引发测试失败或布局回归的隐藏雷区**，并将方案定稿为 **v4**：

### 排雷 1：`validate-admin-modules.js:223-230` 强校验 DOM 源码顺序，严禁把 `.brand` 搬出 `.side`
- **代码铁证**：`validate-admin-modules.js` L223–230 校验 `currentTenantChip` 必须位于 `class="topbar"` 与 `class="admin-chip"` 之间，且若 `brandIndex < navIndex` 则 `chipIndex` 绝不能出现在 `brandIndex` 与 `navIndex` 之间。若按 v3 原设想在 `#appView` 顶部新建 `<header class="app-topbar">` 并把 `.brand` 与 `.topbar` 同时搬入其中，将直接触发 `brandIndex < chipIndex < navIndex`，导致校验失败；同时也会让 `admin-ui.js:584` 的 `document.querySelector('.side .brand')` 失效。
- **v4 最优解（零 DOM 搬迁、像素级 54px 全宽通栏）**：
  - **不改动 `#appView`、`.side`、`.brand`、`.main`、`.top` 的任何父子 DOM 层级！**
  - 将 `.side > .brand` 改造为 **54px 高纯白齐平顶条**（`height: 54px; padding: 0 14px; border-bottom: 1px solid #ECEEF2;`；隐藏 `.brand-copy .mini` 与 `<p>`，仅展示 28px Logo + 单行品牌名 + 现有 `.admin-side-toggle`）。
  - 将 `.main > .top` 改造为 **54px 高纯白吸顶通栏**（`position: sticky; top: 0; height: 54px; margin: 0; border-radius: 0; border: 0; border-bottom: 1px solid #ECEEF2; background: #ffffff; box-shadow: none;`），与左侧 `.side > .brand` 在 54px 高度上严丝合缝对齐，视觉上与参考图完全一致（参考图左上 Logo 与右上工具栏正是由一条 54px 横贯细线统一）。
  - `.main > .top` 左侧仅显示轻量当前定位（折叠侧栏时自动显示 `.admin-side-expand-btn`），右侧保留 `.topbar`（语言、租户、通知、账户、退出）；**真正的 20px 页面大标题、单行描述与页面主操作按钮由每个 `section.panel > .head` 直接承担**（零重复页头、零 DOM 删除、100% 通过 `validate-admin-modules.js`、`tenant-login-brand.test.js` 与 `admin_page_static_test.go`）。

### 排雷 2：全局 `.metrics` 收敛必须使用直接子选择器 `.main > .metrics`
- **代码铁证**：Hub（`index.html:336`）与 HubCenter（`index.html:53`）的全局指标条是 `.main` 的直接子元素，但业务 Tab 内部（如 `#tab-computemarket .metrics`、`#tab-usagestats .metrics`）也复用了 `.metrics` 类名。
- **v4 最优解**：仅通过纯 CSS 隐藏非概览页的全局顶条，绝不误伤业务 Tab 内部指标卡，且无需改动 JS：
  ```css
  .main > .metrics { display: none; }
  .main[data-active-tab="overview"] > .metrics,
  .main:has(#tab-overview.active) > .metrics { display: grid; }
  ```

### 排雷 3：`section.panel` 去外盒后，区分「页面级 `section.panel > .head`」与「卡片内 `.item > .head`」
- **代码铁证**：`hubcenter/web/admin/index.html` 中既有页面级 `section.panel > .head`（如 L54–61），也有嵌套在卡片内部的 `.item > .head.meta-spaced`（如 L200、L240）。
- **v4 最优解**：严格用直接子选择器区分层级——`section.panel > .head` 渲染为无底框 20px 页面主标题区（`margin-bottom: 16px; border-bottom: 0; padding: 0;`）；`.item > .head` 渲染为卡片内 15px 区块头（`padding-bottom: 12px; border-bottom: 1px solid #F1F2F5;`），杜绝选择器误伤。

### 排雷 4：Hub 弹窗内联 `style="..."` 与 HubCenter 零内联红线的差异化处理
- **代码铁证**：Hub `index.html` L93–180 的 4 个模态框与 `#setupGate` 带有内联 `style="..."`；而 HubCenter `admin_page_static_test.go:356-364` 严禁 HTML/JS 出现任何 `style=` 或 `style.cssText`。
- **v4 最优解**：Hub 侧保留功能性尺寸约束或平滑迁移为 `professional.css` 语义类，清除色彩/圆角内联冲突；HubCenter 侧 100% 纯外链 CSS class 实现，绝不引入任何内联样式。

## 二、现状根因诊断（视觉与架构双视角）

### 2.1 架构级痛点
1. **三层旧主题叠补丁**：旧粉红主题（`#ef6a7c` / `#fff0f2` / `#fff8f7`）→ 旧蓝灰主题（`#2563eb` + 投影 + 玻璃拟态）→ 局部页面临时补丁（如 `skillmarket/user/index.html` L77–86 连续叠 4 段 `/* Softer text hierarchy */`）层层覆盖，维护成本极高。
2. **双端 Token 命名分裂**：`hub/web/*`（12 HTML + 7 CSS）与 `hubcenter/web/*`（11 HTML + 2 CSS）混用 `--primary` / `--brand` / `--blue` / `--ink` / `--text`，圆角横跨 `6px` 到 `28px`，跨系统跳转割裂感明显。

### 2.2 对比参考图的 6 大视觉差距
1. **壳层过重、首屏效率低**：缺少 54px 纯白顶部通栏；主内容区顶部叠加了磨砂玻璃悬浮 `.top` 卡片、`.page-kicker` 胶囊、40–56px 装饰图标盒与全页常驻 `.metrics` 卡片条，真实业务操作区被压低 150px+。
2. **侧栏视觉噪音大**：宽 268–288px，单条高 44–60px，堆砌 32px 圆角图标盒 + 2 行 `<small>` 副标题 + 左侧 3px 蓝色竖条 + 蓝色阴影激活态；参考图为 **224px 纯白侧栏 + 折叠分组头（图标 + 组名 + `^/v`）+ 36px 极简单行子项 + 浅灰圆角激活底（`#F4F5F7`）**。
3. **装饰元素泛滥**：高饱和蓝色主按钮、卡片 `box-shadow`、`hover: translateY(-2px)` 跳动、卡片顶/左彩条（`#llmProviderConfigSection` 粉红左边框、`.sm-section::before`）、标题前圆点（`item-title::before`）与 32px 标题图标盒（`head h3::before`）。
4. **表格与操作列不够利落**：列表普遍卡片堆叠、表头大写拉宽字距、操作列塞满文字按钮、空态风格不统一；参考图为 **浅灰圆角表头条（`#F7F8FA`）+ 极细行分隔线（`#F1F2F5`）+ 单色线性图标操作 + 居中淡灰空态**。
5. **提示横幅、开关与禁用引导缺失规范**：裸 checkbox 与杂乱 `.hint` 框并存；参考图统一使用 **浅冰蓝单行信息横幅（`#F3F6FD` + `ⓘ`）**、**卡片右侧垂直分隔说明栏**、**胶囊 Toggle Switch** 与 **全宽浅灰锁定提示条**。
6. **KPI 卡片层级冗余**：每个指标独立白卡带边框阴影；参考图归拢在一个标准白底细框区块内，单个指标为 **无边框浅灰圆角内嵌块（`#F7F8FA`）+ `tabular-nums` 等宽数字**。

---

## 三、目标设计系统规范（对标参考图）

核心美学原则：**纯白画布、1px 极细冷灰线框、浅灰功能分区、冷静纯黑胶囊主按钮、零多余阴影与彩条装饰、信息一目了然**。

### 3.1 唯一权威 Design Tokens（写入双端同源 `pro-ui.css`）

```css
:root {
  /* 1. 画布与表面层级 */
  --ui-bg: #ffffff;               /* 页面与主画布纯白底 */
  --ui-bg-subtle: #fafafa;        /* 登录页/次级辅底 */
  --ui-surface: #ffffff;          /* 卡片、弹窗、输入框白底 */
  --ui-surface-muted: #f7f8fa;    /* 表头条、KPI 内嵌块、锁定提示条、日志底 */
  --ui-surface-active: #f4f5f7;   /* 侧栏激活项、分段器外壳 */
  --ui-surface-hover: #f9fafb;    /* 表格行与菜单项悬停底 */

  /* 2. 边框与分割线 */
  --ui-border: #eceef2;           /* 常规分割线、卡片边框、顶栏/侧栏边线 */
  --ui-border-strong: #d8dde6;    /* 输入框悬停、次级按钮边框 */
  --ui-border-subtle: #f1f2f5;    /* 表格行间极细分隔线 */

  /* 3. 文字色阶（纯白底均满足 WCAG AA） */
  --ui-text: #111827;             /* 标题、主数据、激活态菜单 */
  --ui-text-secondary: #374151;   /* 正文、表头、次级按钮文字 */
  --ui-text-muted: #6b7280;       /* 页面副标题、表单提示、次要信息 */
  --ui-text-faint: #9ca3af;       /* 占位符、空态文字、禁用文字 */

  /* 4. 主操作色（参考图核心特征：冷静纯黑） */
  --ui-accent: #111827;           /* 主按钮、开启态 Switch、选中控件 */
  --ui-accent-hover: #1f2937;     /* 主按钮悬停 */
  --ui-accent-text: #ffffff;      /* 主按钮文字 */

  /* 5. 语义状态色（低饱和、克制使用） */
  --ui-info-bg: #f3f6fd;
  --ui-info-border: #e3ebfc;
  --ui-info-text: #2f5fd0;
  --ui-ok-bg: #eefbf3;
  --ui-ok-border: #cdeed9;
  --ui-ok-text: #15803d;
  --ui-warn-bg: #fff8eb;
  --ui-warn-border: #f5dfb3;
  --ui-warn-text: #b45309;
  --ui-danger-bg: #fef2f2;
  --ui-danger-border: #fecaca;
  --ui-danger-text: #dc2626;

  /* 6. 阴影（卡片默认零阴影，仅浮层保留轻阴影） */
  --ui-shadow-none: none;
  --ui-shadow-popover: 0 8px 24px rgba(17, 24, 39, 0.08);
  --ui-shadow-modal: 0 20px 50px rgba(17, 24, 39, 0.14);

  /* 7. 圆角体系 */
  --ui-radius-sm: 6px;            /* 标签、徽章、小图标按钮 */
  --ui-radius-md: 8px;            /* 输入框、菜单项、表头条、KPI 块、信息横幅 */
  --ui-radius-lg: 12px;           /* 区块卡片、弹窗 */
  --ui-radius-pill: 9999px;       /* 黑色主按钮、状态胶囊、Toggle Switch */

  /* 8. 字体与布局尺度 */
  --ui-font-sans: -apple-system, BlinkMacSystemFont, "Segoe UI Variable Text", "Segoe UI", "PingFang SC", "Microsoft YaHei UI", sans-serif;
  --ui-font-mono: ui-monospace, "SF Mono", Consolas, Menlo, monospace;
  --ui-topbar-h: 54px;
  --ui-sidebar-w: 224px;
  --ui-control-h: 36px;
  --ui-control-h-sm: 30px;

  /* 9. 兼容别名（平滑承接既有业务样式变量，避免未迁移区域变色） */
  --bg: var(--ui-bg);
  --panel: var(--ui-surface);
  --surface: var(--ui-surface);
  --ink: var(--ui-text);
  --text: var(--ui-text);
  --muted: var(--ui-text-muted);
  --line: var(--ui-border);
  --line-strong: var(--ui-border-strong);
  --primary: var(--ui-accent);
  --primary-strong: var(--ui-accent-hover);
  --accent: var(--ui-accent);
  --accent-soft: var(--ui-surface-active);
  --accent-line: var(--ui-border-strong);
}
```

### 3.2 视觉“减法清单”（明确清除的历史噪音）
- 清除全部粉红主题色值（`#ef6a7c`、`#e8566a`、`#e95f73`、`#fff0f2`、`#fff8f7`、`#f26476`）。
- 清除常规卡片、面板、KPI、表格的 `box-shadow` 与 `hover: translateY(-1px/-2px)` 跳动。
- 清除主内容顶部的磨砂玻璃悬浮外框（`.top` 的 `backdrop-filter` / `border-radius:14px` / `box-shadow`）、`.page-kicker` 大写英文胶囊与 40–56px 标题图标盒。
- 清除标题前装饰圆点（`item-title::before`）、卡片顶/左侧彩条（`#llmProviderConfigSection` 粉红左边框等）与底边渐变装饰线。
- 清除左侧导航项中的 `<small>` 副标题、32px 圆角图标方框与左侧蓝色竖条（`::before`）。
- 清除非必要的 `text-transform: uppercase` + 宽 `letter-spacing`。

> **契约兼容说明**：针对 HubCenter `TestAdminFeatureIcons` 对 `[data-icon]` 与 `.head h3` 的 CSS 断言，所有涉及 `.item-title` / `h3::before` / `h3::after` / `.head h3` / `button[data-icon]::before` 的规则一律使用 `background-color:` 而非 `background:` 简写，且在视觉上将不必要的装饰图标收敛为极简克制态（或按需同步更新 `TestAdminFeatureIcons` 中的旧蓝色字面量断言）。

---


---

## 三点五、界面布局深度重构设计（从“盒子套盒子”到参考图扁平空间架构）

结合对 `hub/web/admin/index.html` 与 `hubcenter/web/admin/index.html` 实际 DOM 结构的逐行排查，当前界面显得拥挤、杂乱的核心根因不仅是配色，而是 **4 处结构性布局缺陷**。本次改造同步实施 **4 层布局重构**：

### 1. 破除“三层盒子套盒子”——去外层 `.panel` 壳，建立「最多 2 层容器」铁律
- **现状痛点**：当前每个 Tab（`<section id="tab-xxx" class="panel card">`）本身是一个带边框/圆角/阴影/20px 内边距的大白盒；内部又嵌套 `.sm-section` / `.item` / `.stage-card`（第 2 层白盒），里面再套 `.sm-config-card` / `.item` / `.row`（第 3–4 层带框盒），视觉边框密集如俄罗斯套娃。
- **重构方案（直接对标参考图）**：
  - **第 0 层（纯白画布）**：`.main` 与 `section.panel` **去掉外边框、圆角、阴影与多余背景**，让 `section.panel` 成为透明布局容器（`background: transparent; border: 0; padding: 0; box-shadow: none;`）。
  - **第 1 层（平级区块卡片）**：页面中的各个业务模块（如开关条、密钥区、KPI 区、明细表、配置表单）作为**平级卡片**垂直排布，统一 `border: 1px solid #ECEEF2; border-radius: 12px; padding: 20px 24px; gap: 16px`。
  - **第 2 层（无框内部分区）**：卡片内部**禁止再嵌套白底带框 `.item`**，仅允许使用 3 种轻量手段分区：① `1px solid #F1F2F5` 水平/垂直细分割线；② `#F7F8FA` 无边框浅灰内嵌块（KPI、锁定占位条、表头）；③ 标准留白间距（`16px` / `20px`）。

### 2. 消除“双页头 + 夹心指标条”——壳层职责彻底分离（首屏释放 150px+）
- **现状痛点**：
  1. 应用级控件（语言/租户/账户/退出）挤在 `.main > .top` 悬浮磨砂卡片里；
  2. `.main > .top` 已经显示了一遍页面主标题 + 副标题，紧接着下面 `section.panel > .head` 又重复显示了一遍几乎相同的 `h3` 标题 + `.desc`；
  3. 两者中间还常驻一条全局 `.metrics` 四列卡片，导致非概览 Tab 刚打开就损失 150–200px 有效可视高度。
- **重构方案**：
  - **应用级顶栏（全局唯一，54px 固定）**：只放品牌 Logo、侧栏折叠开关、文档/首页链接、租户简标、语言切换、通知铃铛、账户/退出。
  - **页面级标题栏（每页唯一，无外框）**：保留无框纯白页头（`20px` 标题 + `13px` 单行描述，右侧仅放页面级主操作按钮），**隐藏或折叠 `section.panel` 顶部与页头重复的冗余 `.head` 标题**（仅保留其右侧业务操作按钮并提升至页头或工具栏，不删 DOM ID，零破坏 i18n/JS 绑定）。
  - **全局 `.metrics` 仅在 `overview` Tab 显示**，其他 20+ 业务 Tab 首屏直达核心内容。

### 3. 统一 4 套标准页面版式（收敛 39+ 业务 Tab 的杂乱排布）

| 版式 | 对标参考图 / 典型页面 | 标准纵向与栅格骨架 |
|---|---|---|
| **版式 A：标准列表管理页** | 对标图一（API Keys）<br>Hub：邀请码、卡密、设备、用户治理、通知<br>HubCenter：Hubs、路由、兑换卡、公告 | ① 无框页头（左标题+简述，右黑色胶囊主按钮）<br>② 可选单行浅蓝提示条（`#F3F6FD`）<br>③ 独立轻量筛选工具栏（左搜索/状态筛选，右次级动作；**不再把搜索框硬塞进页头**）<br>④ 浅灰圆角表头 + 极细行分隔线表格 + 底部简洁分页（多分类列表则垂直分段展示，如个人/企业密钥） |
| **版式 B：配置 + 状态 + 用量/日志复合页** | 对标图二（AGH API）<br>Hub：模型服务、用量统计、集群、系统设置<br>HubCenter：HA 高可用、LLM 服务、TokenBank、系统设置 | ① 无框页头 + 单行浅蓝信息横幅<br>② **独立开关卡片**（左标题说明，右胶囊 Toggle Switch）<br>③ **左右分栏主卡**（`grid-template-columns: minmax(0, 1.8fr) minmax(240px, 1fr)`，右栏 `1px` 竖线分隔放说明/校验状态；未启用时左栏显示全宽浅灰锁定占位条）<br>④ **KPI 统计卡片**（卡片头右放时间/范围筛选，内嵌 3–4 列无框浅灰指标块）<br>⑤ **日志/明细卡片**（卡片头右放导出 CSV/刷新，主体为表格或居中淡灰空态） |
| **版式 C：主从分栏 / 左树右表页** | Hub：安全与组织架构（`security`）、数字资产 ACL、云端工作区、IM 通道<br>HubCenter：安全策略、行业管理 | ① 无框页头<br>② 两列工作区（`grid-template-columns: 280px minmax(0, 1fr); gap: 16px`）：左侧为纯白细框目录/组织树（`#F4F5F7` 选中态），右侧为选中项详情与成员/规则表格，彻底取消 3 层嵌套 |
| **版式 D：多子域分段 + 卡片网格页** | Hub：能力市场、卡密商店管理<br>HubCenter：SkillMarket、PetStore、ExpertMarket、ComputeMarket | ① 无框页头<br>② 极简二级导航栏（浅灰底分段器或 `2px` 黑底线 Tab，替换当前零散的 `btn-ghost` 按钮排）<br>③ 筛选工具栏（搜索 + 状态下拉 + 刷新独立成行，不与页头挤在一起）<br>④ 等高响应式卡片网格（`repeat(auto-fill, minmax(300px, 1fr)); gap: 16px`），卡片内统一「顶部标题状态 / 中部 2 行摘要 / 底部左元信息右操作」 |

### 4. 表单微布局与 4 级响应式断点规范
- **表单 3 段式统一**：
  - 表单卡片内部采用固定 **2 列栅格**（`grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px 20px`，长文本框/提示条跨满 `grid-column: 1 / -1`），Label 统一置于输入框上方（`margin-bottom: 6px; font-size: 12.5px; font-weight: 500; color: #374151;`），操作栏统一右对齐置于卡片底部（次按钮在左，黑色胶囊主按钮在右）。
- **工具栏与页头解耦**：
  - 解决类似 `tab-expertmarket` 中下拉框 + 搜索框 + 3 个按钮全挤在 `.head .actions` 导致挤压换行的问题：页头右侧最多保留 **2 个动作按钮**，所有搜索、筛选、状态下拉统一落入紧邻其下的 `.ui-toolbar` 独立行（左筛选、右辅助操作，支持自然换行）。
- **4 级响应式断点**：
  - `>= 1440px`：完整双栏（224px 侧栏 + 居中/左对齐 `max-width: 1200px` 主画布），KPI 3–4 列，表单 2 列，卡片网格 3–4 列。
  - `1024px – 1439px`：224px 侧栏（可手动一键收起为 0），主画布 `padding: 20px 24px`，KPI 3 列，卡片网格 2–3 列。
  - `768px – 1023px`：侧栏自动切换为抽屉模式（顶栏左侧展开按钮触发 `admin-drawer-open`），主从分栏降维为上下堆叠，KPI 2 列，表单 2 列。
  - `< 768px`：全宽单列布局（`padding: 16px`），页头主按钮自动下沉全宽或左对齐，表单与 KPI 降为 1 列，宽表格（如 9 列数字员工表）保持容器内平滑横向滚动。


### 5. 每个功能区控件位置、布局、风格与「功能零破坏」映射规范

为确保改造 **100% 不影响任何既有功能、事件绑定、i18n 文案与单测契约**，所有功能区遵循 **「DOM ID / `data-*` / `onclick` / JS 逻辑全量保留，优先通过 CSS Grid/Flex 布局与组件样式重构位置与观感」** 原则：

| 功能区 | 控件位置重构（前 → 后） | 布局与视觉风格 | 功能零破坏保障 |
|---|---|---|---|
| **1. 顶部全局通栏（Topbar）** | **前**：品牌在左侧栏顶部，语言/租户/通知/账户挤在主区悬浮 `.top` 右侧。<br>**后**：统一收口到顶部 54px 全宽纯白通栏——左侧「Logo + 品牌名 + 侧栏折叠开关」，右侧「文档/首页 + 租户简标 + 算力告警 + 语言切换 + 竖线 + 通知铃铛 + 账户/退出」。 | 纯白底 + `1px solid #ECEEF2` 底线，零阴影；控件单行垂直居中对齐，`gap: 10px`。 | 保留 `.brand-mark` / `.brand-mark-logo`、`#langSwitch`、`tenant-chip`、`admin-chip`、通知铃铛及退出按钮的原有 ID 与 `onclick`，通过 `tenant-login-brand.test.js` 与 `notification-nav.test.js`。 |
| **2. 左侧导航区（Sidebar）** | **前**：宽 268–288px，带大图标盒与两行副标题。<br>**后**：宽 224px 位于顶栏下方；顶部保留轻量 `Ctrl+K` 搜索框，下方按 `.nav-group` 手风琴分组（分组头左图标+组名+右 `^/v`，子项单行左缩进对齐）。 | 纯白底 + 右侧 `1px` 细线；子项 `34–36px` 单行无副标题，选中态 `#F4F5F7` 圆角底 + `#111827` 深字。 | 100% 复用现有 `.nav-group` / `.is-collapsed` / `.is-force-open` / `data-nav-group` 动态注入与 `Ctrl+K` 过滤逻辑，不改任何 `data-tab`。 |
| **3. 页面标题区（Page Header）** | **前**：`.main > .top` 与 `section.panel > .head` 双重重复，且 `.head .actions` 塞满搜索框与多个按钮。<br>**后**：唯一无框页头——左侧 `20px` 标题 + 单行 `13px` 灰字说明；右侧最多放 1–2 个页面级动作（主按钮纯黑胶囊 + 次按钮白底细框）。 | 直接铺在纯白主画布顶部，去外框与磨砂阴影；与下方内容间距 `16px`。 | 不删除原 `.head` DOM 节点，仅通过 CSS 隐藏重复标题文案并将业务操作按钮平稳排布，保证 `applyI18n()` 与各 Tab 初始化脚本查找 ID 零报错。 |
| **4. 筛选与搜索工具栏（Toolbar）** | **前**：搜索框、状态下拉、刷新/导出按钮混在 `.head` 或表单区，窄屏易错位换行。<br>**后**：独立成行位于列表/表格正上方——左侧「搜索框 + 状态/时间下拉」，右侧「刷新 / 导出 CSV / 批量操作」。 | `display: flex; flex-wrap: wrap; justify-content: space-between; gap: 10px;`；控件统一 `36px` 高、`8px` 圆角、`1px solid #E5E7EB`。 | 保留所有 `input`/`select` 的 `id`、`oninput`、`onchange`、`onkeydown`（回车搜索）及按钮绑定。 |
| **5. 信息提示与告警区（Banner）** | **前**：`.hint` / `.sm-status` / 虚线粉框散落各处，风格不统一。<br>**后**：统一位于页头正下方或对应卡片顶部，单行横向铺满。 | 浅冰蓝 `#F3F6FD` 底 + `#2F5FD0` 文案 + 前置 `ⓘ`（成功/告警/错误按对应低饱和语义色）。 | 保留 `#smPurchaseStatus`、`#petAdminStatus` 等 `aria-live="polite"` 动态状态容器 ID，JS 写入文本自动套用新样式。 |
| **6. 核心配置与开关区（Settings / Toggle）** | **前**：复选框、输入框、说明文字、保存按钮混排在多层嵌套 `.item` 里。<br>**后**：① 主启停开关独立成「左说明 + 右胶囊 Switch」单行卡；② 表单卡内部固定 2 列栅格（Label 居上、长文本跨满 2 列）、底部右对齐「次按钮 + 黑色胶囊保存按钮」；③ 关联说明放右侧 `1px` 竖线分隔栏。 | 白底 `1px solid #ECEEF2`、`12px` 圆角、零阴影；卡片内不再套带框白卡片。 | 保持全部表单控件 `id`、`name`、`type`、`value` 与提交函数不变；Toggle Switch 采用纯 CSS 增强既有 `input[type="checkbox"]` 或无侵入包装，表单读取 `.checked` 零变化。 |
| **7. KPI 统计区（Metrics）** | **前**：全局 4 列 `.metrics` 常驻所有页面顶部，且每张卡带边框阴影。<br>**后**：全局 `.metrics` 仅在 `overview` 显示；业务 Tab 内统计归拢在白底细框区块内（卡片头右放时间筛选，内部 3–4 列并排浅灰内嵌块）。 | 内部单个指标块 `#F7F8FA` 无边框、`8px` 圆角、上 `12px` 灰标签、下 `22px` 粗体 `tabular-nums` 等宽数字。 | 保留所有 `#cmProviderCount`、`#metric*` 数值节点 ID，数据轮询与渲染逻辑零改动。 |
| **8. 数据表格与列表区（Table / List）** | **前**：卡片堆叠感重、表头全大写、操作列挤满文字按钮、空态不统一。<br>**后**：外层白底细框卡片（卡片头左标题、右导出/刷新）→ 浅灰圆角表头条（`#F7F8FA`）→ 纯白细分隔线数据行（右对齐轻量操作按钮/单色图标）→ 底部「左分页统计 + 右翻页按钮」；无数据时居中淡灰图标空态。 | 宽表支持容器内 `overflow-x: auto` 平滑横滚，ID/密钥/时间列统一等宽字体，行悬停 `#FAFAFB`。 | 保留 `.list` / `.row` / `.pager` 及所有分页按钮 `id` 与 `onclick`；JS 动态渲染的列表行通过 CSS 统一接管风格，无需重写列表渲染逻辑。 |
| **9. 弹窗与抽屉区（Modal / Dialog）** | **前**：圆角 18px、厚重阴影、内部工具栏与按钮尺寸不一。<br>**后**：居中纯白弹窗（`12px` 圆角、`1px` 细框、柔和遮罩），固定三段式：顶部「标题 + 右上角 `×`」→ 中部可滚内容区（搜索栏独立一行）→ 底部「左统计/提示 + 右取消/黑色确认按钮」。 | 统一按钮高度 `34–36px`，遮罩 `rgba(17,24,39,.35)`，保留 `z-index: 20000` 校验契约。 | 严格保留 `admin-ui.js` 对 `admin-ui-dialog-overlay`、`DIALOG_Z_INDEX (20000)`、`confirmDialog`、`promptDialog`、`bindModalOverlayDismiss` 的所有导出与单测契约。 |

## 四、壳层与核心组件改造详细设计

### 4.1 顶栏 + 侧栏 + 主内容区（全宽通栏 Shell 重构）

将 `.app` 升级为参考图同款的 **「全宽 54px 顶部通栏 + 下方 224px 侧栏 + 主画布」** 布局，同时 100% 兼容既有 JS 增强钩子：

```text
+-------------------------------------------------------------------------+
| [Logo] MaClaw Hub  [侧栏折叠]     文档  首页  [租户]  EN/中/МН | 🔔  [头像 账户] |  <- 54px 纯白通栏 (1px 底线)
+--------------------+----------------------------------------------------+
| [快速搜索 Ctrl+K]  | 页面标题 (20px)                     [+ 主操作按钮]  |
|                    | 单行简洁页面说明 (13px 灰字)                         |
| ⚙ 设置          ^  |                                                    |
|   概览             | ⓘ 浅冰蓝单行信息提示横幅（可选）                     |
|   系统设置         |                                                    |
|                    | +------------------------------------------------+ |
| ◈ 开发者服务    ^  | | 区块卡片 (纯白, 1px #ECEEF2, 12px 圆角, 无阴影) | |
|   [API 密钥]       | |   浅灰内嵌 KPI 块 / 浅灰圆角表头条 / 细线数据行  | |
|   模型服务         | +------------------------------------------------+ |
+--------------------+----------------------------------------------------+
     224px 纯白侧栏                     纯白主画布 (max-width: 1200px)
```

- **顶部通栏（`.app-topbar` / 复用现有顶栏控件）**：
  - 高度 `54px`，纯白底，`border-bottom: 1px solid var(--ui-border)`，`position: sticky; top: 0; z-index: 40`。
  - **左侧**：复用现有 `.brand` 与 `.brand-mark` / `.brand-mark-logo`（尺寸收敛为 `28px × 28px`，保持 `object-fit: contain`，完整兼容 `tenant-login-brand.test.js`），右侧紧邻放置侧栏收起/展开按钮（复用 `.admin-side-toggle` 逻辑，窄屏 `<=960px` 自动切换为抽屉开关）。
  - **右侧**：轻量文字链接（文档/首页，无边框）+ 租户简标（仅 Hub 租户态显示，白底细框单行胶囊）+ 算力告警轻量胶囊（仅异常时显示）+ 极简语言切换（`EN / 中文 / МН`）+ `1px` 竖向分割线 + 通知铃铛按钮（带未读红点）+ 紧凑账户区（圆形浅灰首字母头像 + 用户名/角色 + 退出按钮）。
- **左侧可折叠导航（复用现有 `.nav-group` 机制）**：
  - 宽度 `224px`，纯白底，`border-right: 1px solid var(--ui-border)`，桌面折叠态 `admin-sidebar-collapsed` 收起为 `0`（通过顶栏按钮展开），移动端 `<=960px` 复用现有 `admin-drawer-open` 抽屉 + 半透明遮罩。
  - **保留 `Ctrl+K` 侧栏快捷搜索**：样式轻量化为 `32px` 浅灰底 `#F7F8FA`、无边框（聚焦显细框）、极简 `Ctrl+K` 灰标。
  - **一级分组头（`.nav-group-label`）**：`height: 36px`，`padding: 0 10px`，`font-size: 13px`，`font-weight: 600`，`color: #111827`，去全大写与宽字距；左侧配 `15px` 单色线性图标，右侧保留现有 CSS 旋转箭头 `::after`（展开向上 `^` / 收起向下 `v`）。
  - **二级菜单项（`.nav button[data-tab]`）**：
    - `min-height: 34px`（原 44–54px），`padding: 0 10px 0 32px`（单行文字与一级组名左对齐），`border-radius: 8px`。
    - 隐藏 `.nav-icon` 方框与 `<small>` 副标题，去除 `::before` 左侧蓝色竖条。
    - 默认透明底 `#4B5563`；悬停 `#F9FAFB` 底 `#111827`；激活态 `#F4F5F7` 底 `#111827` + `font-weight: 600`（无边框、无蓝底、无投影）。
  - **动态注入 Tab 保护**：HubCenter 的 5 个运行时动态注入菜单脚本继续向 `.nav-group[data-nav-group]` 写入 `button[data-tab]`，自动命中上述极简单行规则。
- **主内容区与页面头部（`.main`）**：
  - 纯白画布，`padding: 24px 36px 48px`，内容最大宽度 `1200px`。
  - 页面标题栏（复用 `.top`）：去除悬浮外框与阴影，直接以 `20px / font-weight: 600 / #111827` 标题 + `13px / #6B7280` 单行简介呈现，右侧最多 1 个黑色胶囊主按钮 + 次级线框按钮。
  - **全局 `.metrics` 顶条收敛**：概览指标条仅在 `overview` Tab 展示，其余 20+ 业务 Tab 不再被全局指标卡挤压首屏。

### 4.2 核心组件视觉标准
1. **单行信息横幅（`.ui-banner` / `.hint`）**：`background-color: #F3F6FD; color: #2F5FD0; border: 1px solid #E3EBFC; border-radius: 8px; padding: 10px 14px; font-size: 13px;`，前置 `ⓘ` 图标。
2. **区块卡片（`.panel` / `.item` / `.stage-card`）**：`background-color: #FFFFFF; border: 1px solid #ECEEF2; border-radius: 12px; padding: 20px 24px; box-shadow: none;`，卡片间距 `16px`。支持双栏卡片右侧说明区（`border-left: 1px solid #ECEEF2; padding-left: 20px;`）。
3. **KPI 内嵌指标块（`.metric`）**：位于白底细框区块内，3–4 列网格，`background-color: #F7F8FA; border: 0; border-radius: 8px; padding: 16px 20px;`；标签 `12px #6B7280`，数值 `22px #111827 font-weight: 700 tabular-nums`。
4. **数据表格与空态**：
   - 表头：`background-color: #F7F8FA; border-radius: 8px; padding: 11px 16px; font-size: 12.5px; font-weight: 600; color: #374151;`（去除全大写与宽字距）。
   - 行：纯白底、`border-bottom: 1px solid #F1F2F5`、`padding: 13px 16px`、悬停 `#FAFAFB`。密钥/ID/时间列用 `var(--ui-font-mono)` + `tabular-nums`。
   - 行内操作：优先 `28px × 28px` 透明底单色线性图标按钮（复制/编辑/删除，带 `title` 与 `aria-label`），悬停浅灰圆角底，删除悬停显红。
   - 空态：居中 `padding: 44px 16px`，`38px` 淡灰线性图标 `#D1D5DB` + `13px #9CA3AF` 单行文案。
5. **按钮、输入框、Switch、Subtabs 与弹窗**：
   - `.btn-primary`：**纯黑胶囊**（`background-color: #111827; color: #FFFFFF; border-radius: 9999px; height: 36px; padding: 0 18px; font-size: 13px; font-weight: 500;`），悬停 `#1F2937`，无阴影无位移。
   - `.btn-secondary` / `.btn-ghost`：白底 + `1px solid #E5E7EB`，圆角 `8px`（工具栏）或 `9999px`（与主按钮并排），文字 `#374151`。
   - `.btn-danger`：白底/极淡红底 + `#FECACA` 细框 + `#DC2626` 文字。
   - 输入框 / 下拉框：`height: 36px; border: 1px solid #E5E7EB; border-radius: 8px;`，聚焦态 `border-color: #111827; box-shadow: 0 0 0 2px rgba(17,24,39,.08);`。
   - Toggle Switch：统一为 `36px × 20px` 胶囊开关（关 `#D1D5DB`，开 `#111827`，白滑块）。
   - 二级 Subtabs：浅灰底分段器（`#F4F5F7` 外壳 + 纯白选中块）或底部 `2px solid #111827` 极简下划线 Tab。
   - 弹窗与 Toast：纯白 `12px` 圆角、`1px solid #ECEEF2`、遮罩 `rgba(17,24,39,.35)`；Toast 改为白底细框轻阴影卡片 + 语义色图标。

### 4.3 高密度业务场景专项适配（避免“极简后信息装不下”）

| 高密度场景 | 涉及模块 | 极简风格适配策略 |
|---|---|---|
| **组织树 + ACL 权限面板** | Hub `security-tab`、`digital-assets-tab`、`cloud-workspace-tab` | 保持左右双栏结构；左树纯白细框 + `#F4F5F7` 选中行 + 紧凑 `28px` 行高；右区表单/列表用浅灰表头与线框小按钮。 |
| **模型服务 / TokenBank 多子 Tab** | Hub `llm-service-tabs`、HubCenter `llm-service` / `token-bank` | 二级 Tab 改为极简底线/浅灰分段器；移除 `#llmProviderConfigSection` 粉红左边框渐变，改为标准白底细框卡片 + 浅冰蓝诊断提示条。 |
| **宽表格 & 控制台日志** | Hub `virtualemployees`（9 列）、`failurelogs`、`console`；HubCenter `failurelogs` / `console` | 宽表外层加 `overflow-x: auto` 平滑横滚与吸顶表头；`.console` 日志区统一改为 `#F7F8FA` 浅灰底 + `#1F2937` 等宽字 + `1px solid #ECEEF2`，移除旧暖灰渐变。 |
| **市场 / 商店卡片网格** | `skillmarket`、`petstore`、`expertmarket`、`card_store`、`compute-store` | 统一白底 `1px solid #ECEEF2`、零默认阴影、悬停边框微深至 `#D1D5DB`（去掉 `translateY(-2px)` 跳动），购买/安装 CTA 统一黑色胶囊。 |
| **登录页（含多租户下拉）** | Hub & HubCenter 登录视图 | 去掉粉红渐变 Hero 与厚重阴影；改为居中双栏/单栏极简登录卡（左栏 `#FAFAFB` 简介，右栏纯白表单 + 黑色胶囊登录按钮）；保留 `tenant-login-select` 自定义下拉与租户 Logo 预览，仅将选中态 `#fff0f2` 改为 `#F4F5F7`。 |

---

## 五、统一共享样式架构与防漂移机制

```text
Layer 1：双端逐字节同源的共享设计基座（严格 ASCII-only，零通用 !important）
  ├── hub/web/pro-ui.css          （在 hub/internal/httpapi/router.go 注册 GET /pro-ui.css）
  └── hubcenter/web/pro-ui.css    （复用 hubcenter/internal/httpapi/static.go 既有 GET /pro-ui.css）
      ├─ :root Design Tokens + 兼容别名
      ├─ Reset & Typography
      ├─ Minimalist Shell Primitives (Topbar / Sidebar / PageHeader)
      └─ Core Components (Card / KPI / Table / EmptyState / Button / Input / Switch / Banner / Badge / Modal / Toast)

Layer 2：应用级布局与业务 Tab 专属样式（引用 --ui-* Token，不再重定义基础色阶）
  ├── Hub Admin：      /pro-ui.css → /admin/professional.css（清理 index.html L20-75 旧粉红内联样式）
  └── HubCenter Admin：/pro-ui.css → /admin/assets/css/admin-shell.css → /admin/assets/css/admin-responsive.css
                       （保持 TestAdminPageStylesheetOrder 合法顺序；清理 shell 旧粉红与 responsive 旧蓝 !important）

Layer 3：面向用户/开发者的附属子页
  └── 全部通过 <link rel="stylesheet" href="/pro-ui.css?v=..."> 接入同一份基座，清理各页重复补丁
```

**自动化防漂移守卫（新增 `scripts/check-hub-ui-consistency.mjs`）**：
1. 断言 `hub/web/pro-ui.css` 与 `hubcenter/web/pro-ui.css` **逐字节一致**。
2. 断言 `hub/web/pro-ui.css`、`hub/web/admin/index.html`、`hub/web/admin/professional.css` **严格 ASCII-only**。
3. 断言 Admin 核心样式文件中不再出现历史旧粉红色值（`#ef6a7c`、`#e8566a`、`#e95f73`、`#fff0f2`、`#fff8f7`、`#f26476`）。
4. 断言 `pro-ui.css` 中对 `.item-title` / `h3::before` / `h3::after` / `.head h3` 等选择器不使用 `background:` 简写（与 `admin_page_static_test.go` 同频）。

---

## 六、分阶段实施路线

### Phase 0：共享设计基座与路由/守卫建设
- 重写 `hubcenter/web/pro-ui.css` 为极简白底黑胶囊设计基座（严格 ASCII-only、无通用 `!important`、遵守 `background-color:` 规范），并同步一份至 `hub/web/pro-ui.css`。
- 在 `hub/internal/httpapi/router.go` 注册 `GET /pro-ui.css`（与 HubCenter `static.go` 对称，带 `Content-Type: text/css; charset=utf-8` 与 `X-Content-Type-Options: nosniff`）。
- 新增 `scripts/check-hub-ui-consistency.mjs` 校验脚本。

### Phase 1：Hub Admin 核心控制台焕新
- `hub/web/admin/index.html`：引入 `/pro-ui.css`；剥离 L20–75 历史粉红内联 `<style>`；将壳层调整为「54px 顶栏 + 224px 侧栏 + 主画布」结构，完整保留全部 `id`、`data-tab`、`data-i18n`、`.brand-mark`、`onclick` 与 ASCII-only 约束。
- `hub/web/admin/professional.css`：对齐 `--ui-*` Token，清除蓝色重阴影、装饰彩条与侧栏图标方框/副标题，统一表格、KPI、按钮、表单、Switch、弹窗与登录页。
- `hub/web/admin/admin-ui.js`：适配顶栏折叠按钮挂载点（复用现有 `admin-sidebar-collapsed` 与 `admin-drawer-open` 状态机），并让全局 `.metrics` 仅在 `overview` Tab 显示。
- 同步更新 `build/deploy/stage/hub/web/admin/index.html` 及对应静态文件。

### Phase 2：HubCenter Admin 核心控制台焕新
- `hubcenter/web/admin/index.html`：保持 `pro-ui.css` → `admin-shell.css` → `admin-responsive.css` 加载顺序，严禁任何内联 `<style>` / `style=`；升级壳层为与 Hub Admin 完全一致的 54px 顶栏 + 224px 侧栏结构，保留 `.nav-group[data-nav-group]` 动态注入钩子。
- `hubcenter/web/admin/assets/css/admin-shell.css` & `admin-responsive.css`：彻底剥离旧粉红 `:root`、28px 圆角、玻璃拟态与 `#2563eb !important` 覆盖，全面收敛到 `--ui-*` Token；保持 `background-color:` 规范。
- `hubcenter/web/admin/assets/js/admin-core.js`：适配顶栏折叠按钮挂载点，概览指标卡仅在 `overview` 显示（零 `style.cssText`）。
- 同步更新 `hubcenter/internal/httpapi/admin_page_static_test.go` 中受样式版本/颜色更新影响的静态字面量断言（如 query 版本号与旧 `#2563eb` 检查）。

### Phase 3：附属用户/开发者页面分批统一
- **第一批（高频工作台与市场/交易页）**：
  - HubCenter：`developer/index.html`、`developer/docs/index.html`、`skillmarket/user/index.html`（清理 4 段重复 `Softer text hierarchy`）、`skillmarket/index.html`、`expertmarket/index.html`、`petstore/index.html`、`skillhub/index.html`、`compute-store/index.html` & `professional.css`。
  - Hub：`card_store/`、`approval_workflow/`、`bind/`、`connector/`、`get-credits/`、`user-ranking/`（全部接入 `/pro-ui.css` 并收敛为统一白底细线黑胶囊风格）。
- **第二批（门户首页、帮助文档与 MBot）**：
  - `hub/web/home/index.html`、`hubcenter/web/home/index.html`（保留首页表现力，同步收敛为纯白画布 + 细线卡片 + 黑色胶囊主 CTA）。
  - `knowledge_shares/`、`maclaw-app-manual/`、`pet-pack-help/`、`hubcenter/web/gossip/`。
  - `hub/web/mbot/mbot.css`（对齐基础中性色、边框与按钮风格，完整保留 MBot 聊天布局与暗色模式 `:root[data-theme="dark"]`）。

### Phase 4：自动化校验、同步与多端走查
- **必跑自动化门禁**：
  1. `node hub/web/admin/validate-admin-modules.js`
  2. `powershell -ExecutionPolicy Bypass -File hub/web/admin/check-admin.ps1`
  3. `node hub/web/admin/notification-nav.test.js` & `node hub/web/admin/tenant-login-brand.test.js`（及 `hub/web/admin/*.test.js`）
  4. `cd hubcenter && go test ./internal/httpapi/...`
  5. `node scripts/check-hub-ui-consistency.mjs`
- **多端与三语走查**：1920px / 1440px / 1280px / 768px / 390px 断点，以及 `zh` / `en` / `mn` 三语切换下无折行、无溢出、抽屉与折叠状态正常。

---

## 七、兼容红线与最终验收清单

- [ ] **视觉零割裂**：Hub Admin 与 HubCenter Admin 首屏、顶栏、侧栏、按钮、表格、KPI、卡片、弹窗观感完全一致，对标参考图的极简纯白专业质感。
- [ ] **壳层清爽**：54px 纯白全宽顶栏 + 224px 可折叠纯白侧栏（复用既有折叠与 `Ctrl+K` 搜索，单行 34–36px 子项 + `#F4F5F7` 选中态，无副标题与图标盒）。
- [ ] **组件克制**：主按钮纯黑胶囊（`#111827`, `9999px`），常规卡片零阴影 `1px solid #ECEEF2`，KPI 浅灰内嵌块，表格浅灰圆角表头条 + 极细行分隔线 + 居中淡灰空态。
- [ ] **工程洁净**：双端共享同源 `/pro-ui.css`，旧粉红主题与跨文件 `!important` 冲突彻底清除，Hub 严格 ASCII-only，HubCenter 严格无内联 `style=`/`style.cssText`。
- [ ] **全量测试通过**：`check-admin.ps1`、`validate-admin-modules.js`、Hub JS 单测、HubCenter `go test ./internal/httpapi/...` 与一致性守卫脚本全部绿灯，且 `build/deploy/stage` 同步完成。