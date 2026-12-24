// SYS-04/SYS-06 core coordinator: shared state, API helpers, unified SSE/BroadcastChannel
// transport lifecycle, domain module wiring, and session bootstrap.
(function () {
  var state = {
    step: "contact",
    tenantId: "",
    tenantExplicit: false,
    lastContact: "",
    contact: "",
    kind: "email",
    userID: "",
    bots: [],
    desktopQuota: null,
    createLook: null,
    selected: "",
    after: 0,
    seen: {},
    overview: {},
    overviewHead: 0,
    seenSeq: {},
    overviewAbort: null,
    overviewTimer: 0,
    conversationTimer: 0,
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
    pictureRetries: {},
    pictureRetryTimer: 0,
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
    bubbles: {},
    botRows: {},
    botOrder: "",
    filter: "",
    expired: false,
    offline: false,
    shortcutsOpen: false,
    loginBusy: false,
    loginGen: 0,
    lastFocus: null,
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
  function hiddenFor() {
    if (!document.hidden) return 0;
    if (!state.hiddenAt) state.hiddenAt = Date.now();
    return Date.now() - state.hiddenAt;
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

  var transport = (typeof window.createMbotTransport === "function") ? window.createMbotTransport() : null;

  function transportActive() {
    if (!transport || typeof window.EventSource !== "function") return false;
    var st = transport.getState();
    return !!(st && st.running && !st.usingFallback);
  }

  function syncTransport() {
    if (!transport) return;
    transport.configure({
      botId: mbotIsCollabBotId(state.selected) ? "" : (state.selected || ""),
      after: state.after || 0,
      overviewAfter: state.overviewHead || 0,
      roomId: state.roomsOpen ? (state.roomId || "") : "",
      includeRuns: !!state.selected,
      includeFeatures: !!state.selected,
      shouldPoll: !state.expired && mbotShouldPoll(hiddenFor())
    });
  }

  function stopFallbackTimers() {
    window.clearTimeout(state.conversationTimer);
    window.clearTimeout(state.overviewTimer);
    window.clearTimeout(state.runsTimer);
    window.clearTimeout(state.roomTimer);
    window.clearTimeout(state.featureTimer);
  }

  function startFallbackPolling() {
    if (state.expired) return;
    if (app.pollOverview) app.pollOverview();
    if (state.selected) {
      if (app.pollConversation) app.pollConversation();
      if (app.pollRuns) app.pollRuns();
      if (app.startFeatureCadence) app.startFeatureCadence();
    }
    if (state.roomsOpen && state.roomId && app.pollRoom) app.pollRoom();
  }

  function sessionExpired() {
    if (state.expired) return;
    state.expired = true;
    if (transport) transport.stop();
    stopFallbackTimers();
    window.clearTimeout(state.frameTimer);
    if (app.stopControlHeartbeat) app.stopControlHeartbeat();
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
    if (app.stopPicture) app.stopPicture();
    if (app.invalidateProfileChips) app.invalidateProfileChips();
    $("app").classList.add("hidden");
    if (app.showLogin) app.showLogin("contact");
    if (app.loginError) app.loginError({ message: "登录已过期，请重新登录" });
  }

  var app = {
    state: state,
    $: $,
    api: api,
    json: json,
    dataJSON: dataJSON,
    sessionExpired: sessionExpired,
    pageFocused: pageFocused,
    focusFirst: focusFirst,
    restoreFocus: restoreFocus,
    hiddenFor: hiddenFor,
    transportActive: transportActive,
    syncTransport: syncTransport
  };

  function enterApp() {
    state.expired = false;
    if (state.resendTimer) {
      window.clearInterval(state.resendTimer);
      state.resendTimer = 0;
    }
    $("login").classList.add("hidden");
    $("app").classList.remove("hidden");
    app.applyLayout();
    app.invalidateProfileChips();
    app.ensureProfileChips();
    app.loadBots();
    if (app.loadSidebarCredits) app.loadSidebarCredits();
    if (transport && typeof window.EventSource === "function") {
      syncTransport();
      transport.start();
    } else {
      app.pollOverview();
    }
  }
  app.enterApp = enterApp;

  // Initialize registered domain modules in dependency order.
  var registry = window.__mbotModules || {};
  var order = ["auth", "chat", "computer", "rooms", "settings", "collab"];
  for (var mi = 0; mi < order.length; mi++) {
    if (typeof registry[order[mi]] === "function") {
      registry[order[mi]](app);
    }
  }

  // Bind unified SSE / BroadcastChannel transport events to domain handlers.
  if (transport) {
    transport.on("conversation", function (data) {
      if (data && data.bot_id && app.applyConversationPage) {
        app.applyConversationPage(data.bot_id, data);
      }
    });
    transport.on("overview", function (data) {
      if (app.applyOverviewPage) app.applyOverviewPage(data);
    });
    transport.on("runs", function (data) {
      if (data && data.bot_id && app.applyRunsPayload) {
        app.applyRunsPayload(data.bot_id, data);
      }
    });
    transport.on("room", function (data) {
      if (data && data.room_id && app.applyRoomPayload) {
        app.applyRoomPayload(data.room_id, data);
      }
    });
    transport.on("features", function (data) {
      if (app.applyFeaturesPayload) app.applyFeaturesPayload(data, true);
    });
    transport.on("status", function (st) {
      if (st && app.showOffline) app.showOffline(!st.online);
    });
    transport.on("mode", function (info) {
      if (!info) return;
      if (info.mode === "fallback") {
        startFallbackPolling();
      } else if (info.mode === "sse" || info.mode === "follower") {
        stopFallbackTimers();
      }
    });
    window.addEventListener("beforeunload", function () {
      transport.stop();
    });
  }

  // ── 主题切换（跟随系统 / 浅色 / 深色） ──
  function readStorage(key) {
    try { return window.localStorage ? window.localStorage.getItem(key) : ""; } catch (e) { return ""; }
  }
  function writeStorage(key, val) {
    try { if (window.localStorage) { if (val) window.localStorage.setItem(key, val); else window.localStorage.removeItem(key); } } catch (e) {}
  }
  function applyTheme(mode) {
    var rootEl = document.documentElement;
    if (rootEl && rootEl.dataset) {
      if (mode === "light" || mode === "dark") rootEl.dataset.theme = mode;
      else delete rootEl.dataset.theme;
    }
    var btn = $("theme-toggle");
    if (btn) {
      var label = mode === "dark" ? "深色模式（点击跟随系统）" : (mode === "light" ? "浅色模式（点击切换深色）" : "跟随系统外观（点击切换浅色）");
      btn.title = label;
      btn.setAttribute("aria-label", label);
      btn.dataset.mode = mode || "system";
      var svg = mode === "dark"
        ? '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>'
        : (mode === "light"
          ? '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>'
          : '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 3v18"/><path d="M12 3a9 9 0 0 1 0 18z" fill="currentColor"/></svg>');
      btn.innerHTML = svg;
    }
  }
  var savedTheme = readStorage("mbot_theme");
  applyTheme(savedTheme === "light" || savedTheme === "dark" ? savedTheme : "");
  var themeToggleBtn = $("theme-toggle");
  if (themeToggleBtn) {
    themeToggleBtn.addEventListener("click", function () {
      var cur = themeToggleBtn.dataset.mode || "system";
      var next = cur === "system" ? "light" : (cur === "light" ? "dark" : "");
      writeStorage("mbot_theme", next);
      applyTheme(next);
    });
  }

  // ── 侧栏与右侧工作面板拖拽调宽 ──
  function bindPaneResize(handleId, cssVar, storageKey, minPx, maxPx, invert) {
    var handle = $(handleId);
    var shell = $("app");
    if (!handle || !shell || !shell.style) return;
    var saved = parseInt(readStorage(storageKey), 10);
    if (saved >= minPx && saved <= maxPx) shell.style.setProperty(cssVar, saved + "px");
    handle.addEventListener("pointerdown", function (e) {
      if (mbotLayoutMode(window.innerWidth) !== "wide") return;
      if (e && e.preventDefault) e.preventDefault();
      var startX = e.clientX || 0;
      var computed = (typeof window.getComputedStyle === "function") ? parseInt(window.getComputedStyle(shell).getPropertyValue(cssVar), 10) : 0;
      var startW = (computed >= minPx && computed <= maxPx) ? computed : (invert ? 440 : 284);
      handle.classList.add("is-dragging");
      function onMove(ev) {
        var dx = (ev.clientX || 0) - startX;
        var nextW = Math.round(Math.max(minPx, Math.min(maxPx, startW + (invert ? -dx : dx))));
        shell.style.setProperty(cssVar, nextW + "px");
      }
      function onUp() {
        handle.classList.remove("is-dragging");
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        var finalW = parseInt(shell.style.getPropertyValue(cssVar), 10);
        if (finalW >= minPx && finalW <= maxPx) writeStorage(storageKey, String(finalW));
      }
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
    });
  }
  bindPaneResize("list-resize", "--list-width", "mbot_list_w", 236, 420, false);
  bindPaneResize("computer-resize", "--computer-width", "mbot_computer_w", 340, 620, true);

  document.addEventListener("keydown", function (e) {
    if (!e || e.key !== "Escape") return;
    var lb = $("artifact-lightbox");
    if (lb && !lb.classList.contains("hidden")) {
      if (app.closeArtifactLightbox) app.closeArtifactLightbox();
      e.mbotHandled = true;
      return;
    }
    var rowMenu = $("bot-row-menu");
    if (rowMenu && !rowMenu.classList.contains("hidden")) {
      if (app.closeBotRowMenu) app.closeBotRowMenu();
      e.mbotHandled = true;
      return;
    }
    if (app.closeChatSearch && app.closeChatSearch()) {
      e.mbotHandled = true;
    }
  });

  // ---------- 全局轻量 Toast 提示 ----------
  function showToast(message, tone) {
    var stack = $("toast-stack");
    if (!stack || !message) return;
    var item = document.createElement("div");
    item.className = "toast-item" + (tone === "ok" ? " is-ok" : tone === "error" ? " is-error" : "");
    item.textContent = String(message);
    stack.appendChild(item);
    window.setTimeout(function () {
      if (item.classList) item.classList.add("is-leaving");
      window.setTimeout(function () {
        if (item.parentNode && item.parentNode.removeChild) item.parentNode.removeChild(item);
      }, 220);
    }, 2400);
  }
  app.toast = showToast;

  // ---------- 后台回复提示音开关（Web Audio 轻量提示音） ----------
  var SOUND_KEY = "mbot_notify_sound";
  function isNotifySoundOn() {
    try { return typeof localStorage !== "undefined" && localStorage.getItem(SOUND_KEY) === "1"; }
    catch (e) { return false; }
  }
  function playNotifyChime(force) {
    if (!force && !isNotifySoundOn()) return;
    try {
      var Ctx = (typeof window !== "undefined") && (window.AudioContext || window.webkitAudioContext);
      if (!Ctx) return;
      var ctx = new Ctx();
      var now = ctx.currentTime;
      var notes = [659.25, 880];
      for (var n = 0; n < notes.length; n++) {
        var osc = ctx.createOscillator();
        var gain = ctx.createGain();
        osc.type = "sine";
        osc.frequency.setValueAtTime(notes[n], now + n * 0.11);
        gain.gain.setValueAtTime(0.0001, now + n * 0.11);
        gain.gain.exponentialRampToValueAtTime(0.06, now + n * 0.11 + 0.02);
        gain.gain.exponentialRampToValueAtTime(0.0001, now + n * 0.11 + 0.18);
        osc.connect(gain);
        gain.connect(ctx.destination);
        osc.start(now + n * 0.11);
        osc.stop(now + n * 0.11 + 0.2);
      }
    } catch (e) {}
  }
  app.playNotifyChime = playNotifyChime;
  function syncSoundButton() {
    var btn = $("sound-toggle");
    if (!btn) return;
    var on = isNotifySoundOn();
    btn.classList.toggle("is-on", on);
    btn.title = on ? "回复提示音：已开启（点击关闭）" : "回复提示音：已关闭（点击开启）";
    btn.setAttribute("aria-pressed", on ? "true" : "false");
  }
  syncSoundButton();
  var soundBtn = $("sound-toggle");
  if (soundBtn) {
    soundBtn.addEventListener("click", function () {
      var next = !isNotifySoundOn();
      try { if (typeof localStorage !== "undefined") localStorage.setItem(SOUND_KEY, next ? "1" : "0"); } catch (e) {}
      syncSoundButton();
      if (next) playNotifyChime(true);
      showToast(next ? "已开启回复提示音" : "已关闭回复提示音", "info");
    });
  }

  // ---------- 全局快捷键：Ctrl/Cmd + F 打开对话内搜索 ----------
  document.addEventListener("keydown", function (e) {
    if (!e) return;
    if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && String(e.key || "").toLowerCase() === "f") {
      if (!state.selected) return;
      var overlays = ["settings", "rooms", "bot-create", "notifications", "collab-picker", "shortcuts", "artifact-lightbox"];
      for (var oi = 0; oi < overlays.length; oi++) {
        var ov = $(overlays[oi]);
        if (ov && !ov.classList.contains("hidden")) return;
      }
      if (e.preventDefault) e.preventDefault();
      if (app.openChatSearch) app.openChatSearch();
    }
  });

  window.addEventListener("resize", app.applyLayout);
  var urlTenant = app.mbotQueryParam(window.location.href, "tenant_id");
  if (urlTenant) {
    state.tenantId = urlTenant;
    state.tenantExplicit = true;
  }
  $("room-text").placeholder = mbotRoomComposerPlaceholder();
  app.bindEnterToSend($("room-text"), $("room-composer"));
  app.syncRoomHead();
  app.showLogin("contact");
  var sessionGen = state.loginGen;
  api("/api/mbot/session").then(function (res) {
    if (sessionGen !== state.loginGen) return;
    if (res.status === 401) { app.showLogin("contact"); return; }
    if (!res.ok) { app.showLogin("contact"); return; }
    if (res.json) {
      res.json().then(function (data) {
        if (data && data.user_id) state.userID = data.user_id;
      }).catch(function () {});
    }
    enterApp();
  }).catch(function () {
    if (sessionGen !== state.loginGen) return;
    app.showLogin("contact");
  });
})();
