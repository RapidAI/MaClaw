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

  root.mbotPresentRow = function (entry) {
    if (!entry || entry.kind === "run" || entry.kind === "activity" || entry.kind !== "message") return null;
    var data = parseData(entry);
    if (isToolRow(data)) return null;
    var ask = data.askUser || data.ask_user || null;
    var unresolved = !!(ask && ask.options && ask.options.length && !ask.answered && !ask.answer && !data.answered);
    var takeover = unresolved && !!(data.attention_reason || data.attentionReason || ask.takeover || data.handoff);
    return {
      id: entry.id,
      kind: "message",
      text: data.content || data.text || "",
      attachmentNote: attachmentNote(data),
      askOptions: unresolved ? ask.options.slice() : null,
      takeover: takeover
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

  root.mbotRoomsEmptyCopy = function () {
    return "还没有群聊";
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
  root.mbotDesktopWake = function (botId) {
    return {
      method: "POST",
      url: "/api/v1/bots/" + encodeURIComponent(botId || "") + "/desktop",
      body: { wake: true }
    };
  };
})(typeof window !== "undefined" ? window : this);
