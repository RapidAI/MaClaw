(function () {
  var state = {
    step: "contact",
    // The working workspace: what verify echoes. tenantSource says where it
    // came from — "url"/"picked"/"typed" are the operator's explicit choice
    // and get sent; "single" is this hub's only workspace; "resolved" came
    // back on a send-code ack; "remembered" is last time's value. Email
    // omits the workspace unless it is explicit — the server resolves the
    // email itself. Phone has no resolver, so any source works for it.
    tenantId: "",
    tenantSource: "",
    tenantBase: "",
    baseSource: "",
    tenants: [],
    pendingContact: "",
    lastContact: "",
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
    pictureSocket: null,
    watchBot: "",
    watchEpoch: 0,
    watchSeq: 0
  };

  function $(id) { return document.getElementById(id); }
  function api(path, options) {
    options = options || {};
    options.credentials = "same-origin";
    options.headers = options.headers || {};
    return fetch(path, options);
  }
  function json(path, body, method, options) {
    options = options || {};
    return api(path, {
      method: method || "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body || {}),
      signal: options.signal
    }).then(function (res) {
      return res.json().then(function (data) { return { status: res.status, data: data }; });
    });
  }

  function showLogin(step) {
    state.step = step;
    document.documentElement.dataset.step = step;
    $("screen-tenant").classList.toggle("hidden", step !== "tenant");
    $("screen-contact").classList.toggle("hidden", step !== "contact");
    $("screen-code").classList.toggle("hidden", step !== "code");
    $("login-back").classList.toggle("hidden", step === "contact");
    $("login-error").textContent = "";
  }

  // ?tenant_id= from shared links — card_store and get-credits use the same
  // parameter. Parsed by hand so the page never depends on URLSearchParams
  // being in the realm.
  function mbotQueryParam(href, name) {
    var query = String(href || "").split("?")[1];
    if (!query) return "";
    var pairs = query.split("#")[0].split("&");
    for (var i = 0; i < pairs.length; i++) {
      var pair = pairs[i];
      var eq = pair.indexOf("=");
      if (eq < 0) continue;
      if (decodeURIComponent(pair.slice(0, eq)) !== name) continue;
      try { return decodeURIComponent(pair.slice(eq + 1).replace(/\+/g, " ")); } catch (err) { return pair.slice(eq + 1); }
    }
    return "";
  }

  function tenantName(id) {
    var rows = state.tenants || [];
    for (var i = 0; i < rows.length; i++) {
      if (rows[i] && rows[i].id === id) return rows[i].name || id;
    }
    return id;
  }
  function tenantIsExplicit() {
    return state.tenantSource === "url" || state.tenantSource === "picked" || state.tenantSource === "typed";
  }
  function showTenantChip() {
    var chip = $("login-tenant-chip");
    if (state.tenantBase && (state.baseSource === "url" || state.baseSource === "single")) {
      chip.textContent = "工作区：" + tenantName(state.tenantBase);
      chip.classList.remove("hidden");
    } else {
      chip.classList.add("hidden");
    }
  }
  function rememberTenant(id, source) {
    state.tenantId = id;
    state.tenantSource = source;
    try { localStorage.setItem("maclawMbotLastTenant", id); } catch (err) {}
    if (source === "url" || source === "single") {
      state.tenantBase = id;
      state.baseSource = source;
      showTenantChip();
    }
  }

  function loginError(data) {
    var code = data && (data.code || data.error);
    var messages = {
      TENANT_REQUIRED: "请填写工作区",
      CONTACT_REQUIRED: "请填写邮箱或手机号",
      CODE_REQUIRED: "请填写验证码",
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

  var loginGen = 0;
  function bindLogin(gen, advance) {
    return function (res) {
      if (gen !== loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) { loginError(res.data); return; }
      advance(res.data);
    };
  }
  function bindLoginFail(gen) {
    return function () {
      if (gen !== loginGen) return;
      loginError({ message: "网络不通" });
    };
  }

  function mbotSendCode(contact) {
    var payload = {};
    var path;
    if (state.kind === "email") {
      path = "/api/mbot/auth/email/send-code";
      payload.email = contact;
      if (tenantIsExplicit()) payload.tenant_id = state.tenantId;
    } else {
      path = "/api/mbot/auth/phone/send-code";
      payload.phone_number = contact;
      payload.tenant_id = state.tenantId;
    }
    var sendGen = ++loginGen;
    json(path, payload).then(function (res) {
      if (sendGen !== loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) {
        loginError(res.data);
        if (res.data && (res.data.code === "TENANT_AMBIGUOUS")) openTenantStep(contact);
        return;
      }
      // The ack names the workspace the code was stored under; verify echoes it.
      if (res.data.tenant_id) {
        state.tenantId = res.data.tenant_id;
        state.tenantSource = "resolved";
      }
      showLogin("code");
    }).catch(bindLoginFail(sendGen));
  }

  // The workspace step: a picker over the hub's active tenants with the raw
  // id input as the fallback. Reachable when a phone number has no workspace
  // yet, or when an email matches several workspaces.
  function openTenantStep(contact) {
    state.pendingContact = contact;
    renderTenantPicker();
    // The boot-time list may have failed or been empty; ask again so the
    // picker has names to offer. The raw id input stays as the fallback.
    if (!(state.tenants && state.tenants.length)) {
      api("/api/admin/login/tenants").then(function (res) { return res.json(); }).then(function (data) {
        var rows = (data && data.tenants) || [];
        for (var i = 0; i < rows.length; i++) {
          if (rows[i] && rows[i].id && !state.tenants.some(function (known) { return known.id === rows[i].id; })) {
            state.tenants.push(rows[i]);
          }
        }
        renderTenantPicker();
      }).catch(function () {});
    }
    if (state.tenantBase) $("mbot-tenant").value = state.tenantBase;
    showLogin("tenant");
  }
  function renderTenantPicker() {
    var host = $("tenant-picker");
    host.textContent = "";
    var rows = state.tenants || [];
    if (!rows.length) {
      host.classList.add("hidden");
      return;
    }
    host.classList.remove("hidden");
    rows.forEach(function (tenant) {
      if (!tenant || !tenant.id) return;
      var choice = document.createElement("button");
      choice.type = "button";
      choice.className = "tenant-choice";
      choice.textContent = tenant.name || tenant.id;
      choice.addEventListener("click", function () {
        rememberTenant(tenant.id, "picked");
        var contact = state.pendingContact;
        state.pendingContact = "";
        state.contact = contact;
        $("login-error").textContent = "";
        mbotSendCode(contact);
      });
      host.appendChild(choice);
    });
  }

  $("login-card").addEventListener("submit", function (event) {
    event.preventDefault();
    if (state.step === "tenant") {
      var tenant = $("mbot-tenant").value.trim();
      if (!tenant) { loginError({ code: "TENANT_REQUIRED" }); return; }
      rememberTenant(tenant, "typed");
      var tenantContact = state.pendingContact;
      state.pendingContact = "";
      if (!tenantContact) { showLogin("contact"); return; }
      state.contact = tenantContact;
      $("login-error").textContent = "";
      mbotSendCode(tenantContact);
      return;
    }
    if (state.step === "contact") {
      var contact = $("mbot-contact").value.trim();
      // The form is novalidate (the browser bubble fights the custom error
      // line), so every step checks its own field; an empty field used to
      // travel to the server and came back as "没有这个账号", which reads
      // like a wrong account rather than an empty one.
      if (!contact) { loginError({ code: "CONTACT_REQUIRED" }); return; }
      if (contact !== state.lastContact) {
        // A new contact starts over: a workspace picked for a different
        // email does not follow it. The base prefill (link / this hub's
        // single workspace / last time's value) still applies.
        state.tenantId = state.tenantBase;
        state.tenantSource = state.baseSource;
      }
      state.lastContact = contact;
      state.contact = contact;
      state.kind = contact.indexOf("@") >= 0 ? "email" : "phone";
      $("login-error").textContent = "";
      // Phone has no email-style resolver on the hub, so it needs a
      // workspace first. Email lets the server resolve unless the operator
      // pinned one via a link or the picker.
      if (state.kind === "phone" && !state.tenantId) {
        openTenantStep(contact);
        return;
      }
      mbotSendCode(contact);
      return;
    }
    var verifyCode = $("mbot-code").value.trim();
    if (!verifyCode) { loginError({ code: "CODE_REQUIRED" }); return; }
    var verifyPath = state.kind === "email" ? "/api/mbot/auth/email/verify" : "/api/mbot/auth/phone/verify";
    var verifyBody = { tenant_id: state.tenantId, verify_code: verifyCode };
    if (state.kind === "email") verifyBody.email = state.contact;
    else verifyBody.phone_number = state.contact;
    var verifyGen = ++loginGen;
    json(verifyPath, verifyBody).then(bindLogin(verifyGen, enterApp)).catch(bindLoginFail(verifyGen));
  });
  $("login-back").addEventListener("click", function () {
    loginGen++;
    state.pendingContact = "";
    showLogin("contact");
  });

  function applyLayout() {
    var mode = mbotLayoutMode(window.innerWidth);
    var shell = $("app");
    shell.dataset.layout = mode;
    if (mode === "phone" && state.layout !== "phone") {
      state.listOpen = false;
      var shutComputer = state.computerOpen;
      state.computerOpen = false;
      if (shutComputer) stopPicture();
    }
    state.layout = mode;
    shell.dataset.list = state.listOpen ? "open" : "closed";
    shell.dataset.computer = state.computerOpen ? "open" : "closed";
    // The hamburger reappears in every layout whenever the list is folded;
    // the old phone-only gate left a folded list unrecoverable on wide screens.
    $("list-open").classList.toggle("hidden", state.listOpen);
  }

  function selectedBot() {
    for (var i = 0; i < state.bots.length; i++) if (state.bots[i].id === state.selected) return state.bots[i];
    return null;
  }

  // Row visuals hang off attributes (avatar initial, device tag) so the
  // button's textContent stays exactly the bot name.
  function mbotTypeLabel(bot) {
    var kind = String((bot && bot.desktop_type) || "");
    if (kind === "android_phone") return "手机";
    if (kind === "android_tablet") return "平板";
    if (kind === "ios_simulator") return "iOS 模拟器";
    if (kind === "macos") return "Mac";
    if (kind === "windows") return "Windows";
    if (kind === "linux" || kind === "") return "电脑";
    return "";
  }

  function renderBots() {
    var host = $("bot-rows");
    host.textContent = "";
    var sorted = mbotSortBots(state.bots, document.documentElement.lang);
    sorted.forEach(function (bot) {
      var name = bot.name || bot.id;
      var button = document.createElement("button");
      button.type = "button";
      button.className = "bot-row" + (bot.id === state.selected ? " is-selected" : "");
      button.dataset.initial = (Array.from(String(name))[0] || "").toUpperCase();
      button.dataset.type = mbotTypeLabel(bot);
      // The generated avatar and device tag would otherwise join the
      // accessible name ("L Linux机 电脑"); the label keeps it the name.
      button.setAttribute("aria-label", name);
      var nameEl = document.createElement("span");
      nameEl.textContent = name;
      button.appendChild(nameEl);
      if (state.seen[bot.id]) {
        var mark = document.createElement("small");
        mark.className = "unread";
        mark.textContent = "未读";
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
        startFeatureCadence();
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
    var added = false;
    rows.forEach(function (row) {
      var bubble = document.createElement("div");
      bubble.className = "bubble" + (row.role === "user" ? " mine" : "") + (row.failed ? " failed" : "");
      if (row.id) bubble.dataset.id = String(row.id);
      var body = document.createElement("div");
      body.textContent = row.text || "";
      bubble.appendChild(body);
      if (row.attachmentNote) {
        var note = document.createElement("div");
        note.className = "attachment-note";
        note.textContent = row.attachmentNote;
        bubble.appendChild(note);
      }
      if (row.attention) {
        var why = document.createElement("div");
        why.className = "attention";
        why.textContent = row.attention;
        bubble.appendChild(why);
      }
      if (row.askOptions) {
        var ask = document.createElement("div");
        ask.className = "ask";
        row.askOptions.forEach(function (option) {
          var choice = document.createElement("button");
          choice.type = "button";
          choice.textContent = String(option);
          choice.addEventListener("click", function () {
            if (!state.selected || !row.id) return;
            sendText(String(option));
            var patch = mbotResolveAsk(state.selected, row.id, "mbot");
            api(patch.url, { method: patch.method, headers: patch.headers, body: JSON.stringify(patch.body) });
            if (ask.parentNode && ask.parentNode.removeChild) ask.parentNode.removeChild(ask);
          });
          ask.appendChild(choice);
        });
        bubble.appendChild(ask);
      }
      if (row.takeover) {
        var take = document.createElement("button");
        take.type = "button";
        take.textContent = "接管";
        take.addEventListener("click", function () {
          state.computerOpen = true;
          applyLayout();
          openComputer();
        });
        bubble.appendChild(take);
      }
      var existing = null;
      if (row.id) {
        var kids = thread.children || [];
        for (var i = 0; i < kids.length; i++) {
          if (kids[i].dataset && kids[i].dataset.id === String(row.id)) { existing = kids[i]; break; }
        }
      }
      if (existing && existing.replaceWith) {
        existing.replaceWith(bubble);
      } else {
        thread.appendChild(bubble);
        added = true;
      }
    });
    if (added) thread.scrollTop = thread.scrollHeight;
  }

  var chatSendSeq = 0;
  function sendText(text) {
    if (!state.selected || !text) return;
    var mine = document.createElement("div");
    mine.className = "bubble mine";
    mine.textContent = text;
    $("thread").appendChild(mine);
    var req = mbotSendMessage(state.selected, text, "mbot-" + (++chatSendSeq));
    api(req.url, { method: req.method, headers: req.headers, body: JSON.stringify(req.body) });
  }

  $("composer").addEventListener("submit", function (event) {
    event.preventDefault();
    var text = $("composer-text").value.trim();
    $("composer-text").value = "";
    sendText(text);
  });

  // Enter sends, Shift+Enter breaks a line; the composing guard keeps IME
  // candidate confirmation from firing the send.
  function bindEnterToSend(textarea, form) {
    textarea.addEventListener("keydown", function (event) {
      if (event.key !== "Enter" || event.shiftKey) return;
      if (event.isComposing || event.keyCode === 229) return;
      event.preventDefault();
      if (typeof form.requestSubmit === "function") {
        form.requestSubmit();
        return;
      }
      form.dispatchEvent(new Event("submit", { cancelable: true }));
    });
  }
  bindEnterToSend($("composer-text"), $("composer"));

  var conversationTimer = 0;
  var conversationGen = 0;
  function pollConversation() {
    window.clearTimeout(conversationTimer);
    var gen = ++conversationGen;
    if (state.conversationAbort) {
      state.conversationAbort.abort();
      state.conversationAbort = null;
    }
    if (!state.selected || !mbotShouldPoll(hiddenFor())) return;
    var botId = state.selected;
    var poll = mbotConversationPoll(botId, state.after);
    var controller = new AbortController();
    state.conversationAbort = controller;
    api(poll.url, { signal: controller.signal }).then(function (res) { return res.json(); }).then(function (page) {
      if (gen !== conversationGen || state.selected !== botId) return;
      var entries = (page && page.entries) || [];
      if (page && page.reset) $("thread").textContent = "";
      if (page && typeof page.next === "number") state.after = page.next;
      var visible = mbotVisibleRows(entries);
      if (document.hidden && visible.length) state.seen[botId] = true;
      renderRows(entries);
      renderBots();
    }).catch(function () {}).then(function () {
      if (gen !== conversationGen) return;
      conversationTimer = window.setTimeout(pollConversation, 400);
    });
  }

  var pictureGen = 0;
  var pictureAbort = null;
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
  function showComputerNote(id, copy) {
    var node = $(id);
    if (!node) return;
    if (copy) {
      node.textContent = copy;
      node.classList.remove("hidden");
    } else {
      node.textContent = "";
      node.classList.add("hidden");
    }
  }
  function clearComputerNotes() {
    showComputerNote("computer-lock", "");
    showComputerNote("computer-attention", "");
  }
  function showStageNote(copy) {
    var stage = $("computer-stage");
    stage.textContent = "";
    var box = document.createElement("div");
    box.className = "computer-empty";
    var note = document.createElement("p");
    note.textContent = copy;
    box.appendChild(note);
    stage.appendChild(box);
  }
  function nextWatchEpoch() {
    state.watchSeq += 1;
    return state.watchSeq;
  }
  function releaseWatch() {
    var botId = state.watchBot;
    var epoch = state.watchEpoch;
    state.watchBot = "";
    state.watchEpoch = 0;
    if (!botId || !(epoch > 0)) return;
    var release = mbotDesktopRelease(botId, epoch);
    json(release.url, release.body).then(function () {}, function () {});
  }
  function abandonPicture() {
    pictureGen++;
    if (pictureAbort) {
      pictureAbort.abort();
      pictureAbort = null;
    }
    closePicture();
    clearComputerNotes();
  }
  function stopPicture() {
    releaseWatch();
    abandonPicture();
  }

  function showAsleep(botId, kind) {
    var stage = $("computer-stage");
    if (kind !== "unavailable") kind = "asleep";
    if (stage.dataset.wake === botId + ":" + kind) return;
    stage.textContent = "";
    stage.dataset.wake = botId + ":" + kind;
    var box = document.createElement("div");
    box.className = "computer-empty";
    var note = document.createElement("p");
    if (kind === "unavailable") {
      note.textContent = mbotDesktopUnavailableCopy();
      box.appendChild(note);
      stage.appendChild(box);
      return;
    }
    note.textContent = mbotDesktopAsleepCopy();
    var button = document.createElement("button");
    button.type = "button";
    button.className = "primary";
    button.textContent = "唤醒";
    button.addEventListener("click", function () {
      var wake = mbotDesktopWake(botId, state.watchEpoch);
      var gen = pictureGen;
      button.disabled = true;
      json(wake.url, wake.body).then(function (res) {
        if (gen !== pictureGen || state.selected !== botId || !state.computerOpen) return;
        if (res.status >= 400 || (res.data && res.data.ok === false)) {
          button.disabled = false;
          return;
        }
        stage.dataset.wake = "";
        state.frameToken = "";
        openComputer();
      }).catch(function () {
        if (gen !== pictureGen || state.selected !== botId) return;
        button.disabled = false;
      });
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
    var bot = selectedBot();
    var keeping = !!(bot && state.computerOpen && state.watchBot === bot.id && state.watchEpoch > 0 && bot.desktop_mode !== "none" && bot.desktop_type !== "none");
    var epoch = keeping ? state.watchEpoch : 0;
    if (!keeping) releaseWatch();
    abandonPicture();
    var gen = pictureGen;
    var stage = $("computer-stage");
    stage.textContent = "";
    stage.dataset.wake = "";
    stage.onpointerdown = null;
    if (!bot || bot.desktop_mode === "none" || bot.desktop_type === "none") {
      showStageNote(mbotNoComputerCopy());
      return;
    }
    if (!state.computerOpen) return;
    if (state.frameBot !== bot.id) {
      state.frameToken = "";
      state.frameBot = bot.id;
    }
    if (!(epoch > 0)) epoch = nextWatchEpoch();
    state.watchBot = bot.id;
    state.watchEpoch = epoch;
    var hold = mbotDesktopHold(bot.id, epoch);
    var controller = new AbortController();
    pictureAbort = controller;
    json(hold.url, hold.body, "POST", { signal: controller.signal }).then(function (res) {
      if (gen !== pictureGen || !state.computerOpen || state.selected !== bot.id) return;
      if (!res || res.status >= 400) {
        showStageNote(mbotNoComputerCopy());
        return;
      }
      var view = res.data || {};
      var kind = mbotDesktopEmptyKind(view.desktop_state);
      if (kind) {
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showAsleep(bot.id, kind);
        return;
      }
      var pointer = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap" });
      if (pointer) {
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showStageNote("正在读取这台设备的画面");
        stage.onpointerdown = function (event) {
          if (event.target && event.target.closest && event.target.closest("button")) return;
          var body = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap", x: event.offsetX, y: event.offsetY });
          if (!body) return;
          json(body.url, body.body);
        };
        pollFrame(bot.id);
        return;
      }
      var socketURL = mbotPictureSocket(view, window.location.href);
      if (!socketURL) {
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showAsleep(bot.id, "asleep");
        return;
      }
      stage.textContent = "";
      showComputerNote("computer-lock", mbotReadOnlyCopy());
      showComputerNote("computer-attention", mbotWatchAttention(view));
      var canvas = document.createElement("canvas");
      stage.appendChild(canvas);
      var socket = new WebSocket(socketURL);
      state.pictureSocket = socket;
      state.h264Close = attachH264(canvas, socket);
    }).catch(function () {
      if (gen !== pictureGen || !state.computerOpen || state.selected !== bot.id) return;
      showStageNote(mbotNoComputerCopy());
    });
  }

  function pollFrame(botId) {
    window.clearTimeout(state.frameTimer);
    var gen = pictureGen;
    if (pictureAbort) {
      pictureAbort.abort();
      pictureAbort = null;
    }
    if (!state.computerOpen || !mbotShouldPoll(hiddenFor())) return;
    if (state.selected !== botId) return;
    var controller = new AbortController();
    pictureAbort = controller;
    json("/api/v1/bots/" + encodeURIComponent(botId) + "/desktop/frame", mbotFrameRequest(state.frameToken), "POST", { signal: controller.signal }).then(function (res) {
      if (gen !== pictureGen || !state.computerOpen || state.selected !== botId) return;
      var view = mbotFrameView(res.data || {});
      if (view.frameToken) state.frameToken = view.frameToken;
      var frameKind = mbotDesktopEmptyKind(view.desktopState);
      if (frameKind) { showAsleep(botId, frameKind); return; }
      if (view.dataURL) paintFrame(view.dataURL);
    }).catch(function () {});
    state.frameTimer = window.setTimeout(function () {
      if (gen !== pictureGen) return;
      pollFrame(botId);
    }, mbotFramePollIntervalMs());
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

  var featureTicks = 0;
  function armFeatureCadence() {
    window.clearTimeout(state.featureTimer);
    if (!selectedBot()) return;
    state.featureTimer = window.setTimeout(featureTick, 5000);
  }
  function featureTick() {
    window.clearTimeout(state.featureTimer);
    if (!selectedBot()) return;
    featureTicks++;
    if (mbotFeaturesDue(featureTicks)) refreshRooms();
    armFeatureCadence();
  }
  function startFeatureCadence() {
    featureTicks = 0;
    armFeatureCadence();
  }

  var roomList = [];
  var deleteArmedId = "";
  var deleteArmTimer = 0;
  var roomEditing = false;

  function syncRoomEditorChrome() {
    $("room-thread").classList.toggle("hidden", roomEditing);
    $("room-composer").classList.toggle("hidden", roomEditing);
  }

  function renderRoomsEmpty(host) {
    var block = document.createElement("div");
    block.className = "room-empty";
    var title = document.createElement("p");
    title.className = "room-empty-title";
    title.textContent = mbotRoomsEmptyCopy();
    var hint = document.createElement("p");
    hint.className = "room-empty-hint";
    hint.textContent = mbotRoomsEmptyHint();
    var button = document.createElement("button");
    button.type = "button";
    button.className = "primary";
    button.id = "bot-room-empty-new";
    button.textContent = "新建群聊";
    button.addEventListener("click", function () {
      roomEditing = true;
      renderRooms(roomList);
    });
    block.appendChild(title);
    block.appendChild(hint);
    block.appendChild(button);
    host.appendChild(block);
  }

  function renderRoomEditor(host) {
    var picked = [];
    var bots = state.bots || [];
    for (var i = 0; i < bots.length; i++) {
      if (bots[i] && bots[i].id) picked.push(bots[i]);
    }
    var wrap = document.createElement("div");
    wrap.className = "room-editor";
    var name = document.createElement("input");
    name.type = "text";
    name.className = "room-editor-name";
    name.maxLength = 60;
    name.placeholder = "群聊";
    var members = document.createElement("div");
    members.className = "room-editor-members";
    var boxes = [];
    picked.forEach(function (bot) {
      var label = document.createElement("label");
      label.className = "room-editor-member";
      var box = document.createElement("input");
      box.type = "checkbox";
      box.checked = true;
      box.dataset.id = bot.id;
      var text = document.createElement("span");
      text.textContent = bot.name || bot.id;
      label.appendChild(box);
      label.appendChild(text);
      members.appendChild(label);
      boxes.push(box);
    });
    var notice = document.createElement("p");
    notice.className = "room-editor-notice";
    var actions = document.createElement("div");
    actions.className = "room-editor-actions";
    var cancel = document.createElement("button");
    cancel.type = "button";
    cancel.textContent = "取消";
    cancel.addEventListener("click", function () {
      roomEditing = false;
      renderRooms(roomList);
    });
    var save = document.createElement("button");
    save.type = "button";
    save.className = "primary";
    save.id = "bot-room-save";
    save.textContent = "保存";
    save.addEventListener("click", function () {
      var ids = [];
      for (var n = 0; n < boxes.length; n++) if (boxes[n].checked) ids.push(boxes[n].dataset.id);
      if (!ids.length) {
        notice.textContent = "至少选一个 MBot";
        return;
      }
      var roomName = name.value.trim() || "群聊";
      json("/api/v1/bot-rooms", { name: roomName, members: ids }).then(function (res) {
        if (!res || res.status >= 400) {
          notice.textContent = "保存失败";
          return;
        }
        roomEditing = false;
        var room = res.data && (res.data.room || res.data);
        if (room && room.id) {
          state.roomId = room.id;
          state.roomName = room.name || roomName;
        }
        loadRooms();
        if (state.roomId) pollRoom();
      }).catch(function () {
        notice.textContent = "保存失败";
      });
    });
    actions.appendChild(cancel);
    actions.appendChild(save);
    wrap.appendChild(name);
    wrap.appendChild(members);
    wrap.appendChild(notice);
    wrap.appendChild(actions);
    host.appendChild(wrap);
  }

  function renderRooms(list) {
    roomList = list || [];
    var host = $("room-list");
    host.textContent = "";
    syncRoomEditorChrome();
    if (roomEditing) {
      renderRoomEditor(host);
      return;
    }
    if (!roomList.length) {
      renderRoomsEmpty(host);
      return;
    }
    roomList.forEach(function (room) {
      var row = document.createElement("div");
      row.className = "room-item";
      var button = document.createElement("button");
      button.type = "button";
      button.className = "room-row";
      button.dataset.initial = (Array.from(String(room.name || room.id))[0] || "").toUpperCase();
      button.setAttribute("aria-label", room.name || room.id);
      var roomLabel = document.createElement("span");
      roomLabel.textContent = room.name || room.id;
      button.appendChild(roomLabel);
      button.addEventListener("click", function () {
        roomGen++;
        state.roomId = room.id;
        state.roomName = room.name || "";
        $("room-thread").textContent = "";
        showRoomThreadEmpty($("room-thread"));
        pollRoom();
      });
      var del = document.createElement("button");
      del.type = "button";
      del.className = "room-delete";
      del.id = "bot-room-delete-" + room.id;
      del.textContent = deleteArmedId === room.id ? "确认删除" : "删除";
      del.addEventListener("click", function () { armDelete(room.id); });
      row.appendChild(button);
      row.appendChild(del);
      host.appendChild(row);
    });
  }

  function armDelete(id) {
    if (deleteArmedId === id) {
      window.clearTimeout(deleteArmTimer);
      deleteArmTimer = 0;
      deleteArmedId = "";
      confirmDelete(id);
      return;
    }
    window.clearTimeout(deleteArmTimer);
    deleteArmedId = id;
    var timer = window.setTimeout(function () {
      if (deleteArmTimer !== timer) return;
      window.clearTimeout(timer);
      deleteArmTimer = 0;
      deleteArmedId = "";
      if (state.roomsOpen) renderRooms(roomList);
    }, 3000);
    deleteArmTimer = timer;
    renderRooms(roomList);
  }

  function confirmDelete(id) {
    json("/api/v1/bot-rooms/" + encodeURIComponent(id), {}, "DELETE").then(function (res) {
      if (!res || res.status >= 400) {
        if (state.roomsOpen) renderRooms(roomList);
        return;
      }
      var next = [];
      for (var i = 0; i < roomList.length; i++) {
        if (roomList[i].id !== id) next.push(roomList[i]);
      }
      roomList = next;
      if (state.roomId === id) {
        roomGen++;
        state.roomId = "";
        state.roomName = "";
        window.clearTimeout(state.roomTimer);
        $("room-thread").textContent = "";
      }
      if (state.roomsOpen) renderRooms(roomList);
    }).catch(function () {
      if (state.roomsOpen) renderRooms(roomList);
    });
  }

  function loadRooms() {
    api("/api/v1/bot-rooms").then(function (res) { return res.json(); }).then(function (data) {
      renderRooms((data && (data.rooms || data.items)) || []);
    }).catch(function () { renderRooms([]); });
  }

  var roomGen = 0;
  function roomAlreadyShown(host, id) {
    var kids = host.children || [];
    for (var i = 0; i < kids.length; i++) {
      if (kids[i].dataset && kids[i].dataset.id === id) return true;
    }
    return false;
  }
  function clearRoomThreadEmpty(host) {
    if (!host || !host.children) return;
    for (var i = host.children.length - 1; i >= 0; i--) {
      var kid = host.children[i];
      if (kid.classList && kid.classList.contains("room-thread-empty")) host.removeChild(kid);
    }
  }
  function roomThreadHasBubble(host) {
    var kids = (host && host.children) || [];
    for (var i = 0; i < kids.length; i++) {
      if (kids[i].classList && kids[i].classList.contains("bubble")) return true;
    }
    return false;
  }
  function showRoomThreadEmpty(host) {
    if (!host || !state.roomId || roomThreadHasBubble(host)) return;
    clearRoomThreadEmpty(host);
    var note = document.createElement("p");
    note.className = "room-thread-empty";
    note.textContent = mbotRoomThreadEmptyCopy();
    host.appendChild(note);
  }
  function pollRoom() {
    window.clearTimeout(state.roomTimer);
    if (!state.roomId || !state.roomsOpen || !mbotShouldPoll(hiddenFor())) return;
    var gen = roomGen;
    var roomId = state.roomId;
    var request = mbotSaidRequest(roomId);
    api(request.url).then(function (res) { return res.json(); }).then(function (data) {
      if (gen !== roomGen || state.roomId !== roomId || !state.roomsOpen) return;
      var host = $("room-thread");
      var items = (data && (data.items || data.messages)) || [];
      clearRoomThreadEmpty(host);
      var follow = mbotRoomNearBottom(host);
      var added = false;
      items.forEach(function (item) {
        if (item && item.id && roomAlreadyShown(host, item.id)) return;
        var bubble = document.createElement("div");
        bubble.className = "bubble";
        if (item && item.id) bubble.dataset.id = item.id;
        bubble.textContent = (item && (item.text || item.content)) || "";
        host.appendChild(bubble);
        added = true;
      });
      if (follow && added) host.scrollTop = host.scrollHeight;
      if (!added) showRoomThreadEmpty(host);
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
        if (room && room.id) {
          state.roomId = room.id;
          state.roomName = room.name || name;
          loadRooms();
          // The text typed before the room existed goes with the room:
          // creating a room must not swallow what the operator wrote. Enter
          // makes this the normal path — a fresh group chat has no room yet.
          if (text) sendRoomMessage(room.id, text);
        }
      });
      return;
    }
    var body = mbotRoomPutBody({ name: state.roomName }, { name: name || state.roomName });
    if (body.name) {
      json("/api/v1/bot-rooms/" + encodeURIComponent(state.roomId), body, "PUT").then(function () { state.roomName = body.name; });
    }
    if (!text) return;
    sendRoomMessage(state.roomId, text);
  });

  function sendRoomMessage(roomId, text) {
    var sendGen = roomGen;
    json("/api/v1/bot-rooms/" + encodeURIComponent(roomId) + "/messages", { text: text }).then(function (res) {
      if (sendGen !== roomGen || state.roomId !== roomId || !state.roomsOpen) return;
      if (!res || res.status >= 400) return;
      var message = res.data && res.data.message;
      if (!message || typeof message !== "object") return;
      var host = $("room-thread");
      if (message.id && roomAlreadyShown(host, message.id)) return;
      var shown = message.text || message.content || "";
      if (!shown) return;
      clearRoomThreadEmpty(host);
      var follow = mbotRoomNearBottom(host);
      var bubble = document.createElement("div");
      bubble.className = "bubble";
      if (message.id) bubble.dataset.id = message.id;
      bubble.textContent = shown;
      host.appendChild(bubble);
      if (follow) host.scrollTop = host.scrollHeight;
      if ($("room-text").value.trim() === text) $("room-text").value = "";
    });
  }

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
    if (target === "rooms") {
      if (roomEditing) {
        roomEditing = false;
        if (state.roomId) {
          roomGen++;
          state.roomId = "";
          state.roomName = "";
          $("room-thread").textContent = "";
          pollRoom();
        }
        renderRooms(roomList);
        return;
      }
      if (state.roomId) {
        roomGen++;
        state.roomId = "";
        state.roomName = "";
        $("room-thread").textContent = "";
        pollRoom();
        return;
      }
      closeRooms();
      return;
    }
    if (target === "computer") { state.computerOpen = false; stopPicture(); applyLayout(); return; }
    if (target === "list") { state.listOpen = false; applyLayout(); }
  }
  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape") onEscape();
  });

  $("list-close").addEventListener("click", function () { state.listOpen = false; applyLayout(); });
  $("list-open").addEventListener("click", function () { state.listOpen = true; applyLayout(); });
  $("computer-close").addEventListener("click", function () { state.computerOpen = false; stopPicture(); applyLayout(); });
  $("computer-toggle").addEventListener("click", function () {
    state.computerOpen = !state.computerOpen;
    applyLayout();
    if (state.computerOpen) openComputer();
    else stopPicture();
  });
  $("open-rooms").addEventListener("click", function () {
    state.roomsOpen = true;
    $("rooms").classList.remove("hidden");
    loadRooms();
  });
  function closeRooms() {
    roomGen++;
    roomEditing = false;
    state.roomsOpen = false;
    window.clearTimeout(state.roomTimer);
    $("rooms").classList.add("hidden");
  }
  $("rooms-close").addEventListener("click", closeRooms);

  var settingsGen = 0;
  function renderSettings(page) {
    var gen = ++settingsGen;
    var pages = mbotSettingsPages();
    var current = page || "account";
    var nav = $("settings-nav");
    nav.textContent = "";
    pages.forEach(function (item) {
      var button = document.createElement("button");
      button.type = "button";
      button.className = "settings-item" + (item.id === current ? " is-active" : "");
      button.textContent = item.label;
      button.addEventListener("click", function () { renderSettings(item.id); });
      nav.appendChild(button);
    });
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
        if (gen !== settingsGen) return;
        body.textContent = JSON.stringify(data);
      });
      return;
    }
    if (current === "computer") {
      api("/api/v1/bots/desktop-node").then(function (res) { return res.json(); }).then(function (data) {
        if (gen !== settingsGen) return;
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
          if (gen !== settingsGen) return;
          var code = (res.data && res.data.code) || mbotNetworkFailure(res.status);
          result.textContent = res.status + (code ? " " + code : "");
        });
      });
      body.appendChild(route);
      body.appendChild(save);
      body.appendChild(result);
      api("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network").then(function (res) { return res.json(); }).then(function (data) {
        if (gen !== settingsGen) return;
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
      if (gen !== settingsGen) return;
      var pre = document.createElement("pre");
      pre.textContent = JSON.stringify(data, null, 2);
      body.appendChild(pre);
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.textContent = "读不到这一页";
    });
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
  var urlTenant = mbotQueryParam(window.location.href, "tenant_id");
  if (urlTenant) {
    state.tenantBase = urlTenant;
    state.baseSource = "url";
    state.tenantSource = "url";
    try { localStorage.setItem("maclawMbotLastTenant", urlTenant); } catch (err) {}
  } else {
    var remembered = localStorage.getItem("maclawMbotLastTenant");
    if (remembered) {
      state.tenantBase = remembered;
      state.baseSource = "remembered";
      state.tenantSource = "remembered";
    }
  }
  state.tenantId = state.tenantBase;
  if (state.tenantBase) $("mbot-tenant").value = state.tenantBase;
  showTenantChip();
  // Single-workspace hubs (the common deployment) can answer the workspace
  // question themselves: the admin login screen already lists active tenants
  // without auth. A link's explicit workspace stays authoritative; last
  // time's remembered value yields to this hub's only workspace.
  api("/api/admin/login/tenants").then(function (res) { return res.json(); }).then(function (data) {
    var rows = (data && data.tenants) || [];
    for (var i = 0; i < rows.length; i++) {
      if (rows[i] && rows[i].id) state.tenants.push(rows[i]);
    }
    if (state.tenants.length === 1 && state.baseSource !== "url" && state.tenants[0].id !== state.tenantBase) {
      state.tenantBase = state.tenants[0].id;
      state.baseSource = "single";
      state.tenantSource = "single";
      state.tenantId = state.tenantBase;
      $("mbot-tenant").value = state.tenantBase;
    }
    // The chip names the workspace once the list (with display names) is in.
    showTenantChip();
  }).catch(function () {});
  $("room-text").placeholder = mbotRoomComposerPlaceholder();
  bindEnterToSend($("room-text"), $("room-composer"));
  // Normalize the login stage explicitly: the static classes carry the first
  // paint, and the session answer may be held for a while.
  showLogin("contact");
  var sessionGen = loginGen;
  api("/api/mbot/session").then(function (res) {
    if (sessionGen !== loginGen) return;
    if (res.status === 401) { showLogin("contact"); return; }
    if (!res.ok) { showLogin("contact"); return; }
    enterApp();
  }).catch(function () {
    if (sessionGen !== loginGen) return;
    showLogin("contact");
  });
})();
