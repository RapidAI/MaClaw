# MaClaw Help 共享源码与文档

状态：已按本文落地。行为以 `AGENTS.md` 里「联机帮助镜像」一节为准。

## 1. 要改成什么样

每个 Hub 租户仍有自己的数字员工 `maclaw-help`（自己的 MaClawSrv 用户、实例、知识库）。源码和文档在一台 MaClawSrv 上只检出一份，这台机器上的全部帮助员工读这一份；知识库仍在各自租户内维护。

全局管理员有唯一的「联机帮助」tab（取代原来的「帮助源码」tab），维护共享的帮助员工配置（开关、说明、头像、服务组）以及源码/文档仓库地址、分支、令牌和同步。源码与文档仓库默认地址和分支显示并保存在这一页。租户管理员的「联机帮助」tab 只保留本租户 `maclaw-help` 员工自己的知识库界面。MaClawSrv 连接与服务器状态属于各租户自己的系统设置，不在全局页出现。

帮助员工回答前，宿主先查共享文档。文档没有可用命中时，再查共享源码。两边都没有就明说没找到。

## 2. 现在为什么是 N 份

启用在线帮助时，Hub 为该租户在 MaClawSrv 上建帮助用户和实例，把两棵 git 树放到这个实例自己的运行目录：

```
{DataRoot}/tenants/{srv租户}/users/{help用户}/instances/{实例}/
  help-sync.json
  help-source/
  help-docs/
```

调度按 Hub 租户拆开（`RunHelpSync`、`helpTenantRunLock`）。管理页 `onlinehelp` 只给租户管理员。开户（`adminTenantCreateHandler`）不创建这个员工。

文件工具的相对路径默认进 `help-source/`。文档要模型自己写 `help-docs/` 前缀。`onlineHelpFixedRoot` 拒绝逃出实例目录的符号链接，所以不能靠在每个实例旁边放链接来共享。

`Instance.DataDir` 是 `userDataRoot`，即 `{DataRoot}/tenants/.../users/.../data`，不是服务器数据根。帮助回合里的 `req.DataDir` 也是这个用户目录。共享树若放在 `DataDir` 或 `RuntimeDir` 下面，每个帮助用户仍各有一份。

## 3. 一份树放在哪

锚点是 `Service.DataRoot()`，由 MaClawSrv 进程在启动时设给帮助运行时。不写进实例 metadata，避免数据根搬家后路径过期，也避免把服务器路径带到租户导出里。

```
{DataRoot}/help-shared/
  current.json              指向这一代；源码和文档各有一个修订
  secrets/                  令牌、askpass。工具读不到
  git/                      对象库。工具读不到
  generations/<rev>/
    help-docs/
    help-source/
    docs.db                 这一代文档的索引
```

`current.json` 在换上之前，索引已经建完。读者在回合开头读一次指针，整轮钉住那一代。同步写新的一代，再把指针用临时文件加改名换掉。上一代留到没有回合再拿着它，然后删除。

源码同步失败不撤回已发布的文档代，文档失败也不撤回源码代。

`replaceHelpDir` 会把线上目录改名为 `.bak` 再换上新树。多租户同时在读时，Windows 上有文件开着就会失败，两步改名之间路径还是空的。共享树不用这个函数换线上目录。

一台 MaClawSrv 一份树。Hub 按 MaClawSrv 的 base URL 去重后下发同一份仓库配置。十个租户指向同一台服务器，只推一次调度。两台服务器各有一份相同内容的检出，因为阅读发生在跑员工的那台机器上。现网是一台 maclawsrv。

## 4. 文档索引

文档索引用 SQLite FTS5，但查询串不能直接丢给默认的 `unicode61`。`unicode61` 把一整句中文当成一个 token，问「开机声音怎么关」对不上正文里的「开机声音」。知识库已经用 `segmentTextForFTS` 写入（gse 词加连续脚本的 2 字、3 字组），用 `buildFTSQuerySegmented` 查询。帮助文档索引走同一套，两边的 n-gram 约定保持一致。

每个文档块存两列：

- 原文，用来摘录和做证据核对，也用来回答时引用。
- 分词后的文本，只给 FTS。

收录 `help-docs` 里的 Markdown、纯文本和去掉标记的 HTML。按标题切块，引用带上路径和标题。图片和其它二进制不进索引。

「可用命中」是：问句里的实词片段在原文块里都出现。只沾到一个二字组不算。二字组重叠太多，把它当成找到了，源码检索就永远不会发生。知识库里同一条尺子是命中之后还要核对实体片段确实在结果里。

索引文件属于那一代。指针翻转前读者仍用上一代的库，不会打开一个正在写的库。回合只读打开。

本租户知识库仍在帮助用户自己的库里，不把共享文档导入每个租户的知识库。那样会把同一份正文再复制 N 遍。

## 5. 先文档，后源码

帮助员工不是 bot，`RunContentRetrievalStep` 不会跑到它。宿主在模型开口前做一次检索，结果作为本轮的一条工具消息交回去。系统提示词整段对话是钉住的，正文不写进提示词。

1. 用分词查询查这一代的文档索引。
2. 没有可用命中时，用问句里的实词片段在 `help-source/` 里检索。整句丢给 ripgrep 同样对不上源码里的短标识。只搜文本文件，限制条数和耗时。源码不整库建全文索引。
3. 文档和源码都没有，工具消息写明两边都没找到。

本租户知识库照常查，和文档一起交给模型。知识库命中不算文档已经回答。文档没有可用命中时，源码检索照样发生。

文件工具的相对路径默认落在这一代的 `help-docs/`。读源码要写 `help-source/`。`secrets/`、`git/` 和 `.git` 不是可读根。是否已发布看 `current.json`，不再靠镜像目录里有没有 `.git`。`onlineHelpMirrorPublished` 今天就是去 stat 镜像里的 `.git`，落地时改掉，否则对象库移出可读树之后会被当成还没发布。

## 6. 谁配置，何时挂上员工

全局管理员页（`adminGlobalOnlyTabs` 不限制 `onlinehelp`，所有全局/租户管理员都可见同名 tab）填写在线帮助开关、说明、头像、服务组，以及源码仓库、文档仓库、分支、令牌和立即同步。源码与文档仓库默认地址和分支在这页预填并保存在不带 `tenant:` 前缀的 `system_settings` 里；全局配置保存时下发到每个租户的 `online-help` 记录和员工行。MaClawSrv 连接配置和每台服务器状态仍由各租户自己的系统设置维护，全局页不展示、不探测。

租户页的 `onlinehelp` 只保留本租户 `maclaw-help` 员工的知识库界面（列表、添加文本、上传文件、删除、知识库迁移提示），调用租户域的知识库接口，不读写共享仓库配置，也不展示全局开关或同步按钮。

共享同步是一条后台循环，大约每 24 小时一次，和租户无关。全局管理员保存仓库地址时武装它。立即同步也是这一条。已经在跑就不再开第二次。

开户要做的是挂上这个租户自己的数字员工，让它读共享树。这里不 clone。

挂接不能只写在建租户那一下。`GateOnlineHelp` 要求该租户已经保存了自己的 MaClawSrv 地址和密钥，刚建出来的租户经常还没有。同一套挂接在三个时机调用，缺连接就跳过：

- 建租户成功之后
- 该租户第一次保存 MaClawSrv 地址时
- Hub 上一条对账，找「有连接、还没有帮助员工」的租户

MaClawSrv 连不上时租户仍然创建成功。停用某个租户只拒绝它的帮助对话，不解除共享调度，也不删 `help-shared`。

## 7. 切换

先把共享代发布出来，员工改为读 `current.json`，再卸掉按租户的定时器。实例目录里的旧 `help-source` 和 `help-docs` 在共享代可读之后清掉。过渡期旧的按租户调度接口只读，返回这份共享状态。

MaClawSrv 的新调度是一条：`/api/v1/admin/help-source/shared`。进程启动只武装这一条。

## 8. 落地时要改的点

- `onlineHelpMirrorRoot` / `onlineHelpDocsRoot` 改为解析钉住的那一代，根是 `DataRoot()/help-shared`，不是 `RuntimeDir`，也不是 `Instance.DataDir`。
- `onlineHelpFixedRoot` 只放行这两个可读根。
- 文档索引用 `segmentTextForFTS` 和 `buildFTSQuerySegmented`。可用命中要在原文里对上实词片段。
- 帮助回合自己的宿主检索，结果走工具消息。
- 同步发布用代目录加 `current.json`，不用 `replaceHelpDir` 换线上目录。
- 开户和对账只调用挂员工。`PutHelpSchedule` 不再按 Hub 租户各写一份 git 地址。
- `AGENTS.md`「联机帮助镜像」一节在路径切过去的同一改动里改写。在那之前它描述的是按租户检出。
