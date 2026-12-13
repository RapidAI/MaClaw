(function (root) {
  root.mbotProductName = "MaClaw";

  function parseData(entry) {
    var data = entry && entry.data;
    if (typeof data === "string") {
      try { data = JSON.parse(data); } catch (e) { data = { content: data }; }
    }
    return data || {};
  }

  function isToolRow(data) {
    if (!data) return false;
    if (data.role === "tool" || data.kind === "tool" || data.tool_name || data.toolName) return true;
    if (data.toolCalls || data.tool_calls) return true;
    return false;
  }

  function attachmentNote(data) {
    var ids = data.attachmentIds || data.attachment_ids;
    if (!ids || !ids.length) return "";
    return "这份文件在图形界面那台电脑上";
  }

  // Same sentences as hub attentionDetailHuman for a bot that has a desktop.
  // An unknown code stays blank so the bubble never shows the raw enum alone.
  root.mbotAttentionCopy = function (reason) {
    switch (String(reason || "").trim().toLowerCase()) {
      case "payment_confirm":
      case "payment_authorization":
        return "这件到了支付一步，等你核对订单和金额并完成支付，我在桌面等你。";
      case "payment_canceled":
        return "这笔支付已经取消。";
      case "login_wall":
      case "login":
      case "login_qr":
        return "这件需要登录账号，我在桌面等你。";
      case "captcha_widget":
        return "这件遇到人机验证，需要你动手完成，我在桌面等你。";
      case "mfa":
        return "这件需要二次验证，我在桌面等你。";
      case "consent_dialog":
        return "这件需要你确认一个弹窗，我在桌面等你。";
      case "computer_takeover":
        return "这件需要你到桌面上操作一步，我在桌面等你。";
      default:
        return "";
    }
  };

  // Watch body. The reason is top-level; an older nested watch object is the fallback.
  // An unknown code stays blank, so the pane never shows the raw enum by itself.
  root.mbotWatchAttention = function (view) {
    view = view || {};
    var reason = view.attention_reason;
    if (!reason && view.watch) reason = view.watch.attention_reason;
    return root.mbotAttentionCopy(reason);
  };

  root.mbotPresentRow = function (entry) {
    if (!entry || entry.kind === "run" || entry.kind === "activity" || entry.kind !== "message") return null;
    var data = parseData(entry);
    if (isToolRow(data)) return null;
    var ask = data.askUser || data.ask_user || null;
    var options = ask && ask.options && ask.options.length ? ask.options : null;
    var cardOpen = !!(options && data.askResolved !== true && data.userControl !== true && data.user_control !== true);
    var reason = data.attentionReason || data.attention_reason || "";
    return {
      id: entry.id,
      botId: entry.bot_id || entry.botId || "",
      at: entry.at || "",
      // 序号是这条消息在日志里的位置：改过正文也不动。
      seq: Number(entry.created_seq || entry.createdSeq || 0) || 0,
      kind: "message",
      role: data.role === "user" || data.role === "assistant" ? data.role : "",
      text: data.content || data.text || "",
      failed: data.failed === true,
      // 撤掉的消息：正文还在日志里，但不再显示。
      retracted: data.retracted === true,
      // 是哪个客户端写的。网页端自己写的那几条才由网页端来改。
      by: entry.by || "",
      attachmentNote: attachmentNote(data),
      askOptions: cardOpen ? options.slice() : null,
      takeover: data.takeover === true,
      attention: root.mbotAttentionCopy(reason)
    };
  };

  // POST conversation is the journal upsert. patch merges askResolved onto the
  // existing message; it is not a second send.
  root.mbotResolveAsk = function (botId, entryId, clientId) {
    return {
      url: "/api/v1/bots/conversation",
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: {
        client_id: clientId || "mbot",
        entries: [{
          bot_id: botId || "",
          id: entryId || "",
          kind: "message",
          patch: true,
          data: { askResolved: true }
        }]
      }
    };
  };

  root.mbotVisibleRows = function (entries) {
    var out = [];
    var list = entries || [];
    for (var i = 0; i < list.length; i++) {
      var row = root.mbotPresentRow(list[i]);
      if (row) out.push(row);
    }
    return out;
  };

  // The robot list is re-sorted on every poll, and a collator is expensive to
  // build. Keep one per language instead of making a new one every time.
  var mbotCollators = {};
  function mbotCollator(lang) {
    var locale = "zh-Hans-CN-u-co-pinyin";
    if (lang && String(lang).toLowerCase().indexOf("hant") >= 0) locale = "zh-Hant-TW-u-co-pinyin";
    if (!mbotCollators[locale]) {
      mbotCollators[locale] = new Intl.Collator(locale, { numeric: true, sensitivity: "base" });
    }
    return mbotCollators[locale];
  }

  root.mbotSortBots = function (bots, lang) {
    var collator = mbotCollator(lang);
    return (bots || []).slice().sort(function (a, b) {
      return collator.compare((a && a.name) || "", (b && b.name) || "");
    });
  };

  root.mbotConversationPoll = function (botId, after) {
    var wait = 25;
    return {
      url: "/api/v1/bots/conversation?bot_id=" + encodeURIComponent(botId || "") + "&after=" + String(after || 0) + "&wait=" + wait,
      wait: wait,
      credentials: "same-origin",
      headers: {}
    };
  };

  // Hub reads content, not text. Prefer returns once the run is admitted;
  // the reply arrives on the conversation poll, not on this response.
  root.mbotSendMessage = function (botId, text, clientMessageID) {
    return {
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/messages",
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", Prefer: "respond-async" },
      body: { content: text || "", client_message_id: clientMessageID || "" }
    };
  };

  root.mbotHandoffSocket = function (novncUrl, pageHref) {
    if (typeof novncUrl !== "string" || !novncUrl) return "";
    if (novncUrl.indexOf("127.0.0.1") >= 0 || novncUrl.indexOf("desktopd.") >= 0 || novncUrl.indexOf(".node.invalid") >= 0) return "";
    var page;
    var resolved;
    try {
      page = new URL(pageHref);
      resolved = new URL(novncUrl, pageHref);
    } catch (e) {
      return "";
    }
    if (resolved.origin !== page.origin) return "";
    if (resolved.pathname.indexOf("/api/v1/desktop-handoff/") !== 0) return "";
    var parts = resolved.pathname.split("/");
    parts[parts.length - 1] = "h264";
    var proto = page.protocol === "https:" ? "wss:" : "ws:";
    return proto + "//" + page.host + parts.join("/");
  };

  root.mbotPictureSocket = function (view, pageHref) {
    return root.mbotHandoffSocket(view && view.novnc_url, pageHref);
  };

  root.mbotPointerInput = function (desktopType, botId, point) {
    var kind = String(desktopType || "");
    if (kind !== "android_phone" && kind !== "android_tablet" && kind !== "ios_simulator") return null;
    point = point || {};
    return {
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop/input",
      method: "POST",
      credentials: "same-origin",
      body: { action: point.action || "tap", x: point.x, y: point.y, text: point.text || "", key: point.key || "" }
    };
  };

  root.mbotNoComputerCopy = function () {
    return "这台机器人没有单独的电脑画面";
  };

  // The empty-query picture sample is view-only. Phone and tablet taps use
  // their own input route, so this sentence is not their caption.
  root.mbotReadOnlyCopy = function () {
    return "当前不能操作这台电脑";
  };

  root.mbotLayoutMode = function (width) {
    if (width >= 1181) return "wide";
    if (width >= 721) return "overlay";
    return "phone";
  };

  root.mbotLayoutColumns = function (mode) {
    if (mode === "wide") return { list: 300, computer: 400, chat: "flex" };
    if (mode === "overlay") return { list: 300, computer: "overlay", chat: "flex" };
    return { list: "drawer", computer: "layer", chat: "only" };
  };

  root.mbotSettingsPages = function () {
    return [
      { id: "account", label: "账号与退出" },
      { id: "bots", label: "机器人" },
      { id: "tasks", label: "任务管理" },
      { id: "memory", label: "记忆与人设" },
      { id: "knowledge", label: "知识库" },
      { id: "schedule", label: "定时任务" },
      { id: "model", label: "模型" },
      { id: "network", label: "网络" },
      { id: "capability", label: "能力与上传" },
      { id: "permission", label: "权限" },
      { id: "search", label: "搜索引擎" },
      { id: "im", label: "IM" },
      { id: "computer", label: "电脑" },
      { id: "credits", label: "余额" }
    ];
  };

  root.mbotSelectableComputers = function (rows) {
    var out = [];
    var list = rows || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && !list[i].no_desktop) out.push(list[i]);
    }
    return out;
  };

  root.mbotNetworkFailure = function (status) {
    if (status === 400) return "DESKTOP_NETWORK_SHARED_DESKTOP";
    if (status === 403) return "DESKTOP_PROXY_MODE_LOCKED";
    return "";
  };

  root.mbotRoomsState = function (prev, event) {
    prev = prev || { bot: false, rooms: false, knownTrue: false, failedClosed: false };
    event = event || {};
    var next = {
      bot: !!event.bot,
      rooms: prev.rooms,
      knownTrue: prev.knownTrue,
      failedClosed: prev.failedClosed
    };
    if (!event.bot) return next;
    if (!event.ok) {
      if (!prev.knownTrue) next.failedClosed = true;
      return next;
    }
    next.failedClosed = false;
    next.rooms = !!event.rooms;
    if (event.rooms) next.knownTrue = true;
    return next;
  };

  root.mbotRoomsShown = function (state) {
    return !!(state && state.bot && state.rooms && !state.failedClosed);
  };

  root.mbotFeaturesDue = function (tick) {
    return tick % 12 === 0;
  };

  // Is the reader at the bottom? New messages only pull the view down when
  // the reader was already there; scrolling up to read an old message must
  // not yank it back.
  root.mbotNearBottom = function (thread) {
    if (!thread) return false;
    var height = thread.scrollHeight || 0;
    var top = thread.scrollTop || 0;
    var client = thread.clientHeight || 0;
    return height - top - client < 80;
  };
  // Kept under the old name too: the group chat already used it.
  root.mbotRoomNearBottom = root.mbotNearBottom;

  root.mbotRoomsEmptyCopy = function () {
    return "还没有群聊";
  };

  root.mbotRoomsEmptyHint = function () {
    return "建一个群，把几个 MBot 拉进来一起讨论。";
  };

  root.mbotRoomThreadEmptyCopy = function () {
    return "还没有消息。用 @名字 点名某个 MBot。";
  };

  root.mbotRoomComposerPlaceholder = function () {
    return "说点什么，@ 可以点名 MBot";
  };

  root.mbotRoomPutBody = function (current, next) {
    current = current || {};
    next = next || {};
    var body = {};
    if (next.members) body.members = next.members;
    if ((next.name || "") !== (current.name || "")) body.name = next.name;
    return body;
  };

  root.mbotSaidRequest = function (roomId) {
    return {
      url: "/api/v1/bots/said?room=" + encodeURIComponent(roomId || ""),
      credentials: "same-origin",
      intervalMs: 4000
    };
  };

  root.mbotRequestsUnscopedSaid = function () { return false; };
  root.mbotRequestsAssignments = function () { return false; };

  root.mbotShouldPoll = function (hiddenForMs) {
    return !(hiddenForMs > 60000);
  };

  root.mbotEscapeTarget = function (state) {
    state = state || {};
    if (state.roomsOpen) return "rooms";
    if (state.computerOpen) return "computer";
    if (state.listOpen) return "list";
    return "";
  };

  // Linux picture frames: 8-byte big-endian lengths, a JSON header, then
  // Annex B bytes. The page decodes that payload; this function only splits it.
  root.mbotH264VideoMessage = function (buf) {
    var view = new DataView(buf);
    var headerLength = view.getUint32(0);
    var payloadLength = view.getUint32(4);
    var header = JSON.parse(new TextDecoder().decode(new Uint8Array(buf, 8, headerLength)));
    return { h: header, data: new Uint8Array(buf, 8 + headerLength, payloadLength) };
  };

  root.mbotFramePollIntervalMs = function () { return 30000; };

  // Next POST /desktop/frame body. The token is the one the previous answer
  // returned. wake is not a frame field and is never sent here.
  root.mbotFrameRequest = function (heldToken) {
    var body = {};
    if (heldToken) body.frame_token = String(heldToken);
    return body;
  };

  // One /desktop/frame JSON body. Picture bytes are image_base64 plus mime.
  // unchanged answers omit image_base64, so dataURL stays empty.
  root.mbotFrameView = function (body) {
    body = body || {};
    var picture = typeof body.image_base64 === "string" ? body.image_base64 : "";
    var mime = typeof body.mime === "string" ? body.mime : "";
    var dataURL = "";
    if (picture && mime) dataURL = "data:" + mime + ";base64," + picture;
    var state = typeof body.desktop_state === "string" ? body.desktop_state : "";
    var empty = root.mbotDesktopNeedsWake(state);
    return {
      dataURL: empty ? "" : dataURL,
      frameToken: typeof body.frame_token === "string" ? body.frame_token : "",
      desktopState: state,
      empty: empty,
      intervalMs: root.mbotFramePollIntervalMs()
    };
  };

  root.mbotDesktopNeedsWake = function (desktopState) {
    return desktopState === "asleep" || desktopState === "unavailable" || desktopState === "display_stopped";
  };

  root.mbotDesktopAsleepCopy = function () {
    return "这台电脑现在没开着";
  };

  // Human wake. Only a click posts this. The frame poll never does.
  // epoch, when this open of the page has one, stays on that same open.
  root.mbotDesktopWake = function (botId, epoch) {
    var body = { wake: true };
    if (epoch > 0) body.epoch = epoch;
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop",
      body: body
    };
  };

  // Watch hold. No wake field: an empty-of-wake body must not start a stopped desktop.
  root.mbotDesktopHold = function (botId, epoch) {
    var body = {};
    if (epoch > 0) body.epoch = epoch;
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop",
      body: body
    };
  };

  // Leave the bot or fold the computer pane. epoch is this open, so a late
  // release cannot drop a newer one.
  root.mbotDesktopRelease = function (botId, epoch) {
    var body = { release: true };
    if (epoch > 0) body.epoch = epoch;
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop",
      body: body
    };
  };

  root.mbotDesktopUnavailableCopy = function () {
    return "电脑暂时不可用";
  };

  // unavailable is its own sentence and has no wake button.
  // display_stopped stays with asleep: the design does not give it a fourth line.
  // ---------- 时钟 ----------

  function mbotPad2(n) { return (n < 10 ? "0" : "") + n; }

  // RFC3339Nano 带的纳秒 Date 读不出来，先截到毫秒。
  function mbotNormalizeAt(at) {
    var s = String(at || "").trim();
    if (!s) return "";
    return s.replace(/(\.\d{3})\d+/, "$1");
  }

  // 会话与群消息的时刻。今天只写时分，往日带上日期。
  root.mbotClock = function (at, nowMs) {
    var s = mbotNormalizeAt(at);
    if (!s) return "";
    var when = new Date(s);
    if (isNaN(when.getTime())) return "";
    var now = new Date(typeof nowMs === "number" ? nowMs : Date.now());
    var hm = mbotPad2(when.getHours()) + ":" + mbotPad2(when.getMinutes());
    if (when.getFullYear() === now.getFullYear() && when.getMonth() === now.getMonth() && when.getDate() === now.getDate()) return hm;
    if (when.getFullYear() === now.getFullYear()) return (when.getMonth() + 1) + "月" + when.getDate() + "日 " + hm;
    return when.getFullYear() + "年" + (when.getMonth() + 1) + "月" + when.getDate() + "日 " + hm;
  };

  // ---------- 群聊说话人 ----------

  // 群消息的署名。human 是本人，其余是机器人的 id。
  root.mbotSpeakerName = function (from, bots) {
    var id = String(from || "").trim();
    if (!id) return "";
    if (id === "human") return "我";
    var list = bots || [];
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].id === id) return list[i].name || list[i].id;
    }
    return "";
  };

  // 群消息的种类。process 是机器人之间的进展播报，不是给人的回话，
  // 收起来，别让它把群聊刷满。
  root.mbotNoteKind = function (note) {
    var kind = String((note && (note.message_kind || note.messageKind)) || "").trim();
    if (kind === "process" || kind === "needs_user" || kind === "outcome") return kind;
    return "";
  };

  // ---------- 手机画面上的点击 ----------

  // 截图按设备分辨率抓来，页面上可能缩得更小；点下去要换算回设备坐标，
  // 否则点到的是别的位置。
  root.mbotDevicePoint = function (x, y, shownWidth, shownHeight, naturalWidth, naturalHeight) {
    var sw = Number(shownWidth) || 0, sh = Number(shownHeight) || 0;
    var nw = Number(naturalWidth) || 0, nh = Number(naturalHeight) || 0;
    if (!sw || !sh || !nw || !nh) return null;
    return {
      x: Math.max(0, Math.round((Number(x) || 0) * nw / sw)),
      y: Math.max(0, Math.round((Number(y) || 0) * nh / sh))
    };
  };

  // ---------- 看得懂的设置页 ----------

  // 接口里的字段名翻成人话。认不出来的就原样留着。
  root.mbotFieldLabel = function (key) {
    var labels = {
      id: "标识", name: "名称", title: "标题", description: "说明",
      enabled: "启用", disabled: "停用", status: "状态", state: "状态",
      mode: "模式", model: "模型", provider: "提供方", route: "出网方式",
      type: "类型", kind: "种类", balance: "余额", credits: "额度",
      used: "已用", remaining: "剩余", quota: "配额", limit: "上限",
      created_at: "创建时间", updated_at: "更新时间", last_seen: "最近在线",
      desktop_type: "设备类型", desktop_mode: "桌面模式", node_id: "节点",
      computer_node_id: "电脑节点", orientation: "方向", primary: "主机器人",
      members: "成员", member_count: "成员数", attention: "关注",
      phone_number: "手机号", email: "邮箱", plan: "套餐", cron: "定时规则",
      schedule: "定时规则", max_mb: "上限", min_mb: "下限",
      hard_max: "硬上限", setting_max: "可设上限", keyword: "关键词",
      engine: "引擎", url: "地址", api_key: "密钥", model_name: "模型名"
    };
    var name = String(key || "");
    if (labels[name]) return labels[name];
    return name.replace(/_/g, " ");
  };

  // 一个值怎么讲给人听。
  root.mbotHumanValue = function (value, skipLabel) {
    if (value === null || value === undefined) return "—";
    if (typeof value === "boolean") return value ? "是" : "否";
    if (typeof value === "number") return String(value);
    if (typeof value === "string") return value ? value : "—";
    if (Array.isArray(value)) return value.length ? "共 " + value.length + " 项" : "（空）";
    var keys = Object.keys(value);
    if (!keys.length) return "—";
    var parts = [];
    for (var i = 0; i < keys.length && i < 8; i++) {
      var key = keys[i];
      if (skipLabel && (key === "name" || key === "title" || key === "id" || key === "label")) continue;
      var item = value[key];
      if (item && typeof item === "object") continue;
      parts.push(root.mbotFieldLabel(key) + " " + root.mbotHumanValue(item));
    }
    return parts.length ? parts.join("，") : keys.length + " 项";
  };

  // 列表项自己的名字。
  root.mbotRowLabel = function (item) {
    if (!item || typeof item !== "object") return "";
    return item.name || item.title || item.label || item.id || "";
  };

  // 设置页的数据 -> 一行行「名字 — 值」。数组里的每一项自己一行。
  root.mbotHumanRows = function (data) {
    var rows = [];
    var list = null;
    if (data && typeof data === "object" && !Array.isArray(data)) {
      if (Array.isArray(data.items)) list = data.items;
      else if (Array.isArray(data.bots)) list = data.bots;
      else if (Array.isArray(data.nodes)) list = data.nodes;
      else if (Array.isArray(data.schedules)) list = data.schedules;
    }
    if (list) {
      for (var i = 0; i < list.length && i < 100; i++) {
        var item = list[i];
        if (item && typeof item === "object") {
          rows.push({ name: root.mbotRowLabel(item) || "第 " + (i + 1) + " 项", value: root.mbotHumanValue(item, true) });
        } else {
          rows.push({ name: "第 " + (i + 1) + " 项", value: root.mbotHumanValue(item) });
        }
      }
      if (!list.length) rows.push({ name: "暂无内容", value: "—" });
      return rows;
    }
    if (data && typeof data === "object") {
      var keys = Object.keys(data);
      for (var k = 0; k < keys.length; k++) {
        rows.push({ name: root.mbotFieldLabel(keys[k]), value: root.mbotHumanValue(data[keys[k]]) });
      }
      if (!keys.length) rows.push({ name: "暂无内容", value: "—" });
      return rows;
    }
    rows.push({ name: "内容", value: root.mbotHumanValue(data) });
    return rows;
  };

  // ---------- 失败时说的话 ----------

  // 发不出去时怎么讲。状态码先问人话，再回落到一句通用的话。
  root.mbotSendFailureCopy = function (status) {
    if (status === 401 || status === 403) return "没有权限发这条消息";
    if (status === 409) return "这个机器人正在忙上一条，等一下再发";
    if (status === 429) return "发得太快了，等一会儿再试";
    if (status >= 500) return "服务器暂时没有响应";
    if (status >= 400) return "这条消息没有发出去";
    return "网络不通，这条消息没有发出去";
  };

  // 网络设置的失败码是人话，不是枚举名。
  root.mbotNetworkCopy = function (status, code) {
    if (code === "DESKTOP_NETWORK_SHARED_DESKTOP") return "这台电脑是共享桌面，不能单独改出网方式。";
    if (code === "DESKTOP_PROXY_MODE_LOCKED") return "代理模式被管理员锁定了，这里改不了。";
    if (status === 200) return "已保存。";
    if (status >= 500) return "服务器暂时没有响应，稍后再试。";
    return "没有保存成功，请检查出网方式。";
  };

  // 页面不在眼前时才算没在看。focused 传 false 表示窗口失焦。
  root.mbotAway = function (hidden, focused) {
    if (hidden) return true;
    if (focused === false) return true;
    return false;
  };

  root.mbotDesktopEmptyKind = function (desktopState) {
    if (desktopState === "unavailable") return "unavailable";
    if (desktopState === "asleep" || desktopState === "display_stopped") return "asleep";
    return "";
  };

  // ---------- 机器人列表的聚合视图 ----------

  // 列表读的是一份聚合：每个机器人最后一句话，和它在日志里的序号。
  // 拿序号和人已经看过的序号一比，就知道哪个机器人还没看。
  root.mbotOverviewRequest = function (after) {
    return {
      url: "/api/v1/bots/overview?after=" + String(after || 0) + "&wait=25",
      wait: 25,
      credentials: "same-origin",
      headers: {}
    };
  };

  // 列表里那一行「最后一条消息」。本人说的话前面标一个「我」。
  root.mbotPreviewLine = function (item) {
    if (!item) return "";
    var text = String(item.text || "").trim();
    if (!text) return "";
    var role = String(item.role || "").toLowerCase();
    return role === "user" ? "我：" + text : text;
  };

  // 一行预览最多几个字。超了就断掉，别把列表撑开。
  root.mbotPreviewMax = 42;

  root.mbotClip = function (text, max) {
    var s = String(text == null ? "" : text).replace(/\s+/g, " ").trim();
    var limit = Number(max) > 0 ? Number(max) : 42;
    var runes = Array.from(s);
    if (runes.length <= limit) return s;
    return runes.slice(0, limit).join("") + "…";
  };

  // 机器人最后一句话比人已经看过的旧，就是还没看。
  root.mbotUnread = function (seq, seenSeq) {
    return Number(seq || 0) > Number(seenSeq || 0);
  };

  // ---------- 编辑与撤回 ----------

  // 编辑就是把同一条 id 再写一遍：正文换掉，位置不动，也不重发给机器人。
  root.mbotEditEntry = function (botId, id, text) {
    return {
      url: "/api/v1/bots/conversation",
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: {
        client_id: "mbot",
        entries: [{
          bot_id: botId || "",
          id: id || "",
          kind: "message",
          data: { role: "user", content: text || "" }
        }]
      }
    };
  };

  // 撤回是在同一条上盖一个标记：正文留着，但不再显示。
  root.mbotRetractEntry = function (botId, id) {
    return {
      url: "/api/v1/bots/conversation",
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: {
        client_id: "mbot",
        entries: [{
          bot_id: botId || "",
          id: id || "",
          kind: "message",
          patch: true,
          data: { retracted: true }
        }]
      }
    };
  };

  // 整条写回去时带上撤回标记：刚发出去还没落进共享日志的那条也要能撤。
  root.mbotRetractEntryFull = function (botId, id, text) {
    var write = root.mbotEditEntry(botId, id, text);
    write.body.entries[0].data.retracted = true;
    return write;
  };

  // 只有本人发的、已经送出去的消息能改能撤。机器人的话和撤掉的都不能。
  root.mbotCanEdit = function (row) {
    if (!row) return false;
    if (row.role !== "user") return false;
    if (!row.id) return false;
    if (row.retracted) return false;
    if (row.failed) return false;
    return true;
  };

  root.mbotRetractedCopy = function () { return "（已撤回）"; };

  // ---------- 群聊点名 ----------

  // 光标前面那个 @ 是不是还没写完的名字。
  root.mbotMentionQuery = function (text, caret) {
    var s = String(text == null ? "" : text);
    var at = Number(caret);
    if (!isFinite(at) || at < 0) at = s.length;
    if (at > s.length) at = s.length;
    var m = /[@＠]([^\s@＠]*)$/.exec(s.slice(0, at));
    if (!m) return null;
    return { start: at - m[0].length, end: at, query: m[1] };
  };

  // 补全之后文字长什么样，光标放哪。
  root.mbotMentionInsert = function (text, start, end, name) {
    var s = String(text == null ? "" : text);
    var from = Number(start) > 0 ? Number(start) : 0;
    var to = Number(end) >= from ? Number(end) : from;
    var add = "@" + String(name || "") + " ";
    var before = s.slice(0, from);
    return { text: before + add + s.slice(to), caret: before.length + add.length };
  };

  // 群成员里谁的名字能对上这个前缀。
  root.mbotMentionCandidates = function (query, members) {
    var q = String(query || "").trim().toLowerCase();
    var list = members || [];
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var m = list[i] || {};
      var name = String(m.name || "");
      var id = String(m.id || "");
      if (!name && !id) continue;
      if (q && name.toLowerCase().indexOf(q) < 0 && id.toLowerCase().indexOf(q) < 0) continue;
      out.push({ id: id, name: name || id });
    }
    return out;
  };

  // 任务行的状态词。后端给的是英文枚举，界面上要讲人话；
  // 认不出的原样透出，不装懂。空枚举返回空串，调用方就不画那枚章。
  root.mbotTaskStatusCopy = function (st) {
    var key = String(st || "").trim().toLowerCase();
    if (!key) return "";
    var known = {
      running: "进行中",
      queued: "排队中",
      pending: "等待中",
      waiting: "等待中",
      waiting_for_user: "等待处理",
      paused: "已暂停",
      succeeded: "已完成",
      completed: "已完成",
      done: "已完成",
      finished: "已完成",
      failed: "失败",
      error: "失败",
      canceled: "已取消",
      cancelled: "已取消"
    };
    return known[key] || key;
  };

  // ---------- 快捷键 ----------

  root.mbotShortcuts = function () {
    return [
      { keys: "Ctrl / ⌘ + K", action: "搜索机器人" },
      { keys: "/", action: "搜索机器人（不在输入框里时）" },
      { keys: "Ctrl / ⌘ + Enter", action: "发送消息" },
      { keys: "Alt + ↑ / ↓", action: "上一个 / 下一个机器人" },
      { keys: "Ctrl + /", action: "快捷键说明" },
      { keys: "Esc", action: "关闭浮层" }
    ];
  };

  // 这个按键要做哪件事。没匹配就返回空字符串。
  root.mbotShortcut = function (event, typing) {
    if (!event) return "";
    var key = String(event.key || "");
    var cmd = !!(event.ctrlKey || event.metaKey);
    var alt = !!event.altKey;
    var shift = !!event.shiftKey;
    if (key === "Escape") return "escape";
    if (cmd && (key === "k" || key === "K")) return "search";
    if (cmd && key === "/") return "help";
    if (cmd && key === "Enter") return "send";
    if (alt && key === "ArrowUp") return "prev";
    if (alt && key === "ArrowDown") return "next";
    if (!typing && !cmd && !alt && !shift && key === "/") return "search";
    return "";
  };

  // 按键是不是落在输入框里。
  root.mbotTypingTarget = function (event) {
    var el = event && event.target;
    if (!el) return false;
    var tag = String(el.tagName || "").toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
    return el.isContentEditable === true;
  };

})(typeof window !== "undefined" ? window : this);
