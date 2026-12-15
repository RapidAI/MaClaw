(function () {
  var state = {
    step: "contact",
    // The working workspace: what verify echoes. It is never a question for
    // the person — the server resolves the contact (local scans, then the
    // HubCenter route plane), a send-code ack names it, and a shared link's
    // ?tenant_id= pins it explicitly. The page never names a workspace.
    tenantId: "",
    tenantExplicit: false,
    lastContact: "",
    contact: "",
    kind: "email",
    userID: "",
    bots: [],
    // GET /api/v1/bots rides desktop_quota {limit, used} alongside the list;
    // the create dialog quotes it so a full quota reads as a quota, not a bug.
    desktopQuota: null,
    // 添加机器人浮层的外观选择器（颜色点 + 形状下拉）。
    createLook: null,
    selected: "",
    after: 0,
    seen: {},
    // 每个机器人最后一句话（聚合接口给的），列表里那行预览就是它。
    overview: {},
    // 聚合接口的游标：日志头。人已经看过的序号另记一份。
    overviewHead: 0,
    seenSeq: {},
    overviewAbort: null,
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
    watchSeq: 0,
    // h264 播放器的重试计数（每机器人各一份）与重连定时器。画面出来过
    // 就清零（attachH264 第一帧出图时清）。
    pictureRetries: {},
    pictureRetryTimer: 0,
    // 右侧面板：当前 tab，和每个机器人各管各的面板数据。
    computerTab: "computer",
    controlByBot: {},
    leaseByBot: {},
    viewByBot: {},
    runsByBot: {},
    schedulesByBot: {},
    mediaByRun: {},
    runsTimer: 0,
    runsAbort: null,
    runsFailures: 0,
    inputSeq: 0,
    expanded: false,
    history: [],
    historyIndex: -1,
    controlTimer: 0,
    // The DOM lives between polls. A bubble and a bot row are updated in
    // place, so a 400ms poll never rebuilds the page under the operator's
    // fingers: text stays selectable, the caret stays put, no bubble
    // replays its entrance animation.
    bubbles: {},
    botRows: {},
    botOrder: "",
    filter: "",
    expired: false,
    offline: false,
    shortcutsOpen: false,
    loginBusy: false,
    lastFocus: null,
    // The send-code ack tells the person how long the code lives and how
    // soon they may ask again. Both ride back from email and phone logins.
    expiresMin: 0,
    resendCooldownSecs: 0,
    resendTimer: 0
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
      if (res.status === 401 && !options.auth) sessionExpired();
      return res.json().then(function (data) { return { status: res.status, data: data }; });
    });
  }
  // A read that answers with {status, data}. A 401 means the session is
  // gone: the page goes back to the login card instead of polling a dead
  // session forever.
  function dataJSON(path, body, method, options) {
    options = options || {};
    var request = { method: method || "GET", headers: {} };
    if (body !== undefined && body !== null) {
      request.headers["Content-Type"] = "application/json";
      request.body = JSON.stringify(body);
    }
    if (options.signal) request.signal = options.signal;
    return api(path, request).then(function (res) {
      if (res.status === 401) {
        sessionExpired();
        throw new Error("session expired");
      }
      return res.json().then(function (payload) { return { status: res.status, data: payload }; });
    });
  }
  // The session is gone. Everything that polls stops, the picture socket is
  // dropped and the person is told why they are back at the login card.
  function sessionExpired() {
    if (state.expired) return;
    state.expired = true;
    window.clearTimeout(conversationTimer);
    window.clearTimeout(state.frameTimer);
    window.clearTimeout(state.roomTimer);
    window.clearTimeout(state.featureTimer);
    window.clearTimeout(overviewTimer);
    window.clearTimeout(state.runsTimer);
    stopControlHeartbeat();
    if (state.overviewAbort) {
      state.overviewAbort.abort();
      state.overviewAbort = null;
    }
    if (state.conversationAbort) {
      state.conversationAbort.abort();
      state.conversationAbort = null;
    }
    if (state.runsAbort) {
      state.runsAbort.abort();
      state.runsAbort = null;
    }
    // Give the desktop watch back before the page goes back to the login
    // card, and take the workbench off the screen with it.
    stopPicture();
    // Drop the previous account's profile chips so a re-login cannot flash
    // the last person's goals as suggestions.
    invalidateProfileChips();
    $("app").classList.add("hidden");
    showLogin("contact");
    loginError({ message: "登录已过期，请重新登录" });
  }
  function pageFocused() {
    if (typeof document.hasFocus === "function") return document.hasFocus();
    return true;
  }
  function focusFirst(host, selectors) {
    if (!host || typeof host.querySelector !== "function") return;
    var list = selectors || ["button, input, textarea"];
    for (var i = 0; i < list.length; i++) {
      var el = host.querySelector(list[i]);
      if (el && typeof el.focus === "function") { el.focus(); return; }
    }
  }
  function restoreFocus() {
    var last = state.lastFocus;
    state.lastFocus = null;
    if (last && typeof last.focus === "function") last.focus();
  }

  function showLogin(step) {
    state.step = step;
    state.loginBusy = false;
    document.documentElement.dataset.step = step;
    $("screen-contact").classList.toggle("hidden", step !== "contact");
    $("screen-code").classList.toggle("hidden", step !== "code");
    $("login-back").classList.toggle("hidden", step === "contact");
    $("login-error").textContent = "";
    $("login-next").disabled = false;
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    $("login-resend").disabled = false;
    $("login-resend").textContent = "重新发送验证码";
    // The lead line follows the step: the code screen names the contact the
    // code was sent to and how long it stays valid, so the person does not
    // have to guess why a later entry suddenly refuses.
    $("login-lead").textContent = step === "code" && state.contact
      ? "验证码已发送到 " + state.contact + (state.expiresMin > 0 ? "，" + state.expiresMin + " 分钟内有效。" : "。")
      : "输入邮箱或手机号登录。";
  }

  // The server refuses a resend inside the cooldown window (RATE_LIMITED).
  // Count it down on the button itself so the refusal never has to be read.
  function armResendCooldown() {
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    if (!(state.resendCooldownSecs > 0)) return;
    var button = $("login-resend");
    button.disabled = true;
    button.textContent = state.resendCooldownSecs + " 秒后可重新发送";
    state.resendTimer = window.setInterval(function () {
      state.resendCooldownSecs -= 1;
      if (state.resendCooldownSecs > 0) {
        button.textContent = state.resendCooldownSecs + " 秒后可重新发送";
        return;
      }
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
      button.disabled = false;
      button.textContent = "重新发送验证码";
    }, 1000);
  }

  // ?tenant_id= from shared links — card_store and get-credits use the same
  // parameter. Parsed by hand so the page never depends on URLSearchParams
  // being in the realm. The pin is honored silently; nothing on the page
  // names a workspace.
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

  function loginError(data) {
    var code = data && (data.code || data.error);
    var messages = {
      CONTACT_REQUIRED: "请填写邮箱或手机号",
      CODE_REQUIRED: "请填写验证码",
      TENANT_MISMATCH: "这个账号不属于这个链接指向的团队",
      TENANT_AMBIGUOUS: "这个邮箱或手机号对应多个账号，请联系管理员",
      EMAIL_ROUTED_TO_ANOTHER_HUB: "这个账号在另一台 Hub 上",
      ACCOUNT_NOT_FOUND: "没有这个账号",
      INVALID_VERIFY_CODE: "验证码不对",
      VERIFY_LOCKED: "验证码错太多次，请重新获取",
      RATE_LIMITED: "请稍后再获取验证码"
    };
    $("login-error").textContent = messages[code] || (data && data.message) || "没能登录";
  }

  var loginGen = 0;
  var loginWatchdog = 0;
  // A request that never answers must not leave the button disabled: the
  // person would be stuck looking at a page that does nothing.
  function armLoginWatchdog() {
    window.clearTimeout(loginWatchdog);
    loginWatchdog = window.setTimeout(function () {
      if (!state.loginBusy) return;
      state.loginBusy = false;
      $("login-next").disabled = false;
      loginError({ message: "网络不通，请再试一次" });
    }, 20000);
  }
  function bindLogin(gen, advance) {
    return function (res) {
      state.loginBusy = false;
      $("login-next").disabled = false;
      if (gen !== loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) { loginError(res.data); return; }
      advance(res.data);
    };
  }
  function bindLoginFail(gen) {
    return function () {
      state.loginBusy = false;
      $("login-next").disabled = false;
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
    } else {
      path = "/api/mbot/auth/phone/send-code";
      payload.phone_number = contact;
    }
    // Only a pinned link sends a workspace; everything else is the server's
    // job (local scans, then the HubCenter route plane).
    if (state.tenantExplicit && state.tenantId) payload.tenant_id = state.tenantId;
    var sendGen = ++loginGen;
    json(path, payload, "POST", { auth: true }).then(function (res) {
      state.loginBusy = false;
      $("login-next").disabled = false;
      if (sendGen !== loginGen) return;
      if (res.status >= 400 || !res.data || !res.data.ok) {
        loginError(res.data);
        return;
      }
      // The ack names the workspace the code was stored under; verify echoes it.
      if (res.data.tenant_id) {
        state.tenantId = res.data.tenant_id;
        state.tenantExplicit = false;
      }
      // The ack also carries the validity window and the resend cooldown, so
      // the code screen can show both instead of leaving the person to guess.
      state.expiresMin = typeof res.data.expires_min === "number" ? res.data.expires_min : 0;
      state.resendCooldownSecs = typeof res.data.resend_cooldown_seconds === "number" ? res.data.resend_cooldown_seconds : 0;
      showLogin("code");
      armResendCooldown();
    }).catch(bindLoginFail(sendGen));
  }

  $("login-card").addEventListener("submit", function (event) {
    event.preventDefault();
    if (state.loginBusy) return;
    if (state.step === "contact") {
      var contact = $("mbot-contact").value.trim();
      // The form is novalidate (the browser bubble fights the custom error
      // line), so every step checks its own field; an empty field used to
      // travel to the server and came back as "没有这个账号", which reads
      // like a wrong account rather than an empty one.
      if (!contact) { loginError({ code: "CONTACT_REQUIRED" }); return; }
      if (contact !== state.lastContact) {
        // A new contact starts over: a workspace pinned by a link for a
        // different identity does not follow it.
        state.tenantId = "";
        state.tenantExplicit = false;
      }
      state.lastContact = contact;
      state.contact = contact;
      state.kind = contact.indexOf("@") >= 0 ? "email" : "phone";
      $("login-error").textContent = "";
      state.loginBusy = true;
      $("login-next").disabled = true;
      armLoginWatchdog();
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
    state.loginBusy = true;
    $("login-next").disabled = true;
    armLoginWatchdog();
    json(verifyPath, verifyBody, "POST", { auth: true }).then(bindLogin(verifyGen, enterApp)).catch(bindLoginFail(verifyGen));
  });
  $("login-back").addEventListener("click", function () {
    loginGen++;
    showLogin("contact");
  });
  // The code expires. Asking for a new one used to mean walking all the way
  // back to the first step and typing the address again.
  $("login-resend").addEventListener("click", function () {
    if (state.loginBusy) return;
    if (!state.contact) { loginError({ code: "CONTACT_REQUIRED" }); return; }
    state.loginBusy = true;
    $("login-next").disabled = true;
    armLoginWatchdog();
    mbotSendCode(state.contact);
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
      if (state.expanded) toggleComputerExpand();
    }
    state.layout = mode;
    shell.dataset.list = state.listOpen ? "open" : "closed";
    shell.dataset.computer = state.computerOpen ? "open" : "closed";
    // The hamburger reappears in every layout whenever the list is folded;
    // the old phone-only gate left a folded list unrecoverable on wide screens.
    $("list-open").classList.toggle("hidden", state.listOpen);
    updateComputerButton();
  }

  function selectedBot() {
    for (var i = 0; i < state.bots.length; i++) if (state.bots[i].id === state.selected) return state.bots[i];
    return null;
  }
  // A bot without a desktop has nothing to show in the computer pane. The
  // button says so instead of answering with a dead end.
  function botHasComputer(bot) {
    if (!bot) return false;
    if (bot.desktop_mode === "none") return false;
    if (bot.desktop_type === "none") return false;
    return true;
  }
  function updateComputerButton() {
    var bot = selectedBot();
    var ready = botHasComputer(bot);
    var button = $("computer-toggle");
    button.disabled = !ready;
    button.classList.toggle("is-disabled", !ready);
    button.title = ready ? "电脑" : "这个机器人没有单独的电脑画面";
  }

  // Row visuals hang off attributes (avatar initial, device tag) so the
  // button's textContent stays exactly the bot name.
  function mbotTypeLabel(bot) {
    // 名字已经说了设备类型就不再重复一遍。
    var label = mbotDeviceTypeLabel(bot);
    var name = String((bot && bot.name) || "");
    if (name && label && name.indexOf(label) >= 0) return "";
    return label;
  }

  function botMatchesFilter(bot) {
    var query = String(state.filter || "").trim().toLowerCase();
    if (!query) return true;
    var name = String((bot && bot.name) || (bot && bot.id) || "").toLowerCase();
    return name.indexOf(query) >= 0;
  }

  function createBotRow(bot) {
    var button = document.createElement("button");
    button.type = "button";
    button.className = "bot-row";
    button.dataset.botId = bot.id;
    var nameEl = document.createElement("span");
    nameEl.className = "bot-name";
    button.appendChild(nameEl);
    // 名字下面那行是这个机器人最后说的话。
    var previewEl = document.createElement("span");
    previewEl.className = "bot-preview hidden";
    button.appendChild(previewEl);
    var dot = document.createElement("span");
    dot.className = "unread-dot";
    dot.setAttribute("aria-hidden", "true");
    button.appendChild(dot);
    button.addEventListener("click", function () { selectBot(bot.id); });
    return { el: button, name: nameEl, preview: previewEl, dot: dot, label: "", initial: "", type: "", text: "" };
  }

  function updateBotRow(rec, bot) {
    var name = bot.name || bot.id;
    var unread = !!state.seen[bot.id];
    // 列表里那行「最后一条消息」：这个机器人最后说的一句话。
    var item = state.overview[bot.id];
    var preview = mbotClip(mbotPreviewLine(item), mbotPreviewMax);
    // The generated avatar and device tag would otherwise join the
    // accessible name; the label keeps it the name, plus what the robot
    // last said and whether that was read.
    // Every write below is guarded: this runs on every poll, and an
    // attribute write is a style recalculation in the browser.
    var label = unread ? name + "（未读）" : name;
    if (preview) label += "：" + preview;
    if (rec.label !== label) {
      rec.label = label;
      rec.el.setAttribute("aria-label", label);
    }
    var initial = (Array.from(String(name))[0] || "").toUpperCase();
    if (rec.initial !== initial) {
      rec.initial = initial;
      rec.el.dataset.initial = initial;
    }
    var type = mbotTypeLabel(bot);
    if (rec.type !== type) {
      rec.type = type;
      rec.el.dataset.type = type;
    }
    // 徽章外观：颜色盖过第 n 行的固定色，形状改圆角。空值回到默认。
    var color = typeof bot.color === "string" ? bot.color : "";
    if (rec.color !== color) {
      rec.color = color;
      if (color) rec.el.style.setProperty("--av", color);
      else rec.el.style.removeProperty("--av");
    }
    var shape = typeof bot.shape === "string" ? bot.shape : "";
    if (rec.shape !== shape) {
      rec.shape = shape;
      if (shape) rec.el.dataset.shape = shape;
      else delete rec.el.dataset.shape;
    }
    if (rec.name.textContent !== name) rec.name.textContent = name;
    if (rec.text !== preview) {
      rec.text = preview;
      rec.preview.textContent = preview;
      rec.preview.classList.toggle("hidden", !preview);
    }
    rec.el.classList.toggle("is-selected", bot.id === state.selected);
    rec.el.classList.toggle("is-unread", unread);
    rec.el.classList.toggle("hidden", !botMatchesFilter(bot));
  }

  function renderBots() {
    var host = $("bot-rows");
    var sorted = mbotSortBots(state.bots, document.documentElement.lang);
    var wanted = [];
    for (var i = 0; i < sorted.length; i++) {
      var bot = sorted[i];
      var rec = state.botRows[bot.id];
      if (!rec) {
        rec = createBotRow(bot);
        state.botRows[bot.id] = rec;
      }
      updateBotRow(rec, bot);
      wanted.push(rec);
    }
    // A bot that is gone takes its row with it.
    for (var id in state.botRows) {
      if (!Object.prototype.hasOwnProperty.call(state.botRows, id)) continue;
      if (wanted.indexOf(state.botRows[id]) >= 0) continue;
      var stale = state.botRows[id].el;
      if (stale.parentNode && stale.parentNode.removeChild) stale.parentNode.removeChild(stale);
      delete state.botRows[id];
    }
    // The order follows the sort. Moving a node keeps the node itself, so a
    // row is never redrawn while the pointer is on it.
    var order = wanted.map(function (rec) { return rec.el.dataset.botId; }).join(",");
    if (state.botOrder !== order) {
      state.botOrder = order;
      for (var j = 0; j < wanted.length; j++) host.appendChild(wanted[j].el);
    }
  }

  $("bot-search").addEventListener("input", function () {
    state.filter = $("bot-search").value || "";
    renderBots();
  });

  // 人已经看过这个机器人的哪一句。它最后一句的序号比这个新，
  // 就是还有没看的。
  function markBotSeen(botId) {
    if (!botId) return;
    state.seen[botId] = false;
    var item = state.overview[botId];
    var seq = item ? Number(item.seq || 0) : 0;
    if (seq > (state.seenSeq[botId] || 0)) state.seenSeq[botId] = seq;
  }

  function selectBot(id) {
    var bot = null;
    for (var i = 0; i < state.bots.length; i++) if (state.bots[i].id === id) bot = state.bots[i];
    state.selected = id;
    // 换机器人就放下旧画面的输入租约标记：新画面连上后租约由服务端重判。
    // 旧机器人的 hold 不再续期，20 秒内自然过期。
    delete state.leaseByBot[id];
    stopControlHeartbeat();
    // 打开一个机器人，就是把它最后一句看过了。
    markBotSeen(id);
    state.after = 0;
    resetThread();
    if (mbotLayoutMode(window.innerWidth) === "phone") state.listOpen = false;
    renderChatHead();
    renderComputerHead();
    refreshRooms();
    startFeatureCadence();
    renderBots();
    applyLayout();
    if (state.computerTab === "computer") openComputer();
    else refreshComputerTab();
    pollConversation();
    pollRuns();
  }

  // The signature of what a bubble shows. While it does not change the
  // bubble is left alone: the poll must not touch text the person is
  // selecting.
  function bubbleSignature(row) {
    return [
      row.role || "",
      row.failed ? "1" : "0",
      row.text || "",
      row.attachmentNote || "",
      row.attention || "",
      row.takeover ? "1" : "0",
      row.retracted ? "1" : "0",
      (row.askOptions || []).join("\u0001")
    ].join("\u0002");
  }

  function dropPart(rec, name) {
    var part = rec.parts[name];
    if (!part) return;
    if (part.parentNode && part.parentNode.removeChild) part.parentNode.removeChild(part);
    delete rec.parts[name];
  }

  // 气泡跟图形界面同构：一条消息一个 entry，本人的消息靠右、机器人的
  // 靠左；卡片里是正文，撤回、提问、接管这些零件跟在正文后面。助手的
  // 回复里「---」分出的前几段各自一张小卡，最后一段留在正文里。
  function createBubble(row) {
    var entry = document.createElement("div");
    entry.className = "entry";
    if (row.id) entry.dataset.id = String(row.id);
    var card = document.createElement("div");
    card.className = "bubble-card";
    entry.appendChild(card);
    var meta = document.createElement("div");
    meta.className = "bubble-meta";
    var who = document.createElement("span");
    who.className = "bubble-who";
    var when = document.createElement("span");
    when.className = "bubble-time";
    meta.appendChild(who);
    meta.appendChild(when);
    card.appendChild(meta);
    var body = document.createElement("div");
    body.className = "bubble-body";
    card.appendChild(body);
    var rec = { el: entry, card: card, meta: meta, who: who, when: when, body: body, parts: {}, beatNodes: [], rendered: "", sig: "" };
    updateBubble(rec, row);
    return rec;
  }

  function dropBeats(rec) {
    while (rec.beatNodes.length) {
      var node = rec.beatNodes.pop();
      if (node.parentNode && node.parentNode.removeChild) node.parentNode.removeChild(node);
    }
  }

  function updateBubble(rec, row) {
    var sig = bubbleSignature(row);
    if (rec.sig === sig) return;
    rec.sig = sig;
    rec.row = row;
    var mine = row.role === "user";
    rec.el.className = "entry" + (mine ? " entry--user mine" : " entry--assistant") + (row.failed ? " failed" : "") + (row.retracted ? " is-retracted" : "");
    rec.card.className = "bubble-card" + (row.failed ? " is-failed" : "");
    // 本人的消息把「我 · 时刻」写在卡片里；机器人的时刻收进 title，
    // 卡面上跟图形界面一样只留正文。
    if (mine) {
      rec.meta.classList.remove("hidden");
      rec.who.textContent = "我";
      rec.when.textContent = mbotClock(row.at);
      rec.card.title = "";
    } else {
      rec.meta.classList.add("hidden");
      rec.who.textContent = "";
      rec.when.textContent = "";
      rec.card.title = mbotClock(row.at) || "";
    }
    renderBubbleBody(rec, row);
    if (row.attachmentNote) {
      var note = rec.parts.attachment;
      if (!note) {
        note = document.createElement("div");
        note.className = "attachment-note";
        rec.card.appendChild(note);
        rec.parts.attachment = note;
      }
      if (note.textContent !== row.attachmentNote) note.textContent = row.attachmentNote;
    } else {
      dropPart(rec, "attachment");
    }
    if (row.attention) {
      var why = rec.parts.attention;
      if (!why) {
        why = document.createElement("div");
        why.className = "attention";
        rec.card.appendChild(why);
        rec.parts.attention = why;
      }
      if (why.textContent !== row.attention) why.textContent = row.attention;
    } else {
      dropPart(rec, "attention");
    }
    // 额度类报错不止是坏消息：给两条立刻能走的路 —— 换自己的模型（不再
    // 走官方额度门）或去兑换中心。纯正文报错没有去处，用户只能干瞪眼。
    if (!mine && mbotQuotaHint(row.text)) {
      var quota = rec.parts.quota;
      if (!quota) {
        quota = document.createElement("div");
        quota.className = "quota-hint";
        var quotaLabel = document.createElement("span");
        quotaLabel.textContent = "官方额度不足。可以：";
        quota.appendChild(quotaLabel);
        var fixModel = document.createElement("button");
        fixModel.type = "button";
        fixModel.textContent = "换用自己的模型";
        fixModel.addEventListener("click", function () {
          state.lastFocus = null;
          $("settings").classList.remove("hidden");
          renderSettings("model");
        });
        var fixCredits = document.createElement("a");
        fixCredits.href = "/get-credits/";
        fixCredits.target = "_blank";
        fixCredits.rel = "noopener";
        fixCredits.textContent = "兑换额度";
        quota.appendChild(fixModel);
        quota.appendChild(fixCredits);
        rec.card.appendChild(quota);
        rec.parts.quota = quota;
      }
    } else {
      dropPart(rec, "quota");
    }
    if (row.askOptions && row.askOptions.length) {
      var ask = rec.parts.ask;
      if (!ask) {
        ask = document.createElement("div");
        ask.className = "ask";
        rec.card.appendChild(ask);
        rec.parts.ask = ask;
      } else if (ask.parentNode !== rec.card) {
        rec.card.appendChild(ask);
      }
      ask.textContent = "";
      for (var i = 0; i < row.askOptions.length; i++) {
        ask.appendChild(askChoice(row, row.askOptions[i], ask));
      }
    } else {
      dropPart(rec, "ask");
    }
    if (row.takeover) {
      var take = rec.parts.takeover;
      if (!take) {
        take = document.createElement("button");
        take.type = "button";
        take.textContent = "接管";
        take.addEventListener("click", function () {
          state.computerOpen = true;
          applyLayout();
          openComputer();
        });
        rec.card.appendChild(take);
        rec.parts.takeover = take;
      }
    } else {
      dropPart(rec, "takeover");
    }
    renderMessageTools(rec, row);
  }

  // 正文：撤回/失败/本人的话原样 pre-wrap；助手的话先按「---」分段，
  // 结构化的段落再按 markdown 摆。
  function renderBubbleBody(rec, row) {
    var text = row.retracted ? mbotRetractedCopy() : (row.text || "");
    var key = row.role + "|" + (row.failed ? "f" : "") + "|" + text;
    if (rec.rendered === key) return;
    rec.rendered = key;
    dropBeats(rec);
    rec.body.textContent = "";
    if (row.retracted || row.failed || row.role !== "assistant") {
      rec.body.classList.add("is-plain");
      rec.body.textContent = text;
      return;
    }
    // 带提问的消息不分段：选项卡片跟着完整回复走（图形界面同款）。
    var beats = (row.askOptions && row.askOptions.length) ? [text] : mbotBotBeats(text);
    for (var i = 0; i < beats.length - 1; i++) {
      var beatCard = document.createElement("div");
      beatCard.className = "bubble-card beat";
      renderMarkdownInto(beatCard, beats[i]);
      rec.el.insertBefore(beatCard, rec.card);
      rec.beatNodes.push(beatCard);
    }
    renderMarkdownInto(rec.body, beats[beats.length - 1]);
  }

  function renderSegs(host, text) {
    var segs = mbotInlineSegs(text);
    for (var i = 0; i < segs.length; i++) {
      var seg = segs[i];
      if (seg.t === "text") {
        host.appendChild(document.createTextNode(seg.s));
        continue;
      }
      if (seg.t === "b") {
        var strong = document.createElement("strong");
        strong.textContent = seg.s;
        host.appendChild(strong);
        continue;
      }
      if (seg.t === "code") {
        var code = document.createElement("code");
        code.className = "md-code";
        code.textContent = seg.s;
        host.appendChild(code);
        continue;
      }
      var link = document.createElement("a");
      link.className = "md-link";
      link.textContent = seg.s;
      link.href = seg.href;
      link.target = "_blank";
      link.rel = "noreferrer";
      host.appendChild(link);
    }
  }

  function renderMarkdownInto(host, text) {
    if (!mbotMessageStructured(text)) {
      host.classList.add("is-plain");
      host.textContent = text;
      return;
    }
    host.classList.remove("is-plain");
    var blocks = mbotMarkdownBlocks(text);
    for (var i = 0; i < blocks.length; i++) {
      var block = blocks[i];
      if (block.kind === "p") {
        var p = document.createElement("p");
        p.className = "md-p";
        renderSegs(p, block.text);
        host.appendChild(p);
      } else if (block.kind === "h") {
        var h = document.createElement("p");
        h.className = "md-h md-h" + Math.min(block.level, 6);
        renderSegs(h, block.text);
        host.appendChild(h);
      } else if (block.kind === "pre") {
        var pre = document.createElement("pre");
        pre.className = "md-pre";
        var code = document.createElement("code");
        code.textContent = block.text;
        pre.appendChild(code);
        host.appendChild(pre);
      } else if (block.kind === "rule") {
        var hr = document.createElement("hr");
        hr.className = "md-rule";
        host.appendChild(hr);
      } else if (block.kind === "list") {
        var listEl = document.createElement(block.ordered ? "ol" : "ul");
        listEl.className = "md-list";
        for (var li = 0; li < block.items.length; li++) {
          var item = document.createElement("li");
          renderSegs(item, block.items[li].text);
          listEl.appendChild(item);
        }
        host.appendChild(listEl);
      } else if (block.kind === "table") {
        var table = document.createElement("table");
        table.className = "md-table";
        for (var r = 0; r < block.rows.length; r++) {
          var tr = document.createElement("tr");
          for (var c = 0; c < block.rows[r].length; c++) {
            var cell = document.createElement(r === 0 ? "th" : "td");
            renderSegs(cell, block.rows[r][c]);
            tr.appendChild(cell);
          }
          table.appendChild(tr);
        }
        host.appendChild(table);
      }
    }
  }

  // 消息下面那排操作：编辑、撤回。机器人的话不给，撤掉的也不给。
  function renderMessageTools(rec, row) {
    if (!mbotCanEdit(row) || rec.failed) {
      dropPart(rec, "actions");
      rec.menuOpen = false;
      rec.editing = false;
      return;
    }
    var actions = rec.parts.actions;
    if (!actions) {
      actions = document.createElement("div");
      actions.className = "msg-actions";
      var more = document.createElement("button");
      more.type = "button";
      more.className = "msg-more";
      more.textContent = "⋯";
      more.setAttribute("aria-label", "这条消息的操作");
      more.addEventListener("click", function () {
        rec.menuOpen = !rec.menuOpen;
        rec.editing = false;
        renderMessageTools(rec, rec.row);
      });
      actions.appendChild(more);
      rec.el.appendChild(actions);
      rec.parts.actions = actions;
    }
    if (rec.editing) {
      dropPart(rec, "menu");
      if (!rec.parts.editor) {
        var editor = document.createElement("div");
        editor.className = "msg-edit";
        var field = document.createElement("textarea");
        field.className = "msg-edit-text";
        field.setAttribute("aria-label", "修改这条消息");
        var hint = document.createElement("p");
        hint.className = "msg-edit-hint";
        // 说清楚这条改动的边界：改的是记录，机器人已经按原来那句做过事了。
        hint.textContent = "改的是这条记录，机器人已经按原来那句做过事了，不会重发。";
        var note = document.createElement("p");
        note.className = "msg-edit-note";
        var save = document.createElement("button");
        save.type = "button";
        save.className = "primary";
        save.textContent = "保存";
        var cancel = document.createElement("button");
        cancel.type = "button";
        cancel.className = "ghost";
        cancel.textContent = "取消";
        save.addEventListener("click", function () { saveMessageEdit(rec); });
        cancel.addEventListener("click", function () {
          rec.editing = false;
          renderMessageTools(rec, rec.row);
        });
        var actions = document.createElement("div");
        actions.className = "msg-edit-actions";
        actions.appendChild(save);
        actions.appendChild(cancel);
        editor.appendChild(field);
        editor.appendChild(hint);
        editor.appendChild(note);
        editor.appendChild(actions);
        rec.parts.editor = editor;
        rec.parts.editField = field;
        rec.parts.editNote = note;
      }
      if (rec.parts.editor.parentNode !== rec.el) rec.el.appendChild(rec.parts.editor);
      var box = rec.parts.editField;
      var original = rec.row && rec.row.text ? rec.row.text : "";
      if (box && box.value !== original) box.value = original;
      return;
    }
    dropPart(rec, "editor");
    if (!rec.menuOpen) {
      dropPart(rec, "menu");
      return;
    }
    if (!rec.parts.menu) {
      var menu = document.createElement("div");
      menu.className = "msg-menu";
      var edit = document.createElement("button");
      edit.type = "button";
      edit.className = "msg-menu-item";
      edit.textContent = "编辑";
      edit.addEventListener("click", function () {
        rec.editing = true;
        rec.menuOpen = false;
        renderMessageTools(rec, rec.row);
      });
      var retract = document.createElement("button");
      retract.type = "button";
      retract.className = "msg-menu-item danger";
      retract.textContent = "撤回";
      retract.addEventListener("click", function () { retractMessage(rec); });
      menu.appendChild(edit);
      menu.appendChild(retract);
      rec.parts.menu = menu;
    }
    if (rec.parts.menu.parentNode !== rec.el) rec.el.appendChild(rec.parts.menu);
  }

  // 改一条已经发出去的消息：同一条 id 再写一遍，正文换掉，位置不动。
  // 只改记录，不会重发给机器人——机器人已经按原来那句做过事了。
  function saveMessageEdit(rec) {
    var row = rec.row;
    if (!row || !row.id) return;
    var field = rec.parts.editField;
    var text = String(field && field.value ? field.value : "").trim();
    if (!text) {
      if (rec.parts.editNote) rec.parts.editNote.textContent = "内容不能为空";
      return;
    }
    var request = mbotEditEntry(row.botId, row.id, text);
    api(request.url, { method: request.method, headers: request.headers, body: JSON.stringify(request.body) })
      .then(function (res) {
        if (res.status === 401) { sessionExpired(); return; }
        if (!res.ok) {
          if (rec.parts.editNote) rec.parts.editNote.textContent = mbotSendFailureCopy(res.status);
          return;
        }
        rec.editing = false;
        rec.row.text = text;
        updateBubble(rec, rec.row);
      })
      .catch(function () {
        if (rec.parts.editNote) rec.parts.editNote.textContent = "没有保存成功";
      });
  }

  // 撤回一条消息：正文留着，但从此不再显示。
  function retractMessage(rec) {
    var row = rec.row;
    if (!row || !row.id) return;
    var request = mbotRetractEntry(row.botId, row.id);
    api(request.url, { method: request.method, headers: request.headers, body: JSON.stringify(request.body) })
      .then(function (res) {
        if (res.status === 401) { sessionExpired(); return; }
        if (!res.ok) return;
        return res.json().then(function (data) {
          var assigned = (data && data.assigned) || [];
          if (assigned.length) {
            markRetracted(rec);
            return;
          }
          // 这条还没进共享日志（刚发出去还没落盘）：整条写回去，
          // 正文照旧，只多一个撤回标记。
          var full = mbotRetractEntryFull(row.botId, row.id, row.text || "");
          api(full.url, { method: full.method, headers: full.headers, body: JSON.stringify(full.body) })
            .then(function () { markRetracted(rec); })
            .catch(function () {});
        });
      })
      .catch(function () {});
  }

  function markRetracted(rec) {
    if (!rec.row) return;
    rec.row.retracted = true;
    rec.menuOpen = false;
    updateBubble(rec, rec.row);
  }

  function askChoice(row, option, ask) {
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
    return choice;
  }

  function resetThread() {
    $("thread").textContent = "";
    state.bubbles = {};
    renderThreadSuggestions();
  }

  // 空态建议：读一次云端画像（current_goals / 领域），点一下就当发出去。
  var profileChipCache = null;
  var profileChipFallback = ["帮我整理今天的待办", "查一下任务进度", "总结最近的工作"];
  var profileChipLoading = false;
  // Soft-fail latch: a transport/5xx miss paints fallback but must not
  // re-hit /api/profile on every conversation poll. Cleared by invalidate
  // or after profileChipSoftFailCooldownMs so a brief Hub blip can recover.
  var profileChipSoftFail = false;
  var profileChipSoftFailAt = 0;
  var profileChipSoftFailCooldownMs = 30000;
  // 清空/失效时加一代，挡掉还在飞的旧请求把已删画像又写回缓存。
  var profileChipGen = 0;

  function invalidateProfileChips() {
    profileChipGen += 1;
    profileChipCache = null;
    profileChipLoading = false;
    profileChipSoftFail = false;
    profileChipSoftFailAt = 0;
  }

  function ensureProfileChips() {
    if (profileChipCache || profileChipLoading) return;
    if (profileChipSoftFail) {
      if ((Date.now() - profileChipSoftFailAt) < profileChipSoftFailCooldownMs) return;
      profileChipSoftFail = false;
    }
    profileChipLoading = true;
    var gen = profileChipGen;
    api("/api/profile/status?scope=desktop-user").then(function (res) {
      if (gen !== profileChipGen) return null;
      if (res.status === 401) {
        sessionExpired();
        throw new Error("session expired");
      }
      if (res.status >= 400) {
        // Transient Hub fault: paint fallback now; soft-fail with cooldown.
        throw new Error("profile status " + res.status);
      }
      return res.json().then(function (status) {
        if (gen !== profileChipGen) return null;
        if (!status || !status.has_document) return { __empty: true };
        return api("/api/profile?scope=desktop-user").then(function (docRes) {
          if (gen !== profileChipGen) return null;
          if (docRes.status === 401) {
            sessionExpired();
            throw new Error("session expired");
          }
          if (docRes.status === 404) return { __empty: true };
          if (docRes.status >= 400) throw new Error("profile get " + docRes.status);
          return docRes.json();
        });
      });
    }).then(function (doc) {
      if (gen !== profileChipGen) return;
      profileChipLoading = false;
      profileChipSoftFail = false;
      profileChipSoftFailAt = 0;
      if (!doc || doc.__empty) {
        profileChipCache = mbotSuggestionChipsFromProfile({}, profileChipFallback);
      } else {
        profileChipCache = mbotSuggestionChipsFromProfile(doc, profileChipFallback);
      }
      renderThreadSuggestions();
    }).catch(function () {
      if (gen !== profileChipGen) return;
      // Do not pin fallback into profileChipCache on transport errors —
      // cooldown / invalidate / enterApp can retry. Soft-paint fallback only.
      profileChipLoading = false;
      profileChipSoftFail = true;
      profileChipSoftFailAt = Date.now();
      renderThreadSuggestions();
    });
  }

  function renderThreadSuggestions() {
    var host = $("thread-suggestions");
    if (!host) return;
    var hasBubble = $("thread") && $("thread").querySelector(".entry, .bubble");
    if (hasBubble || !state.selected) {
      host.classList.add("hidden");
      host.textContent = "";
      return;
    }
    ensureProfileChips();
    var chips = profileChipCache || profileChipFallback;
    host.classList.remove("hidden");
    host.textContent = "";
    for (var i = 0; i < chips.length; i++) {
      (function (text) {
        var btn = document.createElement("button");
        btn.type = "button";
        btn.className = "thread-chip";
        btn.textContent = text;
        btn.addEventListener("click", function () {
          // 与输入框发送同一条路：进历史，发出去后空态 chips 收起。
          state.history = mbotHistoryPush(state.history, text);
          state.historyIndex = -1;
          sendText(text);
        });
        host.appendChild(btn);
      })(chips[i]);
    }
  }

  function renderRows(entries) {
    var rows = mbotVisibleRows(entries);
    var thread = $("thread");
    var added = false;
    // The reader scrolled up to read an old message: a new message must
    // not drag the view back to the bottom.
    var follow = mbotNearBottom(thread);
    for (var i = 0; i < rows.length; i++) {
      var row = rows[i];
      var key = (row.botId || "") + "|" + (row.id || "");
      var rec = state.bubbles[key];
      if (!rec) {
        rec = createBubble(row);
        state.bubbles[key] = rec;
        thread.appendChild(rec.el);
        added = true;
      } else {
        updateBubble(rec, row);
      }
      // Our own message came back from the shared journal: it landed on the
      // bubble that was already here, and it did arrive.
      if (rec.send && rec.send.pending) markSent(rec);
    }
    if (added && follow) thread.scrollTop = thread.scrollHeight;
    renderThreadSuggestions();
  }

  // Unique per-page session prefix keeps client_message_id and conversation
  // journal keys from colliding across page reloads or multiple open tabs.
  var chatSendSession = Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 8);
  var chatSendSeq = 0;
  // The message id is the join key: the bubble on this page, the turn on the
  // hub and the line in the shared journal all carry it, so the journal's
  // copy lands on the bubble that is already here instead of a second one.
  function sendText(text, reuseID) {
    if (!state.selected || !text) return;
    var botId = state.selected;
    var clientID = reuseID || ("mbot-" + chatSendSession + "-" + (++chatSendSeq));
    var rec = createBubble({ id: clientID, botId: botId, role: "user", text: text, at: new Date().toISOString() });
    rec.el.classList.add("sending");
    rec.send = { text: text, botId: botId, clientID: clientID, pending: true, note: null, retry: null };
    state.bubbles[botId + "|" + clientID] = rec;
    $("thread").appendChild(rec.el);
    $("thread").scrollTop = $("thread").scrollHeight;
    renderThreadSuggestions();
    deliverText(rec, botId, text, clientID);
  }

  // The bubble says what happened to the message. A message that did not
  // arrive used to stay on screen as if it had, and the person had no way
  // to send it again.
  function deliverText(rec, botId, text, clientID) {
    var req = mbotSendMessage(botId, text, clientID);
    api(req.url, { method: req.method, headers: req.headers, body: JSON.stringify(req.body) })
      .then(function (res) {
        if (res.status === 401) { sessionExpired(); return; }
        if (res.ok) {
          markSent(rec);
          var userPublished = publishMyMessage(botId, clientID, text);
          if (res && typeof res.json === "function") {
            res.json().then(function (data) {
              landSendReply(botId, clientID, res.status, data, userPublished);
            }, function () {});
          }
        } else {
          markFailed(rec, res.status);
        }
      })
      .catch(function () { markFailed(rec, 0); });
  }

  // Settled non-run replies (chat, status, ask, schedule, stop/pause/supplement)
  // arrive directly on the POST response because no background run exists to
  // later post them into the journal. Admitted async runs (202) also carry an
  // immediate ack sentence. Paint immediately and publish after the user entry
  // settles so journal seq ordering always keeps user before assistant.
  function landSendReply(botId, clientID, status, data, userPublished) {
    if (!data || typeof data !== "object") return;
    var hasRun = Boolean(data.run_id && String(data.run_id).trim());
    var hasSettledText = Boolean(String(data.send_to_user || data.text || "").trim());
    var isAsync = status === 202 || data.queued === true || data.held === true || data.status === "queued" ||
      (data.status === "running" && hasRun && data.accepted === true && !hasSettledText);
    var text = isAsync
      ? String(data.ack || "").trim()
      : String(data.send_to_user || data.text || data.ack || "").trim();
    if (!text) return;
    var entryID = clientID + (isAsync ? ":ack" : ":reply");
    // Async acks carry ackFor (not requestId), matching Desktop GUI's journal
    // contract so a client syncing the ack never confuses it with the later
    // final result bubble that carries requestId: clientID.
    var rowData = { role: "assistant", content: text };
    if (isAsync) {
      rowData.ack = true;
      rowData.ackFor = clientID;
    } else {
      rowData.requestId = clientID;
    }
    if (state.selected === botId) {
      var key = botId + "|" + entryID;
      var thread = $("thread");
      var follow = mbotNearBottom(thread);
      if (!state.bubbles[key]) {
        var bubbleRec = createBubble({ id: entryID, botId: botId, role: "assistant", text: text, ack: isAsync, at: new Date().toISOString() });
        state.bubbles[key] = bubbleRec;
        thread.appendChild(bubbleRec.el);
        if (follow) thread.scrollTop = thread.scrollHeight;
      }
    }
    var writeBot = function () { publishBotMessage(botId, entryID, rowData); };
    if (userPublished && typeof userPublished.then === "function") {
      userPublished.then(writeBot, writeBot);
    } else {
      writeBot();
    }
  }

  function publishBotMessage(botId, entryID, data) {
    var write = {
      client_id: "mbot",
      entries: [{
        bot_id: botId,
        id: entryID,
        kind: "message",
        data: data
      }]
    };
    api("/api/v1/bots/conversation", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(write)
    }).then(function () {}, function () {});
  }

  // The shared journal is where every client of this person reads the
  // transcript from. The web client used to keep its own messages to
  // itself: another client of the same account never saw them.
  function publishMyMessage(botId, clientID, text) {
    var write = {
      client_id: "mbot",
      entries: [{
        bot_id: botId,
        id: clientID,
        kind: "message",
        data: { role: "user", content: text }
      }]
    };
    return api("/api/v1/bots/conversation", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(write)
    }).then(function () {}, function () {});
  }

  function markSent(rec) {
    rec.el.classList.remove("sending");
    rec.el.classList.remove("failed");
    rec.failed = false;
    var send = rec.send;
    if (!send) return;
    send.pending = false;
    if (send.note && send.note.parentNode && send.note.parentNode.removeChild) send.note.parentNode.removeChild(send.note);
    if (send.retry && send.retry.parentNode && send.retry.parentNode.removeChild) send.retry.parentNode.removeChild(send.retry);
    send.note = null;
    send.retry = null;
  }

  function markFailed(rec, status) {
    rec.el.classList.remove("sending");
    rec.el.classList.add("failed");
    rec.failed = true;
    var send = rec.send;
    if (!send) return;
    var copy = mbotSendFailureCopy(status);
    if (!send.note) {
      send.note = document.createElement("div");
      send.note.className = "send-error";
      rec.el.appendChild(send.note);
    }
    if (send.note.textContent !== copy) send.note.textContent = copy;
    if (!send.retry) {
      send.retry = document.createElement("button");
      send.retry.type = "button";
      send.retry.className = "retry";
      send.retry.textContent = "重试";
      send.retry.addEventListener("click", function () {
        // The same message id goes out again: the hub treats it as the same
        // turn instead of starting a second one.
        rec.el.classList.remove("failed");
        rec.el.classList.add("sending");
        deliverText(rec, send.botId, send.text, send.clientID);
      });
      rec.el.appendChild(send.retry);
    }
  }

  $("composer").addEventListener("submit", function (event) {
    event.preventDefault();
    var text = $("composer-text").value.trim();
    $("composer-text").value = "";
    resetComposerHeight($("composer-text"));
    // 发出去的话进历史：↑ 就能取回来再改一遍。
    if (text) {
      state.history = mbotHistoryPush(state.history, text);
      state.historyIndex = -1;
    }
    sendText(text);
  });

  // Enter sends, Shift+Enter breaks a line; the composing guard keeps IME
  // candidate confirmation from firing the send. ↑↓ 翻自己发过的话，
  // Esc 退出翻看。
  function mbotCaretAtStart(el) {
    return (el.selectionStart || 0) === 0 && (el.selectionEnd || 0) === 0;
  }
  function mbotCaretAtEnd(el) {
    var len = (el.value || "").length;
    return (el.selectionStart || 0) === len && (el.selectionEnd || 0) === len;
  }
  function mbotCaretToEnd(el) {
    var len = (el.value || "").length;
    if (typeof el.setSelectionRange === "function") el.setSelectionRange(len, len);
  }
  function bindEnterToSend(textarea, form) {
    textarea.addEventListener("keydown", function (event) {
      if (event.key === "ArrowUp" && mbotCaretAtStart(textarea)) {
        var up = mbotHistoryStep(state.history, state.historyIndex, -1);
        if (up < 0 || up === state.historyIndex) return;
        state.historyIndex = up;
        textarea.value = state.history[up] || "";
        mbotCaretToEnd(textarea);
        resetComposerHeight(textarea);
        event.preventDefault();
        return;
      }
      if (event.key === "ArrowDown" && state.historyIndex >= 0 && mbotCaretAtEnd(textarea)) {
        var down = mbotHistoryStep(state.history, state.historyIndex, 1);
        state.historyIndex = down;
        textarea.value = down < 0 ? "" : (state.history[down] || "");
        mbotCaretToEnd(textarea);
        resetComposerHeight(textarea);
        event.preventDefault();
        return;
      }
      // 翻历史时 Esc 只退出翻看：清掉标记回到输入框，别把面板一起收走。
      if (event.key === "Escape" && state.historyIndex >= 0) {
        state.historyIndex = -1;
        event.mbotHandled = true;
        return;
      }
      if (event.key !== "Enter" || event.shiftKey) return;
      if (event.isComposing || event.keyCode === 229) return;
      // 点名列表吃掉了这次回车，就不要再把消息发出去。
      if (event.mbotHandled) return;
      event.preventDefault();
      if (typeof form.requestSubmit === "function") {
        form.requestSubmit();
        return;
      }
      if (typeof form.dispatchEvent === "function" && typeof Event === "function") {
        form.dispatchEvent(new Event("submit", { cancelable: true }));
      }
    });
    // 随内容长高，封顶仍交给 CSS 的 max-height；发完落回单行。
    // 替身 DOM 没有 style（也不派发 input），跳过注册。
    if (textarea.style) {
      textarea.addEventListener("input", function () {
        textarea.style.height = "auto";
        textarea.style.height = Math.min(textarea.scrollHeight, 180) + "px";
      });
    }
  }
  function resetComposerHeight(textarea) {
    if (!textarea || !textarea.style) return;
    textarea.style.height = "";
  }
  bindEnterToSend($("composer-text"), $("composer"));

  var conversationTimer = 0;
  var conversationGen = 0;
  var conversationFailures = 0;
  // A dead hub used to be hit every 400ms for as long as the tab was open.
  // Back off, and tell the reader that the messages are not arriving.
  function conversationDelay() {
    if (conversationFailures <= 0) return 400;
    var delay = 400 * Math.pow(2, conversationFailures);
    return delay > 5000 ? 5000 : delay;
  }
  function showOffline(off) {
    var note = $("chat-offline");
    if (!note) return;
    state.offline = off;
    // Compare against the element, not against a remembered flag: the page
    // ships the strip hidden, and the two can disagree after a reset.
    if (note.classList.contains("hidden") === !off) return;
    note.classList.toggle("hidden", !off);
  }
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
    dataJSON(poll.url, null, "GET", { signal: controller.signal }).then(function (res) {
      if (gen !== conversationGen || state.selected !== botId) return;
      conversationFailures = 0;
      showOffline(false);
      var page = res.data || {};
      var entries = (page && page.entries) || [];
      if (page && page.reset) resetThread();
      if (page && typeof page.next === "number") state.after = page.next;
      var visible = mbotVisibleRows(entries);
      // A message that arrives while the page is not in front of the person
      // is an unread one, not a silent one.
      if (visible.length && mbotAway(document.hidden, pageFocused())) {
        state.seen[botId] = true;
      } else {
        // 人在看着这个机器人，看到的就是看过了：记下水位，别的机器人
        // 拿同一个序号来比，就知道这条还没看。
        for (var v = 0; v < visible.length; v++) {
          var seq = Number(visible[v].seq || 0);
          if (seq > (state.seenSeq[botId] || 0)) state.seenSeq[botId] = seq;
        }
      }
      renderRows(entries);
      renderBots();
    }).catch(function () {
      conversationFailures++;
      if (conversationFailures >= 2) showOffline(true);
    }).then(function () {
      if (gen !== conversationGen || state.expired) return;
      conversationTimer = window.setTimeout(pollConversation, conversationDelay());
    });
  }

  // ---------- 机器人列表的聚合视图 ----------

  var overviewTimer = 0;
  var overviewGen = 0;
  var overviewFailures = 0;
  // 聚合接口自己会等：日志不动的时候请求挂在 hub 上，直到有人写了新消息。
  // 这里的间隔只是失败之后的退避。
  function overviewDelay() {
    if (overviewFailures <= 0) return 2000;
    var delay = 2000 * Math.pow(2, overviewFailures);
    return delay > 15000 ? 15000 : delay;
  }
  // 聚合结果落到列表上：每个机器人最后一句话，和它到底看没看。
  function applyOverview(items) {
    var list = items || [];
    for (var i = 0; i < list.length; i++) {
      var item = list[i] || {};
      var botId = String(item.bot_id || "");
      if (!botId) continue;
      var seq = Number(item.seq || 0);
      state.overview[botId] = { seq: seq, at: item.at || "", role: item.role || "", text: item.text || "" };
      // 人正看着这个机器人，就算看过了；别的机器人来的就是一条没看的。
      if (mbotUnread(seq, state.seenSeq[botId])) {
        if (botId === state.selected && !mbotAway(document.hidden, pageFocused())) state.seenSeq[botId] = seq;
        else state.seen[botId] = true;
      }
    }
  }
  function pollOverview() {
    window.clearTimeout(overviewTimer);
    var gen = ++overviewGen;
    // 上一次那个长轮询要掐掉：重新登录或会话过期之后，不能留一个悬空的
    // 25 秒请求在 hub 上挂着。
    if (state.overviewAbort) {
      state.overviewAbort.abort();
      state.overviewAbort = null;
    }
    if (!mbotShouldPoll(hiddenFor())) return;
    var request = mbotOverviewRequest(state.overviewHead);
    var controller = new AbortController();
    state.overviewAbort = controller;
    dataJSON(request.url, null, "GET", { signal: controller.signal }).then(function (res) {
      if (gen !== overviewGen || state.expired) return;
      overviewFailures = 0;
      var page = res.data || {};
      // 日志没了（hub 换了一个）：从头再来。
      if (page.reset) {
        state.overview = {};
        state.overviewHead = 0;
      }
      if (typeof page.head === "number") state.overviewHead = page.head;
      applyOverview(page.items || []);
      renderBots();
    }).catch(function () {
      overviewFailures++;
    }).then(function () {
      if (gen !== overviewGen || state.expired) return;
      overviewTimer = window.setTimeout(pollOverview, overviewDelay());
    });
  }

  var pictureGen = 0;
  var pictureAbort = null;
  function closePicture() {
    window.clearTimeout(state.frameTimer);
    if (state.pictureSocket) {
      state.pictureSocket.onmessage = null;
      // 主动拆流不是故障：压掉 onclose，别让它走进重连计数。
      state.pictureSocket.onclose = null;
      state.pictureSocket.onerror = null;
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
    window.clearTimeout(state.pictureRetryTimer);
    state.pictureRetryTimer = 0;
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

  // Where on the device did the person click? The screenshot is taken at the
  // device resolution and shown scaled down, so the click has to be mapped
  // back before it is sent.
  function tapPoint(event, img) {
    var rect = null;
    if (img && typeof img.getBoundingClientRect === "function") rect = img.getBoundingClientRect();
    var x = 0, y = 0;
    if (rect && rect.width && rect.height) {
      var cx = typeof event.clientX === "number" ? event.clientX : (event.offsetX || 0);
      var cy = typeof event.clientY === "number" ? event.clientY : (event.offsetY || 0);
      x = cx - (rect.left || 0);
      y = cy - (rect.top || 0);
    } else {
      x = event.offsetX || 0;
      y = event.offsetY || 0;
    }
    var naturalW = img ? (img.naturalWidth || 0) : 0;
    var naturalH = img ? (img.naturalHeight || 0) : 0;
    var shownW = rect ? (rect.width || 0) : 0;
    var shownH = rect ? (rect.height || 0) : 0;
    var scaled = mbotDevicePoint(x, y, shownW, shownH, naturalW, naturalH);
    return scaled || { x: Math.round(x), y: Math.round(y) };
  }

  // h264 播放器：二进制是视频帧，文本是控制消息（hello/lease/display_state）。
  // 取得控制权的时候，指针和键盘走同一条 socket 的 JSON 输入事件，跟图形
  // 界面的播放器是同一份协议；没有租约（lease 不是 you）时一个输入都不发。
  // onDead 报告播放不了的原因（closed=连接断开，silent=一直没数据，stale=
  // 画面停更，unsupported=浏览器不解码），由调用方重连 —— 以前这里静默
  // 黑屏，接管重建的那条 socket 一失败画面就再也回不来。
  function attachH264(canvas, socket, botId, onDead) {
    var ctx = canvas.getContext("2d");
    var decoder = null;
    var needKey = true;
    var isMac = /Mac|iPhone|iPad/.test((typeof navigator !== "undefined" && navigator.platform) || "");
    var wantsInput = !!state.controlByBot[botId];
    var inputOn = false;
    var lease = "";
    var seq = 1;
    var pending = [];
    var flushQueued = false;
    var held = {};
    var wheelAcc = [0, 0];
    var dead = false;
    var gotData = false;
    var lastPaintAt = 0;
    var painted = false;
    var silentTimer = 0;
    var staleTimer = 0;
    function stopWatchdogs() {
      window.clearTimeout(silentTimer);
      window.clearInterval(staleTimer);
      silentTimer = 0;
      staleTimer = 0;
    }
    function fail(kind) {
      if (dead) return;
      dead = true;
      stopWatchdogs();
      if (socket.readyState !== 3) {
        socket.onclose = null;
        socket.onerror = null;
        try { socket.close(); } catch (err) {}
      }
      if (typeof onDead === "function") onDead(kind);
    }
    function resetDecoder() {
      try { if (decoder && decoder.state !== "closed") decoder.close(); } catch (err) {}
      decoder = null;
      needKey = true;
    }
    function send(type, extra) {
      if (socket.readyState !== 1) return;
      var body = extra || {};
      body.type = type;
      if (type === "input") {
        body.seq = seq;
        seq += 1;
      }
      try { socket.send(JSON.stringify(body)); } catch (err) {}
    }
    function queue(event) {
      if (!inputOn) return;
      pending = mbotH264Queue(pending, event);
      if (flushQueued) return;
      flushQueued = true;
      window.setTimeout(function () {
        flushQueued = false;
        if (!pending.length) return;
        var batch = pending;
        pending = [];
        send("input", { events: batch });
      }, 0);
    }
    function point(event) {
      var rect = canvas.getBoundingClientRect();
      return mbotSurfacePoint(rect, canvas.width, canvas.height, event.clientX, event.clientY);
    }
    function onVideo(buf) {
      var split;
      try { split = mbotH264VideoMessage(buf); } catch (err) { return; }
      var h = split.h || {};
      var data = split.data;
      if (typeof VideoDecoder === "undefined" || typeof EncodedVideoChunk === "undefined") {
        fail("unsupported");
        return;
      }
      if (!decoder || decoder.state === "closed") {
        if (!h.key) return;
        decoder = new VideoDecoder({
          output: function (frame) {
            try {
              if (canvas.width !== frame.displayWidth) canvas.width = frame.displayWidth;
              if (canvas.height !== frame.displayHeight) canvas.height = frame.displayHeight;
              ctx.drawImage(frame, 0, 0);
              canvas.dataset.live = "1";
              lastPaintAt = Date.now();
              if (!painted) {
                painted = true;
                // 第一帧出图才算连上：重试计数在这里清零，之后的断流
                // 才是新一轮故障。
                state.pictureRetries[botId] = 0;
                window.clearInterval(staleTimer);
                staleTimer = window.setInterval(function () {
                  if (dead || !lastPaintAt) return;
                  if (Date.now() - lastPaintAt > mbotH264StaleFrameMs()) fail("stale");
                }, 3000);
              }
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
    function onControl(message) {
      if (message.type === "hello" || message.type === "lease") {
        var was = lease;
        if (message.type === "lease") lease = message.holder || "";
        inputOn = wantsInput && !!message.input;
        if (message.type === "hello") {
          // 开流先要一帧关键帧，画面出来得快。
          send("request_keyframe");
          if (message.display_state && message.display_state !== "running") showStreamStopped();
        }
        if (was === "you" && lease !== "you") releaseHeld();
      } else if (message.type === "display_state") {
        if (message.state && message.state !== "running") showStreamStopped();
      } else if (message.type === "input_error" && message.code === "sequence_gap" && typeof message.expected === "number") {
        seq = message.expected;
      }
      setLeaseBadge(botId, lease);
    }
    function releaseHeld() {
      var any = false;
      for (var code in held) {
        if (Object.prototype.hasOwnProperty.call(held, code)) any = true;
      }
      held = {};
      wheelAcc = [0, 0];
      if (any) queue({ t: "release" });
    }
    function showStreamStopped() {
      // 画面停了不等于任务停了：状态行说清楚，socket 由重连逻辑处理。
      setStageStatusCopy("桌面画面未运行（可能正在休眠）");
    }
    socket.binaryType = "arraybuffer";
    socket.onmessage = function (event) {
      gotData = true;
      if (event.data instanceof ArrayBuffer) { onVideo(event.data); return; }
      if (typeof event.data !== "string") return;
      var message;
      try { message = JSON.parse(event.data); } catch (err) { return; }
      if (message && typeof message === "object") onControl(message);
    };
    // 握手失败/被上游拒绝时浏览器只给 onerror+onclose，不告诉状态码。
    // 断了就报给调用方，由它换新 token 重连 —— 状态行不再永远「正在观看」。
    socket.onclose = function () { fail("closed"); };
    socket.onerror = function () {};
    // 10 秒一条消息都没有：上游多半没给流（403/502/503 都走不到这里）。
    silentTimer = window.setTimeout(function () {
      if (!gotData) fail("silent");
    }, mbotH264SilentStartMs());
    canvas.tabIndex = 0;
    canvas.addEventListener("pointerdown", function (event) {
      if (!inputOn) return;
      var button = mbotH264Button(event.button);
      if (button) {
        var at = point(event);
        queue({ t: "down", b: button, x: at.x, y: at.y });
      }
      if (event.preventDefault) event.preventDefault();
    });
    canvas.addEventListener("pointermove", function (event) {
      if (!inputOn) return;
      var at = point(event);
      queue({ t: "move", x: at.x, y: at.y });
    });
    canvas.addEventListener("pointerup", function (event) {
      if (!inputOn) return;
      var button = mbotH264Button(event.button);
      if (button) {
        var at = point(event);
        queue({ t: "up", b: button, x: at.x, y: at.y });
      }
      if (event.preventDefault) event.preventDefault();
    });
    canvas.addEventListener("wheel", function (event) {
      if (!inputOn) return;
      if (event.preventDefault) event.preventDefault();
      // 触控板一格滚不出 100 像素：跟图形界面一样把增量攒到满格再发。
      var k = event.deltaMode === 1 ? 33 : event.deltaMode === 2 ? 400 : 1;
      wheelAcc[0] += (event.deltaX || 0) * k;
      wheelAcc[1] += (event.deltaY || 0) * k;
      var dx = Math.trunc(wheelAcc[0] / 100);
      var dy = Math.trunc(wheelAcc[1] / 100);
      if (!dx && !dy) return;
      wheelAcc[0] -= dx * 100;
      wheelAcc[1] -= dy * 100;
      var at = point(event);
      queue({ t: "wheel", dx: dx, dy: dy, x: at.x, y: at.y });
    });
    canvas.addEventListener("keydown", function (event) {
      if (!inputOn) return;
      var code = mbotH264KeyCode(event.code, isMac);
      if (!code) return;
      if (event.preventDefault) event.preventDefault();
      held[code] = true;
      queue({ t: "key", code: code, down: true });
    });
    canvas.addEventListener("keyup", function (event) {
      if (!inputOn) return;
      var code = mbotH264KeyCode(event.code, isMac);
      if (!code) return;
      if (event.preventDefault) event.preventDefault();
      delete held[code];
      queue({ t: "key", code: code, down: false });
    });
    // 返回的清理函数把看门狗一并拆掉，并压住 onDead：closePicture 是
    // 调用方主动拆流（换机器人、接管重建），不是故障。
    return function cleanup() {
      dead = true;
      stopWatchdogs();
      resetDecoder();
    };
  }

  function openComputer() {
    var bot = selectedBot();
    updateComputerBar();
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
      setStageStatusCopy("");
      setLeaseBadge(bot ? bot.id : "", "");
      setComputerCaption("");
      showStageNote(mbotNoComputerCopy());
      return;
    }
    if (!state.computerOpen) return;
    setComputerCaption(bot);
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
        setStageStatusCopy("");
        showStageNote(mbotNoComputerCopy());
        return;
      }
      var view = res.data || {};
      state.viewByBot[bot.id] = view;
      updateComputerBar();
      var kind = mbotDesktopEmptyKind(view.desktop_state);
      if (kind) {
        setStageStatusCopy("");
        setLeaseBadge(bot.id, "");
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showAsleep(bot.id, kind);
        updateComputerBar();
        return;
      }
      var holding = !!state.controlByBot[bot.id];
      setLeaseBadge(bot.id, "");
      var pointer = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap" });
      if (pointer) {
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        setStageStatusCopy(mbotStageStatus(view, ""));
        showStageNote("正在读取这台设备的画面");
        stage.onpointerdown = function (event) {
          if (event.target && event.target.closest && event.target.closest("button")) return;
          if (!state.controlByBot[bot.id]) return;
          var img = stage.querySelector("img.frame");
          var point = tapPoint(event, img);
          var body = mbotPointerInput(bot.desktop_type, bot.id, { action: "tap", x: point.x, y: point.y });
          if (!body) return;
          json(body.url, body.body);
        };
        pollFrame(bot.id);
        return;
      }
      var socketURL = mbotHandoffSocket(view.novnc_url, window.location.href, holding);
      if (!socketURL) {
        // 非 vnc 页（如本地电脑的 frame-ticket view.html）没有 /h264 可连：
        // 用 iframe 直出 gated 页本身，不再把 WS 打在截图接口上。
        if (mbotHandoffPageKind(view.novnc_url, window.location.href) === "page") {
          showHandoffFrame(view);
          return;
        }
        setStageStatusCopy("");
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showAsleep(bot.id, "asleep");
        return;
      }
      stage.textContent = "";
      showComputerNote("computer-lock", holding ? "" : mbotReadOnlyCopy());
      showComputerNote("computer-attention", mbotWatchAttention(view));
      setStageStatusCopy(mbotStageStatus(view, ""));
      var canvas = document.createElement("canvas");
      stage.appendChild(canvas);
      var socket = new WebSocket(socketURL);
      state.pictureSocket = socket;
      state.h264Close = attachH264(canvas, socket, bot.id, function (kind) {
        onH264Death(bot, view, socket, kind);
      });
    }).catch(function () {
      if (gen !== pictureGen || !state.computerOpen || state.selected !== bot.id) return;
      setStageStatusCopy("");
      showStageNote(mbotNoComputerCopy());
    });
  }

  // 播放器报了死亡。只有「死掉的那条还是当前这条」才处理 —— 接管重建、
  // 换机器人时旧 socket 的死亡不算数。先有限次自动重连（重走 openComputer
  // 重新 hold，换新签的 gate token），超限给手动出口。
  function onH264Death(bot, view, socket, kind) {
    if (state.pictureSocket !== socket) return;
    if (!state.computerOpen || state.selected !== bot.id) return;
    closePicture();
    var count = (state.pictureRetries[bot.id] || 0) + 1;
    state.pictureRetries[bot.id] = count;
    if (kind === "unsupported") {
      // 浏览器不解码，重连多少次都一样：直接给出口。
      showPictureFailure(bot, view, kind);
      return;
    }
    if (count > mbotH264MaxRetries()) {
      showPictureFailure(bot, view, kind);
      return;
    }
    setStageStatusCopy("画面连接断开，正在重连…");
    window.clearTimeout(state.pictureRetryTimer);
    state.pictureRetryTimer = window.setTimeout(function () {
      state.pictureRetryTimer = 0;
      if (!state.computerOpen || state.selected !== bot.id) return;
      openComputer();
    }, mbotH264RetryDelayMs(count));
  }

  // 连不上（或连上了不出画面）的出口：手动重连，或直接打开网页画面。
  function showPictureFailure(bot, view, kind) {
    var stage = $("computer-stage");
    stage.textContent = "";
    stage.dataset.wake = "";
    var box = document.createElement("div");
    box.className = "computer-empty";
    var note = document.createElement("p");
    note.textContent = kind === "unsupported"
      ? "此浏览器不支持视频解码（WebCodecs）。换新版 Chrome / Edge，或用网页画面打开。"
      : "画面连不上：重试了几次都没有成功。";
    var actions = document.createElement("div");
    actions.className = "computer-failure-actions";
    var again = document.createElement("button");
    again.type = "button";
    again.className = "primary";
    again.textContent = "重新连接";
    again.addEventListener("click", function () {
      state.pictureRetries[bot.id] = 0;
      openComputer();
    });
    actions.appendChild(again);
    if (view && view.novnc_url) {
      var open = document.createElement("button");
      open.type = "button";
      open.textContent = "用网页画面打开";
      open.addEventListener("click", function () {
        window.open(view.novnc_url, "_blank", "noopener");
      });
      actions.appendChild(open);
    }
    box.appendChild(note);
    box.appendChild(actions);
    stage.appendChild(box);
    setStageStatusCopy("");
  }

  // 本地电脑等 frame-ticket 页面：没有 /h264，画面就是这张 gated 网页。
  // 输入不在这里做（hub 的输入接口只覆盖手机/平板），先说清楚。
  function showHandoffFrame(view) {
    var stage = $("computer-stage");
    stage.textContent = "";
    stage.dataset.wake = "";
    var wrap = document.createElement("div");
    wrap.className = "computer-frame";
    var frame = document.createElement("iframe");
    frame.src = view.novnc_url;
    frame.title = "电脑画面";
    wrap.appendChild(frame);
    stage.appendChild(wrap);
    setStageStatusCopy(mbotStageStatus(view, ""));
    showComputerNote("computer-lock", "这台电脑的画面走网页直出；输入要在装了 MaClaw 的那台电脑上操作。");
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

  // ---------- 右侧面板：头部、页签、电脑控制 ----------

  // 头部：头像、名字。说明那行放在页签下面，跟图形界面的面板一样。
  function renderComputerHead() {
    var bot = selectedBot();
    var avatar = $("computer-avatar");
    var name = $("computer-bot-name");
    var who = bot ? (bot.name || bot.id) : "";
    name.textContent = who || "电脑";
    var initial = (Array.from(String(who || ""))[0] || "").toUpperCase();
    avatar.dataset.initial = initial;
    if (bot && bot.color) avatar.style.background = bot.color;
    else avatar.style.background = "";
    avatar.dataset.shape = bot && bot.shape ? bot.shape : "";
    renderComputerDesc();
  }

  function renderComputerDesc() {
    var bot = selectedBot();
    var host = $("computer-desc");
    if (!host) return;
    var copy = bot && bot.description ? bot.description : "";
    if (host.textContent !== copy) host.textContent = copy;
    host.classList.toggle("hidden", !copy);
  }

  function setComputerCaption(bot) {
    var note = $("computer-caption");
    var copy = bot && (bot.name || bot.id) ? (bot.name || bot.id) + " 的屏幕" : "";
    if (note.textContent !== copy) note.textContent = copy;
    note.classList.toggle("hidden", !copy);
  }

  function setStageStatusCopy(copy) {
    var note = $("computer-status");
    if (!note) return;
    if (note.textContent !== copy) note.textContent = copy;
    note.classList.toggle("hidden", !copy);
  }

  // 租约徽标：同一条 socket 的 lease 消息说谁在控制。空租约回到观看那句。
  function setLeaseBadge(botId, lease) {
    if (lease) state.leaseByBot[botId] = lease;
    else delete state.leaseByBot[botId];
    if (!botId || botId !== state.selected || state.computerTab !== "computer") return;
    var view = state.viewByBot[botId] || {};
    setStageStatusCopy(mbotStageStatus(view, lease));
  }

  // 底部控制条：仅观看 / 取得控制权，加一个在等人的交还按钮。
  function updateComputerBar() {
    var bot = selectedBot();
    var watch = $("computer-watch");
    var take = $("computer-take");
    var handback = $("computer-handback");
    var holding = !!(bot && state.controlByBot[bot.id]);
    watch.classList.toggle("is-active", !holding);
    watch.setAttribute("aria-pressed", holding ? "false" : "true");
    take.classList.toggle("is-active", holding);
    take.setAttribute("aria-pressed", holding ? "true" : "false");
    take.textContent = holding ? "退出键盘控制" : "取得控制权";
    var attention = bot && state.viewByBot[bot.id] && mbotWatchAttention(state.viewByBot[bot.id]);
    handback.classList.toggle("hidden", !(bot && (holding || attention)));
    $("computer-expand").classList.toggle("hidden", !(bot && botHasComputer(bot)));
  }

  // 持有键盘要续期：Hub 的 hold 只保 20 秒，图形界面每 8 秒重新认领
  // 一次，这里也是。放手（标志清掉）就不再续。
  function armControlHeartbeat(botId) {
    window.clearTimeout(state.controlTimer);
    state.controlTimer = window.setTimeout(function () {
      if (!state.controlByBot[botId]) return;
      var control = mbotDesktopControl(botId, true);
      json(control.url, control.body, control.method).then(function () {
        if (state.controlByBot[botId]) armControlHeartbeat(botId);
      }, function () {
        if (state.controlByBot[botId]) armControlHeartbeat(botId);
      });
    }, 8000);
  }

  function stopControlHeartbeat() {
    window.clearTimeout(state.controlTimer);
    state.controlTimer = 0;
  }

  function takeComputer() {
    var bot = selectedBot();
    if (!bot || !botHasComputer(bot)) return;
    var botId = bot.id;
    // 机器人在开电脑干活的时候，接管先把它手上的活按住（跟图形界面一样
    // 用 takeover 原因暂停），交还时 Hub 自己发续作消息让它接着跑。
    var runs = state.runsByBot[botId] || [];
    for (var i = 0; i < runs.length; i++) {
      if (runs[i] && runs[i].run_id && !runs[i].paused) {
        var pause = mbotRunAction(botId, runs[i].run_id, "pause");
        json(pause.url, pause.body, pause.method).then(function () {}, function () {});
      }
    }
    var control = mbotDesktopControl(botId, true);
    json(control.url, control.body, control.method).then(function (res) {
      if (state.selected !== botId) return;
      if (!res || res.status >= 400) return;
      state.controlByBot[botId] = true;
      armControlHeartbeat(botId);
      updateComputerBar();
      if (state.computerTab === "computer") openComputer();
    }).catch(function () {});
  }

  function releaseComputerControl() {
    var bot = selectedBot();
    if (!bot) return;
    var botId = bot.id;
    var control = mbotDesktopControl(botId, false);
    json(control.url, control.body, control.method).then(function () {}, function () {});
    delete state.controlByBot[botId];
    delete state.leaseByBot[botId];
    stopControlHeartbeat();
    updateComputerBar();
    if (state.computerTab === "computer") openComputer();
  }

  function handBackToBot() {
    var bot = selectedBot();
    if (!bot) return;
    var botId = bot.id;
    var handback = mbotDesktopHandback(botId);
    json(handback.url, handback.body, handback.method).then(function () {
      if (state.selected !== botId) return;
      delete state.controlByBot[botId];
      delete state.leaseByBot[botId];
      stopControlHeartbeat();
      updateComputerBar();
      if (state.computerTab === "computer") openComputer();
    }).catch(function () {});
  }

  function toggleComputerExpand() {
    state.expanded = !state.expanded;
    $("computer").dataset.expanded = state.expanded ? "1" : "";
    $("computer-scrim").classList.toggle("hidden", !state.expanded);
    $("computer-expand").classList.toggle("is-active", state.expanded);
    if (!state.expanded) return;
    var canvas = $("computer-stage").querySelector("canvas");
    if (canvas) canvas.focus();
  }

  function setComputerTab(tab) {
    if (state.computerTab === tab) return;
    var wasComputer = state.computerTab === "computer";
    state.computerTab = tab;
    var tabs = $("computer-tabs").children || [];
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].classList.toggle("is-active", tabs[i].dataset.tab === tab);
    }
    var panels = {
      details: "panel-details",
      schedules: "panel-schedules",
      tasks: "panel-tasks",
      artifacts: "panel-artifacts",
      computer: "panel-computer"
    };
    for (var name in panels) {
      if (!Object.prototype.hasOwnProperty.call(panels, name)) continue;
      $(panels[name]).classList.toggle("hidden", name !== tab);
    }
    if (wasComputer) stopPicture();
    refreshComputerTab();
  }

  // 面板切到哪一页，就刷新哪一页的数据。电脑页的画面由 openComputer 管。
  function refreshComputerTab() {
    var bot = selectedBot();
    if (state.computerTab === "computer") {
      openComputer();
      return;
    }
    if (!state.computerOpen || !bot) return;
    if (state.computerTab === "details") renderDetailPanel();
    else if (state.computerTab === "tasks") { renderTasksPanel(); pollRuns(); }
    else if (state.computerTab === "schedules") loadSchedules();
    else if (state.computerTab === "artifacts") loadArtifacts();
  }

  function renderDetailPanel() {
    var bot = selectedBot();
    var host = $("panel-details");
    if (!bot) { host.textContent = ""; return; }
    var view = state.viewByBot[bot.id] || {};
    host.textContent = "";
    var rows = mbotDetailRows(bot, view);
    var sheet = document.createElement("dl");
    sheet.className = "computer-sheet";
    for (var i = 0; i < rows.length; i++) {
      var dt = document.createElement("dt");
      dt.textContent = rows[i].name;
      var dd = document.createElement("dd");
      dd.textContent = rows[i].value;
      sheet.appendChild(dt);
      sheet.appendChild(dd);
    }
    host.appendChild(sheet);
  }

  // ---------- 任务面板 ----------

  var runsPollSeq = 0;

  function invalidateRunsPoll() {
    runsPollSeq += 1;
    if (state.runsAbort) { state.runsAbort.abort(); state.runsAbort = null; }
  }

  function extractTaskErr(res, fallback) {
    if (res && res.data) {
      if (typeof res.data.message === "string" && res.data.message.trim()) return res.data.message.trim();
      if (typeof res.data.error === "string" && res.data.error.trim()) return res.data.error.trim();
      if (res.data.error && typeof res.data.error.message === "string" && res.data.error.message.trim()) return res.data.error.message.trim();
    }
    if (res && res.status) return fallback + "（" + res.status + "）";
    return fallback;
  }

  // 在跑的任务常驻轮询：聊天头部的状态行和「正在做」那一行都吃这份数据，
  // 任务页签也用它。五秒一拍，页面不在眼前时只挂节奏不打扰。
  function pollRuns() {
    window.clearTimeout(state.runsTimer);
    var bot = selectedBot();
    if (!bot || state.expired) return;
    if (!mbotShouldPoll(hiddenFor())) {
      state.runsTimer = window.setTimeout(pollRuns, 6000);
      return;
    }
    invalidateRunsPoll();
    var seq = runsPollSeq;
    var controller = new AbortController();
    state.runsAbort = controller;
    var botId = bot.id;
    var read = mbotPanelRead(botId, "runs");
    api(read.url, { method: read.method, signal: controller.signal }).then(function (res) {
      if (seq !== runsPollSeq || state.selected !== botId || state.expired) return null;
      if (!res.ok) return null;
      return res.json().then(function (data) {
        if (seq !== runsPollSeq || state.selected !== botId || state.expired) return null;
        state.runsByBot[botId] = (data && data.items) || [];
        state.runsFailures = 0;
        renderChatStatus();
        if (state.computerTab === "tasks" && state.computerOpen) renderTasksPanel();
        return null;
      });
    }).catch(function () {
      if (seq !== runsPollSeq || state.selected !== botId) return;
      state.runsFailures++;
    }).then(function () {
      if (seq !== runsPollSeq || state.selected !== botId || state.expired) return;
      state.runsTimer = window.setTimeout(pollRuns, 6000);
    });
  }

  // 在跑（排队也算）还没失联的那几件。
  function liveRunsOf(runs) {
    var out = [];
    var list = runs || [];
    for (var i = 0; i < list.length; i++) {
      var run = list[i];
      if (run && run.run_id && !run.stale && (run.status === "running" || run.status === "queued")) out.push(run);
    }
    return out;
  }

  // 头像下的状态：等回复 / 正在做 / 空闲。
  function renderChatStatus() {
    var bot = selectedBot();
    var runs = bot ? (state.runsByBot[bot.id] || []) : [];
    var status = mbotChatStatus(runs);
    var el = $("chat-status");
    el.dataset.tone = status.tone;
    el.classList.toggle("is-working", status.tone !== "idle");
    $("chat-status-text").textContent = status.text;
    var waitingTasks = 0;
    for (var wi = 0; wi < runs.length; wi++) {
      var wr = runs[wi];
      if (!wr || wr.stale) continue;
      var wst = String(wr.commitment_status || wr.status || "").trim().toLowerCase();
      if (wst === "in_progress" || wst === "completed" || wst === "closed") continue;
      var wreason = String(wr.commitment_wait_reason || "").trim().toLowerCase();
      if (wr.waiting_for_user || wreason === "user_input" || wreason === "manual_review") waitingTasks += 1;
    }
    var tabHost = $("computer-tabs");
    var tabNodes = (tabHost && tabHost.children) || [];
    for (var ti = 0; ti < tabNodes.length; ti++) {
      if (tabNodes[ti] && tabNodes[ti].dataset && tabNodes[ti].dataset.tab === "tasks") {
        tabNodes[ti].dataset.waiting = waitingTasks > 0 ? String(waitingTasks) : "";
      }
    }
    renderChatProcessing(bot, runs);
  }

  // 「正在做」那一行：钉在输入框上方，滚聊天不会看不见。圆点是暂停。
  function renderChatProcessing(bot, runs) {
    var row = $("chat-processing");
    var live = liveRunsOf(runs);
    if (!bot || !live.length) {
      row.classList.add("hidden");
      return;
    }
    row.classList.remove("hidden");
    var label = "正在做：" + mbotClip(live[0].task || live[0].run_id || "", 32);
    if (live.length > 1) label += " · " + live.length + " 件同时在做";
    $("chat-processing-label").textContent = label;
    var step = mbotRunStepText(live[0]);
    var st = $("chat-processing-status");
    st.textContent = step;
    st.classList.toggle("hidden", !step);
  }

  function renderChatHead() {
    var bot = selectedBot();
    var name = bot ? (bot.name || bot.id) : "";
    $("chat-title").textContent = name;
    var avatar = $("chat-avatar");
    avatar.dataset.initial = (Array.from(String(name))[0] || "").toUpperCase();
    avatar.style.background = bot && bot.color ? bot.color : "";
    avatar.dataset.shape = bot && bot.shape ? bot.shape : "";
    $("composer-text").placeholder = name ? "有什么想交给 " + name + "？" : "发一条消息";
    renderChatStatus();
  }

  var lastRenderedTasksJSON = "";

  function renderTasksPanel(force) {
    var bot = selectedBot();
    var host = $("panel-tasks");
    if (!bot) { host.textContent = ""; lastRenderedTasksJSON = ""; return; }
    var runs = state.runsByBot[bot.id] || [];
    var active = typeof document !== "undefined" ? document.activeElement : null;
    var activeDraftKey = (active && active.dataset && active.dataset.taskDraftKey) ? String(active.dataset.taskDraftKey) : "";
    var activeStart = activeDraftKey && typeof active.selectionStart === "number" ? active.selectionStart : -1;
    var activeEnd = activeDraftKey && typeof active.selectionEnd === "number" ? active.selectionEnd : -1;
    var snap = "";
    try { snap = bot.id + "|" + JSON.stringify(runs); } catch (e) { snap = ""; }
    if (!force && activeDraftKey && snap && snap === lastRenderedTasksJSON) {
      return;
    }
    lastRenderedTasksJSON = snap;
    host.textContent = "";
    if (!runs.length) {
      var empty = document.createElement("p");
      empty.className = "computer-empty";
      empty.textContent = "这个机器人现在没有在做的任务。";
      host.appendChild(empty);
      return;
    }
    for (var i = 0; i < runs.length; i++) {
      host.appendChild(computerRunRow(bot, runs[i]));
    }
    if (activeDraftKey && typeof host.querySelector === "function") {
      var restored = host.querySelector('input[data-task-draft-key="' + activeDraftKey.replace(/"/g, '\\"') + '"]');
      if (restored && typeof restored.focus === "function") {
        restored.focus();
        if (activeStart >= 0 && typeof restored.setSelectionRange === "function") {
          try { restored.setSelectionRange(activeStart, activeEnd >= 0 ? activeEnd : activeStart); } catch (e) {}
        }
      }
    }
    updateComputerBar();
  }

  var taskReplyDrafts = {};
  var taskReplyOpen = {};
  var taskReplyMulti = {};
  var taskReplyBusy = {};
  var taskReplyNote = {};
  var taskAnswerSeq = 0;

  function taskAskKey(cid, question, options) {
    var q = String(question || "").trim().replace(/\s+/g, " ");
    var opts = (options || []).join("\x1f");
    return String(cid || "") + "\x1e" + q + "\x1e" + opts;
  }

  function normalizeTaskAskText(text) {
    return String(text || "").trim().replace(/\s+/g, " ").toLowerCase();
  }

  function resolveTaskAskInChat(botId, run, answer) {
    var pending = (run && run.commitment_pending_ask) || null;
    var isHandoff = !!(pending && pending.handoff_answers);
    var q = normalizeTaskAskText((pending && pending.question) || (run && run.commitment_open_question) || "");
    var ans = normalizeTaskAskText(answer);
    var ansParts = String(answer || "").split(/[；;]/).map(normalizeTaskAskText).filter(Boolean);
    var prefix = String(botId || "") + "|";
    for (var key in state.bubbles) {
      if (!Object.prototype.hasOwnProperty.call(state.bubbles, key) || key.indexOf(prefix) !== 0) continue;
      var rec = state.bubbles[key];
      var row = rec && rec.row;
      if (!row || row.role !== "assistant") continue;
      var hasOptions = !!(row.askOptions && row.askOptions.length);
      var hasTakeover = row.takeover === true;
      if (!hasOptions && !(isHandoff && hasTakeover)) continue;
      var rowText = normalizeTaskAskText(row.text);
      var sameQuestion = !!q && !!rowText && (rowText === q || (q.length >= 8 && rowText.length >= 8 && (rowText.indexOf(q) >= 0 || q.indexOf(rowText) >= 0)));
      var sameOption = false;
      if (hasOptions) {
        for (var i = 0; i < row.askOptions.length; i++) {
          var optNorm = normalizeTaskAskText(row.askOptions[i]);
          if ((ans && optNorm === ans) || (ansParts.length && ansParts.indexOf(optNorm) >= 0)) {
            sameOption = true;
            break;
          }
        }
      }
      var sameHandoff = isHandoff && hasTakeover;
      if (!sameQuestion && !sameOption && !sameHandoff) continue;
      if (hasOptions) {
        row.askOptions = null;
        dropPart(rec, "ask");
      }
      if (sameHandoff) {
        row.takeover = false;
        dropPart(rec, "takeover");
      }
      if (row.id) {
        var patch = mbotResolveAsk(botId, row.id, "mbot");
        api(patch.url, { method: patch.method, headers: patch.headers, body: JSON.stringify(patch.body) }).catch(function () {});
      }
    }
  }

  function submitTaskAnswer(bot, run, answer) {
    var text = String(answer || "").trim();
    if (!text) return;
    var cid = String(run.commitment_id || "").trim();
    if (!cid) {
      sendText(text);
      return;
    }
    if (taskReplyBusy[cid]) return;
    taskReplyBusy[cid] = true;
    taskReplyNote[cid] = { text: "正在发送回复…", error: false };
    renderTasksPanel(true);
    var msgID = "web-task-answer-" + chatSendSession + "-" + (++taskAnswerSeq);
    var req = mbotCommitmentAction(bot.id, cid, "answers", { answer: text, message_id: msgID });
    json(req.url, req.body, req.method).then(function (res) {
      delete taskReplyBusy[cid];
      if (!res || res.status >= 400) {
        var errMsg = extractTaskErr(res, "发送回复失败，请重试");
        taskReplyNote[cid] = { text: errMsg, error: true };
        renderTasksPanel(true);
        if (res && res.status === 409) pollRuns();
        return;
      }
      resolveTaskAskInChat(bot.id, run, text);
      delete taskReplyDrafts[cid];
      delete taskReplyOpen[cid];
      delete taskReplyNote[cid];
      var prefix = cid + "\x1e";
      for (var mk in taskReplyMulti) {
        if (Object.prototype.hasOwnProperty.call(taskReplyMulti, mk) && mk.indexOf(prefix) === 0) {
          delete taskReplyMulti[mk];
        }
      }
      invalidateRunsPoll();
      var list = state.runsByBot[bot.id] || [];
      for (var i = 0; i < list.length; i++) {
        if (list[i] && list[i].commitment_id === cid) {
          list[i] = Object.assign({}, list[i], {
            status: list[i].run_id ? list[i].status : "in_progress",
            waiting_for_user: false,
            commitment_status: "in_progress",
            commitment_wait_reason: "none",
            commitment_open_question: "",
            commitment_pending_ask: null,
            step: "已收到回复，正在继续…"
          });
        }
      }
      renderChatStatus();
      renderTasksPanel(true);
      pollRuns();
    }, function () {
      delete taskReplyBusy[cid];
      taskReplyNote[cid] = { text: "网络异常，回复未发出，请重试", error: true };
      renderTasksPanel(true);
    });
  }

  function computerRunRow(bot, run) {
    var row = document.createElement("div");
    row.className = "computer-run";
    row.dataset.runId = run.run_id || "";
    if (run.commitment_id) row.dataset.commitmentId = run.commitment_id;
    var cid = String(run.commitment_id || "").trim();
    var waitReason = String(run.commitment_wait_reason || "").trim();
    var waitsOnPerson = waitReason === "user_input" || waitReason === "manual_review";
    var pendingAsk = run.commitment_pending_ask || null;
    var openQuestion = String(run.commitment_open_question || "").trim();
    var askQuestion = String((pendingAsk && pendingAsk.question) || openQuestion || "").trim();
    var rawOptions = (pendingAsk && Array.isArray(pendingAsk.options)) ? pendingAsk.options : [];
    var options = [];
    for (var idx = 0; idx < rawOptions.length; idx++) {
      var trimmedOpt = String(rawOptions[idx] || "").trim();
      if (trimmedOpt) options.push(trimmedOpt);
    }
    var inputType = String((pendingAsk && pendingAsk.input_type) || "").trim().toLowerCase();
    var multiAsk = inputType === "multi_choice";
    var secretAsk = inputType === "secret" || inputType === "secret_fill";
    var statusClean = String(run.commitment_status || run.status || "").trim().toLowerCase();
    var liveWait = (waitsOnPerson || run.waiting_for_user === true) && statusClean !== "in_progress" && statusClean !== "completed" && statusClean !== "closed";
    var showAsk = liveWait && !!(pendingAsk || cid);

    var tone = mbotRunTone(run.status);
    var mark = document.createElement("span");
    mark.className = "run-tone " + tone;
    mark.textContent = "●";
    row.appendChild(mark);
    var main = document.createElement("div");
    main.className = "run-main";
    var title = document.createElement("strong");
    title.textContent = mbotClip(run.task || run.run_id || "", 60);
    main.appendChild(title);
    var step = mbotRunStepText(run);
    var stepClean = String(step || "").trim().replace(/\s+/g, " ");
    var askClean = askQuestion.replace(/\s+/g, " ");
    if (step && (!showAsk || !askClean || stepClean !== askClean)) {
      var line = document.createElement("p");
      line.textContent = step;
      main.appendChild(line);
    }
    if (showAsk) {
      var busy = !!(cid && taskReplyBusy[cid]);
      var ask = document.createElement("div");
      ask.className = "run-ask";
      var question = document.createElement("p");
      question.className = "run-ask-question";
      question.textContent = askQuestion || "在等你的答复：";
      ask.appendChild(question);
      if (secretAsk) {
        var secHint = document.createElement("p");
        secHint.className = "run-ask-hint";
        secHint.textContent = "这一步涉及敏感凭据，请在对话区安全卡片中填写，不在任务列表明文提交。";
        ask.appendChild(secHint);
      } else {
        if (pendingAsk && pendingAsk.handoff_answers && options.length) {
          var handoffHint = document.createElement("p");
          handoffHint.className = "run-ask-hint";
          handoffHint.textContent = "在桌面完成操作后，点击下方按钮让 MBot 接着做。";
          ask.appendChild(handoffHint);
        } else if (multiAsk && options.length) {
          var multiHint = document.createElement("p");
          multiHint.className = "run-ask-hint";
          multiHint.textContent = "可多选，勾选后点确认发送。";
          ask.appendChild(multiHint);
        }
        var multiKey = taskAskKey(cid || run.run_id, askQuestion, options);
        var pickedList = (multiAsk && Array.isArray(taskReplyMulti[multiKey])) ? taskReplyMulti[multiKey].filter(function (v) { return options.indexOf(v) >= 0; }) : [];
        if (options.length) {
          var optWrap = document.createElement("div");
          optWrap.className = "run-ask-options";
          for (var oi = 0; oi < options.length; oi++) {
            (function (option) {
              var pick = document.createElement("button");
              pick.type = "button";
              var selected = multiAsk && pickedList.indexOf(option) >= 0;
              pick.className = "tool-btn" + (selected ? " is-selected" : "");
              pick.disabled = busy;
              pick.textContent = multiAsk ? ((selected ? "☑ " : "☐ ") + option) : option;
              pick.addEventListener("click", function () {
                if (!multiAsk) {
                  submitTaskAnswer(bot, run, option);
                  return;
                }
                var cur = Array.isArray(taskReplyMulti[multiKey]) ? taskReplyMulti[multiKey].slice() : [];
                var at = cur.indexOf(option);
                if (at >= 0) cur.splice(at, 1);
                else cur.push(option);
                taskReplyMulti[multiKey] = cur;
                renderTasksPanel(true);
              });
              optWrap.appendChild(pick);
            })(options[oi]);
          }
          if (multiAsk) {
            var confirmBtn = document.createElement("button");
            confirmBtn.type = "button";
            confirmBtn.className = "tool-btn run-ask-send";
            confirmBtn.disabled = busy || !pickedList.length;
            confirmBtn.textContent = busy ? "发送中…" : (pickedList.length ? ("确认发送 (" + pickedList.length + ")") : "确认发送");
            confirmBtn.addEventListener("click", function () {
              if (!pickedList.length) return;
              submitTaskAnswer(bot, run, pickedList.join("；"));
            });
            optWrap.appendChild(confirmBtn);
          }
          if (cid && !taskReplyOpen[cid]) {
            var otherBtn = document.createElement("button");
            otherBtn.type = "button";
            otherBtn.className = "tool-btn run-ask-other";
            otherBtn.disabled = busy;
            otherBtn.textContent = "其他回复";
            otherBtn.addEventListener("click", function () {
              taskReplyOpen[cid] = true;
              renderTasksPanel(true);
              var hostEl = $("panel-tasks");
              if (hostEl && typeof hostEl.querySelector === "function") {
                var targetInput = hostEl.querySelector('input[data-task-draft-key="' + cid.replace(/"/g, '\\"') + '"]');
                if (targetInput && typeof targetInput.focus === "function") targetInput.focus();
              }
            });
            optWrap.appendChild(otherBtn);
          }
          ask.appendChild(optWrap);
        }
        var showInput = !options.length || (cid && taskReplyOpen[cid]);
        if (showInput) {
          var draftKey = cid || run.run_id || "ask";
          var inputRow = document.createElement("div");
          inputRow.className = "run-ask-input-row";
          var input = document.createElement("input");
          input.type = "text";
          input.className = "run-ask-input";
          input.dataset.taskDraftKey = draftKey;
          input.placeholder = "输入你的回复…";
          input.value = taskReplyDrafts[draftKey] || "";
          input.disabled = busy;
          var sendBtn = document.createElement("button");
          sendBtn.type = "button";
          sendBtn.className = "tool-btn run-ask-send";
          sendBtn.disabled = busy || !String(input.value || "").trim();
          sendBtn.textContent = busy ? "发送中…" : "回复";
          input.addEventListener("input", function () {
            taskReplyDrafts[draftKey] = input.value;
            sendBtn.disabled = busy || !String(input.value || "").trim();
          });
          input.addEventListener("keydown", function (e) {
            if (e && e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
              if (e.preventDefault) e.preventDefault();
              submitTaskAnswer(bot, run, input.value);
            } else if (e && e.key === "Escape" && options.length && cid) {
              if (e.preventDefault) e.preventDefault();
              delete taskReplyOpen[cid];
              renderTasksPanel(true);
            }
          });
          sendBtn.addEventListener("click", function () {
            submitTaskAnswer(bot, run, input.value);
          });
          inputRow.appendChild(input);
          if (options.length && cid) {
            var cancelBtn = document.createElement("button");
            cancelBtn.type = "button";
            cancelBtn.className = "tool-btn run-ask-other";
            cancelBtn.disabled = busy;
            cancelBtn.textContent = "收起";
            cancelBtn.addEventListener("click", function () {
              delete taskReplyOpen[cid];
              renderTasksPanel(true);
            });
            inputRow.appendChild(cancelBtn);
          }
          inputRow.appendChild(sendBtn);
          ask.appendChild(inputRow);
        }
      }
      if (cid && taskReplyNote[cid] && taskReplyNote[cid].text) {
        var noteEl = document.createElement("p");
        noteEl.className = "run-ask-note" + (taskReplyNote[cid].error ? " is-error" : "");
        noteEl.textContent = taskReplyNote[cid].text;
        ask.appendChild(noteEl);
      }
      main.appendChild(ask);
    }
    row.appendChild(main);
    var actions = document.createElement("div");
    actions.className = "run-actions";
    var userPaused = run.paused === true || waitReason === "user_pause";
    var hasRunId = Boolean(run.run_id && String(run.run_id).trim());
    if (hasRunId || cid) {
      var rowKey = cid || String(run.run_id || "");
      var rowBusy = !!(rowKey && taskReplyBusy[rowKey]);
      var pauseAction = userPaused ? "resume" : "pause";
      var pauseReq = hasRunId
        ? mbotRunAction(bot.id, run.run_id, pauseAction)
        : mbotCommitmentAction(bot.id, cid, pauseAction);
      var toggle = document.createElement("button");
      toggle.type = "button";
      toggle.className = "tool-btn";
      toggle.disabled = rowBusy;
      toggle.textContent = userPaused ? "继续" : "暂停";
      toggle.addEventListener("click", function () {
        if (rowKey && taskReplyBusy[rowKey]) return;
        if (rowKey) taskReplyBusy[rowKey] = true;
        renderTasksPanel(true);
        json(pauseReq.url, pauseReq.body, pauseReq.method).then(function (res) {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (!res || res.status >= 400) {
            if (cid) taskReplyNote[cid] = { text: extractTaskErr(res, userPaused ? "继续任务失败" : "暂停任务失败"), error: true };
            renderTasksPanel(true);
            return;
          }
          if (cid) delete taskReplyNote[cid];
          invalidateRunsPoll();
          pollRuns();
        }, function () {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (cid) taskReplyNote[cid] = { text: "网络异常，操作未生效，请重试", error: true };
          renderTasksPanel(true);
        });
      });
      actions.appendChild(toggle);
      var stop = document.createElement("button");
      stop.type = "button";
      stop.className = "tool-btn";
      stop.disabled = rowBusy;
      stop.textContent = "停止";
      stop.addEventListener("click", function () {
        if (rowKey && taskReplyBusy[rowKey]) return;
        if (rowKey) taskReplyBusy[rowKey] = true;
        renderTasksPanel(true);
        var cancelReq = hasRunId
          ? mbotRunAction(bot.id, run.run_id, "cancel")
          : mbotCommitmentAction(bot.id, cid, "cancel");
        json(cancelReq.url, cancelReq.body, cancelReq.method).then(function (res) {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (!res || res.status >= 400) {
            if (cid) taskReplyNote[cid] = { text: extractTaskErr(res, "停止任务失败"), error: true };
            renderTasksPanel(true);
            return;
          }
          if (cid) {
            resolveTaskAskInChat(bot.id, run, "");
            delete taskReplyNote[cid];
            delete taskReplyDrafts[cid];
            delete taskReplyOpen[cid];
            var cancelPrefix = cid + "\x1e";
            for (var cmk in taskReplyMulti) {
              if (Object.prototype.hasOwnProperty.call(taskReplyMulti, cmk) && cmk.indexOf(cancelPrefix) === 0) {
                delete taskReplyMulti[cmk];
              }
            }
          }
          invalidateRunsPoll();
          var cur = state.runsByBot[bot.id] || [];
          state.runsByBot[bot.id] = cur.filter(function (item) {
            if (!item) return false;
            if (cid && item.commitment_id === cid) return false;
            if (hasRunId && item.run_id === run.run_id) return false;
            return true;
          });
          renderChatStatus();
          renderTasksPanel(true);
          pollRuns();
        }, function () {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (cid) taskReplyNote[cid] = { text: "网络异常，停止未生效，请重试", error: true };
          renderTasksPanel(true);
        });
      });
      actions.appendChild(stop);
    }
    row.appendChild(actions);
    return row;
  }

  // ---------- 定时任务面板 ----------

  function loadSchedules() {
    var bot = selectedBot();
    if (!bot || state.computerTab !== "schedules" || !state.computerOpen) return;
    var read = mbotPanelRead(bot.id, "schedules");
    api(read.url, { method: read.method }).then(function (res) {
      if (state.selected !== bot.id || state.computerTab !== "schedules") return;
      if (!res.ok) return;
      return res.json().then(function (data) {
        state.schedulesByBot[bot.id] = (data && data.items) || [];
        renderSchedulesPanel();
      });
    }).catch(function () {});
  }

  function renderSchedulesPanel() {
    var bot = selectedBot();
    var host = $("panel-schedules");
    if (!bot) { host.textContent = ""; return; }
    var schedules = state.schedulesByBot[bot.id] || [];
    host.textContent = "";
    if (!schedules.length) {
      var empty = document.createElement("p");
      empty.className = "computer-empty";
      empty.textContent = "这个机器人还没有定时任务。";
      host.appendChild(empty);
      return;
    }
    for (var i = 0; i < schedules.length; i++) {
      var schedule = schedules[i];
      var row = document.createElement("div");
      row.className = "computer-schedule";
      row.dataset.taskId = schedule.id || "";
      var title = document.createElement("strong");
      title.textContent = schedule.name || schedule.id || "";
      row.appendChild(title);
      var line = document.createElement("p");
      line.textContent = formatScheduleTiming(schedule);
      row.appendChild(line);
      var next = schedule.next_run_at ? mbotClock(schedule.next_run_at) : "";
      if (next) {
        var soon = document.createElement("p");
        soon.className = "schedule-next";
        soon.textContent = "下次 " + next;
        row.appendChild(soon);
      }
      if (schedule.id) {
        var actions = document.createElement("div");
        actions.className = "run-actions";
        var drop = document.createElement("button");
        drop.type = "button";
        drop.className = "tool-btn";
        drop.textContent = "删除";
        drop.addEventListener("click", function () {
          var taskID = row.dataset.taskId;
          if (!mbotConfirm("删除这个定时任务？")) return;
          var del = mbotScheduleDelete(bot.id, taskID);
          json(del.url, del.body, del.method).then(function () { loadSchedules(); }, function () {});
        });
        actions.appendChild(drop);
        row.appendChild(actions);
      }
      host.appendChild(row);
    }
  }

  // ---------- 产出物面板 ----------

  // 任务里跑出来的文件和图片。一次最多看 8 件任务的产出，先到的先显示。
  // 两条读取各自计数，齐了再画：混用原生 Promise 会把渲染推迟到微任务，
  // 测试域里拿不到。
  function loadArtifacts() {
    var bot = selectedBot();
    if (!bot || state.computerTab !== "artifacts" || !state.computerOpen) return;
    var botId = bot.id;
    var runs = state.runsByBot[botId] || [];
    var ids = [];
    for (var i = 0; i < runs.length && ids.length < 8; i++) {
      if (runs[i] && runs[i].run_id && ids.indexOf(runs[i].run_id) < 0) ids.push(runs[i].run_id);
    }
    if (!ids.length) { renderArtifactsPanel(); return; }
    var waiting = ids.length;
    for (var j = 0; j < ids.length; j++) {
      (function (runID) {
        if (state.mediaByRun[runID]) { settle(); return; }
        var arrived = 0;
        var files = null;
        var images = null;
        function record() {
          arrived++;
          if (arrived < 2) return;
          if (state.selected !== botId) return;
          if ((files && files.length) || (images && images.length)) {
            state.mediaByRun[runID] = { files: files || [], images: images || [] };
          }
          settle();
        }
        api(mbotRunMedia(botId, runID, "files").url, { method: "GET" }).then(function (res) {
          if (!res.ok) { record(); return; }
          res.json().then(function (data) {
            files = (data && data.items) || [];
            record();
          }, function () { record(); });
        }).catch(function () { record(); });
        api(mbotRunMedia(botId, runID, "images").url, { method: "GET" }).then(function (res) {
          if (!res.ok) { record(); return; }
          res.json().then(function (data) {
            images = (data && data.items) || [];
            record();
          }, function () { record(); });
        }).catch(function () { record(); });
      })(ids[j]);
    }
    function settle() {
      waiting--;
      if (waiting <= 0 && state.computerTab === "artifacts") renderArtifactsPanel();
    }
  }

  function renderArtifactsPanel() {
    var bot = selectedBot();
    var host = $("panel-artifacts");
    if (!bot) { host.textContent = ""; return; }
    var runs = state.runsByBot[bot.id] || [];
    host.textContent = "";
    var shown = 0;
    for (var i = 0; i < runs.length && shown < 8; i++) {
      var run = runs[i];
      var media = run && run.run_id ? state.mediaByRun[run.run_id] : null;
      if (!media) continue;
      if (!media.files.length && !media.images.length) continue;
      shown++;
      var group = document.createElement("div");
      group.className = "computer-artifacts";
      group.dataset.runId = run.run_id || "";
      var title = document.createElement("p");
      title.className = "artifacts-title";
      title.textContent = mbotClip(run.task || run.run_id, 40);
      group.appendChild(title);
      for (var im = 0; im < media.images.length; im++) {
        var image = media.images[im];
        if (!image || !image.data) continue;
        var thumb = document.createElement("img");
        thumb.className = "artifact-thumb";
        thumb.alt = image.name || "";
        thumb.src = "data:" + (image.mime || "image/png") + ";base64," + image.data;
        group.appendChild(thumb);
      }
      for (var fi = 0; fi < media.files.length; fi++) {
        var file = media.files[fi];
        if (!file || !file.data) continue;
        var link = document.createElement("a");
        link.className = "artifact-file";
        link.textContent = file.name || "文件";
        link.href = "data:" + (file.mime || "application/octet-stream") + ";base64," + file.data;
        link.setAttribute("download", file.name || "file");
        group.appendChild(link);
      }
      host.appendChild(group);
    }
    if (!shown) {
      var empty = document.createElement("p");
      empty.className = "computer-empty";
      empty.textContent = "还没有产出物。任务做完会出现在这里。";
      host.appendChild(empty);
    }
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
      dataJSON("/api/v1/bot-rooms", { name: roomName, members: ids }, "POST").then(function (res) {
        if (!res || res.status >= 400) {
          notice.textContent = "保存失败";
          return;
        }
        roomEditing = false;
        var room = res.data && (res.data.room || res.data);
        if (room && room.id) {
          state.roomId = room.id;
          state.roomName = room.name || roomName;
          syncRoomHead();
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
        syncRoomHead();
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

  // The head of the group chat says which group is open, and the name can
  // be changed there. It used to sit in the composer, where every message
  // sent also renamed the group by accident.
  function syncRoomHead() {
    var title = $("rooms-title");
    var field = $("room-name");
    if (!state.roomId) {
      title.textContent = "群聊";
      title.classList.remove("hidden");
      field.classList.add("hidden");
      field.value = "";
      return;
    }
    title.classList.add("hidden");
    field.classList.remove("hidden");
    field.value = state.roomName || "";
  }

  function commitRoomName() {
    var field = $("room-name");
    var name = String(field.value || "").trim();
    if (!state.roomId) { field.value = ""; return; }
    if (!name || name === state.roomName) { field.value = state.roomName || ""; return; }
    var body = mbotRoomPutBody({ name: state.roomName }, { name: name });
    if (!body.name) { field.value = state.roomName || ""; return; }
    dataJSON("/api/v1/bot-rooms/" + encodeURIComponent(state.roomId), body, "PUT").then(function (res) {
      if (!res || res.status >= 400) { field.value = state.roomName || ""; return; }
      state.roomName = body.name;
      loadRooms();
    }).catch(function () { field.value = state.roomName || ""; });
  }

  $("room-name").addEventListener("keydown", function (event) {
    if (event.key !== "Enter") return;
    event.preventDefault();
    commitRoomName();
  });
  $("room-name").addEventListener("blur", function () { commitRoomName(); });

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
    dataJSON("/api/v1/bot-rooms/" + encodeURIComponent(id), {}, "DELETE").then(function (res) {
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
        syncRoomHead();
      }
      if (state.roomsOpen) renderRooms(roomList);
    }).catch(function () {
      if (state.roomsOpen) renderRooms(roomList);
    });
  }

  function loadRooms() {
    dataJSON("/api/v1/bot-rooms").then(function (res) {
      renderRooms((res.data && (res.data.rooms || res.data.items)) || []);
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
  // One group message. The speaker is named, the moment is on it, and the
  // bots' progress chatter is folded away instead of filling the group.
  function roomBubble(item) {
    item = item || {};
    var kind = mbotNoteKind(item);
    var mine = String(item.from || "") === "human";
    var bubble = document.createElement("div");
    bubble.className = "bubble" + (mine ? " mine" : "") + (kind === "process" ? " is-process" : "");
    if (item.id) bubble.dataset.id = item.id;
    var meta = document.createElement("div");
    meta.className = "bubble-meta";
    var who = document.createElement("span");
    who.className = "bubble-who";
    who.textContent = mbotSpeakerName(item.from, state.bots);
    var when = document.createElement("span");
    when.className = "bubble-time";
    when.textContent = mbotClock(item.created_at || item.createdAt);
    meta.appendChild(who);
    meta.appendChild(when);
    bubble.appendChild(meta);
    var body = document.createElement("div");
    body.className = "bubble-body";
    body.textContent = (item.text || item.content) || "";
    if (kind === "process") {
      body.classList.add("hidden");
      var toggle = document.createElement("button");
      toggle.type = "button";
      toggle.className = "note-toggle";
      toggle.textContent = "过程消息";
      toggle.addEventListener("click", function () {
        body.classList.toggle("hidden");
        toggle.textContent = body.classList.contains("hidden") ? "过程消息" : "收起过程";
      });
      bubble.appendChild(toggle);
    }
    bubble.appendChild(body);
    return bubble;
  }
  function pollRoom() {
    window.clearTimeout(state.roomTimer);
    if (!state.roomId || !state.roomsOpen || !mbotShouldPoll(hiddenFor())) return;
    var gen = roomGen;
    var roomId = state.roomId;
    var request = mbotSaidRequest(roomId);
    dataJSON(request.url).then(function (res) {
      if (gen !== roomGen || state.roomId !== roomId || !state.roomsOpen) return;
      var host = $("room-thread");
      var items = (res.data && (res.data.items || res.data.messages)) || [];
      clearRoomThreadEmpty(host);
      var follow = mbotRoomNearBottom(host);
      var added = false;
      for (var i = 0; i < items.length; i++) {
        var item = items[i];
        if (item && item.id && roomAlreadyShown(host, item.id)) continue;
        host.appendChild(roomBubble(item));
        added = true;
      }
      if (follow && added) host.scrollTop = host.scrollHeight;
      if (!added) showRoomThreadEmpty(host);
    }).catch(function () {});
    state.roomTimer = window.setTimeout(pollRoom, 4000);
  }

  function submitRoomMessage() {
    var text = $("room-text").value.trim();
    if (!state.roomId) {
      dataJSON("/api/v1/bot-rooms", { name: "群聊", members: state.selected ? [state.selected] : [] }, "POST").then(function (res) {
        var room = res.data && (res.data.room || res.data);
        if (room && room.id) {
          state.roomId = room.id;
          state.roomName = room.name || "";
          syncRoomHead();
          loadRooms();
          // The text typed before the room existed goes with the room:
          // creating a room must not swallow what the operator wrote. Enter
          // makes this the normal path — a fresh group chat has no room yet.
          if (text) sendRoomMessage(room.id, text);
        }
      });
      return;
    }
    if (!text) return;
    sendRoomMessage(state.roomId, text);
  }

  $("room-composer").addEventListener("submit", function (event) {
    event.preventDefault();
    submitRoomMessage();
  });

  // ---------- 群聊点名补全 ----------

  var mentionState = { open: false, items: [], index: 0, start: 0, end: 0 };

  // 群里可以点名谁。房间没写成员时，用这个人的全部机器人。
  function roomMembers() {
    var room = null;
    for (var i = 0; i < roomList.length; i++) if (roomList[i].id === state.roomId) room = roomList[i];
    var ids = (room && room.members) || [];
    var out = [];
    for (var j = 0; j < ids.length; j++) {
      var name = "";
      for (var k = 0; k < state.bots.length; k++) {
        if (state.bots[k].id === ids[j]) name = state.bots[k].name || ids[j];
      }
      out.push({ id: ids[j], name: name || ids[j] });
    }
    if (!out.length) {
      for (var m = 0; m < state.bots.length; m++) {
        out.push({ id: state.bots[m].id, name: state.bots[m].name || state.bots[m].id });
      }
    }
    return out;
  }

  function closeMentions() {
    mentionState.open = false;
    mentionState.items = [];
    var host = $("room-mentions");
    if (!host) return;
    host.textContent = "";
    host.classList.add("hidden");
  }

  // 点名列表：谁的名字对得上，就列出来。
  function openMentions(query) {
    var host = $("room-mentions");
    if (!host) return;
    var items = mbotMentionCandidates(query, roomMembers());
    if (!items.length) { closeMentions(); return; }
    mentionState.open = true;
    mentionState.items = items;
    mentionState.index = 0;
    host.textContent = "";
    for (var i = 0; i < items.length; i++) {
      var item = items[i];
      var button = document.createElement("button");
      button.type = "button";
      // 宿主是 listbox，子项就得是 option：读屏器才知道选中态在哪一行。
      button.setAttribute("role", "option");
      button.setAttribute("aria-selected", i === 0 ? "true" : "false");
      button.className = "mention-item" + (i === 0 ? " is-active" : "");
      button.textContent = item.name;
      button.dataset.mentionId = item.id;
      button.addEventListener("click", (function (name) {
        return function () { applyMention(name); };
      })(item.name));
      host.appendChild(button);
    }
    host.classList.remove("hidden");
  }

  function moveMention(step) {
    if (!mentionState.open || !mentionState.items.length) return;
    var count = mentionState.items.length;
    mentionState.index = (mentionState.index + step + count) % count;
    var host = $("room-mentions");
    var kids = (host && host.children) || [];
    for (var i = 0; i < kids.length; i++) {
      if (!kids[i].classList) continue;
      kids[i].classList.toggle("is-active", i === mentionState.index);
      if (kids[i].setAttribute) kids[i].setAttribute("aria-selected", i === mentionState.index ? "true" : "false");
    }
  }

  // 把点到的名字填回输入框，光标停在名字后面。
  function applyMention(name) {
    var field = $("room-text");
    if (!field || !name) return;
    var out = mbotMentionInsert(field.value, mentionState.start, mentionState.end, name);
    field.value = out.text;
    if (typeof field.setSelectionRange === "function") field.setSelectionRange(out.caret, out.caret);
    closeMentions();
  }

  $("room-text").addEventListener("input", function () {
    var field = $("room-text");
    var caret = typeof field.selectionStart === "number" ? field.selectionStart : field.value.length;
    var hit = mbotMentionQuery(field.value, caret);
    if (!hit) { closeMentions(); return; }
    mentionState.start = hit.start;
    mentionState.end = hit.end;
    openMentions(hit.query);
  });

  // 点名列表开着的时候，上下键选名字，回车填进去。
  // 这个监听器必须先于「回车发送」注册，否则回车会先把消息发出去。
  $("room-text").addEventListener("keydown", function (event) {
    if (!mentionState.open) return;
    if (event.key === "ArrowDown") {
      event.preventDefault();
      event.mbotHandled = true;
      moveMention(1);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      event.mbotHandled = true;
      moveMention(-1);
      return;
    }
    if (event.key === "Enter" || event.key === "Tab") {
      event.preventDefault();
      event.mbotHandled = true;
      var current = mentionState.items[mentionState.index];
      applyMention(current ? current.name : "");
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      event.mbotHandled = true;
      closeMentions();
    }
  });

  function sendRoomMessage(roomId, text) {
    var sendGen = roomGen;
    dataJSON("/api/v1/bot-rooms/" + encodeURIComponent(roomId) + "/messages", { text: text }, "POST").then(function (res) {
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
      host.appendChild(roomBubble(message));
      if (follow) host.scrollTop = host.scrollHeight;
      if ($("room-text").value.trim() === text) {
        $("room-text").value = "";
        resetComposerHeight($("room-text"));
      }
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
      window.clearTimeout(overviewTimer);
      return;
    }
    state.hiddenAt = 0;
    // The page is in front again: what arrived meanwhile has been seen.
    if (state.selected) markBotSeen(state.selected);
    renderBots();
    pollConversation();
    pollOverview();
    pollRoom();
    var bot = selectedBot();
    if (bot && mbotPointerInput(bot.desktop_type, bot.id, {})) pollFrame(bot.id);
  });

  // The window can lose focus without the tab becoming hidden: switching to
  // another program leaves the page visible, and the unread mark would then
  // stay on the row forever. Coming back is the moment to clear it — and to
  // pick up a robot that was created somewhere else.
  window.addEventListener("focus", function () {
    if (state.selected) markBotSeen(state.selected);
    renderBots();
    loadBots();
    pollOverview();
  });

  // ---------- 快捷键 ----------

  // 搜索框：手机布局下要先拉开列表才看得到。
  function focusBotSearch() {
    if (state.layout === "phone" && !state.listOpen) {
      state.listOpen = true;
      applyLayout();
    }
    var field = $("bot-search");
    if (field && typeof field.focus === "function") field.focus();
  }

  // Alt+↑/↓：在当前排序里走一步。
  function stepBot(direction) {
    var sorted = mbotSortBots(state.bots, document.documentElement.lang);
    var visible = [];
    for (var i = 0; i < sorted.length; i++) if (botMatchesFilter(sorted[i])) visible.push(sorted[i]);
    if (!visible.length) return;
    var at = -1;
    for (var j = 0; j < visible.length; j++) if (visible[j].id === state.selected) at = j;
    var next = at < 0 ? 0 : (at + direction + visible.length) % visible.length;
    selectBot(visible[next].id);
  }

  // Ctrl+Enter：把当前这个输入框里的东西发出去。
  function sendFromShortcut() {
    if (state.roomsOpen) {
      // 空的不发：否则一次误按就会凭空建一个空群。
      if (!$("room-text").value.trim()) return;
      submitRoomMessage();
      return;
    }
    var text = $("composer-text").value.trim();
    if (!text) return;
    $("composer-text").value = "";
    resetComposerHeight($("composer-text"));
    sendText(text);
  }

  // 快捷键说明：一张表，说清楚每个键干什么。
  // 开关看的是状态，不是 class：页面刚打开时那一块本来就是隐藏的，
  // 只看 class 会把「还没打开过」当成「正开着」。
  function toggleShortcuts() {
    var panel = $("shortcuts");
    if (!panel) return;
    if (state.shortcutsOpen) { closeShortcuts(); return; }
    var list = $("shortcut-list");
    if (list) {
      list.textContent = "";
      var rows = mbotShortcuts();
      for (var i = 0; i < rows.length; i++) {
        var term = document.createElement("dt");
        term.textContent = rows[i].keys;
        var value = document.createElement("dd");
        value.textContent = rows[i].action;
        list.appendChild(term);
        list.appendChild(value);
      }
    }
    panel.classList.remove("hidden");
    state.shortcutsOpen = true;
  }

  function closeShortcuts() {
    state.shortcutsOpen = false;
    var panel = $("shortcuts");
    if (panel) panel.classList.add("hidden");
  }

  $("shortcuts-close").addEventListener("click", closeShortcuts);
  $("shortcuts").classList.add("hidden");
  $("room-mentions").classList.add("hidden");

  function onEscape() {
    // 先关最上面那层：点名列表、快捷键说明，再轮到浮层。
    if (mentionState.open) { closeMentions(); return; }
    if (state.shortcutsOpen) { closeShortcuts(); return; }
    // 放大先于整个面板收起：Esc 先退出全屏，再收电脑画面。
    if (state.expanded) { toggleComputerExpand(); return; }
    var target = mbotEscapeTarget({ roomsOpen: state.roomsOpen, computerOpen: state.computerOpen, listOpen: state.listOpen });
    if (target === "rooms") {
      if (roomEditing) {
        roomEditing = false;
        if (state.roomId) {
          roomGen++;
          state.roomId = "";
          state.roomName = "";
          $("room-thread").textContent = "";
          syncRoomHead();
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
        syncRoomHead();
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
    var action = mbotShortcut(event, mbotTypingTarget(event));
    if (!action) return;
    // 输入框已经消化掉的按键（点名回车、退出翻历史的 Esc）不再全局处理。
    if (event.mbotHandled) return;
    if (action === "escape") { onEscape(); return; }
    if (action === "search") { event.preventDefault(); focusBotSearch(); return; }
    if (action === "help") { event.preventDefault(); toggleShortcuts(); return; }
    if (action === "send") { event.preventDefault(); sendFromShortcut(); return; }
    if (action === "prev" || action === "next") {
      event.preventDefault();
      stepBot(action === "prev" ? -1 : 1);
    }
  });

  $("list-close").addEventListener("click", function () { state.listOpen = false; applyLayout(); });
  $("list-open").addEventListener("click", function () { state.listOpen = true; applyLayout(); });
  $("computer-close").addEventListener("click", function () { state.computerOpen = false; stopPicture(); applyLayout(); });
  $("computer-toggle").addEventListener("click", function () {
    if (!botHasComputer(selectedBot())) return;
    state.computerOpen = !state.computerOpen;
    applyLayout();
    if (state.computerOpen) {
      if (state.computerTab === "computer") openComputer();
      else refreshComputerTab();
    } else stopPicture();
  });
  // 电脑面板的页签：切走就放下画面（观察权也一起放下），切回来再取。
  var tabButtons = $("computer-tabs").children || [];
  for (var tabIndex = 0; tabIndex < tabButtons.length; tabIndex++) {
    (function (tab) {
      tab.addEventListener("click", function () {
        if (!tab.dataset.tab) return;
        setComputerTab(tab.dataset.tab);
      });
    })(tabButtons[tabIndex]);
  }
  $("computer-watch").addEventListener("click", releaseComputerControl);
  $("computer-take").addEventListener("click", function () {
    if (state.controlByBot[state.selected]) releaseComputerControl();
    else takeComputer();
  });
  $("computer-handback").addEventListener("click", handBackToBot);
  $("computer-expand").addEventListener("click", toggleComputerExpand);
  // 点浮窗外的暗纱 = 收回放大窗口，和 Esc 一个待遇。
  $("computer-scrim").addEventListener("click", function () {
    if (state.expanded) toggleComputerExpand();
  });
  // 「正在做」那一行的圆点：把它手上的第一件活按住。这是人主动按的
  // 暂停，原因写 pause，跟接管的 takeover 区分开。
  $("chat-pause").addEventListener("click", function () {
    var bot = selectedBot();
    if (!bot) return;
    var live = liveRunsOf(state.runsByBot[bot.id] || []);
    if (!live.length) return;
    var pause = mbotRunAction(bot.id, live[0].run_id, "pause", "pause");
    json(pause.url, pause.body, pause.method).then(function () { pollRuns(); }, function () {});
  });
  $("open-rooms").addEventListener("click", function () {
    state.roomsOpen = true;
    state.lastFocus = $("open-rooms");
    $("rooms").classList.remove("hidden");
    focusFirst($("rooms"), ["#room-text", "button"]);
    loadRooms();
  });
  function closeRooms() {
    roomGen++;
    roomEditing = false;
    state.roomsOpen = false;
    window.clearTimeout(state.roomTimer);
    $("rooms").classList.add("hidden");
    restoreFocus();
  }
  $("rooms-close").addEventListener("click", closeRooms);

  var settingsGen = 0;
  // A setting page reads as a list of lines, not as a JSON dump. The raw
  // answer is still there, folded away, for whoever has to debug it.
  // 不清 host：调用方（renderSettings 的兜底路径）在发请求前已经清过；
  // 余额页在它前面还有说明文字，清了会把说明抹掉。
  function renderSettingValue(host, data) {
    var rows = mbotHumanRows(data);
    var list = document.createElement("dl");
    list.className = "kv";
    for (var i = 0; i < rows.length; i++) {
      var term = document.createElement("dt");
      term.textContent = rows[i].name;
      var value = document.createElement("dd");
      value.textContent = rows[i].value;
      list.appendChild(term);
      list.appendChild(value);
    }
    host.appendChild(list);
    host.appendChild(renderSettingTech(data));
  }

  // The folded raw JSON that every settings page keeps at the bottom.
  function renderSettingTech(data) {
    var details = document.createElement("details");
    details.className = "tech";
    var summary = document.createElement("summary");
    summary.textContent = "技术详情";
    details.appendChild(summary);
    var pre = document.createElement("pre");
    try { pre.textContent = JSON.stringify(data, null, 2); } catch (err) { pre.textContent = String(data); }
    details.appendChild(pre);
    return details;
  }

  // The robot page is a list of the person's robots: name it, note it, make
  // it the main one, take it away.
  function renderBotCards(host, gen) {
    dataJSON("/api/v1/bots").then(function (res) {
      if (gen !== settingsGen) return;
      var bots = (res.data && (res.data.items || res.data.bots)) || [];
      host.textContent = "";
      var addCard = document.createElement("div");
      addCard.className = "settings-card is-form";
      var addNote = document.createElement("p");
      addNote.textContent = "新建一个 MBot，或把一台已登记的电脑指给它。";
      var addBtn = document.createElement("button");
      addBtn.type = "button";
      addBtn.className = "primary";
      addBtn.textContent = "添加机器人";
      addBtn.addEventListener("click", openBotCreateFromSettings);
      addCard.appendChild(addNote);
      addCard.appendChild(addBtn);
      host.appendChild(addCard);
      if (!bots.length) {
        var empty = document.createElement("p");
        empty.textContent = "还没有机器人。";
        host.appendChild(empty);
        return;
      }
      for (var i = 0; i < bots.length; i++) host.appendChild(botCard(bots[i], gen));
    }).catch(function () {
      if (gen !== settingsGen) return;
      host.textContent = "读不到这一页";
    });
  }

  // 外观选择器：颜色盘 + 形状下拉，与图形界面同一套值（botAppearance.ts
  // 的十色盘和六种形状）。颜色点一下选中、再点一下取消；形状留空 = 默认。
  function botLookPicker(initialColor, initialShape) {
    var picked = { color: initialColor || "", shape: initialShape || "" };
    var row = document.createElement("div");
    row.className = "bot-look-row";
    var label = document.createElement("span");
    label.className = "bot-look-label";
    label.textContent = "外观";
    row.appendChild(label);
    var dots = [];
    var palette = mbotBotColors();
    for (var i = 0; i < palette.length; i++) {
      (function (color) {
        var dot = document.createElement("button");
        dot.type = "button";
        dot.className = "bot-color-dot";
        dot.style.background = color;
        dot.title = color;
        dot.dataset.color = color;
        dot.setAttribute("aria-label", "颜色 " + color);
        dot.addEventListener("click", function () {
          picked.color = picked.color.toLowerCase() === color.toLowerCase() ? "" : color;
          for (var d = 0; d < dots.length; d++) {
            dots[d].classList.toggle("is-picked", dots[d].dataset.color.toLowerCase() === picked.color.toLowerCase() && !!picked.color);
          }
        });
        if (picked.color.toLowerCase() === color.toLowerCase()) dot.classList.add("is-picked");
        dots.push(dot);
        row.appendChild(dot);
      })(palette[i]);
    }
    var shapeSel = document.createElement("select");
    shapeSel.className = "bot-shape-select";
    var none = document.createElement("option");
    none.value = "";
    none.textContent = "默认形状";
    shapeSel.appendChild(none);
    var shapes = mbotBotShapes();
    for (var s = 0; s < shapes.length; s++) {
      var option = document.createElement("option");
      option.value = shapes[s].id;
      option.textContent = shapes[s].label;
      shapeSel.appendChild(option);
    }
    shapeSel.value = picked.shape;
    if (shapeSel.value !== picked.shape) shapeSel.value = "";
    shapeSel.addEventListener("change", function () { picked.shape = shapeSel.value; });
    row.appendChild(shapeSel);
    return {
      el: row,
      color: function () { return picked.color; },
      shape: function () { return picked.shape; }
    };
  }

  function botCard(bot, gen) {
    var card = document.createElement("div");
    card.className = "bot-card";
    var name = document.createElement("input");
    name.type = "text";
    name.className = "bot-card-name";
    name.maxLength = 40;
    name.value = bot.name || bot.id || "";
    var desc = document.createElement("input");
    desc.type = "text";
    desc.className = "bot-card-desc";
    desc.placeholder = "备注（可选）";
    desc.value = bot.description || "";
    var meta = document.createElement("p");
    meta.className = "bot-card-meta";
    var tags = [];
    if (bot.primary) tags.push("主机器人");
    var kind = mbotTypeLabel(bot);
    if (kind) tags.push(kind);
    if (bot.id) tags.push(bot.id);
    meta.textContent = tags.join(" · ");
    var actions = document.createElement("div");
    actions.className = "bot-card-actions";
    var save = document.createElement("button");
    save.type = "button";
    save.className = "primary";
    save.textContent = "保存";
    var look = botLookPicker(bot.color, bot.shape);
    save.addEventListener("click", function () {
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id), {
        name: name.value.trim(),
        description: desc.value.trim(),
        color: look.color(),
        shape: look.shape()
      }, "PATCH").then(function (res) {
        if (gen !== settingsGen) return;
        if (!res || res.status >= 400) { save.textContent = "没有保存成功"; return; }
        save.textContent = "已保存";
        loadBots();
      }).catch(function () { save.textContent = "没有保存成功"; });
    });
    actions.appendChild(save);
    if (!bot.primary) {
      var primary = document.createElement("button");
      primary.type = "button";
      primary.textContent = "设为主机器人";
      primary.addEventListener("click", function () {
        dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/primary", {}, "POST").then(function (res) {
          if (gen !== settingsGen) return;
          if (!res || res.status >= 400) { primary.textContent = "没有设置成功"; return; }
          primary.textContent = "已设为主机器人";
          loadBots();
        }).catch(function () { primary.textContent = "没有设置成功"; });
      });
      actions.appendChild(primary);
    }
    var del = document.createElement("button");
    del.type = "button";
    del.className = "danger";
    del.textContent = "删除";
    var armed = false;
    del.addEventListener("click", function () {
      if (!armed) {
        armed = true;
        del.textContent = "确认删除";
        window.setTimeout(function () {
          armed = false;
          del.textContent = "删除";
        }, 3000);
        return;
      }
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id), {}, "DELETE").then(function (res) {
        if (gen !== settingsGen) return;
        if (!res || res.status >= 400) { del.textContent = "没有删除成功"; return; }
        loadBots();
        renderBotCards($("settings-body"), gen);
      }).catch(function () { del.textContent = "没有删除成功"; });
    });
    actions.appendChild(del);
    card.appendChild(name);
    card.appendChild(desc);
    card.appendChild(meta);
    card.appendChild(look.el);
    card.appendChild(actions);
    return card;
  }

  function dataForm(path, formData) {
    return api(path, { method: "POST", body: formData }).then(function (res) {
      if (res.status === 401) {
        sessionExpired();
        throw new Error("session expired");
      }
      return res.json().catch(function () { return {}; }).then(function (payload) {
        return { status: res.status, data: payload };
      });
    });
  }
  function mbotErrMessage(res, fallback) {
    var msg = res && res.data && (
      (typeof res.data.message === "string" && res.data.message) ||
      (typeof res.data.error === "string" && res.data.error) ||
      (res.data.error && typeof res.data.error.message === "string" && res.data.error.message)
    );
    if (msg) return fallback + "：" + msg;
    if (res && res.status) return fallback + "：" + res.status;
    return fallback;
  }
  function mbotConfirm(message) {
    if (typeof window !== "undefined" && typeof window.confirm === "function") {
      return window.confirm(message);
    }
    return true;
  }
  // 任务状态章的色调：跑着的用主色，完成的用绿色，失败才用红。
  // 其余（已暂停、已取消）保持安静的默认灰。
  function taskStatusTone(st) {
    if (st === "running" || st === "queued" || st === "pending" || st === "waiting" || st === "waiting_for_user") return " is-run";
    if (st === "succeeded" || st === "completed" || st === "done" || st === "finished") return " is-ok";
    if (st === "failed" || st === "error") return " is-danger";
    return "";
  }

  function renderTaskManagement(body, gen) {
    var bot = selectedBot();
    if (!bot) { body.textContent = "先在列表里选一个机器人。"; return; }
    var head = document.createElement("p");
    head.textContent = "「" + (bot.name || bot.id) + "」的任务管理";
    body.appendChild(head);
    var status = document.createElement("p");
    body.appendChild(status);
    var list = document.createElement("div");
    body.appendChild(list);
    function reload() {
      list.textContent = "";
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/tasks").then(function (res) {
        if (gen !== settingsGen) return;
        var items = (res.data && (res.data.tasks || res.data.items)) || [];
        if (!items.length) { list.textContent = "当前没有任务记录。"; return; }
        items.forEach(function (item) {
          var row = document.createElement("div");
          row.className = "settings-card";
          var st = String(item.status || item.state || "").toLowerCase();
          var title = document.createElement("div");
          title.className = "settings-card-title";
          title.textContent = (item.task || item.run_id || "任务");
          if (st) {
            var chip = document.createElement("span");
            chip.className = "settings-status" + taskStatusTone(st);
            chip.textContent = mbotTaskStatusCopy(st);
            title.appendChild(chip);
          }
          row.appendChild(title);
          var detail = item.where_we_are || item.error || "";
          if (detail) {
            var note = document.createElement("p");
            note.className = "settings-note";
            note.textContent = detail;
            row.appendChild(note);
          }
          var active = st === "running" || st === "queued" || st === "paused" || st === "waiting" || st === "waiting_for_user";
          if (item.run_id && active) {
            var actions = document.createElement("div");
            actions.className = "settings-card-actions";
            var verbs = [];
            if (st === "running" || st === "queued") verbs.push({ label: "暂停", path: "/runs/" + encodeURIComponent(item.run_id) + "/pause" });
            if (st === "paused" || st === "waiting" || st === "waiting_for_user") verbs.push({ label: "继续", path: "/runs/" + encodeURIComponent(item.run_id) + "/resume" });
            verbs.push({ label: "取消", path: "/runs/" + encodeURIComponent(item.run_id) + "/cancel", confirm: "确认取消这项正在进行的任务吗？", danger: true });
            verbs.forEach(function (act) {
              var btn = document.createElement("button");
              btn.type = "button";
              if (act.danger) btn.className = "danger";
              btn.textContent = act.label;
              btn.addEventListener("click", function () {
                if (act.confirm && !mbotConfirm(act.confirm)) return;
                btn.disabled = true;
                dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + act.path, {}, "POST").then(function (r) {
                  if (gen !== settingsGen) return;
                  btn.disabled = false;
                  status.textContent = r.status < 400 ? ("已执行：" + act.label) : mbotErrMessage(r, "操作失败");
                  reload();
                }).catch(function () { if (gen === settingsGen) { btn.disabled = false; status.textContent = "操作失败"; } });
              });
              actions.appendChild(btn);
            });
            var supp = document.createElement("input");
            supp.placeholder = "补充说明…";
            var sendSupp = document.createElement("button");
            sendSupp.type = "button";
            sendSupp.textContent = "补充";
            sendSupp.addEventListener("click", function () {
              var text = supp.value.trim();
              if (!text) return;
              sendSupp.disabled = true;
              dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/runs/" + encodeURIComponent(item.run_id) + "/supplement", { content: text }, "POST").then(function (r) {
                if (gen !== settingsGen) return;
                sendSupp.disabled = false;
                status.textContent = r.status < 400 ? "已发送补充说明" : mbotErrMessage(r, "补充失败");
                if (r.status < 400) supp.value = "";
              }).catch(function () { if (gen === settingsGen) { sendSupp.disabled = false; status.textContent = "补充失败"; } });
            });
            supp.addEventListener("keydown", function (e) { if (e && e.key === "Enter") sendSupp.click(); });
            actions.appendChild(supp);
            actions.appendChild(sendSupp);
            row.appendChild(actions);
          }
          list.appendChild(row);
        });
      }).catch(function () {
        if (gen === settingsGen) list.textContent = "读不到任务列表";
      });
    }
    reload();
  }

  function formatScheduleTiming(sc) {
    var weekdays = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
    var hasTime = typeof sc.hour === "number" && typeof sc.minute === "number" && sc.hour >= 0 && sc.minute >= 0;
    var hhmm = hasTime ? (((sc.hour < 10 ? "0" : "") + sc.hour) + ":" + ((sc.minute < 10 ? "0" : "") + sc.minute)) : "";
    var dayLabel = (typeof sc.day_of_week === "number" && sc.day_of_week >= 0 && sc.day_of_week <= 6) ? weekdays[sc.day_of_week] : "";
    if (sc.interval_minutes) {
      var when = "每 " + sc.interval_minutes + " 分钟";
      if (hasTime && (sc.hour !== 0 || sc.minute !== 0)) when += "，从 " + hhmm + " 起";
      if (dayLabel) when += "，" + dayLabel;
      return when;
    }
    if (hasTime) {
      return (dayLabel || "每天") + " " + hhmm;
    }
    if (dayLabel) return dayLabel;
    if (sc.cron_expr) return sc.cron_expr;
    return "";
  }

  function renderScheduleManagement(body, gen) {
    var bot = selectedBot();
    if (!bot) { body.textContent = "先在列表里选一个机器人。"; return; }
    var head = document.createElement("p");
    head.textContent = "「" + (bot.name || bot.id) + "」的定时任务";
    body.appendChild(head);
    var status = document.createElement("p");
    body.appendChild(status);
    var list = document.createElement("div");
    body.appendChild(list);
    function reload() {
      list.textContent = "";
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/schedules").then(function (res) {
        if (gen !== settingsGen) return;
        var items = (res.data && (res.data.schedules || res.data.items)) || (Array.isArray(res.data) ? res.data : []);
        if (!items.length) { list.textContent = "还没有定时任务。"; return; }
        items.forEach(function (sc) {
          var row = document.createElement("div");
          row.className = "settings-card";
          var desc = document.createElement("div");
          desc.className = "settings-card-title";
          var timing = formatScheduleTiming(sc);
          desc.textContent = (sc.name || sc.action || sc.id || "定时任务") + (timing ? (" · " + timing) : "");
          row.appendChild(desc);
          if (sc.id) {
            var del = document.createElement("button");
            del.type = "button";
            del.className = "danger";
            del.textContent = "删除";
            del.addEventListener("click", function () {
              if (!mbotConfirm("确认删除定时任务「" + (sc.name || sc.id) + "」吗？")) return;
              del.disabled = true;
              dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/schedules/" + encodeURIComponent(sc.id), {}, "DELETE").then(function (r) {
                if (gen !== settingsGen) return;
                del.disabled = false;
                status.textContent = r.status < 400 ? "已删除定时任务" : mbotErrMessage(r, "删除失败");
                reload();
              }).catch(function () { if (gen === settingsGen) { del.disabled = false; status.textContent = "删除失败"; } });
            });
            row.appendChild(del);
          }
          list.appendChild(row);
        });
      }).catch(function () { if (gen === settingsGen) list.textContent = "读不到定时任务"; });
    }
    reload();
  }

  function renderMemoryManagement(body, gen) {
    var bot = selectedBot();
    if (!bot) { body.textContent = "先在列表里选一个机器人。"; return; }
    var styleCard = document.createElement("div");
    styleCard.className = "settings-card is-form";
    var styleTitle = document.createElement("p");
    styleTitle.textContent = "「" + (bot.name || bot.id) + "」的人设与长期背景";
    var soulInput = document.createElement("textarea");
    soulInput.placeholder = "人设与语气（SOUL）";
    var memStyleInput = document.createElement("textarea");
    memStyleInput.placeholder = "长期背景（MEMORY）";
    var saveStyle = document.createElement("button");
    saveStyle.type = "button";
    saveStyle.className = "primary";
    saveStyle.textContent = "保存人设";
    var styleStatus = document.createElement("p");
    saveStyle.addEventListener("click", function () {
      saveStyle.disabled = true;
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/style", { soul: soulInput.value, memory: memStyleInput.value }, "PUT").then(function (r) {
        if (gen !== settingsGen) return;
        saveStyle.disabled = false;
        styleStatus.textContent = r.status < 400 ? "已保存人设" : mbotErrMessage(r, "保存失败");
      }).catch(function () { if (gen === settingsGen) { saveStyle.disabled = false; styleStatus.textContent = "保存失败"; } });
    });
    styleCard.appendChild(styleTitle);
    styleCard.appendChild(soulInput);
    styleCard.appendChild(memStyleInput);
    styleCard.appendChild(saveStyle);
    styleCard.appendChild(styleStatus);
    body.appendChild(styleCard);
    dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/style").then(function (res) {
      if (gen !== settingsGen || !res.data) return;
      var cur = (res.data.current && typeof res.data.current === "object") ? res.data.current : res.data;
      if (typeof cur.soul === "string") soulInput.value = cur.soul;
      else if (typeof res.data.default_soul === "string") soulInput.placeholder = res.data.default_soul;
      if (typeof cur.memory === "string") memStyleInput.value = cur.memory;
    }).catch(function () {});

    var memCard = document.createElement("div");
    memCard.className = "settings-card is-form";
    var searchInput = document.createElement("input");
    searchInput.placeholder = "搜索记忆…";
    var searchBtn = document.createElement("button");
    searchBtn.type = "button";
    searchBtn.textContent = "搜索";
    var catSelect = document.createElement("select");
    [
      { value: "preference", label: "偏好" },
      { value: "user_fact", label: "事实" },
      { value: "instruction", label: "长期指令" },
      { value: "project_knowledge", label: "项目背景" }
    ].forEach(function (opt) {
      var o = document.createElement("option");
      o.value = opt.value;
      o.textContent = opt.label;
      catSelect.appendChild(o);
    });
    var addInput = document.createElement("input");
    addInput.placeholder = "新增一条记忆或偏好…";
    var addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "primary";
    addBtn.textContent = "添加记忆";
    var memStatus = document.createElement("p");
    var memList = document.createElement("div");
    memList.className = "settings-rows";
    function loadMemories() {
      memList.textContent = "";
      var q = searchInput.value.trim();
      var path = "/api/v1/bots/" + encodeURIComponent(bot.id) + "/memory" + (q ? ("?q=" + encodeURIComponent(q)) : "");
      dataJSON(path).then(function (res) {
        if (gen !== settingsGen) return;
        var items = (res.data && res.data.items) || [];
        if (!items.length) { memList.textContent = "还没有记忆条目。"; return; }
        items.forEach(function (entry) {
          var row = document.createElement("div");
          var txt = document.createElement("span");
          txt.textContent = "[" + (entry.category || "fact") + "] " + (entry.content || "");
          row.appendChild(txt);
          if (entry.id && !entry.read_only) {
            var edit = document.createElement("button");
            edit.type = "button";
            edit.textContent = "编辑";
            edit.addEventListener("click", function () {
              row.textContent = "";
              var editInput = document.createElement("input");
              editInput.value = entry.content || "";
              var saveBtn = document.createElement("button");
              saveBtn.type = "button";
              saveBtn.textContent = "保存";
              var cancelBtn = document.createElement("button");
              cancelBtn.type = "button";
              cancelBtn.textContent = "取消";
              saveBtn.addEventListener("click", function () {
                var next = editInput.value.trim();
                if (!next) return;
                saveBtn.disabled = true;
                dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/memory?memoryID=" + encodeURIComponent(entry.id), { content: next, category: entry.category || "preference" }, "PUT").then(function (r) {
                  if (gen !== settingsGen) return;
                  memStatus.textContent = r.status < 400 ? "已更新记忆" : mbotErrMessage(r, "更新失败");
                  loadMemories();
                }).catch(function () { if (gen === settingsGen) { saveBtn.disabled = false; memStatus.textContent = "更新失败"; } });
              });
              cancelBtn.addEventListener("click", loadMemories);
              row.appendChild(editInput);
              row.appendChild(saveBtn);
              row.appendChild(cancelBtn);
            });
            var del = document.createElement("button");
            del.type = "button";
            del.className = "danger";
            del.textContent = "删除";
            del.addEventListener("click", function () {
              if (!mbotConfirm("确认删除这条记忆吗？")) return;
              del.disabled = true;
              dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/memory?memoryID=" + encodeURIComponent(entry.id), {}, "DELETE").then(function (r) {
                if (gen !== settingsGen) return;
                del.disabled = false;
                memStatus.textContent = r.status < 400 ? "已删除记忆" : mbotErrMessage(r, "删除失败");
                loadMemories();
              }).catch(function () { if (gen === settingsGen) { del.disabled = false; memStatus.textContent = "删除失败"; } });
            });
            row.appendChild(edit);
            row.appendChild(del);
          }
          memList.appendChild(row);
        });
      }).catch(function () { if (gen === settingsGen) memList.textContent = "读不到记忆列表"; });
    }
    searchBtn.addEventListener("click", loadMemories);
    searchInput.addEventListener("keydown", function (e) { if (e && e.key === "Enter") loadMemories(); });
    addBtn.addEventListener("click", function () {
      var text = addInput.value.trim();
      if (!text) return;
      addBtn.disabled = true;
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/memory", { content: text, category: catSelect.value || "preference" }, "POST").then(function (r) {
        if (gen !== settingsGen) return;
        addBtn.disabled = false;
        memStatus.textContent = r.status < 400 ? "已添加记忆" : mbotErrMessage(r, "添加失败");
        if (r.status < 400) { addInput.value = ""; loadMemories(); }
      }).catch(function () { if (gen === settingsGen) { addBtn.disabled = false; memStatus.textContent = "添加失败"; } });
    });
    addInput.addEventListener("keydown", function (e) { if (e && e.key === "Enter") addBtn.click(); });
    // 搜索一行、新增一行：动词跟着各自的输入框，不再竖着堆成一列。
    var searchRow = document.createElement("div");
    searchRow.className = "settings-row";
    searchRow.appendChild(searchInput);
    searchRow.appendChild(searchBtn);
    var addRow = document.createElement("div");
    addRow.className = "settings-row";
    addRow.appendChild(addInput);
    addRow.appendChild(catSelect);
    addRow.appendChild(addBtn);
    memCard.appendChild(searchRow);
    memCard.appendChild(addRow);
    memCard.appendChild(memStatus);
    memCard.appendChild(memList);
    body.appendChild(memCard);
    loadMemories();
  }

  function renderKnowledgeManagement(body, gen) {
    var statsLine = document.createElement("p");
    var searchInput = document.createElement("input");
    searchInput.placeholder = "搜索云端知识库…";
    var searchBtn = document.createElement("button");
    searchBtn.type = "button";
    searchBtn.textContent = "检索";
    var titleInput = document.createElement("input");
    titleInput.placeholder = "新增知识标题";
    var textInput = document.createElement("textarea");
    textInput.placeholder = "新增知识正文…";
    var addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "primary";
    addBtn.textContent = "存入知识库";
    var fileInput = document.createElement("input");
    fileInput.type = "file";
    var fileUploadBtn = document.createElement("button");
    fileUploadBtn.type = "button";
    fileUploadBtn.textContent = "上传文件";
    var imgInput = document.createElement("input");
    imgInput.type = "file";
    imgInput.accept = "image/*";
    var imgUploadBtn = document.createElement("button");
    imgUploadBtn.type = "button";
    imgUploadBtn.textContent = "上传图片";
    var status = document.createElement("p");
    var searchOut = document.createElement("div");
    searchOut.className = "settings-rows";
    var list = document.createElement("div");
    function loadStats() {
      dataJSON("/api/v1/knowledge/cloud/stats").then(function (res) {
        if (gen !== settingsGen || !res.data || res.status >= 400) return;
        var st = res.data.stats || res.data;
        var parts = [];
        if (typeof st.sources === "number") parts.push("条目 " + st.sources);
        if (typeof st.document_nodes === "number") parts.push("文档节点 " + st.document_nodes);
        if (typeof st.facts === "number") parts.push("事实 " + st.facts);
        if (parts.length) statsLine.textContent = "云端知识统计：" + parts.join(" · ");
      }).catch(function () {});
    }
    function loadSources() {
      list.textContent = "";
      dataJSON("/api/v1/knowledge/cloud/sources").then(function (res) {
        if (gen !== settingsGen) return;
        var sources = (res.data && (res.data.sources || res.data.items)) || [];
        if (!sources.length) { list.textContent = "云端知识库里还没有条目。"; return; }
        sources.forEach(function (src) {
          var row = document.createElement("div");
          row.className = "settings-card";
          var label = document.createElement("div");
          label.className = "settings-card-title";
          var disabled = src.status === "disabled";
          label.textContent = (src.title || src.name || src.id || "知识") + (disabled ? "（已停用）" : "");
          if (src.id) {
            var rename = document.createElement("button");
            rename.type = "button";
            rename.textContent = "重命名";
            rename.addEventListener("click", function () {
              var box = document.createElement("div");
              box.className = "settings-row";
              var inp = document.createElement("input");
              inp.value = src.title || src.name || "";
              var save = document.createElement("button");
              save.type = "button";
              save.textContent = "保存";
              var cancel = document.createElement("button");
              cancel.type = "button";
              cancel.textContent = "取消";
              save.addEventListener("click", function () {
                var next = inp.value.trim();
                if (!next) return;
                save.disabled = true;
                dataJSON("/api/v1/knowledge/cloud/sources/" + encodeURIComponent(src.id), { title: next }, "PATCH").then(function (r) {
                  if (gen !== settingsGen) return;
                  status.textContent = r.status < 400 ? "已更新标题" : mbotErrMessage(r, "更新失败");
                  loadSources();
                }).catch(function () { if (gen === settingsGen) { save.disabled = false; status.textContent = "更新失败"; } });
              });
              cancel.addEventListener("click", loadSources);
              box.appendChild(inp);
              box.appendChild(save);
              box.appendChild(cancel);
              row.textContent = "";
              row.appendChild(box);
            });
            var toggle = document.createElement("button");
            toggle.type = "button";
            toggle.textContent = disabled ? "启用" : "停用";
            toggle.addEventListener("click", function () {
              var verb = disabled ? "/enable" : "/disable";
              toggle.disabled = true;
              dataJSON("/api/v1/knowledge/cloud/sources/" + encodeURIComponent(src.id) + verb, {}, "POST").then(function (r) {
                if (gen !== settingsGen) return;
                toggle.disabled = false;
                status.textContent = r.status < 400 ? ("已" + toggle.textContent) : mbotErrMessage(r, "操作失败");
                loadSources();
                loadStats();
              }).catch(function () { if (gen === settingsGen) { toggle.disabled = false; status.textContent = "操作失败"; } });
            });
            var del = document.createElement("button");
            del.type = "button";
            del.className = "danger";
            del.textContent = "删除";
            del.addEventListener("click", function () {
              if (!mbotConfirm("确认删除知识条目「" + (src.title || src.name || src.id) + "」吗？")) return;
              del.disabled = true;
              dataJSON("/api/v1/knowledge/cloud/sources/" + encodeURIComponent(src.id), {}, "DELETE").then(function (r) {
                if (gen !== settingsGen) return;
                del.disabled = false;
                status.textContent = r.status < 400 ? "已删除知识条目" : mbotErrMessage(r, "删除失败");
                loadSources();
                loadStats();
              }).catch(function () { if (gen === settingsGen) { del.disabled = false; status.textContent = "删除失败"; } });
            });
            var actions = document.createElement("div");
            actions.className = "settings-card-actions";
            actions.appendChild(rename);
            actions.appendChild(toggle);
            actions.appendChild(del);
            row.appendChild(label);
            row.appendChild(actions);
          } else {
            row.appendChild(label);
          }
          list.appendChild(row);
        });
      }).catch(function () { if (gen === settingsGen) list.textContent = "读不到知识库列表"; });
    }
    searchBtn.addEventListener("click", function () {
      var q = searchInput.value.trim();
      if (!q) return;
      searchOut.textContent = "";
      searchBtn.disabled = true;
      dataJSON("/api/v1/knowledge/cloud/search", { query: q, limit: 8 }, "POST").then(function (res) {
        if (gen !== settingsGen) return;
        searchBtn.disabled = false;
        var hits = (res.data && (res.data.results || res.data.items)) || [];
        if (!hits.length) { searchOut.textContent = "没有检索到匹配内容。"; return; }
        hits.forEach(function (h) {
          var srcTitle = (h.source && (h.source.title || h.source.name)) || h.node_title || h.card_title || h.title || h.source_title || "";
          var snippet = h.snippet || h.summary || h.claim || h.content || h.text || "";
          // 标题和正文都空就不画这一行：否则是一行带分隔线的空气。
          if (!srcTitle && !snippet) return;
          var row = document.createElement("div");
          row.textContent = srcTitle ? (srcTitle + "：" + snippet) : snippet;
          searchOut.appendChild(row);
        });
      }).catch(function () { if (gen === settingsGen) { searchBtn.disabled = false; searchOut.textContent = "检索失败"; } });
    });
    searchInput.addEventListener("keydown", function (e) { if (e && e.key === "Enter") searchBtn.click(); });
    addBtn.addEventListener("click", function () {
      var content = textInput.value.trim();
      if (!content) return;
      addBtn.disabled = true;
      dataJSON("/api/v1/knowledge/cloud/import/text", { title: titleInput.value.trim(), text: content }, "POST").then(function (r) {
        if (gen !== settingsGen) return;
        addBtn.disabled = false;
        status.textContent = r.status < 400 ? "已存入知识库" : mbotErrMessage(r, "存入失败");
        if (r.status < 400) { titleInput.value = ""; textInput.value = ""; loadSources(); loadStats(); }
      }).catch(function () { if (gen === settingsGen) { addBtn.disabled = false; status.textContent = "存入失败"; } });
    });
    fileUploadBtn.addEventListener("click", function () {
      if (!fileInput.files || !fileInput.files.length) { fileInput.click(); return; }
      var fd = new FormData();
      fd.append("file", fileInput.files[0]);
      fileUploadBtn.disabled = true;
      dataForm("/api/v1/knowledge/cloud/import/file", fd).then(function (r) {
        if (gen !== settingsGen) return;
        fileUploadBtn.disabled = false;
        fileInput.value = "";
        status.textContent = r.status < 400 ? "已提交文件导入" : mbotErrMessage(r, "上传失败");
        if (r.status < 400) { loadSources(); loadStats(); }
      }).catch(function () { if (gen === settingsGen) { fileUploadBtn.disabled = false; fileInput.value = ""; status.textContent = "上传失败"; } });
    });
    fileInput.addEventListener("change", function () {
      if (fileInput.files && fileInput.files.length) fileUploadBtn.click();
    });
    imgUploadBtn.addEventListener("click", function () {
      if (!imgInput.files || !imgInput.files.length) { imgInput.click(); return; }
      var fd = new FormData();
      fd.append("image", imgInput.files[0]);
      imgUploadBtn.disabled = true;
      dataForm("/api/v1/knowledge/cloud/import/image", fd).then(function (r) {
        if (gen !== settingsGen) return;
        imgUploadBtn.disabled = false;
        imgInput.value = "";
        status.textContent = r.status < 400 ? "已上传图片到知识库" : mbotErrMessage(r, "上传失败");
        if (r.status < 400) { loadSources(); loadStats(); }
      }).catch(function () { if (gen === settingsGen) { imgUploadBtn.disabled = false; imgInput.value = ""; status.textContent = "上传失败"; } });
    });
    imgInput.addEventListener("change", function () {
      if (imgInput.files && imgInput.files.length) imgUploadBtn.click();
    });
    // 检索一张卡、新增一张卡，上传是它们旁边的一行动词；
    // 原来是十来个控件竖着糊满一页。
    var searchCard = document.createElement("div");
    searchCard.className = "settings-card is-form";
    var searchRow = document.createElement("div");
    searchRow.className = "settings-row";
    searchRow.appendChild(searchInput);
    searchRow.appendChild(searchBtn);
    searchCard.appendChild(searchRow);
    searchCard.appendChild(searchOut);
    var addCard = document.createElement("div");
    addCard.className = "settings-card is-form";
    addCard.appendChild(titleInput);
    addCard.appendChild(textInput);
    addCard.appendChild(addBtn);
    var uploadRow = document.createElement("div");
    uploadRow.className = "settings-row";
    uploadRow.appendChild(fileInput);
    uploadRow.appendChild(fileUploadBtn);
    uploadRow.appendChild(imgInput);
    uploadRow.appendChild(imgUploadBtn);
    body.appendChild(statsLine);
    body.appendChild(searchCard);
    body.appendChild(addCard);
    body.appendChild(uploadRow);
    body.appendChild(status);
    body.appendChild(list);
    loadStats();
    loadSources();
  }

  // ---------- 设置：可编辑的表单页 ----------
  // 这些页原来只把接口的 JSON 折成键值对。现在每页一套表单，走同一条
  // 接口；「技术详情」的折叠 JSON 保留，给排查的人用。

  function mbotSettingsIntro(text) {
    var note = document.createElement("p");
    note.textContent = text;
    return note;
  }

  function mbotSettingsFail(text) {
    var note = document.createElement("p");
    note.className = "login-error";
    note.textContent = text;
    return note;
  }

  function mbotSettingsSeg(options, activeId, onPick) {
    var bar = document.createElement("div");
    bar.className = "settings-seg";
    for (var i = 0; i < options.length; i++) {
      (function (option) {
        var button = document.createElement("button");
        button.type = "button";
        button.className = "settings-seg-btn" + (option.id === activeId ? " is-active" : "");
        button.textContent = option.label;
        button.addEventListener("click", function () {
          var buttons = bar.querySelectorAll(".settings-seg-btn");
          for (var j = 0; j < buttons.length; j++) buttons[j].classList.remove("is-active");
          button.classList.add("is-active");
          onPick(option.id);
        });
        bar.appendChild(button);
      })(options[i]);
    }
    return bar;
  }

  function mbotSettingsField(labelText, input) {
    var label = document.createElement("label");
    label.className = "settings-field-label";
    label.textContent = labelText;
    label.appendChild(document.createElement("br"));
    label.appendChild(input);
    return label;
  }

  // ── 模型 ──

  function renderModelSettings(body, gen) {
    body.appendChild(mbotSettingsIntro("模型设置作用于你的全部机器人：默认用服务配置的模型；选自定义后，机器人直连你自己的模型服务，不再消耗官方额度。"));
    dataJSON("/api/v1/bots/llm").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到模型设置")));
        return;
      }
      var view = res.data || {};
      var choice = view.choice || view.mode || "default";
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var seg = mbotSettingsSeg([
        { id: "default", label: "默认" },
        { id: "custom", label: "自定义" }
      ], choice, function (picked) {
        choice = picked;
        draw();
      });
      card.appendChild(seg);
      var form = document.createElement("div");
      card.appendChild(form);
      var result = document.createElement("p");
      result.className = "settings-save-result";
      card.appendChild(result);
      body.appendChild(card);
      body.appendChild(renderSettingTech(view));

      function markResult(text, bad) {
        result.textContent = text;
        result.classList.toggle("is-error", bad === true);
      }

      function draw() {
        if (choice === "custom") drawCustom();
        else drawDefault();
      }

      function drawDefault() {
        form.textContent = "";
        var note = document.createElement("p");
        note.textContent = "机器人用服务当前配置的模型。下面是此刻每个角色实际解析到的模型（不显示密钥）。";
        form.appendChild(note);
        var rows = mbotLLMRoleRows(view.effective);
        var list = document.createElement("dl");
        list.className = "settings-roles";
        for (var i = 0; i < rows.length; i++) {
          var row = rows[i];
          var dt = document.createElement("dt");
          dt.textContent = row.label;
          var dd = document.createElement("dd");
          var parts = [];
          if (row.official) parts.push("官方服务");
          if (row.provider) parts.push(row.provider);
          parts.push(row.model || "未指定");
          dd.textContent = parts.join(" · ");
          var tip = document.createElement("span");
          tip.className = "settings-role-note";
          tip.textContent = row.note;
          dd.appendChild(document.createElement("br"));
          dd.appendChild(tip);
          list.appendChild(dt);
          list.appendChild(dd);
        }
        form.appendChild(list);
        var back = document.createElement("button");
        back.type = "button";
        back.textContent = "改用我自己的模型";
        back.addEventListener("click", function () {
          choice = "custom";
          var buttons = seg.querySelectorAll(".settings-seg-btn");
          for (var j = 0; j < buttons.length; j++) buttons[j].classList.remove("is-active");
          seg.querySelector(".settings-seg-btn:last-child").classList.add("is-active");
          draw();
        });
        form.appendChild(back);
      }

      function drawCustom() {
        form.textContent = "";
        var name = document.createElement("input");
        name.type = "text";
        name.placeholder = "提供方名称，例如 我的模型";
        name.value = view.name || "";
        var url = document.createElement("input");
        url.type = "text";
        url.placeholder = "https://api.example.com/v1";
        url.value = view.url || "";
        var key = document.createElement("input");
        key.type = "password";
        key.placeholder = view.key_set ? "已设置，留空保持不变" : "API Key";
        key.autocomplete = "new-password";
        var model = document.createElement("input");
        model.type = "text";
        model.placeholder = "模型名，例如 gpt-4o-mini";
        model.value = view.model || "";
        var protocol = document.createElement("select");
        ["openai", "anthropic"].forEach(function (value) {
          var option = document.createElement("option");
          option.value = value;
          option.textContent = value;
          protocol.appendChild(option);
        });
        var currentProtocol = "openai";
        if (view.roles && view.roles.foreground && view.roles.foreground.protocol) currentProtocol = view.roles.foreground.protocol;
        protocol.value = currentProtocol;
        var wire = document.createElement("select");
        [["", "chat（默认）"], ["chat", "chat"], ["responses", "responses"], ["responses-ws", "responses-ws"]].forEach(function (pair) {
          var option = document.createElement("option");
          option.value = pair[0];
          option.textContent = pair[1];
          wire.appendChild(option);
        });
        if (view.roles && view.roles.foreground && view.roles.foreground.wire_api) wire.value = view.roles.foreground.wire_api;
        form.appendChild(mbotSettingsField("提供方名称", name));
        form.appendChild(mbotSettingsField("服务地址", url));
        form.appendChild(mbotSettingsField("API 密钥", key));
        form.appendChild(mbotSettingsField("模型名", model));
        var kindRow = document.createElement("div");
        kindRow.className = "settings-row";
        kindRow.appendChild(mbotSettingsField("协议", protocol));
        kindRow.appendChild(mbotSettingsField("调用方式", wire));
        form.appendChild(kindRow);
        var actions = document.createElement("div");
        actions.className = "settings-row";
        var save = document.createElement("button");
        save.type = "button";
        save.className = "primary";
        save.textContent = "保存";
        save.addEventListener("click", function () {
          var input = {
            name: name.value,
            url: url.value,
            key: key.value,
            model: model.value,
            protocol: protocol.value,
            wire_api: wire.value
          };
          var prev = {
            custom: (view.choice || view.mode) === "custom",
            sameName: (view.name || "") === input.name.trim(),
            keySet: !!view.key_set
          };
          var missing = mbotLLMCustomReady(input, prev);
          if (missing) { markResult(missing, true); return; }
          save.disabled = true;
          dataJSON("/api/v1/bots/llm", mbotLLMSaveBody(input), "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            save.disabled = false;
            if (res.status >= 400) { markResult(mbotErrMessage(res, "没有保存成功"), true); return; }
            var next = res.data || {};
            view = next;
            key.value = "";
            key.placeholder = next.key_set ? "已设置，留空保持不变" : "API Key";
            markResult(next.warning ? "已保存，但推送给机器人时出了问题：" + next.warning : "已保存。机器人下一次对话开始用这个模型。");
          }).catch(function () {
            if (gen !== settingsGen) return;
            save.disabled = false;
            markResult("网络不通，请再试一次", true);
          });
        });
        var back = document.createElement("button");
        back.type = "button";
        back.textContent = "恢复默认";
        back.addEventListener("click", function () {
          back.disabled = true;
          dataJSON("/api/v1/bots/llm", { mode: "default" }, "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            back.disabled = false;
            if (res.status >= 400) { markResult(mbotErrMessage(res, "没有保存成功"), true); return; }
            view = res.data || {};
            choice = "default";
            var buttons = seg.querySelectorAll(".settings-seg-btn");
            for (var j = 0; j < buttons.length; j++) buttons[j].classList.remove("is-active");
            seg.querySelector(".settings-seg-btn:first-child").classList.add("is-active");
            draw();
            markResult("已恢复默认。");
          }).catch(function () {
            if (gen !== settingsGen) return;
            back.disabled = false;
            markResult("网络不通，请再试一次", true);
          });
        });
        actions.appendChild(save);
        actions.appendChild(back);
        form.appendChild(actions);
      }

      draw();
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到模型设置"));
    });
  }

  // ── 搜索引擎 ──

  function renderSearchSettings(body, gen) {
    body.appendChild(mbotSettingsIntro("机器人联网查资料时按这里的顺序取结果。打勾的引擎才会用；要密钥的引擎先填密钥再打开。"));
    dataJSON("/api/v1/bots/search-engines").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到搜索引擎设置")));
        return;
      }
      var view = res.data || {};
      var rows = (view.engines || []).map(function (engine) {
        return {
          id: engine.id,
          name: engine.name || engine.id,
          transport: engine.transport || "",
          baseURL: "",
          enabled: engine.enabled === true,
          priority: typeof engine.priority === "number" ? engine.priority : 0,
          needsKey: engine.needs_api_key === true,
          hasKey: engine.has_api_key === true,
          apiKey: "",
          clearKey: false
        };
      });
      rows.sort(function (a, b) { return (a.priority || 0) - (b.priority || 0); });
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var presetSel = document.createElement("select");
      [["mainland", "国内优先"], ["international", "国际优先"], ["custom", "自定义"]].forEach(function (pair) {
        var option = document.createElement("option");
        option.value = pair[0];
        option.textContent = pair[1];
        presetSel.appendChild(option);
      });
      presetSel.value = view.preset || "mainland";
      var modeSel = document.createElement("select");
      [["priority", "按顺序"], ["smart", "智能"], ["aggregate", "聚合"]].forEach(function (pair) {
        var option = document.createElement("option");
        option.value = pair[0];
        option.textContent = pair[1];
        modeSel.appendChild(option);
      });
      modeSel.value = view.mode || "priority";
      var strategyRow = document.createElement("div");
      strategyRow.className = "settings-row";
      strategyRow.appendChild(mbotSettingsField("预设", presetSel));
      strategyRow.appendChild(mbotSettingsField("取结果方式", modeSel));
      card.appendChild(strategyRow);
      var list = document.createElement("div");
      list.className = "search-engine-list";
      card.appendChild(list);
      var actions = document.createElement("div");
      actions.className = "settings-row";
      var save = document.createElement("button");
      save.type = "button";
      save.className = "primary";
      save.textContent = "保存";
      var result = document.createElement("span");
      result.className = "settings-save-result";
      actions.appendChild(save);
      actions.appendChild(result);
      card.appendChild(actions);
      body.appendChild(card);
      body.appendChild(renderSettingTech(view));

      function markResult(text, bad) {
        result.textContent = text;
        result.classList.toggle("is-error", bad === true);
      }

      function drawRows() {
        list.textContent = "";
        for (var i = 0; i < rows.length; i++) drawRow(rows[i], i);
      }

      function drawRow(row, index) {
        var line = document.createElement("div");
        line.className = "search-engine-row";
        var check = document.createElement("input");
        check.type = "checkbox";
        check.checked = row.enabled;
        check.addEventListener("change", function () { row.enabled = check.checked; });
        var title = document.createElement("span");
        title.className = "search-engine-name";
        title.textContent = row.name;
        if (row.transport && row.transport !== "api") {
          var chip = document.createElement("span");
          chip.className = "settings-status";
          chip.textContent = row.transport;
          title.appendChild(document.createTextNode(" "));
          title.appendChild(chip);
        }
        var keyInput = null;
        if (row.needsKey) {
          keyInput = document.createElement("input");
          keyInput.type = "password";
          keyInput.autocomplete = "new-password";
          keyInput.value = row.apiKey || "";
          keyInput.placeholder = row.hasKey ? "已设置，留空保持不变" : "API Key";
          keyInput.disabled = row.clearKey;
          // 输入的密钥记在行数据里：上移/下移重画行时不丢。
          keyInput.addEventListener("input", function () {
            row.apiKey = keyInput.value;
            if (keyInput.value) { row.clearKey = false; row.hasKey = true; keyInput.disabled = false; }
          });
        }
        var moveUp = document.createElement("button");
        moveUp.type = "button";
        moveUp.textContent = "↑";
        moveUp.title = "上移";
        moveUp.addEventListener("click", function () {
          if (index <= 0) return;
          var swap = rows[index - 1];
          rows[index - 1] = rows[index];
          rows[index] = swap;
          drawRows();
        });
        var moveDown = document.createElement("button");
        moveDown.type = "button";
        moveDown.textContent = "↓";
        moveDown.title = "下移";
        moveDown.addEventListener("click", function () {
          if (index >= rows.length - 1) return;
          var swap = rows[index + 1];
          rows[index + 1] = rows[index];
          rows[index] = swap;
          drawRows();
        });
        line.appendChild(check);
        line.appendChild(title);
        if (keyInput) line.appendChild(keyInput);
        if (row.hasKey && row.needsKey) {
          var clear = document.createElement("button");
          clear.type = "button";
          clear.textContent = row.clearKey ? "撤销清除" : "清除密钥";
          clear.addEventListener("click", function () {
            row.clearKey = !row.clearKey;
            if (keyInput) {
              keyInput.disabled = row.clearKey;
              if (row.clearKey) keyInput.value = "";
            }
            clear.textContent = row.clearKey ? "撤销清除" : "清除密钥";
          });
          line.appendChild(clear);
        }
        line.appendChild(moveUp);
        line.appendChild(moveDown);
        var test = document.createElement("button");
        test.type = "button";
        test.textContent = "测试";
        test.addEventListener("click", function () {
          test.disabled = true;
          test.textContent = "测试中";
          dataJSON("/api/v1/bots/search-engines/test", {
            engine_id: row.id,
            api_key: keyInput ? keyInput.value.trim() : "",
            query: "MaClaw"
          }, "POST").then(function (res) {
            if (gen !== settingsGen) return;
            test.disabled = false;
            test.textContent = "测试";
            var out = res.data || {};
            var verdict = out.ok === true ? "能取到结果" : "没有取到结果" + (out.reason ? "：" + out.reason : "");
            if (res.status >= 400) verdict = mbotErrMessage(res, "测试没有跑成");
            var old = line.querySelector(".search-test-note");
            if (old) old.remove();
            var note = document.createElement("span");
            note.className = "search-test-note settings-save-result" + (out.ok === true && res.status < 400 ? "" : " is-error");
            note.textContent = verdict;
            line.appendChild(note);
          }).catch(function () {
            if (gen !== settingsGen) return;
            test.disabled = false;
            test.textContent = "测试";
          });
        });
        line.appendChild(test);
        list.appendChild(line);
      }

      drawRows();
      save.addEventListener("click", function () {
        for (var i = 0; i < rows.length; i++) rows[i].priority = i + 1;
        save.disabled = true;
        dataJSON("/api/v1/bots/search-engines", mbotSearchSaveBody(presetSel.value, modeSel.value, rows), "PUT").then(function (res) {
          if (gen !== settingsGen) return;
          save.disabled = false;
          if (res.status >= 400) { markResult(mbotErrMessage(res, "没有保存成功"), true); return; }
          for (var i = 0; i < rows.length; i++) {
            if (rows[i].apiKey) { rows[i].hasKey = true; rows[i].apiKey = ""; }
            if (rows[i].clearKey) rows[i].clearKey = false;
          }
          drawRows();
          markResult("已保存。");
        }).catch(function () {
          if (gen !== settingsGen) return;
          save.disabled = false;
          markResult("网络不通，请再试一次", true);
        });
      });
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到搜索引擎设置"));
    });
  }

  // ── 权限（完全控制 / 每次询问） ──

  function renderControlModeSettings(body, gen) {
    body.appendChild(mbotSettingsIntro("完全控制：机器人执行任务时不再逐条向你确认。每次询问：动手前先问一句。作用于你的全部机器人。"));
    dataJSON("/api/v1/bots/control-mode").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到权限设置")));
        return;
      }
      var current = (res.data && res.data.control_mode) === "full" ? "full" : "ask";
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var result = document.createElement("p");
      result.className = "settings-save-result";
      var seg = mbotSettingsSeg([
        { id: "full", label: "完全控制" },
        { id: "ask", label: "每次询问" }
      ], current, function (picked) {
        dataJSON("/api/v1/bots/control-mode", { control_mode: picked }, "PUT").then(function (put) {
          if (gen !== settingsGen) return;
          if (put.status >= 400) {
            result.textContent = mbotErrMessage(put, "没有保存成功");
            result.classList.add("is-error");
            return;
          }
          result.textContent = "已保存。";
          result.classList.remove("is-error");
        }).catch(function () {
          if (gen !== settingsGen) return;
          result.textContent = "网络不通，请再试一次";
          result.classList.add("is-error");
        });
      });
      card.appendChild(seg);
      card.appendChild(result);
      body.appendChild(card);
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到权限设置"));
    });
  }

  // ── IM（云端账号的消息通道绑定） ──

  function renderIMSettings(body, gen) {
    body.appendChild(mbotSettingsIntro("给云端 MBot 绑定消息通道：绑定后任务汇报和提醒会送到对应的聊天软件里。密钥只写不读，留空沿用已保存的值。"));
    dataJSON("/api/v1/bots/im-settings").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到 IM 设置")));
        return;
      }
      var view = res.data || {};
      var config = view.config || {};
      var configured = view.configured || {};
      var status = view.status || {};
      if (view.warning) body.appendChild(mbotSettingsFail("读取状态时出了问题：" + view.warning));
      var channels = [
        { id: "telegram", label: "Telegram", enabled: "telegram_bot_enabled", secret: "telegram_bot_token", secretLabel: "Bot Token", fields: [["telegram_owner_chat_id", "Owner Chat ID"]] },
        { id: "qqbot", label: "QQ", enabled: "qqbot_enabled", secret: "qqbot_app_secret", secretLabel: "App Secret", fields: [["qqbot_app_id", "App ID"], ["qqbot_owner_openid", "Owner OpenID"]] },
        { id: "lansenger", label: "Lansenger", enabled: "lansenger_enabled", secret: "lansenger_app_secret", secretLabel: "App Secret", fields: [["lansenger_app_id", "App ID"], ["lansenger_gateway_url", "Gateway URL"]] },
        { id: "weixin", label: "微信", enabled: "weixin_enabled", secret: "weixin_token", secretLabel: "Token", fields: [["weixin_base_url", "Base URL"], ["weixin_account_id", "Account ID"]] },
        { id: "slack", label: "Slack", enabled: "slack_enabled", secret: "slack_bot_token", secretLabel: "Bot Token", fields: [["slack_team_id", "Team ID"]] }
      ];
      for (var i = 0; i < channels.length; i++) body.appendChild(imChannelCard(channels[i], gen));
      body.appendChild(renderSettingTech(view));

      function imChannelCard(channel, gen) {
        var card = document.createElement("div");
        card.className = "settings-card is-form";
        var head = document.createElement("div");
        head.className = "settings-card-title";
        head.textContent = channel.label;
        var chip = document.createElement("span");
        chip.className = "settings-status" + (configured[channel.id] ? " is-ok" : "");
        chip.textContent = configured[channel.id] ? "已配置" : "未配置";
        head.appendChild(chip);
        var statusText = status[channel.id];
        if (statusText !== undefined && statusText !== null) {
          var runChip = document.createElement("span");
          runChip.className = "settings-status";
          runChip.textContent = String(mbotHumanValue(statusText)).slice(0, 60);
          head.appendChild(runChip);
        }
        card.appendChild(head);
        var entries = [];
        var enabledCheck = document.createElement("input");
        enabledCheck.type = "checkbox";
        enabledCheck.checked = config[channel.enabled] === true;
        var enabledLabel = document.createElement("label");
        enabledLabel.className = "settings-inline-check";
        enabledLabel.appendChild(enabledCheck);
        enabledLabel.appendChild(document.createTextNode("启用"));
        card.appendChild(enabledLabel);
        entries.push({ key: channel.enabled, checkbox: enabledCheck });
        var secretInput = null;
        if (channel.secret) {
          secretInput = document.createElement("input");
          secretInput.type = "password";
          secretInput.autocomplete = "new-password";
          secretInput.placeholder = configured[channel.id] ? "已设置，留空保持不变" : channel.secretLabel;
          card.appendChild(mbotSettingsField(channel.secretLabel + "（只写不读）", secretInput));
          entries.push({ key: channel.secret, input: secretInput });
        }
        for (var f = 0; f < channel.fields.length; f++) {
          var fieldKey = channel.fields[f][0];
          var fieldLabel = channel.fields[f][1];
          var input = document.createElement("input");
          input.type = "text";
          var existing = config[fieldKey];
          input.value = existing === undefined || existing === null ? "" : String(existing);
          card.appendChild(mbotSettingsField(fieldLabel, input));
          entries.push({ key: fieldKey, input: input });
        }
        var save = document.createElement("button");
        save.type = "button";
        save.className = "primary";
        save.textContent = "保存";
        var result = document.createElement("span");
        result.className = "settings-save-result";
        save.addEventListener("click", function () {
          var pairs = [];
          for (var e = 0; e < entries.length; e++) {
            var entry = entries[e];
            if (entry.checkbox) pairs.push({ key: entry.key, value: entry.checkbox.checked });
            else if (entry.input) pairs.push({ key: entry.key, value: entry.input.value });
          }
          save.disabled = true;
          dataJSON("/api/v1/bots/im-settings", mbotIMPatchBody(pairs), "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            save.disabled = false;
            if (res.status >= 400) {
              result.textContent = mbotErrMessage(res, "没有保存成功");
              result.classList.add("is-error");
              return;
            }
            renderSettings("im");
          }).catch(function () {
            if (gen !== settingsGen) return;
            save.disabled = false;
            result.textContent = "网络不通，请再试一次";
            result.classList.add("is-error");
          });
        });
        var actions = document.createElement("div");
        actions.className = "settings-row";
        actions.appendChild(save);
        actions.appendChild(result);
        card.appendChild(actions);
        return card;
      }
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到 IM 设置"));
    });
  }

  // ── 能力（MCP 与技能） ──

  function renderCapabilitySettings(body, gen) {
    body.appendChild(mbotSettingsIntro("MCP 服务与技能是机器人的工具箱。停用一个工具，机器人就不再调用它；改动对全部机器人生效。"));
    dataJSON("/api/v1/bots/capabilities").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到能力设置")));
        return;
      }
      var view = res.data || {};
      if (view.warning) body.appendChild(mbotSettingsFail(view.warning));
      var mcpCard = document.createElement("div");
      mcpCard.className = "settings-card is-form";
      var mcpTitle = document.createElement("div");
      mcpTitle.className = "settings-card-title";
      mcpTitle.textContent = "MCP 服务";
      mcpCard.appendChild(mcpTitle);
      var servers = view.mcp || [];
      if (!servers.length) {
        var none = document.createElement("p");
        none.textContent = "还没有配置 MCP 服务。";
        mcpCard.appendChild(none);
      }
      for (var i = 0; i < servers.length; i++) mcpCard.appendChild(mcpRow(servers[i], gen));
      body.appendChild(mcpCard);
      body.appendChild(mcpAddCard(gen));
      var skillCard = document.createElement("div");
      skillCard.className = "settings-card is-form";
      var skillTitle = document.createElement("div");
      skillTitle.className = "settings-card-title";
      skillTitle.textContent = "技能";
      skillCard.appendChild(skillTitle);
      var skills = view.skills || [];
      if (!skills.length) {
        var noSkill = document.createElement("p");
        noSkill.textContent = "还没有自定义技能。";
        skillCard.appendChild(noSkill);
      }
      for (var s = 0; s < skills.length; s++) skillCard.appendChild(skillRow(skills[s], gen));
      body.appendChild(skillCard);
      body.appendChild(skillAddCard(gen));
      if (view.builtin_disabled) {
        body.appendChild(mbotSettingsIntro("内置工具当前停用了部分（builtin_disabled）。"));
      }
      loadUploadLimit(body, gen);

      function mcpRow(server, gen) {
        var line = document.createElement("div");
        line.className = "capability-row";
        var head = document.createElement("div");
        head.className = "settings-card-title";
        head.textContent = server.name || server.id;
        var chip = document.createElement("span");
        chip.className = "settings-status" + (server.disabled ? " is-danger" : " is-ok");
        chip.textContent = server.disabled ? "已停用" : "启用中";
        head.appendChild(chip);
        if (server.builtin) {
          var builtin = document.createElement("span");
          builtin.className = "settings-status";
          builtin.textContent = "内置";
          head.appendChild(builtin);
        }
        if (server.secret_set) {
          var secretChip = document.createElement("span");
          secretChip.className = "settings-status";
          secretChip.textContent = "已设密钥";
          head.appendChild(secretChip);
        }
        line.appendChild(head);
        var detail = document.createElement("p");
        detail.className = "capability-detail";
        detail.textContent = server.transport + (server.url ? " · " + server.url : "") + (server.command ? " · " + server.command + " " + (server.args || []).join(" ") : "");
        line.appendChild(detail);
        var actions = document.createElement("div");
        actions.className = "settings-row";
        var toggle = document.createElement("button");
        toggle.type = "button";
        toggle.textContent = server.disabled ? "启用" : "停用";
        toggle.addEventListener("click", function () {
          toggle.disabled = true;
          dataJSON("/api/v1/bots/capabilities", mbotCapabilityToggleBody(server.id, !server.disabled), "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            if (res.status >= 400) {
              toggle.disabled = false;
              return;
            }
            renderSettings("capability");
          }).catch(function () {
            if (gen !== settingsGen) return;
            toggle.disabled = false;
          });
        });
        var del = document.createElement("button");
        del.type = "button";
        del.className = "danger";
        del.textContent = "删除";
        del.addEventListener("click", function () {
          if (!window.confirm("删除 MCP 服务「" + (server.name || server.id) + "」？")) return;
          del.disabled = true;
          dataJSON("/api/v1/bots/capabilities", mbotCapabilityRemoveBody("mcp", server.id), "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            if (res.status >= 400) {
              del.disabled = false;
              return;
            }
            renderSettings("capability");
          }).catch(function () {
            if (gen !== settingsGen) return;
            del.disabled = false;
          });
        });
        actions.appendChild(toggle);
        actions.appendChild(del);
        line.appendChild(actions);
        return line;
      }

      function skillRow(skill, gen) {
        var line = document.createElement("div");
        line.className = "capability-row";
        var head = document.createElement("div");
        head.className = "settings-card-title";
        head.textContent = skill.name;
        line.appendChild(head);
        if (skill.description) {
          var detail = document.createElement("p");
          detail.className = "capability-detail";
          detail.textContent = skill.description;
          line.appendChild(detail);
        }
        var actions = document.createElement("div");
        actions.className = "settings-row";
        var del = document.createElement("button");
        del.type = "button";
        del.className = "danger";
        del.textContent = "删除";
        del.addEventListener("click", function () {
          if (!window.confirm("删除技能「" + skill.name + "」？")) return;
          del.disabled = true;
          dataJSON("/api/v1/bots/capabilities", mbotCapabilityRemoveBody("skill", skill.name), "PUT").then(function (res) {
            if (gen !== settingsGen) return;
            if (res.status >= 400) {
              del.disabled = false;
              return;
            }
            renderSettings("capability");
          }).catch(function () {
            if (gen !== settingsGen) return;
            del.disabled = false;
          });
        });
        actions.appendChild(del);
        line.appendChild(actions);
        return line;
      }
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到能力设置"));
    });
  }

  function mcpAddCard(gen) {
    var card = document.createElement("div");
    card.className = "settings-card is-form";
    var title = document.createElement("div");
    title.className = "settings-card-title";
    title.textContent = "添加 MCP 服务";
    card.appendChild(title);
    var name = document.createElement("input");
    name.type = "text";
    name.placeholder = "名称";
    var transport = document.createElement("select");
    [["http", "HTTP（远程服务）"], ["stdio", "命令行（本机进程）"]].forEach(function (pair) {
      var option = document.createElement("option");
      option.value = pair[0];
      option.textContent = pair[1];
      transport.appendChild(option);
    });
    var url = document.createElement("input");
    url.type = "text";
    url.placeholder = "https://mcp.example.com/mcp";
    var command = document.createElement("input");
    command.type = "text";
    command.placeholder = "例如 npx";
    var args = document.createElement("input");
    args.type = "text";
    args.placeholder = "参数，用空格分隔";
    var secret = document.createElement("input");
    secret.type = "password";
    secret.autocomplete = "new-password";
    secret.placeholder = "密钥（可选）";
    card.appendChild(mbotSettingsField("名称", name));
    card.appendChild(mbotSettingsField("类型", transport));
    card.appendChild(mbotSettingsField("服务地址", url));
    card.appendChild(mbotSettingsField("命令", command));
    card.appendChild(mbotSettingsField("参数", args));
    card.appendChild(mbotSettingsField("密钥", secret));
    function urlMode() { return transport.value !== "stdio"; }
    function refreshMode() {
      url.parentElement.style.display = urlMode() ? "" : "none";
      command.parentElement.style.display = urlMode() ? "none" : "";
      args.parentElement.style.display = urlMode() ? "none" : "";
    }
    transport.addEventListener("change", refreshMode);
    refreshMode();
    var save = document.createElement("button");
    save.type = "button";
    save.className = "primary";
    save.textContent = "添加";
    var result = document.createElement("span");
    result.className = "settings-save-result";
    save.addEventListener("click", function () {
      result.textContent = "";
      result.classList.remove("is-error");
      var server = {
        id: name.value,
        name: name.value,
        transport: transport.value,
        url: url.value,
        command: command.value,
        args: args.value,
        secret: secret.value
      };
      if (!server.id.trim()) { result.textContent = "名称必填"; result.classList.add("is-error"); return; }
      if (urlMode() && !/^https?:\/\//i.test(server.url.trim())) {
        result.textContent = "服务地址要以 http(s):// 开头";
        result.classList.add("is-error");
        return;
      }
      if (!urlMode() && !server.command.trim()) {
        result.textContent = "命令必填";
        result.classList.add("is-error");
        return;
      }
      save.disabled = true;
      dataJSON("/api/v1/bots/capabilities", mbotCapabilityUpsertBody(server), "PUT").then(function (res) {
        if (gen !== settingsGen) return;
        if (res.status >= 400) {
          save.disabled = false;
          result.textContent = mbotErrMessage(res, "没有添加成功");
          result.classList.add("is-error");
          return;
        }
        renderSettings("capability");
      }).catch(function () {
        if (gen !== settingsGen) return;
        save.disabled = false;
        result.textContent = "网络不通，请再试一次";
        result.classList.add("is-error");
      });
    });
    var actions = document.createElement("div");
    actions.className = "settings-row";
    actions.appendChild(save);
    actions.appendChild(result);
    card.appendChild(actions);
    return card;
  }

  function skillAddCard(gen) {
    var card = document.createElement("div");
    card.className = "settings-card is-form";
    var title = document.createElement("div");
    title.className = "settings-card-title";
    title.textContent = "添加技能";
    card.appendChild(title);
    var name = document.createElement("input");
    name.type = "text";
    name.placeholder = "技能名";
    var text = document.createElement("textarea");
    text.placeholder = "给机器人的做法说明（正文）";
    card.appendChild(mbotSettingsField("技能名", name));
    card.appendChild(mbotSettingsField("正文", text));
    var save = document.createElement("button");
    save.type = "button";
    save.className = "primary";
    save.textContent = "添加";
    var result = document.createElement("span");
    result.className = "settings-save-result";
    save.addEventListener("click", function () {
      result.textContent = "";
      result.classList.remove("is-error");
      var skillName = name.value.trim();
      var body = text.value.trim();
      if (!skillName) { result.textContent = "技能名必填"; result.classList.add("is-error"); return; }
      if (!body) { result.textContent = "正文必填"; result.classList.add("is-error"); return; }
      save.disabled = true;
      dataJSON("/api/v1/bots/capabilities", { upsert_skills: [{ name: skillName, body: body }] }, "PUT").then(function (res) {
        if (gen !== settingsGen) return;
        if (res.status >= 400) {
          save.disabled = false;
          result.textContent = mbotErrMessage(res, "没有添加成功");
          result.classList.add("is-error");
          return;
        }
        renderSettings("capability");
      }).catch(function () {
        if (gen !== settingsGen) return;
        save.disabled = false;
        result.textContent = "网络不通，请再试一次";
        result.classList.add("is-error");
      });
    });
    var actions = document.createElement("div");
    actions.className = "settings-row";
    actions.appendChild(save);
    actions.appendChild(result);
    card.appendChild(actions);
    return card;
  }

  function loadUploadLimit(body, gen) {
    dataJSON("/api/v1/bots/upload-limit").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) return;
      var view = res.data || {};
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var title = document.createElement("div");
      title.className = "settings-card-title";
      title.textContent = "资料上传上限";
      card.appendChild(title);
      var input = document.createElement("input");
      input.type = "number";
      input.min = "1";
      var hard = typeof view.hard_max_mb === "number" ? view.hard_max_mb : 0;
      if (hard > 0) input.max = String(hard);
      input.value = typeof view.setting_max_mb === "number" && view.setting_max_mb > 0 ? view.setting_max_mb : (view.max_mb || "");
      var note = document.createElement("p");
      note.className = "capability-detail";
      note.textContent = hard > 0 ? "最大不超过 " + hard + " MB。" : "";
      card.appendChild(mbotSettingsField("单文件上限（MB）", input));
      if (hard > 0) card.appendChild(note);
      var save = document.createElement("button");
      save.type = "button";
      save.className = "primary";
      save.textContent = "保存";
      var result = document.createElement("span");
      result.className = "settings-save-result";
      save.addEventListener("click", function () {
        var value = parseInt(input.value, 10);
        if (!(value > 0) || (hard > 0 && value > hard)) {
          result.textContent = hard > 0 ? "要填 1 到 " + hard + " 之间的数字" : "要填一个大于 0 的数字";
          result.classList.add("is-error");
          return;
        }
        result.textContent = "";
        result.classList.remove("is-error");
        save.disabled = true;
        dataJSON("/api/v1/bots/upload-limit", { max_mb: value }, "PUT").then(function (put) {
          if (gen !== settingsGen) return;
          save.disabled = false;
          if (put.status >= 400) {
            result.textContent = mbotErrMessage(put, "没有保存成功");
            result.classList.add("is-error");
            return;
          }
          result.textContent = "已保存。";
        }).catch(function () {
          if (gen !== settingsGen) return;
          save.disabled = false;
          result.textContent = "网络不通，请再试一次";
          result.classList.add("is-error");
        });
      });
      var actions = document.createElement("div");
      actions.className = "settings-row";
      actions.appendChild(save);
      actions.appendChild(result);
      card.appendChild(actions);
      body.appendChild(card);
    }).catch(function () {});
  }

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
    if (current === "bots") {
      renderBotCards(body, gen);
      return;
    }
    if (current === "tasks") {
      renderTaskManagement(body, gen);
      return;
    }
    if (current === "memory") {
      renderMemoryManagement(body, gen);
      return;
    }
    if (current === "knowledge") {
      renderKnowledgeManagement(body, gen);
      return;
    }
    if (current === "schedule") {
      renderScheduleManagement(body, gen);
      return;
    }
    if (current === "credits") {
      // 机器人对话消耗的是「MaClaw 官方」额度；/api/v1/bots/credits 报的是
      // system-free 那一笔，不是官方钱包。两件事要说清，别让人对着 0 发懵。
      var creditsNote = document.createElement("p");
      creditsNote.textContent = "这里显示的是机器人免费额度（system-free），不是对话用的「MaClaw 官方」额度。官方额度用尽时，兑换额度、每日签到，或在「模型」页换用自己的模型服务。";
      body.appendChild(creditsNote);
      var creditsLinks = document.createElement("p");
      var redeemLink = document.createElement("a");
      redeemLink.href = "/get-credits/";
      redeemLink.target = "_blank";
      redeemLink.rel = "noopener";
      redeemLink.textContent = "打开兑换中心";
      redeemLink.className = "settings-inline-link";
      creditsLinks.appendChild(redeemLink);
      body.appendChild(creditsLinks);
      dataJSON("/api/v1/bots/credits").then(function (res) {
        if (gen !== settingsGen) return;
        renderSettingValue(body, res.data);
      }).catch(function () {
        if (gen !== settingsGen) return;
        body.appendChild(document.createTextNode("读不到这一页"));
      });
      return;
    }
    if (current === "profile") {
      // Cookie session can read /api/profile (same mbot_session as /api/v1/bots).
      dataJSON("/api/profile/status?scope=desktop-user").then(function (statusRes) {
        if (gen !== settingsGen) return;
        // dataJSON soft-returns 4xx/5xx bodies — do not treat a Hub fault
        // as "no profile synced yet".
        if (statusRes.status >= 400) {
          throw new Error("profile status " + statusRes.status);
        }
        var status = statusRes.data || {};
        if (!status.has_document) {
          body.textContent = "还没有从桌面同步过来的用户画像。";
          return;
        }
        return api("/api/profile?scope=desktop-user").then(function (res) {
          if (gen !== settingsGen) return;
          if (res.status === 401) {
            sessionExpired();
            throw new Error("session expired");
          }
          if (res.status === 404) {
            body.textContent = "还没有从桌面同步过来的用户画像。";
            return null;
          }
          if (res.status >= 400) {
            throw new Error("profile get " + res.status);
          }
          return res.json();
        }).then(function (doc) {
          if (gen !== settingsGen || !doc) return;
          var dims = doc.dimensions || {};
          var order = [
            "communication_style", "work_patterns", "delivery_preferences",
            "domain_expertise", "technical_level", "preferred_languages",
            "tool_preferences", "current_goals", "taboos", "collaboration_rhythm"
          ];
          var keys = Object.keys(dims).sort(function (a, b) {
            var ia = order.indexOf(a);
            var ib = order.indexOf(b);
            if (ia < 0) ia = order.length;
            if (ib < 0) ib = order.length;
            if (ia !== ib) return ia - ib;
            return a < b ? -1 : a > b ? 1 : 0;
          });
          var list = document.createElement("dl");
          list.className = "settings-profile";
          keys.forEach(function (name) {
            var dim = dims[name] || {};
            // Live values only (skip cleared_at / value_cleared_at) — same
            // tombstone rules as Hub inject / Mobile profileRowsFromDoc.
            var live = typeof mbotProfileDimLiveValues === "function"
              ? mbotProfileDimLiveValues(dim, name)
              : [];
            var value = live.join("、");
            if (!value) return;
            var dt = document.createElement("dt");
            dt.textContent = mbotFieldLabel(name);
            var dd = document.createElement("dd");
            dd.textContent = value;
            if (dim.user_confirmed) {
              var mark = document.createElement("span");
              mark.className = "settings-profile-confirmed";
              mark.textContent = "已确认";
              dd.appendChild(document.createTextNode(" "));
              dd.appendChild(mark);
            }
            list.appendChild(dt);
            list.appendChild(dd);
          });
          function appendProfileClearButton() {
            // Document exists (even with no readable dims) — allow DELETE so
            // an empty shell cannot stick around after desktop cleared values.
            var clear = document.createElement("button");
            clear.type = "button";
            clear.className = "danger";
            clear.textContent = "清空云端画像";
            clear.addEventListener("click", function () {
              if (!window.confirm("清空后各端助手将不再参考这份偏好，确定？")) return;
              clear.disabled = true;
              api("/api/profile?scope=desktop-user", { method: "DELETE" }).then(function (res) {
                if (gen !== settingsGen) return;
                if (res.status === 401) {
                  sessionExpired();
                  return;
                }
                if (res.status >= 400) {
                  clear.disabled = false;
                  clear.textContent = "清空失败，再试一次";
                  return;
                }
                invalidateProfileChips();
                body.textContent = "云端画像已清空。";
                renderThreadSuggestions();
              }).catch(function () {
                if (gen !== settingsGen) return;
                clear.disabled = false;
                clear.textContent = "清空失败，再试一次";
              });
            });
            body.appendChild(clear);
          }
          if (!list.children.length) {
            var emptyNote = document.createElement("p");
            emptyNote.textContent = "云端有画像文档，但还没有可读的维度。";
            body.appendChild(emptyNote);
            appendProfileClearButton();
            return;
          }
          var hint = document.createElement("p");
          hint.textContent = "这份画像由桌面端同步到 Hub，助手对话会参考其中的偏好与雷区。";
          body.appendChild(hint);
          body.appendChild(list);
          appendProfileClearButton();
        });
      }).catch(function () {
        if (gen !== settingsGen) return;
        body.textContent = "读不到用户画像（需要已登录的网页会话）。";
      });
      return;
    }
    if (current === "computer") {
      dataJSON("/api/v1/bots/desktop-node").then(function (res) {
        if (gen !== settingsGen) return;
        var rows = mbotSelectableComputers(res.data.items || res.data.nodes || res.data || []);
        if (!rows.length) {
          var none = document.createElement("p");
          none.textContent = "还没有可以选的电脑。";
          body.appendChild(none);
          return;
        }
        for (var i = 0; i < rows.length; i++) {
          var line = document.createElement("div");
          line.textContent = rows[i].name || rows[i].id || rows[i].server_id || "";
          body.appendChild(line);
        }
      }).catch(function () {
        if (gen !== settingsGen) return;
        body.textContent = "读不到这一页";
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
        dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network", { route: route.value.trim() }, "PUT").then(function (res) {
          if (gen !== settingsGen) return;
          var code = (res.data && res.data.code) || mbotNetworkFailure(res.status);
          result.textContent = mbotNetworkCopy(res.status, code);
          result.classList.toggle("is-error", res.status >= 400);
        });
      });
      body.appendChild(route);
      body.appendChild(save);
      body.appendChild(result);
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network").then(function (res) {
        if (gen !== settingsGen) return;
        if (res.data && res.data.route) route.value = res.data.route;
      }).catch(function () {});
      return;
    }
    if (current === "model") { renderModelSettings(body, gen); return; }
    if (current === "search") { renderSearchSettings(body, gen); return; }
    if (current === "permission") { renderControlModeSettings(body, gen); return; }
    if (current === "im") { renderIMSettings(body, gen); return; }
    if (current === "capability") { renderCapabilitySettings(body, gen); return; }
    var loads = {
      schedule: state.selected ? "/api/v1/bots/" + encodeURIComponent(state.selected) + "/schedules" : ""
    };
    if (!loads[current]) { body.textContent = title; return; }
    dataJSON(loads[current]).then(function (res) {
      if (gen !== settingsGen) return;
      renderSettingValue(body, res.data);
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.textContent = "读不到这一页";
    });
  }

  function loadBots() {
    dataJSON("/api/v1/bots").then(function (res) {
      state.bots = (res.data && (res.data.items || res.data.bots)) || [];
      state.desktopQuota = (res.data && res.data.desktop_quota) || null;
      renderBots();
      updateComputerButton();
    }).catch(function () {});
  }

  // ───────── 添加机器人 ─────────
  // POST /api/v1/bots 与图形界面同一条路：名称必填，备注可选，运行位置
  // 默认云端，选了节点就带 node_id。建完刷新列表并把新机器人选中。

  function openBotCreate() {
    var overlay = $("bot-create");
    overlay.classList.remove("hidden");
    $("bot-create-error").textContent = "";
    $("bot-create-name").value = "";
    $("bot-create-desc").value = "";
    // 外观默认给一个没被占用的颜色和图形界面建 bot 的默认形状。
    var look = botLookPicker(mbotSuggestBotColor(state.bots), "circle");
    $("bot-create-look").textContent = "";
    $("bot-create-look").appendChild(look.el);
    state.createLook = look;
    updateBotCreateQuota();
    loadBotCreateComputers();
    focusFirst(overlay, ["input", "select", "button"]);
  }

  function closeBotCreate() {
    $("bot-create").classList.add("hidden");
    restoreFocus();
  }

  function updateBotCreateQuota() {
    var note = $("bot-create-quota");
    note.classList.add("hidden");
    note.textContent = "";
    var quota = state.desktopQuota || {};
    var limit = typeof quota.limit === "number" ? quota.limit : 0;
    var used = typeof quota.used === "number" ? quota.used : 0;
    if (limit > 0) {
      note.textContent = "云端电脑额度：已用 " + used + " / " + limit + "。";
      note.classList.remove("hidden");
    }
  }

  function loadBotCreateComputers() {
    var select = $("bot-create-node");
    select.textContent = "";
    var cloud = document.createElement("option");
    cloud.value = "";
    cloud.textContent = "云端";
    select.appendChild(cloud);
    dataJSON("/api/v1/bots/desktop-node").then(function (res) {
      var rows = mbotSelectableComputers((res.data && (res.data.items || res.data.nodes)) || res.data || []);
      for (var i = 0; i < rows.length; i++) {
        var row = rows[i];
        if (!row || !row.id) continue;
        var option = document.createElement("option");
        option.value = row.id;
        option.textContent = row.name || row.server_id || row.id;
        select.appendChild(option);
      }
    }).catch(function () {});
  }

  function openBotCreateFromSettings() {
    $("settings").classList.add("hidden");
    state.lastFocus = null;
    openBotCreate();
  }

  $("add-bot").addEventListener("click", function () {
    state.lastFocus = $("add-bot");
    openBotCreate();
  });
  $("bot-create-close").addEventListener("click", closeBotCreate);
  $("bot-create-form").addEventListener("submit", function (event) {
    event.preventDefault();
    var error = $("bot-create-error");
    var name = $("bot-create-name").value.trim();
    if (!name) { error.textContent = "先给机器人起个名字。"; return; }
    var look = state.createLook || { color: function () { return ""; }, shape: function () { return ""; } };
    var body = {
      name: name,
      description: $("bot-create-desc").value.trim(),
      desktop: true,
      color: look.color(),
      shape: look.shape()
    };
    var nodeId = $("bot-create-node").value;
    if (nodeId) body.node_id = nodeId;
    var submit = $("bot-create-submit");
    submit.disabled = true;
    error.textContent = "";
    dataJSON("/api/v1/bots", body, "POST").then(function (res) {
      if (res.status >= 400) {
        submit.disabled = false;
        error.textContent = mbotErrMessage(res, "没有创建成功");
        return;
      }
      var created = res.data || {};
      closeBotCreate();
      dataJSON("/api/v1/bots").then(function (list) {
        state.bots = (list.data && (list.data.items || list.data.bots)) || [];
        state.desktopQuota = (list.data && list.data.desktop_quota) || null;
        renderBots();
        updateComputerButton();
        if (created.id) selectBot(created.id);
      }).catch(function () {
        loadBots();
      });
    }).catch(function () {
      submit.disabled = false;
      error.textContent = "网络不通，请再试一次";
    });
  });

  $("open-settings").addEventListener("click", function () {
    state.lastFocus = $("open-settings");
    $("settings").classList.remove("hidden");
    renderSettings("account");
    focusFirst($("settings"), [".settings-item", "button"]);
  });
  $("settings-close").addEventListener("click", function () {
    $("settings").classList.add("hidden");
    restoreFocus();
  });

  function enterApp() {
    state.expired = false;
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    $("login").classList.add("hidden");
    $("app").classList.remove("hidden");
    applyLayout();
    // Fresh session → fresh chips (also covers account switch without reload).
    invalidateProfileChips();
    ensureProfileChips();
    loadBots();
    pollOverview();
  }

  window.addEventListener("resize", applyLayout);
  // A shared link may pin the workspace (card_store/get-credits use the same
  // parameter). The pin is honored silently; the page never names it.
  var urlTenant = mbotQueryParam(window.location.href, "tenant_id");
  if (urlTenant) {
    state.tenantId = urlTenant;
    state.tenantExplicit = true;
  }
  $("room-text").placeholder = mbotRoomComposerPlaceholder();
  bindEnterToSend($("room-text"), $("room-composer"));
  syncRoomHead();
  // Normalize the login stage explicitly: the static classes carry the first
  // paint, and the session answer may be held for a while.
  showLogin("contact");
  var sessionGen = loginGen;
  api("/api/mbot/session").then(function (res) {
    if (sessionGen !== loginGen) return;
    if (res.status === 401) { showLogin("contact"); return; }
    if (!res.ok) { showLogin("contact"); return; }
    if (res.json) {
      res.json().then(function (data) {
        if (data && data.user_id) state.userID = data.user_id;
      }).catch(function () {});
    }
    enterApp();
  }).catch(function () {
    if (sessionGen !== loginGen) return;
    showLogin("contact");
  });
})();
