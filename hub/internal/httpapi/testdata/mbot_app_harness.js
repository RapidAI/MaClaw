// Browser stand-in for the shipped mbot-app.js IIFE.
// This file does not decode video, map frame JSON, or build the wake request.
// Those stay in the scripts the static handler serves.
var mbotHarness = {
  calls: [],
  timers: [],
  intervals: [],
  timerSeq: 0,
  sockets: [],
  decoders: [],
  paintCount: 0,
  pending: [],
  defer: null,
  nextConversation: null,
  creditsBody: null,
  roomList: null,
  said: null,
  roomMessage: null,
  sendCodeBody: null,
  nextMessageStatus: 0,
  nextConversationStatus: 0,
  nextConversationFails: 0,
  nextConversationSave: null,
  overview: null,
  nextControl: null,
  nextHandback: null,
  nextPause: null,
  nextCancel: null,
  activeRuns: null,
  scheduleList: null,
  runImages: null,
  runFiles: null,
  collabOverview: null,
  collabNotifications: null,
  nextInviteCreate: null,
  nextInviteRespond: null,
  nextInviteDelete: null
};

function PromiseSync(executor) {
  this.state = "pending";
  this.value = undefined;
  this.queue = [];
  var self = this;
  function settle(state, value) {
    if (self.state !== "pending") return;
    self.state = state;
    self.value = value;
    var queued = self.queue;
    self.queue = [];
    for (var i = 0; i < queued.length; i++) queued[i]();
  }
  try {
    executor(function (value) { settle("fulfilled", value); }, function (err) { settle("rejected", err); });
  } catch (err) {
    settle("rejected", err);
  }
}
PromiseSync.prototype.then = function (ok, err) {
  var self = this;
  return new PromiseSync(function (resolve, reject) {
    function run() {
      var cb = self.state === "fulfilled" ? ok : err;
      if (typeof cb !== "function") {
        if (self.state === "fulfilled") resolve(self.value);
        else reject(self.value);
        return;
      }
      try {
        var out = cb(self.value);
        if (out && typeof out.then === "function") out.then(resolve, reject);
        else resolve(out);
      } catch (e) {
        reject(e);
      }
    }
    if (self.state === "pending") self.queue.push(run);
    else run();
  });
};
PromiseSync.prototype.catch = function (err) { return this.then(null, err); };

function mbotMatch(el, sel) {
  if (!el) return false;
  if (sel === "button") return el.tagName === "button";
  if (sel === "img.frame") return el.tagName === "img" && String(el.className || "").split(/\s+/).indexOf("frame") >= 0;
  var idm = /^\[data-id="([^"]*)"\]$/.exec(sel);
  if (idm) return !!(el.dataset && el.dataset.id === idm[1]);
  // 类选择器：设置表单的分段按钮等按 class 找。
  var clsm = /^\.[A-Za-z][\w-]*$/.exec(sel);
  if (clsm) return String(el.className || "").split(/\s+/).indexOf(clsm[1]) >= 0;
  return false;
}
function mbotQueryAll(el, sel) {
  var out = [];
  (function walk(node) {
    var kids = (node && node.children) || [];
    for (var i = 0; i < kids.length; i++) {
      if (mbotMatch(kids[i], sel)) out.push(kids[i]);
      var nested = mbotQueryAll(kids[i], sel);
      for (var j = 0; j < nested.length; j++) out.push(nested[j]);
    }
  })(el);
  return out;
}
function mbotQuery(el, sel) {
  var kids = (el && el.children) || [];
  for (var i = 0; i < kids.length; i++) {
    if (mbotMatch(kids[i], sel)) return kids[i];
    var nested = mbotQuery(kids[i], sel);
    if (nested) return nested;
  }
  return null;
}
function mbotMakeEl(tag) {
  var el = {
    tagName: String(tag || "div").toLowerCase(),
    children: [],
    dataset: {},
    className: "",
    // 真浏览器的 CSSStyleDeclaration 有 set/removeProperty；徽章颜色
    // --av 走这两条。普通赋值（background 等）仍是普通属性。
    style: {
      setProperty: function (name, value) { this[name] = value; },
      removeProperty: function (name) { delete this[name]; }
    },
    value: "",
    disabled: false,
    id: "",
    src: "",
    alt: "",
    width: 0,
    height: 0,
    naturalWidth: 0,
    naturalHeight: 0,
    scrollTop: 0,
    scrollHeight: 0,
    parentNode: null,
    _listeners: {},
    _text: ""
  };
  // 真浏览器的元素有 querySelector(All)；设置表单等按 class 找节点。
  el.querySelector = function (sel) {
    var found = mbotQueryAll(el, sel);
    return found.length ? found[0] : null;
  };
  el.querySelectorAll = function (sel) { return mbotQueryAll(el, sel); };
  el.setSelectionRange = function (start, end) {
    el.selectionStart = start;
    el.selectionEnd = end;
  };
  Object.defineProperty(el, "textContent", {
    configurable: true,
    get: function () {
      // 真 DOM 的 textContent = 自身文本节点 + 子节点文本。此前只看子节点，
      // 「先写文案再 append 子节点」的元素（设置表单的 label、卡片标题）
      // 文案会凭空消失。
      var parts = [];
      if (el._text) parts.push(el._text);
      for (var i = 0; i < el.children.length; i++) parts.push(el.children[i].textContent);
      return parts.join("");
    },
    set: function (value) {
      el._text = value == null ? "" : String(value);
      el.children = [];
    }
  });
  el.classList = {
    add: function (name) {
      if (el.classList.contains(name)) return;
      el.className = (el.className + " " + name).trim();
    },
    remove: function (name) {
      el.className = String(el.className || "").split(/\s+/).filter(function (part) { return part && part !== name; }).join(" ");
    },
    toggle: function (name, force) {
      var on = force === undefined ? !el.classList.contains(name) : !!force;
      if (on) el.classList.add(name);
      else el.classList.remove(name);
      return on;
    },
    contains: function (name) { return String(el.className || "").split(/\s+/).indexOf(name) >= 0; }
  };
  el.addEventListener = function (type, fn) {
    (el._listeners[type] || (el._listeners[type] = [])).push(fn);
  };
  // 真实 DOM 的 childNodes 与 children 在无文本节点时等价；部分渲染代码只问长度/遍历。
  Object.defineProperty(el, "childNodes", {
    configurable: true,
    get: function () { return el.children; }
  });
  el.appendChild = function (child) {
    child.parentNode = el;
    child.parentElement = el;
    el.children.push(child);
    return child;
  };
  el.remove = function () {
    if (el.parentNode) el.parentNode.removeChild(el);
    if (el.parentElement) el.parentElement = null;
  };
  el.insertBefore = function (child, before) {
    var at = el.children.indexOf(before);
    if (at < 0) at = el.children.length;
    el.children.splice(at, 0, child);
    child.parentNode = el;
    child.parentElement = el;
    return child;
  };
  el.removeChild = function (child) {
    var at = el.children.indexOf(child);
    if (at >= 0) {
      el.children.splice(at, 1);
      child.parentNode = null;
    }
    return child;
  };
  el.replaceWith = function (next) {
    var parent = el.parentNode;
    if (!parent) return;
    var kids = parent.children;
    for (var i = 0; i < kids.length; i++) {
      if (kids[i] === el) {
        next.parentNode = parent;
        kids[i] = next;
        el.parentNode = null;
        return;
      }
    }
  };
  el.querySelector = function (sel) { return mbotQuery(el, sel); };
  el.closest = function (sel) {
    var node = el;
    while (node) {
      if (mbotMatch(node, sel)) return node;
      node = node.parentNode;
    }
    return null;
  };
  el.setAttribute = function (name, value) {
    el._attrs = el._attrs || {};
    el._attrs[String(name)] = String(value);
  };
  el.getAttribute = function (name) {
    return (el._attrs || {})[String(name)] || null;
  };
  el.getContext = function () {
    return { drawImage: function () { mbotHarness.paintCount += 1; } };
  };
  el.getBoundingClientRect = function () {
    return { left: 0, top: 0, width: el.width || 0, height: el.height || 0 };
  };
  el.focus = function () { el._focused = true; };
  return el;
}

var mbotById = {};
var document = {
  hidden: false,
  _listeners: {},
  documentElement: mbotMakeEl("html"),
  getElementById: function (id) {
    if (!mbotById[id]) {
      mbotById[id] = mbotMakeEl("div");
      mbotById[id].id = id;
    }
    return mbotById[id];
  },
  createElement: function (tag) { return mbotMakeEl(tag); },
  createTextNode: function (text) {
    var node = mbotMakeEl("#text");
    node._text = String(text == null ? "" : text);
    return node;
  },
  addEventListener: function (type, fn) {
    (document._listeners[type] || (document._listeners[type] = [])).push(fn);
  }
};
document.documentElement.lang = "zh-Hans";
this.document = document;

var mbotStore = {};
this.localStorage = {
  getItem: function (key) { return Object.prototype.hasOwnProperty.call(mbotStore, key) ? mbotStore[key] : null; },
  setItem: function (key, value) { mbotStore[key] = String(value); }
};
this.location = { href: "https://hub.example/mbot", reload: function () {} };
this.innerWidth = 1400;
this.windowListeners = {};
this.addEventListener = function (type, fn) {
  (this.windowListeners[type] || (this.windowListeners[type] = [])).push(fn);
};

function AbortController() { this.signal = { aborted: false, _ls: [] }; }
AbortController.prototype.abort = function () {
  if (this.signal.aborted) return;
  this.signal.aborted = true;
  var ls = this.signal._ls.slice();
  for (var i = 0; i < ls.length; i++) ls[i]();
};
this.AbortController = AbortController;

this.setTimeout = function (fn, ms) {
  var id = ++mbotHarness.timerSeq;
  mbotHarness.timers.push({ id: id, fn: fn, ms: ms });
  return id;
};
this.clearTimeout = function (id) {
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer.id !== id; });
};
// 间隔计时器另存一份（h264 的看门狗、登录重发的冷却），不混进 timeouts
// 的断言集合里。
this.setInterval = function (fn, ms) {
  var id = ++mbotHarness.timerSeq;
  mbotHarness.intervals.push({ id: id, fn: fn, ms: ms });
  return id;
};
this.clearInterval = function (id) {
  mbotHarness.intervals = mbotHarness.intervals.filter(function (timer) { return timer.id !== id; });
};

function mbotAnswer(rec) {
  var url = rec.url;
  var method = rec.method;
  if (url === "/api/mbot/session") return mbotHarness.sessionBody || { status: 200, data: { ok: true, kind: "session" } };
  // 设置页的 GET 桩：设置浮层真实渲染时按 URL 取响应。
  if (method === "GET" && mbotHarness.settingsBodies && Object.prototype.hasOwnProperty.call(mbotHarness.settingsBodies, url)) {
    return mbotHarness.settingsBodies[url];
  }
  if (url === "/api/v1/bots" && method === "GET") {
    return {
      status: 200,
      data: {
        items: [
          { id: "linux-1", name: "Linux机", desktop_type: "linux" },
          { id: "phone-1", name: "手机", desktop_type: "android_phone" },
          { id: "sleep-1", name: "休眠机", desktop_type: "android_phone" }
        ]
      }
    };
  }
  if (url === "/api/v1/bot-collab" && method === "GET") {
    if (mbotHarness.collabOverview) return { status: 200, data: mbotHarness.collabOverview };
    return { status: 200, data: { entries: [], invites: [], incoming_pending: 0 } };
  }
  if (url === "/api/v1/bot-collab/notifications" && method === "GET") {
    if (mbotHarness.collabNotifications) return { status: 200, data: mbotHarness.collabNotifications };
    return { status: 200, data: { items: [], unread: 0, invite_unread: 0, message_unread: 0 } };
  }
  if (method === "POST" && url === "/api/v1/bot-collab/invites") {
    if (mbotHarness.nextInviteCreate) {
      var scriptedInviteCreate = mbotHarness.nextInviteCreate;
      mbotHarness.nextInviteCreate = null;
      return scriptedInviteCreate;
    }
    return { status: 200, data: { invite: { id: "inv-new", status: "pending" } } };
  }
  if (method === "POST" && url.indexOf("/api/v1/bot-collab/invites/") === 0 && url.slice(-8) === "/respond") {
    if (mbotHarness.nextInviteRespond) {
      var scriptedInviteRespond = mbotHarness.nextInviteRespond;
      mbotHarness.nextInviteRespond = null;
      return scriptedInviteRespond;
    }
    return { status: 200, data: { ok: true } };
  }
  if (method === "DELETE" && url.indexOf("/api/v1/bot-collab/invites/") === 0) {
    if (mbotHarness.nextInviteDelete) {
      var scriptedInviteDelete = mbotHarness.nextInviteDelete;
      mbotHarness.nextInviteDelete = null;
      return scriptedInviteDelete;
    }
    return { status: 200, data: { ok: true } };
  }
  if (url.indexOf("/collab-features") >= 0) {
    if (mbotHarness.featuresBody) {
      var scriptedFeatures = mbotHarness.featuresBody;
      mbotHarness.featuresBody = null;
      return scriptedFeatures;
    }
    return { status: 200, data: { rooms: false } };
  }
  if (method === "GET" && url.indexOf("/api/v1/bots/overview") >= 0) {
    return { status: 200, data: mbotHarness.overview || { head: 0, items: [] } };
  }
  if (url.indexOf("/conversation") >= 0) {
    if (method === "POST" && mbotHarness.nextConversationSave) {
      var scriptedSave = mbotHarness.nextConversationSave;
      mbotHarness.nextConversationSave = null;
      return scriptedSave;
    }
    if (mbotHarness.nextConversationStatus) {
      var scriptedConvStatus = mbotHarness.nextConversationStatus;
      mbotHarness.nextConversationStatus = 0;
      return { status: scriptedConvStatus, data: { code: "MACHINE_UNAUTHORIZED" } };
    }
    if (mbotHarness.nextConversation) {
      var scripted = mbotHarness.nextConversation;
      mbotHarness.nextConversation = null;
      return { status: 200, data: scripted };
    }
    return { status: 200, data: { entries: [] } };
  }
  if (url === "/api/v1/bots/credits" && mbotHarness.creditsBody) {
    return { status: 200, data: mbotHarness.creditsBody };
  }
  if (url === "/api/v1/bot-rooms" && method === "GET" && mbotHarness.roomList) {
    return { status: 200, data: { rooms: mbotHarness.roomList } };
  }
  if (url.indexOf("/said") >= 0 && mbotHarness.said) {
    return { status: 200, data: { items: mbotHarness.said } };
  }
  if (method === "POST" && url.indexOf("/bot-rooms/") >= 0 && url.indexOf("/messages") >= 0) {
    return { status: 200, data: { message: mbotHarness.roomMessage || null, woken: [] } };
  }
  if (url === "/api/v1/bots/linux-1/desktop" && (method === "GET" || method === "POST")) {
    if (method === "POST" && rec.body && rec.body.release) return { status: 200, data: { released: true } };
    if (method === "POST" && rec.body && !rec.body.wake && !rec.body.release && mbotHarness.nextDesktop) {
      var scriptedDesktop = mbotHarness.nextDesktop;
      mbotHarness.nextDesktop = null;
      return scriptedDesktop;
    }
    return {
      status: 200,
      data: {
        novnc_url: "https://hub.example/api/v1/desktop-handoff/tok/vnc.html?autoconnect=1",
        direct_url: "http://evil.example/vnc.html",
        attention_reason: "login_wall",
        desktop_state: "running"
      }
    };
  }
  if (method === "POST" && url === "/api/v1/bots/phone-1/desktop") {
    if (rec.body && rec.body.release) return { status: 200, data: { released: true } };
    return { status: 200, data: { desktop_state: "running", desktop_type: "android_phone" } };
  }
  if (url.indexOf("/desktop/frame") >= 0 && url.indexOf("phone-1") >= 0) {
    return { status: 200, data: { ok: true, mime: "image/jpeg", image_base64: "aGVsbG8=", frame_token: "tok-2", desktop_state: "running" } };
  }
  if (url.indexOf("/desktop/frame") >= 0 && url.indexOf("sleep-1") >= 0) {
    return { status: 200, data: { ok: true, desktop_state: "asleep", desktop_type: "android_phone" } };
  }
  if (method === "POST" && url === "/api/v1/bots/sleep-1/desktop") {
    if (rec.body && rec.body.release) return { status: 200, data: { released: true } };
    if (rec.body && rec.body.wake) return { status: 200, data: { ok: true, desktop_state: "running" } };
    return { status: 200, data: { desktop_state: "asleep", desktop_type: "android_phone" } };
  }
  if (method === "POST" && url.indexOf("/desktop/control") >= 0) {
    if (mbotHarness.nextControl) {
      var scriptedControl = mbotHarness.nextControl;
      mbotHarness.nextControl = null;
      return scriptedControl;
    }
    return { status: 200, data: { hold_granted: true } };
  }
  if (method === "POST" && url.indexOf("/desktop/handback") >= 0) {
    if (mbotHarness.nextHandback) {
      var scriptedHandback = mbotHarness.nextHandback;
      mbotHarness.nextHandback = null;
      return scriptedHandback;
    }
    return { status: 200, data: { handed_back: true, accepted: true, run_id: "run-1" } };
  }
  if (method === "POST" && url.indexOf("/runs/") >= 0 && url.indexOf("/pause") >= 0) {
    if (mbotHarness.nextPause) {
      var scriptedPause = mbotHarness.nextPause;
      mbotHarness.nextPause = null;
      return scriptedPause;
    }
    return { status: 200, data: { status: "paused" } };
  }
  if (method === "POST" && url.indexOf("/runs/") >= 0 && url.indexOf("/resume") >= 0) {
    return { status: 200, data: { status: "running" } };
  }
  if (method === "POST" && url.indexOf("/runs/") >= 0 && url.indexOf("/cancel") >= 0) {
    if (mbotHarness.nextCancel) {
      var scriptedCancel = mbotHarness.nextCancel;
      mbotHarness.nextCancel = null;
      return scriptedCancel;
    }
    return { status: 200, data: { status: "canceled" } };
  }
  if (method === "GET" && url.indexOf("/runs/active") >= 0) {
    return { status: 200, data: { items: mbotHarness.activeRuns || [] } };
  }
  if (method === "GET" && url.indexOf("/schedules") >= 0) {
    return { status: 200, data: { items: mbotHarness.scheduleList || [] } };
  }
  if (method === "DELETE" && url.indexOf("/schedules/") >= 0) {
    return { status: 200, data: { ok: true } };
  }
  if (method === "GET" && url.indexOf("/images") >= 0) {
    return { status: 200, data: { items: mbotHarness.runImages || [] } };
  }
  if (method === "GET" && url.indexOf("/files") >= 0) {
    return { status: 200, data: { items: mbotHarness.runFiles || [] } };
  }
  if (url === "/api/admin/login/tenants") {
    return { status: 200, data: { tenants: [] } };
  }
  if (url.indexOf("/auth/email/send-code") >= 0) {
    if (mbotHarness.sendCodeBody) {
      var scriptedSend = mbotHarness.sendCodeBody;
      mbotHarness.sendCodeBody = null;
      return scriptedSend;
    }
    return {
      status: 200,
      data: { ok: true, kind: "email", tenant_id: (rec.body && rec.body.tenant_id) || "tenant_default" }
    };
  }
  if (method === "POST" && url.indexOf("/api/v1/bots/") === 0 && url.indexOf("/messages") >= 0 && url.indexOf("/bot-rooms/") < 0) {
    if (mbotHarness.nextMessageResponse) {
      var scriptedResp = mbotHarness.nextMessageResponse;
      mbotHarness.nextMessageResponse = null;
      return scriptedResp;
    }
    if (mbotHarness.nextMessageStatus) {
      var scriptedMessageStatus = mbotHarness.nextMessageStatus;
      mbotHarness.nextMessageStatus = 0;
      return { status: scriptedMessageStatus, data: { code: "BOT_BUSY" } };
    }
  }
  if (url.indexOf("/api/mbot/auth/") >= 0 && mbotHarness.authBody) return mbotHarness.authBody;
  return { status: 200, data: {} };
}

function mbotResponse(payload) {
  return {
    ok: payload.status < 400,
    status: payload.status,
    json: function () { return new PromiseSync(function (resolveJSON) { resolveJSON(payload.data); }); }
  };
}
this.fetch = function (url, options) {
  options = options || {};
  if (mbotHarness.nextConversationFails && String(url).indexOf("/conversation") >= 0) {
    mbotHarness.nextConversationFails = 0;
    return new PromiseSync(function (_, reject) { reject(new Error("network down")); });
  }
  var body = null;
  if (options.body) {
    try { body = JSON.parse(options.body); } catch (err) { body = options.body; }
  }
  var rec = { url: String(url), method: options.method || "GET", body: body, headers: options.headers || {} };
  mbotHarness.calls.push(rec);
  if (options.signal && options.signal.aborted) {
    return new PromiseSync(function (_, reject) { reject(new Error("aborted")); });
  }
  if (mbotHarness.defer && mbotHarness.defer(rec)) {
    var payload = mbotAnswer(rec);
    return new PromiseSync(function (resolve, reject) {
      var item = { done: false };
      function finish(aborted) {
        if (item.done) return;
        item.done = true;
        if (aborted) reject(new Error("aborted"));
        else resolve(mbotResponse(payload));
      }
      item.finish = function () { finish(false); };
      mbotHarness.pending.push(item);
      if (options.signal) options.signal._ls.push(function () { finish(true); });
    });
  }
  return new PromiseSync(function (resolve) { resolve(mbotResponse(mbotAnswer(rec))); });
};
mbotHarness.flush = function () {
  var queued = mbotHarness.pending.splice(0, mbotHarness.pending.length);
  for (var i = 0; i < queued.length; i++) {
    if (!queued[i].done) queued[i].finish();
  }
};

function WebSocket(url) {
  this.url = String(url);
  this.binaryType = "";
  this.readyState = 1;
  this.onmessage = null;
  this.closed = false;
  this.sent = [];
  mbotHarness.sockets.push(this);
}
WebSocket.prototype.close = function () { this.closed = true; };
WebSocket.prototype.send = function (data) { this.sent.push(String(data)); };
this.WebSocket = WebSocket;

function VideoDecoder(init) {
  this.output = init.output;
  this.onerror = init.error;
  this.state = "unconfigured";
  this.decodeQueueSize = 0;
  this.configured = null;
  this.chunks = [];
  mbotHarness.decoders.push(this);
}
VideoDecoder.prototype.configure = function (cfg) {
  this.configured = cfg;
  this.state = "configured";
};
VideoDecoder.prototype.decode = function (chunk) {
  this.chunks.push(chunk);
  var frame = { displayWidth: 320, displayHeight: 180, close: function () { frame.didClose = true; } };
  this.output(frame);
};
VideoDecoder.prototype.close = function () { this.state = "closed"; };
this.VideoDecoder = VideoDecoder;

function EncodedVideoChunk(init) {
  this.type = init.type;
  this.timestamp = init.timestamp;
  this.data = init.data;
}
this.EncodedVideoChunk = EncodedVideoChunk;

mbotHarness.sessionBody = { status: 401, data: {} };
mbotHarness.defer = function (rec) { return rec.url === "/api/mbot/session"; };

// The panel's own tabs are static HTML in the shipped page; the stand-in
// grows them here so the click handlers can find the buttons. A static
// id must be the tag the page ships (button for anything clickable),
// so the cached auto-created div is replaced.
function mbotStatic(id, tag) {
  var el = mbotMakeEl(tag);
  el.id = id;
  mbotById[id] = el;
  return el;
}
(function () {
  var tabs = mbotStatic("computer-tabs", "nav");
  var labels = [["details", "详情"], ["schedules", "定时任务"], ["tasks", "任务"], ["artifacts", "产出物"], ["computer", "电脑"]];
  for (var i = 0; i < labels.length; i++) {
    var tab = mbotMakeEl("button");
    tab.type = "button";
    tab.dataset.tab = labels[i][0];
    tab.textContent = labels[i][1];
    tab.className = "computer-tab" + (labels[i][0] === "computer" ? " is-active" : "");
    tabs.appendChild(tab);
  }
  // The computer pane's static chrome: the stage wrap, the status pill,
  // the expand button, the caption and the watch/control bar.
  var panel = mbotStatic("panel-computer", "section");
  var wrap = mbotMakeEl("div");
  wrap.className = "computer-stage-wrap";
  wrap.appendChild(mbotStatic("computer-stage", "div"));
  var statusPill = mbotStatic("computer-status", "p");
  statusPill.className = "computer-status hidden";
  wrap.appendChild(statusPill);
  var expandBtn = mbotStatic("computer-expand", "button");
  expandBtn.className = "computer-expand hidden";
  expandBtn.type = "button";
  wrap.appendChild(expandBtn);
  panel.appendChild(wrap);
  var captionNote = mbotStatic("computer-caption", "p");
  captionNote.className = "computer-caption hidden";
  panel.appendChild(captionNote);
  var bar = mbotMakeEl("div");
  bar.className = "computer-bar";
  var watchBtn = mbotStatic("computer-watch", "button");
  watchBtn.className = "seg-btn";
  watchBtn.type = "button";
  watchBtn.textContent = "仅观看";
  var takeBtn = mbotStatic("computer-take", "button");
  takeBtn.className = "seg-btn";
  takeBtn.type = "button";
  takeBtn.textContent = "取得控制权";
  var handbackBtn = mbotStatic("computer-handback", "button");
  handbackBtn.className = "tool-btn hidden";
  handbackBtn.type = "button";
  handbackBtn.textContent = "交还给 MBot";
  bar.appendChild(watchBtn);
  bar.appendChild(takeBtn);
  bar.appendChild(handbackBtn);
  panel.appendChild(bar);
  // 聊天头部的状态徽章和输入框上方的「正在做」行：同样的静态结构。
  var chatStatus = mbotStatic("chat-status", "span");
  chatStatus.appendChild(mbotMakeEl("i"));
  chatStatus.appendChild(mbotStatic("chat-status-text", "span"));
  var chatProc = mbotStatic("chat-processing", "p");
  var chatMark = mbotStatic("chat-pause", "button");
  chatMark.type = "button";
  chatProc.appendChild(chatMark);
  chatProc.appendChild(mbotStatic("chat-processing-label", "span"));
  chatProc.appendChild(mbotStatic("chat-processing-status", "span"));
})();

// SPLIT
function mbotClick(el) {
  var list = (el._listeners && el._listeners.click) || [];
  for (var i = 0; i < list.length; i++) {
    list[i]({ preventDefault: function () {}, target: el, offsetX: 8, offsetY: 9 });
  }
}
function mbotKey(key, mods) {
  mods = mods || {};
  var list = (document._listeners && document._listeners.keydown) || [];
  for (var i = 0; i < list.length; i++) {
    list[i]({
      key: key,
      ctrlKey: !!mods.ctrlKey,
      metaKey: !!mods.metaKey,
      altKey: !!mods.altKey,
      shiftKey: !!mods.shiftKey,
      target: mods.target || null,
      preventDefault: function () {},
      stopImmediatePropagation: function () {}
    });
  }
}
function mbotBotRow(id) {
  return mbotFind(document.getElementById("bot-rows"), function (el) {
    return el.dataset && el.dataset.botId === id;
  }, "bot row " + id);
}
function mbotSelectedRow() {
  return mbotFind(document.getElementById("bot-rows"), function (el) {
    return el.classList && el.classList.contains("is-selected");
  }, "selected row");
}
function mbotSubmit(el) {
  var list = (el._listeners && el._listeners.submit) || [];
  for (var i = 0; i < list.length; i++) list[i]({ preventDefault: function () {} });
}
function mbotFind(root, pred, label) {
  function walk(el) {
    if (pred(el)) return el;
    var kids = el.children || [];
    for (var i = 0; i < kids.length; i++) {
      var found = walk(kids[i]);
      if (found) return found;
    }
    return null;
  }
  var found = walk(root);
  if (!found) throw new Error("missing " + label + " under " + (root && (root.textContent || root.id)));
  return found;
}
function mbotFramePosts(id) {
  return mbotHarness.calls.filter(function (call) {
    return call.method === "POST" && call.url === "/api/v1/bots/" + id + "/desktop/frame";
  });
}

if (typeof document === "undefined" || typeof mbotHarness === "undefined" || typeof WebSocket !== "function") {
  throw new Error("app realm lost the document stand-in");
}
if (!mbotHarness.pending.length) throw new Error("session was not held");
if (document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("boot login did not open the contact step");
// An ambiguous email is refused with the explanation; the person is never
// handed a workspace picker.
mbotHarness.sendCodeBody = { status: 400, data: { code: "TENANT_AMBIGUOUS", message: "This contact matches more than one account" } };
document.getElementById("mbot-contact").value = "shared@example.com";
mbotSubmit(document.getElementById("login-card"));
if (!document.getElementById("screen-code").classList.contains("hidden")) throw new Error("ambiguous email opened the code screen");
if (document.getElementById("login-error").textContent.indexOf("联系管理员") < 0) throw new Error("ambiguous email stayed silent " + document.getElementById("login-error").textContent);
mbotHarness.sendCodeBody = null;
// The plain email flow: no workspace typed, the ack resolves it.
document.getElementById("mbot-contact").value = "a@b.c";
mbotSubmit(document.getElementById("login-card"));
if (document.getElementById("screen-code").classList.contains("hidden")) throw new Error("email-only send-code did not open the code screen");
if (document.getElementById("login-error").textContent) throw new Error("stale ambiguity text stayed " + document.getElementById("login-error").textContent);
mbotHarness.flush();
if (document.getElementById("screen-code").classList.contains("hidden")) throw new Error("late session 401 left the code step");
if (!document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("late session 401 re-opened the contact step");
mbotHarness.defer = null;
mbotHarness.authBody = { status: 200, data: { ok: true } };
document.getElementById("mbot-code").value = "123456";
mbotSubmit(document.getElementById("login-card"));
var botRows = document.getElementById("bot-rows");
if (!botRows.children.length) throw new Error("bot list did not render from GET /api/v1/bots");

mbotClick(mbotFind(botRows, function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
if (mbotHarness.sockets.length !== 1) throw new Error("sockets " + mbotHarness.sockets.length);
var firstHolds = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop" && call.body && call.body.epoch > 0 && !call.body.wake && !call.body.release;
});
if (firstHolds.length !== 1) throw new Error("linux hold " + JSON.stringify(firstHolds));
var pictureSocket = mbotHarness.sockets[0];
if (pictureSocket.url !== "wss://hub.example/api/v1/desktop-handoff/tok/h264") throw new Error("app socket " + pictureSocket.url);
if (pictureSocket.url.indexOf("?") >= 0 || pictureSocket.url.indexOf("input") >= 0 || pictureSocket.url.indexOf("evil.example") >= 0) {
  throw new Error("app socket query " + pictureSocket.url);
}
if (pictureSocket.binaryType !== "arraybuffer") throw new Error("binaryType " + pictureSocket.binaryType);
if (typeof pictureSocket.onmessage !== "function") throw new Error("binary handler was not attached");

var headerJSON = JSON.stringify({ key: true, codec: "avc1.42C029", seq: 7 });
var headerBytes = new TextEncoder().encode(headerJSON);
var annex = new Uint8Array([0, 0, 0, 1, 101]);
var frameBuf = new ArrayBuffer(8 + headerBytes.length + annex.length);
var frameView = new DataView(frameBuf);
frameView.setUint32(0, headerBytes.length);
frameView.setUint32(4, annex.length);
new Uint8Array(frameBuf, 8, headerBytes.length).set(headerBytes);
new Uint8Array(frameBuf, 8 + headerBytes.length).set(annex);
pictureSocket.onmessage({ data: "not-a-frame" });
if (mbotHarness.decoders.length !== 0 || mbotHarness.paintCount !== 0) throw new Error("text message was decoded");
pictureSocket.onmessage({ data: frameBuf });
if (mbotHarness.decoders.length !== 1) throw new Error("decoders " + mbotHarness.decoders.length);
var decoder = mbotHarness.decoders[0];
if (!decoder.configured || decoder.configured.codec !== "avc1.42C029") throw new Error("configure " + JSON.stringify(decoder.configured));
if (decoder.chunks.length !== 1 || decoder.chunks[0].type !== "key" || decoder.chunks[0].timestamp !== 0) throw new Error("chunk type");
if (!decoder.chunks[0].data || decoder.chunks[0].data.length !== 5 || decoder.chunks[0].data[4] !== 101) throw new Error("annex bytes");
if (mbotHarness.paintCount < 1) throw new Error("drawImage was not called");
var canvas = mbotFind(document.getElementById("computer-stage"), function (el) { return el.tagName === "canvas"; }, "canvas");
if (canvas.dataset.live !== "1" || canvas.width !== 320 || canvas.height !== 180) {
  throw new Error("canvas live=" + canvas.dataset.live + " " + canvas.width + "x" + canvas.height);
}
var lockNote = document.getElementById("computer-lock");
if (lockNote.textContent !== "当前不能操作这台电脑" || lockNote.classList.contains("hidden")) {
  throw new Error("view sample lock " + lockNote.className + " " + lockNote.textContent);
}
var watchNote = document.getElementById("computer-attention");
if (watchNote.classList.contains("hidden") || watchNote.textContent.indexOf("登录") < 0 || watchNote.textContent.indexOf("login_wall") >= 0) {
  throw new Error("view sample attention " + watchNote.className + " " + watchNote.textContent);
}

mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "手机"; }, "手机"));
var linuxReleases = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop" && call.body && call.body.release === true;
});
if (linuxReleases.length !== 1 || linuxReleases[0].body.epoch !== firstHolds[0].body.epoch || linuxReleases[0].body.wake) {
  throw new Error("linux release " + JSON.stringify(linuxReleases));
}
var phoneFrames = mbotFramePosts("phone-1");
if (phoneFrames.length < 1) throw new Error("phone frame was not posted");
if (JSON.stringify(phoneFrames[0].body) !== "{}") throw new Error("first frame body " + JSON.stringify(phoneFrames[0].body));
var phoneImg = mbotFind(document.getElementById("computer-stage"), function (el) { return el.tagName === "img"; }, "frame image");
if (phoneImg.src !== "data:image/jpeg;base64,aGVsbG8=") throw new Error("frame src " + phoneImg.src);
if (document.getElementById("computer-lock").textContent || !document.getElementById("computer-lock").classList.contains("hidden")) {
  throw new Error("phone showed the readonly line");
}
if (document.getElementById("computer-attention").textContent) throw new Error("phone kept the desktop attention");
var frameTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 1000; });
if (frameTimers.length !== 1) throw new Error("frame delay " + mbotHarness.timers.map(function (timer) { return timer.ms; }).join(","));
var due = frameTimers[0];
mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== due; });
due.fn();
phoneFrames = mbotFramePosts("phone-1");
if (phoneFrames.length < 2 || JSON.stringify(phoneFrames[1].body) !== '{"frame_token":"tok-2"}') {
  throw new Error("next frame " + phoneFrames.map(function (call) { return JSON.stringify(call.body); }).join(" | "));
}

mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "休眠机"; }, "休眠机"));
var stage = document.getElementById("computer-stage");
if (stage.textContent.indexOf("这台电脑现在没开着") < 0) throw new Error("asleep copy " + stage.textContent);
if (document.getElementById("computer-lock").textContent) throw new Error("asleep showed the readonly line");
var wakeButton = mbotFind(stage, function (el) { return el.tagName === "button" && el.textContent === "唤醒"; }, "唤醒");
if (String(wakeButton.className).indexOf("primary") < 0) throw new Error("wake class " + wakeButton.className);
mbotClick(wakeButton);
var wakeCalls = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/sleep-1/desktop" && call.body && call.body.wake === true;
});
if (wakeCalls.length !== 1 || wakeCalls[0].body.release || !(wakeCalls[0].body.epoch > 0)) {
  throw new Error("wake " + JSON.stringify(wakeCalls));
}
var sleepHolds = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/sleep-1/desktop" && call.body && call.body.epoch > 0 && !call.body.wake && !call.body.release;
});
if (!sleepHolds.length || sleepHolds[0].body.epoch !== wakeCalls[0].body.epoch) {
  throw new Error("sleep hold " + JSON.stringify(sleepHolds) + " wake " + JSON.stringify(wakeCalls));
}
var frameWake = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("/desktop/frame") >= 0 && call.body && call.body.wake;
});
if (frameWake.length) throw new Error("frame poll posted wake");
var bannedURL = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("h264.html") >= 0 || call.url.indexOf("?vnc=") >= 0;
});
if (bannedURL.length) throw new Error("banned picture url " + bannedURL[0].url);

mbotHarness.defer = function (rec) { return rec.url.indexOf("/conversation") >= 0; };
document.getElementById("thread").textContent = "";
mbotHarness.nextConversation = { entries: [{ id: "lx", kind: "message", data: { content: "只属于Linux" } }], next: 8 };
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
mbotHarness.nextConversation = { reset: true, entries: [{ id: "ph", kind: "message", data: { content: "只属于手机" } }], next: 9 };
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "手机"; }, "手机"));
mbotHarness.flush();
var thread = document.getElementById("thread").textContent;
if (thread.indexOf("只属于Linux") >= 0) throw new Error("stale conversation painted " + thread);
if (thread.indexOf("只属于手机") < 0) throw new Error("current conversation missing " + thread);
mbotHarness.defer = null;
mbotHarness.nextConversation = { reset: true, entries: [{ id: "all", kind: "message", data: { content: "从头" } }], next: 4 };
var convTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!convTimers.length) throw new Error("conversation poll did not reschedule");
convTimers[convTimers.length - 1].fn();
thread = document.getElementById("thread").textContent;
if (thread.indexOf("只属于手机") >= 0 || thread.indexOf("从头") < 0) throw new Error("reset did not replace the thread " + thread);

var socketsBeforeClose = mbotHarness.sockets.length;
mbotHarness.defer = function (rec) {
  return rec.method === "POST" && rec.url === "/api/v1/bots/linux-1/desktop" && rec.body && !rec.body.release && !rec.body.wake;
};
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
if (mbotHarness.sockets.length !== socketsBeforeClose) throw new Error("socket opened before the desktop answer");
mbotClick(document.getElementById("computer-close"));
var foldedRelease = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop" && call.body && call.body.release === true;
});
if (!foldedRelease.length || !(foldedRelease[foldedRelease.length - 1].body.epoch > 0)) {
  throw new Error("fold did not release " + JSON.stringify(foldedRelease));
}
mbotHarness.flush();
if (mbotHarness.sockets.length !== socketsBeforeClose) throw new Error("closing the pane still opened a socket");
mbotHarness.defer = null;

var socketsBeforeEscape = mbotHarness.sockets.length;
mbotClick(document.getElementById("computer-toggle"));
if (mbotHarness.sockets.length !== socketsBeforeEscape + 1) throw new Error("reopen did not connect " + mbotHarness.sockets.length);
var escapeSocket = mbotHarness.sockets[mbotHarness.sockets.length - 1];
if (escapeSocket.closed) throw new Error("socket closed before escape");
escapeSocket.onmessage({ data: frameBuf });
var escapeDecoder = mbotHarness.decoders[mbotHarness.decoders.length - 1];
if (!escapeDecoder || escapeDecoder.state === "closed") throw new Error("decoder was not running");
var releasesBeforeRooms = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.body && call.body.release === true;
}).length;
mbotClick(document.getElementById("open-rooms"));
mbotClick(document.getElementById("rooms-close"));
var releasesAfterRooms = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.body && call.body.release === true;
}).length;
if (releasesAfterRooms !== releasesBeforeRooms) throw new Error("opening rooms released the watch");
mbotKey("Escape");
if (!escapeSocket.closed || escapeSocket.onmessage !== null) throw new Error("escape left the picture socket open");
if (escapeDecoder.state !== "closed") throw new Error("escape left the decoder running");
if (mbotHarness.sockets.length !== socketsBeforeEscape + 1) throw new Error("escape opened another socket");
if (document.getElementById("app").dataset.computer !== "closed") throw new Error("escape left the computer pane open");
if (document.getElementById("computer-lock").textContent || document.getElementById("computer-attention").textContent) {
  throw new Error("escape left the computer notes");
}

var desktopPostsBeforeSettings = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && /\/desktop$/.test(call.url);
}).length;
mbotHarness.creditsBody = { balance: "STALE_CREDITS" };
mbotHarness.defer = function (rec) { return rec.url === "/api/v1/bots/credits"; };
mbotClick(document.getElementById("open-settings"));
var desktopPostsAfterSettings = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && /\/desktop$/.test(call.url);
}).length;
if (desktopPostsAfterSettings !== desktopPostsBeforeSettings) throw new Error("settings released the watch");
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "余额"; }, "余额"));
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "账号与退出"; }, "账号与退出"));
mbotHarness.flush();
var settingsBody = document.getElementById("settings-body").textContent;
if (settingsBody.indexOf("STALE_CREDITS") >= 0) throw new Error("stale settings painted " + settingsBody);
if (settingsBody.indexOf("退出") < 0) throw new Error("settings page lost the logout button " + settingsBody);
mbotHarness.defer = null;

mbotHarness.roomList = [{ id: "r1", name: "甲" }, { id: "r2", name: "乙" }];
mbotHarness.said = [{ id: "a\"b", text: "第一群" }];
mbotClick(document.getElementById("open-rooms"));
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "甲"; }, "甲"));
var roomThread = document.getElementById("room-thread").textContent;
if (roomThread.indexOf("第一群") < 0) throw new Error("quoted room id was dropped " + roomThread);
mbotHarness.defer = function (rec) { return rec.url.indexOf("/said") >= 0; };
mbotHarness.said = [{ id: "late", text: "迟到的甲" }];
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "甲"; }, "甲"));
mbotHarness.said = [{ id: "s3", text: "只属于乙" }];
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "乙"; }, "乙"));
mbotHarness.flush();
roomThread = document.getElementById("room-thread").textContent;
if (roomThread.indexOf("迟到的甲") >= 0 || roomThread.indexOf("第一群") >= 0) throw new Error("stale room painted " + roomThread);
if (roomThread.indexOf("只属于乙") < 0) throw new Error("current room missing " + roomThread);
mbotHarness.defer = null;

mbotHarness.roomMessage = { id: "mine-late", text: "不该进乙之后的甲" };
mbotHarness.defer = function (rec) { return rec.method === "POST" && rec.url.indexOf("/messages") >= 0; };
document.getElementById("room-text").value = "我打的字";
mbotSubmit(document.getElementById("room-composer"));
if (document.getElementById("room-thread").textContent.indexOf("我打的字") >= 0) throw new Error("typed draft painted before the stored message");
mbotHarness.said = [{ id: "a1", text: "甲的旧话" }];
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "甲"; }, "甲"));
mbotHarness.flush();
roomThread = document.getElementById("room-thread").textContent;
if (roomThread.indexOf("不该进乙之后的甲") >= 0 || roomThread.indexOf("我打的字") >= 0) throw new Error("late room message painted " + roomThread);
if (roomThread.indexOf("甲的旧话") < 0) throw new Error("opened room missing " + roomThread);
if (document.getElementById("room-text").value !== "我打的字") throw new Error("stale send cleared the composer");
mbotHarness.defer = null;
mbotHarness.roomMessage = { id: "mine-2", text: "存下来的那句" };
document.getElementById("room-text").value = "我打的字";
mbotSubmit(document.getElementById("room-composer"));
var sentThread = document.getElementById("room-thread");
if (sentThread.textContent.indexOf("我打的字") >= 0) throw new Error("typed draft replaced the stored message " + sentThread.textContent);
if (sentThread.textContent.indexOf("存下来的那句") < 0) throw new Error("stored message missing " + sentThread.textContent);
var storedCount = 0;
var sentKids = sentThread.children || [];
for (var si = 0; si < sentKids.length; si++) if (sentKids[si].dataset && sentKids[si].dataset.id === "mine-2") storedCount++;
if (storedCount !== 1) throw new Error("stored message id " + storedCount);
if (document.getElementById("room-text").value !== "") throw new Error("composer kept the sent draft");
mbotHarness.said = [{ id: "mine-2", text: "存下来的那句" }, { id: "reply-2", text: "甲回了" }];
var roomPolls = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (roomPolls.length !== 1) throw new Error("room poll count " + roomPolls.length);
roomPolls[0].fn();
if (sentThread.textContent.indexOf("甲回了") < 0) throw new Error("reply missing " + sentThread.textContent);
storedCount = 0;
sentKids = sentThread.children || [];
for (var sj = 0; sj < sentKids.length; sj++) if (sentKids[sj].dataset && sentKids[sj].dataset.id === "mine-2") storedCount++;
if (storedCount !== 1) throw new Error("poll duplicated the stored message " + storedCount);

var roomHost = document.getElementById("room-thread");
roomHost.clientHeight = 100;
roomHost.scrollHeight = 500;
roomHost.scrollTop = 300;
mbotHarness.said = [{ id: "mine-2", text: "存下来的那句" }, { id: "reply-2", text: "甲回了" }, { id: "far-1", text: "远处的新话" }];
var farPolls = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (farPolls.length !== 1) throw new Error("room poll before far " + farPolls.length);
farPolls[0].fn();
if (roomHost.textContent.indexOf("远处的新话") < 0) throw new Error("far reply missing " + roomHost.textContent);
if (roomHost.scrollTop !== 300) throw new Error("far reader followed " + roomHost.scrollTop);
roomHost.scrollTop = 340;
mbotHarness.said = [{ id: "mine-2", text: "存下来的那句" }, { id: "reply-2", text: "甲回了" }, { id: "far-1", text: "远处的新话" }, { id: "near-1", text: "贴底的新话" }];
var nearPolls = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (nearPolls.length !== 1) throw new Error("room poll before near " + nearPolls.length);
nearPolls[0].fn();
if (roomHost.textContent.indexOf("贴底的新话") < 0) throw new Error("near reply missing " + roomHost.textContent);
if (roomHost.scrollTop !== roomHost.scrollHeight) throw new Error("near reader stayed " + roomHost.scrollTop);
roomHost.scrollTop = 300;
mbotHarness.roomMessage = { id: "send-far", text: "远处发出的" };
document.getElementById("room-text").value = "远处发出的草稿";
mbotSubmit(document.getElementById("room-composer"));
if (roomHost.textContent.indexOf("远处发出的") < 0) throw new Error("far send missing " + roomHost.textContent);
if (roomHost.textContent.indexOf("远处发出的草稿") >= 0) throw new Error("far send painted the draft");
if (roomHost.scrollTop !== 300) throw new Error("far send followed " + roomHost.scrollTop);
roomHost.scrollTop = 340;
mbotHarness.roomMessage = { id: "send-near", text: "贴底发出的" };
document.getElementById("room-text").value = "贴底发出的草稿";
mbotSubmit(document.getElementById("room-composer"));
if (roomHost.textContent.indexOf("贴底发出的") < 0) throw new Error("near send missing " + roomHost.textContent);
if (roomHost.scrollTop !== roomHost.scrollHeight) throw new Error("near send stayed " + roomHost.scrollTop);
var roomPollsLeft = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (roomPollsLeft.length !== 1) throw new Error("room poll after stick " + roomPollsLeft.length);

document.getElementById("composer-text").value = "你好";
mbotSubmit(document.getElementById("composer"));
var chatSends = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url.indexOf("/api/v1/bots/") === 0 && call.url.indexOf("/messages") >= 0 && call.url.indexOf("/bot-rooms/") < 0;
});
if (chatSends.length !== 1) throw new Error("chat send count " + chatSends.length);
var chatSend = chatSends[0];
if (chatSend.url !== "/api/v1/bots/linux-1/messages") throw new Error("chat send url " + chatSend.url);
if (!chatSend.body || chatSend.body.content !== "你好" || chatSend.body.text) throw new Error("chat send body " + JSON.stringify(chatSend.body));
if (!chatSend.body.client_message_id) throw new Error("chat send missing client_message_id");
if (!chatSend.headers || chatSend.headers.Prefer !== "respond-async") throw new Error("chat send prefer " + JSON.stringify(chatSend.headers));
if (document.getElementById("thread").textContent.indexOf("你好") < 0) throw new Error("own bubble missing");
if (document.getElementById("composer-text").value !== "") throw new Error("composer kept the sent chat");

function mbotFeatureTimers() {
  return mbotHarness.timers.filter(function (timer) { return timer.ms === 5000; });
}
function mbotFeatureCalls() {
  return mbotHarness.calls.filter(function (call) { return call.url.indexOf("/collab-features") >= 0; }).length;
}
if (mbotFeatureTimers().length !== 1) throw new Error("feature cadence " + mbotFeatureTimers().length);
var featuresBefore = mbotFeatureCalls();
var saidBefore = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("/said") >= 0 && call.url.indexOf("room=") < 0;
}).length;
var assignBefore = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("/assignments") >= 0;
}).length;
for (var ft = 0; ft < 11; ft++) {
  if (mbotFeatureTimers().length !== 1) throw new Error("feature timer " + mbotFeatureTimers().length);
  mbotFeatureTimers()[0].fn();
}
if (mbotFeatureCalls() !== featuresBefore) throw new Error("early feature tick fetched");
mbotHarness.featuresBody = { status: 500, data: {} };
mbotFeatureTimers()[0].fn();
if (mbotFeatureCalls() !== featuresBefore + 1) throw new Error("twelfth tick skipped features");
if (!document.getElementById("open-rooms").classList.contains("hidden")) throw new Error("first features failure showed rooms");
for (var ft2 = 0; ft2 < 11; ft2++) mbotFeatureTimers()[0].fn();
if (mbotFeatureCalls() !== featuresBefore + 1) throw new Error("mid cadence fetched early");
mbotHarness.featuresBody = { status: 200, data: { rooms: true } };
mbotFeatureTimers()[0].fn();
if (mbotFeatureCalls() !== featuresBefore + 2) throw new Error("rooms switch tick " + mbotFeatureCalls());
if (document.getElementById("open-rooms").classList.contains("hidden")) throw new Error("rooms switch stayed hidden");
for (var ft3 = 0; ft3 < 11; ft3++) mbotFeatureTimers()[0].fn();
mbotHarness.featuresBody = { status: 500, data: {} };
mbotFeatureTimers()[0].fn();
if (mbotFeatureCalls() !== featuresBefore + 3) throw new Error("later failure skipped features");
if (document.getElementById("open-rooms").classList.contains("hidden")) throw new Error("later failure hid rooms");
var saidAfter = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("/said") >= 0 && call.url.indexOf("room=") < 0;
}).length;
var assignAfter = mbotHarness.calls.filter(function (call) {
  return call.url.indexOf("/assignments") >= 0;
}).length;
if (saidAfter !== saidBefore || assignAfter !== assignBefore) throw new Error("features polled the wrong lists");
var roomStill = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (roomStill.length !== 1 || mbotFeatureTimers().length !== 1) throw new Error("feature cadence left room " + roomStill.length + " feature " + mbotFeatureTimers().length);

function mbotRoomDelete(id) {
  return mbotFind(document.getElementById("room-list"), function (el) {
    return el.tagName === "button" && el.id === "bot-room-delete-" + id;
  }, "bot-room-delete-" + id);
}
function mbotRoomName(name) {
  function walk(el) {
    if (!el) return null;
    if (el.tagName === "button" && el.className === "room-row" && el.textContent === name) return el;
    var kids = el.children || [];
    for (var i = 0; i < kids.length; i++) {
      var found = walk(kids[i]);
      if (found) return found;
    }
    return null;
  }
  return walk(document.getElementById("room-list"));
}
var deletesBefore = mbotHarness.calls.filter(function (call) { return call.method === "DELETE"; }).length;
mbotClick(mbotRoomDelete("r1"));
var armTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 3000; });
if (armTimers.length !== 1) throw new Error("delete arm " + armTimers.length);
if (mbotHarness.calls.filter(function (call) { return call.method === "DELETE"; }).length !== deletesBefore) throw new Error("first click deleted");
if (mbotRoomDelete("r1").textContent !== "确认删除") throw new Error("arm label " + mbotRoomDelete("r1").textContent);
if (!mbotRoomName("甲") || !mbotRoomName("乙")) throw new Error("arm dropped a room");
armTimers[0].fn();
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 3000; }).length !== 0) throw new Error("expired arm stayed");
if (mbotRoomDelete("r1").textContent !== "删除") throw new Error("timeout label " + mbotRoomDelete("r1").textContent);
if (!mbotRoomName("甲")) throw new Error("timeout removed the room");
mbotClick(mbotRoomDelete("r2"));
mbotClick(mbotRoomDelete("r1"));
if (mbotRoomDelete("r2").textContent !== "删除") throw new Error("other arm stayed");
if (mbotRoomDelete("r1").textContent !== "确认删除") throw new Error("switched arm");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 3000; }).length !== 1) throw new Error("switched arms left extra timers");
mbotClick(mbotRoomDelete("r1"));
var roomDeletes = mbotHarness.calls.filter(function (call) {
  return call.method === "DELETE" && call.url === "/api/v1/bot-rooms/r1";
});
if (roomDeletes.length !== 1) throw new Error("delete url " + roomDeletes.length);
if (mbotRoomName("甲")) throw new Error("deleted room stayed");
if (!mbotRoomName("乙") || mbotRoomDelete("r2").textContent !== "删除") throw new Error("other room dropped");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 3000; }).length !== 0) throw new Error("delete timer left");

mbotClick(mbotRoomName("乙"));
var opened = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (opened.length !== 1) throw new Error("open room polls " + opened.length);
mbotKey("Escape");
if (document.getElementById("rooms").className.indexOf("hidden") >= 0) throw new Error("first escape closed the dialog");
if (!mbotRoomName("乙")) throw new Error("room list lost");
if ((document.getElementById("room-thread").textContent || "") !== "") throw new Error("room thread stayed");
var mid = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (mid.length !== 0) throw new Error("open room still polling " + mid.length);
mbotKey("Escape");
if (document.getElementById("rooms").className.indexOf("hidden") < 0) throw new Error("second escape left the dialog");
var featureLeft = mbotHarness.timers.filter(function (timer) { return timer.ms === 5000; });
if (featureLeft.length !== 1) throw new Error("escape moved the feature cadence " + featureLeft.length);

function mbotRoomWalk(pred) {
  function walk(el) {
    if (!el) return null;
    if (pred(el)) return el;
    var kids = el.children || [];
    for (var i = 0; i < kids.length; i++) {
      var found = walk(kids[i]);
      if (found) return found;
    }
    return null;
  }
  return walk(document.getElementById("room-list"));
}
function mbotRoomBoxes() {
  var found = [];
  function walk(el) {
    if (!el) return;
    if (el.tagName === "input" && el.type === "checkbox") found.push(el);
    var kids = el.children || [];
    for (var i = 0; i < kids.length; i++) walk(kids[i]);
  }
  walk(document.getElementById("room-list"));
  return found;
}
function mbotRoomCreates() {
  return mbotHarness.calls.filter(function (call) {
    return call.method === "POST" && call.url === "/api/v1/bot-rooms";
  });
}
mbotHarness.roomList = [];
var createsBefore = mbotRoomCreates().length;
mbotClick(document.getElementById("open-rooms"));
var emptyList = document.getElementById("room-list");
if (emptyList.textContent.indexOf("还没有群聊") < 0) throw new Error("empty title " + emptyList.textContent);
if (emptyList.textContent.indexOf("建一个群，把几个 MBot 拉进来一起讨论。") < 0) throw new Error("empty hint " + emptyList.textContent);
var emptyNew = mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-empty-new"; });
if (!emptyNew || emptyNew.textContent !== "新建群聊") throw new Error("empty new " + (emptyNew && emptyNew.textContent));
mbotClick(emptyNew);
if (mbotRoomCreates().length !== createsBefore) throw new Error("empty button created a room");
if (document.getElementById("rooms").className.indexOf("hidden") >= 0) throw new Error("editor closed the dialog");
if (emptyList.textContent.indexOf("还没有群聊") >= 0) throw new Error("editor kept the empty title");
var editorName = mbotRoomWalk(function (el) { return el.tagName === "input" && el.className === "room-editor-name"; });
if (!editorName || editorName.placeholder !== "群聊") throw new Error("editor name " + (editorName && editorName.placeholder));
var editorBoxes = mbotRoomBoxes();
if (editorBoxes.length !== 3) throw new Error("editor members " + editorBoxes.length);
for (var eb = 0; eb < editorBoxes.length; eb++) if (!editorBoxes[eb].checked) throw new Error("member starts unchecked");
if (mbotRoomWalk(function (el) { return el.tagName === "select"; })) throw new Error("editor showed listen levels");
if (emptyList.textContent.indexOf("（主）") >= 0 || emptyList.textContent.indexOf("不听") >= 0) throw new Error("editor copied listen copy");
mbotKey("Escape");
if (document.getElementById("rooms").className.indexOf("hidden") >= 0) throw new Error("editor escape closed the dialog");
if (!mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-empty-new"; })) throw new Error("editor escape left the editor");
mbotClick(mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-empty-new"; }));
editorBoxes = mbotRoomBoxes();
for (var eu = 0; eu < editorBoxes.length; eu++) editorBoxes[eu].checked = false;
mbotClick(mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-save"; }));
if (mbotRoomCreates().length !== createsBefore) throw new Error("empty members created a room");
if (emptyList.textContent.indexOf("至少选一个 MBot") < 0) throw new Error("member notice " + emptyList.textContent);
for (var ek = 0; ek < editorBoxes.length; ek++) if (editorBoxes[ek].dataset.id === "linux-1") editorBoxes[ek].checked = true;
editorName = mbotRoomWalk(function (el) { return el.tagName === "input" && el.className === "room-editor-name"; });
editorName.value = "新群";
mbotClick(mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-save"; }));
var created = mbotRoomCreates();
if (created.length !== createsBefore + 1) throw new Error("editor save " + created.length);
var createdBody = created[created.length - 1].body || {};
if (createdBody.name !== "新群" || !createdBody.members || createdBody.members.length !== 1 || createdBody.members[0] !== "linux-1" || createdBody.attention) {
  throw new Error("editor body " + JSON.stringify(createdBody));
}
if (!mbotRoomWalk(function (el) { return el.tagName === "button" && el.id === "bot-room-empty-new"; })) throw new Error("save left the editor");
mbotKey("Escape");
if (document.getElementById("rooms").className.indexOf("hidden") < 0) throw new Error("empty escape left the dialog");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; }).length !== 0) throw new Error("empty editor polled");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 5000; }).length !== 1) throw new Error("empty editor moved the feature cadence");

function mbotMessagePosts() {
  return mbotHarness.calls.filter(function (call) {
    return call.method === "POST" && call.url.indexOf("/messages") >= 0;
  }).length;
}
var emptyChatPosts = mbotMessagePosts();
mbotHarness.roomList = [{ id: "empty-room", name: "空群" }];
mbotHarness.said = [];
mbotClick(document.getElementById("open-rooms"));
var emptyRoom = mbotRoomName("空群");
if (!emptyRoom) throw new Error("empty room missing");
mbotClick(emptyRoom);
var emptyThread = document.getElementById("room-thread");
if ((emptyThread.textContent || "") !== "还没有消息。用 @名字 点名某个 MBot。") throw new Error("empty chat " + emptyThread.textContent);
var emptyNote = null;
var threadKids = emptyThread.children || [];
for (var en = 0; en < threadKids.length; en++) {
  if (threadKids[en].className === "room-thread-empty") emptyNote = threadKids[en];
}
if (!emptyNote || emptyNote.tagName !== "p") throw new Error("empty chat node");
if (mbotMessagePosts() !== emptyChatPosts) throw new Error("empty chat posted");
mbotHarness.said = [{ id: "m-empty", text: "第一条" }];
var emptyPolls = mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; });
if (emptyPolls.length !== 1) throw new Error("empty chat poll " + emptyPolls.length);
emptyPolls[emptyPolls.length - 1].fn();
if ((emptyThread.textContent || "").indexOf("还没有消息") >= 0) throw new Error("empty chat stayed " + emptyThread.textContent);
if ((emptyThread.textContent || "").indexOf("第一条") < 0) throw new Error("empty chat bubble " + emptyThread.textContent);
threadKids = emptyThread.children || [];
for (var es = 0; es < threadKids.length; es++) {
  if (threadKids[es].className === "room-thread-empty") throw new Error("empty node stayed beside the bubble");
}
mbotKey("Escape");
mbotKey("Escape");
if ((document.getElementById("room-thread").textContent || "") !== "") throw new Error("left room kept the empty chat");
if (document.getElementById("rooms").className.indexOf("hidden") < 0) throw new Error("empty chat escape left the dialog");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 4000; }).length !== 0) throw new Error("empty chat left a room poll");
if (mbotHarness.timers.filter(function (timer) { return timer.ms === 5000; }).length !== 1) throw new Error("empty chat moved the feature cadence");
mbotHarness.said = null;

var roomComposer = document.getElementById("room-text");
if (!roomComposer || roomComposer.placeholder !== "说点什么，@ 可以点名 MBot") throw new Error("room placeholder " + (roomComposer && roomComposer.placeholder));
if (roomComposer.placeholder === "发到当前群") throw new Error("room placeholder stayed");

mbotHarness.nextConversation = {
  entries: [{
    id: "ask-1",
    kind: "message",
    data: {
      role: "assistant",
      content: "选一个",
      failed: true,
      askUser: { options: ["甲"], takeover: true },
      takeover: true,
      attentionReason: "payment_confirm"
    }
  }],
  next: 20
};
var askTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!askTimers.length) throw new Error("ask poll missing");
askTimers[askTimers.length - 1].fn();
var askThread = document.getElementById("thread");
if (askThread.textContent.indexOf("选一个") < 0) throw new Error("ask text missing " + askThread.textContent);
if (askThread.textContent.indexOf("payment_confirm") >= 0) throw new Error("raw attention painted " + askThread.textContent);
if (askThread.textContent.indexOf("支付") < 0) throw new Error("attention copy missing " + askThread.textContent);
var askBubble = null;
var askKids = askThread.children || [];
for (var ak = 0; ak < askKids.length; ak++) if (askKids[ak].dataset && askKids[ak].dataset.id === "ask-1") askBubble = askKids[ak];
if (!askBubble || !askBubble.classList.contains("failed")) throw new Error("failed style missing");
var askChoice = mbotFind(askThread, function (el) { return el.tagName === "button" && el.textContent === "甲"; }, "甲");
var takeButton = mbotFind(askThread, function (el) { return el.tagName === "button" && el.textContent === "接管"; }, "接管");
if (askThread.textContent.indexOf("打开电脑") >= 0) throw new Error("takeover label drifted");
mbotClick(askChoice);
var askSends = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url.indexOf("/api/v1/bots/") === 0 && call.url.indexOf("/messages") >= 0 && call.url.indexOf("/bot-rooms/") < 0;
});
if (askSends.length !== 2 || !askSends[1].body || askSends[1].body.content !== "甲") throw new Error("ask send " + JSON.stringify(askSends));
var askPatches = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] && call.body.entries[0].patch === true;
});
if (askPatches.length !== 1) throw new Error("ask patch count " + askPatches.length);
var askEntry = askPatches[0].body && askPatches[0].body.entries && askPatches[0].body.entries[0];
if (!askEntry || askPatches[0].body.client_id !== "mbot" || askEntry.bot_id !== "linux-1" || askEntry.id !== "ask-1" || askEntry.kind !== "message" || askEntry.patch !== true || !askEntry.data || askEntry.data.askResolved !== true) {
  throw new Error("ask patch " + JSON.stringify(askPatches[0] && askPatches[0].body));
}
function mbotSeek(root, pred) {
  function walk(el) {
    if (!el) return null;
    if (pred(el)) return el;
    var kids = el.children || [];
    for (var i = 0; i < kids.length; i++) {
      var found = walk(kids[i]);
      if (found) return found;
    }
    return null;
  }
  return walk(root);
}
if (mbotSeek(askThread, function (el) { return el.tagName === "button" && el.textContent === "甲"; })) throw new Error("ask card stayed after the choice");
mbotHarness.nextConversation = {
  entries: [{
    id: "ask-1",
    kind: "message",
    data: { role: "assistant", content: "选一个", askUser: { options: ["甲"] }, askResolved: true, takeover: true }
  }],
  next: 21
};
askTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
askTimers[askTimers.length - 1].fn();
var askCopies = 0;
askKids = askThread.children || [];
for (var ar = 0; ar < askKids.length; ar++) if (askKids[ar].dataset && askKids[ar].dataset.id === "ask-1") askCopies++;
if (askCopies !== 1) throw new Error("resolved ask duplicated " + askCopies);
if (mbotSeek(askThread, function (el) { return el.tagName === "button" && el.textContent === "甲"; })) throw new Error("resolved card came back");
takeButton = mbotFind(askThread, function (el) { return el.tagName === "button" && el.textContent === "接管"; }, "接管");
var socketsBeforeTake = mbotHarness.sockets.length;
mbotClick(takeButton);
if (document.getElementById("app").dataset.computer !== "open") throw new Error("takeover did not open the computer");
if (mbotHarness.sockets.length !== socketsBeforeTake + 1) throw new Error("takeover did not open the picture");
mbotClick(document.getElementById("computer-close"));
if (document.getElementById("app").dataset.computer !== "closed") throw new Error("takeover left the computer open");

mbotClick(document.getElementById("computer-toggle"));
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "休眠机"; }, "休眠机"));
var lateStage = document.getElementById("computer-stage");
if (lateStage.textContent.indexOf("这台电脑现在没开着") < 0) throw new Error("asleep missing before late wake");
mbotHarness.defer = function (rec) { return rec.method === "POST" && rec.url === "/api/v1/bots/sleep-1/desktop"; };
mbotClick(mbotFind(lateStage, function (el) { return el.tagName === "button" && el.textContent === "唤醒"; }, "唤醒"));
var socketsBeforeLateWake = mbotHarness.sockets.length;
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
if (mbotHarness.sockets.length !== socketsBeforeLateWake + 1) throw new Error("linux picture did not open over a held wake");
var lateSocket = mbotHarness.sockets[mbotHarness.sockets.length - 1];
mbotHarness.flush();
if (lateSocket.closed) throw new Error("late wake closed the picture the operator just opened");
if (mbotHarness.sockets.length !== socketsBeforeLateWake + 1) throw new Error("late wake opened another picture");
mbotHarness.defer = null;
mbotHarness.nextDesktop = { status: 200, data: { desktop_state: "unavailable" } };
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
var unavailableStage = document.getElementById("computer-stage");
if (unavailableStage.textContent.indexOf("电脑暂时不可用") < 0) throw new Error("unavailable copy " + unavailableStage.textContent);
if (unavailableStage.textContent.indexOf("这台电脑现在没开着") >= 0) throw new Error("unavailable used the asleep sentence");
if (mbotSeek(unavailableStage, function (el) { return el.tagName === "button" && el.textContent === "唤醒"; })) throw new Error("unavailable offered wake");
if (document.getElementById("computer-lock").textContent) throw new Error("unavailable showed the readonly line");

mbotClick(document.getElementById("login-back"));
mbotClick(document.getElementById("login-back"));
if (document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("login step was not reset to the contact");
function mbotBotGets() {
  return mbotHarness.calls.filter(function (call) {
    return call.method === "GET" && call.url === "/api/v1/bots";
  }).length;
}
mbotHarness.authBody = { status: 200, data: { ok: true } };
document.getElementById("mbot-contact").value = "a@b.c";
mbotHarness.defer = function (rec) { return rec.url.indexOf("/send-code") >= 0; };
mbotSubmit(document.getElementById("login-card"));
if (!mbotHarness.pending.length) throw new Error("send-code was not held");
mbotClick(document.getElementById("login-back"));
mbotHarness.flush();
if (!document.getElementById("screen-code").classList.contains("hidden")) throw new Error("stale send-code opened the code screen");
if (document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("stale send-code left the contact step");
if (document.getElementById("login-error").textContent) throw new Error("stale send-code painted " + document.getElementById("login-error").textContent);
mbotHarness.defer = null;
mbotSubmit(document.getElementById("login-card"));
if (document.getElementById("screen-code").classList.contains("hidden")) throw new Error("send-code did not open the code screen");
document.getElementById("mbot-code").value = "123456";
mbotHarness.defer = function (rec) { return rec.url.indexOf("/verify") >= 0; };
mbotSubmit(document.getElementById("login-card"));
mbotClick(document.getElementById("login-back"));
document.getElementById("mbot-contact").value = "b@b.c";
mbotSubmit(document.getElementById("login-card"));
var botsBeforeLateVerify = mbotBotGets();
mbotHarness.flush();
if (mbotBotGets() !== botsBeforeLateVerify) throw new Error("stale verify entered the app");
if (document.getElementById("screen-code").classList.contains("hidden")) throw new Error("stale verify left the current code step");
mbotHarness.defer = null;

// ---------- The group name is edited in the head, not in the composer ----------
mbotHarness.roomList = [{ id: "r-new", name: "新组" }];
mbotHarness.said = [];
mbotClick(document.getElementById("open-rooms"));
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "新组"; }, "新组"));
var roomField = document.getElementById("room-name");
if (roomField.classList.contains("hidden")) throw new Error("the group name field stayed hidden");
if (roomField.value !== "新组") throw new Error("the group name field is empty: " + roomField.value);
roomField.value = "改过的组";
var roomKeys = roomField._listeners.keydown || [];
for (var rk = 0; rk < roomKeys.length; rk++) roomKeys[rk]({ key: "Enter", preventDefault: function () {} });
var renames = mbotHarness.calls.filter(function (call) {
  return call.method === "PUT" && call.url === "/api/v1/bot-rooms/r-new";
});
if (renames.length !== 1) throw new Error("group rename " + JSON.stringify(renames));
if (!renames[0].body || renames[0].body.name !== "改过的组") throw new Error("rename body " + JSON.stringify(renames[0].body));

// ---------- The speaker is named, the bots' progress chatter is folded ----------
mbotHarness.said = [
  { id: "p1", from: "human", text: "我说的", created_at: "2026-12-13T06:00:00Z" },
  { id: "p2", from: "linux-1", text: "机器人说的", created_at: "2026-12-13T06:01:00Z" },
  { id: "p3", from: "phone-1", message_kind: "process", text: "内部进展", created_at: "2026-12-13T06:02:00Z" }
];
var namedRoom = mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "新组"; }, "新组");
mbotClick(namedRoom);
var groupText = document.getElementById("room-thread").textContent;
if (groupText.indexOf("我说的") < 0 || groupText.indexOf("机器人说的") < 0) throw new Error("group text " + groupText);
if (groupText.indexOf("Linux机") < 0) throw new Error("the speaker is not named " + groupText);
if (groupText.indexOf("内部进展") < 0) throw new Error("the process note was dropped " + groupText);
var processBubble = mbotFind(document.getElementById("room-thread"), function (el) { return el.classList && el.classList.contains("is-process"); }, "process note");
if (!processBubble) throw new Error("the process note is not folded");
var processToggle = mbotFind(processBubble, function (el) { return el.tagName === "button" && el.textContent === "过程消息"; }, "process toggle");
mbotClick(processToggle);
if (processBubble.textContent.indexOf("收起过程") < 0) throw new Error("the process note did not open");
mbotKey("Escape");
mbotKey("Escape");

// ---------- The settings pages read as lines, not as a JSON dump ----------
mbotClick(document.getElementById("open-settings"));
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "机器人"; }, "机器人"));
var botCard = mbotFind(document.getElementById("settings-body"), function (el) { return el.classList && el.classList.contains("bot-card"); }, "bot card");
if (!botCard) throw new Error("the robot page has no card");
var cardName = mbotFind(botCard, function (el) { return el.tagName === "input" && el.className === "bot-card-name"; }, "name field");
if (cardName.value !== "Linux机") throw new Error("the robot name is wrong " + cardName.value);
cardName.value = "改个名";
var cardSave = mbotFind(botCard, function (el) { return el.tagName === "button" && el.textContent === "保存"; }, "save");
mbotClick(cardSave);
var botPatches = mbotHarness.calls.filter(function (call) { return call.method === "PATCH" && call.url === "/api/v1/bots/linux-1"; });
if (botPatches.length !== 1) throw new Error("robot rename " + JSON.stringify(botPatches));
if (!botPatches[0].body || botPatches[0].body.name !== "改个名") throw new Error("rename body " + JSON.stringify(botPatches[0].body));
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "模型"; }, "模型"));
if (document.getElementById("settings-body").textContent.indexOf("技术详情") < 0) throw new Error("the technical detail is missing");
mbotClick(document.getElementById("settings-close"));

// ---------- A tap on a scaled picture lands on the right spot of the device.
//            The hand is on the screen only after 取得控制权; watch-only
//            taps are refused. ----------
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "手机"; }, "手机"));
var phoneImage = mbotFind(document.getElementById("computer-stage"), function (el) { return el.tagName === "img"; }, "phone frame");
if (!phoneImage) throw new Error("the phone frame was not painted");
phoneImage.naturalWidth = 1080;
phoneImage.naturalHeight = 2400;
phoneImage.width = 270;
phoneImage.height = 600;
var tapStage = document.getElementById("computer-stage");
if (typeof tapStage.onpointerdown !== "function") throw new Error("the phone has no tap handler");
tapStage.onpointerdown({ target: phoneImage, offsetX: 27, offsetY: 60 });
var phoneTaps = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/phone-1/desktop/input";
});
if (phoneTaps.length !== 0) throw new Error("watch-only tap was sent " + JSON.stringify(phoneTaps));
var phoneTake = mbotFind(document.getElementById("panel-computer"), function (el) {
  return el.tagName === "button" && el.textContent === "取得控制权";
}, "取得控制权");
mbotClick(phoneTake);
var controlHolds = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/phone-1/desktop/control" && call.body && call.body.hold === true;
});
if (controlHolds.length !== 1) throw new Error("the control hold was not posted " + JSON.stringify(controlHolds));
phoneImage = mbotFind(tapStage, function (el) { return el.tagName === "img"; }, "phone frame after take");
phoneImage.naturalWidth = 1080;
phoneImage.naturalHeight = 2400;
phoneImage.width = 270;
phoneImage.height = 600;
tapStage.onpointerdown({ target: phoneImage, offsetX: 27, offsetY: 60 });
phoneTaps = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/phone-1/desktop/input";
});
if (phoneTaps.length !== 1) throw new Error("tap count " + phoneTaps.length);
if (!phoneTaps[0].body || phoneTaps[0].body.x !== 108 || phoneTaps[0].body.y !== 240) {
  throw new Error("tap point " + JSON.stringify(phoneTaps[0].body));
}
var phoneWatch = mbotFind(document.getElementById("panel-computer"), function (el) {
  return el.tagName === "button" && el.textContent === "仅观看";
}, "仅观看");
mbotClick(phoneWatch);
var controlDrops = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/phone-1/desktop/control" && call.body && call.body.hold === false;
});
if (controlDrops.length !== 1) throw new Error("the control release was not posted " + JSON.stringify(controlDrops));
phoneImage = mbotFind(tapStage, function (el) { return el.tagName === "img"; }, "phone frame after release");
phoneImage.naturalWidth = 1080;
phoneImage.naturalHeight = 2400;
phoneImage.width = 270;
phoneImage.height = 600;
tapStage.onpointerdown({ target: phoneImage, offsetX: 27, offsetY: 60 });
phoneTaps = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/phone-1/desktop/input";
});
if (phoneTaps.length !== 1) throw new Error("a released tap was sent " + JSON.stringify(phoneTaps));

// ---------- A message that arrives while the page is not in front is unread ----------
mbotClick(mbotFind(document.getElementById("bot-rows"), function (el) { return el.tagName === "button" && el.textContent === "Linux机"; }, "Linux机"));
document.hasFocus = function () { return false; };
mbotHarness.nextConversation = { entries: [{ id: "unread-1", kind: "message", data: { role: "assistant", content: "你不在时来的" } }], next: 30 };
var unreadTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!unreadTimers.length) throw new Error("the conversation poll is not running");
unreadTimers[unreadTimers.length - 1].fn();
var linuxRow = mbotFind(document.getElementById("bot-rows"), function (el) { return el.dataset && el.dataset.botId === "linux-1"; }, "linux row");
if (!linuxRow.classList.contains("is-unread")) throw new Error("the unread mark is missing");
document.hasFocus = function () { return true; };

// ---------- The message goes into the shared journal, so the other
//            clients of this person see it too ----------
mbotHarness.nextMessageStatus = 0;
document.getElementById("composer-text").value = "写进共享日志的那条";
mbotSubmit(document.getElementById("composer"));
var journalWrites = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] && call.body.entries[0].patch !== true;
});
if (!journalWrites.length) throw new Error("the message was not written to the shared journal");
var journalEntry = journalWrites[journalWrites.length - 1].body.entries[0];
if (journalWrites[journalWrites.length - 1].body.client_id !== "mbot") throw new Error("journal client id");
if (!journalEntry || journalEntry.kind !== "message" || journalEntry.bot_id !== "linux-1") throw new Error("journal entry " + JSON.stringify(journalEntry));
if (!journalEntry.data || journalEntry.data.role !== "user" || journalEntry.data.content !== "写进共享日志的那条") throw new Error("journal data " + JSON.stringify(journalEntry.data));
var dispatched = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
});
var dispatchedID = dispatched[dispatched.length - 1].body.client_message_id;
if (!dispatchedID || journalEntry.id !== dispatchedID) throw new Error("the journal id and the turn id differ " + journalEntry.id + " / " + dispatchedID);
// The journal copy lands on the bubble that is already here: one line, not two.
var journalBubbles = 0;
var threadKids2 = document.getElementById("thread").children || [];
for (var jb = 0; jb < threadKids2.length; jb++) {
  if (threadKids2[jb].textContent.indexOf("写进共享日志的那条") >= 0) journalBubbles++;
}
if (journalBubbles !== 1) throw new Error("the message shows twice " + journalBubbles);
mbotHarness.nextConversation = { entries: [{ id: dispatchedID, bot_id: "linux-1", kind: "message", at: "2026-12-13T07:30:00Z", data: { role: "user", content: "写进共享日志的那条" } }], next: 50 };
var journalPoll = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
journalPoll[journalPoll.length - 1].fn();
var journalBubbles2 = 0;
var threadKids3 = document.getElementById("thread").children || [];
for (var jc = 0; jc < threadKids3.length; jc++) {
  if (threadKids3[jc].textContent.indexOf("写进共享日志的那条") >= 0) journalBubbles2++;
}
if (journalBubbles2 !== 1) throw new Error("the journal copy made a second bubble " + journalBubbles2);

// ---------- Coming back to the window clears the unread mark ----------
document.hasFocus = function () { return false; };
mbotHarness.nextConversation = { entries: [{ id: "unread-2", kind: "message", data: { role: "assistant", content: "你不在时来的第二条" } }], next: 60 };
var focusPoll = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!focusPoll.length) throw new Error("the conversation poll is not running");
focusPoll[focusPoll.length - 1].fn();
var linuxRow2 = mbotFind(document.getElementById("bot-rows"), function (el) { return el.dataset && el.dataset.botId === "linux-1"; }, "linux row");
if (!linuxRow2.classList.contains("is-unread")) throw new Error("the unread mark is missing");
document.hasFocus = function () { return true; };
var focusHandlers = window.windowListeners.focus || [];
if (!focusHandlers.length) throw new Error("the page does not watch for the window coming back");
for (var fh = 0; fh < focusHandlers.length; fh++) focusHandlers[fh]();
if (linuxRow2.classList.contains("is-unread")) throw new Error("the unread mark stayed after the window came back");

// ---------- A message that did not arrive says so, and can be sent again ----------
var sendsBeforeFailure = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
}).length;
mbotHarness.nextMessageStatus = 503;
document.getElementById("composer-text").value = "发不出去的那条";
mbotSubmit(document.getElementById("composer"));
var failedBubble = mbotFind(document.getElementById("thread"), function (el) {
  return el.classList && el.classList.contains("failed") && el.textContent.indexOf("发不出去的那条") >= 0;
}, "failed bubble");
if (!failedBubble) throw new Error("the failed message is not marked");
if (failedBubble.textContent.indexOf("服务器") < 0) throw new Error("the failure is not explained " + failedBubble.textContent);
var retryButton = mbotFind(failedBubble, function (el) { return el.tagName === "button" && el.textContent === "重试"; }, "retry");
if (!retryButton) throw new Error("the failed message has no retry");
mbotClick(retryButton);
if (failedBubble.classList.contains("failed")) throw new Error("the retry did not clear the failure");
var chatRetries = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
});
if (chatRetries.length !== sendsBeforeFailure + 2) throw new Error("the retry did not send again " + chatRetries.length);

// ---------- The hub stopped answering: back off, and say so ----------
if (!document.getElementById("chat-offline").classList.contains("hidden")) throw new Error("the offline notice was on before anything failed");
mbotHarness.nextConversationFails = 1;
var poll400 = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!poll400.length) throw new Error("the conversation poll is not running");
poll400[poll400.length - 1].fn();
var poll800 = mbotHarness.timers.filter(function (timer) { return timer.ms === 800; });
if (!poll800.length) throw new Error("the poll did not back off after one failure");
mbotHarness.nextConversationFails = 1;
poll800[poll800.length - 1].fn();
var poll1600 = mbotHarness.timers.filter(function (timer) { return timer.ms === 1600; });
if (!poll1600.length) throw new Error("the poll did not keep backing off");
if (document.getElementById("chat-offline").classList.contains("hidden")) throw new Error("the offline notice is missing");
poll1600[poll1600.length - 1].fn();
var pollBack = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!pollBack.length) throw new Error("the poll did not come back to its normal pace");
if (!document.getElementById("chat-offline").classList.contains("hidden")) throw new Error("the offline notice stayed after the hub answered again");

// ---------- A new message does not drag the reader back to the bottom ----------
var chatThread = document.getElementById("thread");
chatThread.clientHeight = 100;
chatThread.scrollHeight = 500;
chatThread.scrollTop = 100;
mbotHarness.nextConversation = { entries: [{ id: "far-2", kind: "message", data: { role: "assistant", content: "远处来的新消息" } }], next: 40 };
var pollTimers2 = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!pollTimers2.length) throw new Error("the conversation poll is not running");
pollTimers2[pollTimers2.length - 1].fn();
if (chatThread.scrollTop !== 100) throw new Error("the reader was dragged to the bottom " + chatThread.scrollTop);
if (chatThread.textContent.indexOf("远处来的新消息") < 0) throw new Error("the new message is missing");

// ---------- A session that expired goes back to the login card ----------
mbotHarness.nextConversationStatus = 401;
var expiredTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!expiredTimers.length) throw new Error("the conversation poll stopped before the expiry");
expiredTimers[expiredTimers.length - 1].fn();
if (document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("the expired session did not go back to the login card");
if (document.getElementById("login-error").textContent.indexOf("过期") < 0) {
  throw new Error("the expired session is not explained " + document.getElementById("login-error").textContent);
}
if (!document.getElementById("app").classList.contains("hidden")) throw new Error("the expired session left the workbench on screen");
var expiryReleases = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.body && call.body.release === true;
});
if (!expiryReleases.length) throw new Error("the expired session kept the desktop watch");
// ---------- A login request that never answers must not freeze the page ----------
mbotHarness.defer = function (rec) { return rec.url.indexOf("/send-code") >= 0; };
document.getElementById("mbot-contact").value = "watchdog@example.com";
mbotSubmit(document.getElementById("login-card"));
var watchdog = mbotHarness.timers.filter(function (timer) { return timer.ms === 20000; });
if (!watchdog.length) throw new Error("the login has no watchdog");
watchdog[watchdog.length - 1].fn();
if (document.getElementById("login-next").disabled) throw new Error("the watchdog did not release the button");
if (document.getElementById("login-error").textContent.indexOf("网络") < 0) {
  throw new Error("the watchdog did not explain itself " + document.getElementById("login-error").textContent);
}
mbotHarness.defer = null;


// ---------- The robot list shows what every robot last said, and marks
//            the ones the person has not read ----------
// The session expired above and the page went back to the login card, so
// sign in again before testing the workbench.
mbotHarness.defer = null;
mbotHarness.authBody = { status: 200, data: { ok: true } };
document.getElementById("mbot-contact").value = "back@example.com";
mbotSubmit(document.getElementById("login-card"));
document.getElementById("mbot-code").value = "123456";
mbotSubmit(document.getElementById("login-card"));
mbotById["composer-text"].tagName = "TEXTAREA";
mbotById["room-text"].tagName = "TEXTAREA";
mbotById["bot-search"].tagName = "INPUT";
mbotClick(mbotBotRow("linux-1"));
mbotHarness.overview = {
  head: 40,
  items: [
    { bot_id: "linux-1", seq: 12, at: "2026-12-13T07:00:00Z", role: "assistant", text: "机器人最后说的那句" },
    { bot_id: "phone-1", seq: 13, at: "2026-12-13T07:01:00Z", role: "user", text: "本人最后说的那句" }
  ]
};
var overviewTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 2000; });
if (!overviewTimers.length) throw new Error("the overview poll is not running");
overviewTimers[overviewTimers.length - 1].fn();
var linuxRow = mbotBotRow("linux-1");
var phoneRow = mbotBotRow("phone-1");
if (linuxRow.textContent.indexOf("机器人最后说的那句") < 0) throw new Error("the preview is missing " + linuxRow.textContent);
if (phoneRow.textContent.indexOf("我：本人最后说的那句") < 0) throw new Error("the own preview is not marked " + phoneRow.textContent);
if (String(linuxRow.getAttribute("aria-label")).indexOf("机器人最后说的那句") < 0) {
  throw new Error("the preview is not read out " + linuxRow.getAttribute("aria-label"));
}
if (linuxRow.classList.contains("is-unread")) throw new Error("the robot in front was marked unread");
if (!phoneRow.classList.contains("is-unread")) throw new Error("the other robot was not marked unread");
// Opening the robot clears its mark: what is in front has been read.
mbotClick(mbotBotRow("phone-1"));
if (mbotBotRow("phone-1").classList.contains("is-unread")) throw new Error("the unread mark stayed on the opened robot");

// ---------- The group chat completes the names you can @ ----------
mbotHarness.roomList = [{ id: "r-mention", name: "点名群", members: ["linux-1", "phone-1"] }];
mbotHarness.said = [];
mbotClick(document.getElementById("open-rooms"));
mbotClick(mbotFind(document.getElementById("room-list"), function (el) { return el.tagName === "button" && el.textContent === "点名群"; }, "点名群"));
var mentionField = document.getElementById("room-text");
mentionField.value = "@手";
var mentionInputs = mentionField._listeners.input || [];
if (!mentionInputs.length) throw new Error("the room composer does not watch for typing");
mentionInputs[0]({ target: mentionField });
var mentionBox = document.getElementById("room-mentions");
if (mentionBox.classList.contains("hidden")) throw new Error("the mention list stayed hidden");
if (mentionBox.textContent.indexOf("手机") < 0) throw new Error("the mention list is empty " + mentionBox.textContent);
if (mentionBox.textContent.indexOf("Linux机") >= 0) throw new Error("the mention list ignored the prefix " + mentionBox.textContent);
mbotClick(mbotFind(mentionBox, function (el) { return el.tagName === "button" && el.textContent === "手机"; }, "手机"));
if (mentionField.value !== "@手机 ") throw new Error("the mention was not inserted: " + mentionField.value);
if (!mentionBox.classList.contains("hidden")) throw new Error("the mention list stayed open");
mbotKey("Escape");
mbotKey("Escape");

// ---------- A message of your own can be edited and taken back ----------
mbotClick(mbotBotRow("linux-1"));
document.getElementById("composer-text").value = "可以改的那条";
mbotSubmit(document.getElementById("composer"));
var ownBubble = mbotFind(document.getElementById("thread"), function (el) {
  return el.classList && el.classList.contains("mine") && el.textContent.indexOf("可以改的那条") >= 0;
}, "own bubble");
mbotClick(mbotFind(ownBubble, function (el) { return el.tagName === "button" && el.textContent === "⋯"; }, "message actions"));
var messageMenu = mbotFind(ownBubble, function (el) { return el.classList && el.classList.contains("msg-menu"); }, "message menu");
mbotClick(mbotFind(messageMenu, function (el) { return el.tagName === "button" && el.textContent === "编辑"; }, "edit"));
var editor = mbotFind(ownBubble, function (el) { return el.classList && el.classList.contains("msg-edit"); }, "editor");
var editField = mbotFind(editor, function (el) { return el.tagName === "textarea"; }, "edit field");
editField.value = "改过的那条";
mbotClick(mbotFind(editor, function (el) { return el.tagName === "button" && el.textContent === "保存"; }, "save"));
var editWrites = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] && call.body.entries[0].patch !== true &&
    call.body.entries[0].data && call.body.entries[0].data.content === "改过的那条";
});
if (editWrites.length !== 1) throw new Error("the edit was not written " + editWrites.length);
if (editWrites[0].body.client_id !== "mbot") throw new Error("the edit client id");
if (ownBubble.textContent.indexOf("改过的那条") < 0) throw new Error("the edited text is not on screen " + ownBubble.textContent);
mbotClick(mbotFind(ownBubble, function (el) { return el.tagName === "button" && el.textContent === "⋯"; }, "message actions again"));
var retractMenu = mbotFind(ownBubble, function (el) { return el.classList && el.classList.contains("msg-menu"); }, "message menu again");
mbotHarness.nextConversationSave = { status: 200, data: { head: 70, assigned: [{ bot_id: "linux-1", id: "x", seq: 70, created_seq: 70 }] } };
mbotClick(mbotFind(retractMenu, function (el) { return el.tagName === "button" && el.textContent === "撤回"; }, "retract"));
var retracts = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] && call.body.entries[0].patch === true &&
    call.body.entries[0].data && call.body.entries[0].data.retracted === true;
});
if (retracts.length !== 1) throw new Error("the retract was not written " + retracts.length);
if (ownBubble.textContent.indexOf("（已撤回）") < 0) throw new Error("the message is not marked as taken back " + ownBubble.textContent);
if (ownBubble.textContent.indexOf("改过的那条") >= 0) throw new Error("the taken back text is still on screen");

// ---------- The shortcuts ----------
mbotKey("/", { ctrlKey: true });
var shortcutPanel = document.getElementById("shortcuts");
if (shortcutPanel.classList.contains("hidden")) throw new Error("the shortcut panel stayed hidden");
if (document.getElementById("shortcut-list").textContent.indexOf("搜索机器人") < 0) throw new Error("the shortcut list is empty");
mbotKey("Escape");
if (!shortcutPanel.classList.contains("hidden")) throw new Error("the shortcut panel stayed open");
document.getElementById("bot-search")._focused = false;
mbotKey("k", { ctrlKey: true });
if (!document.getElementById("bot-search")._focused) throw new Error("the shortcut did not focus the search");
document.getElementById("bot-search")._focused = false;
mbotKey("/");
if (!document.getElementById("bot-search")._focused) throw new Error("the slash did not focus the search");
document.getElementById("bot-search")._focused = false;
mbotKey("/", { target: document.getElementById("composer-text") });
if (document.getElementById("bot-search")._focused) throw new Error("the slash stole the keystroke");
document.getElementById("composer-text").value = "快捷键发出去的那条";
var sendsBeforeShortcut = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
}).length;
mbotKey("Enter", { ctrlKey: true });
var sendsAfterShortcut = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
}).length;
if (sendsAfterShortcut !== sendsBeforeShortcut + 1) throw new Error("the shortcut did not send " + sendsAfterShortcut);
if (document.getElementById("composer-text").value !== "") throw new Error("the composer kept the text");
var selectedBefore = mbotSelectedRow().dataset.botId;
mbotKey("ArrowDown", { altKey: true });
var selectedAfter = mbotSelectedRow().dataset.botId;
if (selectedAfter === selectedBefore) throw new Error("the shortcut did not switch the robot " + selectedAfter);


// Enter picks the name: the message must not be sent instead.
mentionField.value = "@";
mentionInputs[0]({ target: mentionField });
var roomPostsBefore = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url.indexOf("/bot-rooms/") >= 0 && call.url.indexOf("/messages") >= 0;
}).length;
var mentionKeys = mentionField._listeners.keydown || [];
if (!mentionKeys.length) throw new Error("the room composer has no key handler");
// 浏览器把同一个事件对象交给每一个监听器：点名表要靠它把「回车」标记成
// 已经被处理，后面的「回车发送」才不会把消息发出去。
var enterEvent = { key: "Enter", preventDefault: function () {}, stopImmediatePropagation: function () {} };
for (var mk = 0; mk < mentionKeys.length; mk++) mentionKeys[mk](enterEvent);
if (mentionField.value !== "@all ") throw new Error("enter did not pick the name: " + mentionField.value);
var roomPostsAfter = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url.indexOf("/bot-rooms/") >= 0 && call.url.indexOf("/messages") >= 0;
}).length;
if (roomPostsAfter !== roomPostsBefore) throw new Error("enter sent the message instead of picking the name");

// A message that is not in the shared journal yet can still be taken back:
// the patch finds nothing, so the whole line goes back with the mark.
document.getElementById("composer-text").value = "刚说的那条";
mbotSubmit(document.getElementById("composer"));
var freshBubble = mbotFind(document.getElementById("thread"), function (el) {
  return el.classList && el.classList.contains("mine") && el.textContent.indexOf("刚说的那条") >= 0;
}, "fresh bubble");
mbotClick(mbotFind(freshBubble, function (el) { return el.tagName === "button" && el.textContent === "⋯"; }, "fresh actions"));
var freshMenu = mbotFind(freshBubble, function (el) { return el.classList && el.classList.contains("msg-menu"); }, "fresh menu");
mbotHarness.nextConversationSave = { status: 200, data: { head: 80 } };
mbotClick(mbotFind(freshMenu, function (el) { return el.tagName === "button" && el.textContent === "撤回"; }, "fresh retract"));
var fullRetracts = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] && call.body.entries[0].patch !== true &&
    call.body.entries[0].data && call.body.entries[0].data.retracted === true;
});
if (fullRetracts.length !== 1) throw new Error("the fallback write is missing " + fullRetracts.length);
if (freshBubble.textContent.indexOf("（已撤回）") < 0) throw new Error("the fresh message is not marked as taken back " + freshBubble.textContent);
// ---------- 取得控制权 reconnects the picture with the input lane, and the
//            lease badge follows the socket's own word ----------
mbotClick(mbotBotRow("linux-1"));
var takeBtn = mbotFind(document.getElementById("panel-computer"), function (el) {
  return el.tagName === "button" && el.textContent === "取得控制权";
}, "取得控制权 for linux");
mbotClick(takeBtn);
var linuxControl = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop/control" && call.body && call.body.hold === true;
});
if (linuxControl.length !== 1) throw new Error("linux control " + JSON.stringify(linuxControl));
if (mbotHarness.sockets.length < 2) throw new Error("the control socket was not opened");
var controlSocket = mbotHarness.sockets[mbotHarness.sockets.length - 1];
if (controlSocket.url !== "wss://hub.example/api/v1/desktop-handoff/tok/h264?input=1") {
  throw new Error("control socket " + controlSocket.url);
}
if (!document.getElementById("computer-lock").classList.contains("hidden")) {
  throw new Error("the readonly line stayed under control");
}
controlSocket.onmessage({ data: JSON.stringify({ type: "hello", input: true, display_state: "running" }) });
var statusLine = document.getElementById("computer-status");
if (statusLine.textContent !== "正在观看桌面" || statusLine.classList.contains("hidden")) {
  throw new Error("hello badge " + statusLine.textContent);
}
controlSocket.onmessage({ data: JSON.stringify({ type: "lease", holder: "you", input: true }) });
if (statusLine.textContent !== "你在控制" || statusLine.classList.contains("hidden")) {
  throw new Error("lease badge " + statusLine.textContent);
}
var stageCanvas = mbotFind(document.getElementById("computer-stage"), function (el) { return el.tagName === "canvas"; }, "control canvas");
stageCanvas.width = 320;
stageCanvas.height = 180;
var sentBeforeInput = controlSocket.sent.length;
var canvasDown = (stageCanvas._listeners.pointerdown || [])[0];
if (!canvasDown) throw new Error("the canvas has no pointer handler");
canvasDown({ button: 0, clientX: 160, clientY: 90, preventDefault: function () {} });
var flushTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 0; });
if (!flushTimers.length) throw new Error("the input batch was not queued");
for (var ft = flushTimers.length - 1; ft >= 0; ft--) {
  flushTimers[ft].fn();
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== flushTimers[ft]; });
}
if (controlSocket.sent.length <= sentBeforeInput) throw new Error("no input was sent");
var inputMessage = JSON.parse(controlSocket.sent[controlSocket.sent.length - 1]);
if (inputMessage.type !== "input" || !inputMessage.events || !inputMessage.events.length) {
  throw new Error("input message " + JSON.stringify(inputMessage));
}
if (inputMessage.events[0].t !== "down" || inputMessage.events[0].b !== 1 || inputMessage.events[0].x !== 0.5 || inputMessage.events[0].y !== 0.5) {
  throw new Error("input event " + JSON.stringify(inputMessage.events[0]));
}
var canvasKey = (stageCanvas._listeners.keydown || [])[0];
if (!canvasKey) throw new Error("the canvas has no key handler");
var sentBeforeKey = controlSocket.sent.length;
canvasKey({ code: "KeyA", preventDefault: function () {} });
var keyTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 0; });
for (var kt = keyTimers.length - 1; kt >= 0; kt--) {
  keyTimers[kt].fn();
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== keyTimers[kt]; });
}
var keyMessage = JSON.parse(controlSocket.sent[controlSocket.sent.length - 1]);
if (keyMessage.type !== "input" || keyMessage.events[0].t !== "key" || keyMessage.events[0].code !== "KeyA" || keyMessage.events[0].down !== true) {
  throw new Error("key event " + JSON.stringify(keyMessage));
}
// 触控板一格滚不出满格：增量攒到 100 才发一格。
var canvasWheel = (stageCanvas._listeners.wheel || [])[0];
if (!canvasWheel) throw new Error("the canvas has no wheel handler");
var sentBeforeWheel = controlSocket.sent.length;
canvasWheel({ deltaY: 60, deltaX: 0, preventDefault: function () {} });
var smallTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 0; });
for (var st1 = smallTimers.length - 1; st1 >= 0; st1--) {
  smallTimers[st1].fn();
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== smallTimers[st1]; });
}
if (controlSocket.sent.length !== sentBeforeWheel) throw new Error("a sub-cell wheel was sent");
canvasWheel({ deltaY: 60, deltaX: 0, preventDefault: function () {} });
smallTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 0; });
for (var st2 = smallTimers.length - 1; st2 >= 0; st2--) {
  smallTimers[st2].fn();
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== smallTimers[st2]; });
}
if (controlSocket.sent.length <= sentBeforeWheel) throw new Error("the accumulated wheel was not sent");
var wheelMessage = JSON.parse(controlSocket.sent[controlSocket.sent.length - 1]);
if (wheelMessage.type !== "input" || wheelMessage.events[0].t !== "wheel" || wheelMessage.events[0].dy !== 1) {
  throw new Error("wheel event " + JSON.stringify(wheelMessage));
}
// The hold itself only lasts 20 seconds: the 8s heartbeat re-claims it while
// the person keeps the keyboard.
var heartbeatTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 8000; });
if (!heartbeatTimers.length) throw new Error("the control heartbeat is not armed");
var holdsBeforeHeartbeat = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop/control" && call.body && call.body.hold === true;
}).length;
for (var hb = 0; hb < heartbeatTimers.length; hb++) heartbeatTimers[hb].fn();
var holdsAfterHeartbeat = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop/control" && call.body && call.body.hold === true;
}).length;
if (holdsAfterHeartbeat !== holdsBeforeHeartbeat + 1) throw new Error("the heartbeat did not re-claim " + holdsBeforeHeartbeat + "->" + holdsAfterHeartbeat);

// The lease moving to the bot stops the hand: the badge says who is driving.
controlSocket.onmessage({ data: JSON.stringify({ type: "lease", holder: "bot", input: false }) });
if (statusLine.textContent !== "Bot 正在操作") throw new Error("bot lease badge " + statusLine.textContent);
var sentAfterLease = controlSocket.sent.length;
canvasKey({ code: "KeyB", preventDefault: function () {} });
var leaseTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 0; });
for (var lt = leaseTimers.length - 1; lt >= 0; lt--) {
  leaseTimers[lt].fn();
  mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== leaseTimers[lt]; });
}
if (controlSocket.sent.length !== sentAfterLease) throw new Error("input was sent without the lease");

// ---------- 交还给 MBot hands the desktop back and drops the keyboard ----------
mbotClick(document.getElementById("computer-handback"));
var handbacks = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop/handback";
});
if (handbacks.length !== 1) throw new Error("the handback was not posted " + JSON.stringify(handbacks));
var backSocket = mbotHarness.sockets[mbotHarness.sockets.length - 1];
if (backSocket.url !== "wss://hub.example/api/v1/desktop-handoff/tok/h264") {
  throw new Error("handback socket " + backSocket.url);
}

// ---------- 任务 tab lists the runs and its buttons drive them ----------
mbotHarness.activeRuns = [
  {
    run_id: "run-1", bot_id: "linux-1", status: "running", task: "整理周报",
    step: "读邮箱", next_step: "写摘要", waiting_for_user: false
  },
  {
    run_id: "run-2", bot_id: "linux-1", status: "running", task: "盯库存",
    waiting_for_user: true, commitment_pending_ask: { question: "补货还是等待？", options: ["补货", "再等等"] }
  }
];
var tasksTab = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "tasks";
}, "tasks tab");
mbotClick(tasksTab);
var runsReads = mbotHarness.calls.filter(function (call) {
  return call.method === "GET" && call.url === "/api/v1/bots/linux-1/runs/active";
});
if (!runsReads.length) throw new Error("the runs were not read");
var taskPanel = document.getElementById("panel-tasks");
var runTitles = taskPanel.textContent;
if (runTitles.indexOf("整理周报") < 0 || runTitles.indexOf("读邮箱，接着：写摘要") < 0) {
  throw new Error("the run row is missing " + runTitles);
}
if (runTitles.indexOf("等你回复") < 0 || runTitles.indexOf("补货还是等待？") < 0) {
  throw new Error("the waiting ask is missing " + runTitles);
}
var stopButton = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "停止"; }, "stop");
mbotClick(stopButton);
var cancels = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/runs/run-1/cancel";
});
if (cancels.length !== 1) throw new Error("the stop was not posted " + JSON.stringify(cancels));
var pauseButton = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "暂停"; }, "pause");
mbotClick(pauseButton);
var pauses = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/runs/run-1/pause" &&
    call.body && call.body.reason === "takeover" && call.body.timeout_sec === 0;
});
if (pauses.length !== 1) throw new Error("the pause body " + JSON.stringify(pauses));
var askPick = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "补货"; }, "ask pick");
var chatSendsBeforeAsk = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
}).length;
mbotClick(askPick);
var chatSendsAfterAsk = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/messages";
}).length;
if (chatSendsAfterAsk !== chatSendsBeforeAsk + 1) throw new Error("the ask pick did not answer in the chat");

// Commitment-backed waiting tasks answer directly through /commitments/{id}/answers
// (not generic chat /messages), support open-ended input, and control via commitment routes.
var savedActiveRuns = mbotHarness.activeRuns;
mbotHarness.activeRuns = [
  {
    run_id: "", bot_id: "linux-1", source: "commitment", status: "waiting", task: "登录站点导出报表",
    commitment_id: "cmt-choice", commitment_status: "waiting", commitment_wait_reason: "user_input",
    waiting_for_user: true,
    commitment_pending_ask: { question: "请确认是否已完成登录", input_type: "choice", options: ["我已完成这一步，请继续", "这一步我过不去，请帮我换个方式"] }
  },
  {
    run_id: "", bot_id: "linux-1", source: "commitment", status: "waiting", task: "填写目标目录",
    commitment_id: "cmt-open", commitment_status: "waiting", commitment_wait_reason: "user_input",
    waiting_for_user: true,
    commitment_open_question: "要保存到哪个目录？"
  }
];
var detailsTabForReload = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "details";
}, "details tab");
mbotClick(detailsTabForReload);
mbotClick(tasksTab);
if (tasksTab.dataset.waiting !== "2") throw new Error("tasks tab waiting badge = " + JSON.stringify(tasksTab.dataset.waiting) + ", want 2");
var cmtPick = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "我已完成这一步，请继续"; }, "commitment option pick");
mbotClick(cmtPick);
var cmtAnswerCalls = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/commitments/cmt-choice/answers" &&
    call.body && call.body.answer === "我已完成这一步，请继续" && Boolean(call.body.message_id);
});
if (cmtAnswerCalls.length !== 1) throw new Error("commitment option did not post to /commitments/answers: " + JSON.stringify(cmtAnswerCalls));

var openInput = mbotFind(taskPanel, function (el) { return el.tagName === "input" && el.dataset && el.dataset.taskDraftKey === "cmt-open"; }, "open commitment input");
var openReplyBtn = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "回复"; }, "open commitment reply button");
if (!openReplyBtn.disabled) throw new Error("empty open commitment reply button should be disabled");
openInput.value = "/tmp/reports";
if (openInput._listeners && openInput._listeners.input) {
  for (var ii = 0; ii < openInput._listeners.input.length; ii++) openInput._listeners.input[ii]({ target: openInput });
}
if (openReplyBtn.disabled) throw new Error("filled open commitment reply button should be enabled");
mbotClick(openReplyBtn);
var openAnswerCalls = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/commitments/cmt-open/answers" &&
    call.body && call.body.answer === "/tmp/reports" && Boolean(call.body.message_id);
});
if (openAnswerCalls.length !== 1) throw new Error("open commitment reply did not post to /commitments/answers: " + JSON.stringify(openAnswerCalls));

// Commitment-backed waiting tasks without a run_id pause/stop through /commitments/{id}/...
var cmtStopBtn = mbotFind(taskPanel, function (el) { return el.tagName === "button" && el.textContent === "停止"; }, "commitment stop");
mbotClick(cmtStopBtn);
var cmtCancelCalls = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/commitments/cmt-choice/cancel";
});
if (cmtCancelCalls.length !== 1) throw new Error("commitment stop did not post to /commitments/cancel: " + JSON.stringify(cmtCancelCalls));

mbotHarness.activeRuns = savedActiveRuns;
mbotClick(detailsTabForReload);
mbotClick(tasksTab);

// ---------- 定时任务 tab lists the timers and can delete one ----------
mbotHarness.scheduleList = [
  { id: "cron-1", name: "每 10 分钟汇报", action: "汇报任务状态", interval_minutes: 10, next_run_at: "2026-12-13T08:00:00Z" }
];
var schedulesTab = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "schedules";
}, "schedules tab");
mbotClick(schedulesTab);
var scheduleReads = mbotHarness.calls.filter(function (call) {
  return call.method === "GET" && call.url === "/api/v1/bots/linux-1/schedules";
});
if (!scheduleReads.length) throw new Error("the schedules were not read");
var schedulePanel = document.getElementById("panel-schedules");
if (schedulePanel.textContent.indexOf("每 10 分钟汇报") < 0 || schedulePanel.textContent.indexOf("每 10 分钟") < 0) {
  throw new Error("the schedule row is missing " + schedulePanel.textContent);
}
mbotClick(mbotFind(schedulePanel, function (el) { return el.tagName === "button" && el.textContent === "删除"; }, "delete schedule"));
var scheduleDrops = mbotHarness.calls.filter(function (call) {
  return call.method === "DELETE" && call.url === "/api/v1/bots/linux-1/schedules/cron-1";
});
if (scheduleDrops.length !== 1) throw new Error("the schedule delete " + JSON.stringify(scheduleDrops));

// ---------- 产出物 tab shows what the runs left behind ----------
mbotHarness.runFiles = [{ name: "周报.pdf", mime: "application/pdf", data: "ZGF0YQ==" }];
mbotHarness.runImages = [{ name: "截图.png", mime: "image/png", data: "aW1n" }];
var artifactsTab = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "artifacts";
}, "artifacts tab");
mbotClick(artifactsTab);
var fileReads = mbotHarness.calls.filter(function (call) {
  return call.method === "GET" && call.url === "/api/v1/bots/linux-1/runs/run-1/files";
});
if (!fileReads.length) throw new Error("the run files were not read");
var artifactPanel = document.getElementById("panel-artifacts");
var artifactLink = mbotFind(artifactPanel, function (el) { return el.tagName === "a" && el.textContent === "周报.pdf"; }, "file link");
if (artifactLink.getAttribute("download") !== "周报.pdf") throw new Error("the file has no download name");
var artifactThumb = mbotFind(artifactPanel, function (el) { return el.tagName === "img" && el.className === "artifact-thumb"; }, "image thumb");
if (artifactThumb.src !== "data:image/png;base64,aW1n") throw new Error("thumb src " + artifactThumb.src);

// ---------- 详情 tab answers with the bot's own facts ----------
var detailsTab = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "details";
}, "details tab");
mbotClick(detailsTab);
var detailPanel = document.getElementById("panel-details");
if (detailPanel.textContent.indexOf("电脑") < 0 || detailPanel.textContent.indexOf("共享桌面") < 0 || detailPanel.textContent.indexOf("云端电脑") < 0) {
  throw new Error("the detail rows " + detailPanel.textContent);
}

// ---------- 放大开一个居中浮窗（暗纱垫底），Esc 或点纱收回 ----------
var computerTab = mbotFind(document.getElementById("computer-tabs"), function (el) {
  return el.tagName === "button" && el.dataset.tab === "computer";
}, "computer tab");
mbotClick(computerTab);
if (mbotHarness.sockets.length < 3) throw new Error("returning to the computer did not reconnect");
mbotClick(document.getElementById("computer-expand"));
if (document.getElementById("computer").dataset.expanded !== "1") throw new Error("expand did not open the floating window");
if (document.getElementById("computer-scrim").classList.contains("hidden")) throw new Error("expand did not show the scrim");
mbotKey("Escape");
if (document.getElementById("computer").dataset.expanded === "1") throw new Error("escape did not restore");
if (!document.getElementById("computer-scrim").classList.contains("hidden")) throw new Error("escape did not hide the scrim");
mbotClick(document.getElementById("computer-expand"));
// 点暗纱也是收回。
mbotClick(document.getElementById("computer-scrim"));
if (document.getElementById("computer").dataset.expanded === "1") throw new Error("scrim click did not restore");
mbotClick(document.getElementById("computer-watch"));
var watchDrops = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/desktop/control" && call.body && call.body.hold === false;
});
if (watchDrops.length !== 1) throw new Error("watch-only did not drop the hold " + JSON.stringify(watchDrops));
// ---------- 聊天区跟图形界面同构：「---」分段各占一张卡，markdown
//            摆出列表，本人消息的「我 · 时刻」在卡片里 ----------
mbotHarness.nextConversation = { reset: true, entries: [
  { id: "md-1", bot_id: "linux-1", kind: "message", at: "2026-12-13T08:00:00Z", data: { role: "assistant", content: "第一段\n---\n第二段\n\n1. 一件\n2. 二件" } },
  { id: "md-2", bot_id: "linux-1", kind: "message", at: "2026-12-13T08:01:00Z", data: { role: "user", content: "收到" } },
  { id: "md-3", bot_id: "linux-1", kind: "message", at: "2026-12-13T08:02:00Z", data: { role: "assistant", content: "上半\n---\n下半", askUser: { options: ["补 3 件", "再等等"] } } },
  { id: "md-4", bot_id: "linux-1", kind: "message", at: "2026-12-13T08:03:00Z", data: { role: "assistant", content: "## 摘要\n第一行\n第二行" } }
], next: 90 };
var chatAlignPolls = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
chatAlignPolls[chatAlignPolls.length - 1].fn();
var alignKids = document.getElementById("thread").children || [];
var alignIds = [];
for (var ai = 0; ai < alignKids.length; ai++) alignIds.push(alignKids[ai].dataset.id);
var alignCalls = mbotHarness.calls.filter(function (call) { return call.url.indexOf("/conversation") >= 0; }).slice(-3);
var mdEntry = mbotFind(document.getElementById("thread"), function (el) {
  return el.dataset && el.dataset.id === "md-1";
}, "assistant entry");
var beatCount = 0;
var mdKids = mdEntry.children || [];
for (var mk = 0; mk < mdKids.length; mk++) {
  if (mdKids[mk].classList && mdKids[mk].classList.contains("beat")) beatCount++;
}
if (beatCount !== 1) throw new Error("beat cards " + beatCount);
var orderedList = mbotFind(mdEntry, function (el) { return el.tagName === "ol"; }, "ordered list");
if (!orderedList || orderedList.children.length !== 2) throw new Error("list items " + (orderedList ? orderedList.children.length : 0));
if (mdEntry.textContent.indexOf("第一段") < 0 || mdEntry.textContent.indexOf("第二段") < 0) throw new Error("beat text missing " + mdEntry.textContent);
var mdMeta = mbotFind(mdEntry, function (el) { return el.classList && el.classList.contains("bubble-meta"); }, "assistant meta");
if (mdMeta.textContent) throw new Error("assistant meta is not empty " + mdMeta.textContent);
var userEntry = mbotFind(document.getElementById("thread"), function (el) {
  return el.dataset && el.dataset.id === "md-2";
}, "user entry");
var userMeta = mbotFind(userEntry, function (el) { return el.classList && el.classList.contains("bubble-meta"); }, "user meta");
if (userMeta.textContent.indexOf("我") < 0 || userMeta.textContent.indexOf(":") < 0) throw new Error("user meta " + userMeta.textContent);
if (!userEntry.classList.contains("mine")) throw new Error("user entry lost mine");
// 带提问的消息不分段：选项卡片跟着完整回复走。
var askEntry = mbotFind(document.getElementById("thread"), function (el) {
  return el.dataset && el.dataset.id === "md-3";
}, "ask entry");
var askBeats = 0;
var askKids = askEntry.children || [];
for (var ak = 0; ak < askKids.length; ak++) {
  if (askKids[ak].classList && askKids[ak].classList.contains("beat")) askBeats++;
}
if (askBeats !== 0) throw new Error("an ask message was split " + askBeats);
mbotFind(askEntry, function (el) { return el.tagName === "button" && el.textContent === "补 3 件"; }, "ask option");
// 标题下面的多行段落保留换行：结构化渲染的 p 块是 pre-wrap。
var wrapEntry = mbotFind(document.getElementById("thread"), function (el) {
  return el.dataset && el.dataset.id === "md-4";
}, "wrapped entry");
if (wrapEntry.textContent.indexOf("第一行\n第二行") < 0) throw new Error("paragraph line breaks collapsed " + JSON.stringify(wrapEntry.textContent));

// ---------- 状态行与「正在做」：在跑的活点亮头部，圆点按停第一件 ----------
mbotHarness.activeRuns = [{ run_id: "run-9", bot_id: "linux-1", status: "running", task: "整理周报并发到群里", step: "读邮箱" }];
var runsTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 6000; });
if (!runsTimers.length) throw new Error("the runs poll is not scheduled");
runsTimers[runsTimers.length - 1].fn();
if (document.getElementById("chat-status-text").textContent !== "正在做") {
  throw new Error("status text " + document.getElementById("chat-status-text").textContent);
}
if (document.getElementById("chat-status").dataset.tone !== "working") throw new Error("status tone");
var processingRow = document.getElementById("chat-processing");
if (processingRow.classList.contains("hidden") || processingRow.textContent.indexOf("正在做：整理周报并发到群里") < 0) {
  throw new Error("processing row " + processingRow.textContent);
}
mbotClick(document.getElementById("chat-pause"));
var chatPauses = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/linux-1/runs/run-9/pause" &&
    call.body && call.body.reason === "pause" && call.body.timeout_sec === 0;
});
if (chatPauses.length !== 1) throw new Error("the chat pause " + JSON.stringify(chatPauses));
mbotHarness.activeRuns = [{ run_id: "run-9", bot_id: "linux-1", status: "running", waiting_for_user: true, task: "盯库存" }];
runsTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 6000; });
runsTimers[runsTimers.length - 1].fn();
if (document.getElementById("chat-status-text").textContent !== "等你回复") throw new Error("waiting status");
mbotHarness.activeRuns = [];
runsTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 6000; });
runsTimers[runsTimers.length - 1].fn();
if (document.getElementById("chat-status-text").textContent !== "空闲") throw new Error("idle status");
if (!document.getElementById("chat-processing").classList.contains("hidden")) throw new Error("processing row stayed");

// ---------- 发过的话可以翻回来改 ----------
document.getElementById("composer-text").value = "要记住的那条";
mbotSubmit(document.getElementById("composer"));
var composerText = document.getElementById("composer-text");
composerText.selectionStart = 0;
composerText.selectionEnd = 0;
var composerKeys = composerText._listeners.keydown || [];
if (!composerKeys.length) throw new Error("the composer has no key handler");
var upEvent = { key: "ArrowUp", preventDefault: function () {}, target: composerText };
for (var ck = 0; ck < composerKeys.length; ck++) composerKeys[ck](upEvent);
if (composerText.value !== "要记住的那条") throw new Error("arrow up did not recall " + composerText.value);
var downEvent = { key: "ArrowDown", preventDefault: function () {}, target: composerText };
for (var ck2 = 0; ck2 < composerKeys.length; ck2++) composerKeys[ck2](downEvent);
if (composerText.value !== "") throw new Error("arrow down did not return " + composerText.value);
// 翻历史时 Esc 只退出翻看：光标回输入框，面板不跟着收起。
composerText.selectionStart = 0;
composerText.selectionEnd = 0;
for (var ck3 = 0; ck3 < composerKeys.length; ck3++) composerKeys[ck3](upEvent);
if (composerText.value !== "要记住的那条") throw new Error("second arrow up failed " + composerText.value);
var escEvent = { key: "Escape", preventDefault: function () {}, target: composerText };
for (var ck4 = 0; ck4 < composerKeys.length; ck4++) composerKeys[ck4](escEvent);
var documentKeys = document._listeners.keydown || [];
for (var dk = 0; dk < documentKeys.length; dk++) documentKeys[dk](escEvent);
if (composerText.value !== "要记住的那条") throw new Error("escape cleared the recalled text");
if (document.getElementById("app").dataset.computer !== "open") throw new Error("escape while browsing folded the computer pane");
// 退出翻看后 ↓ 不再起作用：不在翻看状态里。
for (var ck5 = 0; ck5 < composerKeys.length; ck5++) composerKeys[ck5](downEvent);
if (composerText.value !== "要记住的那条") throw new Error("arrow down fired outside browsing " + composerText.value);

// ---------- 就地完结回复（闲聊/状态）与异步回执（202）立即可见并写入共享记录 ----------
mbotHarness.nextMessageResponse = {
  status: 200,
  data: { accepted: true, status: "settled", kind: "reply", text: "你好呀！有什么我可以帮你的？", send_to_user: "你好呀！有什么我可以帮你的？" }
};
document.getElementById("composer-text").value = "你好呀";
mbotSubmit(document.getElementById("composer"));
if (document.getElementById("thread").textContent.indexOf("你好呀！有什么我可以帮你的？") < 0) {
  throw new Error("settled chat reply missing from mbot thread");
}
var settledConvWrites = mbotHarness.calls.filter(function (call) {
  return call.method === "POST" && call.url === "/api/v1/bots/conversation" &&
    call.body && call.body.entries && call.body.entries[0] &&
    call.body.entries[0].data && call.body.entries[0].data.role === "assistant" &&
    call.body.entries[0].data.content === "你好呀！有什么我可以帮你的？";
});
if (settledConvWrites.length !== 1) throw new Error("settled chat reply was not written to conversation journal: " + settledConvWrites.length);
var settledUserIdx = -1;
var settledBotIdx = -1;
for (var ci = 0; ci < mbotHarness.calls.length; ci++) {
  var c = mbotHarness.calls[ci];
  if (c.method === "POST" && c.url === "/api/v1/bots/conversation" && c.body && c.body.entries && c.body.entries[0]) {
    var e = c.body.entries[0];
    if (e.data && e.data.role === "user" && e.data.content === "你好呀") settledUserIdx = ci;
    if (e.data && e.data.role === "assistant" && e.data.content === "你好呀！有什么我可以帮你的？") settledBotIdx = ci;
  }
}
if (settledUserIdx < 0 || settledBotIdx < 0 || settledUserIdx >= settledBotIdx) {
  throw new Error("conversation write order inverted: user=" + settledUserIdx + " bot=" + settledBotIdx);
}
if (!/^mbot-[a-z0-9]+-[a-z0-9]+-\d+$/.test(settledConvWrites[0].body.entries[0].data.requestId || "")) {
  throw new Error("client_message_id missing session nonce: " + settledConvWrites[0].body.entries[0].data.requestId);
}

// 兼容老版 Hub：HTTP 200 + status:"running" + 空 run_id 仍视为就地完结并展示正文
mbotHarness.nextMessageResponse = {
  status: 200,
  data: { accepted: true, status: "running", run_id: "", kind: "reply", text: "老版兼容回复" }
};
document.getElementById("composer-text").value = "测试老版";
mbotSubmit(document.getElementById("composer"));
if (document.getElementById("thread").textContent.indexOf("老版兼容回复") < 0) {
  throw new Error("legacy 200 status=running without run_id reply missing from mbot thread");
}

// 兼容老版 Hub：HTTP 200 + status:"running" + 非空 run_id 的就地控制/补充回复（无 ack 仅 text）也立即可见
mbotHarness.nextMessageResponse = {
  status: 200,
  data: { accepted: false, status: "running", run_id: "run-live-1", kind: "supplement", text: "已按你的补充更新正在进行的任务。" }
};
document.getElementById("composer-text").value = "顺便加上湿度";
mbotSubmit(document.getElementById("composer"));
if (document.getElementById("thread").textContent.indexOf("已按你的补充更新正在进行的任务。") < 0) {
  throw new Error("legacy 200 settled steering reply with run_id missing from mbot thread");
}

mbotHarness.nextMessageResponse = {
  status: 202,
  data: { accepted: true, status: "running", kind: "new", run_id: "run-ack-1", ack: "我去查北京天气并生成 PDF。" }
};
document.getElementById("composer-text").value = "北京天气，生成pdf";
mbotSubmit(document.getElementById("composer"));
if (document.getElementById("thread").textContent.indexOf("我去查北京天气并生成 PDF。") < 0) {
  throw new Error("async 202 ack missing from mbot thread");
}
console.log("COMPUTER_APP socket=" + pictureSocket.url + " binaryType=" + pictureSocket.binaryType + " decoded=key drawImage=" + mbotHarness.paintCount + " live=" + canvas.dataset.live + " frameFirst={} frameNext=" + JSON.stringify(phoneFrames[1].body) + " delay=30000 wake=" + wakeCalls[0].url + " body=" + JSON.stringify(wakeCalls[0].body) + " asleep=这台电脑现在没开着");

// ───────── 设置表单与画面韧性的纯函数断言（-e 脚本放不下，这里跑） ─────────

// frame-ticket 的 view.html（本地电脑画面页）没有 /h264 可改：盲改最后
// 一段会把 WS 打在截图接口上。这类页面交给 iframe 分支（pageKind=page），
// socket 必须拒绝；其余页名照旧改写（兼容部署差异，失败有看门狗兜底）。
if (mbotHandoffSocket("/api/v1/desktop-handoff/tok/view.html?view_only=1", "https://hub.example/mbot")) throw new Error("view.html got an h264 socket");
if (mbotHandoffPageKind("/api/v1/desktop-handoff/tok/view.html?view_only=1", "https://hub.example/mbot") !== "page") throw new Error("view.html kind");
if (mbotHandoffPageKind("/api/v1/desktop-handoff/tok/vnc.html", "https://hub.example/mbot") !== "vnc") throw new Error("vnc kind");
if (mbotHandoffPageKind("/api/v1/desktop-handoff/tok/other.html", "https://hub.example/mbot") !== "") throw new Error("unknown kind");
// 看门狗与重试节奏：数值集中，接管重建失败不再静默。
if (mbotH264SilentStartMs() !== 10000 || mbotH264StaleFrameMs() !== 15000) throw new Error("watchdog");
if (mbotH264MaxRetries() !== 3) throw new Error("max retries");
if ([0, 2000, 5000, 8000, 8000].join(",") !== [1, 2, 3, 4, 9].map(mbotH264RetryDelayMs).join(",")) throw new Error("retry delays");
// 模型保存体与校验：与服务端 normalizeCustomProvider 的清洗一致。
const harnessLLM = mbotLLMSaveBody({ name: " 我的模型 ", url: "https://api.example.com/v1/", key: " sk-x ", model: " glm-4 ", protocol: "", wire_api: "" });
if (harnessLLM.mode !== "custom" || harnessLLM.name !== "我的模型" || harnessLLM.url !== "https://api.example.com/v1" || harnessLLM.key !== "sk-x" || harnessLLM.model !== "glm-4" || harnessLLM.protocol !== "openai") throw new Error("llm body " + JSON.stringify(harnessLLM));
if ("wire_api" in harnessLLM) throw new Error("empty wire_api kept");
if (!mbotLLMCustomReady({ name: "", url: "https://x", model: "m", key: "k" }, null)) throw new Error("missing name");
if (!mbotLLMCustomReady({ name: "n", url: "api.example.com", model: "m", key: "k" }, null)) throw new Error("bad url");
if (!mbotLLMCustomReady({ name: "n", url: "https://x", model: "", key: "k" }, null)) throw new Error("missing model");
if (!mbotLLMCustomReady({ name: "n", url: "https://x", model: "m", key: "" }, null)) throw new Error("missing key");
if (mbotLLMCustomReady({ name: "n", url: "https://x", model: "m", key: "" }, { custom: true, sameName: true, keySet: true })) throw new Error("same-name blank key refused");
const harnessRoles = mbotLLMRoleRows({ foreground: { model: "glm-4" }, grounder: { unused: true } });
if (harnessRoles.length !== 5 || harnessRoles[0].label !== "前台交互" || !harnessRoles[0].set || harnessRoles[3].label !== "判定模型") throw new Error("role rows " + JSON.stringify(harnessRoles));
if (harnessRoles[4].set) throw new Error("empty grounder marked set");
// 搜索引擎保存体：整表替换，空 key 留空沿用，clear 列表随行。
const harnessSearch = mbotSearchSaveBody("mainland", "smart", [
  { id: "bing_cn", enabled: true, apiKey: "", transport: "api" },
  { id: "brave", enabled: true, apiKey: " sk-b ", clearKey: true }
]);
if (harnessSearch.preset !== "mainland" || harnessSearch.mode !== "smart") throw new Error("search strategy");
if (harnessSearch.engines.length !== 2 || harnessSearch.engines[0].id !== "bing_cn" || harnessSearch.engines[0].api_key !== "" || harnessSearch.engines[1].api_key !== "sk-b" || harnessSearch.engines[1].priority !== 2) throw new Error("search engines " + JSON.stringify(harnessSearch.engines));
if (harnessSearch.clear_api_key_engine_ids.join(",") !== "brave") throw new Error("search clear");
// IM patch：空密钥不进 patch（服务端口径：空 = 沿用），布尔照传。
const harnessIMPatch = mbotIMPatchBody([
  { key: "telegram_bot_enabled", value: true },
  { key: "telegram_bot_token", value: "  " },
  { key: "telegram_owner_chat_id", value: " 123 " }
]);
if (harnessIMPatch.patch.telegram_bot_enabled !== true || harnessIMPatch.patch.telegram_owner_chat_id !== "123") throw new Error("im patch " + JSON.stringify(harnessIMPatch));
if ("telegram_bot_token" in harnessIMPatch.patch) throw new Error("blank secret in patch");
// 能力：toggle / 删除 / 新增（http 给 url，stdio 拆参数，密钥可选）。
if (JSON.stringify(mbotCapabilityToggleBody("m1", true)) !== JSON.stringify({ set_disabled: { m1: true } })) throw new Error("toggle");
if (JSON.stringify(mbotCapabilityRemoveBody("skill", "s1")) !== JSON.stringify({ remove_skills: ["s1"] })) throw new Error("remove skill");
if (JSON.stringify(mbotCapabilityRemoveBody("mcp", "m1")) !== JSON.stringify({ remove_mcp: ["m1"] })) throw new Error("remove mcp");
const harnessHttpUpsert = mbotCapabilityUpsertBody({ id: " n1 ", name: " n1 ", transport: "http", url: "https://mcp.example.com", secret: " sk " });
if (harnessHttpUpsert.upsert_mcp[0].transport !== "http" || harnessHttpUpsert.upsert_mcp[0].url !== "https://mcp.example.com" || harnessHttpUpsert.upsert_mcp[0].auth_secret !== "sk" || harnessHttpUpsert.upsert_mcp[0].command) throw new Error("http upsert " + JSON.stringify(harnessHttpUpsert));
const harnessStdioUpsert = mbotCapabilityUpsertBody({ id: "n2", name: "n2", transport: "stdio", command: " npx ", args: " -y  @playwright/mcp " });
if (harnessStdioUpsert.upsert_mcp[0].transport !== "stdio" || harnessStdioUpsert.upsert_mcp[0].command !== "npx" || harnessStdioUpsert.upsert_mcp[0].args.join("|") !== "-y|@playwright/mcp" || harnessStdioUpsert.upsert_mcp[0].url) throw new Error("stdio upsert " + JSON.stringify(harnessStdioUpsert));
// 额度类文案认得出来，别把别的报错也挂上「怎么办」。
for (const harnessQuota of ["Hub 服务额度已用尽：请兑换额度或切换其他模型提供方。", "MaClaw 官方额度已用尽：请兑换额度或切换其他模型提供方。", "模型服务 支付或额度问题：Insufficient Balance", "当前账号额度不足"]) {
  if (mbotQuotaHint(harnessQuota) !== "quota") throw new Error("quota miss " + harnessQuota);
}
if (mbotQuotaHint("这条没做成：工具坏了。你说一声我再试一次。")) throw new Error("quota false positive");
console.log("SETTINGS_FORMS ok");

// ───────── 徽章外观：与图形界面同一套色盘与形状 ─────────
if (mbotBotColors().length !== 10 || mbotBotColors()[0] !== "#16a34a") throw new Error("palette " + mbotBotColors().join(","));
if (mbotBotShapes().length !== 6 || mbotBotShapes()[0].id !== "circle" || mbotBotShapes()[0].label !== "圆形") throw new Error("shapes");
if (mbotBotShapeLabel("leaf") !== "叶子" || mbotBotShapeLabel("nope") !== "") throw new Error("shape label");
if (mbotSuggestBotColor([{ color: "#16A34A" }, { color: "#2563eb" }]) !== "#7c3aed") throw new Error("suggest skips used");
if (mbotSuggestBotColor([]) !== "#16a34a") throw new Error("suggest empty");
if (mbotSuggestBotColor(mbotBotColors().map(function (c) { return { color: c }; })) !== "#16a34a") throw new Error("suggest exhausted");
console.log("BOT_LOOK ok");

// ───────── 设置页真实渲染：把表单 DOM 构建路径跑一遍 ─────────
// 这些页的构建代码（表单、行、按钮）以前没有任何执行路径；这里真的
// 渲染并操作一遍，抓 undefined 引用、拼接错误和事件里的逻辑断点。

mbotHarness.settingsBodies = {
  "/api/v1/bots/llm": {
    status: 200,
    data: {
      mode: "default", choice: "default", stored: false, key_set: false,
      effective: {
        foreground: { model: "glm-4.6", name: "hub-llm", official: true },
        background: { model: "glm-4.6" },
        computer_use: {},
        grounder: { unused: true },
        decision: { inherit: true }
      }
    }
  },
  "/api/v1/bots/search-engines": {
    status: 200,
    data: {
      preset: "mainland", mode: "priority",
      engines: [
        { id: "bing_cn", name: "必应", enabled: true, priority: 1, transport: "api", needs_api_key: false, has_api_key: false },
        { id: "brave", name: "Brave", enabled: false, priority: 2, transport: "api", needs_api_key: true, has_api_key: true }
      ],
      default_engine_ids: ["bing_cn"]
    }
  },
  "/api/v1/bots/control-mode": { status: 200, data: { control_mode: "ask" } },
  "/api/v1/bots/im-settings": {
    status: 200,
    data: { config: { im_progress_nudge_enabled: true }, configured: { telegram: true }, status: { telegram: { running: true } }, warning: "" }
  },
  "/api/v1/bots/capabilities": {
    status: 200,
    data: {
      mcp: [{ id: "mcp-1", name: "Playwright", transport: "http", url: "https://mcp.example.com/mcp", disabled: false, builtin: false, secret_set: true }],
      skills: [{ name: "周报写法", description: "周报的固定结构" }],
      builtin_disabled: false, warning: ""
    }
  },
  "/api/v1/bots/upload-limit": { status: 200, data: { max_mb: 25, min_mb: 1, setting_max_mb: 25, hard_max_mb: 100 } },
  "/api/v1/bots/desktop-node": { status: 200, data: { nodes: [{ id: "node-1", name: "我的电脑", server_id: "srv-1" }] } }
};

function mbotSettingsNav(label) {
  var nav = document.getElementById("settings-nav");
  mbotClick(mbotFind(nav, function (el) { return el.tagName === "button" && el.textContent === label; }, label));
  return document.getElementById("settings-body");
}
function mbotButtonIn(host, text, label) {
  return mbotFind(host, function (el) { return el.tagName === "button" && el.textContent === text; }, label || text);
}
function mbotCalls(method, url) {
  return mbotHarness.calls.filter(function (call) { return call.method === method && call.url === url; });
}

mbotClick(document.getElementById("open-settings"));
var settingsBody = document.getElementById("settings-body");
if (settingsBody.textContent.indexOf("退出") < 0) throw new Error("account page did not render");

// 机器人页：添加卡片 + 每张机器卡带外观选择器。
var botsBody = mbotSettingsNav("机器人");
if (botsBody.textContent.indexOf("添加机器人") < 0) throw new Error("bots add card missing");
(function (found) { if (!found) throw new Error("bot look picker missing"); })(
  mbotFind(botsBody, function (el) { return String(el.className || "").indexOf("bot-look-row") >= 0; }, "look row")
);
if (botsBody.textContent.indexOf("外观") < 0) throw new Error("look label missing");

// 模型页：默认模式摆出角色行；切自定义出表单；空表单保存被校验拦下；
// 填齐再保存，PUT 带清洗后的体，成功后提示。
var modelBody = mbotSettingsNav("模型");
if (modelBody.textContent.indexOf("前台交互") < 0) throw new Error("default role rows missing");
if (modelBody.textContent.indexOf("定位模型") < 0) throw new Error("grounder row missing");
mbotClick(mbotButtonIn(modelBody, "自定义", "custom seg"));
if (modelBody.textContent.indexOf("提供方名称") < 0) throw new Error("custom llm form missing");
var llmSave = mbotButtonIn(modelBody, "保存", "llm save");
mbotClick(llmSave);
if (modelBody.textContent.indexOf("提供方名称必填") < 0) throw new Error("llm validation did not run");
var llmFields = [];
(function walkInputs(el) {
  var kids = el.children || [];
  for (var i = 0; i < kids.length; i++) {
    if (kids[i].tagName === "input") llmFields.push(kids[i]);
    walkInputs(kids[i]);
  }
})(modelBody);
if (llmFields.length < 4) throw new Error("llm fields " + llmFields.length);
llmFields[0].value = " 我的模型 ";
llmFields[1].value = "https://api.example.com/v1/";
llmFields[2].value = " sk-x ";
llmFields[3].value = " glm-4 ";
mbotClick(llmSave);
var llmPuts = mbotCalls("PUT", "/api/v1/bots/llm");
if (!llmPuts.length || llmPuts[llmPuts.length - 1].body.name !== "我的模型" || llmPuts[llmPuts.length - 1].body.url !== "https://api.example.com/v1" || llmPuts[llmPuts.length - 1].body.key !== "sk-x") {
  throw new Error("llm save body " + JSON.stringify(llmPuts.length && llmPuts[llmPuts.length - 1].body));
}
if (modelBody.textContent.indexOf("已保存") < 0) throw new Error("llm save result missing");

// 搜索引擎页：引擎行渲染；保存把整表 PUT 出去（含未改动的行）。
var searchBody = mbotSettingsNav("搜索引擎");
if (searchBody.textContent.indexOf("必应") < 0 || searchBody.textContent.indexOf("Brave") < 0) throw new Error("engine rows missing");
mbotClick(mbotButtonIn(searchBody, "保存", "search save"));
var searchPuts = mbotCalls("PUT", "/api/v1/bots/search-engines");
if (!searchPuts.length || !searchPuts[searchPuts.length - 1].body.engines || searchPuts[searchPuts.length - 1].body.engines.length !== 2) {
  throw new Error("search save body " + JSON.stringify(searchPuts.length && searchPuts[searchPuts.length - 1].body));
}

// 权限页：切段即保存。
var permBody = mbotSettingsNav("权限");
mbotClick(mbotButtonIn(permBody, "完全控制", "full seg"));
var permPuts = mbotCalls("PUT", "/api/v1/bots/control-mode");
if (!permPuts.length || permPuts[permPuts.length - 1].body.control_mode !== "full") {
  throw new Error("control mode put " + JSON.stringify(permPuts.length && permPuts[permPuts.length - 1].body));
}

// IM 页：五个通道卡；Telegram 卡的启用开关保存进 patch。
var imBody = mbotSettingsNav("IM");
var imCards = 0;
(function countCards(el) {
  var kids = el.children || [];
  for (var i = 0; i < kids.length; i++) {
    if (String(kids[i].className || "").split(/\s+/).indexOf("settings-card") >= 0) imCards += 1;
    countCards(kids[i]);
  }
})(imBody);
if (imCards !== 5) throw new Error("im channel cards " + imCards);
var imSave = mbotButtonIn(imBody, "保存", "im save");
mbotClick(imSave);
var imPuts = mbotCalls("PUT", "/api/v1/bots/im-settings");
if (!imPuts.length || typeof imPuts[imPuts.length - 1].body.patch.telegram_bot_enabled !== "boolean") {
  throw new Error("im patch " + JSON.stringify(imPuts.length && imPuts[imPuts.length - 1].body));
}

// 能力页：MCP 行 + 技能行 + 上传上限；停用按钮发 set_disabled。
var capBody = mbotSettingsNav("能力与上传");
if (capBody.textContent.indexOf("Playwright") < 0 || capBody.textContent.indexOf("周报写法") < 0) throw new Error("capability rows missing");
if (capBody.textContent.indexOf("资料上传上限") < 0) throw new Error("upload limit card missing");
mbotClick(mbotButtonIn(capBody, "停用", "mcp toggle"));
var capPuts = mbotCalls("PUT", "/api/v1/bots/capabilities");
if (!capPuts.length || capPuts[capPuts.length - 1].body.set_disabled["mcp-1"] !== true) {
  throw new Error("capability toggle " + JSON.stringify(capPuts.length && capPuts[capPuts.length - 1].body));
}

// 余额页：讲清官方额度和 system-free 是两笔。
var creditsBody2 = mbotSettingsNav("余额");
if (creditsBody2.textContent.indexOf("官方") < 0) throw new Error("credits note missing");

// 电脑页：desktop-node 列表渲染。
var computerSettingsBody = mbotSettingsNav("电脑");
if (computerSettingsBody.textContent.indexOf("我的电脑") < 0) throw new Error("desktop node list missing");

// 从机器人页的添加卡片进创建浮层：填名字提交，POST 出去后浮层关闭。
mbotSettingsNav("机器人");
mbotClick(mbotButtonIn(document.getElementById("settings-body"), "添加机器人", "bots add card button"));
var createForm = document.getElementById("bot-create-form");
if (document.getElementById("bot-create").className.indexOf("hidden") >= 0) throw new Error("create overlay did not open");
if (document.getElementById("bot-create-node").children.length !== 2) throw new Error("create node options " + document.getElementById("bot-create-node").children.length);
(function (found) { if (!found) throw new Error("create look picker missing"); })(
  mbotFind(document.getElementById("bot-create-look"), function (el) { return String(el.className || "").indexOf("bot-look-row") >= 0; }, "create look row")
);
document.getElementById("bot-create-name").value = "新机器人";
(function (listeners) {
  if (!listeners || !listeners.length) throw new Error("create form submit missing");
  listeners[0]({ preventDefault: function () {} });
})(createForm._listeners && createForm._listeners.submit);
var createPosts = mbotCalls("POST", "/api/v1/bots");
if (!createPosts.length || createPosts[createPosts.length - 1].body.name !== "新机器人" || createPosts[createPosts.length - 1].body.desktop !== true) {
  throw new Error("create post " + JSON.stringify(createPosts.length && createPosts[createPosts.length - 1].body));
}
if (document.getElementById("bot-create").className.indexOf("hidden") < 0) throw new Error("create overlay did not close");

// 关掉设置浮层，把页面放回干净状态。
mbotClick(document.getElementById("settings-close"));
if (document.getElementById("settings").className.indexOf("hidden") < 0) throw new Error("settings did not close");
console.log("SETTINGS_PAGES ok");

// ───────── 协作邀请在另一台设备被接受：回到前台立即出现伪机器人，且只刷新一次 ─────────
function mbotCollabGetCount(path) {
  var n = 0;
  for (var i = 0; i < mbotHarness.calls.length; i++) {
    if (mbotHarness.calls[i].method === "GET" && mbotHarness.calls[i].url === path) n++;
  }
  return n;
}
function mbotFlushReturnGuard() {
  var guards = mbotHarness.timers.filter(function (timer) { return timer.ms === 100; });
  for (var i = 0; i < guards.length; i++) {
    mbotHarness.timers = mbotHarness.timers.filter(function (timer) { return timer !== guards[i]; });
    guards[i].fn();
  }
}
function mbotHasBotRow(id) {
  var kids = document.getElementById("bot-rows").children || [];
  for (var i = 0; i < kids.length; i++) {
    if (kids[i].dataset && kids[i].dataset.botId === id) return kids[i];
  }
  return null;
}
mbotFlushReturnGuard();
var returnFocusHandlers = window.windowListeners.focus || [];
if (!returnFocusHandlers.length) throw new Error("the page does not watch for the window coming back");
// 先停在「待处理」：回到前台刷新后仍不该出现协作伪机器人。
mbotHarness.collabOverview = {
  entries: [{ invite_id: "inv-return-1", direction: "incoming", status: "pending", contact: "alice@example.com", bots: [] }],
  invites: [],
  incoming_pending: 1
};
mbotHarness.collabNotifications = { items: [], unread: 0, invite_unread: 1, message_unread: 0 };
var pendingCollabBefore = mbotCollabGetCount("/api/v1/bot-collab");
var pendingNoticeBefore = mbotCollabGetCount("/api/v1/bot-collab/notifications");
for (var rf0 = 0; rf0 < returnFocusHandlers.length; rf0++) returnFocusHandlers[rf0]();
if (mbotCollabGetCount("/api/v1/bot-collab") !== pendingCollabBefore + 1) {
  throw new Error("pending return collab requests " + (mbotCollabGetCount("/api/v1/bot-collab") - pendingCollabBefore));
}
if (mbotCollabGetCount("/api/v1/bot-collab/notifications") !== pendingNoticeBefore + 1) {
  throw new Error("pending return notification requests " + (mbotCollabGetCount("/api/v1/bot-collab/notifications") - pendingNoticeBefore));
}
if (mbotHasBotRow("collab-in:inv-return-1:linux-1")) {
  throw new Error("pending invite rendered a collaboration pseudo bot");
}
// 另一台设备接受了邀请并开放 linux-1；冷却过后回到前台。
mbotFlushReturnGuard();
mbotHarness.collabOverview = {
  entries: [{ invite_id: "inv-return-1", direction: "incoming", status: "accepted", contact: "alice@example.com", bots: [{ bot_id: "linux-1", name: "Linux机" }] }],
  invites: [],
  incoming_pending: 0
};
mbotHarness.collabNotifications = { items: [], unread: 0, invite_unread: 0, message_unread: 0 };
var acceptedCollabBefore = mbotCollabGetCount("/api/v1/bot-collab");
var acceptedNoticeBefore = mbotCollabGetCount("/api/v1/bot-collab/notifications");
// 真浏览器里一次回到前台：visibilitychange(visible) 与 window focus 先后触发。
var returnVisibility = document._listeners.visibilitychange || [];
for (var rv = 0; rv < returnVisibility.length; rv++) returnVisibility[rv]();
for (var rf1 = 0; rf1 < returnFocusHandlers.length; rf1++) returnFocusHandlers[rf1]();
if (mbotCollabGetCount("/api/v1/bot-collab") !== acceptedCollabBefore + 1) {
  throw new Error("return refreshed collaboration " + (mbotCollabGetCount("/api/v1/bot-collab") - acceptedCollabBefore) + " times");
}
if (mbotCollabGetCount("/api/v1/bot-collab/notifications") !== acceptedNoticeBefore + 1) {
  throw new Error("return refreshed notifications " + (mbotCollabGetCount("/api/v1/bot-collab/notifications") - acceptedNoticeBefore) + " times");
}
var acceptedPseudo = mbotHasBotRow("collab-in:inv-return-1:linux-1");
if (!acceptedPseudo) throw new Error("accepted collaboration did not appear as a pseudo bot on return");
if (acceptedPseudo.textContent.indexOf("Linux机 · 与 alice@example.com 协作") < 0) {
  throw new Error("pseudo bot label " + acceptedPseudo.textContent);
}
console.log("COLLAB_RETURN ok");

// ───────── 停留前台时：轮询看到协作关系变化才补拉概览，不变不重复请求 ─────────
var collabIntervals = mbotHarness.intervals.filter(function (timer) { return timer.ms === 5000; });
if (!collabIntervals.length) throw new Error("the collaboration poll is not scheduled");
var collabPollTimer = collabIntervals[collabIntervals.length - 1];
var previousReturnOverview = mbotHarness.collabOverview;
mbotHarness.collabOverview = {
  entries: previousReturnOverview.entries.concat([
    { invite_id: "inv-poll-2", direction: "incoming", status: "accepted", contact: "bob@example.com", bots: [{ bot_id: "linux-1", name: "Linux机" }] }
  ]),
  invites: [],
  incoming_pending: 0
};
mbotHarness.collabNotifications = {
  items: [{ id: "inv-poll-2:result", kind: "result", title: "协作邀请已接受", content: "bob 已接受你的协作邀请。", created_at: "2026-12-24T01:00:00Z" }],
  unread: 0, invite_unread: 0, message_unread: 0
};
var pollCollabBefore = mbotCollabGetCount("/api/v1/bot-collab");
var pollNoticeBefore = mbotCollabGetCount("/api/v1/bot-collab/notifications");
collabPollTimer.fn();
if (mbotCollabGetCount("/api/v1/bot-collab/notifications") !== pollNoticeBefore + 1) {
  throw new Error("poll did not refresh notifications");
}
if (mbotCollabGetCount("/api/v1/bot-collab") !== pollCollabBefore + 1) {
  throw new Error("poll did not refresh collaboration after relationship change: " + (mbotCollabGetCount("/api/v1/bot-collab") - pollCollabBefore));
}
if (!mbotHasBotRow("collab-in:inv-poll-2:linux-1")) {
  throw new Error("poll did not render the newly accepted collaboration pseudo bot");
}
// 同样的通知再轮询一次：关系没变，不再请求协作概览。
collabPollTimer.fn();
if (mbotCollabGetCount("/api/v1/bot-collab/notifications") !== pollNoticeBefore + 2) {
  throw new Error("second poll did not refresh notifications");
}
if (mbotCollabGetCount("/api/v1/bot-collab") !== pollCollabBefore + 1) {
  throw new Error("unchanged poll refreshed collaboration again: " + (mbotCollabGetCount("/api/v1/bot-collab") - pollCollabBefore));
}
console.log("COLLAB_POLL ok");

// ───────── 打开友好用户设置页后，回到前台的概览刷新只应请求一次 ─────────
mbotFlushReturnGuard();
var friendsBody = mbotSettingsNav("友好用户");
if (friendsBody.textContent.indexOf("添加友好用户") < 0) throw new Error("friends settings page did not render");
var friendsCollabBefore = mbotCollabGetCount("/api/v1/bot-collab");
for (var rf2 = 0; rf2 < returnFocusHandlers.length; rf2++) returnFocusHandlers[rf2]();
if (mbotCollabGetCount("/api/v1/bot-collab") !== friendsCollabBefore + 1) {
  throw new Error("friends refresh requested collaboration " + (mbotCollabGetCount("/api/v1/bot-collab") - friendsCollabBefore) + " times");
}
mbotFlushReturnGuard();
console.log("COLLAB_SETTINGS ok");

// ───────── 设置里新建机器人：协作伪机器人留在列表里，创建按钮可再次提交 ─────────
if (!mbotHasBotRow("collab-in:inv-return-1:linux-1")) throw new Error("collaboration pseudo bot missing before creating a bot");
mbotSettingsNav("机器人");
mbotClick(mbotButtonIn(document.getElementById("settings-body"), "添加机器人", "bots add card button"));
if (document.getElementById("bot-create-submit").disabled) throw new Error("bot create submit was disabled on open");
document.getElementById("bot-create-name").value = "第二个机器人";
(function (listeners) {
  if (!listeners || !listeners.length) throw new Error("create form submit missing");
  listeners[0]({ preventDefault: function () {} });
})(document.getElementById("bot-create-form")._listeners && document.getElementById("bot-create-form")._listeners.submit);
if (!mbotHasBotRow("collab-in:inv-return-1:linux-1") || !mbotHasBotRow("collab-in:inv-poll-2:linux-1")) {
  throw new Error("creating a bot dropped the collaboration pseudo bots");
}
mbotClick(mbotButtonIn(document.getElementById("settings-body"), "添加机器人", "bots add card button"));
if (document.getElementById("bot-create-submit").disabled) throw new Error("bot create submit stayed disabled after a successful create");
mbotClick(document.getElementById("bot-create-close"));
mbotClick(document.getElementById("settings-close"));
console.log("COLLAB_CREATE_BOT ok");

// ───────── 友好用户设置页：发送邀请/移除/拒绝失败必须提示，且不误刷新 ─────────
mbotClick(document.getElementById("open-settings"));
mbotHarness.collabOverview = {
  entries: [
    { invite_id: "inv-return-1", direction: "incoming", status: "accepted", contact: "alice@example.com", bots: [{ bot_id: "linux-1", name: "Linux机" }] },
    { invite_id: "inv-reject-9", direction: "incoming", status: "pending", contact: "carol@example.com", bots: [] }
  ],
  invites: [],
  incoming_pending: 1
};
mbotHarness.collabNotifications = { items: [], unread: 0, invite_unread: 1, message_unread: 0 };
var friendsFailBody = mbotSettingsNav("友好用户");
if (friendsFailBody.textContent.indexOf("alice@example.com") < 0 || friendsFailBody.textContent.indexOf("carol@example.com") < 0) {
  throw new Error("friends entries did not render: " + friendsFailBody.textContent);
}

// 发送邀请被拒：错误原因写回卡片，输入不清空，按钮恢复可点。
var inviteInput = mbotFind(friendsFailBody, function (el) { return el.tagName === "input"; }, "collab invite input");
inviteInput.value = "nobody@example.com";
mbotHarness.nextInviteCreate = { status: 404, data: { message: "没有找到这个用户，请确认对方已在 MaClaw 注册" } };
var inviteSendBtn = mbotButtonIn(friendsFailBody, "发送邀请", "collab invite send");
mbotClick(inviteSendBtn);
if (inviteSendBtn.disabled) throw new Error("invite send button stayed disabled after failure");
if (friendsFailBody.textContent.indexOf("没有发送成功，请再试一次：没有找到这个用户") < 0) {
  throw new Error("invite failure message missing: " + friendsFailBody.textContent);
}
if (inviteInput.value !== "nobody@example.com") throw new Error("invite input cleared after failure");

// 移除失败：保留该行并显示错误，不触发概览刷新；成功才刷新并移除该行。
var removeBtn = mbotButtonIn(friendsFailBody, "移除", "collab remove");
var collabBeforeRemoveFail = mbotCollabGetCount("/api/v1/bot-collab");
mbotHarness.nextInviteDelete = { status: 500, data: { message: "服务器忙" } };
mbotClick(removeBtn);
if (removeBtn.disabled) throw new Error("remove button stayed disabled after failure");
if (friendsFailBody.textContent.indexOf("没有移除成功，请再试一次：服务器忙") < 0) {
  throw new Error("remove failure message missing: " + friendsFailBody.textContent);
}
if (mbotCollabGetCount("/api/v1/bot-collab") !== collabBeforeRemoveFail) {
  throw new Error("failed remove refreshed collaboration " + (mbotCollabGetCount("/api/v1/bot-collab") - collabBeforeRemoveFail) + " times");
}
mbotHarness.collabOverview = {
  entries: [{ invite_id: "inv-reject-9", direction: "incoming", status: "pending", contact: "carol@example.com", bots: [] }],
  invites: [],
  incoming_pending: 1
};
var collabBeforeRemoveOk = mbotCollabGetCount("/api/v1/bot-collab");
mbotClick(removeBtn);
if (mbotCollabGetCount("/api/v1/bot-collab") !== collabBeforeRemoveOk + 1) {
  throw new Error("successful remove did not refresh collaboration");
}
if (friendsFailBody.textContent.indexOf("alice@example.com") >= 0) throw new Error("removed collaboration entry stayed rendered");
if (friendsFailBody.textContent.indexOf("carol@example.com") < 0) throw new Error("remaining collaboration entry disappeared");

// 拒绝失败：toast 报错，按钮恢复可点；成功后才刷新掉该邀请。
var rejectBtn = mbotButtonIn(friendsFailBody, "拒绝", "collab reject");
var toastStack = document.getElementById("toast-stack");
var toastBeforeReject = toastStack.children.length;
mbotHarness.nextInviteRespond = { status: 503, data: { message: "服务暂不可用" } };
mbotClick(rejectBtn);
if (rejectBtn.disabled) throw new Error("reject button stayed disabled after failure");
if (toastStack.children.length !== toastBeforeReject + 1) {
  throw new Error("reject failure did not raise a toast");
}
var rejectToast = toastStack.children[toastStack.children.length - 1];
if (String(rejectToast.className || "").indexOf("is-error") < 0) throw new Error("reject failure toast is not an error");
if (rejectToast.textContent.indexOf("没有拒绝成功，请再试一次：服务暂不可用") < 0) {
  throw new Error("reject failure toast text " + rejectToast.textContent);
}
var respondCalls = mbotCalls("POST", "/api/v1/bot-collab/invites/inv-reject-9/respond");
if (!respondCalls.length || respondCalls[respondCalls.length - 1].body.action !== "reject") {
  throw new Error("reject did not post the respond action");
}
mbotHarness.collabOverview = { entries: [], invites: [], incoming_pending: 0 };
var collabBeforeRejectOk = mbotCollabGetCount("/api/v1/bot-collab");
mbotClick(rejectBtn);
if (mbotCollabGetCount("/api/v1/bot-collab") !== collabBeforeRejectOk + 1) {
  throw new Error("successful reject did not refresh collaboration");
}
if (friendsFailBody.textContent.indexOf("carol@example.com") >= 0) throw new Error("rejected invitation stayed rendered");
mbotClick(document.getElementById("settings-close"));
console.log("COLLAB_ACTION_ERRORS ok");

// ---------- 设置 -> 机器人卡片：每页 20 个，筛选作用于所有 bot 卡片 ----------
var pagedBots = [];
for (var pbi = 1; pbi <= 25; pbi++) {
  pagedBots.push({
    id: "paged-bot-" + pbi,
    name: (pbi === 3 || pbi === 23 ? "跨页目标-" : "常规机器人-") + pbi,
    description: pbi === 24 ? "第二页专属备注" : ("说明-" + pbi),
    desktop_type: pbi === 22 ? "android_phone" : "linux"
  });
}
mbotHarness.settingsBodies = mbotHarness.settingsBodies || {};
mbotHarness.settingsBodies["/api/v1/bots"] = { status: 200, data: { items: pagedBots } };
mbotClick(document.getElementById("open-settings"));
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "机器人"; }, "机器人分页"));
var pagedBody = document.getElementById("settings-body");
function mbotAllBotCards(rootEl) {
  var found = [];
  (function walk(node) {
    if (!node) return;
    if (node.classList && node.classList.contains("bot-card")) found.push(node);
    var kids = node.children || [];
    for (var i = 0; i < kids.length; i++) walk(kids[i]);
  })(rootEl);
  return found;
}
if (mbotAllBotCards(pagedBody).length !== 20) throw new Error("first page card count " + mbotAllBotCards(pagedBody).length);
if (pagedBody.textContent.indexOf("第 1 / 2 页") < 0) throw new Error("missing page 1/2 indicator: " + pagedBody.textContent);
if (pagedBody.textContent.indexOf("共 25 个") < 0) throw new Error("missing total count: " + pagedBody.textContent);
var prevPageBtn = mbotButtonIn(pagedBody, "上一页", "prev page");
var nextPageBtn = mbotButtonIn(pagedBody, "下一页", "next page");
if (!prevPageBtn.disabled || nextPageBtn.disabled) throw new Error("page 1 pager button states wrong");
mbotClick(nextPageBtn);
if (mbotAllBotCards(pagedBody).length !== 5) throw new Error("second page card count " + mbotAllBotCards(pagedBody).length);
if (pagedBody.textContent.indexOf("第 2 / 2 页") < 0) throw new Error("missing page 2/2 indicator: " + pagedBody.textContent);

// 在第 2 页输入筛选词，必须按全部 25 张卡片筛选（同时命中第 1 页的 #3 和第 2 页的 #23）
function mbotFireInput(el) {
  var list = (el._listeners && el._listeners.input) || [];
  for (var i = 0; i < list.length; i++) list[i]({ target: el, isComposing: false });
}
var botFilterInput = mbotFind(pagedBody, function (el) { return el.tagName === "input" && el.className === "bot-cards-filter"; }, "bot cards filter");
botFilterInput.value = "跨页目标";
mbotFireInput(botFilterInput);
var filteredCards = mbotAllBotCards(pagedBody);
if (filteredCards.length !== 2) throw new Error("cross-page filter count " + filteredCards.length);
var filteredNames = filteredCards.map(function (c) {
  return mbotFind(c, function (el) { return el.tagName === "input" && el.className === "bot-card-name"; }, "name").value;
}).join(",");
if (filteredNames !== "跨页目标-3,跨页目标-23") throw new Error("cross-page filter names " + filteredNames);
if (pagedBody.textContent.indexOf("匹配 2 / 共 25 个") < 0) throw new Error("missing filtered count: " + pagedBody.textContent);

// 改名保存后，内存数据同步更新，立刻可以按新名字跨页筛选到
var renameInput = mbotFind(filteredCards[0], function (el) { return el.tagName === "input" && el.className === "bot-card-name"; }, "rename input");
renameInput.value = "已改名机器人";
mbotClick(mbotButtonIn(filteredCards[0], "保存", "save renamed bot"));
botFilterInput.value = "已改名机器人";
mbotFireInput(botFilterInput);
if (mbotAllBotCards(pagedBody).length !== 1) throw new Error("renamed bot should be searchable immediately");

// 无匹配时可一键清除筛选恢复第 1 页 20 张卡片
botFilterInput.value = "完全不存在的机器人";
mbotFireInput(botFilterInput);
if (mbotAllBotCards(pagedBody).length !== 0) throw new Error("no-match should render 0 cards");
mbotClick(mbotButtonIn(pagedBody, "清除筛选", "clear bot filter"));
if (mbotAllBotCards(pagedBody).length !== 20) throw new Error("clear filter should restore 20 cards on page 1");

// 关闭设置浮层后重新打开，应重置筛选词和页码回到第 1 页全量列表
botFilterInput.value = "跨页目标";
mbotFireInput(botFilterInput);
mbotClick(document.getElementById("settings-close"));
mbotClick(document.getElementById("open-settings"));
mbotClick(mbotFind(document.getElementById("settings-nav"), function (el) { return el.tagName === "button" && el.textContent === "机器人"; }, "机器人重开"));
if (mbotAllBotCards(pagedBody).length !== 20) throw new Error("reopening settings should reset bot filter and page");

delete mbotHarness.settingsBodies["/api/v1/bots"];
mbotClick(document.getElementById("settings-close"));
console.log("BOT_CARDS_PAGINATION ok");
