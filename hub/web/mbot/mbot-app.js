(function () {
  var state = {
    step: "tenant",
    tenantId: "",
    contact: "",
    kind: "email",
    bots: [],
    selected: "",
    after: 0,
    seen: {},
    rooms: { bot: false, rooms: false, knownTrue: false, failedClosed: false },
    roomId: "",
    roomName: "",
    hiddenAt: 0,
    computerOpen: true,
    listOpen: true,
    roomsOpen: false,
    frameToken: "",
    frameBot: "",
    pictureSocket: null
  };

  function $(id) { return document.getElementById(id); }
  function api(path, options) {
    options = options || {};
    options.credentials = "same-origin";
    options.headers = options.headers || {};
    return fetch(path, options);
  }
  function json(path, body, method) {
    return api(path, {
      method: method || "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body || {})
    }).then(function (res) {
      return res.json().then(function (data) { return { status: res.status, data: data }; });
    });
  }

  function showLogin(step) {
    state.step = step;
    $("screen-tenant").classList.toggle("hidden", step !== "tenant");
    $("screen-contact").classList.toggle("hidden", step !== "contact");
    $("screen-code").classList.toggle("hidden", step !== "code");
    $("login-back").classList.toggle("hidden", step === "tenant");
    $("login-error").textContent = "";
  }

  function loginError(data) {
    var code = data && (data.code || data.error);
    var messages = {
      TENANT_REQUIRED: "请填写工作区",
      TENANT_MISMATCH: "这个账号不在你填的工作区里",
      TENANT_AMBIGUOUS: "这个邮箱对应多个工作区",
      EMAIL_ROUTED_TO_ANOTHER_HUB: "这个账号在另一台 Hub 上",
      ACCOUNT_NOT_FOUND: "没有这个账号",
      INVALID_VERIFY_CODE: "验证码不对",
      VERIFY_LOCKED: "验证码错太多次，请重新获取",
      RATE_LIMITED: "请稍后再获取验证码"
    };
    $("login-error").textContent = messages[code] || (data && data.message) || "没能登录";
  }

  $("login-card").addEventListener("submit", function (event) {
    event.preventDefault();
    if (state.step === "tenant") {
      state.tenantId = $("mbot-tenant").value.trim();
      if (!state.tenantId) { loginError({ code: "TENANT_REQUIRED" }); return; }
      localStorage.setItem("maclawMbotLastTenant", state.tenantId);
      showLogin("contact");
      return;
    }
    if (state.step === "contact") {
      state.contact = $("mbot-contact").value.trim();
      state.kind = state.contact.indexOf("@") >= 0 ? "email" : "phone";
      var payload = { tenant_id: state.tenantId };
      var path = "/api/mbot/auth/email/send-code";
      if (state.kind === "email") payload.email = state.contact;
      else { payload.phone_number = state.contact; path = "/api/mbot/auth/phone/send-code"; }
      json(path, payload).then(function (res) {
        if (res.status >= 400 || !res.data.ok) { loginError(res.data); return; }
        showLogin("code");
      }).catch(function () { loginError({ message: "网络不通" }); });
      return;
    }
    var verifyPath = state.kind === "email" ? "/api/mbot/auth/email/verify" : "/api/mbot/auth/phone/verify";
    var verifyBody = { tenant_id: state.tenantId, verify_code: $("mbot-code").value.trim() };
    if (state.kind === "email") verifyBody.email = state.contact;
    else verifyBody.phone_number = state.contact;
    json(verifyPath, verifyBody).then(function (res) {
      if (res.status >= 400 || !res.data.ok) { loginError(res.data); return; }
      enterApp();
    }).catch(function () { loginError({ message: "网络不通" }); });
  });
  $("login-back").addEventListener("click", function () {
    showLogin(state.step === "code" ? "contact" : "tenant");
  });

  function applyLayout() {
    var mode = mbotLayoutMode(window.innerWidth);
    var shell = $("app");
    shell.dataset.layout = mode;
    if (mode === "phone" && state.layout !== "phone") {
      state.listOpen = false;
      state.computerOpen = false;
    }
    state.layout = mode;
    shell.dataset.list = state.listOpen ? "open" : "closed";
    shell.dataset.computer = state.computerOpen ? "open" : "closed";
    $("list-open").classList.toggle("hidden", mode !== "phone" || state.listOpen);
  }

  function selectedBot() {
    for (var i = 0; i < state.bots.length; i++) if (state.bots[i].id === state.selected) return state.bots[i];
    return null;
  }

  function renderBots() {
    var host = $("bot-rows");
    host.textContent = "";
    var sorted = mbotSortBots(state.bots, document.documentElement.lang);
    sorted.forEach(function (bot) {
      var button = document.createElement("button");
      button.type = "button";
      button.className = "bot-row" + (bot.id === state.selected ? " is-selected" : "");
      var name = document.createElement("span");
      name.textContent = bot.name || bot.id;
      button.appendChild(name);
      if (state.seen[bot.id]) {
        var mark = document.createElement("small");
        mark.className = "unread";
        mark.textContent = "有未看的消息";
        button.appendChild(mark);
      }
      button.addEventListener("click", function () {
        state.selected = bot.id;
        state.seen[bot.id] = false;
        state.after = 0;
        if (mbotLayoutMode(window.innerWidth) === "phone") state.listOpen = false;
        $("chat-title").textContent = bot.name || bot.id;
        $("thread").textContent = "";
        refreshRooms();
        renderBots();
        applyLayout();
        openComputer();
        pollConversation();
      });
      host.appendChild(button);
    });
  }

  function renderRows(entries) {
    var rows = mbotVisibleRows(entries);
    var thread = $("thread");
    rows.forEach(function (row) {
      var bubble = document.createElement("div");
      bubble.className = "bubble";
      bubble.textContent = row.text || "";
      if (row.attachmentNote) {
        var note = document.createElement("div");
        note.textContent = row.attachmentNote;
        bubble.appendChild(note);
      }
      if (row.askOptions) {
        var ask = document.createElement("div");
        ask.className = "ask";
        row.askOptions.forEach(function (option) {
          var choice = document.createElement("button");
          choice.type = "button";
          choice.textContent = String(option);
          choice.addEventListener("click", function () { sendText(String(option)); });
          ask.appendChild(choice);
        });
        if (row.takeover) {
          var take = document.createElement("button");
          take.type = "button";
          take.textContent = "打开电脑";
          take.addEventListener("click", function () {
            state.computerOpen = true;
            applyLayout();
            openComputer();
          });
          ask.appendChild(take);
        }
        bubble.appendChild(ask);
      }
      thread.appendChild(bubble);
    });
    thread.scrollTop = thread.scrollHeight;
  }

  function sendText(text) {
    if (!state.selected || !text) return;
    var mine = document.createElement("div");
    mine.className = "bubble mine";
    mine.textContent = text;
    $("thread").appendChild(mine);
    json("/api/v1/bots/" + encodeURIComponent(state.selected) + "/messages", { text: text });
  }

  $("composer").addEventListener("submit", function (event) {
    event.preventDefault();
    var text = $("composer-text").value.trim();
    $("composer-text").value = "";
    sendText(text);
  });

  var conversationTimer = 0;
  function pollConversation() {
    window.clearTimeout(conversationTimer);
    if (!state.selected || !mbotShouldPoll(hiddenFor())) return;
    var poll = mbotConversationPoll(state.selected, state.after);
    var controller = new AbortController();
    state.conversationAbort = controller;
    api(poll.url, { signal: controller.signal }).then(function (res) { return res.json(); }).then(function (page) {
      var entries = (page && page.entries) || [];
      if (page && page.next) state.after = page.next;
      var visible = mbotVisibleRows(entries);
      if (document.hidden && visible.length) state.seen[state.selected] = true;
      renderRows(entries);
      renderBots();
    }).catch(function () {}).then(function () {
      conversationTimer = window.setTimeout(pollConversation, 400);
    });
  }

  function closePicture() {
    window.clearTimeout(state.frameTimer);
    if (state.pictureSocket) {
      state.pictureSocket.onmessage = null;
      try { state.pictureSocket.close(); } catch (err) {}
      state.pictureSocket = null;
    }
    if (state.h264Close) {
      state.h264Close();
      state.h264Close = null;
    }
  }

  function showAsleep(botId) {
    var stage = $("computer-stage");
    if (stage.dataset.wake === botId) return;
    stage.textContent = "";
    stage.dataset.wake = botId;
    var box = document.createElement("div");
    box.className = "computer-empty";
    var note = document.createElement("p");
    note.textContent = mbotDesktopAsleepCopy();
    var button = document.createElement("button");
    button.type = "button";
    button.className = "primary";
    button.textContent = "唤醒";
    button.addEventListener("click", function () {
      var wake = mbotDesktopWake(botId);
      button.disabled = true;
      json(wake.url, wake.body).then(function () {
        stage.dataset.wake = "";
        state.frameToken = "";
        openComputer();
      }).catch(function () { button.disabled = false; });
    });
    box.appendChild(note);
    box.appendChild(button);
    stage.appendChild(box);
  }

  function paintFrame(dataURL) {
    var stage = $("computer-stage");
    stage.dataset.wake = "";
    var img = stage.querySelector("img.frame");
    if (!img) {
      stage.textContent = "";
      img = document.createElement("img");
      img.className = "frame";
      img.alt = "";
      stage.appendChild(img);
    }
    img.src = dataURL;
  }

  function attachH264(canvas, socket) {
    var ctx = canvas.getContext("2d");
    var decoder = null;
    var needKey = true;
    function resetDecoder() {
      try { if (decoder && decoder.state !== "closed") decoder.close(); } catch (err) {}
      decoder = null;
      needKey = true;
    }
    function onVideo(buf) {
      var split;
      try { split = mbotH264VideoMessage(buf); } catch (err) { return; }
      var h = split.h || {};
      var data = split.data;
      if (typeof VideoDecoder === "undefined" || typeof EncodedVideoChunk === "undefined") return;
      if (!decoder || decoder.state === "closed") {
        if (!h.key) return;
        decoder = new VideoDecoder({
          output: function (frame) {
            try {
              if (canvas.width !== frame.displayWidth) canvas.width = frame.displayWidth;
              if (canvas.height !== frame.displayHeight) canvas.height = frame.displayHeight;
              ctx.drawImage(frame, 0, 0);
              canvas.dataset.live = "1";
            } finally {
              window.setTimeout(function () { frame.close(); }, 30);
            }
          },
          error: function () { resetDecoder(); }
        });
        try {
          decoder.configure({
            codec: h.codec || "avc1.42C029",
            optimizeForLatency: true,
            hardwareAcceleration: "no-preference"
          });
        } catch (err) { resetDecoder(); return; }
        needKey = true;
      }
      if (needKey && !h.key) return;
      if (decoder.decodeQueueSize > 4 && !h.key) { needKey = true; return; }
      if (h.key) needKey = false;
      try {
        decoder.decode(new EncodedVideoChunk({
          type: h.key ? "key" : "delta",
          timestamp: h.ts || 0,
          data: data
        }));
      } catch (err) { resetDecoder(); }
    }
    socket.binaryType = "arraybuffer";
    socket.onmessage = function (event) {
      if (event.data instanceof ArrayBuffer) onVideo(event.data);
    };
    return resetDecoder;
  }

  function openComputer() {
    closePicture();
    var stage = $("computer-stage");
    stage.textContent = "";
    stage.dataset.wake = "";
    stage.onpointerdown = null;
    var bot = selectedBot();
    if (!bot || bot.desktop_mode === "none" || bot.desktop_type === "none") {
      stage.textContent = mbotNoComputerCopy();
      return;
    }
    if (state.frameBot !== bot.id) {
      state.frameToken = "";
      state.frameBot = bot.id;
    }
    var pointer = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap" });
    if (pointer) {
      stage.textContent = "正在读取这台设备的画面";
      stage.onpointerdown = function (event) {
        if (event.target && event.target.closest && event.target.closest("button")) return;
        var body = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap", x: event.offsetX, y: event.offsetY });
        if (!body) return;
        json(body.url, body.body);
      };
      pollFrame(bot.id);
      return;
    }
    api("/api/v1/bots/" + encodeURIComponent(bot.id) + "/desktop").then(function (res) { return res.json(); }).then(function (view) {
      if (state.selected !== bot.id) return;
      var socketURL = mbotPictureSocket(view, window.location.href);
      if (mbotDesktopNeedsWake(view && view.desktop_state) || !socketURL) {
        showAsleep(bot.id);
        return;
      }
      stage.textContent = "";
      var canvas = document.createElement("canvas");
      stage.appendChild(canvas);
      var socket = new WebSocket(socketURL);
      state.pictureSocket = socket;
      state.h264Close = attachH264(canvas, socket);
    }).catch(function () { stage.textContent = mbotNoComputerCopy(); });
  }

  function pollFrame(botId) {
    window.clearTimeout(state.frameTimer);
    if (!mbotShouldPoll(hiddenFor())) return;
    if (state.selected !== botId) return;
    json("/api/v1/bots/" + encodeURIComponent(botId) + "/desktop/frame", mbotFrameRequest(state.frameToken)).then(function (res) {
      if (state.selected !== botId) return;
      var view = mbotFrameView(res.data || {});
      if (view.frameToken) state.frameToken = view.frameToken;
      if (view.empty) { showAsleep(botId); return; }
      if (view.dataURL) paintFrame(view.dataURL);
    }).catch(function () {});
    state.frameTimer = window.setTimeout(function () { pollFrame(botId); }, mbotFramePollIntervalMs());
  }

  function refreshRooms() {
    var bot = selectedBot();
    api("/api/v1/bots/collab-features").then(function (res) {
      if (!res.ok) {
        state.rooms = mbotRoomsState(state.rooms, { bot: !!bot, ok: false });
      } else {
        return res.json().then(function (data) {
          state.rooms = mbotRoomsState(state.rooms, { bot: !!bot, ok: true, rooms: !!(data && data.rooms) });
        });
      }
    }).catch(function () {
      state.rooms = mbotRoomsState(state.rooms, { bot: !!bot, ok: false });
    }).then(function () {
      $("open-rooms").classList.toggle("hidden", !mbotRoomsShown(state.rooms));
    });
  }

  function renderRooms(list) {
    var host = $("room-list");
    host.textContent = "";
    if (!list || !list.length) {
      host.textContent = mbotRoomsEmptyCopy();
      return;
    }
    list.forEach(function (room) {
      var button = document.createElement("button");
      button.type = "button";
      button.className = "room-row";
      button.textContent = room.name || room.id;
      button.addEventListener("click", function () {
        state.roomId = room.id;
        state.roomName = room.name || "";
        pollRoom();
      });
      host.appendChild(button);
    });
  }

  function loadRooms() {
    api("/api/v1/bot-rooms").then(function (res) { return res.json(); }).then(function (data) {
      renderRooms((data && (data.rooms || data.items)) || []);
    }).catch(function () { renderRooms([]); });
  }

  function pollRoom() {
    window.clearTimeout(state.roomTimer);
    if (!state.roomId || !state.roomsOpen || !mbotShouldPoll(hiddenFor())) return;
    var request = mbotSaidRequest(state.roomId);
    api(request.url).then(function (res) { return res.json(); }).then(function (data) {
      var host = $("room-thread");
      var items = (data && (data.items || data.messages)) || [];
      items.forEach(function (item) {
        if (item && item.id && host.querySelector('[data-id="' + item.id + '"]')) return;
        var bubble = document.createElement("div");
        bubble.className = "bubble";
        if (item && item.id) bubble.dataset.id = item.id;
        bubble.textContent = (item && (item.text || item.content)) || "";
        host.appendChild(bubble);
      });
    }).catch(function () {});
    state.roomTimer = window.setTimeout(pollRoom, 4000);
  }

  $("room-composer").addEventListener("submit", function (event) {
    event.preventDefault();
    var name = $("room-name").value.trim();
    var text = $("room-text").value.trim();
    if (!state.roomId) {
      json("/api/v1/bot-rooms", { name: name || "群聊", members: state.selected ? [state.selected] : [] }).then(function (res) {
        var room = res.data && (res.data.room || res.data);
        if (room && room.id) { state.roomId = room.id; state.roomName = room.name || name; loadRooms(); }
      });
      return;
    }
    var body = mbotRoomPutBody({ name: state.roomName }, { name: name || state.roomName });
    if (body.name) {
      json("/api/v1/bot-rooms/" + encodeURIComponent(state.roomId), body, "PUT").then(function () { state.roomName = body.name; });
    }
    if (!text) return;
    var mine = document.createElement("div");
    mine.className = "bubble mine";
    mine.textContent = text;
    $("room-thread").appendChild(mine);
    $("room-text").value = "";
    json("/api/v1/bot-rooms/" + encodeURIComponent(state.roomId) + "/messages", { text: text });
  });

  function hiddenFor() {
    if (!document.hidden) return 0;
    if (!state.hiddenAt) state.hiddenAt = Date.now();
    return Date.now() - state.hiddenAt;
  }
  document.addEventListener("visibilitychange", function () {
    if (document.hidden) {
      state.hiddenAt = Date.now();
      if (state.conversationAbort) state.conversationAbort.abort();
      window.clearTimeout(conversationTimer);
      window.clearTimeout(state.frameTimer);
      window.clearTimeout(state.roomTimer);
      return;
    }
    state.hiddenAt = 0;
    pollConversation();
    pollRoom();
    var bot = selectedBot();
    if (bot && mbotPointerInput(bot.desktop_type, bot.id, {})) pollFrame(bot.id);
  });

  function onEscape() {
    var target = mbotEscapeTarget({ roomsOpen: state.roomsOpen, computerOpen: state.computerOpen, listOpen: state.listOpen });
    if (target === "rooms") { state.roomsOpen = false; $("rooms").classList.add("hidden"); return; }
    if (target === "computer") { state.computerOpen = false; applyLayout(); return; }
    if (target === "list") { state.listOpen = false; applyLayout(); }
  }
  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") onEscape();
  });

  $("list-close").addEventListener("click", function () { state.listOpen = false; applyLayout(); });
  $("list-open").addEventListener("click", function () { state.listOpen = true; applyLayout(); });
  $("computer-close").addEventListener("click", function () { state.computerOpen = false; closePicture(); applyLayout(); });
  $("computer-toggle").addEventListener("click", function () {
    state.computerOpen = !state.computerOpen;
    applyLayout();
    if (state.computerOpen) openComputer();
    else closePicture();
  });
  $("open-rooms").addEventListener("click", function () {
    state.roomsOpen = true;
    $("rooms").classList.remove("hidden");
    loadRooms();
  });
  $("rooms-close").addEventListener("click", function () { state.roomsOpen = false; $("rooms").classList.add("hidden"); });

  function renderSettings(page) {
    var pages = mbotSettingsPages();
    var nav = $("settings-nav");
    nav.textContent = "";
    pages.forEach(function (item) {
      var button = document.createElement("button");
      button.type = "button";
      button.className = "settings-item";
      button.textContent = item.label;
      button.addEventListener("click", function () { renderSettings(item.id); });
      nav.appendChild(button);
    });
    var current = page || "account";
    var title = "设置";
    pages.forEach(function (item) { if (item.id === current) title = item.label; });
    $("settings-title").textContent = title;
    var body = $("settings-body");
    body.textContent = "";
    if (current === "account") {
      var out = document.createElement("button");
      out.type = "button";
      out.className = "primary";
      out.textContent = "退出";
      out.addEventListener("click", function () {
        api("/api/mbot/auth/logout", { method: "POST" }).then(function () { location.reload(); });
      });
      body.appendChild(out);
      return;
    }
    if (current === "credits") {
      api("/api/v1/bots/credits").then(function (res) { return res.json(); }).then(function (data) {
        body.textContent = JSON.stringify(data);
      });
      return;
    }
    if (current === "computer") {
      api("/api/v1/bots/desktop-node").then(function (res) { return res.json(); }).then(function (data) {
        var rows = mbotSelectableComputers(data.items || data.nodes || data || []);
        rows.forEach(function (row) {
          var line = document.createElement("div");
          line.textContent = row.name || row.id || row.server_id || "";
          body.appendChild(line);
        });
      });
      return;
    }
    if (current === "network") {
      var bot = selectedBot();
      var note = document.createElement("p");
      note.textContent = bot ? "正在看「" + (bot.name || bot.id) + "」的出网。" : "先在列表里选一个机器人。";
      body.appendChild(note);
      if (!bot) return;
      var route = document.createElement("input");
      route.placeholder = "direct / smart / proxy / custom / relay / default";
      var save = document.createElement("button");
      save.type = "button";
      save.className = "primary";
      save.textContent = "保存";
      var result = document.createElement("p");
      save.addEventListener("click", function () {
        json("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network", { route: route.value.trim() }, "PUT").then(function (res) {
          var code = (res.data && res.data.code) || mbotNetworkFailure(res.status);
          result.textContent = res.status + (code ? " " + code : "");
        });
      });
      body.appendChild(route);
      body.appendChild(save);
      body.appendChild(result);
      api("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network").then(function (res) { return res.json(); }).then(function (data) {
        if (data && data.route) route.value = data.route;
      }).catch(function () {});
      return;
    }
    var loads = {
      bots: "/api/v1/bots",
      model: "/api/v1/bots/llm",
      capability: "/api/v1/bots/capabilities",
      permission: "/api/v1/bots/control-mode",
      search: "/api/v1/bots/search-engines",
      im: "/api/v1/bots/im-settings",
      schedule: state.selected ? "/api/v1/bots/" + encodeURIComponent(state.selected) + "/schedules" : ""
    };
    if (!loads[current]) { body.textContent = title; return; }
    api(loads[current]).then(function (res) { return res.json(); }).then(function (data) {
      var pre = document.createElement("pre");
      pre.textContent = JSON.stringify(data, null, 2);
      body.appendChild(pre);
    }).catch(function () { body.textContent = "读不到这一页"; });
  }

  $("open-settings").addEventListener("click", function () {
    $("settings").classList.remove("hidden");
    renderSettings("account");
  });
  $("settings-close").addEventListener("click", function () { $("settings").classList.add("hidden"); });

  function enterApp() {
    $("login").classList.add("hidden");
    $("app").classList.remove("hidden");
    applyLayout();
    api("/api/v1/bots").then(function (res) { return res.json(); }).then(function (data) {
      state.bots = (data && (data.items || data.bots)) || [];
      renderBots();
    });
  }

  window.addEventListener("resize", applyLayout);
  var remembered = localStorage.getItem("maclawMbotLastTenant");
  if (remembered) $("mbot-tenant").value = remembered;
  api("/api/mbot/session").then(function (res) {
    if (res.status === 401) { showLogin("tenant"); return; }
    if (!res.ok) { showLogin("tenant"); return; }
    enterApp();
  }).catch(function () { showLogin("tenant"); });
})();
