// SYS-06 domain module: collaborative rooms, mentions, visibility & shortcuts.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.rooms = function (app) {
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

  function applyFeaturesPayload(data, ok) {
    var bot = app.selectedBot();
    if (ok === false) {
      state.rooms = mbotRoomsState(state.rooms, { bot: !!bot, ok: false });
    } else {
      state.rooms = mbotRoomsState(state.rooms, { bot: !!bot, ok: true, rooms: !!(data && data.rooms) });
    }
    $("open-rooms").classList.toggle("hidden", !mbotRoomsShown(state.rooms));
  }
  function refreshRooms() {
    if (app.transportActive()) {
      app.syncTransport();
      return;
    }
    api("/api/v1/bots/collab-features").then(function (res) {
      if (!res.ok) {
        applyFeaturesPayload(null, false);
      } else {
        return res.json().then(function (data) {
          applyFeaturesPayload(data, true);
        });
      }
    }).catch(function () {
      applyFeaturesPayload(null, false);
    });
  }

  var featureTicks = 0;
  function armFeatureCadence() {
    window.clearTimeout(state.featureTimer);
    if (!app.selectedBot() || app.transportActive()) return;
    state.featureTimer = window.setTimeout(featureTick, 5000);
  }
  function featureTick() {
    window.clearTimeout(state.featureTimer);
    if (!app.selectedBot()) return;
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
    var picked = mbotRoomBotChoices(state.bots || []);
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
  // The room's own member_labels carry guest-bot aliases
  // (原bot名#被邀请方用户id); fall back to the bot list for own bots.
  function roomSpeakerName(from) {
    var id = String(from || "");
    for (var i = 0; i < roomList.length; i++) {
      var room = roomList[i];
      if (!room || room.id !== state.roomId || !room.member_labels) continue;
      if (room.member_labels[id]) return room.member_labels[id];
      break;
    }
    return mbotSpeakerName(from, state.bots);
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
    who.textContent = roomSpeakerName(item.from);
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
  function applyRoomPayload(roomId, data) {
    if (!roomId || state.roomId !== roomId || !state.roomsOpen) return;
    var host = $("room-thread");
    var items = (data && (data.items || data.messages)) || [];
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
  }
  function pollRoom() {
    window.clearTimeout(state.roomTimer);
    if (app.transportActive()) {
      app.syncTransport();
      return;
    }
    if (!state.roomId || !state.roomsOpen || !mbotShouldPoll(hiddenFor())) return;
    var gen = roomGen;
    var roomId = state.roomId;
    var request = mbotSaidRequest(roomId);
    dataJSON(request.url).then(function (res) {
      if (gen !== roomGen || state.roomId !== roomId || !state.roomsOpen) return;
      applyRoomPayload(roomId, res.data || {});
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
    var labels = (room && room.member_labels) || {};
    var out = [];
    for (var j = 0; j < ids.length; j++) {
      var name = labels[ids[j]] || "";
      for (var k = 0; k < state.bots.length && !name; k++) {
        if (state.bots[k].id === ids[j]) name = state.bots[k].name || ids[j];
        else if (state.bots[k].collab_bot === ids[j]) name = state.bots[k].name || ids[j];
      }
      out.push({ id: ids[j], name: name || ids[j] });
    }
    if (!out.length) {
      var choices = mbotRoomBotChoices(state.bots || []);
      for (var m = 0; m < choices.length; m++) {
        out.push({ id: choices[m].id, name: choices[m].name });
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
      button.textContent = item.id === "all" ? "all（所有机器人）" : item.name;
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
        app.resetComposerHeight($("room-text"));
      }
    });
  }

  document.addEventListener("visibilitychange", function () {
    if (document.hidden) {
      state.hiddenAt = Date.now();
      if (state.conversationAbort) state.conversationAbort.abort();
      window.clearTimeout(state.conversationTimer);
      window.clearTimeout(state.frameTimer);
      window.clearTimeout(state.roomTimer);
      window.clearTimeout(state.overviewTimer);
      app.syncTransport();
      return;
    }
    state.hiddenAt = 0;
    // The page is in front again: what arrived meanwhile has been seen.
    if (state.selected) app.markBotSeen(state.selected);
    app.renderBots();
    app.pollConversation();
    app.pollOverview();
    pollRoom();
    var bot = app.selectedBot();
    if (bot && mbotPointerInput(bot.desktop_type, bot.id, {})) app.pollFrame(bot.id);
  });

  // The window can lose focus without the tab becoming hidden: switching to
  // another program leaves the page visible, and the unread mark would then
  // stay on the row forever. Coming back is the moment to clear it — and to
  // pick up a robot that was created somewhere else.
  window.addEventListener("focus", function () {
    if (state.selected) app.markBotSeen(state.selected);
    app.renderBots();
    app.loadBots();
    app.pollOverview();
  });

  // ---------- 快捷键 ----------

  // 搜索框：手机布局下要先拉开列表才看得到。
  function focusBotSearch() {
    if (state.layout === "phone" && !state.listOpen) {
      state.listOpen = true;
      app.applyLayout();
    }
    var field = $("bot-search");
    if (field && typeof field.focus === "function") field.focus();
  }

  // Alt+↑/↓：在当前排序里走一步。
  function stepBot(direction) {
    var sorted = mbotSortBots(state.bots, document.documentElement.lang);
    var visible = [];
    for (var i = 0; i < sorted.length; i++) if (app.botMatchesFilter(sorted[i])) visible.push(sorted[i]);
    if (!visible.length) return;
    var at = -1;
    for (var j = 0; j < visible.length; j++) if (visible[j].id === state.selected) at = j;
    var next = at < 0 ? 0 : (at + direction + visible.length) % visible.length;
    app.selectBot(visible[next].id);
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
    app.resetComposerHeight($("composer-text"));
    app.sendText(text);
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
    if (state.expanded) { app.toggleComputerExpand(); return; }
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
    if (target === "computer") { state.computerOpen = false; app.stopPicture(); app.applyLayout(); return; }
    if (target === "list") { state.listOpen = false; app.applyLayout(); }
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

  $("list-close").addEventListener("click", function () { state.listOpen = false; app.applyLayout(); });
  $("list-open").addEventListener("click", function () { state.listOpen = true; app.applyLayout(); });
  $("computer-close").addEventListener("click", function () { state.computerOpen = false; app.stopPicture(); app.applyLayout(); });
  $("computer-toggle").addEventListener("click", function () {
    if (!app.botHasComputer(app.selectedBot())) return;
    state.computerOpen = !state.computerOpen;
    app.applyLayout();
    if (state.computerOpen) {
      if (state.computerTab === "computer") app.openComputer();
      else app.refreshComputerTab();
    } else app.stopPicture();
  });
  // 电脑面板的页签：切走就放下画面（观察权也一起放下），切回来再取。
  var tabButtons = $("computer-tabs").children || [];
  for (var tabIndex = 0; tabIndex < tabButtons.length; tabIndex++) {
    (function (tab) {
      tab.addEventListener("click", function () {
        if (!tab.dataset.tab) return;
        app.setComputerTab(tab.dataset.tab);
      });
    })(tabButtons[tabIndex]);
  }
  $("computer-watch").addEventListener("click", app.releaseComputerControl);
  $("computer-take").addEventListener("click", function () {
    if (state.controlByBot[state.selected]) app.releaseComputerControl();
    else app.takeComputer();
  });
  $("computer-handback").addEventListener("click", app.handBackToBot);
  $("computer-expand").addEventListener("click", app.toggleComputerExpand);
  // 点浮窗外的暗纱 = 收回放大窗口，和 Esc 一个待遇。
  $("computer-scrim").addEventListener("click", function () {
    if (state.expanded) app.toggleComputerExpand();
  });
  // 「正在做」那一行的圆点：把它手上的第一件活按住。这是人主动按的
  // 暂停，原因写 pause，跟接管的 takeover 区分开。
  $("chat-pause").addEventListener("click", function () {
    var bot = app.selectedBot();
    if (!bot) return;
    var live = app.liveRunsOf(state.runsByBot[bot.id] || []);
    if (!live.length) return;
    var pause = mbotRunAction(bot.id, live[0].run_id, "pause", "pause");
    json(pause.url, pause.body, pause.method).then(function () { app.pollRuns(); }, function () {});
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
    app.syncTransport();
    $("rooms").classList.add("hidden");
    restoreFocus();
  }
  $("rooms-close").addEventListener("click", closeRooms);


    app.applyFeaturesPayload = applyFeaturesPayload;
    app.refreshRooms = refreshRooms;
    app.startFeatureCadence = startFeatureCadence;
    app.applyRoomPayload = applyRoomPayload;
    app.pollRoom = pollRoom;
    app.syncRoomHead = syncRoomHead;
  };
})(typeof window !== "undefined" ? window : globalThis);
