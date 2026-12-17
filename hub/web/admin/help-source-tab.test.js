/*
 * Shared help-source tab.
 * Run with: node hub/web/admin/help-source-tab.test.js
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

function createDOM() {
  var elements = {};
  return {
    getElementById: function(id) {
      if (!elements[id]) elements[id] = { id: id, textContent: '', value: '', innerHTML: '' };
      return elements[id];
    }
  };
}

async function main() {
  var calls = [];
  var view = {
    git_url: 'https://github.com/RapidAI/MaClaw.git',
    git_branch: 'main',
    doc_git_url: 'https://github.com/rapidai/maclaw-doc',
    doc_git_branch: 'main',
    git_token_set: false,
    servers: [{ base_url: 'https://srv.example', mirror_ready: true, last_success_revision: 'abcdef1234567890', doc_mirror_ready: true, doc_last_success_revision: '1234567890abcdef' }]
  };
  var registered = null;
  var mock = {
    currentLang: 'en',
    document: createDOM(),
    console: console,
    JSON: JSON,
    Promise: Promise,
    String: String,
    escapeHtml: function(str) { return String(str || ''); },
    showToast: function() {},
    adminGlobalOnlyTabs: { center: true, console: true },
    AdminTabRegistry: {
      registerTab: function(tab) { registered = tab; },
      onLanguageChange: function() {}
    },
    api: function(url, opts) {
      calls.push({ url: url, opts: opts || {} });
      if (url === '/api/admin/help-source' && opts && opts.method === 'PUT') {
        view = Object.assign({}, view, JSON.parse(opts.body), { git_token_set: true });
        return Promise.resolve(view);
      }
      if (url === '/api/admin/help-source/sync') return Promise.resolve({ servers: view.servers });
      return Promise.resolve(view);
    }
  };
  mock.window = mock;
  var code = fs.readFileSync(path.join(__dirname, 'help-source-tab.js'), 'utf8');
  vm.runInContext(code, vm.createContext(mock));
  await mock.loadHelpSource();
  await new Promise(function(resolve) { setImmediate(resolve); });

  assert(registered && registered.id === 'helpsource', 'The tab registers as helpsource');
  assert(mock.adminGlobalOnlyTabs.helpsource === true, 'The tab is global-admin only');
  assert(mock.document.getElementById('helpSourceServers').innerHTML.indexOf('abcdef123456') >= 0, 'A server row shows the short source revision');
  assert(mock.document.getElementById('helpSourceGitTokenState').textContent.indexOf('Public repositories clone without one.') >= 0, 'An empty token names the public-repository path');

  mock.document.getElementById('helpSourceGitURL').value = 'https://example.com/help.git';
  mock.document.getElementById('helpSourceGitToken').value = '';
  await mock.saveHelpSource();
  var put = calls.filter(function(call) { return call.url === '/api/admin/help-source' && call.opts.method === 'PUT'; }).pop();
  var body = JSON.parse(put.opts.body);
  assert(body.git_url === 'https://example.com/help.git', 'Save posts the source repository');
  assert(!Object.prototype.hasOwnProperty.call(body, 'git_token'), 'Save omits an empty token');

  mock.document.getElementById('helpSourceGitURL').value = 'https://example.com/typed.git';
  await mock.syncHelpSource();
  var syncPuts = calls.filter(function(call) { return call.url === '/api/admin/help-source' && call.opts.method === 'PUT'; });
  var syncPut = JSON.parse(syncPuts[syncPuts.length - 1].opts.body);
  assert(syncPut.git_url === 'https://example.com/typed.git', 'Sync now saves the repository on screen before fetching');
  var sync = calls.filter(function(call) { return call.url === '/api/admin/help-source/sync' && call.opts.method === 'POST'; }).pop();
  assert(!!sync, 'Sync now posts the shared sync route');
  var tail = calls.slice(-3);
  assert(tail[0].opts.method === 'PUT' && tail[1].url === '/api/admin/help-source/sync' && !tail[2].opts.method, 'Sync saves, fetches, then reloads');

  var timers = [];
  var toasts = [];
  mock.setTimeout = function(fn) { timers.push(fn); return timers.length; };
  mock.clearTimeout = function() {};
  mock.Date = Date;
  mock.showToast = function(message, kind) { toasts.push({ message: message, kind: kind }); };
  view.servers = [{ base_url: 'https://srv.example', sync_pending: true }];
  await mock.loadHelpSource();
  assert(mock.document.getElementById('helpSourceSync').disabled === true, 'Sync stays disabled while a server is still fetching');
  assert(mock.document.getElementById('helpSourceServers').innerHTML.indexOf('syncing') >= 0, 'A pending server says it is syncing');
  assert(timers.length === 1, 'A pending sync schedules one refresh');
  view.servers = [{ base_url: 'https://srv.example', sync_pending: false, mirror_ready: true, last_success_revision: 'deadbeef12345678' }];
  timers[0]();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert(mock.document.getElementById('helpSourceServers').innerHTML.indexOf('deadbeef1234') >= 0, 'The poll paints the revision when the fetch settles');
  assert(mock.document.getElementById('helpSourceSync').disabled !== true, 'Sync is enabled again after the fetch settles');
  assert(toasts.some(function(t) { return t.kind === 'success'; }), 'A settled publish tells the operator');

  toasts.length = 0;
  view.servers = [
    { base_url: 'https://srv.example', sync_pending: true },
    { base_url: 'https://other.example', sync_pending: false, last_error: 'old failure' }
  ];
  await mock.loadHelpSource();
  view.servers = [
    { base_url: 'https://srv.example', sync_pending: false, mirror_ready: true, last_success_revision: 'cafebabe12345678' },
    { base_url: 'https://other.example', sync_pending: false, last_error: 'old failure' }
  ];
  timers[timers.length - 1]();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert(toasts.some(function(t) { return t.kind === 'success'; }), 'A finished server reports success');
  assert(!toasts.some(function(t) { return t.message === 'old failure'; }), 'Another server\u2019s old error is not this sync');

  toasts.length = 0;
  var gets = 0;
  var realApi = mock.api;
  mock.api = function(url, opts) {
    if (url === '/api/admin/help-source' && !(opts && opts.method)) {
      gets += 1;
      if (gets === 2) return Promise.reject(new Error('offline'));
    }
    return realApi(url, opts);
  };
  view.servers = [{ base_url: 'https://srv.example', sync_pending: true }];
  var scheduled = timers.length;
  await mock.loadHelpSource();
  timers[timers.length - 1]();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert(!toasts.some(function(t) { return t.message === 'offline'; }), 'A failed refresh does not toast on every poll');
  assert(timers.length > scheduled + 1, 'A failed refresh keeps polling');
  mock.api = realApi;
  view.servers = [{ base_url: 'https://srv.example', sync_pending: true }];
  await mock.loadHelpSource();
  var watchStarted = Date.now();
  Date.now = function() { return watchStarted + 46 * 60 * 1000; };
  toasts.length = 0;
  timers[timers.length - 1]();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert(mock.document.getElementById('helpSourceSync').disabled !== true, 'Sync is usable again after the status watch ends');
  assert(toasts.some(function(t) { return t.kind === 'info' && String(t.message).indexOf('still running') >= 0; }), 'A clone that outlasts the watch says it is still running');
  Date.now = function() { return watchStarted; };
  view.servers = [{ base_url: 'https://srv.example', sync_pending: true }];
  await mock.loadHelpSource();
  var beforeCap = timers.length;
  mock.api = function(url, opts) {
    if (url === '/api/admin/help-source' && !(opts && opts.method)) return Promise.reject(new Error('offline'));
    return realApi(url, opts);
  };
  Date.now = function() { return watchStarted + 46 * 60 * 1000; };
  timers[timers.length - 1]();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert(timers.length === beforeCap, 'A failed refresh after the watch ends does not keep polling');
  assert(mock.document.getElementById('helpSourceSync').disabled !== true, 'Sync is usable when the last status read fails');
  mock.api = realApi;
  Date.now = function() { return watchStarted; };

  view.servers = [];
  await mock.loadHelpSource();
  assert(mock.document.getElementById('helpSourceSync').disabled !== true, 'An empty server list enables Sync');
  assert(mock.document.getElementById('helpSourceServers').textContent.indexOf('No MaClawSrv') >= 0, 'An empty server list says there is no connection');

  console.log('\n=== Results ===');
  console.log('Passed:', passed);
  console.log('Failed:', failed);
  if (failed > 0) process.exitCode = 1;
}

main().catch(function(err) {
  console.error(err);
  process.exitCode = 1;
});
