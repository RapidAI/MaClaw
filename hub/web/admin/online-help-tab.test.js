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
      hidden: false,
      style: {},
      className: '',
      attributes: {},
      setAttribute: function(key, value) { this.attributes[key] = String(value); }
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

function makeMock(scope) {
  var calls = [];
  var groups = { model_service_groups: [{ id: 'ops-pro', name: 'Ops' }] };
  var view = scope === 'tenant'
    ? { enabled: true, knowledge_detached: false }
    : {
      enabled: false,
      description: '',
      avatar_data_url: '',
      service_group_id: 'system-free',
      git_url: 'https://github.com/RapidAI/MaClaw.git',
      git_branch: 'main',
      doc_git_url: 'https://github.com/rapidai/maclaw-doc',
      doc_git_branch: 'main',
      git_token_set: false,
      doc_git_token_set: false,
      maclawsrv_ready: true,
      tools_ready: true,
      mirror_ready: false,
      sync_pending: false,
      last_error: ''
    };
  var knowledge = { items: [], knowledge_detached: false };
  var timers = [];
  var nowMs = 0;
  var toasts = [];
  var syncResult = { ok: true };
  var mock = {
    currentLang: 'en',
    document: createDOM(),
    console: console,
    JSON: JSON,
    Promise: Promise,
    Number: Number,
    String: String,
    Date: { now: function() { return nowMs; } },
    setTimeout: function(fn) { var t = { fn: fn, fired: false }; timers.push(t); return t; },
    clearTimeout: function(t) { if (t) t.fired = true; },
    encodeURIComponent: encodeURIComponent,
    escapeHtml: function(str) { return String(str || ''); },
    showToast: function(message, kind) { toasts.push({ message: message, kind: kind }); },
    adminProfile: function() { return { scope: scope }; },
    AdminTabRegistry: { registerTab: function() {}, onLanguageChange: function() {} },
    api: function(url, opts) {
      var call = { url: url, opts: opts || {} };
      calls.push(call);
      if (url === '/api/admin/online-help' && (!opts || !opts.method || opts.method === 'GET')) return Promise.resolve(view);
      if (url === '/api/admin/online-help' && opts && opts.method === 'PUT') {
        var body = JSON.parse(opts.body);
        view = Object.assign({}, view, body, {
          git_token_set: !!body.git_token || view.git_token_set === true,
          doc_git_token_set: !!body.doc_git_token || view.doc_git_token_set === true
        });
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help/service-groups' && (!opts || !opts.method || opts.method === 'GET')) return Promise.resolve(groups);
      if (String(url).indexOf('/api/admin/llm/services') === 0) return Promise.resolve(groups);
      if (url === '/api/admin/online-help/knowledge' && (!opts || !opts.method || opts.method === 'GET')) return Promise.resolve(knowledge);
      if (url === '/api/admin/online-help/knowledge' && opts && opts.method === 'POST') {
        knowledge = Object.assign({}, knowledge, { items: [{ id: 'k-new', title: 'Note', kind: 'text' }], knowledge_detached: false });
        return Promise.resolve({ source_id: 'k-new', kind: 'text' });
      }
      if (url === '/api/admin/online-help/enable') {
        view = Object.assign({}, view, { enabled: true });
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help/disable') {
        view = Object.assign({}, view, { enabled: false });
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help/sync' && opts && opts.method === 'POST') return Promise.resolve(syncResult);
      return Promise.resolve({});
    }
  };
  mock.window = mock;
  return {
    mock: mock,
    calls: calls,
    view: function() { return view; },
    setView: function(next) { view = next; },
    setKnowledge: function(next) { knowledge = next; },
    setSyncResult: function(next) { syncResult = next; },
    timers: timers,
    toasts: toasts,
    fireTimers: function() {
      timers.filter(function(t) { return !t.fired; }).forEach(function(t) { t.fired = true; t.fn(); });
    }
  };
}

async function testGlobalMode() {
  var state = makeMock('global');
  var mock = state.mock;
  var ctx = loadTab(mock);
  await ctx.loadOnlineHelpTab();
  await flush();

  var calls = state.calls;
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help' && (!c.opts.method || c.opts.method === 'GET'); }), 'Global page loads shared settings');
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help/service-groups'; }), 'Global page loads tenant service groups');
  assert(!calls.some(function(c) { return c.url === '/api/admin/online-help/knowledge'; }), 'Global page does not load tenant knowledge');

  var panel = mock.document.getElementById('tab-onlinehelp');
  assert(panel.attributes['data-scope'] === 'global', 'Global page marks the tab scope');
  assert(mock.document.getElementById('onlineHelpRuntime').hidden === false, 'Global page shows runtime controls');
  assert(mock.document.getElementById('onlineHelpConfigCard').hidden === false, 'Global page shows configuration');
  assert(mock.document.getElementById('onlineHelpSourceFields').hidden === false, 'Global page shows shared source and docs fields');
  assert(mock.document.getElementById('onlineHelpKnowledgeCard').hidden === true, 'Global page hides tenant knowledge');
  assert(mock.document.getElementById('onlineHelpSync').hidden === false, 'Global page shows sync now');

  assert(mock.document.getElementById('onlineHelpGitURL').value === 'https://github.com/RapidAI/MaClaw.git', 'Default source repository URL is painted');
  assert(mock.document.getElementById('onlineHelpGitBranch').value === 'main', 'Default source branch is painted');
  assert(mock.document.getElementById('onlineHelpDocGitURL').value === 'https://github.com/rapidai/maclaw-doc', 'Default docs repository URL is painted');
  assert(mock.document.getElementById('onlineHelpDocGitBranch').value === 'main', 'Default docs branch is painted');
  assertIncludes(mock.document.getElementById('onlineHelpServiceGroup').innerHTML, 'value="ops-pro"', 'Global page offers tenant service groups');
  assertIncludes(mock.document.getElementById('onlineHelpGitTokenState').textContent, 'Public repositories clone without one', 'Token hint explains public repositories');

  mock.document.getElementById('onlineHelpDescription').value = 'shared helper';
  mock.document.getElementById('onlineHelpServiceGroup').value = 'ops-pro';
  mock.document.getElementById('onlineHelpGitURL').value = 'https://example.com/help.git';
  mock.document.getElementById('onlineHelpGitBranch').value = 'release';
  mock.document.getElementById('onlineHelpGitToken').value = 'secret-token';
  mock.document.getElementById('onlineHelpDocGitURL').value = 'https://example.com/docs.git';
  mock.document.getElementById('onlineHelpDocGitBranch').value = 'docs-main';
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var put = calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(!!put, 'Global save posts the online help settings');
  var body = put ? JSON.parse(put.opts.body) : {};
  assert(body.description === 'shared helper', 'Save sends the shared description');
  assert(body.service_group_id === 'ops-pro', 'Save sends the selected service group');
  assert(body.git_url === 'https://example.com/help.git', 'Save sends the source repository');
  assert(body.git_branch === 'release', 'Save sends the source branch');
  assert(body.doc_git_url === 'https://example.com/docs.git', 'Save sends the documentation repository');
  assert(body.doc_git_branch === 'docs-main', 'Save sends the documentation branch');
  assert(body.git_token === 'secret-token', 'Save sends a new git token');
  assert(mock.document.getElementById('onlineHelpGitToken').value === '', 'Save clears the token input');
  assertIncludes(mock.document.getElementById('onlineHelpGitTokenState').textContent, 'A token is saved', 'Saved token state updates');

  state.toasts.length = 0;
  state.setSyncResult({ ok: false, last_error: 'git fetch failed' });
  ctx.syncOnlineHelp();
  await flush();
  await flush();
  await flush();
  var post = calls.filter(function(c) { return c.url === '/api/admin/online-help/sync'; }).pop();
  assert(!!post, 'Sync now posts the shared sync route');
  assert(state.toasts.length === 1 && state.toasts[0].kind === 'error' && state.toasts[0].message === 'git fetch failed', 'Failed sync reports the mirror error');

  state.toasts.length = 0;
  state.setSyncResult({ ok: true, sync_pending: true });
  state.setView(Object.assign({}, state.view(), { enabled: true, sync_pending: true, mirror_ready: false }));
  ctx.syncOnlineHelp();
  await flush();
  await flush();
  await flush();
  var syncBtn = mock.document.getElementById('onlineHelpSync');
  assert(state.toasts.some(function(t) { return t.kind === 'success' && t.message.indexOf('background') >= 0; }), 'Running sync reports a background fetch');
  assert(syncBtn.disabled === true && syncBtn.className.indexOf('is-busy') >= 0, 'Sync button stays busy while polling');
  state.setView(Object.assign({}, state.view(), { sync_pending: false, mirror_ready: true }));
  state.setSyncResult({ ok: true });
  state.fireTimers();
  await flush();
  await flush();
  assert(syncBtn.disabled === false && syncBtn.className.indexOf('is-busy') < 0, 'Sync button re-enables after the fetch settles');

  var avatarInput = mock.document.getElementById('onlineHelpAvatarFile');
  state.toasts.length = 0;
  avatarInput.files = [{ type: 'image/gif', size: 10 }];
  ctx.changeOnlineHelpAvatar();
  assert(state.toasts.length === 1 && state.toasts[0].kind === 'error', 'A non png/jpeg/webp avatar is rejected');
  mock.FileReader = function() {
    var reader = this;
    this.readAsDataURL = function() {
      reader.result = 'data:image/png;base64,NEW';
      reader.onload();
    };
  };
  avatarInput.files = [{ type: 'image/webp', size: 2048 }];
  ctx.changeOnlineHelpAvatar();
  mock.document.getElementById('onlineHelpDescription').value = 'draft description';
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var lastPut = calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(lastPut && JSON.parse(lastPut.opts.body).avatar_data_url === 'data:image/png;base64,NEW', 'Picked avatar is sent on save');
  assert(!Object.prototype.hasOwnProperty.call(JSON.parse(lastPut.opts.body), 'git_token'), 'Empty token is omitted so the saved token is kept');
}

async function testTenantMode() {
  var state = makeMock('tenant');
  var mock = state.mock;
  state.setKnowledge({ items: [{ id: 'k1', title: 'Tenant note', kind: 'text' }], knowledge_detached: true });
  var ctx = loadTab(mock);
  await ctx.loadOnlineHelpTab();
  await flush();

  var calls = state.calls;
  assert(!calls.some(function(c) { return c.url === '/api/admin/online-help' || c.url.indexOf('/api/admin/online-help?') === 0; }), 'Tenant page does not load global settings');
  assert(!calls.some(function(c) { return c.url.indexOf('/api/admin/online-help/service-groups') === 0; }), 'Tenant page does not load global service groups');
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help/knowledge'; }), 'Tenant page loads its knowledge library');
  assert(mock.document.getElementById('onlineHelpKnowledgeCard').hidden === false, 'Tenant page shows knowledge');
  assert(mock.document.getElementById('onlineHelpRuntime').hidden === true, 'Tenant page hides global runtime controls');
  assert(mock.document.getElementById('onlineHelpConfigCard').hidden === true, 'Tenant page hides global configuration');
  assert(mock.document.getElementById('onlineHelpSync').hidden === true, 'Tenant page hides shared sync');
  assertIncludes(mock.document.getElementById('onlineHelpKnowledgeList').innerHTML, 'Tenant note', 'Tenant knowledge list renders its own items');
  assertIncludes(mock.document.getElementById('onlineHelpKnowledgeNotice').textContent, 'Upload it again', 'Detached knowledge notice shows for the tenant');

  mock.document.getElementById('onlineHelpKnowledgeText').value = 'tenant answer';
  ctx.addOnlineHelpText();
  await flush();
  await flush();
  var post = calls.filter(function(c) { return c.url === '/api/admin/online-help/knowledge' && c.opts.method === 'POST'; }).pop();
  assert(!!post, 'Tenant page posts knowledge to its own library');
  assert(mock.document.getElementById('onlineHelpKnowledgeNotice').textContent === '', 'Successful knowledge upload clears the notice');
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help/knowledge' && (!c.opts.method || c.opts.method === 'GET'); }), 'Knowledge list reloads after upload');
}

function testStaticHTML() {
  var page = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
  assert(page.indexOf('data-tab="onlinehelp"') >= 0, 'There is an online help tab');
  assert(page.indexOf('data-tab="helpsource"') < 0, 'The separate help source tab is gone');
  assert(page.indexOf('id="tab-helpsource"') < 0, 'The separate help source panel is gone');
  assert(page.indexOf('help-source-tab.js') < 0, 'The help source module is no longer loaded');
  assert(page.indexOf('id="helpSourceGitURL"') < 0, 'The old help source repository field is gone');
  assert(page.indexOf('id="helpSourceServers"') < 0, 'The MaClawSrv server list is not on the global page');
  assert(page.indexOf('id="onlineHelpGitURL"') >= 0, 'The global online help tab owns the source repository field');
  assert(page.indexOf('id="onlineHelpDocGitURL"') >= 0, 'The global online help tab owns the documentation repository field');
  assert(page.indexOf('id="onlineHelpKnowledgeText"') >= 0, 'The tenant knowledge text field remains');
  assert(page.indexOf('id="onlineHelpKnowledgeText" type="text"') < 0, 'Knowledge text is multiline');
  assert(page.indexOf('id="onlineHelpAvatarFile" type="file"') >= 0, 'The avatar is a file picker');
  assert(page.indexOf('id="onlineHelpSync"') >= 0, 'The shared sync button is in the online help tab');
  var admin = fs.readFileSync(path.join(__dirname, 'admin.js'), 'utf8');
  assertNotIncludes(admin, 'helpsource: true', 'Administration tab scope no longer declares helpsource');
  assertNotIncludes(admin, 'onlinehelp: true', 'Online help is available in both global and tenant scopes');
}

async function main() {
  await testGlobalMode();
  await testTenantMode();
  testStaticHTML();
  console.log('\n=== Results ===');
  console.log('Passed:', passed);
  console.log('Failed:', failed);
  if (failed > 0) process.exitCode = 1;
}

main().catch(function(err) {
  console.error('Test runner error:', err);
  process.exitCode = 1;
});
