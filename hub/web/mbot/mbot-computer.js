// SYS-06 domain module: desktop stream, computer tabs, tasks, schedules & artifacts.
(function (root) {
  "use strict";
  root.__mbotModules = root.__mbotModules || {};
  root.__mbotModules.computer = function (app) {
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
    if (state.pictureAudio) {
      state.pictureAudio.pause();
      state.pictureAudio.removeAttribute("src");
      try { state.pictureAudio.load(); } catch (err) {}
      state.pictureAudio = null;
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
  function attachH264(canvas, socket, botId, onDead, isAndroid) {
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
    var lastKeyReq = 0;
    var silentTimer = 0;
    var staleTimer = 0;
    function requestKey(reason) {
      var now = Date.now();
      if (now - lastKeyReq < 500) return;
      lastKeyReq = now;
      send("request_keyframe", reason ? { reason: reason } : {});
    }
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
      var flush = function () {
        flushQueued = false;
        if (!pending.length) return;
        var batch = pending;
        pending = [];
        send("input", { events: batch });
      };
      if (typeof queueMicrotask === "function") queueMicrotask(flush);
      else window.setTimeout(flush, 0);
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
              frame.close();
            }
          },
          error: function () { resetDecoder(); requestKey("decoder_error"); }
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
      if (needKey && !h.key) { requestKey("missing_key"); return; }
      if (decoder.decodeQueueSize > 4 && !h.key) { needKey = true; requestKey("decoder_busy"); return; }
      if (h.key) needKey = false;
      try {
        decoder.decode(new EncodedVideoChunk({
          type: h.key ? "key" : "delta",
          timestamp: h.ts || 0,
          data: data
        }));
        if (typeof h.seq === "number") send("frame_ack", { seq: h.seq });
      } catch (err) { resetDecoder(); requestKey("decoder_error"); }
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
      } else if (message.type === "clipboard" && typeof message.text === "string") {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(message.text).catch(function () {});
        }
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
    canvas.style.touchAction = "none";
    canvas.addEventListener("contextmenu", function (event) {
      if (event.preventDefault) event.preventDefault();
    });
    canvas.addEventListener("pointerdown", function (event) {
      if (!inputOn) return;
      if (canvas.focus) canvas.focus();
      try { if (canvas.setPointerCapture) canvas.setPointerCapture(event.pointerId); } catch (err) {}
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
    canvas.addEventListener("pointercancel", function () {
      if (!inputOn) return;
      queue({ t: "release" });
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
    }, { passive: false });
    canvas.addEventListener("keydown", function (event) {
      if (!inputOn) return;
      var code = mbotH264KeyCode(event.code, isMac);
      if (!code) return;
      if (event.preventDefault) event.preventDefault();
      held[code] = true;
      queue({ t: "key", code: code, down: true });
      if (isAndroid && !event.ctrlKey && !event.metaKey && !event.altKey && event.key && event.key.length === 1) {
        queue({ t: "text", text: event.key });
      }
    });
    canvas.addEventListener("keyup", function (event) {
      if (!inputOn) return;
      var code = mbotH264KeyCode(event.code, isMac);
      if (!code) return;
      if (event.preventDefault) event.preventDefault();
      delete held[code];
      queue({ t: "key", code: code, down: false });
      if ((event.ctrlKey || event.metaKey) && (event.code === "KeyC" || event.code === "KeyX")) {
        window.setTimeout(function () { send("clipboard_get"); }, 250);
      }
    });
    var onBlur = function () { releaseHeld(); };
    var onPaste = function (event) {
      if (!inputOn || document.activeElement !== canvas) return;
      var text = (event.clipboardData && event.clipboardData.getData("text/plain")) || "";
      if (text) {
        if (event.preventDefault) event.preventDefault();
        send("clipboard_set", { text: text });
      }
    };
    if (window.addEventListener) {
      window.addEventListener("blur", onBlur);
      window.addEventListener("paste", onPaste);
    }
    // 返回的清理函数把看门狗一并拆掉，并压住 onDead：closePicture 是
    // 调用方主动拆流（换机器人、接管重建），不是故障。
    return function cleanup() {
      dead = true;
      stopWatchdogs();
      if (window.removeEventListener) {
        window.removeEventListener("blur", onBlur);
        window.removeEventListener("paste", onPaste);
      }
      resetDecoder();
    };
  }

  function openComputer() {
    var bot = app.selectedBot();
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
      if (view.desktop_state === "occupied" && !view.novnc_url) {
        setStageStatusCopy("占用中");
        setLeaseBadge(bot.id, "");
        showComputerNote("computer-lock", "");
        showComputerNote("computer-attention", mbotWatchAttention(view));
        showStageNote("这台硬件电脑正在被其他任务使用，待其完成后可自动接续");
        updateComputerBar();
        return;
      }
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
      var socketURL = mbotHandoffSocket(view.novnc_url, window.location.href, holding);
      if (pointer && !socketURL) {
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
          json(body.url, body.body).then(function () {
            window.clearTimeout(state.frameTimer);
            state.frameTimer = window.setTimeout(function () { pollFrame(bot.id); }, 200);
          });
        };
        pollFrame(bot.id);
        return;
      }
      if (!socketURL) {
        // 非 vnc 页（如本地电脑的 frame-ticket view.html）没有 /h264 可连：
        // 用 iframe 直出 gated 页本身，不再把 WS 打在截图接口上。
        if (mbotHandoffPageKind(view.novnc_url, window.location.href) === "page") {
          showHandoffFrame(view, holding);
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
      // 同步拉起与桌面视频同源的 /audio 音频流（若网关未提供则静默忽略）。
      var audioURL = "";
      try {
        var resolvedPage = new URL(view.novnc_url, window.location.href);
        var audioPath = /h264\.html$/.test(resolvedPage.pathname)
          ? resolvedPage.pathname.replace(/h264\.html$/, "audio")
          : resolvedPage.pathname.replace(/[^/]*$/, "audio");
        audioURL = resolvedPage.origin + audioPath + resolvedPage.search;
      } catch (err) {
        audioURL = "";
      }
      if (audioURL && typeof Audio === "function") {
        var audioEl = new Audio(audioURL);
        audioEl.autoplay = true;
        audioEl.onerror = function () {
          try { audioEl.pause(); audioEl.removeAttribute("src"); } catch (err) {}
        };
        var playPromise = null;
        try { playPromise = audioEl.play(); } catch (err) {}
        if (playPromise && typeof playPromise.catch === "function") {
          playPromise.catch(function () {});
        }
        state.pictureAudio = audioEl;
        canvas.addEventListener("pointerdown", function () {
          if (state.pictureAudio) {
            try {
              var p = state.pictureAudio.play();
              if (p && typeof p.catch === "function") p.catch(function () {});
            } catch (err) {}
          }
        }, { once: true });
      }
      var socket = new WebSocket(socketURL);
      state.pictureSocket = socket;
      state.h264Close = attachH264(canvas, socket, bot.id, function (kind) {
        onH264Death(bot, view, socket, kind);
      }, !!pointer);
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

  // 本地/硬件电脑的 frame-ticket 页面：用 iframe 直出 gated 网页（内部走
  // 低延迟 WebSocket /stream 流 + 双向键鼠输入）。取得控制权时切为 view_only=0。
  function showHandoffFrame(view, holding) {
    var stage = $("computer-stage");
    stage.textContent = "";
    stage.dataset.wake = "";
    var wrap = document.createElement("div");
    wrap.className = "computer-frame";
    var frame = document.createElement("iframe");
    frame.src = typeof mbotHandoffControlURL === "function"
      ? mbotHandoffControlURL(view.novnc_url, window.location.href, !!holding)
      : view.novnc_url;
    frame.title = "电脑画面";
    frame.allow = "clipboard-read; clipboard-write";
    frame.tabIndex = 0;
    wrap.appendChild(frame);
    stage.appendChild(wrap);
    if (holding && frame.focus) frame.focus();
    setStageStatusCopy(mbotStageStatus(view, holding ? "you" : ""));
    showComputerNote("computer-lock", holding ? "" : mbotReadOnlyCopy());
  }

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("message", function (event) {
      var data = event && event.data;
      if (!data || data.type !== "maclaw-host-control-revoked") return;
      var bot = app.selectedBot();
      if (!bot || !state.controlByBot[bot.id]) return;
      delete state.controlByBot[bot.id];
      delete state.leaseByBot[bot.id];
      stopControlHeartbeat();
      updateComputerBar();
      setStageStatusCopy("正在观看桌面");
      showComputerNote("computer-lock", data.reason === "idle_timeout" ? "长时间未操作，已自动交还控制权" : mbotReadOnlyCopy());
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
    $("computer-expand").classList.toggle("hidden", !(bot && app.botHasComputer(bot)));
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
    var bot = app.selectedBot();
    if (!bot || !app.botHasComputer(bot)) return;
    var botId = bot.id;
    var view = state.viewByBot[botId] || {};
    var isHostPage = mbotHandoffPageKind(view.novnc_url, window.location.href) === "page";
    // 硬件电脑是给 Bot 用的：若当前有 Bot 正在执行，不允许人类直接抢占，
    // 除非没有 Bot 在用或该任务本身在等待人类介入。
    var runs = state.runsByBot[botId] || [];
    if (isHostPage) {
      var botBusy = false;
      for (var r = 0; r < runs.length; r++) {
        if (runs[r] && runs[r].run_id && !runs[r].paused && !runs[r].waiting_for_user) {
          botBusy = true;
          break;
        }
      }
      if (botBusy) {
        setStageStatusCopy("Bot 正在操作，暂不可抢占");
        showComputerNote("computer-lock", "Bot 正在使用这台硬件电脑，待其操作完成后可接管。");
        return;
      }
    }
    // 机器人在开电脑干活的时候，接管先把它手上的活按住（跟图形界面一样
    // 用 takeover 原因暂停），交还时 Hub 自己发续作消息让它接着跑。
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
    if (canvas && canvas.focus) { canvas.focus(); return; }
    var frame = $("computer-stage").querySelector("iframe");
    if (frame && frame.focus) frame.focus();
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
    var bot = app.selectedBot();
    if (state.computerTab === "computer") {
      openComputer();
      return;
    }
    if (!state.computerOpen || !bot) return;
    if (state.computerTab === "details") renderDetailPanel();
    else if (state.computerTab === "tasks") { renderTasksPanel(); pollRuns(); loadSSHState(); }
    else if (state.computerTab === "schedules") loadSchedules();
    else if (state.computerTab === "artifacts") loadArtifacts();
  }

  function renderDetailPanel() {
    var bot = app.selectedBot();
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
    if (!mbotIsCollabBotId(bot.id) && typeof app.openSettingsPage === "function") {
      var quickWrap = document.createElement("div");
      quickWrap.className = "detail-quick-actions";
      var quickTitle = document.createElement("div");
      quickTitle.className = "detail-quick-title";
      quickTitle.textContent = "快捷管理";
      quickWrap.appendChild(quickTitle);
      var grid = document.createElement("div");
      grid.className = "detail-quick-grid";
      var shortcuts = [
        { label: "编辑机器人", page: "bots" },
        { label: "对话风格", page: "style" },
        { label: "记忆与人设", page: "memory" },
        { label: "知识库", page: "knowledge" },
        { label: "网络设置", page: "network" }
      ];
      for (var si = 0; si < shortcuts.length; si++) {
        (function (sc) {
          var btn = document.createElement("button");
          btn.type = "button";
          btn.className = "detail-quick-btn";
          btn.textContent = sc.label;
          btn.addEventListener("click", function () { app.openSettingsPage(sc.page); });
          grid.appendChild(btn);
        })(shortcuts[si]);
      }
      quickWrap.appendChild(grid);
      host.appendChild(quickWrap);
    }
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
  function applyRunsPayload(botId, data) {
    if (!botId || state.selected !== botId || state.expired) return;
    state.runsDegradedByBot = state.runsDegradedByBot || {};
    var nextItems = (data && data.items) || [];
    if (data && data.degraded) {
      state.runsDegradedByBot[botId] = true;
      // Preserve previously known remote runs/commitments during transient upstream degradation
      // without duplicating rows that share any identifier (commitment_id, run_id, or client_message_id).
      var prev = state.runsByBot[botId] || [];
      var seenKeys = {};
      var markRunKeys = function (r) {
        if (!r) return;
        if (r.commitment_id) seenKeys["c:" + String(r.commitment_id)] = true;
        if (r.run_id) seenKeys["r:" + String(r.run_id)] = true;
        if (r.client_message_id) seenKeys["m:" + String(r.client_message_id)] = true;
      };
      var hasAnyRunKey = function (r) {
        if (!r) return true;
        if (r.commitment_id && seenKeys["c:" + String(r.commitment_id)]) return true;
        if (r.run_id && seenKeys["r:" + String(r.run_id)]) return true;
        if (r.client_message_id && seenKeys["m:" + String(r.client_message_id)]) return true;
        return false;
      };
      for (var ni = 0; ni < nextItems.length; ni++) markRunKeys(nextItems[ni]);
      for (var pi = 0; pi < prev.length; pi++) {
        var pRow = prev[pi];
        if (pRow && (pRow.commitment_id || pRow.run_id || pRow.client_message_id) && !hasAnyRunKey(pRow)) {
          nextItems.push(pRow);
          markRunKeys(pRow);
        }
      }
    } else {
      state.runsDegradedByBot[botId] = false;
    }
    state.runsByBot[botId] = nextItems;
    state.runsFailures = 0;
    renderChatStatus();
    if (state.computerTab === "tasks" && state.computerOpen) renderTasksPanel();
  }
  function pollRuns() {
    window.clearTimeout(state.runsTimer);
    var bot = app.selectedBot();
    if (!bot || state.expired) return;
    if (!mbotShouldPoll(hiddenFor())) {
      if (!app.transportActive()) state.runsTimer = window.setTimeout(pollRuns, 6000);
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
        applyRunsPayload(botId, data);
        return null;
      });
    }).catch(function () {
      if (seq !== runsPollSeq || state.selected !== botId) return;
      state.runsFailures++;
    }).then(function () {
      if (seq !== runsPollSeq || state.selected !== botId || state.expired || app.transportActive()) return;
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
    var bot = app.selectedBot();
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
      if (wst === "completed" || wst === "closed" || wst === "cancelled" || wst === "canceled") continue;
      var wreason = String(wr.commitment_wait_reason || "").trim().toLowerCase();
      if (wr.waiting_for_user || wr.commitment_pending_ask || wreason === "user_input" || wreason === "manual_review") waitingTasks += 1;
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
    var host = $("panel-tasks");
    if (!bot) { host.textContent = ""; lastRenderedTasksJSON = ""; return; }
    var runs = state.runsByBot[bot.id] || [];
    var ssh = (state.sshByBot && state.sshByBot[bot.id]) || null;
    var active = typeof document !== "undefined" ? document.activeElement : null;
    var activeDraftKey = (active && active.dataset && active.dataset.taskDraftKey) ? String(active.dataset.taskDraftKey) : "";
    var activeStart = activeDraftKey && typeof active.selectionStart === "number" ? active.selectionStart : -1;
    var activeEnd = activeDraftKey && typeof active.selectionEnd === "number" ? active.selectionEnd : -1;
    var degraded = !!(state.runsDegradedByBot && state.runsDegradedByBot[bot.id]);
    var snap = "";
    try { snap = bot.id + "|" + (degraded ? "1" : "0") + "|" + JSON.stringify(runs) + "|" + JSON.stringify(ssh); } catch (e) { snap = ""; }
    if (!force && activeDraftKey && snap && snap === lastRenderedTasksJSON) {
      return;
    }
    lastRenderedTasksJSON = snap;
    host.textContent = "";
    if (degraded) {
      var warn = document.createElement("p");
      warn.className = "run-ask-hint";
      warn.textContent = "部分远端任务状态同步延迟，已保留最近一次视图，正在自动重试。";
      host.appendChild(warn);
    }
    if (!runs.length) {
      var empty = document.createElement("p");
      empty.className = "computer-empty";
      empty.textContent = "这个机器人现在没有在做的任务。";
      host.appendChild(empty);
    } else {
      for (var i = 0; i < runs.length; i++) {
        host.appendChild(computerRunRow(bot, runs[i]));
      }
    }
    renderSSHSection(host, bot, ssh);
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
  var taskSuppOpen = {};
  var taskSuppDrafts = {};
  var taskSuppBusy = {};
  var taskSuppNote = {};

  function submitTaskSupplement(bot, run, text) {
    var content = String(text || "").trim();
    var runId = String((run && run.run_id) || "").trim();
    if (!content || !runId || taskSuppBusy[runId]) return;
    taskSuppBusy[runId] = true;
    taskSuppNote[runId] = { text: "正在发送补充指令…", error: false };
    renderTasksPanel(true);
    json("/api/v1/bots/" + encodeURIComponent(bot.id) + "/runs/" + encodeURIComponent(runId) + "/supplement", { content: content }, "POST").then(function (res) {
      delete taskSuppBusy[runId];
      if (!res || res.status >= 400) {
        taskSuppNote[runId] = { text: extractTaskErr(res, "补充指令发送失败"), error: true };
        renderTasksPanel(true);
        return;
      }
      delete taskSuppDrafts[runId];
      delete taskSuppOpen[runId];
      taskSuppNote[runId] = { text: "已发送补充指令", error: false };
      renderTasksPanel(true);
      invalidateRunsPoll();
      pollRuns();
    }, function () {
      delete taskSuppBusy[runId];
      taskSuppNote[runId] = { text: "网络异常，补充指令未发出", error: true };
      renderTasksPanel(true);
    });
  }

  function loadSSHState() {
    var bot = app.selectedBot();
    if (!bot || mbotIsCollabBotId(bot.id) || state.computerTab !== "tasks" || !state.computerOpen) return;
    if (!state.sshByBot) state.sshByBot = {};
    api("/api/v1/bots/" + encodeURIComponent(bot.id) + "/ssh/state", { method: "GET" }).then(function (res) {
      if (state.selected !== bot.id || state.computerTab !== "tasks") return;
      if (!res || res.status >= 400) {
        delete state.sshByBot[bot.id];
        return;
      }
      res.json().then(function (data) {
        if (state.selected !== bot.id || state.computerTab !== "tasks") return;
        state.sshByBot[bot.id] = data || { sessions: [], background_tasks: [] };
        renderTasksPanel();
      }).catch(function () {});
    }).catch(function () {});
  }

  function renderSSHSection(host, bot, ssh) {
    if (!ssh || typeof ssh !== "object") return;
    var sessions = Array.isArray(ssh.sessions) ? ssh.sessions : [];
    var bgTasks = Array.isArray(ssh.background_tasks) ? ssh.background_tasks : [];
    if (!sessions.length && !bgTasks.length) return;

    var sec = document.createElement("div");
    sec.className = "ssh-section";

    var head = document.createElement("div");
    head.className = "ssh-section-head";
    var title = document.createElement("strong");
    title.textContent = "SSH 会话与后台进程";
    head.appendChild(title);
    var refreshBtn = document.createElement("button");
    refreshBtn.type = "button";
    refreshBtn.className = "tool-btn";
    refreshBtn.textContent = "刷新";
    refreshBtn.addEventListener("click", loadSSHState);
    head.appendChild(refreshBtn);
    sec.appendChild(head);

    sessions.forEach(function (s) {
      var card = document.createElement("div");
      card.className = "ssh-card";
      var top = document.createElement("div");
      top.className = "ssh-card-head";
      var name = document.createElement("strong");
      name.textContent = s.host_label || s.host_id || s.session_id || "SSH 会话";
      top.appendChild(name);
      if (s.status) {
        var badge = document.createElement("span");
        badge.className = "ssh-badge" + (String(s.status).toLowerCase() === "active" || String(s.status).toLowerCase() === "open" ? " is-live" : "");
        badge.textContent = s.status;
        top.appendChild(badge);
      }
      card.appendChild(top);
      if (s.last_output) {
        var out = document.createElement("p");
        out.className = "ssh-card-output";
        out.textContent = mbotClip(String(s.last_output).trim(), 120);
        card.appendChild(out);
      }
      if (s.session_id) {
        var act = document.createElement("div");
        act.className = "ssh-card-actions";
        var closeBtn = document.createElement("button");
        closeBtn.type = "button";
        closeBtn.className = "tool-btn danger";
        closeBtn.textContent = "关闭会话";
        closeBtn.addEventListener("click", function () {
          closeBtn.disabled = true;
          json("/api/v1/bots/" + encodeURIComponent(bot.id) + "/ssh/sessions/" + encodeURIComponent(s.session_id) + "/close", {}, "POST").then(function () {
            loadSSHState();
          }, function () {
            closeBtn.disabled = false;
          });
        });
        act.appendChild(closeBtn);
        card.appendChild(act);
      }
      sec.appendChild(card);
    });

    bgTasks.forEach(function (t) {
      var card = document.createElement("div");
      card.className = "ssh-card";
      var top = document.createElement("div");
      top.className = "ssh-card-head";
      var cmd = document.createElement("strong");
      cmd.textContent = mbotClip(t.command || t.task_id || "后台任务", 64);
      top.appendChild(cmd);
      if (t.status) {
        var badge = document.createElement("span");
        badge.className = "ssh-badge" + (String(t.status).toLowerCase() === "running" ? " is-live" : "");
        badge.textContent = t.status;
        top.appendChild(badge);
      }
      card.appendChild(top);
      var metaParts = [];
      if (t.task_role) metaParts.push(t.task_role);
      if (t.pid) metaParts.push("PID " + t.pid);
      if (t.started_at) metaParts.push(t.started_at);
      if (metaParts.length) {
        var meta = document.createElement("p");
        meta.className = "ssh-card-meta";
        meta.textContent = metaParts.join(" · ");
        card.appendChild(meta);
      }
      if (t.task_id) {
        var act = document.createElement("div");
        act.className = "ssh-card-actions";
        var killBtn = document.createElement("button");
        killBtn.type = "button";
        killBtn.className = "tool-btn danger";
        killBtn.textContent = "终止进程";
        killBtn.addEventListener("click", function () {
          if (typeof window !== "undefined" && typeof window.confirm === "function" && !window.confirm("确认终止该远端后台进程吗？")) return;
          killBtn.disabled = true;
          json("/api/v1/bots/" + encodeURIComponent(bot.id) + "/ssh/background-tasks/" + encodeURIComponent(t.task_id) + "/kill", {}, "POST").then(function () {
            loadSSHState();
          }, function () {
            killBtn.disabled = false;
          });
        });
        act.appendChild(killBtn);
        card.appendChild(act);
      }
      sec.appendChild(card);
    });

    host.appendChild(sec);
  }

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
    var cid = String((run && run.commitment_id) || "").trim();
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
      var rowCid = String(row.commitmentId || row.commitment_id || "").trim();
      if (cid && rowCid && rowCid !== cid) continue;
      var sameCommitment = !!cid && !!rowCid && rowCid === cid;
      var rowText = normalizeTaskAskText(row.text);
      var sameQuestion = !!q && !!rowText && (rowText === q || (q.length >= 8 && rowText.length >= 8 && (rowText.indexOf(q) >= 0 || q.indexOf(rowText) >= 0)));
      var sameOption = false;
      if (!sameCommitment && hasOptions) {
        for (var i = 0; i < row.askOptions.length; i++) {
          var optNorm = normalizeTaskAskText(row.askOptions[i]);
          if ((ans && optNorm === ans) || (ansParts.length && ansParts.indexOf(optNorm) >= 0)) {
            sameOption = true;
            break;
          }
        }
      }
      var sameHandoff = isHandoff && hasTakeover;
      if (!sameCommitment && !sameQuestion && !sameOption && !sameHandoff) continue;
      if (hasOptions) {
        row.askOptions = null;
        app.dropPart(rec, "ask");
      }
      if (sameHandoff) {
        row.takeover = false;
        app.dropPart(rec, "takeover");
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
      app.sendText(text);
      return;
    }
    if (taskReplyBusy[cid]) return;
    taskReplyBusy[cid] = true;
    taskReplyNote[cid] = { text: "正在发送回复…", error: false };
    renderTasksPanel(true);
    var msgID = "web-task-answer-" + app.chatSendSession + "-" + (++taskAnswerSeq);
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
    var isTerminal = statusClean === "completed" || statusClean === "closed" || statusClean === "cancelled" || statusClean === "canceled";
    var liveWait = (waitsOnPerson || run.waiting_for_user === true || !!pendingAsk) && !isTerminal;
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
        if (pendingAsk && pendingAsk.default_answer) {
          var defText = "未回复将默认采用「" + String(pendingAsk.default_answer).trim() + "」";
          if (pendingAsk.default_apply_at) {
            var applyMs = Date.parse(pendingAsk.default_apply_at);
            if (!isNaN(applyMs)) {
              var remSec = Math.max(0, Math.round((applyMs - Date.now()) / 1000));
              if (remSec <= 60) defText += "（即将生效）";
              else if (remSec < 3600) defText += "（约 " + Math.ceil(remSec / 60) + " 分钟后）";
              else defText += "（约 " + Math.ceil(remSec / 3600) + " 小时后）";
            }
          }
          var defHint = document.createElement("p");
          defHint.className = "run-ask-hint";
          defHint.textContent = defText;
          ask.appendChild(defHint);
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
    var rowKey = cid || String(run.run_id || "");
    var runIdClean = String(run.run_id || "").trim();
    var canSupplement = Boolean(runIdClean) && !isTerminal;
    if (!showAsk && rowKey && taskReplyNote[rowKey] && taskReplyNote[rowKey].text) {
      var rowNoteEl = document.createElement("p");
      rowNoteEl.className = "run-ask-note" + (taskReplyNote[rowKey].error ? " is-error" : "");
      rowNoteEl.textContent = taskReplyNote[rowKey].text;
      main.appendChild(rowNoteEl);
    }
    if (canSupplement && taskSuppOpen[runIdClean]) {
      var suppBusy = !!taskSuppBusy[runIdClean];
      var suppDraftKey = "supp:" + runIdClean;
      var suppBar = document.createElement("div");
      suppBar.className = "run-supplement-bar";
      var suppInput = document.createElement("input");
      suppInput.type = "text";
      suppInput.className = "run-ask-input run-supplement-input";
      suppInput.dataset.taskDraftKey = suppDraftKey;
      suppInput.placeholder = "向运行中的任务补充说明或纠偏…";
      suppInput.value = taskSuppDrafts[runIdClean] || "";
      suppInput.disabled = suppBusy;
      var suppSend = document.createElement("button");
      suppSend.type = "button";
      suppSend.className = "tool-btn run-ask-send";
      suppSend.disabled = suppBusy || !String(suppInput.value || "").trim();
      suppSend.textContent = suppBusy ? "发送中…" : "发送";
      suppInput.addEventListener("input", function () {
        taskSuppDrafts[runIdClean] = suppInput.value;
        suppSend.disabled = suppBusy || !String(suppInput.value || "").trim();
      });
      suppInput.addEventListener("keydown", function (e) {
        if (e && e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
          if (e.preventDefault) e.preventDefault();
          submitTaskSupplement(bot, run, suppInput.value);
        } else if (e && e.key === "Escape") {
          if (e.preventDefault) e.preventDefault();
          delete taskSuppOpen[runIdClean];
          renderTasksPanel(true);
        }
      });
      suppSend.addEventListener("click", function () {
        submitTaskSupplement(bot, run, suppInput.value);
      });
      var suppClose = document.createElement("button");
      suppClose.type = "button";
      suppClose.className = "tool-btn run-ask-other";
      suppClose.disabled = suppBusy;
      suppClose.textContent = "收起";
      suppClose.addEventListener("click", function () {
        delete taskSuppOpen[runIdClean];
        renderTasksPanel(true);
      });
      suppBar.appendChild(suppInput);
      suppBar.appendChild(suppClose);
      suppBar.appendChild(suppSend);
      main.appendChild(suppBar);
    }
    if (runIdClean && taskSuppNote[runIdClean] && taskSuppNote[runIdClean].text) {
      var suppNoteEl = document.createElement("p");
      suppNoteEl.className = "run-ask-note" + (taskSuppNote[runIdClean].error ? " is-error" : "");
      suppNoteEl.textContent = taskSuppNote[runIdClean].text;
      main.appendChild(suppNoteEl);
    }
    row.appendChild(main);
    var actions = document.createElement("div");
    actions.className = "run-actions";
    var userPaused = run.paused === true || waitReason === "user_pause";
    var hasRunId = Boolean(runIdClean);
    if (hasRunId || cid) {
      var rowBusy = !!(rowKey && taskReplyBusy[rowKey]);
      var pauseAction = userPaused ? "resume" : "pause";
      var pauseReq = cid
        ? mbotCommitmentAction(bot.id, cid, pauseAction)
        : mbotRunAction(bot.id, run.run_id, pauseAction);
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
            if (rowKey) taskReplyNote[rowKey] = { text: extractTaskErr(res, userPaused ? "继续任务失败" : "暂停任务失败"), error: true };
            renderTasksPanel(true);
            return;
          }
          if (rowKey) delete taskReplyNote[rowKey];
          invalidateRunsPoll();
          pollRuns();
        }, function () {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (rowKey) taskReplyNote[rowKey] = { text: "网络异常，操作未生效，请重试", error: true };
          renderTasksPanel(true);
        });
      });
      actions.appendChild(toggle);
      if (canSupplement) {
        var suppBtn = document.createElement("button");
        suppBtn.type = "button";
        suppBtn.className = "tool-btn";
        suppBtn.disabled = rowBusy;
        suppBtn.textContent = "补充指令";
        suppBtn.addEventListener("click", function () {
          taskSuppOpen[runIdClean] = !taskSuppOpen[runIdClean];
          renderTasksPanel(true);
          if (taskSuppOpen[runIdClean]) {
            var hostEl = $("panel-tasks");
            if (hostEl && typeof hostEl.querySelector === "function") {
              var inp = hostEl.querySelector('input[data-task-draft-key="supp:' + runIdClean.replace(/"/g, '\\"') + '"]');
              if (inp && typeof inp.focus === "function") inp.focus();
            }
          }
        });
        actions.appendChild(suppBtn);
      }
      if (cid && !isTerminal && String(run.status || "").toLowerCase() !== "running") {
        var prio = document.createElement("button");
        prio.type = "button";
        prio.className = "tool-btn";
        prio.disabled = rowBusy;
        prio.textContent = "优先执行";
        prio.addEventListener("click", function () {
          if (rowKey && taskReplyBusy[rowKey]) return;
          if (rowKey) taskReplyBusy[rowKey] = true;
          renderTasksPanel(true);
          var prioReq = mbotCommitmentAction(bot.id, cid, "reprioritize");
          json(prioReq.url, prioReq.body, prioReq.method).then(function (res) {
            if (rowKey) delete taskReplyBusy[rowKey];
            if (!res || res.status >= 400) {
              if (rowKey) taskReplyNote[rowKey] = { text: extractTaskErr(res, "优先执行失败"), error: true };
              renderTasksPanel(true);
              return;
            }
            if (rowKey) delete taskReplyNote[rowKey];
            invalidateRunsPoll();
            pollRuns();
          }, function () {
            if (rowKey) delete taskReplyBusy[rowKey];
            if (rowKey) taskReplyNote[rowKey] = { text: "网络异常，操作未生效，请重试", error: true };
            renderTasksPanel(true);
          });
        });
        actions.appendChild(prio);
      }
      var stop = document.createElement("button");
      stop.type = "button";
      stop.className = "tool-btn";
      stop.disabled = rowBusy;
      stop.textContent = "停止";
      stop.addEventListener("click", function () {
        if (rowKey && taskReplyBusy[rowKey]) return;
        if (rowKey) taskReplyBusy[rowKey] = true;
        renderTasksPanel(true);
        var cancelReq = cid
          ? mbotCommitmentAction(bot.id, cid, "cancel")
          : mbotRunAction(bot.id, run.run_id, "cancel");
        json(cancelReq.url, cancelReq.body, cancelReq.method).then(function (res) {
          if (rowKey) delete taskReplyBusy[rowKey];
          if (!res || res.status >= 400) {
            if (rowKey) taskReplyNote[rowKey] = { text: extractTaskErr(res, "停止任务失败"), error: true };
            renderTasksPanel(true);
            return;
          }
          if (rowKey) delete taskReplyNote[rowKey];
          if (cid) {
            resolveTaskAskInChat(bot.id, run, "");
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
    var bot = app.selectedBot();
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
    var bot = app.selectedBot();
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
      line.textContent = app.formatScheduleTiming(schedule);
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
          if (!app.mbotConfirm("删除这个定时任务？")) return;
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
    var bot = app.selectedBot();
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

  var artifactFilter = "all";

  function isPreviewableTextArtifact(file) {
    if (!file) return false;
    var mime = String(file.mime || "").toLowerCase();
    if (mime.indexOf("text/") === 0 || mime === "application/json" || mime === "application/xml" || mime === "application/javascript") return true;
    var name = String(file.name || "").toLowerCase();
    return /\.(txt|md|markdown|json|csv|tsv|log|yaml|yml|toml|ini|xml|html|htm|css|js|jsx|ts|tsx|py|go|rs|java|c|cpp|h|sh|sql)$/.test(name);
  }

  function decodeBase64UTF8(b64) {
    try {
      if (typeof atob !== "function") return "";
      var bin = atob(String(b64 || ""));
      if (typeof TextDecoder === "function" && typeof Uint8Array === "function") {
        var bytes = new Uint8Array(bin.length);
        for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
        return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
      }
      return bin;
    } catch (e) {
      return "";
    }
  }

  function renderArtifactsPanel() {
    var bot = app.selectedBot();
    var host = $("panel-artifacts");
    if (!bot) { host.textContent = ""; return; }
    var runs = state.runsByBot[bot.id] || [];
    host.textContent = "";

    var totalImages = 0;
    var totalFiles = 0;
    for (var c = 0; c < runs.length; c++) {
      var cm = runs[c] && runs[c].run_id ? state.mediaByRun[runs[c].run_id] : null;
      if (!cm) continue;
      totalImages += (cm.images && cm.images.length) || 0;
      totalFiles += (cm.files && cm.files.length) || 0;
    }
    if (totalImages + totalFiles > 0) {
      var bar = document.createElement("div");
      bar.className = "artifacts-filter-bar";
      [
        { id: "all", label: "全部 (" + (totalImages + totalFiles) + ")" },
        { id: "images", label: "图片 (" + totalImages + ")" },
        { id: "files", label: "文件 (" + totalFiles + ")" }
      ].forEach(function (tab) {
        var b = document.createElement("button");
        b.type = "button";
        b.className = "artifacts-filter-btn" + (artifactFilter === tab.id ? " is-active" : "");
        b.textContent = tab.label;
        b.addEventListener("click", function () {
          artifactFilter = tab.id;
          renderArtifactsPanel();
        });
        bar.appendChild(b);
      });
      host.appendChild(bar);
    }

    var shown = 0;
    for (var i = 0; i < runs.length && shown < 8; i++) {
      var run = runs[i];
      var media = run && run.run_id ? state.mediaByRun[run.run_id] : null;
      if (!media) continue;
      var imgs = artifactFilter === "files" ? [] : (media.images || []);
      var fls = artifactFilter === "images" ? [] : (media.files || []);
      if (!imgs.length && !fls.length) continue;
      shown++;
      var group = document.createElement("div");
      group.className = "computer-artifacts";
      group.dataset.runId = run.run_id || "";
      var title = document.createElement("p");
      title.className = "artifacts-title";
      title.textContent = mbotClip(run.task || run.run_id, 40);
      group.appendChild(title);
      for (var im = 0; im < imgs.length; im++) {
        (function (image) {
          if (!image || !image.data) return;
          var dataUrl = "data:" + (image.mime || "image/png") + ";base64," + image.data;
          var thumb = document.createElement("img");
          thumb.className = "artifact-thumb";
          thumb.alt = image.name || "产出图片";
          thumb.title = "点击查看大图";
          thumb.src = dataUrl;
          thumb.addEventListener("click", function () {
            openArtifactLightbox(dataUrl, image.name || "产出图片");
          });
          group.appendChild(thumb);
        })(imgs[im]);
      }
      for (var fi = 0; fi < fls.length; fi++) {
        (function (file) {
          if (!file || !file.data) return;
          var dataUrl = "data:" + (file.mime || "application/octet-stream") + ";base64," + file.data;
          var fileRow = document.createElement("div");
          fileRow.className = "artifact-file-row";
          var link = document.createElement("a");
          link.className = "artifact-file";
          link.textContent = file.name || "文件";
          link.href = dataUrl;
          link.setAttribute("download", file.name || "file");
          fileRow.appendChild(link);
          if (isPreviewableTextArtifact(file)) {
            var prevBtn = document.createElement("button");
            prevBtn.type = "button";
            prevBtn.className = "tool-btn artifact-preview-btn";
            prevBtn.textContent = "预览";
            prevBtn.addEventListener("click", function () {
              openArtifactTextPreview(decodeBase64UTF8(file.data), dataUrl, file.name || "文件");
            });
            fileRow.appendChild(prevBtn);
          }
          group.appendChild(fileRow);
        })(fls[fi]);
      }
      host.appendChild(group);
    }
    if (!shown) {
      var empty = document.createElement("p");
      empty.className = "computer-empty";
      empty.textContent = totalImages + totalFiles > 0 ? "当前分类下没有产出物。" : "还没有产出物。任务做完会出现在这里。";
      host.appendChild(empty);
    }
  }

  var activeLightboxText = "";

  function openArtifactLightbox(src, name) {
    var box = $("artifact-lightbox");
    var img = $("lightbox-img");
    var txt = $("lightbox-text");
    var copyBtn = $("lightbox-copy");
    var title = $("lightbox-title");
    var dl = $("lightbox-download");
    if (!box || !img) return;
    activeLightboxText = "";
    img.classList.remove("hidden");
    img.src = src;
    img.alt = name || "图片预览";
    if (txt) { txt.textContent = ""; txt.classList.add("hidden"); }
    if (copyBtn) copyBtn.classList.add("hidden");
    if (title) title.textContent = name || "图片预览";
    if (dl) {
      dl.href = src;
      dl.setAttribute("download", name || "artifact.png");
    }
    box.classList.remove("hidden");
  }

  function openArtifactTextPreview(text, dataUrl, name) {
    var box = $("artifact-lightbox");
    var img = $("lightbox-img");
    var txt = $("lightbox-text");
    var copyBtn = $("lightbox-copy");
    var title = $("lightbox-title");
    var dl = $("lightbox-download");
    if (!box || !txt) return;
    activeLightboxText = String(text || "");
    if (img) img.classList.add("hidden");
    txt.textContent = activeLightboxText || "（空文件）";
    txt.classList.remove("hidden");
    if (copyBtn) {
      copyBtn.textContent = "复制内容";
      copyBtn.classList.remove("hidden");
    }
    if (title) title.textContent = name || "文件预览";
    if (dl) {
      dl.href = dataUrl;
      dl.setAttribute("download", name || "file.txt");
    }
    box.classList.remove("hidden");
  }

  function closeArtifactLightbox() {
    var box = $("artifact-lightbox");
    if (box) box.classList.add("hidden");
  }
  var lbCopy = $("lightbox-copy");
  if (lbCopy) {
    lbCopy.addEventListener("click", function () {
      if (!activeLightboxText) return;
      if (typeof navigator !== "undefined" && navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
        navigator.clipboard.writeText(activeLightboxText).then(function () {
          lbCopy.textContent = "已复制";
          setTimeout(function () { lbCopy.textContent = "复制内容"; }, 1800);
        }).catch(function () {});
      }
    });
  }
  var lbClose = $("lightbox-close");
  if (lbClose) lbClose.addEventListener("click", closeArtifactLightbox);
  var lbOverlay = $("artifact-lightbox");
  if (lbOverlay) {
    lbOverlay.addEventListener("click", function (e) {
      if (e && e.target === lbOverlay) closeArtifactLightbox();
    });
  }

    app.stopPicture = stopPicture;
    app.openComputer = openComputer;
    app.pollFrame = pollFrame;
    app.renderComputerHead = renderComputerHead;
    app.renderChatHead = renderChatHead;
    app.stopControlHeartbeat = stopControlHeartbeat;
    app.takeComputer = takeComputer;
    app.releaseComputerControl = releaseComputerControl;
    app.handBackToBot = handBackToBot;
    app.toggleComputerExpand = toggleComputerExpand;
    app.setComputerTab = setComputerTab;
    app.refreshComputerTab = refreshComputerTab;
    app.applyRunsPayload = applyRunsPayload;
    app.pollRuns = pollRuns;
    app.liveRunsOf = liveRunsOf;
    app.closeArtifactLightbox = closeArtifactLightbox;
  };
})(typeof window !== "undefined" ? window : globalThis);
