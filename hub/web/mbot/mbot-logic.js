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
      kind: "message",
      role: data.role === "user" || data.role === "assistant" ? data.role : "",
      text: data.content || data.text || "",
      failed: data.failed === true,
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

  root.mbotSortBots = function (bots, lang) {
    var locale = "zh-Hans-CN-u-co-pinyin";
    if (lang && String(lang).toLowerCase().indexOf("hant") >= 0) locale = "zh-Hant-TW-u-co-pinyin";
    var collator = new Intl.Collator(locale, { numeric: true, sensitivity: "base" });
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
      { id: "model", label: "模型" },
      { id: "network", label: "网络" },
      { id: "capability", label: "能力与上传" },
      { id: "permission", label: "权限" },
      { id: "search", label: "搜索引擎" },
      { id: "im", label: "IM" },
      { id: "schedule", label: "定时任务" },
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

  root.mbotRoomNearBottom = function (thread) {
    if (!thread) return false;
    var height = thread.scrollHeight || 0;
    var top = thread.scrollTop || 0;
    var client = thread.clientHeight || 0;
    return height - top - client < 80;
  };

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
  root.mbotDesktopEmptyKind = function (desktopState) {
    if (desktopState === "unavailable") return "unavailable";
    if (desktopState === "asleep" || desktopState === "display_stopped") return "asleep";
    return "";
  };
})(typeof window !== "undefined" ? window : this);
