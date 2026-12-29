// SYS-06 domain module: settings panels, bot list loading & bot creation modal.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.settings = function (app) {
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

  var botCardsState = { query: "", page: 1 };

  // The robot page is a list of the person's robots: name it, note it, make
  // it the main one, take it away. Cards paginate at 20 per page and filter
  // across the full list rather than just the current page.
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

      var toolbar = document.createElement("div");
      toolbar.className = "bot-cards-toolbar";
      var filterInput = document.createElement("input");
      filterInput.type = "search";
      filterInput.className = "bot-cards-filter";
      filterInput.placeholder = "筛选机器人（名称、备注或 ID）";
      filterInput.setAttribute("aria-label", "筛选机器人");
      filterInput.value = botCardsState.query || "";
      var countEl = document.createElement("span");
      countEl.className = "bot-cards-count";
      toolbar.appendChild(filterInput);
      toolbar.appendChild(countEl);
      host.appendChild(toolbar);

      var listHost = document.createElement("div");
      listHost.className = "bot-cards-list";
      host.appendChild(listHost);

      var pagerHost = document.createElement("div");
      pagerHost.className = "bot-cards-pager";
      pagerHost.setAttribute("role", "navigation");
      pagerHost.setAttribute("aria-label", "机器人分页");
      host.appendChild(pagerHost);

      function drawBotCardsPage() {
        var pageData = mbotPaginateBotCards(bots, botCardsState.query, botCardsState.page, mbotBotCardsPageSize, app.mbotTypeLabel);
        botCardsState.page = pageData.page;
        var hasQuery = !!String(botCardsState.query || "").trim();
        countEl.textContent = hasQuery
          ? ("匹配 " + pageData.total + " / 共 " + bots.length + " 个")
          : ("共 " + bots.length + " 个");
        listHost.textContent = "";
        pagerHost.textContent = "";
        if (!pageData.items.length) {
          var noMatch = document.createElement("div");
          noMatch.className = "bot-cards-empty";
          var noMatchText = document.createElement("span");
          noMatchText.textContent = "没有匹配的机器人。";
          noMatch.appendChild(noMatchText);
          if (hasQuery) {
            var clearBtn = document.createElement("button");
            clearBtn.type = "button";
            clearBtn.className = "bot-cards-clear-btn";
            clearBtn.textContent = "清除筛选";
            clearBtn.addEventListener("click", function () {
              botCardsState.query = "";
              botCardsState.page = 1;
              filterInput.value = "";
              drawBotCardsPage();
            });
            noMatch.appendChild(clearBtn);
          }
          listHost.appendChild(noMatch);
          return;
        }
        for (var i = 0; i < pageData.items.length; i++) {
          listHost.appendChild(botCard(pageData.items[i], gen, bots));
        }
        if (pageData.totalPages > 1) {
          var prevBtn = document.createElement("button");
          prevBtn.type = "button";
          prevBtn.className = "bot-cards-page-btn";
          prevBtn.textContent = "上一页";
          prevBtn.disabled = pageData.page <= 1;
          prevBtn.addEventListener("click", function () {
            if (botCardsState.page <= 1) return;
            botCardsState.page -= 1;
            drawBotCardsPage();
            if (typeof host.scrollTop === "number") host.scrollTop = 0;
          });
          var pageInfo = document.createElement("span");
          pageInfo.className = "bot-cards-page-info";
          pageInfo.textContent = "第 " + pageData.page + " / " + pageData.totalPages + " 页";
          var nextBtn = document.createElement("button");
          nextBtn.type = "button";
          nextBtn.className = "bot-cards-page-btn";
          nextBtn.textContent = "下一页";
          nextBtn.disabled = pageData.page >= pageData.totalPages;
          nextBtn.addEventListener("click", function () {
            if (botCardsState.page >= pageData.totalPages) return;
            botCardsState.page += 1;
            drawBotCardsPage();
            if (typeof host.scrollTop === "number") host.scrollTop = 0;
          });
          pagerHost.appendChild(prevBtn);
          pagerHost.appendChild(pageInfo);
          pagerHost.appendChild(nextBtn);
        }
      }

      var filterComposing = false;
      function applyBotCardsFilter() {
        botCardsState.query = filterInput.value || "";
        botCardsState.page = 1;
        drawBotCardsPage();
      }
      filterInput.addEventListener("compositionstart", function () { filterComposing = true; });
      filterInput.addEventListener("compositionend", function () {
        filterComposing = false;
        applyBotCardsFilter();
      });
      filterInput.addEventListener("input", function (event) {
        if (filterComposing || (event && event.isComposing)) return;
        applyBotCardsFilter();
      });

      drawBotCardsPage();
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

  function botCard(bot, gen, allBots) {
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
    var kind = app.mbotTypeLabel(bot);
    if (kind) tags.push(kind);
    var provider = bot.llm_provider_official ? "官方服务" : (typeof bot.llm_provider === "string" ? bot.llm_provider.trim() : "");
    if (provider) tags.push("服务商：" + provider);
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
      var nextName = name.value.trim();
      var nextDesc = desc.value.trim();
      var nextColor = look.color();
      var nextShape = look.shape();
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id), {
        name: nextName,
        description: nextDesc,
        color: nextColor,
        shape: nextShape
      }, "PATCH").then(function (res) {
        if (gen !== settingsGen) return;
        if (!res || res.status >= 400) { save.textContent = "没有保存成功"; return; }
        bot.name = nextName;
        bot.description = nextDesc;
        bot.color = nextColor;
        bot.shape = nextShape;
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
          if (Array.isArray(allBots)) {
            for (var ai = 0; ai < allBots.length; ai++) {
              if (allBots[ai]) allBots[ai].primary = allBots[ai].id === bot.id;
            }
          } else {
            bot.primary = true;
          }
          primary.textContent = "已设为主机器人";
          primary.disabled = true;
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
    if (!bot.node_id && (bot.desktop_mode === "isolated" || bot.desktop_mode === "shared")) {
      var modeRow = document.createElement("div");
      modeRow.className = "bot-mode-row";
      var modeLabel = document.createElement("span");
      modeLabel.className = "bot-mode-label";
      modeLabel.textContent = "电脑模式";
      var modeSeg = document.createElement("div");
      modeSeg.className = "settings-seg";
      var currentMode = bot.desktop_mode;
      var modeStatus = document.createElement("span");
      modeStatus.className = "settings-save-result";
      var modeButtons = [];
      [
        { id: "isolated", label: "独立云电脑" },
        { id: "shared", label: "共享云电脑" }
      ].forEach(function (opt) {
        var b = document.createElement("button");
        b.type = "button";
        b.className = opt.id === currentMode ? "is-active" : "";
        b.textContent = opt.label;
        b.addEventListener("click", function () {
          if (opt.id === currentMode) return;
          modeButtons.forEach(function (pair) { pair.el.disabled = true; });
          modeStatus.textContent = "正在切换…";
          modeStatus.classList.remove("is-error");
          dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/desktop-mode", { desktop_mode: opt.id }, "PUT").then(function (r) {
            if (gen !== settingsGen) return;
            modeButtons.forEach(function (pair) { pair.el.disabled = false; });
            if (!r || r.status >= 400) {
              modeStatus.textContent = mbotErrMessage(r, "切换失败");
              modeStatus.classList.add("is-error");
              return;
            }
            currentMode = opt.id;
            bot.desktop_mode = opt.id;
            modeButtons.forEach(function (pair) {
              pair.el.classList.toggle("is-active", pair.id === currentMode);
            });
            modeStatus.textContent = "已切换为" + opt.label;
            loadBots();
          }).catch(function () {
            if (gen !== settingsGen) return;
            modeButtons.forEach(function (pair) { pair.el.disabled = false; });
            modeStatus.textContent = "切换失败";
            modeStatus.classList.add("is-error");
          });
        });
        modeButtons.push({ id: opt.id, el: b });
        modeSeg.appendChild(b);
      });
      modeRow.appendChild(modeLabel);
      modeRow.appendChild(modeSeg);
      modeRow.appendChild(modeStatus);
      card.appendChild(modeRow);
    }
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
  app.mbotErrMessage = mbotErrMessage;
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
        if (channel.id === "weixin" || channel.id === "qqbot") {
          var qrBtn = document.createElement("button");
          qrBtn.type = "button";
          qrBtn.textContent = "扫码绑定";
          var qrBox = document.createElement("div");
          qrBox.className = "im-qr-box hidden";
          var qrPollTimer = null;
          var qrActive = false;

          function stopQR() {
            qrActive = false;
            if (qrPollTimer) {
              clearTimeout(qrPollTimer);
              qrPollTimer = null;
            }
          }

          qrBtn.addEventListener("click", function () {
            stopQR();
            qrBtn.disabled = true;
            qrBox.textContent = "";
            qrBox.classList.remove("hidden");
            var st = document.createElement("p");
            st.className = "im-qr-status";
            st.textContent = "正在获取扫码授权…";
            qrBox.appendChild(st);
            var startPath = "/api/v1/bots/im-settings/" + channel.id + "/qr/start";
            var pollPath = "/api/v1/bots/im-settings/" + channel.id + "/qr/poll";
            dataJSON(startPath, {}, "POST").then(function (r) {
              if (gen !== settingsGen) return;
              qrBtn.disabled = false;
              if (!r || r.status >= 400 || !r.data || !r.data.qrcode_token) {
                st.textContent = mbotErrMessage(r, "获取二维码失败");
                st.classList.add("is-error");
                return;
              }
              var token = String(r.data.qrcode_token);
              var qrImgSrc = String(r.data.qrcode_image || r.data.qrcode_img || "");
              var qrUrl = String(r.data.qrcode_url || "");
              qrBox.textContent = "";
              if (qrImgSrc && qrImgSrc.indexOf("data:image/") === 0) {
                var img = document.createElement("img");
                img.className = "im-qr-img";
                img.src = qrImgSrc;
                img.alt = channel.label + " 扫码绑定";
                qrBox.appendChild(img);
              }
              if (qrUrl) {
                var link = document.createElement("a");
                link.className = "im-qr-link";
                link.href = qrUrl;
                link.target = "_blank";
                link.rel = "noopener noreferrer";
                link.textContent = "打开 " + channel.label + " 扫码授权页";
                qrBox.appendChild(link);
              }
              var statusLine = document.createElement("p");
              statusLine.className = "im-qr-status";
              statusLine.textContent = "请使用手机" + channel.label + "扫码并确认…";
              qrBox.appendChild(statusLine);
              var cancelRow = document.createElement("div");
              cancelRow.className = "settings-row";
              var cancelBtn = document.createElement("button");
              cancelBtn.type = "button";
              cancelBtn.textContent = "取消扫码";
              cancelBtn.addEventListener("click", function () {
                stopQR();
                qrBox.classList.add("hidden");
              });
              cancelRow.appendChild(cancelBtn);
              qrBox.appendChild(cancelRow);

              qrActive = true;
              function pollOnce() {
                if (!qrActive || gen !== settingsGen) { stopQR(); return; }
                dataJSON(pollPath, { qrcode_token: token }, "POST").then(function (pr) {
                  if (!qrActive || gen !== settingsGen) { stopQR(); return; }
                  if (!pr || pr.status >= 400) {
                    statusLine.textContent = mbotErrMessage(pr, "轮询扫码状态失败");
                    statusLine.classList.add("is-error");
                    stopQR();
                    return;
                  }
                  var pStatus = String((pr.data && pr.data.status) || "").toLowerCase();
                  if (pStatus === "confirmed" || pStatus === "success" || pStatus === "bound" || (pr.data && pr.data.bound === true)) {
                    stopQR();
                    statusLine.textContent = "绑定成功，正在刷新配置…";
                    statusLine.classList.add("is-ok");
                    renderSettings("im");
                    return;
                  }
                  if (pStatus === "expired" || pStatus === "cancelled" || pStatus === "canceled" || pStatus === "failed") {
                    stopQR();
                    statusLine.textContent = "二维码已过期或取消，请重新获取。";
                    statusLine.classList.add("is-error");
                    return;
                  }
                  if (pStatus === "scanned" || pStatus === "scaned") {
                    statusLine.textContent = "已扫码，请在手机上点击确认…";
                  }
                  qrPollTimer = setTimeout(pollOnce, 2500);
                }).catch(function () {
                  if (!qrActive || gen !== settingsGen) { stopQR(); return; }
                  qrPollTimer = setTimeout(pollOnce, 3500);
                });
              }
              qrPollTimer = setTimeout(pollOnce, 2000);
            }).catch(function () {
              if (gen !== settingsGen) return;
              qrBtn.disabled = false;
              st.textContent = "网络异常，获取二维码失败";
              st.classList.add("is-error");
            });
          });
          actions.appendChild(qrBtn);
          actions.appendChild(result);
          card.appendChild(actions);
          card.appendChild(qrBox);
          return card;
        }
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

  // ── 对话风格（bot soul / memory 与版本回滚） ──

  function renderStyleSettings(body, gen) {
    var bot = app.selectedBot();
    if (!bot || mbotIsCollabBotId(bot.id)) {
      body.appendChild(mbotSettingsIntro("先在左侧列表里选一个机器人，再查看或调整它的对话风格。"));
      return;
    }
    var botId = bot.id;
    body.appendChild(mbotSettingsIntro("正在编辑「" + (bot.name || botId) + "」的对话风格（人设与长期记忆）。每次保存都会生成新版本，可随时一键回滚。"));
    dataJSON("/api/v1/bots/" + encodeURIComponent(botId) + "/style").then(function (res) {
      if (gen !== settingsGen) return;
      if (res.status >= 400) {
        body.appendChild(mbotSettingsFail(mbotErrMessage(res, "读不到对话风格")));
        return;
      }
      var view = res.data || {};
      var cur = view.current || {};
      var card = document.createElement("div");
      card.className = "settings-card is-form";
      var head = document.createElement("div");
      head.className = "settings-card-title";
      head.textContent = "当前风格";
      var verChip = document.createElement("span");
      verChip.className = "settings-status is-ok";
      verChip.textContent = cur.version ? ("v" + cur.version) : "默认";
      head.appendChild(verChip);
      if (cur.updated_at) {
        var tsChip = document.createElement("span");
        tsChip.className = "settings-status";
        tsChip.textContent = mbotClock(cur.updated_at);
        head.appendChild(tsChip);
      }
      card.appendChild(head);
      var soulInput = document.createElement("textarea");
      soulInput.rows = 6;
      soulInput.placeholder = "描述机器人的语气、角色、回复结构与工作习惯…";
      soulInput.value = typeof cur.soul === "string" ? cur.soul : "";
      card.appendChild(mbotSettingsField("人设与风格（Soul）", soulInput));
      var memInput = document.createElement("textarea");
      memInput.rows = 4;
      memInput.placeholder = "补充机器人需要长期记住的背景约定（可选）…";
      memInput.value = typeof cur.memory === "string" ? cur.memory : "";
      card.appendChild(mbotSettingsField("风格记忆（Memory）", memInput));
      var actions = document.createElement("div");
      actions.className = "settings-row";
      var saveBtn = document.createElement("button");
      saveBtn.type = "button";
      saveBtn.className = "primary";
      saveBtn.textContent = "保存风格";
      var result = document.createElement("span");
      result.className = "settings-save-result";
      saveBtn.addEventListener("click", function () {
        saveBtn.disabled = true;
        result.textContent = "";
        result.classList.remove("is-error");
        dataJSON("/api/v1/bots/" + encodeURIComponent(botId) + "/style", {
          soul: soulInput.value,
          memory: memInput.value
        }, "PUT").then(function (put) {
          if (gen !== settingsGen) return;
          saveBtn.disabled = false;
          if (put.status >= 400) {
            result.textContent = mbotErrMessage(put, "保存失败");
            result.classList.add("is-error");
            return;
          }
          renderSettings("style");
        }).catch(function () {
          if (gen !== settingsGen) return;
          saveBtn.disabled = false;
          result.textContent = "网络不通，请再试一次";
          result.classList.add("is-error");
        });
      });
      actions.appendChild(saveBtn);
      actions.appendChild(result);
      card.appendChild(actions);
      body.appendChild(card);
      var history = Array.isArray(view.history) ? view.history : [];
      if (history.length) {
        var histCard = document.createElement("div");
        histCard.className = "settings-card is-form";
        var histTitle = document.createElement("div");
        histTitle.className = "settings-card-title";
        histTitle.textContent = "历史版本（" + history.length + "）";
        histCard.appendChild(histTitle);
        for (var hi = 0; hi < history.length; hi++) {
          (function (item) {
            var row = document.createElement("div");
            row.className = "style-history-row";
            var info = document.createElement("div");
            info.className = "style-history-info";
            var titleEl = document.createElement("strong");
            titleEl.textContent = "版本 v" + item.version + (item.updated_at ? (" · " + mbotClock(item.updated_at)) : "");
            var previewEl = document.createElement("p");
            previewEl.className = "capability-detail";
            previewEl.textContent = mbotClip(item.soul || item.memory || "（空）", 88);
            info.appendChild(titleEl);
            info.appendChild(previewEl);
            row.appendChild(info);
            var rb = document.createElement("button");
            rb.type = "button";
            rb.textContent = "回滚到此版";
            rb.addEventListener("click", function () {
              if (!mbotConfirm("确定回滚到版本 v" + item.version + " 吗？")) return;
              rb.disabled = true;
              dataJSON("/api/v1/bots/" + encodeURIComponent(botId) + "/style/rollback", { version: item.version }, "POST").then(function (r) {
                if (gen !== settingsGen) return;
                if (r.status >= 400) { rb.disabled = false; return; }
                renderSettings("style");
              }).catch(function () { if (gen === settingsGen) rb.disabled = false; });
            });
            row.appendChild(rb);
            histCard.appendChild(row);
          })(history[hi]);
        }
        body.appendChild(histCard);
      }
      if (view.default_soul) {
        var defDetails = document.createElement("details");
        defDetails.className = "tech";
        var defSum = document.createElement("summary");
        defSum.textContent = "查看默认风格模板";
        var defPre = document.createElement("pre");
        defPre.textContent = String(view.default_soul);
        defDetails.appendChild(defSum);
        defDetails.appendChild(defPre);
        body.appendChild(defDetails);
      }
    }).catch(function () {
      if (gen !== settingsGen) return;
      body.appendChild(mbotSettingsFail("读不到对话风格"));
    });
  }

  function renderSettings(page) {
    var gen = ++settingsGen;
    var pages = mbotSettingsPages();
    var current = page || "account";
    if (current !== "friends") state.collabSettingsDraw = null;
    var nav = $("settings-nav");
    nav.textContent = "";
    var lastGroup = "";
    pages.forEach(function (item) {
      if (item.group && item.group !== lastGroup) {
        lastGroup = item.group;
        var groupEl = document.createElement("div");
        groupEl.className = "settings-nav-group";
        groupEl.textContent = item.group;
        nav.appendChild(groupEl);
      }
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
    if (current === "friends") {
      if (app.renderCollabSettings) app.renderCollabSettings(body, gen);
      return;
    }
    if (current === "bots") {
      renderBotCards(body, gen);
      return;
    }
    if (current === "style") {
      renderStyleSettings(body, gen);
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
                app.invalidateProfileChips();
                body.textContent = "云端画像已清空。";
                app.renderThreadSuggestions();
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
      renderComputerSettings(body, gen);
      return;
    }
    if (current === "network") {
      renderNetworkSettings(body, gen);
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

  function renderComputerSettings(body, gen) {
    // 1) 云端电脑运维卡片（重启 / 重置）
    var opsCard = document.createElement("div");
    opsCard.className = "settings-card is-form";
    var opsTitle = document.createElement("div");
    opsTitle.className = "settings-card-title";
    opsTitle.textContent = "云端电脑管理";
    opsCard.appendChild(opsTitle);
    var opsMeta = document.createElement("p");
    opsMeta.className = "settings-note";
    opsMeta.textContent = "可重启或重置当前账号分配的云端电脑实例。";
    opsCard.appendChild(opsMeta);
    var opsBody = document.createElement("div");
    opsBody.className = "computer-ops-body";
    opsCard.appendChild(opsBody);
    var opsResult = document.createElement("p");
    opsResult.className = "settings-save-result";
    opsCard.appendChild(opsResult);

    dataJSON("/api/v1/bots/desktop-computer").then(function (res) {
      if (gen !== settingsGen) return;
      if (!res || res.status >= 400 || !res.data || typeof res.data !== "object") {
        opsCard.classList.add("hidden");
        return;
      }
      var info = res.data;
      if (info.intranet) {
        var tag = document.createElement("span");
        tag.className = "settings-status";
        tag.textContent = "内网环境";
        opsTitle.appendChild(tag);
      }
      var actionsRow = document.createElement("div");
      actionsRow.className = "settings-card-actions";

      function runComputerAction(path, payload, busyLabel, doneLabel, btn) {
        btn.disabled = true;
        opsResult.textContent = busyLabel;
        opsResult.classList.remove("is-error");
        dataJSON(path, payload, "POST").then(function (r) {
          if (gen !== settingsGen) return;
          btn.disabled = false;
          if (r && r.status === 409 && !payload.force) {
            var busyMsg = (r.data && (r.data.message || r.data.error)) || "当前有任务正在运行";
            if (mbotConfirm(busyMsg + "。是否强制执行？")) {
              var forced = Object.assign({}, payload, { force: true });
              runComputerAction(path, forced, busyLabel, doneLabel, btn);
              return;
            }
            opsResult.textContent = "已取消操作";
            return;
          }
          if (!r || r.status >= 400) {
            opsResult.textContent = mbotErrMessage(r, "操作失败");
            opsResult.classList.add("is-error");
            return;
          }
          opsResult.textContent = doneLabel;
          opsResult.classList.remove("is-error");
        }).catch(function () {
          if (gen !== settingsGen) return;
          btn.disabled = false;
          opsResult.textContent = "网络异常，请稍后重试";
          opsResult.classList.add("is-error");
        });
      }

      if (info.restart_allowed !== false) {
        var restartBtn = document.createElement("button");
        restartBtn.type = "button";
        restartBtn.textContent = "重启云端电脑";
        restartBtn.addEventListener("click", function () {
          if (!mbotConfirm("确认重启云端电脑吗？正在打开的窗口将会关闭。")) return;
          runComputerAction("/api/v1/bots/desktop-computer/restart", { force: false }, "正在重启云端电脑…", "已发送重启指令，请稍候重新连接。", restartBtn);
        });
        actionsRow.appendChild(restartBtn);
      }
      opsBody.appendChild(actionsRow);

      if (info.reset_allowed) {
        var resetBox = document.createElement("div");
        resetBox.className = "computer-reset-box";
        var resetLabel = document.createElement("p");
        resetLabel.className = "settings-field-label";
        resetLabel.textContent = "重置方式";
        resetBox.appendChild(resetLabel);

        var selectedKind = "software";
        var kinds = [
          { id: "software", title: "软件重置", desc: "保留个人文件，重装内置应用与运行依赖" },
          { id: "system", title: "系统重置", desc: "还原系统环境与已安装软件" },
          { id: "factory", title: "恢复出厂", desc: "清空全部数据并重新初始化实例" }
        ];
        var kindGroup = document.createElement("div");
        kindGroup.className = "reset-kind-group";
        var kindBtns = [];
        kinds.forEach(function (item) {
          var opt = document.createElement("button");
          opt.type = "button";
          opt.className = "reset-kind-option" + (item.id === selectedKind ? " is-active" : "");
          var strong = document.createElement("strong");
          strong.textContent = item.title;
          var small = document.createElement("span");
          small.textContent = item.desc;
          opt.appendChild(strong);
          opt.appendChild(small);
          opt.addEventListener("click", function () {
            selectedKind = item.id;
            kindBtns.forEach(function (pair) {
              pair.el.classList.toggle("is-active", pair.id === selectedKind);
            });
          });
          kindBtns.push({ id: item.id, el: opt });
          kindGroup.appendChild(opt);
        });
        resetBox.appendChild(kindGroup);

        var resetBtn = document.createElement("button");
        resetBtn.type = "button";
        resetBtn.className = "danger";
        resetBtn.textContent = "执行重置";
        resetBtn.addEventListener("click", function () {
          var chosen = kinds.filter(function (k) { return k.id === selectedKind; })[0];
          var label = chosen ? chosen.title : selectedKind;
          if (!mbotConfirm("确认执行「" + label + "」吗？此操作不可撤销。")) return;
          runComputerAction("/api/v1/bots/desktop-computer/reset", { force: false, kind: selectedKind }, "正在执行" + label + "…", "已提交" + label + "请求，实例将自动重建。", resetBtn);
        });
        resetBox.appendChild(resetBtn);
        opsBody.appendChild(resetBox);
      }
    }).catch(function () {
      if (gen !== settingsGen) return;
      opsCard.classList.add("hidden");
    });
    body.appendChild(opsCard);

    // 2) 可选电脑节点列表
    var nodesWrap = document.createElement("div");
    nodesWrap.className = "settings-card";
    var nodesTitle = document.createElement("div");
    nodesTitle.className = "settings-card-title";
    nodesTitle.textContent = "可用电脑节点";
    nodesWrap.appendChild(nodesTitle);
    var nodesList = document.createElement("div");
    nodesList.className = "settings-rows";
    nodesWrap.appendChild(nodesList);
    body.appendChild(nodesWrap);

    dataJSON("/api/v1/bots/desktop-node").then(function (res) {
      if (gen !== settingsGen) return;
      var rows = mbotSelectableComputers((res.data && (res.data.items || res.data.nodes)) || res.data || []);
      if (!rows.length) {
        var none = document.createElement("p");
        none.className = "settings-note";
        none.textContent = "还没有可以选的电脑。";
        nodesList.appendChild(none);
        return;
      }
      for (var i = 0; i < rows.length; i++) {
        var line = document.createElement("div");
        line.className = "computer-node-row";
        var nameSpan = document.createElement("span");
        nameSpan.textContent = rows[i].name || rows[i].id || rows[i].server_id || "";
        line.appendChild(nameSpan);
        if (rows[i].server_id && rows[i].name && rows[i].server_id !== rows[i].name) {
          var sub = document.createElement("span");
          sub.className = "settings-role-note";
          sub.textContent = rows[i].server_id;
          line.appendChild(sub);
        }
        nodesList.appendChild(line);
      }
    }).catch(function () {
      if (gen !== settingsGen) return;
      nodesList.textContent = "读不到可用电脑列表";
    });
  }

  function renderNetworkSettings(body, gen) {
    var bot = app.selectedBot();
    var note = document.createElement("p");
    note.textContent = bot ? "正在看「" + (bot.name || bot.id) + "」的出网。" : "先在列表里选一个机器人。";
    body.appendChild(note);
    if (!bot) return;

    var routeLabels = {
      default: "跟随账号默认",
      direct: "直连",
      smart: "智能分流",
      proxy: "系统代理",
      custom: "自定义代理",
      relay: "本机中继"
    };
    var routeOptions = [
      { id: "default", title: "跟随账号默认", desc: "沿用当前账号级的默认出网策略" },
      { id: "direct", title: "直连", desc: "直接访问公网，不经过代理" },
      { id: "smart", title: "智能分流", desc: "国内直连，海外地址自动走代理" },
      { id: "proxy", title: "系统代理", desc: "全部流量走租户预设的代理服务" },
      { id: "custom", title: "自定义代理", desc: "指定专属 HTTP / SOCKS5 代理地址" },
      { id: "relay", title: "本机中继", desc: "经由在线的本机客户端转发流量" }
    ];

    var card = document.createElement("div");
    card.className = "settings-card is-form";

    var statusBar = document.createElement("div");
    statusBar.className = "net-status-bar";
    card.appendChild(statusBar);

    var selectedRoute = "default";
    var locked = false;

    var grid = document.createElement("div");
    grid.className = "net-route-grid";
    var optionButtons = [];

    var proxyRow = document.createElement("div");
    proxyRow.className = "net-proxy-row hidden";
    var proxyLabel = document.createElement("label");
    proxyLabel.className = "settings-field-label";
    proxyLabel.textContent = "代理服务器地址";
    var proxyInput = document.createElement("input");
    proxyInput.type = "text";
    proxyInput.placeholder = "输入代理地址（支持 HTTP / SOCKS5 协议）";
    proxyLabel.appendChild(proxyInput);
    proxyRow.appendChild(proxyLabel);

    function syncRouteUI() {
      optionButtons.forEach(function (item) {
        item.el.classList.toggle("is-active", item.id === selectedRoute);
        item.el.disabled = locked;
      });
      proxyRow.classList.toggle("hidden", selectedRoute !== "custom");
      proxyInput.disabled = locked;
      save.disabled = locked;
    }

    routeOptions.forEach(function (opt) {
      var btn = document.createElement("button");
      btn.type = "button";
      btn.className = "net-route-option" + (opt.id === selectedRoute ? " is-active" : "");
      var strong = document.createElement("strong");
      strong.textContent = opt.title;
      var desc = document.createElement("span");
      desc.textContent = opt.desc;
      btn.appendChild(strong);
      btn.appendChild(desc);
      btn.addEventListener("click", function () {
        if (locked) return;
        selectedRoute = opt.id;
        syncRouteUI();
      });
      optionButtons.push({ id: opt.id, el: btn });
      grid.appendChild(btn);
    });
    card.appendChild(grid);
    card.appendChild(proxyRow);

    var actions = document.createElement("div");
    actions.className = "settings-card-actions";
    var save = document.createElement("button");
    save.type = "button";
    save.className = "primary";
    save.textContent = "保存";
    var result = document.createElement("p");
    result.className = "settings-save-result";

    function renderBadges(data) {
      statusBar.textContent = "";
      if (!data || typeof data !== "object") return;
      if (data.effective_route) {
        var eff = document.createElement("span");
        eff.className = "net-badge is-ok";
        eff.textContent = "当前生效：" + (routeLabels[data.effective_route] || data.effective_route);
        statusBar.appendChild(eff);
      }
      if (data.shared_desktop) {
        var sh = document.createElement("span");
        sh.className = "net-badge";
        sh.textContent = "共享实例";
        statusBar.appendChild(sh);
      }
      if (data.locked) {
        var lk = document.createElement("span");
        lk.className = "net-badge is-warn";
        lk.textContent = "管理员已锁定";
        statusBar.appendChild(lk);
      }
      if (data.applied === false) {
        var na = document.createElement("span");
        na.className = "net-badge is-warn";
        na.textContent = data.warning ? ("未生效：" + data.warning) : "独立路由暂未生效，已回退默认";
        statusBar.appendChild(na);
      }
    }

    save.addEventListener("click", function () {
      if (locked) return;
      var payload = { route: selectedRoute };
      if (selectedRoute === "custom") {
        var url = proxyInput.value.trim();
        if (!url) {
          result.textContent = "请填写自定义代理地址";
          result.classList.add("is-error");
          return;
        }
        payload.proxy_url = url;
      }
      save.disabled = true;
      dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network", payload, "PUT").then(function (res) {
        if (gen !== settingsGen) return;
        save.disabled = locked;
        var code = (res.data && res.data.code) || mbotNetworkFailure(res.status);
        result.textContent = mbotNetworkCopy(res.status, code);
        result.classList.toggle("is-error", res.status >= 400);
        if (res.status < 400 && res.data) {
          renderBadges(res.data);
        }
      }).catch(function () {
        if (gen !== settingsGen) return;
        save.disabled = locked;
        result.textContent = "保存失败，请检查网络";
        result.classList.add("is-error");
      });
    });

    actions.appendChild(save);
    card.appendChild(actions);
    card.appendChild(result);
    body.appendChild(card);

    dataJSON("/api/v1/bots/" + encodeURIComponent(bot.id) + "/network").then(function (res) {
      if (gen !== settingsGen || !res || !res.data) return;
      if (res.data.route) selectedRoute = res.data.route;
      if (typeof res.data.proxy_url === "string") proxyInput.value = res.data.proxy_url;
      locked = Boolean(res.data.locked);
      renderBadges(res.data);
      syncRouteUI();
    }).catch(function () {});
  }

  function loadBots() {
    dataJSON("/api/v1/bots").then(function (res) {
      state.bots = (res.data && (res.data.items || res.data.bots)) || [];
      state.desktopQuota = (res.data && res.data.desktop_quota) || null;
      if (app.applyCollabBots) app.applyCollabBots();
      app.renderBots();
      app.updateComputerButton();
    }).catch(function () {});
  }

  // ───────── 添加机器人 ─────────
  // POST /api/v1/bots 与图形界面同一条路：名称必填，备注可选，运行位置
  // 默认云端，选了节点就带 node_id。建完刷新列表并把新机器人选中。

  function openBotCreate() {
    var overlay = $("bot-create");
    overlay.classList.remove("hidden");
    // A successful create leaves the button disabled while the overlay closes;
    // the next open starts a fresh submission and must enable it again.
    $("bot-create-submit").disabled = false;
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
        if (app.applyCollabBots) app.applyCollabBots();
        app.renderBots();
        app.updateComputerButton();
        if (created.id) app.selectBot(created.id);
      }).catch(function () {
        loadBots();
      });
    }).catch(function () {
      submit.disabled = false;
      error.textContent = "网络不通，请再试一次";
    });
  });

  function openSettingsPage(page) {
    var overlay = $("settings");
    if (!overlay) return;
    if (overlay.classList.contains("hidden")) {
      botCardsState.query = "";
      botCardsState.page = 1;
    }
    overlay.classList.remove("hidden");
    renderSettings(page || "account");
    focusFirst(overlay, [".settings-item", "button"]);
  }

  function loadSidebarCredits() {
    var box = $("list-credits");
    var valEl = $("list-credits-value");
    var lblEl = $("list-credits-label");
    if (!box || !valEl) return;
    dataJSON("/api/v1/bots/credits").then(function (res) {
      if (!res || res.status >= 400 || !res.data) { box.classList.add("hidden"); return; }
      var info = typeof mbotFormatCreditBalance === "function" ? mbotFormatCreditBalance(res.data) : null;
      if (!info || !info.show) { box.classList.add("hidden"); return; }
      if (lblEl && info.label) lblEl.textContent = info.label;
      valEl.textContent = info.value || "";
      if (box.dataset) box.dataset.notice = info.notice || "";
      box.classList.remove("hidden");
    }).catch(function () {});
  }

  var listCreditsOpen = $("list-credits-open");
  if (listCreditsOpen) {
    listCreditsOpen.addEventListener("click", function () {
      state.lastFocus = listCreditsOpen;
      openSettingsPage("credits");
    });
  }

  $("open-settings").addEventListener("click", function () {
    state.lastFocus = $("open-settings");
    openSettingsPage("account");
  });
  $("settings-close").addEventListener("click", function () {
    $("settings").classList.add("hidden");
    restoreFocus();
  });


    app.mbotConfirm = mbotConfirm;
    app.formatScheduleTiming = formatScheduleTiming;
    app.renderSettings = renderSettings;
    app.openSettingsPage = openSettingsPage;
    app.loadSidebarCredits = loadSidebarCredits;
    app.loadBots = loadBots;
  };
})(typeof window !== "undefined" ? window : globalThis);
