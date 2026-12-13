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
    lastFocus: null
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
      showLogin("code");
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
  function attachH264(canvas, socket, botId) {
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
      if (event.data instanceof ArrayBuffer) { onVideo(event.data); return; }
      if (typeof event.data !== "string") return;
      var message;
      try { message = JSON.parse(event.data); } catch (err) { return; }
      if (message && typeof message === "object") onControl(message);
    };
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
    return resetDecoder;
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
      state.h264Close = attachH264(canvas, socket, bot.id);
    }).catch(function () {
      if (gen !== pictureGen || !state.computerOpen || state.selected !== bot.id) return;
      setStageStatusCopy("");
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
    $("computer").dataset.fullscreen = state.expanded ? "1" : "";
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
    if (state.runsAbort) { state.runsAbort.abort(); state.runsAbort = null; }
    var controller = new AbortController();
    state.runsAbort = controller;
    var botId = bot.id;
    var read = mbotPanelRead(botId, "runs");
    api(read.url, { method: read.method, signal: controller.signal }).then(function (res) {
      if (state.selected !== botId || state.expired) return null;
      if (!res.ok) return null;
      return res.json().then(function (data) {
        if (state.selected !== botId || state.expired) return null;
        state.runsByBot[botId] = (data && data.items) || [];
        state.runsFailures = 0;
        renderChatStatus();
        if (state.computerTab === "tasks" && state.computerOpen) renderTasksPanel();
        return null;
      });
    }).catch(function () {
      if (state.selected !== botId) return;
      state.runsFailures++;
    }).then(function () {
      if (state.selected !== botId || state.expired) return;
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
    $("composer-text").placeholder = name ? "有什么想交给 " + name + "？" : "发一条消息";
    renderChatStatus();
  }

  function renderTasksPanel() {
    var bot = selectedBot();
    var host = $("panel-tasks");
    if (!bot) { host.textContent = ""; return; }
    var runs = state.runsByBot[bot.id] || [];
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
    updateComputerBar();
  }

  function computerRunRow(bot, run) {
    var row = document.createElement("div");
    row.className = "computer-run";
    row.dataset.runId = run.run_id || "";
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
    if (step) {
      var line = document.createElement("p");
      line.textContent = step;
      main.appendChild(line);
    }
    if (run.commitment_pending_ask && run.commitment_pending_ask.options && run.commitment_pending_ask.options.length) {
      var ask = document.createElement("div");
      ask.className = "run-ask";
      var question = document.createElement("p");
      question.textContent = run.commitment_pending_ask.question || "在等你的答复：";
      ask.appendChild(question);
      var options = run.commitment_pending_ask.options;
      for (var oi = 0; oi < options.length && oi < 4; oi++) {
        (function (option) {
          var pick = document.createElement("button");
          pick.type = "button";
          pick.className = "tool-btn";
          pick.textContent = option;
          pick.addEventListener("click", function () { sendText(option); });
          ask.appendChild(pick);
        })(options[oi]);
      }
      main.appendChild(ask);
    }
    row.appendChild(main);
    var actions = document.createElement("div");
    actions.className = "run-actions";
    var pause = mbotRunAction(bot.id, run.run_id, run.paused ? "resume" : "pause");
    var toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "tool-btn";
    toggle.textContent = run.paused ? "继续" : "暂停";
    toggle.addEventListener("click", function () {
      json(pause.url, pause.body, pause.method).then(function () { pollRuns(); }, function () {});
    });
    actions.appendChild(toggle);
    var stop = document.createElement("button");
    stop.type = "button";
    stop.className = "tool-btn";
    stop.textContent = "停止";
    stop.addEventListener("click", function () {
      var cancel = mbotRunAction(bot.id, run.run_id, "cancel");
      json(cancel.url, cancel.body, cancel.method).then(function () { pollRuns(); }, function () {});
    });
    actions.appendChild(stop);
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
  function renderSettingValue(host, data) {
    host.textContent = "";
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
    var details = document.createElement("details");
    details.className = "tech";
    var summary = document.createElement("summary");
    summary.textContent = "技术详情";
    details.appendChild(summary);
    var pre = document.createElement("pre");
    try { pre.textContent = JSON.stringify(data, null, 2); } catch (err) { pre.textContent = String(data); }
    details.appendChild(pre);
    host.appendChild(details);
  }

  // The robot page is a list of the person's robots: name it, note it, make
  // it the main one, take it away.
  function renderBotCards(host, gen) {
    dataJSON("/api/v1/bots").then(function (res) {
      if (gen !== settingsGen) return;
      var bots = (res.data && (res.data.items || res.data.bots)) || [];
      host.textContent = "";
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
    save.addEventListener("click", function () {
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id), { name: name.value.trim(), description: desc.value.trim() }, "PATCH").then(function (res) {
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
    var msg = res && res.data && (res.data.message || res.data.error);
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
      dataJSON("/api/v1/bots/credits").then(function (res) {
        if (gen !== settingsGen) return;
        renderSettingValue(body, res.data);
      }).catch(function () {
        if (gen !== settingsGen) return;
        body.textContent = "读不到这一页";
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
    var loads = {
      model: "/api/v1/bots/llm",
      capability: "/api/v1/bots/capabilities",
      permission: "/api/v1/bots/control-mode",
      search: "/api/v1/bots/search-engines",
      im: "/api/v1/bots/im-settings",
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
      renderBots();
      updateComputerButton();
    }).catch(function () {});
  }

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
