'use strict';
// Pins the hubcenter admin HA-page localization contracts:
//   1. every sync category declared by the Go backend
//      (internal/ha adminSyncCategorySpecs) resolves through the frontend
//      category map in en/zh/mn — adding a Go category without a JS label
//      fails here instead of rendering the raw key on the 多机热备 page;
//   2. every status value the backend can emit resolves through haStatusText
//      (sync-detail statuses from buildAdminSyncDetails, quality/cluster
//      statuses from computeQuality, plus the initial "unknown");
//   3. the reported defects stay fixed: notifications / needs_seed must be
//       localized (2026-12-17 screenshot: raw "notifications" card title and
//       "NEEDS_SEED" badge on the HA sync page);
//   4. the admin HTML cache-busts its admin JS assets (?v= query), per the
//      contract documented in internal/httpapi/static.go.
//
// Run: node hubcenter/web/i18n/ha-admin-i18n.test.js
var fs = require('fs');
var path = require('path');
var vm = require('vm');

var passed = 0;
var failed = 0;
function ok(cond, msg) {
  if (cond) { passed++; console.log('  OK ' + msg); }
  else { failed++; console.log('  FAIL ' + msg); }
}

var coreSrc = fs.readFileSync(path.join(__dirname, '..', 'admin', 'assets', 'js', 'admin-core.js'), 'utf8');
var haSrc = fs.readFileSync(path.join(__dirname, '..', 'admin', 'assets', 'js', 'ha-news-admin.js'), 'utf8');
var goSrc = fs.readFileSync(path.join(__dirname, '..', '..', 'internal', 'ha', 'service.go'), 'utf8');
var html = fs.readFileSync(path.join(__dirname, '..', 'admin', 'index.html'), 'utf8');

function extractBalanced(src, startIdx) {
  var depth = 0, inStr = null, esc = false;
  for (var i = startIdx; i < src.length; i++) {
    var ch = src[i];
    if (esc) { esc = false; continue; }
    if (ch === '\\') { esc = true; continue; }
    if (inStr) { if (ch === inStr) inStr = null; continue; }
    if (ch === '"' || ch === "'" || ch === '`') { inStr = ch; continue; }
    if (ch === '{' || ch === '(') depth++;
    else if (ch === '}' || ch === ')') { depth--; if (depth === 0) return i; }
  }
  throw new Error('unbalanced block at index ' + startIdx);
}

// Collect every I18N dict definition/patch from both admin JS files.
function collectDictStatements(src) {
  var out = [];
  var re = /(const\s+I18N_EN\s*=)|(const\s+I18N_ZH\s*=)|(const\s+I18N_MN\s*=)|(Object\.assign\(I18N_(?:EN|ZH|MN)\s*,)/g;
  var m;
  while ((m = re.exec(src)) !== null) {
    var braceStart = src.indexOf('{', m.index + m[0].length - 1);
    var end = extractBalanced(src, braceStart);
    var semi = src.indexOf(';', end);
    if (semi < 0) semi = end;
    out.push(src.slice(m.index, semi + 1));
    re.lastIndex = semi + 1;
  }
  return out.join('\n');
}

function extractFn(src, name) {
  var idx = src.indexOf('function ' + name);
  if (idx < 0) throw new Error('function ' + name + ' not found');
  var braceStart = src.indexOf('{', idx);
  var end = extractBalanced(src, braceStart);
  return src.slice(idx, end + 1);
}

// Backend category keys, read live from adminSyncCategorySpecs() so a newly
// added Go category is required to have a frontend label.
function backendCategoryKeys() {
  var marker = 'func adminSyncCategorySpecs()';
  var start = goSrc.indexOf(marker);
  if (start < 0) throw new Error('adminSyncCategorySpecs not found in service.go');
  var braceStart = goSrc.indexOf('{', start);
  var body = goSrc.slice(braceStart + 1, extractBalanced(goSrc, braceStart));
  var keys = [];
  var re = /\{Key:\s*"([a-z_]+)"/g;
  var m;
  while ((m = re.exec(body)) !== null) keys.push(m[1]);
  if (!keys.length) throw new Error('no category keys parsed from adminSyncCategorySpecs');
  return keys;
}

// Statuses the HA admin UI feeds through haStatusText:
// - sync detail: healthy / syncing / error / needs_seed / idle (+ peer synced / pending)
//   (buildAdminSyncDetails, internal/ha/service.go)
// - quality & cluster: healthy / degraded / isolated (computeQuality)
// - initial peer state: unknown (PeerRuntimeState defaults)
var backendStatuses = ['healthy', 'syncing', 'error', 'needs_seed', 'idle', 'synced', 'pending', 'degraded', 'isolated', 'unknown'];

var trLine = coreSrc.split('\n').find(function (l) { return l.indexOf('const tr=') >= 0; });
if (!trLine) throw new Error('const tr= not found in admin-core.js');

var sandboxCode = [
  collectDictStatements(coreSrc) + '\n' + collectDictStatements(haSrc),
  'const I18N={en:I18N_EN,zh:I18N_ZH,mn:I18N_MN};',
  "let currentLang='en';",
  trLine,
  extractFn(coreSrc, 'haStatusText'),
  extractFn(haSrc, 'haSyncCategoryText'),
  'this.api={tr,haStatusText,haSyncCategoryText,setLang:function(l){currentLang=l;}};'
].join('\n');

var ctx = {};
vm.createContext(ctx);
vm.runInContext(sandboxCode, ctx, { filename: 'ha-admin-i18n-extracted.js' });
var api = ctx.api;

var langs = ['en', 'zh', 'mn'];
var categories = backendCategoryKeys();

console.log('=== HA admin i18n (categories read live from internal/ha/service.go) ===');

langs.forEach(function (lang) {
  api.setLang(lang);
  categories.forEach(function (key) {
    var label = api.haSyncCategoryText(key);
    ok(label !== key, lang + ' category "' + key + '" -> ' + label);
    ok(label !== api.tr('haSyncCategoryUnknown'), lang + ' category "' + key + '" does not fall through to Unknown');
  });
  backendStatuses.forEach(function (st) {
    ok(api.haStatusText(st) !== st, lang + ' status "' + st + '" -> ' + api.haStatusText(st));
  });
});

// Reported-defect pins (2026-12-17 多机热备 screenshot).
api.setLang('zh');
ok(api.haSyncCategoryText('notifications') === '通知管理', 'zh notifications card title is 通知管理');
ok(api.haStatusText('needs_seed') === '待初始同步', 'zh needs_seed badge is 待初始同步');
ok(api.haStatusText('isolated') === '失联', 'zh isolated badge is 失联');
ok(api.haStatusText('unknown') === '未知', 'zh unknown badge is 未知');
api.setLang('en');
ok(api.haSyncCategoryText('notifications') === 'Notifications', 'en notifications card title is Notifications');
ok(api.haStatusText('needs_seed') === 'Needs Seed', 'en needs_seed badge is Needs Seed');

// Heartbeat enabled indicator must not pair 已启用 with 成功/失败 again
// (haEnabled / disabled, not hubRuntimeFetchOk / hubRuntimeFetchFail).
ok(haSrc.indexOf("tr('hubRuntimeFetchOk') : tr('hubRuntimeFetchFail')") < 0, 'heartbeat enabled indicator no longer uses fetch ok/fail labels');
ok(haSrc.indexOf("alert('No endpoint URL')") < 0, 'MCP validate guard alert is localized (mcpEndpointMissing)');

// The duplicated subtitle (label rendered as both title and item-meta) that
// made the card read 消息发布/消息发布 must stay gone.
ok(haSrc.indexOf("item-meta\">' + escapeHtml(syncLabel)") < 0, 'HA sync card head renders the category label once');

// Cache-busting contract from internal/httpapi/static.go: the HTML pins a
// ?v= version on each admin JS asset.
ok(html.indexOf('admin-core.js?v=') >= 0, 'index.html cache-busts admin-core.js');
ok(html.indexOf('ha-news-admin.js?v=') >= 0, 'index.html cache-busts ha-news-admin.js');

console.log('');
console.log(passed + ' passed, ' + failed + ' failed');
if (failed > 0) process.exit(1);
console.log('ha-admin-i18n.test.js ok');
