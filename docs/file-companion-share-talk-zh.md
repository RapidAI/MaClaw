# 伴读分享文档的成员交流

状态：已实现（2026-12-12）

一份已经分享出去的文档上，能看到它的人可以互相发短消息。交流不叫模型，不新开连接，也不进系统通知。现有的两条通道保持原样：

- **讨论**是读者的批注。主持人审核后，由主持人这台机器上的伴读 Agent 回答，再写回批注。
- **主持人对话稿**是 `POST /api/mobile/documents/shares/{token}/chat` 上的整包记录，只有当前主持人能写。

一句闲聊写进讨论会占用主持人的模型额度（每分享每小时约 12 次），写进对话稿会整包覆盖主持人的伴读记录。每条交流也不发 `companion_share` 那类通知，否则一次发言会给每个成员推一条系统通知。

## 不变量

1. **发一条交流不增加 `companionDocShares.seq`，也不增加 `remote_seq`。** 桌面端 `fileCompanionShareRefreshQuiet` 用这两个数判断这轮能不能停。`seq` 变了、而 `chat_revision` 和 `marks_revision` 都没变时，今天的桌面端会拉整份分享清单。讨论 watcher 的 `pollFileCompanionShareDiscussionsQuiet` 先看 `seq`。因此交流不调用 `scheduleCompanionSharePersistLocked`，那个函数会把 `seq` 加一。
2. **交流不进分享索引。** `cloneCompanionShareIndexLocked` 会把每份分享的批注都拷一遍再整表落盘。一条闲聊不值得付这笔。索引里不放正文、不放 `TalkRevision`、也不放 `TalkPath`。路径由 token 决定。
3. **`talk_revision` 不写入跨 Hub 的 `stampHash`。** 本 Hub 的对端快照把 `chat_revision` 算进 `remote_seq`（`companionRemoteShareSnapshotFetch` 里那行 `token|revision|notes_revision|marks_revision|chat_revision`），因为对端读者只能靠 `remote_seq` 发现主持人的新对话。交流若算进去，旧桌面的 `remote_seq` 会变，又会去拉整表。`talk_revision` 只出现在视图里，供新桌面在 `remote_seq` 没变时读。
4. **changes 的响应里只有整数，没有正文。** 正文只在 `GET`/`POST .../talk`。`writeCompanionRemoteShareList` 会给跨 Hub 列表附上批注（`companionShareAttachNotes`）；交流不照这个做。
5. **新桌面在 quiet 那一轮里读 `talk_revision`。** 这一轮的 changes 已经在手里。一轮轮询最多发一个 `file-companion:talk`，载荷是这一轮变大的那些 `{token, hub_origin, revision}`。已广播的值只升不降：对端快照在 4 秒缓存里可能短暂变旧，把游标调低会让同一条再广播一次。不把 `quiet` 改成 false，不调用 `applyFileCompanionShareLiveCounters`，不写资料库，不发额外的 `file-companion:library`。现有 quiet 分支每轮仍会 `emitFileCompanionLibrarySettle`，那是资料库自己的收尾。
6. **交流不写进本机资料库行，发送也不按文件路径找分享。** 安静轮询每 5 秒收尾一次资料库。`storeFileCompanionShareNotes` 会把整份资料库重写一遍；交流若照做，每句话都落一次盘，窗口还会把这一轮当成行变了。`fileCompanionShareByPath` 返回该路径在资料库里的第一行，而「我的分享」排在收到的分享前面，按路径发送会把话送进主持人自己的那一间。GET 和 POST 都带 token，用 `fileCompanionCloudByToken` 和 `fileCompanionShareCall` 选 Hub。跨 Hub 只带该 token 已保存的 reader grant，不把本 Hub 的登录送到对面。没有 grant 时与批注一样返回「请重新导入分享链接」。

旧桌面不认识 `talk_revision`。`seq` 和 `remote_seq` 都不动，它们的轮询仍在 changes 上结束。旧 Hub 没有这两个路由时返回 404。桌面按 Hub 源记住「这里没有交流」，入口隐藏。这个 404 每个源记一次，不在每轮轮询里再探，也不当成分享被删除。分享被删除的判断仍是单条查询返回的「分享链接不存在」。

## 谁能看、谁能发

与批注同一道门：已登录，并且 `companionShareReceived` 认定看得到的人（已接受的群组成员、被指定的人、已经导入的链接持有者），加上拥有者本人。跨 Hub 成员用现有 reader grant，身份走 `companionShareCallerID`。作者名在核对身份时从登录身份拷出来，请求体里的作者名丢掉。

未登录的公开页没有交流。过期、已删除的分享，写入按批注的同一拒绝返回。删分享时删掉该 token 的交流文件。

一份本地文件可以同时属于好几份分享。讨论区用 `shareBindFromParts` 把批注合成一份看。交流按 token 分房间。房间列表读 `shareByPathRef` 里的 `parts`，不读页签上的 `shareToken`（那是 `parts[0]`，而且资料库一刷新就会按这个值重写页签）。只有一间时不出现切换。有多间时，条上列出每一间的范围（群组名、指定的人或「我的分享」），发送按钮的名字里带上当前这一间。恰好只有一间是别人分享过来的，默认停在那一间；有多间收到的分享时默认停在列表里的第一间，切换条一直可见。当前房间记在按文件路径分开的 ref 里，资料库收尾不改它。某一间从 `parts` 里消失（撤回或过期）时，丢掉那一间的尾巴和未读；若它正开着，改停到还在的一间。

## 成员看见什么

分享文档打开后，讨论条上并列 **交流**。默认仍停在讨论。点开交流才出现消息和它自己的输入框。窗口底部的输入框仍然是问伴读的。两边各交各的表单。焦点在交流输入框里时，Enter 发送，Shift+Enter 换行。

一条消息是纯文本：作者、Hub 时钟、正文。可以带一枚引用。引用是不超过 60 字的原文；有页码的文档再带页码，页码从 1 起。没有页的文档（网页、视频）只带原文。没有原文的引用丢掉，正文照常收下。点引用时才在当前文档里查找这段原文并滚过去，不在渲染时查找；找不到就留着这枚引用。不存矩形坐标，那会推动 `marks_revision`。这份文件至少有一间分享时，选区菜单才有「发到交流」：切到交流并带上引用，不写批注。「批注」仍是原来的动作。

讨论和交流共用这一条的位置，没选中的那一栏不挂子树。正文用文本节点渲染（`pre-wrap`，长词 `overflow-wrap: anywhere`），不走 Markdown。清洗时去掉双向控制符（U+202A–U+202E、U+2066–U+2069），避免一条消息把作者名的方向改掉。头像用作者名在本地取一个字。列表不使用 `scrollIntoView`。读者停在底部时，新消息跟着底；停在上面时不改 `scrollTop`，底部给出「N 条新交流」。

空状态：能看到这份分享的人可以在这里说一句。这里只留最近的交流。

每个 token 第一次见到的 revision 只记住，不点未读，也不因此去拉正文。来源可以是事件、打开面板时的 GET，或挂载时读到的表。之后变大才算新消息。这样进程刚起来时已有的交流不会全变成未读；监听还没挂上时丢掉的第一次广播，下一次见到同一个数仍然只是记住。未读点记在 token 上的 ref 里，不记在资料库行上，5 秒一次的资料库收尾清不掉它。

页签开着，就保留这个文件各房间的尾巴和滚动位置。折叠这一条、切换房间，都不释放，也不为已经有的 revision 再拉一次。页签关掉才丢。交流面板打开、本地还没有这个 revision 时，`GET` 打到这份分享所在的 Hub，不读本 Hub 那份对端快照。之后面板开着且事件里的 revision 大于本地最大 `seq`，才做 `after` 拉取。面板关着时，事件只点未读。POST 成功后把本地 revision 抬到响应里的值，紧接着的同号事件不再 GET。

本 Hub 的其他成员最坏大约一个快轮询（5 秒）看到新消息。跨 Hub 还要经过对端快照：`companionRemoteSnapTTL` 是 4 秒，未过期时 changes 里的 `remote_shares` 仍是旧的 `talk_revision`。新桌面在下一次快照刷新后的 quiet 轮询里才看到这个整数。不要为交流缩短这个 TTL，也不要为交流单独再去拉对端。发送者自己不等这拍：POST 的响应里就有刚写入的那条。

窗口藏起时现有轮询会停。回到前台时现有的 focus 刷新会再问一次 changes。不另加定时器。任一打开的标签带着 `shareToken` 时每 5 秒问一次；没有分享的窗口每 60 秒问一次。

发送失败时，这一行留在输入框下，标「发送失败」，可重试。同时只挂一条。不建离线队列。同一 `id` 重试。

`after > talk_revision` 时，响应带整段还留着的尾巴和 `reset: true`，客户端用这段替换本地。这覆盖 Hub 重启后文件比客户端旧的情况。`after + 1 < oldest_seq` 时，客户端丢掉已经不在尾巴里的本地消息，留一句「更早的交流已经不在这里」，再接上返回的增量。

## Hub

```
GET  /api/mobile/documents/shares/{token}/talk?after=<seq>
POST /api/mobile/documents/shares/{token}/talk
```

changes 的本 Hub 每一行，以及 `companionShareView`（跨 Hub 的 `remote-shares` 用它），增加 `talk_revision`。没有交流时是 0。这个整数来自一张独立的内存表，不来自分享结构体。构建 changes 之前先把这张表整份拷出来，再去拿分享索引的锁；构建每一行时不打开交流文件，也不再抢交流锁。

`GET` 与 `POST` 的响应：

```json
{
  "talk_revision": 12,
  "oldest_seq": 1,
  "reset": false,
  "messages": [
    {
      "id": "ct_…",
      "seq": 12,
      "author": "a@example.com",
      "text": "……",
      "at": "2026-12-12T00:00:00Z",
      "anchor": { "page": 3, "quote": "原文" }
    }
  ]
}
```

`messages` 在 `reset: false` 时只含 `seq > after` 的消息。`oldest_seq` 是文件里还留着的最小 seq。

`POST` 请求体：

```json
{ "id": "ct_…", "text": "……", "after": 11, "anchor": { "page": 3, "quote": "原文" } }
```

`id` 由客户端生成，匹配 `ct_` 加 16 到 64 位小写字母或数字。同一 id 还在尾巴里时，再次 POST 返回原来的那条，不增加 seq，也不计入限流。已经滑出尾巴的 id 按新消息写。

正文清洗与批注同一类：去掉首尾空白、控制字符和双向控制符，保留换行。1 到 400 个字符，最多 4 个换行，清洗后不超过 2KB。空正文返回 400（`请填写内容`），超长返回 400（`内容过长`）。同一人、同一份分享，两次新消息至少间隔 2 秒，10 分钟最多 20 条，超出返回 429（`说得太快了`）。限流按调用者身份加 token 计，不按 IP。计数只在进程内存里，重启即清。

没有编辑、收回、已读回执、正在输入、成员名单、图片和表情。顺序由这份分享上的 `seq` 决定。

### 文件与发布

文件放在分享索引旁边的 `companion-doc-talk/<token>.json`，不放进文档 blob 目录。blob 的路径带拥有者，删分享时要靠索引里的指针才能找到；交流不进索引，就不能借那套路径。token 先用现有的分享 token 正则核对，再拼进这个目录。每个 token 一份 JSON：`revision` 加最多 200 条消息，文件不超过 512KB。临时文件用 `CreateTemp` 的唯一名字，再换到正式名。固定的 `*.tmp` 会让两次写互相换名到一半的内容上，blob 写入已经避开了这个坑。换名成功之后，才把内存表里的 `talk_revision` 改成这个 revision。changes 读到的数一定已经在文件里。POST 在这个数发布之后才返回，响应里的消息也以已发布的尾巴为准。超过 512KB 的文件视为空，不把一个过大的 revision 发布出去。

每个 token 一个写者。锁内只追加到内存尾巴并拷出最新一份；写文件在锁外。写的过程中又来了新消息，写者接着把最新尾巴再写一遍，直到已发布的 revision 赶上内存。两条并发的发送各自等到自己的 seq 出现在已发布的 revision 里。幂等查找和限流都在这把锁里，对着内存尾巴，不在 changes 的路径上读盘。

某个 token 的正文只在第一次 GET 或 POST 时从文件载入内存。第一次构建 changes 之前，只扫 `companion-doc-talk` 这一层目录，把每个文件的 `revision` 填进内存表（解码进只有 `revision` 字段的结构，消息不留在内存里）。这一次不拿分享索引的锁，之后的 changes 不再扫目录。与分享索引一样，按单进程 Hub 来做。

拿锁只有一个顺序：先 `companionDocShares`，再该 token 的交流锁。POST 在索引锁里核对身份、拷出作者名，放开索引锁，再进交流锁。删除分享沿用现在的索引更新；随后在交流锁里把这一间标成已关闭，等正在进行的那次写结束，删掉文件，内存表里的 revision 置 0。写者换名之前再看一次关闭标记，已关闭就不再发布。POST 在交流锁里看到已关闭，返回 404。

错误与现有分享接口同一套说法：未登录 401（`请先登录 MaClaw Hub`），看不到 403，链接不存在 404（`分享链接不存在`）。失败的 POST 不改 revision。

## 桌面

`startFileCompanionLibrarySync` 只要这轮 changes 真的带了分享行（失败或未登录的那一轮没有行，不能把 revision 读成 0），就把本 Hub 行和 `remote_shares` 行上的 `talk_revision` 与上次广播的值比较。变大的放进同一个 `file-companion:talk`，每个 token 在这一轮里只出现一次。这轮没再出现的 token 从桌面的广播表里去掉，避免撤回之后表一直变长。

GET 和 POST 的绑定都接收 token，不接收文件路径。跨 Hub 走 `fileCompanionShareCall`。交流不写入项目 zip，不进入聊天导出，不进入 `fileCompanionShareDiscussionContextNotes`。

## 开销

| 场景 | 开销 |
|---|---|
| 没有人说话 | changes 每一行多一个整数。不克隆索引，不写盘 |
| 文档开着、交流关着、有人说了一句 | 一个只含 token 和 revision 的事件，外加一个未读点 |
| 交流开着、有人说了一句 | 一次增量 GET |
| 自己发送 | 一次 POST。Hub 上该 token 的交流文件换名一次；一阵并发并成少次换名 |
| 跨 Hub | 不增加对端拉取。未读比本 Hub 晚一个快照周期（4 秒）再加一轮轮询。打开面板的 GET 直接打到源 Hub |
| 本机 | 不写资料库文件。页签开着时留着各房间的尾巴；关掉页签就丢 |

200 条纯文本排进现有讨论条的那一块区域。不另开 WebView，不上虚拟列表。

## 测试

- 发送之后 `companionDocShares.seq` 不变，索引文件的字节不变；changes 行上有新的 `talk_revision`。
- `stampHash` 在只有 `talk_revision` 变化时不变；`remote-shares` 的视图里有这个整数，没有消息数组。
- 模拟今天的桌面端：`seq` 与 `remote_seq` 都不变时仍是 quiet，不调用分享清单。
- `pollFileCompanionShareDiscussionsQuiet` 在只有交流变化时不去拉批注。
- 换名完成之前，changes 仍报旧的 revision；换名之后才变。
- 两条并发发送都留下，seq 递增，后完成的那次写不盖掉前一条。
- 每个 token 第一次见到的 revision 不点未读；之后变大才点。广播游标不因为更小的快照往回调。
- 同一路径有两份分享时，按 token 发送进选中的那一间，不进 `fileCompanionShareByPath` 返回的第一行。资料库文件在发送前后的字节不变。
- 折叠交流条、切换房间，都不为同一个 revision 再发 GET。页签关闭后尾巴释放。
- `after` 落在已丢弃的空洞之前时只保留尾巴；`after` 大于当前 revision 时 `reset: true`。
- 同一 id 在尾巴内重试不增加 seq，也不计入 429。
- 超长、空正文、429、过期分享、删除之后的 POST 返回 404，且交流文件已删除。
- 同一文件的两份分享，发送进当前选中的 token，另一间的 revision 不动。
- 旧 Hub 的 404 只隐藏该源的入口。
