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
    var askInputType = String((ask && (ask.inputType || ask.input_type)) || "").trim().toLowerCase();
    var secretName = String((ask && (ask.secretName || ask.secret_name)) || "").trim();
    var secretFill = (secretName && (askInputType === "secret" || askInputType === "secret_fill") && data.askResolved !== true)
      ? { name: secretName, kind: askInputType }
      : null;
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
      secretFill: secretFill,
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

  // 友好用户协作会话在 MBot 列表里是伪机器人：collab: 是邀请方看到的对方
  // 共享机器人（原bot名#被邀请方用户id），collab-in: 是受邀方视角里自己那台
  // 参与协作的机器人。两者都走 bot-collab 会话接口，不进普通机器人日志。
  root.mbotIsCollabBotId = function (id) {
    var raw = String(id || "");
    return raw.indexOf("collab:") === 0 || raw.indexOf("collab-in:") === 0;
  };

  function mbotCollabParts(id) {
    var raw = String(id || "");
    var invited = raw.indexOf("collab-in:") === 0;
    if (!invited && raw.indexOf("collab:") !== 0) return null;
    var rest = raw.slice(invited ? "collab-in:".length : "collab:".length);
    var parts = rest.split(":");
    if (parts.length < 2) return null;
    return { invitee: invited, inviteID: parts[0] || "", botID: parts.slice(1).join(":") };
  }

  // 群聊成员候选用真实机器人 id：邀请方把受邀共享机器人按其真实 id 加入
  // 群聊，名称显示为「原bot名#被邀请方用户id」；受邀方自己的机器人已有
  // 真实条目，不再重复列协作会话伪机器人。
  root.mbotRoomBotChoices = function (bots) {
    var seen = {};
    var out = [];
    var list = bots || [];
    for (var i = 0; i < list.length; i++) {
      var bot = list[i] || {};
      if (!bot.id) continue;
      if (String(bot.id).indexOf("collab-in:") === 0) continue;
      var id = bot.collab && bot.collab_bot ? bot.collab_bot : bot.id;
      if (seen[id]) continue;
      seen[id] = true;
      out.push({ id: id, name: bot.name || id });
    }
    return out;
  };

  // 协作消息接口返回的 bot_id 是真实机器人 id；会话界面按伪 id 给气泡分组。
  // 统一改写成当前选中的伪 id，同时保留其余字段。
  root.mbotCollabPage = function (botId, page) {
    var raw = String(botId || "");
    var src = page || {};
    var out = {};
    for (var k in src) if (Object.prototype.hasOwnProperty.call(src, k)) out[k] = src[k];
    if (!root.mbotIsCollabBotId(raw)) return out;
    var entries = src.entries || [];
    var rows = [];
    for (var i = 0; i < entries.length; i++) {
      var entry = entries[i] || {};
      var copy = {};
      for (var e in entry) if (Object.prototype.hasOwnProperty.call(entry, e)) copy[e] = entry[e];
      copy.bot_id = raw;
      rows.push(copy);
    }
    out.entries = rows;
    return out;
  };

  // 协作会话已读上报：打开某条协作会话时只把该会话的未读清掉，
  // 不影响 MBot 消息铃铛里其他协作会话的未读。
  root.mbotCollabThreadRead = function (botId, seenAt) {
    var collab = mbotCollabParts(String(botId || ""));
    if (!collab || !collab.inviteID || !collab.botID) return null;
    var body = { invite_id: collab.inviteID, bot_id: collab.botID };
    var stamp = String(seenAt || "").trim();
    if (stamp) body.seen_at = stamp;
    return {
      url: "/api/v1/bot-collab/notifications/read",
      method: "POST",
      body: body
    };
  };

  root.mbotConversationPoll = function (botId, after) {
    var raw = String(botId || "");
    var collab = mbotCollabParts(raw);
    if (collab) {
      return {
        url: "/api/v1/bot-collab/invites/" + encodeURIComponent(collab.inviteID) + "/messages?bot_id=" + encodeURIComponent(collab.botID) + "&after=" + String(after || 0),
        wait: 5,
        credentials: "same-origin",
        headers: {}
      };
    }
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
    var raw = String(botId || "");
    var collab = mbotCollabParts(raw);
    if (collab) {
      return {
        url: "/api/v1/bot-collab/invites/" + encodeURIComponent(collab.inviteID) + "/messages",
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: {
          bot_id: collab.invitee ? "" : collab.botID,
          from_bot_id: collab.invitee ? collab.botID : "",
          text: text || "",
          client_message_id: clientMessageID || ""
        }
      };
    }
    return {
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/messages",
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", Prefer: "respond-async" },
      body: { content: text || "", client_message_id: clientMessageID || "" }
    };
  };

  // wantInput 只由调用方决定：仅观看的 socket 一个查询都不带（协议层
  // 就没有输入），取得控制权的 socket 才带 input=1。最后一段改写成 h264
  // 是这条 WS 的约定；唯一不能改的是 frame-ticket 的 view.html（本地电脑
  // 的画面页，上游没有 /h264，打了必败），它由调用方换 iframe 播放。
  root.mbotHandoffSocket = function (novncUrl, pageHref, wantInput) {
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
    if (parts[parts.length - 1] === "view.html") return "";
    parts[parts.length - 1] = "h264";
    var proto = page.protocol === "https:" ? "wss:" : "ws:";
    var socket = proto + "//" + page.host + parts.join("/");
    return wantInput ? socket + "?input=1" : socket;
  };

  root.mbotPictureSocket = function (view, pageHref) {
    return root.mbotHandoffSocket(view && view.novnc_url, pageHref);
  };

  // 取得/释放这台电脑的键盘。hold:true 是取得控制权；false 是放手，
  // 回到仅观看。同一台电脑同时只有一个人能持有。
  root.mbotDesktopControl = function (botId, hold) {
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop/control",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: { hold: hold !== false }
    };
  };

  // 交还给 MBot：桌面交回，Hub 自己发续作消息让任务继续。回话
  // 走对话轮询，这里只管 POST。
  root.mbotDesktopHandback = function (botId) {
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop/handback",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: {}
    };
  };

  // 一次运行的三种操作：暂停 / 继续 / 取消。暂停默认带接管原因（图形
  // 界面同款）；聊天区「正在做」那一行的暂停按钮另给一个 pause 原因。
  root.mbotRunAction = function (botId, runID, action, reason) {
    var kind = action === "resume" || action === "cancel" ? action : "pause";
    var body = {};
    if (kind === "pause") {
      body.reason = reason === "pause" ? "pause" : "takeover";
      body.timeout_sec = 0;
    }
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/runs/" + encodeURIComponent(runID || "") + "/" + kind,
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: body
    };
  };

  // 持久任务（commitment）的操作：回答 / 暂停 / 继续 / 取消。等待用户回复的
  // 任务往往没有活跃的 run_id，必须直达 commitment 路由才能精准送达并唤醒。
  root.mbotCommitmentAction = function (botId, commitmentID, action, body) {
    var kind = action === "answers" || action === "resume" || action === "cancel" ? action : "pause";
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/commitments/" + encodeURIComponent(commitmentID || "") + "/" + kind,
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: body || {}
    };
  };

  // 删掉一个定时任务。
  root.mbotScheduleDelete = function (botId, taskID) {
    return {
      method: "DELETE",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/schedules/" + encodeURIComponent(taskID || ""),
      credentials: "same-origin"
    };
  };

  // 电脑面板的只读读取：schedules（定时任务）、runs（在跑的任务）。
  root.mbotPanelRead = function (botId, what) {
    var tail = what === "schedules" ? "/schedules" : "/runs/active";
    return {
      method: "GET",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + tail,
      credentials: "same-origin"
    };
  };

  // 一次运行的产出物：kind 是 "files" 或 "images"。
  root.mbotRunMedia = function (botId, runID, kind) {
    return {
      method: "GET",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/runs/" + encodeURIComponent(runID || "") + "/" + (kind === "images" ? "images" : "files"),
      credentials: "same-origin"
    };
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
      { id: "account", label: "账号与退出", group: "账号与协作" },
      { id: "friends", label: "友好用户", group: "账号与协作" },
      { id: "profile", label: "用户画像", group: "账号与协作" },
      { id: "credits", label: "余额", group: "账号与协作" },
      { id: "bots", label: "机器人", group: "机器人管理" },
      { id: "style", label: "对话风格", group: "机器人管理" },
      { id: "tasks", label: "任务管理", group: "机器人管理" },
      { id: "schedule", label: "定时任务", group: "机器人管理" },
      { id: "memory", label: "记忆与人设", group: "机器人管理" },
      { id: "knowledge", label: "知识库", group: "机器人管理" },
      { id: "model", label: "模型", group: "模型与能力" },
      { id: "capability", label: "能力与上传", group: "模型与能力" },
      { id: "permission", label: "权限", group: "模型与能力" },
      { id: "search", label: "搜索引擎", group: "模型与能力" },
      { id: "im", label: "IM", group: "系统与连接" },
      { id: "network", label: "网络", group: "系统与连接" },
      { id: "computer", label: "电脑", group: "系统与连接" }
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

  root.mbotFramePollIntervalMs = function () { return 1000; };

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

  // Dimension display must honor cleared_at / value_cleared_at the same way
  // ParseProfileSyncDocument does for Hub inject — otherwise settings/chips
  // keep showing preferences the person already cleared.
  //
  // Go encoding/json emits RFC3339Nano (up to 9 fractional digits). Trim to
  // milliseconds before Date.parse so a re-confirmed dim is not mistaken for
  // still-cleared when the stamp cannot be parsed.
  root.mbotProfileParseTime = function (raw) {
    var s = String(raw || "").trim();
    if (!s) return NaN;
    s = s.replace(/(\.\d{3})\d+/, "$1");
    return Date.parse(s);
  };

  root.mbotProfileDimIsCleared = function (dim) {
    if (!dim || typeof dim !== "object") return true;
    if (!dim.cleared_at) return false;
    if (!dim.updated_at) return true;
    var cleared = root.mbotProfileParseTime(dim.cleared_at);
    if (isNaN(cleared)) return false; // bad tombstone stamp → fail open (show)
    var updated = root.mbotProfileParseTime(dim.updated_at);
    if (isNaN(updated)) return true;
    return !(updated > cleared);
  };

  // value_updated_at mention time (exact / case-insensitive). Zero → NaN so a
  // bare dim.updated_at cannot resurrect every tombstoned value.
  root.mbotProfileValueMentionTime = function (dim, text) {
    var table = dim && dim.value_updated_at;
    if (!table || typeof table !== "object") return NaN;
    if (table[text] != null) return root.mbotProfileParseTime(table[text]);
    var lower = String(text || "").trim().toLowerCase();
    for (var key in table) {
      if (!Object.prototype.hasOwnProperty.call(table, key)) continue;
      if (String(key || "").trim().toLowerCase() === lower) {
        return root.mbotProfileParseTime(table[key]);
      }
    }
    return NaN;
  };

  // Tombstone keys are valueMatchKey results: raw text for most dims, but
  // taboo keys are folded keywords (TabooObjectKeyword) — exact phrase match
  // alone would keep showing / filtering with a lifted taboo.
  root.mbotProfileDimValueTombstoned = function (dim, text, dimName) {
    var tombs = dim && dim.value_cleared_at;
    if (!tombs || typeof tombs !== "object") return false;
    var lower = String(text || "").trim().toLowerCase();
    if (!lower) return false;
    var mentioned = root.mbotProfileValueMentionTime(dim, text);
    var isTaboo = dimName === "taboos";
    for (var key in tombs) {
      if (!Object.prototype.hasOwnProperty.call(tombs, key)) continue;
      var k = String(key || "").trim().toLowerCase();
      if (!k) continue;
      var hit = k === lower;
      if (!hit && isTaboo && k.length >= 2 && lower.indexOf(k) >= 0) hit = true;
      if (!hit) continue;
      var tombAt = root.mbotProfileParseTime(tombs[key]);
      if (!isNaN(mentioned) && !isNaN(tombAt) && mentioned > tombAt) continue;
      return true;
    }
    return false;
  };

  root.mbotProfileDimLiveValues = function (dim, dimName) {
    if (root.mbotProfileDimIsCleared(dim)) return [];
    var out = [];
    // When values[] is present, it is the authority (ParseProfileSyncDocument
    // rebuilds value from kept entries). Do not fall back to a stale `value`
    // after every listed entry was tombstoned.
    var hasValuesList = Array.isArray(dim.values) && dim.values.length > 0;
    if (hasValuesList) {
      for (var i = 0; i < dim.values.length; i++) {
        var text = String(dim.values[i] || "").trim();
        if (!text || root.mbotProfileDimValueTombstoned(dim, text, dimName)) continue;
        if (out.indexOf(text) < 0) out.push(text);
      }
      return out;
    }
    var single = String(dim.value || "").trim();
    if (single && !root.mbotProfileDimValueTombstoned(dim, single, dimName)) out.push(single);
    return out;
  };

  // Fold a taboo phrase to the keyword chips should match against — same
  // intent as corelib/user.TabooObjectKeyword (desktop Blocked list). Without
  // this, "给我搞竞品分析" never contains-matches chip text "竞品分析报告".
  root.mbotProfileTabooKeyword = function (phrase) {
    var politeness = ["帮我", "给我", "替我", "我要"];
    var pointers = ["那种", "这种", "这类", "此类"];
    var verbs = [
      "生成", "整理", "改用", "建立", "发布", "产出", "编写", "输出", "完成", "处理",
      "执行", "操作", "准备", "解决", "增加", "改进", "发送", "提交", "撰写", "汇报",
      "搞", "做", "写", "出", "改", "加", "提", "整", "弄", "用", "说", "问", "发", "建"
    ];
    var suffixes = ["生成", "写", "做", "搞", "弄", "发", "出", "建", "提", "整", "加", "改", "用", "说", "问"];
    var trailers = ["了", "过", "着", "个", "份", "次", "篇", "套", "点", "些", "本", "张", "条", "台", "件", "项", "种", "批", "轮", "遍"];
    var scopes = ["从今以后", "今后以后", "以后", "今后", "永远", "再也", "真的", "千万", "绝对", "务必", "每次都", "每次", "every time"];
    var pronouns = ["我们", "我"];
    var original = String(phrase || "").trim();
    if (!original) return "";
    function runeLen(s) { return Array.from(s).length; }
    function trimPrefix(s, p) {
      if (s.indexOf(p) !== 0) return null;
      var next = s.slice(p.length).replace(/^\s+/, "");
      return next ? next : null;
    }
    function trimSuffix(s, p) {
      if (s.length < p.length || s.slice(-p.length) !== p) return null;
      var next = s.slice(0, -p.length).replace(/\s+$/, "");
      return next ? next : null;
    }
    function stripTrailer(s) {
      var runes = Array.from(s);
      var nums = "一二两三四五六七八九十几半";
      if (runes.length >= 3 && nums.indexOf(runes[0]) >= 0) {
        for (var t = 0; t < trailers.length; t++) {
          if (trailers[t].length === 1 && runes[1] === trailers[t]) {
            return runes.slice(2).join("").replace(/^\s+/, "");
          }
        }
      }
      for (var i = 0; i < trailers.length; i++) {
        var next = trimPrefix(s, trailers[i]);
        if (next) return next;
      }
      return s;
    }
    function stripPatient(s) {
      for (var i = 0; i < pronouns.length; i++) {
        if (s.indexOf(pronouns[i]) !== 0) continue;
        for (var j = 0; j < politeness.length; j++) {
          if (s.indexOf(politeness[j]) === 0) return s;
        }
        var next = s.slice(pronouns[i].length).replace(/^\s+/, "");
        if (next.indexOf("的") === 0) next = next.slice(1).replace(/^\s+/, "");
        return next;
      }
      return s;
    }
    function endsLatin(s) {
      var runes = Array.from(s.replace(/\s+$/, ""));
      for (var i = runes.length - 1; i >= 0; i--) {
        var c = runes[i];
        if (/[A-Za-z0-9_]/.test(c)) return true;
        if (!/\s/.test(c)) return false;
      }
      return false;
    }
    function stripTrailing(s) {
      var i, next;
      for (i = 0; i < politeness.length; i++) {
        next = trimSuffix(s, politeness[i]);
        if (next) return next;
      }
      for (i = 0; i < pronouns.length; i++) {
        next = trimSuffix(s, pronouns[i]);
        if (next && !/(自|己)$/.test(next)) return next;
      }
      return s;
    }
    function stripScope(s) {
      var i, next;
      for (i = 0; i < scopes.length; i++) {
        next = trimPrefix(s, scopes[i]);
        if (next) return next;
      }
      for (i = 0; i < scopes.length; i++) {
        next = trimSuffix(s, scopes[i]);
        if (next) return next;
      }
      return s;
    }
    function stripPrefix(s, verbsUsed) {
      var scoped = stripScope(s);
      if (scoped !== s) return { text: scoped, verbs: 0 };
      var i, next;
      for (i = 0; i < politeness.length; i++) {
        next = trimPrefix(s, politeness[i]);
        if (next) return { text: next, verbs: 0 };
      }
      for (i = 0; i < pointers.length; i++) {
        next = trimPrefix(s, pointers[i]);
        if (next) return { text: next, verbs: 0 };
      }
      if (verbsUsed > 0) return { text: s, verbs: 0 };
      for (i = 0; i < verbs.length; i++) {
        next = trimPrefix(s, verbs[i]);
        if (!next) continue;
        next = stripPatient(stripTrailer(next));
        if (runeLen(next) < 2) continue;
        return { text: next, verbs: 1 };
      }
      return { text: s, verbs: 0 };
    }
    function stripSuffix(s) {
      for (var i = 0; i < suffixes.length; i++) {
        if (s.length < suffixes[i].length || s.slice(-suffixes[i].length) !== suffixes[i]) continue;
        var head = s.slice(0, s.length - suffixes[i].length).replace(/\s+$/, "");
        if (!endsLatin(head)) continue;
        var next = trimSuffix(s, suffixes[i]);
        if (next) return next;
      }
      return s;
    }
    var keyword = original;
    var verbsUsed = 0;
    for (var round = 0; round < 6; round++) {
      var trimmed = stripTrailing(keyword);
      var pref = stripPrefix(trimmed, verbsUsed);
      verbsUsed += pref.verbs;
      trimmed = stripSuffix(pref.text);
      if (trimmed === keyword) break;
      keyword = trimmed;
    }
    if (runeLen(keyword) < 2) return original;
    return keyword;
  };

  // 空态建议 chips：跟 MobileBot suggestionChipsFromProfile 同一把尺子
  // （current_goals → domain_expertise，雷区挡住的不要出）。
  root.mbotSuggestionChipsFromProfile = function (doc, fallback) {
    var base = Array.isArray(fallback) ? fallback.slice() : [];
    var dims = doc && doc.dimensions;
    if (!dims || typeof dims !== "object") return base;
    var taboos = [];
    var tabooLive = root.mbotProfileDimLiveValues(dims.taboos, "taboos");
    for (var i = 0; i < tabooLive.length; i++) {
      // Fold to keyword before contains-match (desktop Blocked list parity).
      var kw = root.mbotProfileTabooKeyword(tabooLive[i]);
      var t = String(kw || tabooLive[i] || "").trim().toLowerCase();
      if (t) taboos.push(t);
    }
    function blocked(text) {
      var lower = String(text || "").toLowerCase();
      for (var j = 0; j < taboos.length; j++) {
        if (taboos[j] && lower.indexOf(taboos[j]) >= 0) return true;
      }
      return false;
    }
    var out = [];
    function take(key) {
      if (out.length >= 3) return;
      var live = root.mbotProfileDimLiveValues(dims[key], key);
      for (var k = 0; k < live.length && out.length < 3; k++) {
        var text = live[k];
        if (!text || blocked(text) || out.indexOf(text) >= 0) continue;
        out.push(text);
      }
    }
    take("current_goals");
    take("domain_expertise");
    if (!out.length) {
      return base.filter(function (item) { return !blocked(item); });
    }
    return out.slice(0, 3);
  };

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
      engine: "引擎", url: "地址", api_key: "密钥", model_name: "模型名",
      // 用户画像存储维度（与 corelib/user DimensionNames / 中文别名对齐）
      communication_style: "沟通方式",
      work_patterns: "办事偏好",
      delivery_preferences: "交付偏好",
      domain_expertise: "领域与专长",
      technical_level: "技术水平",
      preferred_languages: "偏好语言",
      tool_preferences: "工具偏好",
      current_goals: "当前主线与目标",
      taboos: "雷区与禁忌",
      collaboration_rhythm: "协作节奏"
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

  // 群成员里谁的名字能对上这个前缀；多于 1 名成员且前缀匹配 all 时支持 @all。
  root.mbotMentionCandidates = function (query, members) {
    var q = String(query || "").trim().toLowerCase();
    var list = members || [];
    var showAll = list.length > 1 && "all".indexOf(q) === 0;
    var out = [];
    if (showAll) {
      out.push({ id: "all", name: "all" });
    }
    for (var i = 0; i < list.length; i++) {
      var m = list[i] || {};
      var name = String(m.name || "");
      var id = String(m.id || "");
      if (!name && !id) continue;
      if (showAll && id === "all") continue;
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

  // ---------- 电脑画面上的键鼠（h264 输入通道） ----------

  // 画面的指针坐标按视频尺寸归一化到 0..1，黑边（object-fit:contain 的
  // letterbox）不算在内。服务端再乘回设备像素。
  root.mbotSurfacePoint = function (rect, videoW, videoH, clientX, clientY) {
    var w = Number(videoW) || 0, h = Number(videoH) || 0;
    if (!rect || w <= 0 || h <= 0) return { x: 0, y: 0 };
    var shownW = Number(rect.width) || 0, shownH = Number(rect.height) || 0;
    if (!shownW || !shownH) return { x: 0, y: 0 };
    var s = Math.min(shownW / w, shownH / h) || 1;
    var ox = (shownW - w * s) / 2;
    var oy = (shownH - h * s) / 2;
    var x = (Number(clientX) || 0) - (Number(rect.left) || 0) - ox;
    var y = (Number(clientY) || 0) - (Number(rect.top) || 0) - oy;
    return {
      x: Math.min(1, Math.max(0, x / (w * s))),
      y: Math.min(1, Math.max(0, y / (h * s)))
    };
  };

  // 浏览器 button 序号 -> 通道的鼠标键序号（1 左 2 中 3 右，8/9 是侧键）。
  root.mbotH264Button = function (button) {
    var known = { 0: 1, 1: 2, 2: 3, 3: 8, 4: 9 };
    return known[Number(button)] || 0;
  };

  // 键盘事件的 code 原样上送；Mac 的 Meta 当作 Control 用。
  root.mbotH264KeyCode = function (code, isMac) {
    var key = String(code || "");
    if (isMac && key === "MetaLeft") return "ControlLeft";
    if (isMac && key === "MetaRight") return "ControlRight";
    return key;
  };

  // 待发队列：连续 move 只留最后一个，凑一批随微任务发出去。
  root.mbotH264Queue = function (pending, event) {
    var list = (pending || []).slice();
    if (event && event.t === "move" && list.length && list[list.length - 1].t === "move") {
      list[list.length - 1] = event;
      return list;
    }
    list.push(event);
    return list;
  };

  // ---------- 电脑面板的内容 ----------

  // 电脑 tab 顶部那一行字。有租约就讲租约，没有就讲正在观看。
  root.mbotStageStatus = function (view, lease) {
    if (lease === "you") return "你在控制";
    if (lease === "bot") return "Bot 正在操作";
    if (lease === "human") return "其他人在控制";
    return "正在观看桌面";
  };

  var mbotPlaceholderStepLabels = {
    "awaiting execution": true,
    "continue execution": true,
    "running": true,
    "verifying the result": true,
    "waiting for your answer": true,
    "waiting for manual review": true,
    "waiting for the machine to come back": true,
    "waiting for the external job": true,
    "waiting for the next scheduled timer": true,
    "waiting for execution resource": true,
    "waiting for the worker to come back": true,
    "paused by you": true
  };

  function mbotCleanStepLabel(raw) {
    var text = String(raw || "").trim();
    if (!text) return "";
    if (mbotPlaceholderStepLabels[text.toLowerCase()]) return "";
    return text;
  }

  // 一次运行的步骤文案，跟图形界面的任务行同一套口径。
  root.mbotRunStepText = function (run) {
    run = run || {};
    var waitReason = String(run.commitment_wait_reason || "").trim().toLowerCase();
    var st = String(run.commitment_status || run.status || "").trim().toLowerCase();
    if (st !== "in_progress" && st !== "completed" && st !== "closed") {
      if (run.waiting_for_user || waitReason === "user_input" || waitReason === "manual_review") return "等你回复";
    }
    if (run.paused || waitReason === "user_pause") return "已暂停";
    var parts = [];
    var step = mbotCleanStepLabel(run.step);
    var nextStep = mbotCleanStepLabel(run.next_step);
    if (step) parts.push(step);
    if (nextStep && nextStep !== step) parts.push("接着：" + nextStep);
    return parts.join("，");
  };

  // 一次运行的状态色：成功绿、失败红、等待黄、其余蓝。
  root.mbotRunTone = function (status) {
    var key = String(status || "").trim().toLowerCase();
    if (key === "succeeded" || key === "completed" || key === "done" || key === "finished") return "ok";
    if (key === "failed" || key === "error" || key === "canceled" || key === "cancelled") return "bad";
    if (key === "waiting" || key === "waiting_for_user" || key === "pending" || key === "paused" || key === "queued") return "hold";
    return "run";
  };

  // 详情 tab 的行。bot 是机器人记录，view 是最近一次电脑画面应答。
  root.mbotDetailRows = function (bot, view) {
    bot = bot || {};
    view = view || {};
    var rows = [];
    var state = root.mbotDesktopEmptyKind(view.desktop_state) ? "没开着" : "开着";
    if (view.desktop_state) rows.push({ name: "状态", value: state });
    rows.push({ name: "设备类型", value: root.mbotDeviceTypeLabel(bot) || "—" });
    var mode = String(bot.desktop_mode || "shared");
    if (mode === "isolated") mode = "独立桌面";
    else if (mode === "none") mode = "没有桌面";
    else mode = "共享桌面";
    rows.push({ name: "桌面模式", value: mode });
    var place = String(bot.computer_node_id || bot.node_id || "").trim();
    rows.push({ name: "电脑位置", value: place ? place : "云端电脑" });
    if (bot.created_at) rows.push({ name: "创建时间", value: root.mbotClock(bot.created_at) });
    if (bot.description) rows.push({ name: "说明", value: bot.description });
    return rows;
  };

  // 设备类型的叫法，电脑面板的详情行和机器人列表共用。
  root.mbotDeviceTypeLabel = function (bot) {
    var kind = String((bot && bot.desktop_type) || "");
    if (kind === "android_phone") return "手机";
    if (kind === "android_tablet") return "平板";
    if (kind === "ios_simulator") return "iOS 模拟器";
    if (kind === "host") return "硬件电脑";
    if (kind === "macos") return "Mac";
    if (kind === "windows") return "Windows (PocketNT)";
    if (kind === "linux" || kind === "") return "电脑";
    return "";
  };

  // ---------- 聊天区的渲染 ----------

  // 助手的回复里「---」独占一行是分段的口令：一段一个气泡，最多四段。
  // 代码围栏里的 --- 不算数，空段丢掉。
  root.mbotBotBeats = function (text) {
    var beats = [];
    var current = [];
    var fenceMarker = "";
    var lines = String(text || "").split("\n");
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i];
      var markerMatch = /^(?:`{3,}|~{3,})/.exec(line.replace(/^\s+/, ""));
      var marker = markerMatch ? markerMatch[0] : "";
      if (!fenceMarker && marker) fenceMarker = marker;
      else if (fenceMarker && marker && marker[0] === fenceMarker[0] && marker.length >= fenceMarker.length && line.replace(/^\s+/, "").slice(marker.length).trim() === "") fenceMarker = "";
      if (!fenceMarker && line.trim() === "---") {
        beats.push(current.join("\n").trim());
        current = [];
        continue;
      }
      current.push(line);
    }
    beats.push(current.join("\n").trim());
    var kept = [];
    for (var j = 0; j < beats.length; j++) if (beats[j]) kept.push(beats[j]);
    if (kept.length <= 1) return [text];
    if (kept.length > 4) return kept.slice(0, 3).concat([kept.slice(3).join("\n\n")]);
    return kept;
  };

  // 结构化的回复交给 markdown 渲染：列表、标题、代码围栏、链接、粗体、
  // 删除线、行内码、分隔线、表格。其余原样 pre-wrap。
  root.mbotMessageStructured = function (text) {
    var s = String(text || "");
    if (!s) return false;
    return /(^|\n)\s*(?:[-*]|\d+\.)\s+\S/.test(s)
      || /(^|\n)\s*#{1,6}[ \t]+\S/.test(s)
      || s.indexOf("```") >= 0
      || /(^|\n)\s*~{3,}/.test(s)
      || /\*\*[^*\n]+\*\*/.test(s)
      || /~~[^~\n]+~~/.test(s)
      || /`[^`\n]+`/.test(s)
      || /\[[^\]\n]+\]\([^)\n]+\)/.test(s)
      || /https?:\/\/\S+/.test(s)
      || /(^|\n)\s*([-*_])\1{2,}\s*(\n|$)/.test(s)
      || /(^|\n)\s*\|[^\n]*\n[^\n]*\|/.test(s);
  };

  // 块级解析：标题、代码围栏、分隔线、列表、表格、段落。
  // 够 Bot 回话用的那几样，不做引用嵌套和完整行内语法。缩进的子列表
  // 拍平成同级项（图形界面支持嵌套，网页版先不做——回话里很少见）。
  root.mbotMarkdownBlocks = function (text) {
    var blocks = [];
    var para = [];
    var list = null;
    var fence = null;
    var fenceLang = "";
    var fenceLines = null;
    var table = null;
    function flushPara() {
      if (para.length) { blocks.push({ kind: "p", text: para.join("\n") }); para = []; }
    }
    function flushList() {
      if (list) { blocks.push(list); list = null; }
    }
    function flushTable() {
      if (table) { blocks.push(table); table = null; }
    }
    function flushAll() { flushPara(); flushList(); flushTable(); }
    var lines = String(text || "").split("\n");
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i];
      var t = line.trim();
      var fenceMatch = /^(`{3,}|~{3,})(.*)$/.exec(t);
      if (fence) {
        if (fenceMatch && fenceMatch[1][0] === fence[0] && fenceMatch[1].length >= fence.length && !fenceMatch[2].trim()) {
          blocks.push({ kind: "pre", text: fenceLines.join("\n"), lang: fenceLang });
          fence = null;
          fenceLines = null;
        } else {
          fenceLines.push(line);
        }
        continue;
      }
      if (fenceMatch) {
        flushAll();
        fence = fenceMatch[1];
        fenceLang = fenceMatch[2].trim();
        fenceLines = [];
        continue;
      }
      if (!t) { flushAll(); continue; }
      var heading = /^(#{1,6})\s+(.+)$/.exec(t);
      if (heading) {
        flushAll();
        blocks.push({ kind: "h", level: heading[1].length, text: heading[2].replace(/\s+#+\s*$/, "").trim() });
        continue;
      }
      if (/^([-*_])\1{2,}$/.test(t)) { flushAll(); blocks.push({ kind: "rule" }); continue; }
      var item = /^([-*]|\d+\.)\s+(.+)$/.exec(t);
      if (item) {
        flushPara();
        flushTable();
        var ordered = /^\d+\.$/.test(item[1]);
        if (!list || list.ordered !== ordered) {
          flushList();
          list = { kind: "list", ordered: ordered, items: [] };
        }
        list.items.push({ text: item[2] });
        continue;
      }
      if (t.indexOf("|") >= 0) {
        var bare = t.replace(/^\|/, "").replace(/\|$/, "");
        var cells = bare.split("|").map(function (c) { return c.trim(); });
        var separator = cells.length >= 2 && cells.every(function (c) { return /^:?-{3,}:?$/.test(c); });
        if (cells.length >= 2) {
          if (separator) continue;
          flushPara();
          flushList();
          if (!table) table = { kind: "table", rows: [] };
          table.rows.push(cells);
          continue;
        }
      }
      para.push(line);
    }
    if (fence) blocks.push({ kind: "pre", text: fenceLines.join("\n"), lang: fenceLang });
    flushAll();
    return blocks;
  };

  // 行内片段：`code`、**粗体**、[文字](链接) 和裸链接。其余原样文本。
  root.mbotInlineSegs = function (text) {
    var rest = String(text || "");
    if (!rest) return [];
    var out = [];
    var last = 0;
    var re = /(`([^`\n]+)`)|(\*\*([^*\n]+)\*\*)|(\[([^\]\n]{1,80})\]\((https?:\/\/[^\s)]+)\))|(https?:\/\/[^\s<>()\[\]{}"'`\u3000-\u303f\uff01-\uff0f\uff1a-\uff20]+)/g;
    var m;
    while ((m = re.exec(rest)) !== null) {
      if (m.index > last) out.push({ t: "text", s: rest.slice(last, m.index) });
      if (m[1]) out.push({ t: "code", s: m[2] });
      else if (m[3]) out.push({ t: "b", s: m[4] });
      else if (m[5]) out.push({ t: "a", s: m[6], href: m[7] });
      else out.push({ t: "a", s: m[8], href: m[8] });
      last = m.index + m[0].length;
    }
    if (last < rest.length) out.push({ t: "text", s: rest.slice(last) });
    return out.length ? out : [{ t: "text", s: rest }];
  };

  // 输入历史：最新在前；重复的提到最前；最多 50 条。
  root.mbotHistoryPush = function (list, text) {
    var t = String(text || "").trim();
    var out = (list || []).slice();
    if (!t) return out;
    var at = out.indexOf(t);
    if (at >= 0) out.splice(at, 1);
    out.unshift(t);
    return out.slice(0, 50);
  };

  // ↑ 取更旧的一条（下标 +1），↓ 回更新的一条；没有就停在原地。
  // 返回 -1 表示回到输入框本身。
  root.mbotHistoryStep = function (list, index, dir) {
    var n = (list || []).length;
    if (!n) return -1;
    var at = typeof index === "number" && index >= 0 ? index : -1;
    var next = at + (dir < 0 ? 1 : -1);
    if (next >= n) return at;
    return next;
  };

  // 头像下的状态行：在跑的活或待确认的持久任务里有人等回复就是等，有活就是正在做，否则空闲。
  root.mbotChatStatus = function (runs) {
    var list = runs || [];
    var hasLive = false;
    var hasPaused = false;
    for (var i = 0; i < list.length; i++) {
      var run = list[i];
      if (!run || run.stale) continue;
      var status = String(run.commitment_status || run.status || "").trim().toLowerCase();
      if (status === "completed" || status === "closed" || status === "cancelled" || status === "canceled") continue;
      var waitReason = String(run.commitment_wait_reason || "").trim().toLowerCase();
      if (run.waiting_for_user || run.commitment_pending_ask || waitReason === "user_input" || waitReason === "manual_review") {
        return { tone: "waiting", text: "等你回复" };
      }
      if (run.paused === true || waitReason === "user_pause") {
        hasPaused = true;
        continue;
      }
      if ((run.run_id && (run.status === "running" || run.status === "queued")) || status === "in_progress" || status === "verifying") {
        hasLive = true;
      }
    }
    if (hasLive) return { tone: "working", text: "正在做" };
    if (hasPaused) return { tone: "idle", text: "已暂停" };
    return { tone: "idle", text: "空闲" };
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

  // ---------- 设置表单的纯计算 ----------

  // 机器人的徽章外观：颜色盘和形状与图形界面同一套（botAppearance.ts）。
  // 颜色是 #rrggbb；形状是短小写标识，服务端只认这个格式。
  root.mbotBotColors = function () {
    return ["#16a34a", "#2563eb", "#7c3aed", "#db2777", "#ea580c", "#ca8a04", "#0891b2", "#dc2626", "#4f46e5", "#475569"];
  };
  root.mbotBotShapes = function () {
    return [
      { id: "circle", label: "圆形" },
      { id: "blob", label: "圆团" },
      { id: "cloud", label: "云朵" },
      { id: "leaf", label: "叶子" },
      { id: "square", label: "方块" },
      { id: "pill", label: "胶囊" }
    ];
  };
  root.mbotBotShapeLabel = function (shape) {
    var list = root.mbotBotShapes();
    for (var i = 0; i < list.length; i++) if (list[i].id === shape) return list[i].label;
    return "";
  };
  // 建一个新机器人时的颜色：盘序里第一个没人用的；都被用了就回到盘首。
  root.mbotSuggestBotColor = function (bots) {
    var used = {};
    var list = bots || [];
    for (var i = 0; i < list.length; i++) {
      var color = list[i] && typeof list[i].color === "string" ? list[i].color.toLowerCase() : "";
      if (color) used[color] = true;
    }
    var palette = root.mbotBotColors();
    for (var j = 0; j < palette.length; j++) {
      if (!used[palette[j]]) return palette[j];
    }
    return palette[0];
  };

  // 自定义模型保存体：与后端 normalizeCustomProvider 的清洗一致 —— 名称/
  // 地址/模型去空格，地址去掉尾部斜杠，协议缺省 openai，wire_api 空值不传。
  root.mbotLLMSaveBody = function (input) {
    var trim = function (v) { return typeof v === "string" ? v.trim() : ""; };
    var body = {
      mode: "custom",
      name: trim(input && input.name),
      url: trim(input && input.url).replace(/\/+$/, ""),
      key: trim(input && input.key),
      model: trim(input && input.model),
      protocol: trim(input && input.protocol) || "openai",
      wire_api: trim(input && input.wire_api)
    };
    if (!body.wire_api) delete body.wire_api;
    return body;
  };

  // 自定义模型表单还缺什么。prev 是当前已保存的选择：
  // 名称没变且已存过密钥时，密钥允许留空（服务端沿用旧值）。
  root.mbotLLMCustomReady = function (input, prev) {
    var name = typeof (input && input.name) === "string" ? input.name.trim() : "";
    var url = typeof (input && input.url) === "string" ? input.url.trim() : "";
    var model = typeof (input && input.model) === "string" ? input.model.trim() : "";
    var key = typeof (input && input.key) === "string" ? input.key.trim() : "";
    if (!name) return "提供方名称必填";
    if (!/^https?:\/\//i.test(url)) return "服务地址要以 http(s):// 开头";
    if (!model) return "模型名必填";
    if (!key && !(prev && prev.custom && prev.sameName && prev.keySet)) {
      return "密钥必填（已保存过同名提供方时可留空沿用）";
    }
    return "";
  };

  // 默认/自定义模式下每个角色读起来的一行。rolesView 缺角色时也要给出
  // 一行「未指定」，别让表格悄悄少行。
  root.mbotLLMRoleRows = function (rolesView) {
    var labels = [
      ["foreground", "前台交互", "规划与对话"],
      ["background", "后台执行", "后台任务循环"],
      ["computer_use", "电脑操作", "截图与点击"],
      ["decision", "判定模型", "判断消息意图，默认跟随前台"],
      ["grounder", "定位模型", "可选：给电脑操作报坐标"]
    ];
    var out = [];
    var source = rolesView || {};
    for (var i = 0; i < labels.length; i++) {
      var role = source[labels[i][0]] || {};
      var model = typeof role.model === "string" ? role.model.trim() : "";
      var name = typeof role.name === "string" ? role.name.trim() : "";
      out.push({
        key: labels[i][0],
        label: labels[i][1],
        note: labels[i][2],
        provider: name,
        model: model,
        official: role.official === true,
        unused: role.unused === true,
        set: !!(model || name)
      });
    }
    return out;
  };

  // 搜索引擎保存体。rows 是表单里的每一行（含未改动的行，api_key 留空 =
  // 沿用已存密钥），服务端按整表替换保存。
  root.mbotSearchSaveBody = function (preset, mode, rows) {
    var engines = [];
    var clear = [];
    var list = rows || [];
    for (var i = 0; i < list.length; i++) {
      var row = list[i];
      if (!row || !row.id) continue;
      engines.push({
        id: row.id,
        enabled: row.enabled === true,
        priority: typeof row.priority === "number" ? row.priority : i + 1,
        api_key: typeof row.apiKey === "string" ? row.apiKey.trim() : "",
        transport: typeof row.transport === "string" ? row.transport : "",
        base_url: typeof row.baseURL === "string" ? row.baseURL : ""
      });
      if (row.clearKey) clear.push(row.id);
    }
    return { preset: preset || "", mode: mode || "", engines: engines, clear_api_key_engine_ids: clear };
  };

  // IM 保存体：只带上表单里出现过的键；密钥留空 = 沿用已存密钥（服务端
  // 口径），所以空密钥的键不进 patch。
  root.mbotIMPatchBody = function (entries) {
    var patch = {};
    var list = entries || [];
    for (var i = 0; i < list.length; i++) {
      var entry = list[i];
      if (!entry || !entry.key) continue;
      var value = entry.value;
      if (typeof value === "string") {
        value = value.trim();
        if (value === "") continue;
      }
      patch[entry.key] = value;
    }
    return { patch: patch };
  };

  // 能力设置的保存体：toggle 一台 MCP / 一个技能，删除一台 MCP / 一个技能，
  // 或者新增一台 MCP（transport http → url；stdio → command+args）。
  root.mbotCapabilityToggleBody = function (id, disabled) {
    var body = { set_disabled: {} };
    body.set_disabled[id] = disabled === true;
    return body;
  };
  root.mbotCapabilityRemoveBody = function (kind, name) {
    var body = kind === "skill" ? { remove_skills: [] } : { remove_mcp: [] };
    (kind === "skill" ? body.remove_skills : body.remove_mcp).push(name);
    return body;
  };
  root.mbotCapabilityUpsertBody = function (server) {
    var entry = {
      id: typeof (server && server.id) === "string" ? server.id.trim() : "",
      name: typeof (server && server.name) === "string" ? server.name.trim() : "",
      transport: typeof (server && server.transport) === "string" ? server.transport.trim() : ""
    };
    if (entry.transport === "http" || entry.transport === "sse") {
      entry.url = typeof (server && server.url) === "string" ? server.url.trim() : "";
    } else {
      entry.transport = "stdio";
      entry.command = typeof (server && server.command) === "string" ? server.command.trim() : "";
      if (typeof (server && server.args) === "string" && server.args.trim()) {
        entry.args = server.args.trim().split(/\s+/);
      }
    }
    var secret = typeof (server && server.secret) === "string" ? server.secret.trim() : "";
    if (secret) entry.auth_secret = secret;
    return { upsert_mcp: [entry] };
  };

  // 额度类报错认得出来：气泡下加一行「怎么办」。命中的是 Hub 的拒答文案
  // 和上游的余额文案，宽松匹配，宁可多提示一次。
  root.mbotQuotaHint = function (text) {
    var body = String(text || "");
    if (!body) return "";
    var marks = ["兑换额度", "额度已用尽", "需要有效额度", "额度不足", "额度不够", "周期限流", "Insufficient Balance", "insufficient_quota", "Insufficient Quota"];
    for (var i = 0; i < marks.length; i++) {
      if (body.indexOf(marks[i]) >= 0) return "quota";
    }
    return "";
  };

  // ---------- 电脑画面 ----------

  // 看门狗与重试的节奏。数值在这里集中，测试里也有得断言。
  root.mbotH264SilentStartMs = function () { return 10000; };
  root.mbotH264StaleFrameMs = function () { return 15000; };
  root.mbotH264MaxRetries = function () { return 3; };
  // 第 1 次立刻重连（多半是瞬时断开），之后逐次拉长。
  root.mbotH264RetryDelayMs = function (attempt) {
    var n = typeof attempt === "number" ? Math.floor(attempt) : 1;
    if (n <= 1) return 0;
    if (n === 2) return 2000;
    if (n === 3) return 5000;
    return 8000;
  };

  // handoff 页面名决定播放方式：vnc.html 才有 /h264 这条 WS；本地电脑的
  // frame-ticket 页（view.html）没有这条 WS，盲改最后一段会把 WS 打在
  // 截图接口上，握手必败。守卫与 mbotHandoffSocket 相同：直连内网地址和
  // 跨源地址都不算。其余未认识的页名一律空，走原来的兜底。
  root.mbotHandoffPageKind = function (novncUrl, pageHref) {
    if (typeof novncUrl !== "string" || !novncUrl) return "";
    if (novncUrl.indexOf("127.0.0.1") >= 0 || novncUrl.indexOf("desktopd.") >= 0 || novncUrl.indexOf(".node.invalid") >= 0) return "";
    var resolved;
    try { resolved = new URL(novncUrl, pageHref); } catch (e) { return ""; }
    if (pageHref && resolved.origin !== new URL(pageHref).origin) return "";
    if (resolved.pathname.indexOf("/api/v1/desktop-handoff/") !== 0) return "";
    var parts = resolved.pathname.split("/");
    var page = parts[parts.length - 1];
    if (page === "vnc.html") return "vnc";
    if (page === "view.html") return "page";
    return "";
  };

  root.mbotHandoffControlURL = function (novncUrl, pageHref, holding) {
    if (typeof novncUrl !== "string" || !novncUrl) return "";
    try {
      var u = new URL(novncUrl, pageHref);
      u.searchParams.set("view_only", holding ? "0" : "1");
      return u.pathname + u.search + u.hash;
    } catch (e) {
      return novncUrl;
    }
  };

  // ---------- 素材上传（与桌面端 desktopBotMaterials.ts 同协议） ----------

  root.mbotMaterialChunkBytes = 4 * 1024 * 1024;
  root.mbotMaterialHardMaxBytes = 2048 * 1024 * 1024;

  root.mbotMaterialLimitBytes = function (maxMB) {
    var mb = Math.round(Number(maxMB));
    if (!isFinite(mb) || mb < 200) return 200 * 1024 * 1024;
    if (mb > 1024) mb = 1024;
    return mb * 1024 * 1024;
  };

  root.mbotFormatFileSize = function (bytes) {
    var n = Number(bytes) || 0;
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(n < 10 * 1024 ? 1 : 0) + " KB";
    if (n < 1024 * 1024 * 1024) return (n / (1024 * 1024)).toFixed(n < 100 * 1024 * 1024 ? 1 : 0) + " MB";
    return (n / (1024 * 1024 * 1024)).toFixed(2) + " GB";
  };

  root.mbotMaterialsBlock = function (paths) {
    var list = Array.isArray(paths) ? paths : [];
    var clean = [];
    for (var i = 0; i < list.length; i++) {
      var p = String(list[i] || "").trim();
      if (p) clean.push("- " + p);
    }
    if (!clean.length) return "";
    return "[素材]\n" + clean.join("\n");
  };

  root.mbotWithMaterials = function (text, paths) {
    var clean = String(text || "").trim();
    var block = root.mbotMaterialsBlock(paths);
    if (!block) return clean;
    if (!clean) return "请查看以下素材文件：\n" + block;
    return clean + "\n\n" + block;
  };

  root.mbotMaterialChunkRequest = function (botId, uploadId, name, offset, total, dataBase64, allowOversize) {
    return {
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop/files",
      method: "POST",
      body: {
        upload_id: String(uploadId || ""),
        name: String(name || "file"),
        offset: Number(offset) || 0,
        total: Number(total) || 0,
        data: String(dataBase64 || ""),
        allow_oversize: !!allowOversize
      }
    };
  };

  // ---------- 侧边栏额度展示 ----------

  root.mbotFormatCreditBalance = function (view) {
    if (!view || typeof view !== "object" || !view.applies) {
      return { show: false, label: "", value: "", notice: "" };
    }
    if (view.unlimited || !(Number(view.limit) > 0)) {
      return { show: true, label: "免费额度", value: "无限制", notice: "" };
    }
    var rem = Number(view.remaining);
    if (!isFinite(rem) || rem < 0) rem = 0;
    var lim = Number(view.limit) || 0;
    var value = rem >= 100 ? String(Math.round(rem)) : (rem >= 10 ? rem.toFixed(1) : rem.toFixed(2));
    var notice = "";
    if (rem <= 0) notice = "empty";
    else if (lim > 0 && rem / lim <= 0.15) notice = "low";
    return { show: true, label: "免费额度", value: value, notice: notice };
  };

  // ---------- 设置页机器人卡片筛选与分页 ----------

  root.mbotBotCardsPageSize = 20;

  // 在全部 bot 卡片上按关键词筛选（名称、备注、ID、类型标签、节点、服务商、主机器人标记）。
  // 支持空格分隔的多关键词 AND 匹配，单个关键词保持子串匹配。
  root.mbotFilterBotCards = function (bots, query, typeLabelFn) {
    var list = Array.isArray(bots) ? bots : [];
    var trimmed = String(query || "").trim().toLowerCase();
    if (!trimmed) return list.slice();
    var terms = trimmed.split(/\s+/);
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var bot = list[i] || {};
      var kindLabel = typeof typeLabelFn === "function" ? typeLabelFn(bot) : "";
      var haystack = [
        bot.name,
        bot.description,
        bot.id,
        kindLabel,
        bot.node_name,
        bot.node_id,
        bot.llm_provider,
        bot.primary ? "主机器人" : "",
        bot.llm_provider_official ? "官方服务" : ""
      ].filter(Boolean).join(" ").toLowerCase();
      var matched = true;
      for (var t = 0; t < terms.length; t++) {
        if (haystack.indexOf(terms[t]) < 0) {
          matched = false;
          break;
        }
      }
      if (matched) out.push(bot);
    }
    return out;
  };

  // 先在所有 bot 卡片中筛选，再按每页 pageSize（默认 20）切片分页。
  root.mbotPaginateBotCards = function (bots, query, page, pageSize, typeLabelFn) {
    var size = Number(pageSize) > 0 ? Math.floor(Number(pageSize)) : root.mbotBotCardsPageSize;
    var filtered = root.mbotFilterBotCards(bots, query, typeLabelFn);
    var total = filtered.length;
    var totalPages = Math.max(1, Math.ceil(total / size));
    var rawPage = Math.floor(Number(page) || 1);
    var currentPage = Math.min(Math.max(1, rawPage), totalPages);
    var start = (currentPage - 1) * size;
    return {
      items: filtered.slice(start, start + size),
      total: total,
      page: currentPage,
      totalPages: totalPages,
      pageSize: size
    };
  };

})(typeof window !== "undefined" ? window : this);
