// Browser stand-in for the shipped mbot-app.js IIFE.
// This file does not decode video, map frame JSON, or build the wake request.
// Those stay in the scripts the static handler serves.
var mbotHarness = {
  calls: [],
  timers: [],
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
  nextConversationStatus: 0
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
  return false;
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
  Object.defineProperty(el, "textContent", {
    configurable: true,
    get: function () {
      if (el.children.length) {
        var parts = [];
        for (var i = 0; i < el.children.length; i++) parts.push(el.children[i].textContent);
        return parts.join("");
      }
      return el._text;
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
  el.appendChild = function (child) {
    child.parentNode = el;
    el.children.push(child);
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
this.addEventListener = function () {};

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

function mbotAnswer(rec) {
  var url = rec.url;
  var method = rec.method;
  if (url === "/api/mbot/session") return mbotHarness.sessionBody || { status: 200, data: { ok: true, kind: "session" } };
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
  if (url.indexOf("/collab-features") >= 0) {
    if (mbotHarness.featuresBody) {
      var scriptedFeatures = mbotHarness.featuresBody;
      mbotHarness.featuresBody = null;
      return scriptedFeatures;
    }
    return { status: 200, data: { rooms: false } };
  }
  if (url.indexOf("/conversation") >= 0) {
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
  this.onmessage = null;
  this.closed = false;
  mbotHarness.sockets.push(this);
}
WebSocket.prototype.close = function () { this.closed = true; };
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

// SPLIT
function mbotClick(el) {
  var list = (el._listeners && el._listeners.click) || [];
  for (var i = 0; i < list.length; i++) {
    list[i]({ preventDefault: function () {}, target: el, offsetX: 8, offsetY: 9 });
  }
}
function mbotKey(key) {
  var list = (document._listeners && document._listeners.keydown) || [];
  for (var i = 0; i < list.length; i++) list[i]({ key: key });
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
var frameTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 30000; });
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
  return call.method === "POST" && call.url === "/api/v1/bots/conversation";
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

// ---------- A tap on a scaled picture lands on the right spot of the device ----------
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
if (phoneTaps.length !== 1) throw new Error("tap count " + phoneTaps.length);
if (!phoneTaps[0].body || phoneTaps[0].body.x !== 108 || phoneTaps[0].body.y !== 240) {
  throw new Error("tap point " + JSON.stringify(phoneTaps[0].body));
}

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

// ---------- A session that expired goes back to the login card ----------
mbotHarness.nextConversationStatus = 401;
var expiredTimers = mbotHarness.timers.filter(function (timer) { return timer.ms === 400; });
if (!expiredTimers.length) throw new Error("the conversation poll stopped before the expiry");
expiredTimers[expiredTimers.length - 1].fn();
if (document.getElementById("screen-contact").classList.contains("hidden")) throw new Error("the expired session did not go back to the login card");
if (document.getElementById("login-error").textContent.indexOf("过期") < 0) {
  throw new Error("the expired session is not explained " + document.getElementById("login-error").textContent);
}
console.log("COMPUTER_APP socket=" + pictureSocket.url + " binaryType=" + pictureSocket.binaryType + " decoded=key drawImage=" + mbotHarness.paintCount + " live=" + canvas.dataset.live + " frameFirst={} frameNext=" + JSON.stringify(phoneFrames[1].body) + " delay=30000 wake=" + wakeCalls[0].url + " body=" + JSON.stringify(wakeCalls[0].body) + " asleep=这台电脑现在没开着");
