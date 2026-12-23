// SYS-04: Unified MBot SSE event stream + BroadcastChannel cross-tab connection sharing.
//
// Converges conversation, overview, active runs, rooms, and collab-features
// onto a single EventSource (/api/v1/bots/events) held by one elected leader
// tab per browser origin. Follower tabs share the leader's stream via
// BroadcastChannel("mbot-events-v1") without opening duplicate connections.
// When EventSource is unavailable (e.g. headless test harness) or persistently
// fails, falls back gracefully to caller-supplied fallback handlers.
(function (root) {
  "use strict";

  var CHANNEL_NAME = "mbot-events-v1";
  var HEARTBEAT_MS = 3000;
  var LEASE_TIMEOUT_MS = 7500;
  var ELECTION_WAIT_MS = 250;
  var SSE_MAX_FAILURES_BEFORE_FALLBACK = 3;

  function randomTabId() {
    return "tab_" + Date.now().toString(36) + "_" + Math.random().toString(36).slice(2, 10);
  }

  function createMbotTransport(opts) {
    opts = opts || {};
    var tabId = opts.tabId || randomTabId();
    var EventSourceCtor = opts.EventSource || (typeof root.EventSource === "function" ? root.EventSource : null);
    var BroadcastChannelCtor = opts.BroadcastChannel || (typeof root.BroadcastChannel === "function" ? root.BroadcastChannel : null);
    var nowFn = opts.now || function () { return Date.now(); };
    var setTimeoutFn = opts.setTimeout || function (fn, ms) { return root.setTimeout(fn, ms); };
    var clearTimeoutFn = opts.clearTimeout || function (id) { return root.clearTimeout(id); };
    var setIntervalFn = opts.setInterval || function (fn, ms) { return root.setInterval(fn, ms); };
    var clearIntervalFn = opts.clearInterval || function (id) { return root.clearInterval(id); };

    var listeners = {};
    var channel = null;
    var es = null;
    var running = false;
    var isLeader = false;
    var leaderId = "";
    var leaderSeenAt = 0;
    var heartbeatTimer = 0;
    var leaseTimer = 0;
    var electionTimer = 0;
    var reconnectTimer = 0;
    var sseFailures = 0;
    var usingFallback = false;

    var params = {
      botId: "",
      after: 0,
      overviewAfter: 0,
      roomId: "",
      includeRuns: true,
      includeFeatures: true,
      shouldPoll: true
    };
    var peerSubs = {};
    var lastSubSentAt = 0;
    var lastOpenedKey = "";

    function emit(type, payload) {
      var list = listeners[type];
      if (!list || !list.length) return;
      for (var i = 0; i < list.length; i++) {
        try {
          list[i](payload);
        } catch (err) {}
      }
    }

    function on(type, fn) {
      if (!listeners[type]) listeners[type] = [];
      listeners[type].push(fn);
      return function () {
        var list = listeners[type];
        if (!list) return;
        var idx = list.indexOf(fn);
        if (idx >= 0) list.splice(idx, 1);
      };
    }

    function postChannel(msg) {
      if (!channel) return;
      try {
        channel.postMessage(msg);
      } catch (err) {}
    }

    function mergedBotIds() {
      var seen = {};
      var list = [];
      if (params.botId) {
        seen[params.botId] = true;
        list.push(params.botId);
      }
      var peerIds = Object.keys(peerSubs).sort();
      for (var i = 0; i < peerIds.length; i++) {
        var sub = peerSubs[peerIds[i]];
        if (sub && sub.botId && !seen[sub.botId]) {
          seen[sub.botId] = true;
          list.push(sub.botId);
        }
      }
      return list;
    }

    function mergedRoomId() {
      if (params.roomId) return params.roomId;
      var peerIds = Object.keys(peerSubs).sort();
      for (var i = 0; i < peerIds.length; i++) {
        var sub = peerSubs[peerIds[i]];
        if (sub && sub.roomId) return sub.roomId;
      }
      return "";
    }

    function buildEventsURL() {
      var q = [];
      var bots = mergedBotIds();
      var room = mergedRoomId();
      if (params.botId) q.push("bot_id=" + encodeURIComponent(params.botId));
      if (bots.length > 1 || (bots.length === 1 && bots[0] !== params.botId)) {
        q.push("bot_ids=" + encodeURIComponent(bots.join(",")));
      }
      if (params.after > 0) q.push("after=" + encodeURIComponent(String(params.after)));
      if (params.overviewAfter > 0) q.push("overview_after=" + encodeURIComponent(String(params.overviewAfter)));
      if (room) q.push("room_id=" + encodeURIComponent(room));
      if (!params.includeRuns) q.push("include_runs=0");
      if (!params.includeFeatures) q.push("include_features=0");
      return "/api/v1/bots/events" + (q.length ? "?" + q.join("&") : "");
    }

    function streamKey() {
      return [
        params.botId || "",
        mergedBotIds().join(","),
        mergedRoomId(),
        params.includeRuns ? "1" : "0",
        params.includeFeatures ? "1" : "0"
      ].join("|");
    }

    function closeSSE() {
      clearTimeoutFn(reconnectTimer);
      reconnectTimer = 0;
      if (es) {
        try { es.close(); } catch (err) {}
        es = null;
      }
      lastOpenedKey = "";
    }

    function dispatchEvent(eventType, data, fromRemote) {
      if (eventType === "conversation" && data && typeof data.next === "number") {
        if (!params.botId || data.bot_id === params.botId) {
          params.after = data.next;
        }
      }
      if (eventType === "overview" && data && typeof data.head === "number") {
        params.overviewAfter = data.head;
      }
      emit(eventType, data);
      if (!fromRemote && isLeader) {
        postChannel({
          type: "sse_event",
          from: tabId,
          event: eventType,
          data: data
        });
      }
    }

    function enterFallback() {
      if (usingFallback) return;
      usingFallback = true;
      closeSSE();
      emit("mode", { mode: "fallback", leader: isLeader });
    }

    function openSSE() {
      if (!running || !isLeader || !params.shouldPoll) return;
      if (!EventSourceCtor) {
        enterFallback();
        return;
      }
      var key = streamKey();
      if (es && lastOpenedKey === key) return;
      closeSSE();
      usingFallback = false;
      lastOpenedKey = key;
      var url = buildEventsURL();
      var source;
      try {
        source = new EventSourceCtor(url, { withCredentials: true });
      } catch (err) {
        enterFallback();
        return;
      }
      es = source;

      function bind(name) {
        var handler = function (ev) {
          if (es !== source) return;
          sseFailures = 0;
          emit("status", { online: true, leader: true, mode: "sse" });
          var parsed = null;
          try {
            parsed = ev && ev.data ? JSON.parse(ev.data) : {};
          } catch (err) {
            return;
          }
          dispatchEvent(name, parsed, false);
        };
        if (typeof source.addEventListener === "function") {
          source.addEventListener(name, handler);
        }
      }

      bind("ready");
      bind("conversation");
      bind("overview");
      bind("runs");
      bind("room");
      bind("features");

      source.onopen = function () {
        if (es !== source) return;
        sseFailures = 0;
        emit("status", { online: true, leader: true, mode: "sse" });
        postChannel({ type: "sse_status", from: tabId, online: true });
      };

      source.onerror = function () {
        if (es !== source) return;
        sseFailures++;
        closeSSE();
        if (sseFailures >= 2) {
          emit("status", { online: false, leader: true, mode: "sse" });
          postChannel({ type: "sse_status", from: tabId, online: false });
        }
        if (sseFailures >= SSE_MAX_FAILURES_BEFORE_FALLBACK) {
          enterFallback();
          // Periodically retry promoting back to SSE when hub recovers.
          reconnectTimer = setTimeoutFn(function () {
            sseFailures = 0;
            usingFallback = false;
            openSSE();
          }, 15000);
          return;
        }
        var backoff = Math.min(1000 * Math.pow(2, sseFailures - 1), 8000);
        reconnectTimer = setTimeoutFn(openSSE, backoff);
      };
    }

    function becomeLeader() {
      if (isLeader) return;
      isLeader = true;
      leaderId = tabId;
      leaderSeenAt = nowFn();
      postChannel({ type: "leader_claim", from: tabId, at: leaderSeenAt });
      clearIntervalFn(heartbeatTimer);
      heartbeatTimer = setIntervalFn(function () {
        if (!isLeader || !running) return;
        var now = nowFn();
        leaderSeenAt = now;
        postChannel({ type: "leader_heartbeat", from: tabId, at: leaderSeenAt });
        var prevKey = streamKey();
        var pruned = false;
        var ids = Object.keys(peerSubs);
        for (var i = 0; i < ids.length; i++) {
          if (now - peerSubs[ids[i]].at > LEASE_TIMEOUT_MS * 3) {
            delete peerSubs[ids[i]];
            pruned = true;
          }
        }
        if (pruned && streamKey() !== prevKey) openSSE();
      }, HEARTBEAT_MS);
      emit("mode", { mode: EventSourceCtor ? "sse" : "fallback", leader: true });
      openSSE();
    }

    function stepDown(newLeaderId) {
      if (!isLeader && leaderId === newLeaderId) return;
      isLeader = false;
      leaderId = newLeaderId || "";
      leaderSeenAt = nowFn();
      clearIntervalFn(heartbeatTimer);
      heartbeatTimer = 0;
      closeSSE();
      usingFallback = false;
      emit("mode", { mode: "follower", leader: false });
      sendSubscribe();
    }

    function sendSubscribe() {
      lastSubSentAt = nowFn();
      postChannel({
        type: "subscribe",
        from: tabId,
        botId: params.botId,
        roomId: params.roomId
      });
    }

    function startElection() {
      clearTimeoutFn(electionTimer);
      if (!running || !params.shouldPoll) return;
      if (!channel) {
        becomeLeader();
        return;
      }
      postChannel({ type: "hello", from: tabId });
      electionTimer = setTimeoutFn(function () {
        if (!running || !params.shouldPoll) return;
        if (!leaderId || nowFn() - leaderSeenAt > LEASE_TIMEOUT_MS) {
          becomeLeader();
        }
      }, ELECTION_WAIT_MS);
    }

    function handleChannelMessage(ev) {
      if (!running) return;
      var msg = ev && ev.data;
      if (!msg || typeof msg !== "object" || msg.from === tabId) return;
      switch (msg.type) {
        case "hello":
          if (isLeader) {
            postChannel({ type: "leader_heartbeat", from: tabId, at: nowFn() });
          }
          break;
        case "leader_claim":
        case "leader_heartbeat":
          // Deterministic tie-break: lexicographically smaller tabId wins.
          if (isLeader && msg.from < tabId) {
            stepDown(msg.from);
          } else if (!isLeader) {
            var isNewLeader = leaderId !== msg.from;
            leaderId = msg.from;
            leaderSeenAt = nowFn();
            clearTimeoutFn(electionTimer);
            emit("mode", { mode: "follower", leader: false });
            if (isNewLeader && (params.botId || params.roomId)) {
              sendSubscribe();
            }
          }
          break;
        case "leader_resign":
          if (msg.from === leaderId) {
            leaderId = "";
            leaderSeenAt = 0;
            startElection();
          }
          break;
        case "subscribe":
          if (isLeader) {
            var prevKey = streamKey();
            peerSubs[msg.from] = {
              botId: String(msg.botId || ""),
              roomId: String(msg.roomId || ""),
              at: nowFn()
            };
            if (streamKey() !== prevKey) openSSE();
          }
          break;
        case "tab_close":
          if (isLeader && peerSubs[msg.from]) {
            var beforeCloseKey = streamKey();
            delete peerSubs[msg.from];
            if (streamKey() !== beforeCloseKey) openSSE();
          }
          break;
        case "sse_event":
          if (!isLeader && msg.event) {
            dispatchEvent(msg.event, msg.data, true);
          }
          break;
        case "sse_status":
          if (!isLeader) {
            emit("status", { online: !!msg.online, leader: false, mode: "follower" });
          }
          break;
        case "broadcast":
          if (msg.topic) {
            emit("broadcast:" + msg.topic, msg.payload);
          }
          break;
      }
    }

    function start() {
      if (running) return;
      running = true;
      if (BroadcastChannelCtor && !channel) {
        try {
          channel = new BroadcastChannelCtor(CHANNEL_NAME);
          channel.onmessage = handleChannelMessage;
        } catch (err) {
          channel = null;
        }
      }
      clearIntervalFn(leaseTimer);
      if (channel) {
        leaseTimer = setIntervalFn(function () {
          if (!running || isLeader) return;
          var now = nowFn();
          if (!leaderId || now - leaderSeenAt > LEASE_TIMEOUT_MS) {
            leaderId = "";
            startElection();
            return;
          }
          if ((params.botId || params.roomId) && now - lastSubSentAt >= HEARTBEAT_MS * 3) {
            sendSubscribe();
          }
        }, HEARTBEAT_MS);
      }
      startElection();
    }

    function stop() {
      if (!running) return;
      running = false;
      clearTimeoutFn(electionTimer);
      clearIntervalFn(heartbeatTimer);
      clearIntervalFn(leaseTimer);
      electionTimer = 0;
      heartbeatTimer = 0;
      leaseTimer = 0;
      var wasLeader = isLeader;
      isLeader = false;
      leaderId = "";
      peerSubs = {};
      if (wasLeader) {
        postChannel({ type: "leader_resign", from: tabId });
      } else {
        postChannel({ type: "tab_close", from: tabId });
      }
      closeSSE();
      if (channel) {
        try { channel.close(); } catch (err) {}
        channel = null;
      }
    }

    function configure(next) {
      if (!next || typeof next !== "object") return;
      var reconnectNeeded = false;
      if ("botId" in next && next.botId !== params.botId) {
        params.botId = String(next.botId || "");
        reconnectNeeded = true;
      }
      if ("after" in next && typeof next.after === "number") {
        params.after = next.after;
      }
      if ("overviewAfter" in next && typeof next.overviewAfter === "number") {
        params.overviewAfter = next.overviewAfter;
      }
      if ("roomId" in next && next.roomId !== params.roomId) {
        params.roomId = String(next.roomId || "");
        reconnectNeeded = true;
      }
      if ("includeRuns" in next && !!next.includeRuns !== params.includeRuns) {
        params.includeRuns = !!next.includeRuns;
        reconnectNeeded = true;
      }
      if ("includeFeatures" in next && !!next.includeFeatures !== params.includeFeatures) {
        params.includeFeatures = !!next.includeFeatures;
        reconnectNeeded = true;
      }
      if ("shouldPoll" in next) {
        var nextPoll = !!next.shouldPoll;
        if (nextPoll !== params.shouldPoll) {
          params.shouldPoll = nextPoll;
          reconnectNeeded = true;
        }
      }
      if (!running) return;
      if (!params.shouldPoll) {
        closeSSE();
        if (isLeader && Object.keys(peerSubs).length > 0) {
          // Hand off leadership to an active foreground follower tab.
          isLeader = false;
          leaderId = "";
          peerSubs = {};
          clearIntervalFn(heartbeatTimer);
          heartbeatTimer = 0;
          postChannel({ type: "leader_resign", from: tabId });
        }
        return;
      }
      if (isLeader) {
        if (reconnectNeeded && !usingFallback) openSSE();
      } else if (!leaderId) {
        startElection();
      } else if (reconnectNeeded) {
        sendSubscribe();
      }
    }

    function broadcast(topic, payload) {
      postChannel({ type: "broadcast", from: tabId, topic: topic, payload: payload });
    }

    function getState() {
      return {
        tabId: tabId,
        running: running,
        isLeader: isLeader,
        leaderId: leaderId,
        usingFallback: usingFallback,
        connected: !!es,
        url: buildEventsURL()
      };
    }

    return {
      start: start,
      stop: stop,
      configure: configure,
      on: on,
      broadcast: broadcast,
      getState: getState
    };
  }

  root.createMbotTransport = createMbotTransport;
})(typeof window !== "undefined" ? window : globalThis);
