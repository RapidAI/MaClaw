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
    ? {
      enabled: true,
      display_name: 'MaClaw Help',
      description: '',
      avatar_data_url: '',
      service_group_id: 'system-free',
      knowledge_detached: false,
      maclawsrv_ready: true,
      tools_ready: false,
      mirror_ready: false,
      sync_pending: false,
      last_error: ''
    }
    : {
      enabled: false,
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
  var failFlags = {};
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
      if (url === '/api/admin/online-help' && (!opts || !opts.method || opts.method === 'GET')) {
        if (failFlags.settingsGet) return Promise.reject(new Error('settings load failed'));
        return Promise.resolve(view);
      }
      if (url === '/api/admin/online-help' && opts && opts.method === 'PUT') {
        var body = JSON.parse(opts.body);
        view = Object.assign({}, view, body, {
          git_token_set: !!body.git_token || view.git_token_set === true,
          doc_git_token_set: !!body.doc_git_token || view.doc_git_token_set === true
        });
        return Promise.resolve(view);
      }
      if (String(url).indexOf('/api/admin/llm/services') === 0) {
        if (failFlags.groups) return Promise.reject(new Error('service groups failed'));
        return Promise.resolve(groups);
      }
      if (url === '/api/admin/online-help/knowledge' && (!opts || !opts.method || opts.method === 'GET')) {
        if (failFlags.knowledgeGet) return Promise.reject(new Error('knowledge list failed'));
        return Promise.resolve(knowledge);
      }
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
    setFail: function(name, on) { if (on) failFlags[name] = true; else delete failFlags[name]; },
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
  assert(!calls.some(function(c) { return c.url === '/api/admin/online-help/service-groups'; }), 'Global page no longer loads service groups for a removed selector');
  assert(!calls.some(function(c) { return c.url === '/api/admin/online-help/knowledge'; }), 'Global page does not load tenant knowledge');

  var panel = mock.document.getElementById('tab-onlinehelp');
  assert(panel.attributes['data-scope'] === 'global', 'Global page marks the tab scope');
  assert(mock.document.getElementById('onlineHelpRuntime').hidden === false, 'Global page shows runtime controls');
  assert(mock.document.getElementById('onlineHelpConfigCard').hidden === false, 'Global page shows configuration');
  assert(mock.document.getElementById('onlineHelpIdentityFields').hidden === true, 'Global page hides the tenant identity fields');
  assert(mock.document.getElementById('onlineHelpSourceFields').hidden === false, 'Global page shows shared source and docs fields');
  assert(mock.document.getElementById('onlineHelpKnowledgeCard').hidden === true, 'Global page hides tenant knowledge');
  assert(mock.document.getElementById('onlineHelpSync').hidden === false, 'Global page shows sync now');

  assert(mock.document.getElementById('onlineHelpGitURL').value === 'https://github.com/RapidAI/MaClaw.git', 'Default source repository URL is painted');
  assert(mock.document.getElementById('onlineHelpGitBranch').value === 'main', 'Default source branch is painted');
  assert(mock.document.getElementById('onlineHelpDocGitURL').value === 'https://github.com/rapidai/maclaw-doc', 'Default docs repository URL is painted');
  assert(mock.document.getElementById('onlineHelpDocGitBranch').value === 'main', 'Default docs branch is painted');
  assertIncludes(mock.document.getElementById('onlineHelpGitTokenState').textContent, 'Public repositories clone without one', 'Token hint explains public repositories');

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
  assert(!Object.prototype.hasOwnProperty.call(body, 'description'), 'Global save no longer sends a description');
  assert(!Object.prototype.hasOwnProperty.call(body, 'service_group_id'), 'Global save no longer sends a service group');
  assert(!Object.prototype.hasOwnProperty.call(body, 'display_name'), 'Global save no longer sends a name');
  assert(!Object.prototype.hasOwnProperty.call(body, 'avatar_data_url'), 'Global save no longer sends an avatar');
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
}

async function testTenantMode() {
  var state = makeMock('tenant');
  var mock = state.mock;
  state.setKnowledge({ items: [{ id: 'k1', title: 'Tenant note', kind: 'text' }], knowledge_detached: true });
  var ctx = loadTab(mock);
  await ctx.loadOnlineHelpTab();
  await flush();

  var calls = state.calls;
  // The tenant page personalizes its own employee: it loads the tenant
  // settings (same admin endpoint, tenant scope) and its knowledge library,
  // and the service groups come from the tenant LLM registry endpoint.
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help' && (!c.opts.method || c.opts.method === 'GET'); }), 'Tenant page loads its own settings');
  assert(!calls.some(function(c) { return c.url.indexOf('/api/admin/online-help/service-groups') === 0; }), 'Tenant page does not load global service groups');
  assert(calls.some(function(c) { return String(c.url).indexOf('/api/admin/llm/services') === 0; }), 'Tenant page loads service groups from the tenant LLM endpoint');
  assert(calls.some(function(c) { return c.url === '/api/admin/online-help/knowledge'; }), 'Tenant page loads its knowledge library');
  assert(mock.document.getElementById('onlineHelpKnowledgeCard').hidden === false, 'Tenant page shows knowledge');
  assert(mock.document.getElementById('onlineHelpRuntime').hidden === true, 'Tenant page hides global runtime controls');
  assert(mock.document.getElementById('onlineHelpConfigCard').hidden === false, 'Tenant page shows its configuration card');
  assert(mock.document.getElementById('onlineHelpIdentityFields').hidden === false, 'Tenant page shows the identity fields');
  assert(mock.document.getElementById('onlineHelpSourceFields').hidden === true, 'Tenant page hides shared repository fields');
  assert(mock.document.getElementById('onlineHelpSync').hidden === true, 'Tenant page hides shared sync');
  assertIncludes(mock.document.getElementById('onlineHelpKnowledgeList').innerHTML, 'Tenant note', 'Tenant knowledge list renders its own items');
  assertIncludes(mock.document.getElementById('onlineHelpKnowledgeNotice').textContent, 'Upload it again', 'Detached knowledge notice shows for the tenant');
  assertIncludes(mock.document.getElementById('onlineHelpServiceGroup').innerHTML, 'value="ops-pro"', 'Tenant service group dropdown offers its own groups');

  // The public name paints from the stored view.
  assert(mock.document.getElementById('onlineHelpName').value === 'MaClaw Help', 'The default name is painted');
  state.setView(Object.assign({}, state.view(), { display_name: '客服小帮手' }));
  ctx.loadOnlineHelpTab();
  await flush();
  assert(mock.document.getElementById('onlineHelpName').value === '客服小帮手', 'A customized name is painted');

  mock.document.getElementById('onlineHelpName').value = '技术支持助手';
  mock.document.getElementById('onlineHelpDescription').value = 'tenant identity';
  mock.document.getElementById('onlineHelpServiceGroup').value = 'ops-pro';
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var put = calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(!!put, 'Tenant save posts its settings');
  var body = put ? JSON.parse(put.opts.body) : {};
  assert(body.display_name === '技术支持助手', 'Save sends the customized name');
  assert(body.description === 'tenant identity', 'Save sends the description');
  assert(body.service_group_id === 'ops-pro', 'Save sends the selected service group');
  assert(!Object.prototype.hasOwnProperty.call(body, 'git_url'), 'Tenant save does not send the shared source repository');
  assert(!Object.prototype.hasOwnProperty.call(body, 'doc_git_url'), 'Tenant save does not send the shared docs repository');
  assert(state.view().display_name === '技术支持助手', 'Save response repaints the saved name');

  // An emptied name field resets the public name on the server.
  mock.document.getElementById('onlineHelpName').value = '';
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var resetPut = calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(resetPut && JSON.parse(resetPut.opts.body).display_name === '', 'An emptied name field sends an explicit reset');

  // The avatar lives on the tenant page now.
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
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var lastPut = calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(lastPut && JSON.parse(lastPut.opts.body).avatar_data_url === 'data:image/png;base64,NEW', 'Picked avatar is sent on save');
  assert(state.view().avatar_data_url === 'data:image/png;base64,NEW', 'Saved avatar repaints the preview source');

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
  assert(page.indexOf('id="onlineHelpIdentityFields"') >= 0, 'The tenant identity fields have their own scope block');
  assert(page.indexOf('id="onlineHelpName"') >= 0, 'The digital employee name field exists');
  assert(page.indexOf('id="onlineHelpKnowledgeText"') >= 0, 'The tenant knowledge text field remains');
  assert(page.indexOf('id="onlineHelpKnowledgeText" type="text"') < 0, 'Knowledge text is multiline');
  assert(page.indexOf('id="onlineHelpAvatarFile" type="file"') >= 0, 'The avatar is a file picker');
  assert(page.indexOf('id="onlineHelpSync"') >= 0, 'The shared sync button is in the online help tab');
  var admin = fs.readFileSync(path.join(__dirname, 'admin.js'), 'utf8');
  assertNotIncludes(admin, 'helpsource: true', 'Administration tab scope no longer declares helpsource');
  assertNotIncludes(admin, 'onlinehelp: true', 'Online help is available in both global and tenant scopes');
}

async function testSyncButtonFollowsPendingOnly() {
  // The global view defaults to enabled:false; the switch does not gate
  // the shared-mirror sync, so the button stays usable while off.
  var state = makeMock('global');
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  var syncBtn = state.mock.document.getElementById('onlineHelpSync');
  assert(syncBtn.disabled === false, 'Sync stays usable while the feature switch is off');
  state.setView(Object.assign({}, state.view(), { enabled: true, sync_pending: true }));
  await ctx.loadOnlineHelpTab();
  await flush();
  assert(syncBtn.disabled === true, 'Sync is blocked only while a fetch is in flight');
}

async function testReadyFalseGate() {
  // A MaClawSrv probe failure degrades the settings GET to 200 with a
  // message: the identity form must still paint and stay editable.
  var state = makeMock('tenant');
  state.setView(Object.assign({}, state.view(), {
    maclawsrv_ready: false, message: 'MaClawSrv is not connected.', display_name: '客服助手'
  }));
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  var mock = state.mock;
  assert(mock.document.getElementById('onlineHelpEnabled').disabled === true, 'Not-ready gate disables the enable switch');
  assertIncludes(mock.document.getElementById('onlineHelpGateMessage').textContent, 'MaClawSrv is not connected.', 'Not-ready gate shows the server message');
  assert(mock.document.getElementById('onlineHelpName').value === '客服助手', 'Identity form still paints while not ready');
  assert(mock.document.getElementById('onlineHelpConfigCard').hidden === false, 'Configuration card stays visible while not ready');
}

async function testKnowledgeFailureIsolated() {
  var state = makeMock('tenant');
  state.setKnowledge({ items: [{ id: 'k1', title: 'Tenant note', kind: 'text' }], knowledge_detached: false });
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  assertIncludes(state.mock.document.getElementById('onlineHelpKnowledgeList').innerHTML, 'Tenant note', 'Knowledge list renders before the failure');
  state.setFail('knowledgeGet', true);
  state.setView(Object.assign({}, state.view(), { display_name: '刷新后的名字' }));
  state.toasts.length = 0;
  await ctx.loadOnlineHelpTab();
  await flush();
  assert(state.mock.document.getElementById('onlineHelpName').value === '刷新后的名字', 'Identity form still paints when the knowledge list fails');
  assertIncludes(state.mock.document.getElementById('onlineHelpKnowledgeList').innerHTML, 'Tenant note', 'A failed refresh keeps the last good knowledge list');
  assert(state.toasts.some(function(t) { return t.kind === 'error'; }), 'Knowledge failure still surfaces an error toast');
}

async function testAvatarClearAndSizeLimit() {
  var state = makeMock('tenant');
  state.setView(Object.assign({}, state.view(), { avatar_data_url: 'data:image/png;base64,OLD' }));
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  var mock = state.mock;
  var avatarInput = mock.document.getElementById('onlineHelpAvatarFile');
  state.toasts.length = 0;
  avatarInput.files = [{ type: 'image/png', size: 1024 * 1024 + 1 }];
  ctx.changeOnlineHelpAvatar();
  assert(state.toasts.length === 1 && state.toasts[0].kind === 'error', 'An avatar over 1 MB is rejected');
  assert(avatarInput.value === '', 'A rejected avatar resets the file input');
  mock.FileReader = function() {
    var reader = this;
    this.readAsDataURL = function() { reader.result = 'data:image/png;base64,NEW'; reader.onload(); };
  };
  avatarInput.files = [{ type: 'image/png', size: 2048 }];
  ctx.changeOnlineHelpAvatar();
  ctx.clearOnlineHelpAvatar();
  ctx.saveOnlineHelp();
  await flush();
  await flush();
  var put = state.calls.filter(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }).pop();
  assert(put && JSON.parse(put.opts.body).avatar_data_url === '', 'Clearing the avatar sends an explicit removal on save');
}

async function testTenantSyncSkipsPut() {
  var state = makeMock('tenant');
  state.setView(Object.assign({}, state.view(), { enabled: true }));
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  state.setSyncResult({ ok: true });
  ctx.syncOnlineHelp();
  await flush();
  await flush();
  await flush();
  assert(!state.calls.some(function(c) { return c.url === '/api/admin/online-help' && c.opts.method === 'PUT'; }), 'Tenant sync does not pre-save settings');
  assert(state.calls.some(function(c) { return c.url === '/api/admin/online-help/sync' && c.opts.method === 'POST'; }), 'Tenant sync posts the sync route directly');
}

async function testServiceGroupsFallback() {
  var state = makeMock('tenant');
  state.setFail('groups', true);
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  assertIncludes(state.mock.document.getElementById('onlineHelpServiceGroup').innerHTML, 'value="system-free"', 'A failed service-group load falls back to the free group');
  assert(state.toasts.length === 0, 'The service-group fallback is silent');
}

async function testGlobalScopeGuards() {
  var state = makeMock('global');
  var ctx = loadTab(state.mock);
  await ctx.loadOnlineHelpTab();
  await flush();
  state.calls.length = 0;
  ctx.addOnlineHelpText();
  ctx.uploadOnlineHelpFile();
  ctx.deleteOnlineHelpKnowledge('k1');
  ctx.changeOnlineHelpAvatar();
  ctx.clearOnlineHelpAvatar();
  await flush();
  assert(!state.calls.some(function(c) { return String(c.url).indexOf('/knowledge') >= 0; }), 'Global scope never touches the knowledge endpoints');
  assert(state.calls.length === 0, 'Global scope guards keep tenant-only handlers inert');
}

async function main() {
  await testGlobalMode();
  await testTenantMode();
  await testSyncButtonFollowsPendingOnly();
  await testReadyFalseGate();
  await testKnowledgeFailureIsolated();
  await testAvatarClearAndSizeLimit();
  await testTenantSyncSkipsPut();
  await testServiceGroupsFallback();
  await testGlobalScopeGuards();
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
