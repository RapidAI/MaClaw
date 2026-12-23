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
      botId: state.selected || "",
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
  var order = ["auth", "chat", "computer", "rooms", "settings"];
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
