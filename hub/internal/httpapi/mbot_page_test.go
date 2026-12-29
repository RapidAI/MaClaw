package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/brand"
)

func mbotWebRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		candidate := filepath.Join(dir, "web", "mbot", "index.html")
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("web/mbot was not found from the test working directory")
	return ""
}

func TestMbotStaticTreeServesLoginAndScript(t *testing.T) {
	root := mbotWebRoot(t)
	t.Chdir(root)
	mux := http.NewServeMux()
	registerAdminStaticRoutes(mux, "./web/mbot", "/mbot")
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	index := mbotGet(t, server, "/mbot")
	// The workspace question is gone from the page: the contact step is the
	// first thing a person sees, and nothing on the page asks for a tenant.
	if index.StatusCode != http.StatusOK || !strings.Contains(index.Body, "mbot-contact") || strings.Contains(index.Body, `name="tenant_id"`) || strings.Contains(index.Body, "mbot-tenant") {
		t.Fatalf("index status=%d body=%s", index.StatusCode, index.Body)
	}
	if !strings.Contains(index.Header.Get("Cache-Control"), "no-cache") || !strings.Contains(index.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("index cache=%q", index.Header.Get("Cache-Control"))
	}
	fallback := mbotGet(t, server, "/mbot/welcome")
	if fallback.StatusCode != http.StatusOK || !strings.Contains(fallback.Body, "mbot-contact") {
		t.Fatalf("fallback status=%d", fallback.StatusCode)
	}
	if !strings.Contains(fallback.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("fallback cache=%q", fallback.Header.Get("Cache-Control"))
	}
	script := mbotGet(t, server, "/mbot/mbot-logic.js")
	if script.StatusCode != http.StatusOK || strings.Contains(script.Body, "mbot-tenant") || !strings.Contains(script.Body, "mbotHandoffSocket") {
		t.Fatalf("script status=%d is html? %v", script.StatusCode, strings.Contains(script.Body, "mbot-tenant"))
	}
	if !strings.Contains(script.Header.Get("Content-Type"), "javascript") {
		t.Fatalf("script type=%q", script.Header.Get("Content-Type"))
	}
	if !strings.Contains(script.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("script cache=%q", script.Header.Get("Cache-Control"))
	}
	head, err := http.NewRequest(http.MethodHead, server.URL+"/mbot", nil)
	if err != nil {
		t.Fatal(err)
	}
	headRes, err := server.Client().Do(head)
	if err != nil {
		t.Fatal(err)
	}
	defer headRes.Body.Close()
	if !strings.Contains(headRes.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("head cache=%q", headRes.Header.Get("Cache-Control"))
	}
	missing := mbotGet(t, server, "/mbot/missing-file.js")
	if missing.StatusCode != http.StatusNotFound || strings.Contains(missing.Body, "mbot-tenant") {
		t.Fatalf("missing script status=%d body=%s", missing.StatusCode, missing.Body)
	}

	cache := newStaticContentCache()
	html, ok := cache.adminIndex(filepath.Join(root, "web", "mbot", "index.html"), "Northwind")
	if !ok || !strings.Contains(string(html), "Northwind") || strings.Contains(string(html), "MaClaw") {
		t.Fatalf("branded html ok=%v", ok)
	}
	js, ok := cache.brandedJS(filepath.Join(root, "web", "mbot", "mbot-logic.js"), "Northwind")
	if !ok || !strings.Contains(string(js), "Northwind") || strings.Contains(string(js), "MaClaw") {
		t.Fatalf("branded js ok=%v", ok)
	}
	if brand.Current().DisplayName == "MaClaw" && !strings.Contains(index.Body, "MaClaw") {
		t.Fatal("default brand dropped the product name")
	}
	t.Logf("GET /mbot %d login html cache=%s; fallback cache=%s; GET /mbot/mbot-logic.js type=%s cache=%s html=%v; HEAD cache=%s; brand Northwind replaces MaClaw",
		index.StatusCode, index.Header.Get("Cache-Control"), fallback.Header.Get("Cache-Control"),
		script.Header.Get("Content-Type"), script.Header.Get("Cache-Control"), strings.Contains(script.Body, "mbot-tenant"),
		headRes.Header.Get("Cache-Control"))

	served := mbotReadTree(t, filepath.Join(root, "web", "mbot"))
	for _, banned := range []string{"从本机复制", "桌面环境", "本地四阶段", "宠物", "剪贴板", "maclawHubAdminToken", "desktop-env", "local-mcp", "h264.html", "input_granted", "?vnc="} {
		if strings.Contains(served, banned) {
			t.Fatalf("served tree contains %s", banned)
		}
	}
	if strings.Contains(served, "<iframe") || strings.Contains(served, "iframe.src") {
		t.Fatal("computer pane uses an iframe")
	}
}

func TestMbotShippedLogic(t *testing.T) {
	root := mbotWebRoot(t)
	logic := filepath.Join(root, "web", "mbot", "mbot-logic.js")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available to evaluate the shipped script")
	}
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const code = fs.readFileSync(process.env.MBOT_LOGIC, "utf8");
const sandbox = { console, URL, Intl, TextDecoder, TextEncoder, DataView, Uint8Array, ArrayBuffer, JSON };
sandbox.window = sandbox;
vm.createContext(sandbox);
if (Object.prototype.hasOwnProperty.call(sandbox, "module") || Object.prototype.hasOwnProperty.call(sandbox, "require")) {
  throw new Error("node globals leaked into the realm");
}
vm.runInContext(code, sandbox, { filename: "mbot-logic.js" });
const w = sandbox.window;
const rows = w.mbotVisibleRows([
  { id: "m", kind: "message", data: { role: "assistant", content: "hello", attachmentIds: ["a1"], failed: true } },
  { id: "ask", kind: "message", data: { role: "assistant", content: "which", askUser: { options: ["A"] }, takeover: true, attentionReason: "payment_confirm" } },
  { id: "done", kind: "message", data: { content: "settled", askUser: { options: ["A"] }, askResolved: true, takeover: true } },
  { id: "held", kind: "message", data: { content: "held", askUser: { options: ["B"] }, userControl: true } },
  { id: "run", kind: "run", data: { content: "running" } },
  { id: "act", kind: "activity", data: { content: "tool" } },
  { id: "tool", kind: "message", data: { role: "tool", content: "secret-bytes" } }
]);
if (rows.length !== 4) throw new Error("rows " + rows.length);
if (rows[0].attachmentNote.indexOf("图形界面") < 0 || rows[0].failed !== true) throw new Error("attachment");
if (rows[0].text.indexOf("secret") >= 0) throw new Error("bytes");
if (!rows[1].askOptions || rows[1].askOptions[0] !== "A" || rows[1].takeover !== true) throw new Error("ask");
if (!rows[1].attention || rows[1].attention.indexOf("支付") < 0 || rows[1].attention.indexOf("payment_confirm") >= 0) throw new Error("attention " + rows[1].attention);
if (rows[2].askOptions || rows[2].takeover !== true) throw new Error("resolved " + JSON.stringify(rows[2]));
if (rows[3].askOptions || rows[3].takeover) throw new Error("held " + JSON.stringify(rows[3]));
const askBit = w.mbotPresentRow({ id: "bit", kind: "message", data: { content: "q", askUser: { options: ["A"], takeover: true } } });
if (!askBit || !askBit.askOptions || askBit.takeover) throw new Error("ask.takeover lit the button");
const patch = w.mbotResolveAsk("bot 1", "m-3", "mbot");
const patched = patch.body && patch.body.entries && patch.body.entries[0];
if (patch.method !== "POST" || patch.url !== "/api/v1/bots/conversation" || patch.body.client_id !== "mbot") throw new Error("resolve url " + patch.url);
if (!patched || patched.bot_id !== "bot 1" || patched.id !== "m-3" || patched.kind !== "message" || patched.patch !== true || !patched.data || patched.data.askResolved !== true) throw new Error("resolve body " + JSON.stringify(patch.body));
const poll = w.mbotConversationPoll("bot 1", 3);
if (poll.wait > 25 || poll.credentials !== "same-origin" || poll.headers["X-Machine-ID"]) throw new Error("poll " + JSON.stringify(poll));
const send = w.mbotSendMessage("bot 1", "你好", "turn-1");
if (send.method !== "POST" || send.url !== "/api/v1/bots/bot%201/messages") throw new Error("send url " + send.url);
if (!send.body || send.body.content !== "你好" || send.body.text || send.body.client_message_id !== "turn-1") throw new Error("send body " + JSON.stringify(send.body));
if (!send.headers || send.headers.Prefer !== "respond-async") throw new Error("send prefer " + JSON.stringify(send.headers));
if (!w.mbotIsCollabBotId("collab:inv:bot") || !w.mbotIsCollabBotId("collab-in:inv:bot") || w.mbotIsCollabBotId("bot 1")) throw new Error("collab id");
const collabPoll = w.mbotConversationPoll("collab-in:inv 1:bot:2", 4);
if (collabPoll.url !== "/api/v1/bot-collab/invites/inv%201/messages?bot_id=bot%3A2&after=4") throw new Error("collab poll " + collabPoll.url);
const collabSend = w.mbotSendMessage("collab-in:inv 1:bot:2", "你好", "c-1");
if (!collabSend.body || collabSend.body.from_bot_id !== "bot:2" || collabSend.body.bot_id !== "" || collabSend.body.text !== "你好" || collabSend.body.client_message_id !== "c-1") throw new Error("collab send " + JSON.stringify(collabSend.body));
const guestSend = w.mbotSendMessage("collab:inv 1:bot:2", "你好", "c-2");
if (guestSend.body.bot_id !== "bot:2" || guestSend.body.from_bot_id !== "") throw new Error("guest send " + JSON.stringify(guestSend.body));
const threadRead = w.mbotCollabThreadRead("collab-in:inv 1:bot:2");
if (!threadRead || threadRead.url !== "/api/v1/bot-collab/notifications/read" || threadRead.method !== "POST" || threadRead.body.invite_id !== "inv 1" || threadRead.body.bot_id !== "bot:2" || Object.prototype.hasOwnProperty.call(threadRead.body, "seen_at")) throw new Error("collab thread read " + JSON.stringify(threadRead));
const stampedRead = w.mbotCollabThreadRead("collab:inv 1:bot:2", "2026-01-02T03:04:05Z");
if (!stampedRead || stampedRead.body.invite_id !== "inv 1" || stampedRead.body.bot_id !== "bot:2" || stampedRead.body.seen_at !== "2026-01-02T03:04:05Z") throw new Error("collab thread stamped read " + JSON.stringify(stampedRead));
if (w.mbotCollabThreadRead("bot 1") !== null) throw new Error("plain bot thread read");
const collabPage = w.mbotCollabPage("collab-in:inv 1:bot:2", { entries: [{ id: "c-1", bot_id: "bot:2", created_seq: 1, kind: "message", data: { role: "user", content: "你好" } }], next: 1 });
if (collabPage.entries[0].bot_id !== "collab-in:inv 1:bot:2" || collabPage.entries[0].id !== "c-1" || collabPage.next !== 1) throw new Error("collab page " + JSON.stringify(collabPage));
const plainPage = w.mbotCollabPage("bot 1", { entries: [{ id: "m1", bot_id: "bot 1" }] });
if (plainPage.entries[0].bot_id !== "bot 1") throw new Error("plain page");
const roomBots = w.mbotRoomBotChoices([
  { id: "own1", name: "我的机器人" },
  { id: "collab:inv1:guest1", name: "GuestBot#bob@example.com", collab: true, collab_bot: "guest1" },
  { id: "collab-in:inv2:own1", name: "own1 协作", collab: true, collab_bot: "own1" }
]);
if (roomBots.length !== 2 || roomBots[0].id !== "own1" || roomBots[1].id !== "guest1" || roomBots[1].name !== "GuestBot#bob@example.com") throw new Error("room bots " + JSON.stringify(roomBots));
const socket = w.mbotPictureSocket({ novnc_url: "/api/v1/desktop-handoff/tok/vnc.html?autoconnect=1", direct_url: "http://evil.example/vnc.html" }, "https://hub.example/mbot");
if (socket !== "wss://hub.example/api/v1/desktop-handoff/tok/h264") throw new Error("socket " + socket);
if (socket.indexOf("?") >= 0 || socket.indexOf("input") >= 0) throw new Error("query " + socket);
const inputSocket = w.mbotHandoffSocket("/api/v1/desktop-handoff/tok/vnc.html", "https://hub.example/mbot", true);
if (inputSocket !== "wss://hub.example/api/v1/desktop-handoff/tok/h264?input=1") throw new Error("input socket " + inputSocket);
if (w.mbotHandoffSocket("/api/v1/desktop-handoff/tok/vnc.html", "https://hub.example/mbot", false).indexOf("?") >= 0) throw new Error("watch socket gained a query");
for (const raw of ["http://127.0.0.1/vnc.html", "https://desktopd.box/vnc.html", "https://x.node.invalid/vnc.html", "https://other.example/api/v1/desktop-handoff/tok/vnc.html"]) {
  if (w.mbotHandoffSocket(raw, "https://hub.example/mbot")) throw new Error("accepted " + raw);
  if (w.mbotHandoffSocket(raw, "https://hub.example/mbot", true)) throw new Error("accepted with input " + raw);
}
// 设置表单、画面韧性、额度提示的断言在 mbot_app_harness.js（-e 脚本有
// Windows 命令行长度上限，放不下）。
const phone = w.mbotPointerInput("android_phone", "bot", { action: "tap", x: 1, y: 2 });
if (!phone || phone.method !== "POST" || phone.url.indexOf("/desktop/input") < 0) throw new Error("phone");
if (w.mbotPointerInput("linux", "bot", { action: "tap" })) throw new Error("linux click");
const modes = [1181, 1180, 721, 720, 390].map(w.mbotLayoutMode);
if (modes.join(",") !== "wide,overlay,overlay,phone,phone") throw new Error(modes.join(","));
const ids = w.mbotSettingsPages().map(function (page) { return page.id; });
for (const banned of ["desktop-env", "local-mcp", "redeem"]) if (ids.indexOf(banned) >= 0) throw new Error(banned);
if (ids.indexOf("profile") < 0) throw new Error("missing profile settings page");
if (w.mbotSettingsPages().some(function (page) { return page.label.indexOf("群聊") >= 0; })) throw new Error("rooms setting");
if (!w.mbotSettingsPages().some(function (page) { return page.id === "profile" && page.label === "用户画像"; })) throw new Error("profile label");
if (w.mbotSelectableComputers([{ id: "a", no_desktop: true }, { id: "b" }]).length !== 1) throw new Error("computers");
if (w.mbotNetworkFailure(400) !== "DESKTOP_NETWORK_SHARED_DESKTOP") throw new Error("shared");
if (w.mbotNetworkFailure(403) !== "DESKTOP_PROXY_MODE_LOCKED") throw new Error("locked");
let rooms = w.mbotRoomsState(null, { bot: false, ok: true, rooms: true });
if (w.mbotRoomsShown(rooms)) throw new Error("no bot");
rooms = w.mbotRoomsState(rooms, { bot: true, ok: true, rooms: false });
if (w.mbotRoomsShown(rooms)) throw new Error("rooms false");
rooms = w.mbotRoomsState(null, { bot: true, ok: false });
if (w.mbotRoomsShown(rooms)) throw new Error("first failure");
rooms = w.mbotRoomsState(null, { bot: true, ok: true, rooms: true });
rooms = w.mbotRoomsState(rooms, { bot: true, ok: false });
if (!w.mbotRoomsShown(rooms)) throw new Error("later failure cleared rooms");
if (!w.mbotFeaturesDue(0) || !w.mbotFeaturesDue(12) || !w.mbotFeaturesDue(24)) throw new Error("features due");
if (w.mbotFeaturesDue(1) || w.mbotFeaturesDue(11)) throw new Error("features early");
if (!w.mbotRoomNearBottom({ scrollHeight: 500, scrollTop: 321, clientHeight: 100 })) throw new Error("near 79");
if (w.mbotRoomNearBottom({ scrollHeight: 500, scrollTop: 320, clientHeight: 100 })) throw new Error("exact 80");
if (!w.mbotRoomNearBottom({ scrollHeight: 0, scrollTop: 0, clientHeight: 0 })) throw new Error("empty thread");
if (w.mbotRoomNearBottom(null)) throw new Error("null thread");
const put = w.mbotRoomPutBody({ name: "same" }, { name: "same", members: ["b"] });
if (Object.prototype.hasOwnProperty.call(put, "name") || !put.members) throw new Error("put " + JSON.stringify(put));
const said = w.mbotSaidRequest("room 1");
if (said.url.indexOf("room=room%201") < 0 || said.intervalMs !== 4000) throw new Error(said.url);
if (w.mbotRequestsUnscopedSaid() || w.mbotRequestsAssignments()) throw new Error("unscoped");
if (w.mbotRoomsEmptyCopy() !== "还没有群聊") throw new Error("empty");
if (w.mbotRoomsEmptyHint() !== "建一个群，把几个 MBot 拉进来一起讨论。") throw new Error("empty hint");
if (w.mbotRoomThreadEmptyCopy() !== "还没有消息。用 @名字 点名某个 MBot。") throw new Error("empty chat");
if (w.mbotRoomComposerPlaceholder() !== "说点什么，@ 可以点名 MBot") throw new Error("composer placeholder");
if (w.mbotShouldPoll(60000) !== true || w.mbotShouldPoll(60001) !== false) throw new Error("hidden");
if (w.mbotEscapeTarget({ roomsOpen: true, computerOpen: true }) !== "rooms") throw new Error("escape");
const sorted = w.mbotSortBots([{ name: "Bot 10" }, { name: "Bot 2" }, { name: "阿凡提" }, { name: "北京" }], "zh-Hans");
const names = sorted.map(function (b) { return b.name; });
if (names.indexOf("Bot 2") > names.indexOf("Bot 10") || names.indexOf("阿凡提") > names.indexOf("北京")) throw new Error(names.join(","));
const held = w.mbotFrameRequest("tok-1");
if (JSON.stringify(held) !== '{"frame_token":"tok-1"}' || Object.prototype.hasOwnProperty.call(held, "wake")) throw new Error("held " + JSON.stringify(held));
if (JSON.stringify(w.mbotFrameRequest("")) !== "{}") throw new Error("first frame body");
const unchanged = w.mbotFrameView({ ok: true, mime: "image/jpeg", unchanged: true, frame_token: "tok-1" });
if (unchanged.dataURL !== "" || unchanged.frameToken !== "tok-1" || unchanged.intervalMs !== 1000 || unchanged.empty) throw new Error("unchanged " + JSON.stringify(unchanged));
const picture = w.mbotFrameView({ ok: true, mime: "image/jpeg", image_base64: "aGVsbG8=", frame_token: "tok-2", desktop_state: "running" });
if (picture.dataURL !== "data:image/jpeg;base64,aGVsbG8=" || picture.frameToken !== "tok-2" || picture.empty) throw new Error("picture " + JSON.stringify(picture));
if (JSON.stringify(w.mbotFrameRequest(picture.frameToken)) !== '{"frame_token":"tok-2"}') throw new Error("next token");
if (w.mbotFramePollIntervalMs() !== 1000) throw new Error("interval");
const asleep = w.mbotFrameView({ ok: true, desktop_state: "asleep", desktop_type: "android_phone" });
if (!asleep.empty || asleep.dataURL) throw new Error("asleep " + JSON.stringify(asleep));
if (!w.mbotFrameView({ desktop_state: "unavailable" }).empty) throw new Error("unavailable");
if (!w.mbotFrameView({ desktop_state: "display_stopped" }).empty) throw new Error("display_stopped");
if (w.mbotDesktopNeedsWake("running") || w.mbotDesktopNeedsWake("adb_not_ready")) throw new Error("running wake");
const wake = w.mbotDesktopWake("bot 1");
if (wake.method !== "POST" || wake.url !== "/api/v1/bots/bot%201/desktop" || JSON.stringify(wake.body) !== '{"wake":true}') throw new Error("wake " + JSON.stringify(wake));
if (wake.url.indexOf("frame") >= 0) throw new Error("wake frame");
const wakeEpoch = w.mbotDesktopWake("bot 1", 7);
if (JSON.stringify(wakeEpoch.body) !== '{"wake":true,"epoch":7}') throw new Error("wake epoch " + JSON.stringify(wakeEpoch.body));
const hold = w.mbotDesktopHold("bot 1", 7);
if (hold.method !== "POST" || hold.url !== wake.url || JSON.stringify(hold.body) !== '{"epoch":7}' || Object.prototype.hasOwnProperty.call(hold.body, "wake") || Object.prototype.hasOwnProperty.call(hold.body, "release")) throw new Error("hold " + JSON.stringify(hold));
const released = w.mbotDesktopRelease("bot 1", 7);
if (released.method !== "POST" || released.url !== wake.url || JSON.stringify(released.body) !== '{"release":true,"epoch":7}' || Object.prototype.hasOwnProperty.call(released.body, "wake")) throw new Error("release " + JSON.stringify(released));
if (w.mbotDesktopAsleepCopy() === w.mbotNoComputerCopy()) throw new Error("asleep copy");
if (w.mbotDesktopUnavailableCopy() !== "电脑暂时不可用" || w.mbotDesktopUnavailableCopy() === w.mbotDesktopAsleepCopy()) throw new Error("unavailable copy");
if (w.mbotDesktopEmptyKind("unavailable") !== "unavailable" || w.mbotDesktopEmptyKind("asleep") !== "asleep" || w.mbotDesktopEmptyKind("display_stopped") !== "asleep" || w.mbotDesktopEmptyKind("running") !== "") throw new Error("empty kind");
if (w.mbotReadOnlyCopy() !== "当前不能操作这台电脑") throw new Error("readonly copy");
const loginNote = w.mbotWatchAttention({ attention_reason: "login_wall", input_granted: false });
if (loginNote.indexOf("登录") < 0 || loginNote.indexOf("login_wall") >= 0) throw new Error("watch attention " + loginNote);
const nestedNote = w.mbotWatchAttention({ watch: { attention_reason: "payment_confirm" } });
if (nestedNote.indexOf("支付") < 0 || nestedNote.indexOf("payment_confirm") >= 0) throw new Error("nested attention " + nestedNote);
if (w.mbotWatchAttention({ attention_reason: "not_a_code" }) !== "" || w.mbotWatchAttention(null) !== "") throw new Error("raw attention");
const clock = w.mbotClock("2026-12-13T06:52:00Z", Date.UTC(2026, 11, 13, 7, 0));
if (!/^[0-9]{2}:[0-9]{2}$/.test(clock)) throw new Error("clock " + clock);
if (w.mbotClock("2026-12-13T06:52:00.123456789Z", Date.UTC(2026, 11, 13, 7, 0)) === "") throw new Error("nanosecond clock");
if (w.mbotClock("", 0) !== "" || w.mbotClock("not-a-time", 0) !== "") throw new Error("clock guard");
if (w.mbotSpeakerName("human", [{ id: "b1", name: "阿凡提" }]) !== "我") throw new Error("human speaker");
if (w.mbotSpeakerName("b1", [{ id: "b1", name: "阿凡提" }]) !== "阿凡提") throw new Error("bot speaker");
if (w.mbotSpeakerName("nope", []) !== "") throw new Error("unknown speaker");
if (w.mbotNoteKind({ message_kind: "process" }) !== "process") throw new Error("process kind");
if (w.mbotNoteKind({ message_kind: "other" }) !== "") throw new Error("unknown kind");
const point = w.mbotDevicePoint(27, 60, 270, 600, 1080, 2400);
if (!point || point.x !== 108 || point.y !== 240) throw new Error("device point " + JSON.stringify(point));
if (w.mbotDevicePoint(1, 1, 0, 0, 1080, 2400) !== null) throw new Error("device point without a box");
const humanRows = w.mbotHumanRows({ items: [{ id: "b1", name: "阿凡提", enabled: true }] });
if (humanRows.length !== 1 || humanRows[0].name !== "阿凡提" || humanRows[0].value.indexOf("是") < 0) throw new Error("rows " + JSON.stringify(humanRows));
if (w.mbotHumanValue(true) !== "是" || w.mbotHumanValue(false) !== "否") throw new Error("human value");
if (w.mbotFieldLabel("desktop_type") !== "设备类型") throw new Error("field label");
if (w.mbotFieldLabel("communication_style") !== "沟通方式") throw new Error("profile label");
if (w.mbotFieldLabel("taboos") !== "雷区与禁忌") throw new Error("taboo label");
if (w.mbotFieldLabel("current_goals") !== "当前主线与目标") throw new Error("goals label");
const chips = w.mbotSuggestionChipsFromProfile({
  dimensions: {
    current_goals: { values: ["推进画像", "整理周报", "部署服务", "多余的"] },
    taboos: { values: ["竞品"] },
    domain_expertise: { values: ["竞品分析", "Go"] }
  }
}, ["今天天气怎么样", "帮我写周报"]);
if (chips.join("|") !== "推进画像|整理周报|部署服务") throw new Error("profile chips " + chips.join("|"));
const tabooFallback = w.mbotSuggestionChipsFromProfile({
  dimensions: { taboos: { value: "周报" } }
}, ["今天天气怎么样", "帮我写周报", "查一下任务进度"]);
if (tabooFallback.join("|") !== "今天天气怎么样|查一下任务进度") throw new Error("taboo fallback " + tabooFallback.join("|"));
if (w.mbotProfileTabooKeyword("给我搞竞品分析") !== "竞品分析") throw new Error("taboo keyword fold");
const foldedBlock = w.mbotSuggestionChipsFromProfile({
  dimensions: {
    current_goals: { values: ["竞品分析报告", "推进画像"] },
    taboos: { values: ["给我搞竞品分析"] }
  }
}, ["今天天气怎么样"]);
if (foldedBlock.join("|") !== "推进画像") throw new Error("folded taboo block " + foldedBlock.join("|"));
const clearedChips = w.mbotSuggestionChipsFromProfile({
  dimensions: {
    current_goals: {
      values: ["已删目标", "推进画像"],
      value_cleared_at: { "已删目标": "2026-12-13T12:00:00Z" }
    },
    taboos: {
      values: ["竞品"],
      cleared_at: "2026-12-13T12:00:00Z",
      updated_at: "2026-12-13T11:00:00Z"
    }
  }
}, ["今天天气怎么样"]);
if (clearedChips.join("|") !== "推进画像") throw new Error("cleared chips " + clearedChips.join("|"));
if (w.mbotProfileDimLiveValues({ value: "旧", cleared_at: "2026-12-13T12:00:00Z", updated_at: "2026-12-13T11:00:00Z" }).length !== 0) throw new Error("cleared dim live");
if (w.mbotProfileDimIsCleared({ cleared_at: "2026-12-13T10:00:00.123456789Z", updated_at: "2026-12-13T12:00:00.987654321Z" })) throw new Error("nano reconfirm");
if (w.mbotProfileDimLiveValues({ values: ["已删"], value: "已删、不该露馅", value_cleared_at: { "已删": "2026-12-13T12:00:00Z" } }).length !== 0) throw new Error("stale value fallback");
if (w.mbotProfileDimLiveValues({ values: ["给我搞竞品分析"], value_cleared_at: { "竞品分析": "2026-12-13T12:00:00Z" } }, "taboos").length !== 0) throw new Error("taboo keyword tombstone");
if (w.mbotProfileDimLiveValues({ values: ["Python"], value_cleared_at: { "Python": "2026-12-13T10:00:00Z" }, value_updated_at: { "Python": "2026-12-13T12:00:00Z" } }, "taboos").join("|") !== "Python") throw new Error("taboo resurrect");
if (w.mbotSendFailureCopy(503).indexOf("服务器") < 0) throw new Error("send failure copy");
if (w.mbotNetworkCopy(400, "DESKTOP_PROXY_MODE_LOCKED").indexOf("锁定") < 0) throw new Error("network copy");
if (!w.mbotAway(false, false) || w.mbotAway(false, true)) throw new Error("away");
if (w.mbotAway(true, true) !== true) throw new Error("hidden away");
const overviewReq = w.mbotOverviewRequest(7);
if (overviewReq.url.indexOf("/api/v1/bots/overview") < 0 || overviewReq.url.indexOf("after=7") < 0 || overviewReq.wait > 25) throw new Error("overview " + JSON.stringify(overviewReq));
if (w.mbotPreviewLine({ role: "user", text: "本人说的" }) !== "我：本人说的") throw new Error("preview line");
if (w.mbotPreviewLine({ role: "assistant", text: "机器人说的" }) !== "机器人说的") throw new Error("preview line");
if (w.mbotPreviewLine(null) !== "" || w.mbotPreviewLine({ role: "user" }) !== "") throw new Error("preview line empty");
if (w.mbotClip("一二三四五", 3) !== "一二三…") throw new Error("clip " + w.mbotClip("一二三四五", 3));
if (!w.mbotUnread(5, 4) || w.mbotUnread(4, 5) || w.mbotUnread(4, 4)) throw new Error("unread");
const editWrite = w.mbotEditEntry("bot 1", "m-9", "改过的");
if (editWrite.method !== "POST" || editWrite.url !== "/api/v1/bots/conversation" || editWrite.body.client_id !== "mbot") throw new Error("edit " + JSON.stringify(editWrite.body));
if (editWrite.body.entries[0].bot_id !== "bot 1" || editWrite.body.entries[0].id !== "m-9" || editWrite.body.entries[0].patch) throw new Error("edit entry " + JSON.stringify(editWrite.body.entries[0]));
if (editWrite.body.entries[0].data.content !== "改过的") throw new Error("edit content " + JSON.stringify(editWrite.body.entries[0].data));
const retractWrite = w.mbotRetractEntry("bot 1", "m-9");
if (retractWrite.body.entries[0].patch !== true || retractWrite.body.entries[0].data.retracted !== true) throw new Error("retract " + JSON.stringify(retractWrite.body.entries[0]));
const retractFull = w.mbotRetractEntryFull("bot 1", "m-9", "正文");
if (retractFull.body.entries[0].patch || retractFull.body.entries[0].data.retracted !== true || retractFull.body.entries[0].data.content !== "正文") throw new Error("retract full " + JSON.stringify(retractFull.body.entries[0]));
if (w.mbotCanEdit({ role: "user", id: "m-1" }) !== true) throw new Error("can edit");
if (w.mbotCanEdit({ role: "assistant", id: "m-1" }) || w.mbotCanEdit({ role: "user", id: "" }) || w.mbotCanEdit({ role: "user", id: "m-1", retracted: true }) || w.mbotCanEdit({ role: "user", id: "m-1", failed: true })) throw new Error("can edit guard");
const mention = w.mbotMentionQuery("你好 @阿", 5);
if (!mention || mention.query !== "阿" || mention.start !== 3 || mention.end !== 5) throw new Error("mention " + JSON.stringify(mention));
if (w.mbotMentionQuery("你好 ", 3) !== null) throw new Error("mention without @");
const insert = w.mbotMentionInsert("你好 @阿", 3, 5, "阿凡提");
if (insert.text !== "你好 @阿凡提 " || insert.caret !== 8) throw new Error("insert " + JSON.stringify(insert));
const candidates = w.mbotMentionCandidates("手", [{ id: "b1", name: "手机" }, { id: "b2", name: "Linux机" }]);
if (candidates.length !== 1 || candidates[0].name !== "手机" || candidates[0].id !== "b1") throw new Error("candidates " + JSON.stringify(candidates));
const allCandidates = w.mbotMentionCandidates("", [{ id: "b1", name: "手机" }, { id: "b2", name: "Linux机" }]);
if (allCandidates.length !== 3 || allCandidates[0].id !== "all" || allCandidates[0].name !== "all") throw new Error("all candidates " + JSON.stringify(allCandidates));
const lCandidates = w.mbotMentionCandidates("l", [{ id: "b1", name: "手机" }, { id: "b2", name: "Linux机" }]);
if (lCandidates.length !== 1 || lCandidates[0].id !== "b2") throw new Error("l candidates " + JSON.stringify(lCandidates));
if (w.mbotShortcut({ key: "k", ctrlKey: true }, false) !== "search") throw new Error("shortcut search");
if (w.mbotShortcut({ key: "/" }, false) !== "search") throw new Error("shortcut slash");
if (w.mbotShortcut({ key: "/" }, true) !== "") throw new Error("shortcut slash while typing");
if (w.mbotShortcut({ key: "/", ctrlKey: true }, true) !== "help") throw new Error("shortcut help");
if (w.mbotShortcut({ key: "Enter", ctrlKey: true }, true) !== "send") throw new Error("shortcut send");
if (w.mbotShortcut({ key: "ArrowDown", altKey: true }, false) !== "next") throw new Error("shortcut next");
if (w.mbotShortcut({ key: "ArrowUp", altKey: true }, false) !== "prev") throw new Error("shortcut prev");
if (w.mbotShortcut({ key: "Escape" }, false) !== "escape") throw new Error("shortcut escape");
if (w.mbotTypingTarget({ target: { tagName: "TEXTAREA" } }) !== true) throw new Error("typing target");
if (w.mbotTypingTarget({ target: { tagName: "DIV" } }) !== false) throw new Error("typing target");
if (w.mbotTaskStatusCopy("running") !== "进行中" || w.mbotTaskStatusCopy("Running") !== "进行中") throw new Error("status copy");
if (w.mbotTaskStatusCopy("succeeded") !== "已完成" || w.mbotTaskStatusCopy("canceled") !== "已取消") throw new Error("status copy");
if (w.mbotTaskStatusCopy("paused") !== "已暂停" || w.mbotTaskStatusCopy("failed") !== "失败") throw new Error("status copy");
if (w.mbotTaskStatusCopy("") !== "" || w.mbotTaskStatusCopy("mystery_state") !== "mystery_state") throw new Error("status copy fallback");
if (w.mbotShortcuts().length < 4) throw new Error("shortcut list");
const control = w.mbotDesktopControl("bot 1", true);
if (control.method !== "POST" || control.url !== "/api/v1/bots/bot%201/desktop/control" || JSON.stringify(control.body) !== '{"hold":true}') throw new Error("control " + JSON.stringify(control));
if (JSON.stringify(w.mbotDesktopControl("bot 1", false).body) !== '{"hold":false}') throw new Error("control release");
const handback = w.mbotDesktopHandback("bot 1");
if (handback.method !== "POST" || handback.url !== "/api/v1/bots/bot%201/desktop/handback" || JSON.stringify(handback.body) !== "{}") throw new Error("handback " + JSON.stringify(handback));
const runPause = w.mbotRunAction("bot 1", "run 7", "pause");
if (runPause.method !== "POST" || runPause.url !== "/api/v1/bots/bot%201/runs/run%207/pause" || JSON.stringify(runPause.body) !== '{"reason":"takeover","timeout_sec":0}') throw new Error("run pause " + JSON.stringify(runPause));
if (w.mbotRunAction("bot 1", "run 7", "resume").url.indexOf("/resume") < 0) throw new Error("run resume");
if (w.mbotRunAction("bot 1", "run 7", "cancel").url.indexOf("/cancel") < 0) throw new Error("run cancel");
const scheduleDrop = w.mbotScheduleDelete("bot 1", "cron 1");
if (scheduleDrop.method !== "DELETE" || scheduleDrop.url !== "/api/v1/bots/bot%201/schedules/cron%201") throw new Error("schedule delete " + JSON.stringify(scheduleDrop));
if (w.mbotPanelRead("bot 1", "schedules").url !== "/api/v1/bots/bot%201/schedules") throw new Error("panel schedules");
if (w.mbotPanelRead("bot 1", "runs").url !== "/api/v1/bots/bot%201/runs/active") throw new Error("panel runs");
if (w.mbotRunMedia("bot 1", "run 7", "files").url !== "/api/v1/bots/bot%201/runs/run%207/files") throw new Error("run files");
if (w.mbotRunMedia("bot 1", "run 7", "images").url !== "/api/v1/bots/bot%201/runs/run%207/images") throw new Error("run images");
const surf = w.mbotSurfacePoint({ left: 0, top: 0, width: 300, height: 200 }, 320, 180, 150, 100);
if (Math.abs(surf.x - 0.5) > 0.001 || Math.abs(surf.y - 0.5) > 0.001) throw new Error("surface point " + JSON.stringify(surf));
const edge = w.mbotSurfacePoint({ left: 0, top: 0, width: 300, height: 200 }, 320, 180, -50, 500);
if (edge.x !== 0 || edge.y !== 1) throw new Error("surface clamp " + JSON.stringify(edge));
if (w.mbotH264Button(0) !== 1 || w.mbotH264Button(2) !== 3 || w.mbotH264Button(5) !== 0) throw new Error("h264 button");
if (w.mbotH264KeyCode("MetaLeft", true) !== "ControlLeft" || w.mbotH264KeyCode("KeyA", true) !== "KeyA" || w.mbotH264KeyCode("KeyA", false) !== "KeyA") throw new Error("h264 key code");
let q = w.mbotH264Queue([], { t: "move", x: 0.1, y: 0.1 });
q = w.mbotH264Queue(q, { t: "move", x: 0.2, y: 0.2 });
if (q.length !== 1 || q[0].x !== 0.2) throw new Error("move coalesce " + JSON.stringify(q));
q = w.mbotH264Queue(q, { t: "down", b: 1 });
if (q.length !== 2) throw new Error("down kept " + JSON.stringify(q));
if (w.mbotStageStatus({}, "") !== "正在观看桌面" || w.mbotStageStatus({}, "you") !== "你在控制" || w.mbotStageStatus({}, "bot") !== "Bot 正在操作" || w.mbotStageStatus({}, "human") !== "其他人在控制") throw new Error("stage status");
if (w.mbotRunStepText({ waiting_for_user: true }) !== "等你回复" || w.mbotRunStepText({ paused: true }) !== "已暂停") throw new Error("run step hold");
if (w.mbotRunStepText({ step: "读邮箱", next_step: "写摘要" }) !== "读邮箱，接着：写摘要" || w.mbotRunStepText({}) !== "") throw new Error("run step text");
if (w.mbotRunTone("succeeded") !== "ok" || w.mbotRunTone("failed") !== "bad" || w.mbotRunTone("waiting") !== "hold" || w.mbotRunTone("running") !== "run") throw new Error("run tone");
const detailRows = w.mbotDetailRows({ desktop_type: "android_phone", desktop_mode: "isolated", computer_node_id: "node-9", created_at: "2026-12-13T06:52:00Z", description: "远程电脑上的助理" }, { desktop_state: "running" });
const detailText = detailRows.map(function (row) { return row.name + "=" + row.value; }).join("|");
if (detailText.indexOf("状态=开着") < 0 || detailText.indexOf("设备类型=手机") < 0 || detailText.indexOf("桌面模式=独立桌面") < 0 || detailText.indexOf("电脑位置=node-9") < 0 || detailText.indexOf("说明=远程电脑上的助理") < 0) throw new Error("detail rows " + detailText);
if (w.mbotDeviceTypeLabel({ desktop_type: "linux" }) !== "电脑" || w.mbotDeviceTypeLabel({}) !== "电脑") throw new Error("device label");
const beats = w.mbotBotBeats("第一段\n---\n第二段\n~~~\n---\n~~~\n---\n第三段");
if (beats.length !== 3 || beats[0] !== "第一段" || beats[1] !== "第二段\n~~~\n---\n~~~" || beats[2] !== "第三段") throw new Error("beats " + JSON.stringify(beats));
if (JSON.stringify(w.mbotBotBeats("只有一段")) !== '["只有一段"]') throw new Error("single beat");
const capped = w.mbotBotBeats("一\n---\n二\n---\n三\n---\n四\n---\n五");
if (capped.length !== 4 || capped[3] !== "四\n\n五") throw new Error("beat cap " + JSON.stringify(capped));
if (w.mbotMessageStructured("普通的一句话") !== false) throw new Error("plain is structured");
if (w.mbotMessageStructured("1. 第一件\n2. 第二件") !== true || w.mbotMessageStructured("## 标题") !== true || w.mbotMessageStructured("看 " + String.fromCharCode(96) + "code" + String.fromCharCode(96) + " 一下") !== true || w.mbotMessageStructured("**加粗**的话") !== true || w.mbotMessageStructured("~~~\n原样\n~~~") !== true) throw new Error("structured miss");
const blocks = w.mbotMarkdownBlocks("## 标题\n先说一句。\n\n1. 一件\n2. 二件\n\n---\n\n| 甲 | 乙 |\n| --- | --- |\n| 1 | 2 |\n\n~~~\n原样\n~~~\n");
const kinds = blocks.map(function (b) { return b.kind; }).join(",");
if (kinds !== "h,p,list,rule,table,pre") throw new Error("blocks " + kinds + " " + JSON.stringify(blocks));
if (blocks[0].text !== "标题" || blocks[2].items.length !== 2 || blocks[4].rows.length !== 2 || blocks[5].text !== "原样") throw new Error("block contents " + JSON.stringify(blocks));
const codeTick = String.fromCharCode(96);
const segs = w.mbotInlineSegs("看 **这个** 和 " + codeTick + "那段" + codeTick + "，[点我](https://a.b/c) 或 https://x.yz/p 直接去。");
const segTypes = segs.map(function (s) { return s.t; }).join(",");
if (segTypes !== "text,b,text,code,text,a,text,a,text") throw new Error("segs " + segTypes + " " + JSON.stringify(segs));
if (segs[1].s !== "这个" || segs[3].s !== "那段" || segs[5].s !== "点我" || segs[5].href !== "https://a.b/c" || segs[7].href !== "https://x.yz/p") throw new Error("seg contents " + JSON.stringify(segs));
if (w.mbotInlineSegs("").length !== 0) throw new Error("empty segs");
let hist = w.mbotHistoryPush([], "第一条");
hist = w.mbotHistoryPush(hist, "第二条");
hist = w.mbotHistoryPush(hist, "第一条");
if (hist[0] !== "第一条" || hist.length !== 2) throw new Error("history push " + JSON.stringify(hist));
if (w.mbotHistoryStep(hist, -1, -1) !== 0) throw new Error("history first up");
if (w.mbotHistoryStep(hist, 0, -1) !== 1) throw new Error("history older");
if (w.mbotHistoryStep(hist, 1, -1) !== 1) throw new Error("history oldest stays");
if (w.mbotHistoryStep(hist, 1, 1) !== 0) throw new Error("history newer");
if (w.mbotHistoryStep(hist, 0, 1) !== -1) throw new Error("history back to box");
if (w.mbotHistoryStep([], -1, -1) !== -1) throw new Error("empty history");
if (w.mbotChatStatus([]).tone !== "idle" || w.mbotChatStatus([]).text !== "空闲") throw new Error("idle status");
if (w.mbotChatStatus([{ run_id: "r", status: "running" }]).tone !== "working") throw new Error("working status");
if (w.mbotChatStatus([{ run_id: "r", status: "running", waiting_for_user: true }]).tone !== "waiting") throw new Error("waiting status");
if (w.mbotChatStatus([{ run_id: "", status: "waiting", commitment_id: "cmt_1", commitment_status: "waiting", commitment_wait_reason: "user_input", waiting_for_user: true }]).tone !== "waiting") throw new Error("commitment waiting status");
if (w.mbotChatStatus([{ run_id: "", status: "in_progress", commitment_id: "cmt_2", commitment_status: "in_progress" }]).tone !== "working") throw new Error("commitment working status");
if (w.mbotChatStatus([{ run_id: "r", status: "running", stale: true }]).tone !== "idle") throw new Error("stale is idle");
if (w.mbotRunStepText({ status: "in_progress", commitment_status: "in_progress", next_step: "running" }) !== "") throw new Error("placeholder next_step should be hidden");
if (w.mbotRunStepText({ status: "waiting", commitment_status: "waiting", commitment_wait_reason: "user_pause", next_step: "paused by you" }) !== "已暂停") throw new Error("user_pause step text");
if (w.mbotRunAction("b", "r", "pause", "pause").body.reason !== "pause") throw new Error("pause reason override");
if (w.mbotBotCardsPageSize !== 20) throw new Error("bot cards page size " + w.mbotBotCardsPageSize);
const manyBots = [];
for (let bi = 1; bi <= 45; bi++) {
  manyBots.push({
    id: "bot-" + bi,
    name: (bi % 2 === 0 ? "研发助手-" : "客服助手-") + bi,
    description: bi === 37 ? "跨页命中的特别备注" : ("备注-" + bi),
    llm_provider: bi === 42 ? "Anthropic" : "OpenAI"
  });
}
const bp1 = w.mbotPaginateBotCards(manyBots, "", 1);
if (bp1.items.length !== 20 || bp1.total !== 45 || bp1.page !== 1 || bp1.totalPages !== 3 || bp1.items[0].id !== "bot-1" || bp1.items[19].id !== "bot-20") {
  throw new Error("bot cards page 1 " + JSON.stringify(bp1));
}
const bp3 = w.mbotPaginateBotCards(manyBots, "", 99);
if (bp3.items.length !== 5 || bp3.page !== 3 || bp3.items[0].id !== "bot-41" || bp3.items[4].id !== "bot-45") {
  throw new Error("bot cards page clamp " + JSON.stringify(bp3));
}
const bfCross = w.mbotPaginateBotCards(manyBots, "跨页命中", 1);
if (bfCross.total !== 1 || bfCross.items.length !== 1 || bfCross.items[0].id !== "bot-37" || bfCross.totalPages !== 1) {
  throw new Error("bot cards cross-page filter " + JSON.stringify(bfCross));
}
const bfAll = w.mbotPaginateBotCards(manyBots, "研发助手", 2);
if (bfAll.total !== 22 || bfAll.totalPages !== 2 || bfAll.page !== 2 || bfAll.items.length !== 2 || bfAll.items[0].id !== "bot-42" || bfAll.items[1].id !== "bot-44") {
  throw new Error("bot cards filtered pagination " + JSON.stringify(bfAll));
}
const bfNone = w.mbotPaginateBotCards(manyBots, "不存在的关键词", 1);
if (bfNone.total !== 0 || bfNone.items.length !== 0 || bfNone.totalPages !== 1 || bfNone.page !== 1) {
  throw new Error("bot cards empty filter " + JSON.stringify(bfNone));
}
const bfType = w.mbotPaginateBotCards(manyBots, "手机设备", 1, 20, function (b) { return b.id === "bot-44" ? "手机设备" : "云端电脑"; });
if (bfType.total !== 1 || bfType.items[0].id !== "bot-44") {
  throw new Error("bot cards type label filter " + JSON.stringify(bfType));
}
const bfMulti = w.mbotPaginateBotCards(manyBots, "研发助手 anthropic", 1);
if (bfMulti.total !== 1 || bfMulti.items[0].id !== "bot-42") {
  throw new Error("bot cards multi-term filter " + JSON.stringify(bfMulti));
}
vm.runInContext([
  'var header = JSON.stringify({ key: true, codec: "avc1.42C029", seq: 7 });',
  "var headerBytes = new TextEncoder().encode(header);",
  "var annex = new Uint8Array([0, 0, 0, 1, 101]);",
  "var buf = new ArrayBuffer(8 + headerBytes.length + annex.length);",
  "var dv = new DataView(buf);",
  "dv.setUint32(0, headerBytes.length);",
  "dv.setUint32(4, annex.length);",
  "new Uint8Array(buf, 8, headerBytes.length).set(headerBytes);",
  "new Uint8Array(buf, 8 + headerBytes.length).set(annex);",
  "var msg = window.mbotH264VideoMessage(buf);",
  'if (!msg.h || msg.h.key !== true || msg.h.codec !== "avc1.42C029" || msg.h.seq !== 7) throw new Error("header " + JSON.stringify(msg.h));',
  "if (!msg.data || msg.data.length !== 5 || msg.data[3] !== 1 || msg.data[4] !== 101) throw new Error(\"annex\");"
].join("\n"), sandbox);
console.log("CHAT rows=" + rows.length + " note=" + rows[0].attachmentNote + " ask=" + rows[1].askOptions.join(",") + " takeover=" + rows[1].takeover + " poll.wait=" + poll.wait + " credentials=" + poll.credentials + " x-machine=" + (poll.headers["X-Machine-ID"] || ""));
console.log("COMPUTER socket=" + socket + " query_empty=1 input=0 direct_ignored=1");
console.log("SETTINGS modes=" + modes.join(",") + " ids=" + ids.join(",") + " said=" + said.url + " interval=" + said.intervalMs + " empty=" + w.mbotRoomsEmptyCopy() + " hidden60000=" + w.mbotShouldPoll(60000) + " hidden60001=" + w.mbotShouldPoll(60001) + " escape=" + w.mbotEscapeTarget({ roomsOpen: true, computerOpen: true }));
const harness = fs.readFileSync(process.env.MBOT_HARNESS, "utf8").split(/\r?\n\/\/ SPLIT\r?\n/);
if (harness.length !== 2) throw new Error("harness parts " + harness.length);
vm.runInContext(harness[0], sandbox, { filename: "mbot-harness-prelude.js" });
const appScripts = (process.env.MBOT_APP_SCRIPTS || process.env.MBOT_APP).split(path.delimiter).filter(Boolean);
for (const scriptFile of appScripts) {
  vm.runInContext(fs.readFileSync(scriptFile, "utf8"), sandbox, { filename: path.basename(scriptFile) });
}
vm.runInContext(harness[1], sandbox, { filename: "mbot-harness-assert.js" });
console.log("PASS");
`
	scriptPath := filepath.Join(t.TempDir(), "mbot_shipped_logic_test.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	mbotModules := []string{
		"mbot-transport.js",
		"mbot-auth.js",
		"mbot-chat.js",
		"mbot-computer.js",
		"mbot-rooms.js",
		"mbot-settings.js",
		"mbot-collab.js",
		"mbot-app.js",
	}
	var modulePaths []string
	var pageBuf strings.Builder
	for _, name := range mbotModules {
		p := filepath.Join(root, "web", "mbot", name)
		modulePaths = append(modulePaths, p)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		pageBuf.Write(raw)
		pageBuf.WriteByte('\n')
	}
	cmd := exec.Command(node, scriptPath)
	cmd.Env = append(os.Environ(),
		"MBOT_LOGIC="+logic,
		"MBOT_APP="+filepath.Join(root, "web", "mbot", "mbot-app.js"),
		"MBOT_APP_SCRIPTS="+strings.Join(modulePaths, string(os.PathListSeparator)),
		"MBOT_HARNESS="+filepath.Join(root, "internal", "httpapi", "testdata", "mbot_app_harness.js"),
	)
	out, err := cmd.CombinedOutput()
	t.Logf("realm output:\n%s", out)
	if err != nil {
		t.Fatalf("realm failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PASS") || !strings.Contains(string(out), "COMPUTER_APP ") {
		t.Fatalf("realm output: %s", out)
	}
	page := pageBuf.String()
	for _, need := range []string{
		"mbotH264VideoMessage",
		"new VideoDecoder",
		"drawImage",
		"EncodedVideoChunk",
		"mbotFrameRequest",
		"mbotFrameView",
		"mbotDesktopWake",
		"mbotDesktopHold",
		"mbotDesktopRelease",
		"mbotDesktopEmptyKind",
		"mbotDesktopUnavailableCopy",
		"mbotFramePollIntervalMs",
		"mbotDevicePoint",
		"mbotHumanRows",
		"settings-profile",
		"/api/profile",
		"thread-suggestions",
		"mbotSuggestionChipsFromProfile",
		"invalidateProfileChips",
		"profileChipSoftFail",
		"profileChipSoftFailCooldownMs",
		"appendProfileClearButton",
		"云端有画像文档，但还没有可读的维度",
		"mbotProfileDimLiveValues",
		"send-error",
		"is-process",
		"room-name",
		"login-resend",
		// 本轮新增能力的书面标记：添加/外观、设置表单、浮窗、额度提示。
		"add-bot",
		"bot-create",
		"botLookPicker",
		"bot-look-row",
		"renderModelSettings",
		"renderSearchSettings",
		"renderControlModeSettings",
		"renderIMSettings",
		"renderCapabilitySettings",
		"mbotQuotaHint",
		"quota-hint",
		"computer-scrim",
		"dataset.expanded",
		"showHandoffFrame",
		"onH264Death",
		"mbotOverviewRequest",
		"mbotEditEntry",
		"mbotRetractEntry",
		"mbotMentionQuery",
		"mbotShortcut",
		"bot-preview",
		"msg-actions",
		"room-mentions",
		"shortcuts",
		"computer-tabs",
		"panel-details",
		"panel-schedules",
		"panel-tasks",
		"panel-artifacts",
		"computer-watch",
		"computer-take",
		"computer-handback",
		"computer-expand",
		"computer-status",
		"computer-caption",
		"mbotDesktopControl",
		"mbotDesktopHandback",
		"mbotRunAction",
		"mbotScheduleDelete",
		"mbotPanelRead",
		"mbotRunMedia",
		"mbotSurfacePoint",
		"mbotH264Queue",
		"mbotH264Button",
		"mbotH264KeyCode",
		"mbotStageStatus",
		"mbotRunStepText",
		"mbotRunTone",
		"mbotDetailRows",
		"mbotDeviceTypeLabel",
		"mbotBotBeats",
		"mbotMessageStructured",
		"mbotMarkdownBlocks",
		"mbotInlineSegs",
		"mbotHistoryPush",
		"mbotHistoryStep",
		"mbotChatStatus",
		"renderChatHead",
		"renderChatStatus",
		"renderChatProcessing",
		"renderBubbleBody",
		"renderMarkdownInto",
		"chat-avatar",
		"chat-status",
		"chat-processing",
		"chat-pause",
		"bubble-card",
		"md-pre",
		"md-list",
	} {
		if !strings.Contains(page, need) {
			t.Fatalf("computer pane does not call %s", need)
		}
	}
	if strings.Contains(page, "wake: true") || strings.Contains(page, "res.data.image") || strings.Contains(page, "onmessage = function ()") {
		t.Fatal("frame poll still posts wake or drops binary frames")
	}
}

func TestMbotPreviewServer(t *testing.T) {
	if os.Getenv("MBOT_PREVIEW") == "" {
		t.Skip("preview server")
	}
	root := mbotWebRoot(t)
	t.Chdir(root)
	identity, _, _ := newMbotAuthFixture(t)
	mux := http.NewServeMux()
	registerAdminStaticRoutes(mux, "./web/mbot", "/mbot")
	mux.HandleFunc("GET /api/mbot/session", MbotSessionHandler(identity))
	server := httptest.NewServer(mux)
	defer server.Close()
	urlFile := os.Getenv("MBOT_PREVIEW_URL_FILE")
	if urlFile == "" {
		t.Fatal("MBOT_PREVIEW_URL_FILE is required")
	}
	if err := os.WriteFile(urlFile, []byte(server.URL), 0o644); err != nil {
		t.Fatal(err)
	}
	select {}
}

func TestMbotLaunchTwice(t *testing.T) {
	root := mbotWebRoot(t)
	t.Chdir(root)
	for i := 0; i < 2; i++ {
		identity, _, _ := newMbotAuthFixture(t)
		mux := http.NewServeMux()
		registerAdminStaticRoutes(mux, "./web/mbot", "/mbot")
		mux.HandleFunc("GET /api/mbot/session", MbotSessionHandler(identity))
		server := httptest.NewServer(mux)
		page := mbotGet(t, server, "/mbot")
		session, err := server.Client().Get(server.URL + "/api/mbot/session")
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		sessionBody, _ := io.ReadAll(session.Body)
		session.Body.Close()
		server.Close()
		if page.StatusCode != http.StatusOK || !strings.Contains(page.Body, "mbot-contact") {
			t.Fatalf("launch %d page status=%d", i+1, page.StatusCode)
		}
		if session.StatusCode != http.StatusUnauthorized {
			t.Fatalf("launch %d session status=%d body=%s", i+1, session.StatusCode, sessionBody)
		}
		t.Logf("launch %d GET /mbot %d contact_field=%v GET /api/mbot/session %d", i+1, page.StatusCode, strings.Contains(page.Body, "mbot-contact"), session.StatusCode)
		var payload map[string]any
		if err := json.Unmarshal(sessionBody, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["code"] != "MACHINE_UNAUTHORIZED" {
			t.Fatalf("launch %d code=%v", i+1, payload["code"])
		}
	}
}

type mbotHTTPResult struct {
	StatusCode int
	Header     http.Header
	Body       string
}

func mbotGet(t *testing.T, server *httptest.Server, path string) mbotHTTPResult {
	t.Helper()
	res, err := server.Client().Get(server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return mbotHTTPResult{StatusCode: res.StatusCode, Header: res.Header, Body: string(body)}
}

func mbotReadTree(t *testing.T, dir string) string {
	t.Helper()
	var buf strings.Builder
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		buf.Write(data)
		buf.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.String()
}
