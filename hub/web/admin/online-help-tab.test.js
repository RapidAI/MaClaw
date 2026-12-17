/*
 * Online help admin tab tests.
 * Run with: node hub/web/admin/online-help-tab.test.js
 */
'use strict';

const vm = require('vm');
const fs = require('fs');
const path = require('path');

let passed = 0;
let failed = 0;

function assert(condition, message) {
  if (condition) passed++;
  else {
    failed++;
    console.error('  FAIL:', message);
  }
}

function assertIncludes(str, substr, message) {
  if (typeof str === 'string' && str.includes(substr)) passed++;
  else {
    failed++;
    console.error('  FAIL:', message, '| missing:', JSON.stringify(substr));
  }
}

function assertNotIncludes(str, substr, message) {
  if (typeof str === 'string' && !str.includes(substr)) passed++;
  else {
    failed++;
    console.error('  FAIL:', message, '| should not include:', JSON.stringify(substr));
  }
}

function createDOM() {
  var elements = {};
  function makeElement(id) {
    return {
      id: id,
      textContent: '',
      value: '',
      checked: false,
      disabled: false,
      innerHTML: '',
      files: null,
      style: {},
      className: ''
    };
  }
  return {
    elements: elements,
    activeElement: null,
    getElementById: function(id) {
      if (!elements[id]) elements[id] = makeElement(id);
      return elements[id];
    }
  };
}

function loadTab(mockGlobal) {
  var code = fs.readFileSync(path.join(__dirname, 'online-help-tab.js'), 'utf8');
  var script = new vm.Script(code, { filename: 'online-help-tab.js' });
  script.runInContext(vm.createContext(mockGlobal));
  return mockGlobal;
}

function flush() {
  return new Promise(function(resolve) { setImmediate(resolve); });
}

async function main() {
  var calls = [];
  var view = {
    enabled: false,
    maclawsrv_ready: false,
    tools_ready: false,
    mirror_ready: false,
    message: 'MaClawSrv is offline',
    service_group_id: '',
    description: '',
    avatar_data_url: 'data:image/png;base64,SAVED',
    git_url: 'https://github.com/nicedoc/maclaw',
    git_branch: 'main',
    git_token_set: false
  };
  var groups = { model_service_groups: [{ id: 'ops-pro', name: 'Ops' }] };
  var failPut = false;
  var syncResult = { ok: true };
  // Manual timers: the sync poll schedules real timeouts in the module; the
  // test fires them explicitly so no 4s wall clock is involved.
  var timers = [];
  var nowMs = 0;
  function fireTimers() {
    var due = timers.filter(function(t) { return !t.fired; });
    due.forEach(function(t) { t.fired = true; t.fn(); });
  }
  var mock = {
    currentLang: 'en',
    document: createDOM(),
    console: console,
    JSON: JSON,
    Promise: Promise,
    Number: Number,
    String: String,
    Date: { now: function() { return nowMs; } },
    setTimeout: function(fn, ms) { var t = { fn: fn, fired: false }; timers.push(t); return t; },
    clearTimeout: function(t) { if (t) t.fired = true; },
    encodeURIComponent: encodeURIComponent,
    escapeHtml: function(str) { return String(str || ''); },
    setOutput: function() {},
    showToast: function() {},
    AdminTabRegistry: { registerTab: function() {}, onLanguageChange: function() {} },
    api: function(url, opts) {
      var call = { url: url, opts: opts || {} };
      calls.push(call);
      if (url === '/api/admin/online-help' && (!opts || !opts.method || opts.method === 'GET')) return Promise.resolve(view);
      if (String(url).indexOf('/api/admin/llm/services') === 0) return Promise.resolve(groups);
      if (url === '/api/admin/online-help/knowledge' && (!opts || !opts.method || opts.method === 'GET')) return Promise.resolve({ items: [] });
      if (url === '/api/admin/online-help/knowledge' && opts && opts.method === 'POST') {
        view.knowledge_detached = false;
        return Promise.resolve({ source_id: 'src-1', kind: 'text' });
      }
      if (url === '/api/admin/online-help' && opts && opts.method === 'PUT') {
        if (failPut) return Promise.reject(new Error('help llm service group was not applied'));
        view = Object.assign({}, view, JSON.parse(opts.body));
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help/enable') {
        view = Object.assign({}, view, { enabled: true });
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help/sync' && opts && opts.method === 'POST') return Promise.resolve(syncResult);
      return Promise.resolve({});
    }
  };
  mock.window = mock;
  var ctx = loadTab(mock);
  await ctx.loadOnlineHelpTab();
  await flush();

  var box = mock.document.getElementById('onlineHelpEnabled');
  var gate = mock.document.getElementById('onlineHelpGateMessage');
  var select = mock.document.getElementById('onlineHelpServiceGroup');
  assert(box.disabled === true, 'Enable switch is unusable while MaClawSrv is not ready');
  assert(gate.textContent === 'MaClawSrv is offline', 'Gate shows the server message while not ready');
  assertIncludes(select.innerHTML, 'value="system-free"', 'system-free stays in the service-group select when the services list omits it');
  assertIncludes(select.innerHTML, 'value="ops-pro"', 'A real service group from the services list is offered');
  assertNotIncludes(JSON.stringify(calls), 'reset-vouchers', 'The page does not recharge system-free');
  assertNotIncludes(JSON.stringify(calls), '/api/admin/llm/system-free', 'The page does not manage the system-free group itself');

  var callsBeforeToggle = calls.length;
  ctx.toggleOnlineHelp();
  await flush();
  assert(calls.length === callsBeforeToggle, 'A disabled switch does not call enable');

  view.maclawsrv_ready = true;
  view.tools_ready = false;
  view.message = 'should stay hidden once the server is ready';
  await ctx.loadOnlineHelpTab();
  await flush();
  assert(box.disabled === false, 'Enable is allowed once MaClawSrv is ready even if tools are not');
  assert(gate.textContent === '', 'Ready state clears the gate message');
  assertIncludes(mock.document.getElementById('onlineHelpStatus').textContent, 'Help tools are not ready.', 'tools_ready stays status text and is not a second gate');

  box.checked = true;
  ctx.toggleOnlineHelp();
  await flush();
  var enableCall = calls.filter(function(call) { return call.url === '/api/admin/online-help/enable'; }).pop();
  assert(!!enableCall, 'Ready switch posts enable');

  select.value = 'ops-pro';
  ctx.saveOnlineHelp();
  await flush();
  var put = calls.filter(function(call) { return call.url === '/api/admin/online-help' && call.opts.method === 'PUT'; }).pop();
  assert(!!put, 'Save posts the online help settings');
  var body = put ? JSON.parse(put.opts.body) : {};
  assert(body.service_group_id === 'ops-pro', 'Save sends the selected service_group_id');
  assert(body.avatar_data_url === 'data:image/png;base64,SAVED', 'An untouched form resends the saved avatar');
  assert(!Object.prototype.hasOwnProperty.call(body, 'git_url'), 'Save does not send a repository');
  assert(!Object.prototype.hasOwnProperty.call(body, 'git_token'), 'Save does not send a git token');
  assert(mock.document.getElementById('onlineHelpSharedRevision').textContent.indexOf('global administrator') >= 0, 'The tenant page shows the shared revision as read-only');

  view.service_group_id = 'system-free';
  select.value = 'ops-pro';
  mock.document.getElementById('onlineHelpDescription').value = 'draft description';
  failPut = true;
  ctx.saveOnlineHelp();
  await flush();
  assert(select.value === 'system-free', 'A failed save reloads the stored service group');
  assert(mock.document.getElementById('onlineHelpDescription').value === 'draft description', 'A failed save keeps the unsaved description');

  view.knowledge_detached = true;
  view.last_sync_at = '2026-12-02T08:00:00Z';
  view.last_success_revision = 'abcdef1234567890ffff';
  view.last_error = 'git fetch failed';
  await ctx.loadOnlineHelpTab();
  await flush();
  assertIncludes(mock.document.getElementById('onlineHelpKnowledgeNotice').textContent, 'Upload it again', 'A replaced help user tells the admin to upload knowledge again');
  var status = mock.document.getElementById('onlineHelpStatus').textContent;
  assertIncludes(status, '2026-12-02T08:00:00Z', 'Status shows the last sync time');
  assertIncludes(status, 'abcdef123456', 'Status shows a short revision');
  assertNotIncludes(status, 'abcdef1234567890ffff', 'Status does not show the full revision');
  assertIncludes(status, 'git fetch failed', 'Status shows the last sync error');
  assertIncludes(mock.document.getElementById('onlineHelpSharedRevision').textContent, 'abcdef123456', 'The shared revision line shows the short source revision');

  mock.document.getElementById('onlineHelpDescription').value = 'draft description';
  select.value = 'ops-pro';
  mock.document.getElementById('onlineHelpKnowledgeText').value = 'how to open a task';
  ctx.addOnlineHelpText();
  await flush();
  assert(mock.document.getElementById('onlineHelpKnowledgeNotice').textContent === '', 'A successful upload clears the re-upload notice');
  assert(mock.document.getElementById('onlineHelpDescription').value === 'draft description', 'Adding knowledge keeps an unsaved description');
  assert(select.value === 'ops-pro', 'Adding knowledge keeps an unsaved service group');
  var knowledgePost = calls.filter(function(call) { return call.url === '/api/admin/online-help/knowledge' && call.opts && call.opts.method === 'POST'; }).pop();
  assert(!!knowledgePost, 'Add text posts the knowledge note');

  var toasts = [];
  mock.showToast = function(message, kind) { toasts.push({ message: message, kind: kind }); };
  function settingsGets() {
    return calls.filter(function(call) {
      return call.url === '/api/admin/online-help' && (!call.opts || !call.opts.method || call.opts.method === 'GET');
    }).length;
  }
  syncResult = { ok: false, last_error: 'git fetch failed' };
  var getsBeforeFailedSync = settingsGets();
  ctx.syncOnlineHelp();
  await flush();
  assert(toasts.length === 1 && toasts[0].kind === 'error' && toasts[0].message === 'git fetch failed', 'A finished sync that failed reports the mirror error');
  assert(settingsGets() === getsBeforeFailedSync + 1, 'A failed sync still reloads the status line');

  toasts = [];
  syncResult = { ok: true, last_error: 'help llm service group was not applied' };
  ctx.syncOnlineHelp();
  await flush();
  assert(toasts.length === 1 && toasts[0].kind === 'success' && toasts[0].message === 'Sync requested.', 'A finished sync stays a success when only the service-group sentence remains');

  // A sync MaClawSrv is still running reports accepted and keeps the button
  // busy (spinner class) while the poll refreshes the status line; the
  // settled fetch toasts the published state and releases the button.
  toasts = [];
  syncResult = { ok: true, sync_pending: true };
  view.sync_pending = true;
  view.mirror_ready = false;
  view.last_error = '';
  ctx.syncOnlineHelp();
  await flush();
  await flush();
  assert(toasts.length === 1 && toasts[0].kind === 'success' && toasts[0].message.indexOf('background') >= 0, 'A running sync reports the background fetch instead of a failure');
  assertIncludes(mock.document.getElementById('onlineHelpStatus').textContent, 'Mirror fetch is running.', 'An in-flight fetch names itself in the status line');
  var syncBtn = mock.document.getElementById('onlineHelpSync');
  assert(syncBtn.disabled === true && syncBtn.className.indexOf('is-busy') >= 0, 'The sync button stays busy while the fetch runs');
  view.sync_pending = false;
  view.mirror_ready = true;
  fireTimers();
  await flush();
  await flush();
  assert(toasts.some(function(t) { return t.kind === 'success' && t.message.indexOf('published') >= 0; }), 'A settled fetch toasts the published state');
  assert(syncBtn.disabled === false && syncBtn.className.indexOf('is-busy') < 0, 'The sync button is usable again after the fetch settles');

  toasts = [];
  mock.document.getElementById('onlineHelpKnowledgeText').value = '   ';
  var knowledgePosts = function() {
    return calls.filter(function(call) {
      return call.url === '/api/admin/online-help/knowledge' && call.opts && call.opts.method === 'POST';
    }).length;
  };
  var postsBeforeBlank = knowledgePosts();
  ctx.addOnlineHelpText();
  await flush();
  assert(knowledgePosts() === postsBeforeBlank, 'Blank knowledge text is not posted');
  assert(toasts.length === 1 && toasts[0].kind === 'error' && toasts[0].message === 'Text is required.', 'Blank knowledge text is reported locally');

  // Avatar file picker: type and size rejections, a valid pick, and clearing.
  var avatarInput = mock.document.getElementById('onlineHelpAvatarFile');
  var putBodies = function() {
    return calls.filter(function(call) { return call.url === '/api/admin/online-help' && call.opts && call.opts.method === 'PUT'; })
      .map(function(call) { return JSON.parse(call.opts.body); });
  };
  toasts = [];
  avatarInput.files = [{ type: 'image/gif', size: 10 }];
  ctx.changeOnlineHelpAvatar();
  assert(toasts.length === 1 && toasts[0].kind === 'error', 'A non png/jpeg/webp avatar is rejected');

  toasts = [];
  avatarInput.files = [{ type: 'image/png', size: 1024 * 1024 + 1 }];
  ctx.changeOnlineHelpAvatar();
  assert(toasts.length === 1 && toasts[0].kind === 'error' && toasts[0].message.indexOf('1 MB') >= 0, 'An oversized avatar is rejected before reading');

  mock.FileReader = function() {
    var reader = this;
    this.readAsDataURL = function() {
      reader.result = 'data:image/png;base64,NEW';
      reader.onload();
    };
  };
  avatarInput.files = [{ type: 'image/webp', size: 2048 }];
  ctx.changeOnlineHelpAvatar();
  var preview = mock.document.getElementById('onlineHelpAvatarPreview');
  assert(preview.hidden === false && preview.innerHTML.indexOf('data:image/png;base64,NEW') >= 0, 'A picked avatar previews immediately');
  var savedDescription = mock.document.getElementById('onlineHelpDescription');
  savedDescription.value = 'draft description';
  var countBefore = putBodies().length;
  ctx.saveOnlineHelp();
  await flush();
  var bodies = putBodies();
  assert(bodies.length === countBefore + 1, 'The avatar save posts the settings');
  assert(bodies[bodies.length - 1].avatar_data_url === 'data:image/png;base64,NEW', 'The picked avatar is sent on save');
  assert(preview.innerHTML.indexOf('data:image/png;base64,NEW') >= 0, 'The saved avatar stays in the preview');

  ctx.clearOnlineHelpAvatar();
  assert(preview.hidden === true && preview.innerHTML === '', 'Clearing the avatar empties the preview');
  ctx.saveOnlineHelp();
  await flush();
  bodies = putBodies();
  assert(bodies[bodies.length - 1].avatar_data_url === '', 'Clearing the avatar saves an empty value');
  assert(savedDescription.value === 'draft description', 'An avatar-only save keeps the unsaved description');

  var page = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
  assert(page.indexOf('<textarea id="onlineHelpKnowledgeText"') >= 0, 'Knowledge text is a multiline field');
  assert(page.indexOf('id="onlineHelpKnowledgeText" type="text"') < 0, 'Knowledge text is not a single-line input');
  assert(page.indexOf('id="onlineHelpAvatarFile" type="file"') >= 0, 'The avatar is a file picker, not a pasted URL');
  assert(page.indexOf('id="onlineHelpAvatar" type="text"') < 0, 'The avatar data URL text input is gone');
  assert(page.indexOf('id="onlineHelpGitURL"') < 0, 'The tenant page has no source repository field');
  assert(page.indexOf('id="onlineHelpSync"') < 0, 'The tenant page has no sync button');
  assert(page.indexOf('id="onlineHelpSharedRevision"') >= 0, 'The tenant page shows the shared revision');
  assert(page.indexOf('id="helpSourceGitURL"') >= 0, 'The global page owns the source repository');
  assert(page.indexOf('id="helpSourceSync"') >= 0, 'The global page can sync now');

  console.log('\n=== Results ===');
  console.log('Passed:', passed);
  console.log('Failed:', failed);
  if (failed > 0) process.exitCode = 1;
}

main().catch(function(err) {
  console.error('Test runner error:', err);
  process.exitCode = 1;
});
