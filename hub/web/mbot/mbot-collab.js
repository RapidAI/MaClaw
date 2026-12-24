// SYS-06 domain module: 友好用户 (friendly-user) collaboration, bell, bot picker.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.collab = function (app) {
    var state = app.state;
    var $ = app.$;
    var dataJSON = app.dataJSON;
    var mbotErrMessage = app.mbotErrMessage;
    if (!state.collabOverview) state.collabOverview = { entries: [], invites: [], incoming_pending: 0 };
    if (!state.collabItems) state.collabItems = [];
    if (!state.collabUnread) state.collabUnread = 0;
    if (!state.collabInviteUnread) state.collabInviteUnread = 0;
    if (!state.collabMessageUnread) state.collabMessageUnread = 0;
    var pendingInvite = null;
    var pollTimer = 0;
    var markingRead = false;

    function latestMessageAt() {
      var latest = "";
      var items = state.collabItems || [];
      for (var i = 0; i < items.length; i++) {
        var item = items[i] || {};
        if (item.kind !== "message") continue;
        var at = String(item.created_at || "");
        if (at > latest) latest = at;
      }
      return latest;
    }

    // 已读时间存服务端（POST .../notifications/read），多台设备/浏览器共享。
    function markCollabRead() {
      if (markingRead || !state.collabMessageUnread) return;
      markingRead = true;
      var body = {};
      var latest = latestMessageAt();
      if (latest) body.seen_at = latest;
      state.collabMessageUnread = 0;
      state.collabUnread = Number(state.collabInviteUnread || 0);
      renderBadge(state.collabUnread);
      dataJSON("/api/v1/bot-collab/notifications/read", body, "POST").then(function () {
        markingRead = false;
      }).catch(function () {
        markingRead = false;
      });
    }

    // 正在查看或刚打开的协作会话只标记这条会话已读，不动别处的未读。
    // 轮询每次都会拿来页面的最新时间戳：只有出现更新的消息才上报一次，
    // 否则一直在看这条会话会每轮都写服务端。
    var threadReadAt = {};
    var threadReadOnce = {};
    function markThreadRead(botId, latestAt) {
      var key = String(botId || "");
      if (!key) return;
      var latest = String(latestAt || "").trim();
      if (latest) {
        if (threadReadAt[key] && latest <= threadReadAt[key]) return;
      } else if (threadReadOnce[key]) {
        return;
      }
      var req = root.mbotCollabThreadRead ? root.mbotCollabThreadRead(key, latest) : null;
      if (!req) return;
      if (latest) threadReadAt[key] = latest;
      else threadReadOnce[key] = true;
      var forget = function () {
        if (latest) {
          if (threadReadAt[key] === latest) delete threadReadAt[key];
        } else {
          delete threadReadOnce[key];
        }
      };
      dataJSON(req.url, req.body, req.method).then(function (res) {
        if (res && res.status < 400) {
          refreshNotifications();
          return;
        }
        forget();
      }).catch(forget);
    }
    app.markCollabThreadRead = markThreadRead;

    function renderBadge(count) {
      var badge = $("notification-badge");
      if (!badge) return;
      if (count > 0) {
        badge.textContent = count > 99 ? "99+" : String(count);
        badge.classList.remove("hidden");
      } else {
        badge.textContent = "0";
        badge.classList.add("hidden");
      }
    }

    function itemTime(value) {
      if (!value) return "";
      var date = new Date(value);
      if (isNaN(date.getTime())) return String(value);
      return date.toLocaleString();
    }

    function setNotificationOpen(open) {
      $("notifications").classList.toggle("hidden", !open);
      if (open) {
        renderNotifications();
        if (state.collabMessageUnread > 0) markCollabRead();
        else renderBadge(Number(state.collabUnread || 0));
      }
    }

    function openCollabThread(botId) {
      if (!botId) return;
      refreshCollab().then(function () {
        var found = false;
        for (var i = 0; i < state.bots.length; i++) {
          if (state.bots[i] && state.bots[i].id === botId) { found = true; break; }
        }
        if (!found || !app.selectBot) {
          if (app.toast) app.toast("找不到对应的协作会话，可能已结束。", "error");
          return;
        }
        setNotificationOpen(false);
        app.selectBot(botId);
      });
    }

    function renderNotifications() {
      var host = $("notification-list");
      if (!host) return;
      host.textContent = "";
      var items = state.collabItems || [];
      if (!items.length) {
        var empty = document.createElement("p");
        empty.className = "collab-empty";
        empty.textContent = "暂无消息";
        host.appendChild(empty);
        return;
      }
      for (var i = 0; i < items.length; i++) {
        var item = items[i] || {};
        var row = document.createElement("div");
        row.className = "notification-item";
        var title = document.createElement("div");
        title.className = "notification-title";
        title.textContent = item.title || "消息";
        var content = document.createElement("div");
        content.className = "notification-content";
        content.textContent = item.content || "";
        var when = document.createElement("div");
        when.className = "notification-time";
        when.textContent = itemTime(item.created_at);
        row.appendChild(title);
        row.appendChild(content);
        row.appendChild(when);
        if (item.kind === "message" && item.bot_id) {
          var openRow = document.createElement("div");
          openRow.className = "notification-actions";
          var open = document.createElement("button");
          open.type = "button";
          open.className = "ghost";
          open.textContent = "打开协作会话";
          open.addEventListener("click", function (botId) {
            return function () { openCollabThread(botId); };
          }(item.bot_id));
          openRow.appendChild(open);
          row.appendChild(openRow);
        }
        var inv = item.invite || null;
        if (item.kind === "invite" && inv && inv.status === "pending") {
          var actions = document.createElement("div");
          actions.className = "notification-actions";
          var accept = document.createElement("button");
          accept.type = "button";
          accept.className = "primary";
          accept.textContent = "接受";
          accept.addEventListener("click", function (invite) {
            return function () { openBotPicker(invite); };
          }(inv));
          var reject = document.createElement("button");
          reject.type = "button";
          reject.className = "ghost";
          reject.textContent = "拒绝";
          reject.addEventListener("click", function (invite, btn) {
            return function () { respondInviteAction(invite.id, "reject", btn); };
          }(inv, reject));
          var ignore = document.createElement("button");
          ignore.type = "button";
          ignore.className = "ghost";
          ignore.textContent = "忽略";
          ignore.addEventListener("click", function (invite, btn) {
            return function () { respondInviteAction(invite.id, "ignore", btn); };
          }(inv, ignore));
          actions.appendChild(accept);
          actions.appendChild(reject);
          actions.appendChild(ignore);
          row.appendChild(actions);
        }
        host.appendChild(row);
      }
    }

    // 邀请/结果类通知的签名：它们变化意味着协作关系变了（对方接受、拒绝、
    // 调整机器人的），后台轮询据此刷新协作概览；普通消息不触发额外请求。
    var notifRelSig = null;
    function relationshipSignature(items) {
      var parts = [];
      for (var i = 0; i < (items || []).length; i++) {
        var item = items[i] || {};
        if (item.kind === "message") continue;
        parts.push(String(item.kind || "") + ":" + String(item.id || "") + ":" + String(item.content || ""));
      }
      return parts.join("|");
    }

    // 返回 Promise<boolean>：本次响应里的邀请/结果列表是否相比上次成功读取有变化。
    function refreshNotifications() {
      return dataJSON("/api/v1/bot-collab/notifications").then(function (res) {
        if (!res || res.status >= 400) return false;
        var data = res.data || {};
        state.collabItems = data.items || [];
        state.collabUnread = Number(data.unread || 0);
        state.collabInviteUnread = Number(typeof data.invite_unread === "number" ? data.invite_unread : data.unread || 0);
        state.collabMessageUnread = Number(data.message_unread || 0);
        var sig = relationshipSignature(state.collabItems);
        var changed = notifRelSig !== null && sig !== notifRelSig;
        notifRelSig = sig;
        $("open-notifications").classList.remove("hidden");
        if (!$("notifications").classList.contains("hidden")) {
          renderNotifications();
          if (state.collabMessageUnread > 0) markCollabRead();
          else renderBadge(state.collabUnread);
        } else {
          renderBadge(state.collabUnread);
        }
        return changed;
      }).catch(function () { return false; });
    }

    // 通知里的协作关系变了就补拉一次协作概览，让异端刚接受的协作立即变成伪机器人。
    function refreshNotificationsAndCollabOnChange() {
      return refreshNotifications().then(function (changed) {
        if (changed) refreshCollab();
      });
    }

    function refreshCollab() {
      return dataJSON("/api/v1/bot-collab").then(function (res) {
        if (!res || res.status >= 400) return;
        state.collabOverview = res.data || { entries: [], invites: [], incoming_pending: 0 };
        app.applyCollabBots();
        if (app.renderBots) app.renderBots();
        if (typeof state.collabSettingsDraw === "function") state.collabSettingsDraw(state.collabOverview);
      }).catch(function () {});
    }

    function respondInvite(inviteId, action, botIds) {
      return dataJSON("/api/v1/bot-collab/invites/" + encodeURIComponent(inviteId) + "/respond", {
        action: action,
        bot_ids: botIds || []
      }, "POST").then(function (res) {
        if (res && res.status < 400) {
          refreshNotifications();
          refreshCollab();
          if (app.loadBots) app.loadBots();
        }
        return res;
      }).catch(function () { return null; });
    }

    // Refuse/ignore from the bell or the settings row: a failed response must
    // not look like it worked, and a double click must not fire twice.
    function respondInviteAction(inviteId, action, btn) {
      if (!inviteId) return null;
      if (btn && btn.disabled) return null;
      if (btn) btn.disabled = true;
      return respondInvite(inviteId, action, []).then(function (res) {
        if (btn) btn.disabled = false;
        if (!res || res.status >= 400) {
          var fallback = action === "reject" ? "没有拒绝成功，请再试一次" : "没有忽略成功，请再试一次";
          if (app.toast) app.toast(mbotErrMessage(res, fallback), "error");
        }
        return res;
      });
    }

    function closeBotPicker() {
      pendingInvite = null;
      $("collab-picker").classList.add("hidden");
      $("collab-picker-error").textContent = "";
    }

    function openBotPicker(invite, preselect) {
      pendingInvite = invite;
      var chosen = {};
      var picked = preselect || (invite && invite.shared_bot_ids) || [];
      for (var p = 0; p < picked.length; p++) chosen[picked[p]] = true;
      var host = $("collab-picker-bots");
      var error = $("collab-picker-error");
      host.textContent = "";
      error.textContent = "";
      $("collab-picker").classList.remove("hidden");
      dataJSON("/api/v1/bots").then(function (res) {
        if (!pendingInvite) return;
        var bots = (res.data && (res.data.items || res.data.bots)) || [];
        host.textContent = "";
        if (!bots.length) {
          error.textContent = "你还没有 MBot，先添加一个机器人再来接受协作。";
          return;
        }
        for (var i = 0; i < bots.length; i++) {
          var bot = bots[i] || {};
          var label = document.createElement("label");
          label.className = "collab-picker-row";
          var box = document.createElement("input");
          box.type = "checkbox";
          box.value = bot.id || "";
          box.checked = !!chosen[bot.id || ""];
          var name = document.createElement("span");
          name.textContent = bot.name || bot.id || "";
          label.appendChild(box);
          label.appendChild(name);
          host.appendChild(label);
        }
      }).catch(function () {
        error.textContent = "读不到你的 MBot 列表，请稍后再试。";
      });
    }

    function confirmBotPicker() {
      if (!pendingInvite) return;
      var error = $("collab-picker-error");
      var boxes = $("collab-picker-bots").querySelectorAll("input[type=checkbox]");
      var ids = [];
      for (var i = 0; i < boxes.length; i++) {
        if (boxes[i].checked) ids.push(boxes[i].value);
      }
      if (!ids.length) {
        error.textContent = "请至少选择一个参与协作的 MBot。";
        return;
      }
      var inviteId = pendingInvite.id;
      var btn = $("collab-picker-confirm");
      btn.disabled = true;
      respondInvite(inviteId, "accept", ids).then(function (res) {
        btn.disabled = false;
        if (!res || res.status >= 400) {
          error.textContent = mbotErrMessage(res, "没有接受成功，请再试一次");
          return;
        }
        closeBotPicker();
      });
    }

    function isCollabPseudo(id) {
      var raw = String(id || "");
      return raw.indexOf("collab:") === 0 || raw.indexOf("collab-in:") === 0;
    }

    // Accepted collaborations appear as pseudo bots in the bot list:
    // - inviter side (collab:) shows the invitee's shared bot as
    //   "原bot名#被邀请方用户id";
    // - invitee side (collab-in:) shows their own shared bot, so the invitee
    //   can read the collaboration thread and answer as that bot.
    // Both pseudo ids route chat through the bot-collab API.
    app.applyCollabBots = function () {
      var overview = state.collabOverview || { entries: [] };
      var own = [];
      for (var i = 0; i < state.bots.length; i++) {
        var b = state.bots[i];
        if (b && !b.collab) own.push(b);
      }
      var entries = overview.entries || [];
      for (var e = 0; e < entries.length; e++) {
        var entry = entries[e] || {};
        if (entry.status !== "accepted") continue;
        var bots = entry.bots || [];
        for (var k = 0; k < bots.length; k++) {
          var item = bots[k] || {};
          if (entry.direction === "outgoing") {
            if (!item.pseudo_id || !item.alias) continue;
            own.push({
              id: item.pseudo_id,
              name: item.alias,
              description: "协作机器人",
              collab: true,
              collab_invite: item.invite_id || entry.invite_id,
              collab_bot: item.bot_id,
              collab_contact: item.contact || entry.contact,
              desktop_mode: "none"
            });
          } else if (entry.direction === "incoming") {
            var ownBot = item.bot_id || "";
            if (!ownBot || !entry.invite_id) continue;
            own.push({
              id: "collab-in:" + entry.invite_id + ":" + ownBot,
              name: (item.name || ownBot) + " · 与 " + (entry.contact || "友好用户") + " 协作",
              description: "协作对话",
              collab: true,
              collab_invite: entry.invite_id,
              collab_bot: ownBot,
              collab_contact: entry.contact || "",
              desktop_mode: "none"
            });
          }
        }
      }
      var hadSelected = String(state.selected || "");
      state.bots = own;
      if (isCollabPseudo(hadSelected)) {
        var stillThere = false;
        for (var s = 0; s < own.length; s++) {
          if (own[s].id === hadSelected) { stillThere = true; break; }
        }
        if (!stillThere && own.length) {
          if (app.selectBot) app.selectBot(own[0].id);
          else state.selected = own[0].id;
        }
      }
    };

    app.renderCollabSettings = function (body, gen) {
      body.dataset.collabGen = String(gen);
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var title = document.createElement("div");
      title.className = "settings-card-title";
      title.textContent = "添加友好用户";
      card.appendChild(title);
      var note = document.createElement("p");
      note.textContent = "输入对方的邮箱或手机号发送协作邀请。对方在 MaClaw 桌面端消息铃铛或 MBot 消息铃铛中会收到通知，可选择接受、拒绝或忽略；接受时对方会选择哪些 MBot 参与协作。";
      card.appendChild(note);
      var input = document.createElement("input");
      input.type = "text";
      input.placeholder = "对方的邮箱或手机号";
      input.autocomplete = "off";
      var field = document.createElement("label");
      field.className = "settings-field";
      field.appendChild(document.createTextNode("友好用户 ID"));
      field.appendChild(input);
      card.appendChild(field);
      var actions = document.createElement("div");
      actions.className = "settings-row";
      var send = document.createElement("button");
      send.type = "button";
      send.className = "primary";
      send.textContent = "发送邀请";
      var result = document.createElement("span");
      result.className = "settings-save-result";
      actions.appendChild(send);
      actions.appendChild(result);
      card.appendChild(actions);
      body.appendChild(card);

      var listHost = document.createElement("div");
      listHost.className = "collab-entry-list";
      body.appendChild(listHost);

      function draw(preloaded) {
        if (body.dataset.collabGen !== String(gen)) return;
        if (preloaded) {
          paint(preloaded);
          return;
        }
        dataJSON("/api/v1/bot-collab").then(function (res) {
          if (body.dataset.collabGen !== String(gen)) return;
          if (!res || res.status >= 400) {
            listHost.textContent = "读不到友好用户列表";
            return;
          }
          paint(res.data || { entries: [] });
        }).catch(function () {
          if (body.dataset.collabGen !== String(gen)) return;
          listHost.textContent = "读不到友好用户列表";
        });
        function paint(data) {
          if (body.dataset.collabGen !== String(gen)) return;
          state.collabOverview = data || { entries: [] };
          app.applyCollabBots();
          if (app.renderBots) app.renderBots();
          var entries = (data && data.entries) || [];
          listHost.textContent = "";
          if (!entries.length) {
            var empty = document.createElement("p");
            empty.textContent = "还没有友好用户。";
            listHost.appendChild(empty);
            return;
          }
          for (var i = 0; i < entries.length; i++) {
            var entry = entries[i] || {};
            var row = document.createElement("div");
            row.className = "collab-entry";
            var head = document.createElement("div");
            head.className = "collab-entry-head";
            var who = document.createElement("strong");
            who.textContent = entry.contact || entry.user_id || "";
            head.appendChild(who);
            var status = document.createElement("span");
            status.className = "collab-status collab-status--" + String(entry.status || "");
            var text = "";
            if (entry.direction === "outgoing") {
              if (entry.status === "pending") text = "等待对方处理";
              else if (entry.status === "accepted") text = "已接受协作";
              else if (entry.status === "rejected") text = "已拒绝";
              else if (entry.status === "ignored") text = "已忽略";
            } else {
              if (entry.status === "pending") text = "邀请你协作";
              else if (entry.status === "accepted") text = "已接受协作";
              else if (entry.status === "rejected") text = "已拒绝";
              else if (entry.status === "ignored") text = "已忽略";
            }
            status.textContent = text;
            head.appendChild(status);
            row.appendChild(head);
            var bots = entry.bots || [];
            var aliasLine = document.createElement("div");
            aliasLine.className = "collab-entry-bots";
            if (entry.direction === "outgoing" && entry.status === "accepted") {
              aliasLine.textContent = bots.length ? "协作机器人：" + bots.map(function (b) { return b.alias || b.name; }).join("、") : "对方还没有选择参与协作的 MBot。";
              row.appendChild(aliasLine);
            } else if (entry.direction === "incoming" && entry.status === "accepted") {
              aliasLine.textContent = bots.length ? "我开放的协作机器人：" + bots.map(function (b) { return b.name || b.alias; }).join("、") : "";
              if (aliasLine.textContent) row.appendChild(aliasLine);
              var adjust = document.createElement("button");
              adjust.type = "button";
              adjust.className = "ghost";
              adjust.textContent = "调整机器人";
              adjust.addEventListener("click", function (item) {
                return function () {
                  var invites = (state.collabOverview && state.collabOverview.invites) || [];
                  var full = null;
                  for (var q = 0; q < invites.length; q++) if (invites[q].id === item.invite_id) full = invites[q];
                  openBotPicker({ id: item.invite_id, from_contact: item.contact, shared_bot_ids: (full && full.shared_bot_ids) || [] }, (full && full.shared_bot_ids) || []);
                };
              }(entry));
              var adjustRow = document.createElement("div");
              adjustRow.className = "notification-actions";
              adjustRow.appendChild(adjust);
              row.appendChild(adjustRow);
            }
            var rowActions = document.createElement("div");
            rowActions.className = "notification-actions";
            if (entry.direction === "incoming" && entry.status === "pending") {
              var accept = document.createElement("button");
              accept.type = "button";
              accept.className = "primary";
              accept.textContent = "接受";
              accept.addEventListener("click", function (item) {
                return function () {
                  var invite = { id: item.invite_id, from_contact: item.contact };
                  openBotPicker(invite);
                };
              }(entry));
              var reject = document.createElement("button");
              reject.type = "button";
              reject.className = "ghost";
              reject.textContent = "拒绝";
              reject.addEventListener("click", function (item, btn) {
                return function () { respondInviteAction(item.invite_id, "reject", btn); };
              }(entry, reject));
              var ignore = document.createElement("button");
              ignore.type = "button";
              ignore.className = "ghost";
              ignore.textContent = "忽略";
              ignore.addEventListener("click", function (item, btn) {
                return function () { respondInviteAction(item.invite_id, "ignore", btn); };
              }(entry, ignore));
              rowActions.appendChild(accept);
              rowActions.appendChild(reject);
              rowActions.appendChild(ignore);
            } else {
              var remove = document.createElement("button");
              remove.type = "button";
              remove.className = "danger";
              remove.textContent = entry.direction === "outgoing" && entry.status === "pending" ? "撤销邀请" : "移除";
              var removeResult = document.createElement("span");
              removeResult.className = "settings-save-result";
              remove.addEventListener("click", function (item, btn, statusEl) {
                return function () {
                  if (btn.disabled) return;
                  btn.disabled = true;
                  statusEl.textContent = "";
                  statusEl.classList.remove("is-error");
                  dataJSON("/api/v1/bot-collab/invites/" + encodeURIComponent(item.invite_id), null, "DELETE").then(function (res) {
                    btn.disabled = false;
                    if (!res || res.status >= 400) {
                      statusEl.textContent = mbotErrMessage(res, "没有移除成功，请再试一次");
                      statusEl.classList.add("is-error");
                      return;
                    }
                    refreshNotifications();
                    refreshCollab();
                    if (app.loadBots) app.loadBots();
                  }).catch(function () {
                    btn.disabled = false;
                    statusEl.textContent = "网络不通，请再试一次";
                    statusEl.classList.add("is-error");
                  });
                };
              }(entry, remove, removeResult));
              rowActions.appendChild(remove);
              rowActions.appendChild(removeResult);
            }
            if (rowActions.childNodes.length) row.appendChild(rowActions);
            listHost.appendChild(row);
          }
        }
      }
      state.collabSettingsDraw = draw;
      draw();

      send.addEventListener("click", function () {
        var contact = input.value.trim();
        if (!contact) {
          result.textContent = "先输入对方的邮箱或手机号。";
          result.classList.add("is-error");
          return;
        }
        result.textContent = "";
        result.classList.remove("is-error");
        send.disabled = true;
        dataJSON("/api/v1/bot-collab/invites", { contact: contact }, "POST").then(function (res) {
          send.disabled = false;
          if (res.status >= 400) {
            result.textContent = mbotErrMessage(res, "没有发送成功，请再试一次");
            result.classList.add("is-error");
            return;
          }
          input.value = "";
          result.textContent = "邀请已发送，对方会在消息铃铛收到通知。";
          refreshNotifications();
          refreshCollab();
        }).catch(function () {
          send.disabled = false;
          result.textContent = "网络不通，请再试一次";
          result.classList.add("is-error");
        });
      });
    };

    // 回到页面时同时刷新协作概览：在 GUI 或别的设备上刚接受的协作，其
    // 协作会话伪机器人要立即出现在列表里，而不是等整页刷新。
    // 一次回到前台，focus 与 visibilitychange 会接踵触发；短冷却把这对
    // 事件合并成一次刷新，避免两个接口各请求两遍。
    var returnRefreshTimer = 0;
    var returnRefreshGuardMs = 100;
    function refreshOnReturn() {
      if ($("app").classList.contains("hidden")) return;
      if (returnRefreshTimer) return;
      returnRefreshTimer = window.setTimeout(function () {
        returnRefreshTimer = 0;
      }, returnRefreshGuardMs);
      refreshNotifications();
      refreshCollab();
    }
    window.addEventListener("focus", refreshOnReturn);
    document.addEventListener("visibilitychange", function () {
      if (!document.hidden) refreshOnReturn();
    });
    $("open-notifications").addEventListener("click", function () {
      var panel = $("notifications");
      var open = panel.classList.contains("hidden");
      setNotificationOpen(open);
      if (open) refreshNotificationsAndCollabOnChange();
    });
    $("notifications-close").addEventListener("click", function () { setNotificationOpen(false); });
    $("collab-picker-close").addEventListener("click", closeBotPicker);
    $("collab-picker-cancel").addEventListener("click", closeBotPicker);
    $("collab-picker-confirm").addEventListener("click", confirmBotPicker);

    function startCollabPolling() {
      refreshNotifications();
      refreshCollab();
      if (pollTimer) window.clearInterval(pollTimer);
      pollTimer = window.setInterval(function () {
        if ($("app").classList.contains("hidden")) return;
        refreshNotificationsAndCollabOnChange();
      }, 5000);
    }

    var originalEnterApp = app.enterApp;
    app.enterApp = function () {
      if (typeof originalEnterApp === "function") originalEnterApp();
      startCollabPolling();
    };
  };
})(window);
