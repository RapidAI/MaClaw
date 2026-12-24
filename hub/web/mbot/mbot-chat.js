// SYS-06 domain module: bot list, chat thread, markdown & composer.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.chat = function (app) {
    var state = app.state;
    var $ = app.$;
    var api = app.api;
    var json = app.json;
    var dataJSON = app.dataJSON;
    var sessionExpired = app.sessionExpired;
    var pageFocused = app.pageFocused;
    var focusFirst = app.focusFirst;
    var restoreFocus = app.restoreFocus;
    var hiddenFor = app.hiddenFor;

  function applyLayout() {
    var mode = mbotLayoutMode(window.innerWidth);
    var shell = $("app");
    shell.dataset.layout = mode;
    if (mode === "phone" && state.layout !== "phone") {
      state.listOpen = false;
      var shutComputer = state.computerOpen;
      state.computerOpen = false;
      if (shutComputer) app.stopPicture();
      if (state.expanded) app.toggleComputerExpand();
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

  function copyPlainText(text, btn) {
    var val = String(text || "");
    if (!val) return;
    var done = function () {
      if (!btn) return;
      var prev = btn.textContent;
      btn.textContent = "已复制";
      btn.classList.add("is-copied");
      window.setTimeout(function () {
        btn.textContent = prev;
        btn.classList.remove("is-copied");
      }, 1500);
    };
    if (typeof navigator !== "undefined" && navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      navigator.clipboard.writeText(val).then(done, function () {});
      return;
    }
    try {
      var ta = document.createElement("textarea");
      ta.value = val;
      if (ta.style) { ta.style.position = "fixed"; ta.style.opacity = "0"; }
      if (document.body && document.body.appendChild) {
        document.body.appendChild(ta);
        if (typeof ta.select === "function") ta.select();
        if (typeof document.execCommand === "function") document.execCommand("copy");
        document.body.removeChild(ta);
        done();
      }
    } catch (e) {}
  }

  var activeBotMenuId = "";
  function closeBotRowMenu() {
    activeBotMenuId = "";
    var menu = $("bot-row-menu");
    if (menu) {
      menu.classList.add("hidden");
      menu.textContent = "";
    }
  }
  var PIN_STORAGE_KEY = "mbot_pinned_bots";
  function loadPinnedBots() {
    try {
      if (typeof localStorage === "undefined") return [];
      var raw = localStorage.getItem(PIN_STORAGE_KEY);
      var arr = raw ? JSON.parse(raw) : [];
      return Array.isArray(arr) ? arr : [];
    } catch (e) {
      return [];
    }
  }
  function savePinnedBots(list) {
    try {
      if (typeof localStorage !== "undefined") localStorage.setItem(PIN_STORAGE_KEY, JSON.stringify(list));
    } catch (e) {}
  }
  function isBotPinned(id) {
    return loadPinnedBots().indexOf(String(id || "")) >= 0;
  }
  function togglePinBot(id) {
    var key = String(id || "");
    if (!key) return;
    var list = loadPinnedBots();
    var idx = list.indexOf(key);
    var pinnedNow = false;
    if (idx >= 0) {
      list.splice(idx, 1);
    } else {
      list.unshift(key);
      pinnedNow = true;
    }
    savePinnedBots(list);
    renderBots();
    if (app.toast) app.toast(pinnedNow ? "已置顶机器人" : "已取消置顶", "info");
  }

  function openBotRowMenu(bot, anchor) {
    var menu = $("bot-row-menu");
    if (!menu || !bot || mbotIsCollabBotId(bot.id)) return;
    if (activeBotMenuId === bot.id && !menu.classList.contains("hidden")) {
      closeBotRowMenu();
      return;
    }
    activeBotMenuId = bot.id;
    menu.textContent = "";
    var pinned = isBotPinned(bot.id);
    var items = [
      { label: pinned ? "取消置顶" : "置顶机器人", run: function () { togglePinBot(bot.id); } },
      { label: "编辑与外观", run: function () { selectBot(bot.id); if (app.openSettingsPage) app.openSettingsPage("bots"); } },
      { label: "对话风格", run: function () { selectBot(bot.id); if (app.openSettingsPage) app.openSettingsPage("style"); } }
    ];
    if (!bot.primary) {
      items.push({
        label: "设为主机器人",
        run: function () {
          dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/primary", {}, "POST").then(function () {
            if (app.loadBots) app.loadBots();
          }).catch(function () {});
        }
      });
    }
    items.push(
      { label: "记忆与人设", run: function () { selectBot(bot.id); if (app.openSettingsPage) app.openSettingsPage("memory"); } },
      { label: "定时任务", run: function () { selectBot(bot.id); if (app.openSettingsPage) app.openSettingsPage("schedule"); } },
      { label: "网络设置", run: function () { selectBot(bot.id); if (app.openSettingsPage) app.openSettingsPage("network"); } },
      {
        label: "删除机器人",
        danger: true,
        run: function () {
          if (app.mbotConfirm && !app.mbotConfirm("确认删除机器人「" + (bot.name || bot.id) + "」？此操作不可撤销。")) return;
          dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id), {}, "DELETE").then(function () {
            if (app.loadBots) app.loadBots();
          }).catch(function () {});
        }
      }
    );
    for (var i = 0; i < items.length; i++) {
      (function (item) {
        var btn = document.createElement("button");
        btn.type = "button";
        btn.className = "bot-row-menu-item" + (item.danger ? " is-danger" : "");
        btn.setAttribute("role", "menuitem");
        btn.textContent = item.label;
        btn.addEventListener("click", function (e) {
          if (e && e.stopPropagation) e.stopPropagation();
          closeBotRowMenu();
          item.run();
        });
        menu.appendChild(btn);
      })(items[i]);
    }
    menu.classList.remove("hidden");
    if (anchor && typeof anchor.getBoundingClientRect === "function" && menu.style) {
      var rect = anchor.getBoundingClientRect();
      var menuW = 168;
      var menuH = items.length * 34 + 16;
      var left = Math.min(Math.max(8, rect.right - menuW), (window.innerWidth || 1200) - menuW - 8);
      var top = rect.bottom + 4;
      if (top + menuH > (window.innerHeight || 800) - 8) top = Math.max(8, rect.top - menuH - 4);
      menu.style.left = Math.round(left) + "px";
      menu.style.top = Math.round(top) + "px";
    }
  }
  document.addEventListener("click", function (e) {
    if (!activeBotMenuId) return;
    var menu = $("bot-row-menu");
    if (!menu || menu.classList.contains("hidden")) return;
    if (e && e.target && typeof e.target.closest === "function" && (e.target.closest("#bot-row-menu") || e.target.closest(".bot-row-more"))) return;
    closeBotRowMenu();
  });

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
    if (!mbotIsCollabBotId(bot.id)) {
      var more = document.createElement("span");
      more.className = "bot-row-more";
      more.setAttribute("role", "button");
      more.setAttribute("aria-label", "更多操作");
      more.title = "更多操作";
      more.innerHTML = '<svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"/><circle cx="12" cy="12" r="1.8"/><circle cx="19" cy="12" r="1.8"/></svg>';
      more.addEventListener("click", function (e) {
        if (e && e.stopPropagation) e.stopPropagation();
        if (e && e.preventDefault) e.preventDefault();
        var liveBot = null;
        for (var bi = 0; bi < state.bots.length; bi++) if (state.bots[bi].id === bot.id) { liveBot = state.bots[bi]; break; }
        openBotRowMenu(liveBot || bot, more);
      });
      button.appendChild(more);
    }
    button.addEventListener("click", function () { closeBotRowMenu(); selectBot(bot.id); });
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
    var baseSorted = mbotSortBots(state.bots, document.documentElement.lang);
    var pinnedIds = loadPinnedBots();
    var pinnedList = [];
    var otherList = [];
    for (var s = 0; s < baseSorted.length; s++) {
      if (pinnedIds.indexOf(String(baseSorted[s].id || "")) >= 0) pinnedList.push(baseSorted[s]);
      else otherList.push(baseSorted[s]);
    }
    var sorted = pinnedList.concat(otherList);
    var wanted = [];
    for (var i = 0; i < sorted.length; i++) {
      var bot = sorted[i];
      var rec = state.botRows[bot.id];
      if (!rec) {
        rec = createBotRow(bot);
        state.botRows[bot.id] = rec;
      }
      updateBotRow(rec, bot);
      rec.el.classList.toggle("is-pinned", pinnedIds.indexOf(String(bot.id || "")) >= 0);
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
    var countEl = $("bot-count");
    if (countEl) {
      var totalBots = sorted.length;
      countEl.textContent = String(totalBots);
      countEl.classList.toggle("hidden", totalBots <= 0);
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
    closeChatSearch();
    var bot = null;
    for (var i = 0; i < state.bots.length; i++) if (state.bots[i].id === id) bot = state.bots[i];
    state.selected = id;
    // 换机器人就放下旧画面的输入租约标记：新画面连上后租约由服务端重判。
    // 旧机器人的 hold 不再续期，20 秒内自然过期。
    delete state.leaseByBot[id];
    app.stopControlHeartbeat();
    // 打开一个机器人，就是把它最后一句看过了。
    markBotSeen(id);
    state.after = 0;
    resetThread();
    renderComposerMaterials();
    if (mbotLayoutMode(window.innerWidth) === "phone") state.listOpen = false;
    app.renderChatHead();
    app.renderComputerHead();
    renderBots();
    applyLayout();
    if (state.computerTab === "computer") app.openComputer();
    else app.refreshComputerTab();
    var collabBot = mbotIsCollabBotId(id);
    if (app.transportActive()) {
      app.syncTransport();
      // 协作会话不在 SSE 广播里，选中伪机器人时由直接轮询接管。
      if (collabBot) pollConversation();
    } else {
      app.refreshRooms();
      app.startFeatureCadence();
      pollConversation();
      if (!collabBot) app.pollRuns();
    }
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
          app.renderSettings("model");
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
    if (row.secretFill && row.secretFill.name) {
      var sf = rec.parts.secretFill;
      if (!sf || sf.dataset.secretName !== row.secretFill.name) {
        if (sf) sf.remove();
        sf = document.createElement("div");
        sf.className = "secret-fill-card";
        sf.dataset.secretName = row.secretFill.name;
        var sfHead = document.createElement("div");
        sfHead.className = "secret-fill-head";
        var secretUpper = String(row.secretFill.name || "").toUpperCase();
        var isPayPwd = secretUpper === "PAYMENT_PASSWORD" || secretUpper.indexOf("PAYMENT_PASSWORD_") === 0;
        var sfLabel = isPayPwd ? "支付密码" : row.secretFill.name;
        var sfTitle = document.createElement("strong");
        sfTitle.textContent = isPayPwd ? "安全输入 · 支付密码" : ("安全凭据填写 · " + row.secretFill.name);
        var sfHint = document.createElement("span");
        sfHint.className = "secret-fill-hint";
        sfHint.textContent = isPayPwd ? "密码将加密安全存储，不写入聊天记录" : "内容直接提交至云端环境，不写入聊天记录";
        sfHead.appendChild(sfTitle);
        sfHead.appendChild(sfHint);
        sf.appendChild(sfHead);

        var sfRow = document.createElement("div");
        sfRow.className = "secret-fill-row";
        var sfInput = document.createElement("input");
        sfInput.type = "password";
        sfInput.autocomplete = "off";
        sfInput.className = "secret-fill-input";
        sfInput.placeholder = isPayPwd ? "请输入支付密码…" : ("输入 " + row.secretFill.name + "…");
        var sfReveal = document.createElement("button");
        sfReveal.type = "button";
        sfReveal.className = "tool-btn";
        sfReveal.textContent = "显示";
        sfReveal.addEventListener("click", function () {
          var showing = sfInput.type === "text";
          sfInput.type = showing ? "password" : "text";
          sfReveal.textContent = showing ? "显示" : "隐藏";
        });
        var sfSubmit = document.createElement("button");
        sfSubmit.type = "button";
        sfSubmit.className = "primary secret-fill-submit";
        sfSubmit.textContent = "安全提交";
        var sfStatus = document.createElement("p");
        sfStatus.className = "secret-fill-status";

        function submitSecret() {
          var val = sfInput.value;
          if (!val) {
            sfStatus.textContent = "请输入凭据内容";
            sfStatus.classList.add("is-error");
            return;
          }
          var targetBotId = row.botId || state.selected;
          if (!targetBotId) return;
          sfSubmit.disabled = true;
          sfInput.disabled = true;
          sfStatus.textContent = "正在安全提交…";
          sfStatus.classList.remove("is-error");
          json("/api/v1/bots/" + encodeURIComponent(targetBotId) + "/secret-fill", {
            name: row.secretFill.name,
            value: val
          }, "POST").then(function (res) {
            if (!res || res.status >= 400) {
              sfSubmit.disabled = false;
              sfInput.disabled = false;
              var errText = (res && res.data && (res.data.message || res.data.error)) || "提交失败，请重试";
              sfStatus.textContent = errText;
              sfStatus.classList.add("is-error");
              return;
            }
            sfInput.value = "";
            sfRow.classList.add("hidden");
            sfStatus.textContent = "已安全提交「" + sfLabel + "」";
            sfStatus.classList.remove("is-error");
            sfStatus.classList.add("is-ok");
            row.secretFill = null;
            if (row.id) {
              var patch = mbotResolveAsk(targetBotId, row.id, "mbot");
              api(patch.url, { method: patch.method, headers: patch.headers, body: JSON.stringify(patch.body) }).catch(function () {});
            }
            if (isPayPwd && targetBotId === state.selected) {
              sendText("已完成支付密码安全提交");
            }
          }, function () {
            sfSubmit.disabled = false;
            sfInput.disabled = false;
            sfStatus.textContent = "网络异常，提交未成功";
            sfStatus.classList.add("is-error");
          });
        }
        sfSubmit.addEventListener("click", submitSecret);
        sfInput.addEventListener("keydown", function (e) {
          if (e && e.key === "Enter" && !e.isComposing && e.keyCode !== 229) {
            if (e.preventDefault) e.preventDefault();
            submitSecret();
          }
        });
        sfRow.appendChild(sfInput);
        sfRow.appendChild(sfReveal);
        sfRow.appendChild(sfSubmit);
        sf.appendChild(sfRow);
        sf.appendChild(sfStatus);
        rec.card.appendChild(sf);
        rec.parts.secretFill = sf;
      } else if (sf.parentNode !== rec.card) {
        rec.card.appendChild(sf);
      }
    } else {
      dropPart(rec, "secretFill");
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
          app.openComputer();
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
        var preWrap = document.createElement("div");
        preWrap.className = "md-pre-wrap";
        var preHead = document.createElement("div");
        preHead.className = "md-pre-head";
        var preLang = document.createElement("span");
        preLang.className = "md-pre-lang";
        preLang.textContent = block.lang || "code";
        var preCopy = document.createElement("button");
        preCopy.type = "button";
        preCopy.className = "md-pre-copy";
        preCopy.textContent = "复制";
        (function (raw, btn) {
          btn.addEventListener("click", function () { copyPlainText(raw, btn); });
        })(block.text, preCopy);
        preHead.appendChild(preLang);
        preHead.appendChild(preCopy);
        var pre = document.createElement("pre");
        pre.className = "md-pre";
        var code = document.createElement("code");
        code.textContent = block.text;
        pre.appendChild(code);
        preWrap.appendChild(preHead);
        preWrap.appendChild(pre);
        host.appendChild(preWrap);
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

  // 消息下面那排操作：所有正常消息支持复制；本人的消息另带编辑、撤回。
  function renderMessageTools(rec, row) {
    var canEdit = mbotCanEdit(row) && !rec.failed;
    var canCopy = !!(row && !row.retracted && !rec.failed && String(row.text || "").trim());
    if (!canEdit && !canCopy) {
      dropPart(rec, "actions");
      dropPart(rec, "menu");
      dropPart(rec, "editor");
      rec.menuOpen = false;
      rec.editing = false;
      return;
    }
    var actions = rec.parts.actions;
    if (!actions) {
      actions = document.createElement("div");
      actions.className = "msg-actions";
      rec.el.appendChild(actions);
      rec.parts.actions = actions;
    }
    if (canCopy && !rec.parts.copyBtn) {
      var copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "msg-copy";
      copyBtn.textContent = "复制";
      copyBtn.setAttribute("aria-label", "复制这条消息");
      copyBtn.addEventListener("click", function () {
        copyPlainText(rec.row && rec.row.text ? rec.row.text : "", copyBtn);
      });
      actions.appendChild(copyBtn);
      rec.parts.copyBtn = copyBtn;
    } else if (!canCopy && rec.parts.copyBtn) {
      if (rec.parts.copyBtn.parentNode) rec.parts.copyBtn.parentNode.removeChild(rec.parts.copyBtn);
      delete rec.parts.copyBtn;
    }
    if (!canEdit) {
      if (rec.parts.moreBtn && rec.parts.moreBtn.parentNode) rec.parts.moreBtn.parentNode.removeChild(rec.parts.moreBtn);
      delete rec.parts.moreBtn;
      dropPart(rec, "menu");
      dropPart(rec, "editor");
      rec.menuOpen = false;
      rec.editing = false;
      return;
    }
    if (!rec.parts.moreBtn) {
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
      rec.parts.moreBtn = more;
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

  var chatSearchHits = [];
  var chatSearchIdx = -1;

  function clearChatSearchMarks() {
    for (var i = 0; i < chatSearchHits.length; i++) {
      var el = chatSearchHits[i];
      if (el && el.classList) {
        el.classList.remove("is-search-match");
        el.classList.remove("is-search-current");
      }
    }
    chatSearchHits = [];
    chatSearchIdx = -1;
  }

  function focusChatSearchHit(nextIdx) {
    if (!chatSearchHits.length) return;
    if (chatSearchIdx >= 0 && chatSearchHits[chatSearchIdx] && chatSearchHits[chatSearchIdx].classList) {
      chatSearchHits[chatSearchIdx].classList.remove("is-search-current");
    }
    chatSearchIdx = ((nextIdx % chatSearchHits.length) + chatSearchHits.length) % chatSearchHits.length;
    var target = chatSearchHits[chatSearchIdx];
    if (target && target.classList) target.classList.add("is-search-current");
    if (target && typeof target.scrollIntoView === "function") {
      try { target.scrollIntoView({ behavior: "smooth", block: "center" }); } catch (e) {}
    }
    var countEl = $("chat-search-count");
    if (countEl) countEl.textContent = (chatSearchIdx + 1) + " / " + chatSearchHits.length;
  }

  function runChatSearch() {
    clearChatSearchMarks();
    var inp = $("chat-search-input");
    var countEl = $("chat-search-count");
    var q = inp ? String(inp.value || "").trim().toLowerCase() : "";
    if (!q) {
      if (countEl) countEl.textContent = "";
      return;
    }
    var thread = $("thread");
    var kids = (thread && thread.children) || [];
    for (var i = 0; i < kids.length; i++) {
      var node = kids[i];
      if (!node || !node.classList || !node.classList.contains("entry")) continue;
      var txt = String(node.textContent || "").toLowerCase();
      if (txt.indexOf(q) >= 0) {
        node.classList.add("is-search-match");
        chatSearchHits.push(node);
      }
    }
    if (!chatSearchHits.length) {
      if (countEl) countEl.textContent = "无匹配";
      return;
    }
    focusChatSearchHit(chatSearchHits.length - 1);
  }

  function openChatSearch() {
    var bar = $("chat-search-bar");
    if (!bar) return;
    bar.classList.remove("hidden");
    var inp = $("chat-search-input");
    if (inp && typeof inp.focus === "function") inp.focus();
    runChatSearch();
  }

  function closeChatSearch() {
    var bar = $("chat-search-bar");
    var wasOpen = !!(bar && !bar.classList.contains("hidden"));
    clearChatSearchMarks();
    var countEl = $("chat-search-count");
    if (countEl) countEl.textContent = "";
    if (bar) bar.classList.add("hidden");
    return wasOpen;
  }

  (function bindChatSearch() {
    var toggle = $("chat-search-toggle");
    var inp = $("chat-search-input");
    var prev = $("chat-search-prev");
    var next = $("chat-search-next");
    var close = $("chat-search-close");
    if (toggle) {
      toggle.addEventListener("click", function () {
        var bar = $("chat-search-bar");
        if (bar && !bar.classList.contains("hidden")) closeChatSearch();
        else openChatSearch();
      });
    }
    if (inp) {
      inp.addEventListener("input", runChatSearch);
      inp.addEventListener("keydown", function (e) {
        if (!e) return;
        if (e.key === "Enter") {
          if (e.preventDefault) e.preventDefault();
          focusChatSearchHit(chatSearchIdx + (e.shiftKey ? -1 : 1));
        } else if (e.key === "Escape") {
          if (e.preventDefault) e.preventDefault();
          closeChatSearch();
        }
      });
    }
    if (prev) prev.addEventListener("click", function () { focusChatSearchHit(chatSearchIdx - 1); });
    if (next) next.addEventListener("click", function () { focusChatSearchHit(chatSearchIdx + 1); });
    if (close) close.addEventListener("click", closeChatSearch);
  })();
  app.openChatSearch = openChatSearch;
  app.closeChatSearch = closeChatSearch;

  function exportCurrentChatMarkdown() {
    var bot = selectedBot();
    if (!bot) {
      if (app.toast) app.toast("请先选择一个机器人", "error");
      return;
    }
    var prefix = String(bot.id) + "|";
    var rows = [];
    for (var key in state.bubbles) {
      if (!Object.prototype.hasOwnProperty.call(state.bubbles, key) || key.indexOf(prefix) !== 0) continue;
      var rec = state.bubbles[key];
      if (!rec || !rec.row || rec.row.retracted) continue;
      rows.push(rec.row);
    }
    rows.sort(function (a, b) {
      var sa = Number(a.seq || 0);
      var sb = Number(b.seq || 0);
      if (sa !== sb) return sa - sb;
      return String(a.at || "").localeCompare(String(b.at || ""));
    });
    if (!rows.length) {
      if (app.toast) app.toast("当前对话还没有可导出的消息", "info");
      return;
    }
    var botName = bot.name || bot.id || "MBot";
    var lines = ["# " + botName + " 对话记录", ""];
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i];
      var speaker = r.role === "user" ? "我" : botName;
      var ts = r.at ? (" (" + r.at + ")") : "";
      lines.push("## " + speaker + ts);
      lines.push("");
      lines.push(String(r.text || "").trim());
      lines.push("");
    }
    var md = lines.join("\n");
    try {
      if (typeof Blob === "function" && typeof URL !== "undefined" && typeof URL.createObjectURL === "function") {
        var blob = new Blob([md], { type: "text/markdown;charset=utf-8" });
        var url = URL.createObjectURL(blob);
        var a = document.createElement("a");
        var safeName = botName.replace(/[\\/:*?"<>|\s]+/g, "_");
        a.href = url;
        a.setAttribute("download", safeName + "-chat.md");
        if (document.body && document.body.appendChild) document.body.appendChild(a);
        if (typeof a.click === "function") a.click();
        if (a.parentNode && a.parentNode.removeChild) a.parentNode.removeChild(a);
        window.setTimeout(function () {
          try { URL.revokeObjectURL(url); } catch (e) {}
        }, 1000);
      }
      if (app.toast) app.toast("已导出对话为 Markdown", "ok");
    } catch (e) {
      if (app.toast) app.toast("导出对话失败", "error");
    }
    return md;
  }
  var exportBtn = $("chat-export");
  if (exportBtn) exportBtn.addEventListener("click", exportCurrentChatMarkdown);
  app.exportCurrentChatMarkdown = exportCurrentChatMarkdown;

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

    var bot = selectedBot();
    if (bot) {
      var card = document.createElement("div");
      card.className = "onboarding-card";
      var av = document.createElement("span");
      av.className = "onboarding-avatar";
      var bName = bot.name || bot.id || "MBot";
      av.textContent = bName.slice(0, 1);
      if (bot.color && av.style) {
        av.style.background = bot.color;
        av.style.color = "#fff";
      }
      var title = document.createElement("h3");
      title.className = "onboarding-title";
      title.textContent = bName;
      var desc = document.createElement("p");
      desc.className = "onboarding-desc";
      desc.textContent = bot.description || "随时向我布置任务，我可以在云端电脑上帮你调研、整理文档、写代码或执行定时流程。";
      var tags = document.createElement("div");
      tags.className = "onboarding-tags";
      var tagList = [app.mbotTypeLabel(bot) || "云端助手", "素材文件", "任务管理"];
      for (var t = 0; t < tagList.length; t++) {
        var tg = document.createElement("span");
        tg.className = "onboarding-tag";
        tg.textContent = tagList[t];
        tags.appendChild(tg);
      }
      card.appendChild(av);
      card.appendChild(title);
      card.appendChild(desc);
      card.appendChild(tags);
      host.appendChild(card);
    }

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
    var hadExisting = Boolean(thread && thread.children && thread.children.length > 0);
    var added = false;
    var addedAssistant = false;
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
        if (row.role === "assistant" && !row.retracted) addedAssistant = true;
      } else {
        updateBubble(rec, row);
      }
      // Our own message came back from the shared journal: it landed on the
      // bubble that was already here, and it did arrive.
      if (rec.send && rec.send.pending) markSent(rec);
    }
    if (added && follow) thread.scrollTop = thread.scrollHeight;
    if (hadExisting && addedAssistant && app.playNotifyChime) app.playNotifyChime(false);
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
          // 协作消息只写协作线程，不再写入普通机器人日志。
          var userPublished = mbotIsCollabBotId(botId) ? null : publishMyMessage(botId, clientID, text);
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
    var writeBot = function () { if (!mbotIsCollabBotId(botId)) publishBotMessage(botId, entryID, rowData); };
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

  // ---------- 素材附件上传（与桌面端 desktopBotMaterials.ts 同协议） ----------
  var materialsByBot = {};
  var materialLimit = mbotMaterialLimitBytes(200);
  var materialLimitLoaded = false;
  var materialSeq = 0;

  function botMaterials(botId) {
    if (!botId) return [];
    if (!materialsByBot[botId]) materialsByBot[botId] = [];
    return materialsByBot[botId];
  }
  function ensureMaterialLimit() {
    if (materialLimitLoaded) return;
    materialLimitLoaded = true;
    dataJSON("/api/v1/bots/upload-limit").then(function (res) {
      if (res && res.data && typeof res.data.max_mb === "number") {
        materialLimit = mbotMaterialLimitBytes(res.data.max_mb);
      }
    }).catch(function () {});
  }
  function bytesToBase64(bytes) {
    var binary = "";
    var step = 0x8000;
    for (var i = 0; i < bytes.length; i += step) {
      var chunk = bytes.subarray(i, Math.min(i + step, bytes.length));
      binary += String.fromCharCode.apply(null, chunk);
    }
    return typeof btoa === "function" ? btoa(binary) : "";
  }
  function readSliceBytes(file, start, end) {
    var slice = file.slice(start, end);
    if (typeof slice.arrayBuffer === "function") {
      return slice.arrayBuffer().then(function (buf) { return new Uint8Array(buf); });
    }
    return new Promise(function (resolve, reject) {
      if (typeof FileReader === "undefined") { reject(new Error("unsupported")); return; }
      var reader = new FileReader();
      reader.onload = function () { resolve(new Uint8Array(reader.result)); };
      reader.onerror = function () { reject(new Error("read")); };
      reader.readAsArrayBuffer(slice);
    });
  }
  function uploadOneMaterial(botId, item) {
    var file = item.file;
    if (!file || !file.size) {
      item.status = "error";
      item.error = "文件为空";
      renderComposerMaterials();
      return;
    }
    if (file.size > mbotMaterialHardMaxBytes) {
      item.status = "error";
      item.error = "超过 2 GB 上限";
      renderComposerMaterials();
      return;
    }
    var allowOversize = file.size > materialLimit;
    item.status = "uploading";
    item.error = "";
    item.sent = 0;
    renderComposerMaterials();
    var chunkBytes = mbotMaterialChunkBytes;
    var total = file.size;
    var offset = 0;
    function nextChunk() {
      if (item.cancelled) return;
      var end = Math.min(total, offset + chunkBytes);
      readSliceBytes(file, offset, end).then(function (bytes) {
        if (item.cancelled) return;
        var req = mbotMaterialChunkRequest(botId, item.id, item.name, offset, total, bytesToBase64(bytes), allowOversize);
        return json(req.url, req.body, req.method).then(function (res) {
          if (item.cancelled) return;
          if (!res || res.status >= 400) {
            if (res && res.status === 409 && res.data && typeof res.data.received === "number" && res.data.received > offset) {
              offset = res.data.received;
              item.sent = offset;
              renderComposerMaterials();
              nextChunk();
              return;
            }
            item.status = "error";
            item.error = (res && res.data && (res.data.message || res.data.error)) || "上传失败";
            renderComposerMaterials();
            return;
          }
          var reply = res.data || {};
          var received = typeof reply.received === "number" ? reply.received : end;
          item.sent = Math.min(Math.max(received, 0), total);
          if (reply.done && reply.path) {
            item.status = "done";
            item.path = String(reply.path).trim();
            item.sent = total;
            renderComposerMaterials();
            return;
          }
          offset = received > total ? total : received;
          renderComposerMaterials();
          if (offset < total) nextChunk();
          else {
            item.status = "error";
            item.error = "未返回文件路径";
            renderComposerMaterials();
          }
        });
      }).catch(function () {
        if (item.cancelled) return;
        item.status = "error";
        item.error = "网络异常";
        renderComposerMaterials();
      });
    }
    nextChunk();
  }
  function addComposerFiles(fileList) {
    if (!state.selected || !fileList || !fileList.length) return;
    ensureMaterialLimit();
    var botId = state.selected;
    var list = botMaterials(botId);
    for (var i = 0; i < fileList.length; i++) {
      var f = fileList[i];
      if (!f || !f.name) continue;
      var item = {
        id: "up-" + Date.now().toString(36) + "-" + (++materialSeq),
        name: f.name,
        size: f.size || 0,
        sent: 0,
        status: "uploading",
        path: "",
        error: "",
        file: f,
        cancelled: false
      };
      list.push(item);
      uploadOneMaterial(botId, item);
    }
    renderComposerMaterials();
  }
  function syncComposerEmptyState(textarea, form) {
    if (!form || !form.classList) return;
    var hasText = !!(textarea && textarea.value && textarea.value.trim());
    var hasReady = false;
    if (form.id === "composer" && state.selected) {
      var list = botMaterials(state.selected);
      for (var i = 0; i < list.length; i++) {
        if (list[i].status === "done" && list[i].path) { hasReady = true; break; }
      }
    }
    form.classList.toggle("is-empty", !hasText && !hasReady);
  }
  function renderComposerMaterials() {
    var host = $("composer-materials");
    var sendBtn = $("composer-send");
    if (!host) return;
    var botId = state.selected;
    var list = botId ? botMaterials(botId) : [];
    var uploading = false;
    host.textContent = "";
    if (!list.length) {
      host.classList.add("hidden");
      if (sendBtn) sendBtn.disabled = false;
      syncComposerEmptyState($("composer-text"), $("composer"));
      return;
    }
    host.classList.remove("hidden");
    for (var i = 0; i < list.length; i++) {
      (function (item) {
        if (item.status === "uploading") uploading = true;
        var chip = document.createElement("div");
        chip.className = "material-chip is-" + item.status;
        var name = document.createElement("span");
        name.className = "material-chip-name";
        name.textContent = item.name;
        name.title = item.name;
        var meta = document.createElement("span");
        meta.className = "material-chip-meta";
        if (item.status === "uploading") {
          var pct = item.size > 0 ? Math.min(99, Math.round((item.sent / item.size) * 100)) : 0;
          meta.textContent = pct + "%";
        } else if (item.status === "error") {
          meta.textContent = item.error || "失败";
        } else {
          meta.textContent = mbotFormatFileSize(item.size);
        }
        chip.appendChild(name);
        chip.appendChild(meta);
        if (item.status === "error") {
          var retryBtn = document.createElement("button");
          retryBtn.type = "button";
          retryBtn.className = "material-chip-btn";
          retryBtn.textContent = "重试";
          retryBtn.addEventListener("click", function () { uploadOneMaterial(botId, item); });
          chip.appendChild(retryBtn);
        }
        var rm = document.createElement("button");
        rm.type = "button";
        rm.className = "material-chip-rm";
        rm.setAttribute("aria-label", "移除 " + item.name);
        rm.textContent = "×";
        rm.addEventListener("click", function () {
          item.cancelled = true;
          var cur = botMaterials(botId);
          var idx = cur.indexOf(item);
          if (idx >= 0) cur.splice(idx, 1);
          renderComposerMaterials();
        });
        chip.appendChild(rm);
        host.appendChild(chip);
      })(list[i]);
    }
    if (sendBtn) sendBtn.disabled = uploading;
    syncComposerEmptyState($("composer-text"), $("composer"));
  }
  var attachBtn = $("composer-attach");
  var fileInput = $("composer-files");
  if (attachBtn && fileInput) {
    attachBtn.addEventListener("click", function () {
      if (!state.selected) return;
      fileInput.value = "";
      if (typeof fileInput.click === "function") fileInput.click();
    });
    fileInput.addEventListener("change", function () {
      if (fileInput.files && fileInput.files.length) addComposerFiles(fileInput.files);
    });
  }
  var composerForm = $("composer");
  if (composerForm) {
    composerForm.addEventListener("dragover", function (e) {
      if (e && e.preventDefault) e.preventDefault();
      composerForm.classList.add("is-dragging");
    });
    composerForm.addEventListener("dragleave", function () {
      composerForm.classList.remove("is-dragging");
    });
    composerForm.addEventListener("drop", function (e) {
      composerForm.classList.remove("is-dragging");
      if (e && e.preventDefault) e.preventDefault();
      var files = e && e.dataTransfer && e.dataTransfer.files;
      if (files && files.length) addComposerFiles(files);
    });
  }
  var composerTextEl = $("composer-text");
  if (composerTextEl) {
    composerTextEl.addEventListener("paste", function (e) {
      var items = e && e.clipboardData && e.clipboardData.files;
      if (items && items.length) addComposerFiles(items);
    });
  }

  var scrollBtn = $("thread-scroll-bottom");
  var threadEl = $("thread");
  if (scrollBtn && threadEl) {
    var syncScrollBtn = function () {
      var gap = (threadEl.scrollHeight || 0) - (threadEl.scrollTop || 0) - (threadEl.clientHeight || 0);
      scrollBtn.classList.toggle("hidden", gap < 180);
    };
    threadEl.addEventListener("scroll", syncScrollBtn);
    scrollBtn.addEventListener("click", function () {
      if (typeof threadEl.scrollTo === "function") threadEl.scrollTo({ top: threadEl.scrollHeight, behavior: "smooth" });
      else threadEl.scrollTop = threadEl.scrollHeight;
    });
  }

  $("composer").addEventListener("submit", function (event) {
    event.preventDefault();
    var rawText = $("composer-text").value.trim();
    var list = state.selected ? botMaterials(state.selected) : [];
    for (var mi = 0; mi < list.length; mi++) {
      if (list[mi].status === "uploading") return;
    }
    var readyPaths = [];
    for (var rj = 0; rj < list.length; rj++) {
      if (list[rj].status === "done" && list[rj].path) readyPaths.push(list[rj].path);
    }
    var text = readyPaths.length ? mbotWithMaterials(rawText, readyPaths) : rawText;
    if (!text) return;
    $("composer-text").value = "";
    resetComposerHeight($("composer-text"));
    if (readyPaths.length && state.selected) {
      materialsByBot[state.selected] = list.filter(function (it) { return it.status !== "done"; });
      renderComposerMaterials();
    }
    // 发出去的话进历史：↑ 就能取回来再改一遍。
    if (rawText) {
      state.history = mbotHistoryPush(state.history, rawText);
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
  function syncComposerHeight(textarea) {
    if (!textarea || !textarea.style) return;
    textarea.style.height = "auto";
    textarea.style.height = Math.min(textarea.scrollHeight, 200) + "px";
  }
  function bindEnterToSend(textarea, form) {
    textarea.addEventListener("keydown", function (event) {
      if (event.key === "ArrowUp" && mbotCaretAtStart(textarea)) {
        var up = mbotHistoryStep(state.history, state.historyIndex, -1);
        if (up < 0 || up === state.historyIndex) return;
        state.historyIndex = up;
        textarea.value = state.history[up] || "";
        mbotCaretToEnd(textarea);
        syncComposerHeight(textarea);
        syncComposerEmptyState(textarea, form);
        event.preventDefault();
        return;
      }
      if (event.key === "ArrowDown" && state.historyIndex >= 0 && mbotCaretAtEnd(textarea)) {
        var down = mbotHistoryStep(state.history, state.historyIndex, 1);
        state.historyIndex = down;
        textarea.value = down < 0 ? "" : (state.history[down] || "");
        mbotCaretToEnd(textarea);
        if (down < 0) resetComposerHeight(textarea);
        else syncComposerHeight(textarea);
        syncComposerEmptyState(textarea, form);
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
        syncComposerHeight(textarea);
        syncComposerEmptyState(textarea, form);
      });
    }
    syncComposerEmptyState(textarea, form);
  }
  function resetComposerHeight(textarea) {
    if (!textarea || !textarea.style) return;
    textarea.style.height = "";
    if (textarea.id === "composer-text") syncComposerEmptyState(textarea, $("composer"));
    else if (textarea.id === "room-text") syncComposerEmptyState(textarea, $("room-composer"));
  }
  bindEnterToSend($("composer-text"), $("composer"));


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
  function applyConversationPage(botId, page) {
    if (!botId || state.selected !== botId) return;
    conversationFailures = 0;
    showOffline(false);
    page = mbotCollabPage(botId, page || {});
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
    // 正在看着的协作会话就是已读：只上报这条会话，带上已看到的最新时间。
    if (visible.length && mbotIsCollabBotId(botId) && !mbotAway(document.hidden, pageFocused()) && app.markCollabThreadRead) {
      var latestAt = "";
      for (var w = 0; w < visible.length; w++) {
        var at = String((visible[w] && visible[w].at) || "");
        if (at > latestAt) latestAt = at;
      }
      app.markCollabThreadRead(botId, latestAt);
    }
    renderRows(entries);
    renderBots();
  }
  function pollConversation() {
    window.clearTimeout(state.conversationTimer);
    var collabBot = mbotIsCollabBotId(state.selected);
    if (app.transportActive() && !collabBot) {
      app.syncTransport();
      return;
    }
    var gen = ++conversationGen;
    if (state.conversationAbort) {
      state.conversationAbort.abort();
      state.conversationAbort = null;
    }
    if (!state.selected || !hiddenFor || !mbotShouldPoll(hiddenFor())) return;
    var botId = state.selected;
    var poll = mbotConversationPoll(botId, state.after);
    var controller = new AbortController();
    state.conversationAbort = controller;
    dataJSON(poll.url, null, "GET", { signal: controller.signal }).then(function (res) {
      if (gen !== conversationGen || state.selected !== botId) return;
      applyConversationPage(botId, res.data || {});
    }).catch(function () {
      conversationFailures++;
      if (conversationFailures >= 2) showOffline(true);
    }).then(function () {
      if (gen !== conversationGen || state.selected !== botId || state.expired) return;
      if (!collabBot && app.transportActive()) return;
      state.conversationTimer = window.setTimeout(pollConversation, conversationDelay());
    });
  }

  // ---------- 机器人列表的聚合视图 ----------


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
  function applyOverviewPage(page) {
    if (state.expired) return;
    overviewFailures = 0;
    page = page || {};
    // 日志没了（hub 换了一个）：从头再来。
    if (page.reset) {
      state.overview = {};
      state.overviewHead = 0;
    }
    if (typeof page.head === "number") state.overviewHead = page.head;
    applyOverview(page.items || []);
    renderBots();
  }
  function pollOverview() {
    window.clearTimeout(state.overviewTimer);
    if (app.transportActive()) {
      app.syncTransport();
      return;
    }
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
      applyOverviewPage(res.data || {});
    }).catch(function () {
      overviewFailures++;
    }).then(function () {
      if (gen !== overviewGen || state.expired || app.transportActive()) return;
      state.overviewTimer = window.setTimeout(pollOverview, overviewDelay());
    });
  }


    app.applyLayout = applyLayout;
    app.selectedBot = selectedBot;
    app.botHasComputer = botHasComputer;
    app.updateComputerButton = updateComputerButton;
    app.mbotTypeLabel = mbotTypeLabel;
    app.botMatchesFilter = botMatchesFilter;
    app.renderBots = renderBots;
    app.markBotSeen = markBotSeen;
    app.selectBot = selectBot;
    app.dropPart = dropPart;
    app.chatSendSession = chatSendSession;
    app.sendText = sendText;
    app.resetComposerHeight = resetComposerHeight;
    app.bindEnterToSend = bindEnterToSend;
    app.invalidateProfileChips = invalidateProfileChips;
    app.ensureProfileChips = ensureProfileChips;
    app.renderThreadSuggestions = renderThreadSuggestions;
    app.showOffline = showOffline;
    app.applyConversationPage = applyConversationPage;
    app.applyOverviewPage = applyOverviewPage;
    app.pollConversation = pollConversation;
    app.pollOverview = pollOverview;
    app.closeBotRowMenu = closeBotRowMenu;
  };
})(typeof window !== "undefined" ? window : globalThis);
