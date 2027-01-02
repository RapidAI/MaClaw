/*
 * Desktop tab VNC viewer tests.
 * Run with: node hub/web/admin/desktop-tab.test.js
 */
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

let passed = 0;
let failed = 0;

function assert(condition, message) {
  if (condition) passed += 1;
  else {
    failed += 1;
    console.error('  FAIL:', message);
  }
}

function assertEqual(actual, expected, message) {
  if (actual === expected) passed += 1;
  else {
    failed += 1;
    console.error('  FAIL:', message, '| got:', JSON.stringify(actual), 'want:', JSON.stringify(expected));
  }
}

function assertIncludes(haystack, needle, message) {
  if (String(haystack || '').indexOf(needle) !== -1) passed += 1;
  else {
    failed += 1;
    console.error('  FAIL:', message, '| missing:', JSON.stringify(needle));
  }
}

async function flush() {
  for (let i = 0; i < 40; i += 1) {
    await new Promise(function (resolve) { setImmediate(resolve); });
  }
}

const HANDOFF = '/api/v1/desktop-handoff/abc123/vnc.html?autoconnect=1&path=api%2Fv1%2Fdesktop-handoff%2Fabc123%2Fwebsockify';

function createHarness(options) {
  const opts = options || {};
  const elements = Object.create(null);
  const created = [];
  const calls = [];
  const toasts = [];
  const keyHandlers = [];

  function classList(el) {
    const set = [];
    return {
      add: function (name) { if (set.indexOf(name) === -1) set.push(name); },
      remove: function (name) {
        const at = set.indexOf(name);
        if (at >= 0) set.splice(at, 1);
      },
      contains: function (name) { return set.indexOf(name) !== -1; },
      values: set
    };
  }

  function registerIds(html, parent) {
    const re = /id="([^"]+)"/g;
    let match;
    while ((match = re.exec(String(html || '')))) {
      if (!elements[match[1]]) {
        elements[match[1]] = createElement('div');
        elements[match[1]].parentElement = parent;
      }
    }
  }

  function createElement(tag, id) {
    const el = {
      tagName: String(tag || 'div').toUpperCase(),
      id: id || '',
      dataset: {},
      style: { cssText: '' },
      classList: classList(),
      className: '',
      value: '',
      disabled: false,
      hidden: false,
      href: '',
      src: '',
      textContent: '',
      parentElement: null,
      attrs: {},
      listeners: {},
      childNodes: [],
      options: [],
      selectedIndex: -1,
      contains: function (node) {
        for (let cur = node; cur; cur = cur.parentElement) {
          if (cur === this) return true;
        }
        return false;
      },
      setAttribute: function (name, value) { this.attrs[name] = String(value); },
      getAttribute: function (name) {
        return Object.prototype.hasOwnProperty.call(this.attrs, name) ? this.attrs[name] : null;
      },
      removeAttribute: function (name) { delete this.attrs[name]; },
      addEventListener: function (type, fn) {
        (this.listeners[type] || (this.listeners[type] = [])).push(fn);
      },
      appendChild: function (child) {
        this.childNodes.push(child);
        child.parentElement = this;
        if (child.id) elements[child.id] = child;
        return child;
      },
      querySelectorAll: function (selector) {
        this._queries = this._queries || {};
        if (this._queries[selector]) return this._queries[selector];
        const name = /^\[([A-Za-z0-9_-]+)\]$/.exec(String(selector || ''));
        if (!name) return [];
        const attr = name[1];
        // A rendered button carries every attribute it was written with, so
        // a test can read the extra ones the way a browser would.
        const re = new RegExp('<button[^>]*\\b' + attr + '="([^"]*)"[^>]*>', 'g');
        const html = this._html || '';
        const out = [];
        let match;
        while ((match = re.exec(html))) {
          const button = createElement('button');
          const attrs = /([A-Za-z-]+)="([^"]*)"/g;
          let one;
          while ((one = attrs.exec(match[0]))) button.setAttribute(one[1], one[2]);
          out.push(button);
        }
        this._queries[selector] = out;
        return out;
      },
      focus: function () { document.activeElement = el; }
    };
    Object.defineProperty(el, 'innerHTML', {
      configurable: true,
      get: function () { return this._html || ''; },
      set: function (html) {
        this._html = String(html || '');
        this._queries = {};
        this.childNodes = [];
        registerIds(this._html, this);
      }
    });
    created.push(el);
    return el;
  }

  elements['botDesktopHost'] = createElement('div', 'botDesktopHost');
  elements['botDesktopHost'].dataset = {};

  const document = {
    readyState: 'complete',
    activeElement: null,
    body: createElement('body', 'body'),
    createElement: function (tag) { return createElement(tag); },
    getElementById: function (id) { return elements[id] || null; },
    addEventListener: function (type, fn) {
      if (type === 'keydown') keyHandlers.push(fn);
    },
    removeEventListener: function (type, fn) {
      if (type !== 'keydown') return;
      const at = keyHandlers.indexOf(fn);
      if (at >= 0) keyHandlers.splice(at, 1);
    }
  };
  elements.body = document.body;

  let releaseView = null;
  const viewGate = opts.holdView
    ? new Promise(function (resolve) { releaseView = resolve; })
    : Promise.resolve();

  function api(url, request) {
    calls.push({ path: url, body: request && request.body, method: request && request.method });
    if (url === '/api/admin/desktop-services') {
      return Promise.resolve({
        servers: opts.servers || [{ id: 's1', name: 'dockerd-a', base_url: 'http://docker-host:18081', token_set: true, image: 'maclaw-gui:1', memory: '2500m', cpus: '1.5', shm_size: '512m' }],
        assignments: opts.assignments || [{ id: 'a1', scope: 'global', target_id: '', server_id: 's1' }],
        users: opts.viewUsers === undefined
          ? [{ id: 'u_alice', label: 'alice@example.com' }, { id: 'u_bob', label: 'bob@example.com' }]
          : opts.viewUsers,
        desktops: opts.desktops
      });
    }
    if (url.indexOf('/api/admin/desktop-services/') === 0 && request && request.method === 'PATCH') {
      return Promise.resolve({ updated: url.slice('/api/admin/desktop-services/'.length) });
    }
    if (url === '/api/admin/bots/nodes') {
      if (!opts.nodes) return Promise.reject(new Error('edge disabled'));
      return Promise.resolve({ nodes: opts.nodes });
    }
    if (url === '/api/admin/bots/nodes/codes' && request && request.method === 'POST') {
      return Promise.resolve({ code: opts.issuedCode || 'F3FEC6CA7765B5FB' });
    }
    if (url.indexOf('/api/admin/bots/nodes/') === 0 && url.slice(-5) === '/code' && request && request.method === 'POST') {
      return Promise.resolve({ code: opts.rotatedCode || 'AABBCCDD11223344' });
    }
    if (url.indexOf('/api/admin/desktop-services/') === 0 && url.slice(-6) === '/probe' && request && request.method === 'POST') {
      if (opts.probeError) return Promise.reject(new Error(opts.probeError));
      return Promise.resolve(opts.probe || {
        server_id: 's1',
        name: 'dockerd-a',
        reachable: true,
        detail: '',
        version: 'v9',
        published_base: 'http://published.example',
        publish_intranet: false,
        origin_kind: 'node',
        origin_dialable: true,
        effective_origin: 'http://desktopd.n1.node.invalid',
        picture_ready: true,
        reason: 'ok'
      });
    }
    if (url.indexOf('/api/admin/bots/nodes/') === 0 && (url.slice(-6) === '/share' || url.slice(-9) === '/settings') && request && request.method === 'POST') {
      if (opts.nodeSettingsWarning) {
        // The Hub warns when the scope change cannot reach a computer list:
        // the node has no desktop service record.
        return Promise.resolve({
          updated: 'n1',
          warning_code: 'NODE_WITHOUT_DESKTOP',
          warning: 'node without a desktop service record'
        });
      }
      if (opts.nodeSrvWarning) {
        // The Hub warns when a node srv stops being the service node.
        return Promise.resolve({
          updated: 'n1',
          srv_warning_code: 'NODE_SRV_STOPPED',
          srv_warning: 'the node srv is no longer the service node'
        });
      }
      return Promise.resolve({ updated: 'n1' });
    }
    if (url.indexOf('/api/admin/bots/nodes/') === 0 && request && request.method === 'DELETE') {
      return Promise.resolve({ deleted: true });
    }
    if (url === '/api/admin/desktop-services/desktops' || url === '/api/admin/desktop-services/desktops/stop') {
      if (opts.runError) return Promise.reject(new Error(opts.runError));
      return Promise.resolve({ user_id: 'u_alice', status: url.slice(-5) === '/stop' ? 'stopped' : 'running', server_name: 'dockerd-a' });
    }
    if (url.indexOf('/api/admin/desktop-services/') === 0 && url.slice(-13) === '/capabilities') {
      if (opts.capabilityError) return Promise.reject(new Error(opts.capabilityError));
      return Promise.resolve(opts.capability || {
        server_id: 's1',
        live: true,
        capabilities: {
          docker: { ok: true, version: '29.1.3', arch: 'amd64' },
          desktop_types: [
            { type: 'linux', supported: true },
            { type: 'android_phone', supported: false, reason: '\u4e3b\u673a\u6ca1\u6709 binderfs\uff08/dev/binderfs\uff09\uff0c\u5b89\u5353\u5bb9\u5668\u8d77\u4e0d\u6765' }
          ],
          images: [
            { name: 'maclaw-gui:2', present: true, state: 'present' },
            { name: 'maclaw-redroid:12', present: false, state: 'missing' }
          ],
          adb: { available: true, version: '1.0.41' },
          binder: { available: false, detail: '\u4e3b\u673a\u6ca1\u6709 binderfs\uff08/dev/binderfs\uff09\uff0c\u5b89\u5353\u5bb9\u5668\u8d77\u4e0d\u6765' },
          isolation: { enabled: true },
          at: '2026-12-07T08:00:00Z'
        }
      });
    }
    if (url.indexOf('/api/admin/desktop-services/') === 0 && url.slice(-7) === '/repair' && request && request.method === 'POST') {
      if (opts.repairError) return Promise.reject(new Error(opts.repairError));
      return Promise.resolve({ ok: true, target: JSON.parse(request.body || '{}').target });
    }
    if (url === '/api/admin/desktop-services/desktops/view') {
      if (opts.viewError) return Promise.reject(new Error(opts.viewError));
      return viewGate.then(function () { return { novnc_url: opts.novncURL === undefined ? HANDOFF : opts.novncURL }; });
    }
    return Promise.reject(new Error('unexpected ' + url));
  }

  const context = vm.createContext({
    console: console,
    setTimeout: setTimeout,
    clearTimeout: clearTimeout,
    Promise: Promise,
    URL: URL,
    document: document
  });
  context.window = context;
  context.currentLang = 'zh';
  context.api = api;
  context.showToast = function (msg, kind) { toasts.push({ msg: msg, kind: kind }); };
  function harnessOrgChoices() {
    return {
      ready: true,
      departments: [{ id: 'dept-finance', label: 'Finance' }],
      users: [{ id: 'u_alice', label: 'Alice' }, { id: 'u_stranger', label: 'Stranger' }]
    };
  }
  context.botOrgChoices = harnessOrgChoices;
  context.AdminTabRegistry = { onLanguageChange: function () {} };

  if (opts.loadBotTab) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, 'bot-tab.js'), 'utf8'), context, { filename: 'bot-tab.js' });
    // The harness owns the org directory, so its stub replaces the one the
    // module installs.
    context.botOrgChoices = harnessOrgChoices;
  }

  vm.runInContext(fs.readFileSync(path.join(__dirname, 'desktop-tab.js'), 'utf8'), context, { filename: 'desktop-tab.js' });

  function fire(el, type, event) {
    (el.listeners[type] || []).forEach(function (fn) { fn(event || {}); });
  }

  function pressKey(key, extra) {
    const event = Object.assign({ key: key }, extra || {});
    keyHandlers.slice().forEach(function (fn) { fn(event); });
  }

  function frames() {
    return created.filter(function (el) { return el.tagName === 'IFRAME'; });
  }

  function overlay() { return elements.desktopVncOverlay || null; }

  function pickUser(id) {
    const select = elements.desktopUser;
    select.value = id || 'user:u_alice';
    select.selectedIndex = 1;
    select.options = [{ textContent: '请选择' }, { textContent: 'Alice' }];
    fire(select, 'change');
  }

  return {
    context: context,
    elements: elements,
    calls: calls,
    toasts: toasts,
    created: created,
    mount: function () { context.mountBotDesktop(); },
    load: function () { return context.loadBotDesktop(); },
    fire: fire,
    pressKey: pressKey,
    frames: frames,
    overlay: overlay,
    pickUser: pickUser,
    releaseView: function (value) { releaseView(value); }
  };
}

async function testRelayHintShowsWhenTheDesktopIsOnAnotherNode() {
  console.log('  Test: assigning a desktop on another node warns about delay');
  const harness = createHarness({
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    nodes: [{ id: 'n1', name: 'lab', has_desktopd: true, has_srv: false }]
  });
  harness.mount();
  await harness.load();
  assertIncludes(harness.elements.desktopRelayHint.textContent, '\u5ef6\u8fdf\u8f83\u9ad8', 'cross-node assignment warns');

  const local = createHarness({
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    nodes: [{ id: 'n1', name: 'lab', has_desktopd: true, has_srv: true }]
  });
  local.mount();
  await local.load();
  assertIncludes(local.elements.desktopRelayHint.textContent, '\u5ef6\u8fdf\u8f83\u9ad8', 'everyone still crosses networks');
  local.elements.desktopScope.value = 'user';
  local.fire(local.elements.desktopScope, 'change');
  assertEqual(local.elements.desktopRelayHint.textContent, '', 'a user follows that node srv');
  local.elements.desktopScope.value = 'department';
  local.fire(local.elements.desktopScope, 'change');
  assertIncludes(local.elements.desktopRelayHint.textContent, '\u5ef6\u8fdf\u8f83\u9ad8', 'a department stays on the public connection');
}

async function testEditingANodeKeepsItsVirtualAddress() {
  console.log('  Test: editing a node service keeps its virtual address');
  const harness = createHarness({
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }]
  });
  harness.mount();
  await harness.load();
  const edit = harness.elements.desktopServerList.querySelectorAll('[data-desktop-edit]')[0];
  harness.fire(edit, 'click');
  const dialog = harness.elements.desktopServiceEditOverlay;
  assert(!!dialog, 'the edit dialog is created');
  assertEqual(dialog.classList.contains('show'), true, 'the edit dialog opens instead of the top form');
  assertIncludes(dialog.innerHTML, 'aria-modal="true"', 'the panel is announced as a modal');
  assertIncludes(dialog.dataset.title, 'lab', 'the dialog names the service');
  // The section no longer carries a flat add form: adding opens the dialog.
  assertEqual(harness.elements.desktopName, undefined, 'the section keeps no flat name field');
  assertEqual(harness.elements.desktopUrl, undefined, 'the section keeps no flat address field');
  assertEqual(harness.elements.desktopServiceEditName.value, 'lab', 'the dialog name is prefilled');
  assertEqual(harness.elements.desktopServiceEditUrl.value, 'http://desktopd.n1.node.invalid', 'the dialog address is prefilled');
  assertEqual(harness.elements.desktopServiceEditMemory.value, '3g', 'the dialog resources are prefilled');
  harness.elements.desktopServiceEditMemory.value = '4g';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  const saved = harness.calls.filter(function (call) { return call.method === 'PATCH' && call.path === '/api/admin/desktop-services/s-node'; });
  assertEqual(saved.length, 1, 'a resource change is saved');
  const body = JSON.parse(saved[0].body);
  assertEqual(body.base_url, 'http://desktopd.n1.node.invalid', 'the node address stays');
  assertEqual(body.memory, '4g', 'the new memory is sent');
  assertEqual(body.access_token, undefined, 'a blank token keeps the saved one');
  // A token typed in the dialog rides along; a blank one does not.
  harness.fire(edit, 'click');
  harness.elements.desktopServiceEditToken.value = 'secret';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  const withToken = harness.calls.filter(function (call) { return call.method === 'PATCH'; })[1];
  assertEqual(JSON.parse(withToken.body).access_token, 'secret', 'a typed token is sent');

  harness.fire(edit, 'click');
  const beforeUnit = harness.calls.length;
  harness.elements.desktopServiceEditMemory.value = '4';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(harness.calls.length, beforeUnit, 'memory without a unit is not saved');
  const unitToast = harness.toasts[harness.toasts.length - 1];
  assertEqual(unitToast && unitToast.kind, 'error', 'a bare memory value is rejected');
  assertIncludes(unitToast && unitToast.msg, '\u5185\u5b58', 'the operator is told to check the size');
  assertEqual(dialog.classList.contains('show'), true, 'a failed save keeps the dialog open');
  const beforeEmpty = harness.calls.length;
  harness.elements.desktopServiceEditMemory.value = '';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(harness.calls.length, beforeEmpty, 'empty memory is not saved');

  const before = harness.calls.length;
  harness.elements.desktopServiceEditUrl.value = 'http://desktopd.other.node.invalid';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(harness.calls.length, before, 'a different virtual host is not saved');
  harness.fire(harness.elements.desktopServiceEditCancel, 'click');
  assertEqual(dialog.classList.contains('show'), false, 'cancel closes the dialog');
  assertEqual(harness.calls.length, before, 'cancel saves nothing');
  harness.fire(harness.elements.desktopAdd, 'click');
  harness.elements.desktopServiceEditName.value = 'public';
  harness.elements.desktopServiceEditUrl.value = 'http://desktopd.abc.NODE.INVALID';
  harness.elements.desktopServiceEditToken.value = 'secret';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(harness.calls.length, before, 'a new service cannot use a virtual host');
}

async function testIntranetNodesStayHiddenUntilTheFeatureIsOn() {
  console.log('  Test: the intranet node block stays hidden when edge nodes are off');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  assertEqual(harness.elements.desktopNodeBox.hidden, true, 'intranet block is hidden');
}

async function testIntranetNodeListShowsStatusCapabilityAndVersion() {
  console.log('  Test: an intranet node shows status, capability, and version');
  const harness = createHarness({
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, has_srv: false, version: 'v9' }]
  });
  harness.mount();
  await harness.load();
  assertEqual(harness.elements.desktopNodeBox.hidden, false, 'intranet block is shown');
  const html = harness.elements.desktopNodeList.innerHTML;
  assertIncludes(html, 'lab', 'the node name is listed');
  assertIncludes(html, '\u5728\u7ebf', 'online status is listed');
  assertIncludes(html, 'desktopd', 'desktopd capability is listed');
  assertIncludes(html, 'v9', 'version is listed');
  assertIncludes(html, 'data-node-delete="n1"', 'delete is offered');
  assertIncludes(html, 'data-node-rotate="n1"', 'a new secret can be issued');
}

async function testIntranetNodeNamesTheRegistrant() {
  console.log('  Test: a node names the account that registered it');
  const harness = createHarness({
    nodes: [
      { id: 'n1', name: 'lab', online: true, has_desktopd: true, owner_user_id: 'u_alice' },
      { id: 'n2', name: 'ops', online: false, has_srv: true, issued_by: 'root-admin' },
      { id: 'n3', name: 'legacy', online: false, has_srv: true }
    ]
  });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopNodeList.innerHTML;
  assertIncludes(html, 'Alice', 'an owned node resolves the owner to the org account label');
  assertIncludes(html, 'root-admin', 'an admin-issued node names the issuing admin');
  assertIncludes(html, '注册账号', 'the registrant is labelled');
  assertIncludes(html, '发码管理员', 'the issuer is labelled');
  assertIncludes(html, '个人', 'an owned node carries the personal tag');
  const legacyRow = html.slice(html.indexOf('legacy'));
  assert(legacyRow.indexOf('注册账号') === -1, 'a node without a registrant shows no account line');
}

async function testNodeBackedServiceAndUserShowHostOnlineState() {
  console.log('  Test: a node-backed service and check-desktop user show host-node state');
  const harness = createHarness({
    servers: [{ id: 's-node', name: 'rapidai', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: false, token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    viewUsers: [{ id: 'u_alice', label: 'alice@example.com', node_id: 'n1', node_online: false }]
  });
  harness.mount();
  await harness.load();
  assertIncludes(harness.elements.desktopServerList.innerHTML, 'desktopd \u79bb\u7ebf', 'the service row says its host node is offline');
  assertIncludes(harness.elements.desktopUser.innerHTML, 'alice@example.com \u00b7 Linux \u7535\u8111 \u00b7 desktopd \u79bb\u7ebf', 'the check-desktop user says the host node is offline');

  const online = createHarness({
    servers: [{ id: 's-node', name: 'rapidai', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: true, token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    viewUsers: [{ id: 'u_alice', label: 'alice@example.com', node_id: 'n1', node_online: true }]
  });
  online.mount();
  await online.load();
  assertIncludes(online.elements.desktopServerList.innerHTML, 'desktopd \u5728\u7ebf', 'the service row says its host node is online');
  assertIncludes(online.elements.desktopUser.innerHTML, 'alice@example.com \u00b7 Linux \u7535\u8111 \u00b7 desktopd \u5728\u7ebf', 'the check-desktop user says the host node is online');
}

async function testDesktopListShowsEveryType() {
  console.log('  Test: the dropdown lists every desktop type the user has');
  const harness = createHarness({
    desktops: [
      { id: 'user:u_alice', user_id: 'u_alice', label: 'alice@example.com', kind: 'linux', online: true, start: true, stop: true, view: true },
      { id: 'bot:bot_1', user_id: 'u_alice', label: 'alice@example.com', kind: 'android_phone', bot_id: 'bot_1', bot_name: 'Bot 1', online: true, start: true, view: true },
      { id: 'computer:dsrv_1', user_id: 'u_bob', label: 'bob@example.com', kind: 'macos', server_id: 'dsrv_1', node_id: 'n_mac', node_name: 'MacBook', online: true, start: false, stop: false, view: true },
      { id: 'computer:dsrv_2', user_id: 'u_bob', label: 'bob@example.com', kind: 'ios_simulator', server_id: 'dsrv_2', node_id: 'n_sim', node_name: 'MacBook', online: false, start: false, stop: false, view: true },
      { id: 'computer:dsrv_3', user_id: 'u_bob', label: 'bob@example.com', kind: 'host', platform: 'windows', server_id: 'dsrv_3', node_id: 'n_win', node_name: 'WorkPC', online: true, start: false, stop: false, view: true },
      { id: 'computer:dsrv_4', user_id: 'u_bob', label: 'bob@example.com', kind: 'host', platform: 'linux', server_id: 'dsrv_4', node_id: 'n_linux', node_name: 'BuildBox', online: true, start: false, stop: false, view: true },
      { id: 'computer:dsrv_5', user_id: 'u_bob', label: 'bob@example.com', kind: 'host', server_id: 'dsrv_5', node_id: 'n_legacy', node_name: 'LegacyPC', online: true, start: false, stop: false, view: true }
    ]
  });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopUser.innerHTML;
  assertIncludes(html, 'alice@example.com \u00b7 Linux \u7535\u8111', 'the Linux desktop is listed');
  assertIncludes(html, 'alice@example.com \u00b7 Android \u624b\u673a \u00b7 Bot 1', 'the Android bot display is listed');
  assertIncludes(html, 'bob@example.com \u00b7 macOS \u7535\u8111 \u00b7 MacBook \u00b7 \u5728\u7ebf', 'the macOS computer is listed');
  assertIncludes(html, 'bob@example.com \u00b7 iOS \u6a21\u62df\u5668 \u00b7 MacBook \u00b7 \u79bb\u7ebf', 'the iOS simulator is listed');
  assertIncludes(html, 'bob@example.com \u00b7 Windows \u7535\u8111 \u00b7 WorkPC \u00b7 \u5728\u7ebf', 'a Windows computer is named');
  assertIncludes(html, 'bob@example.com \u00b7 Linux \u7535\u8111 \u00b7 BuildBox \u00b7 \u5728\u7ebf', 'a Linux computer is named');
  assertIncludes(html, 'bob@example.com \u00b7 \u7535\u8111 \u00b7 LegacyPC \u00b7 \u5728\u7ebf', 'a platform-less computer keeps the generic label');
}

async function testButtonsFollowTheDesktopType() {
  console.log('  Test: the actions offered follow the selected desktop type');
  const harness = createHarness({
    desktops: [
      { id: 'user:u_alice', user_id: 'u_alice', label: 'alice@example.com', kind: 'linux', online: true, start: true, stop: true, view: true },
      { id: 'bot:bot_1', user_id: 'u_alice', label: 'alice@example.com', kind: 'android_phone', bot_id: 'bot_1', bot_name: 'Bot 1', online: true, start: true, stop: false, view: true },
      { id: 'computer:dsrv_1', user_id: 'u_bob', label: 'bob@example.com', kind: 'macos', server_id: 'dsrv_1', node_id: 'n_mac', node_name: 'MacBook', online: true, start: false, stop: false, view: true }
    ]
  });
  harness.mount();
  await harness.load();

  harness.pickUser('computer:dsrv_1');
  assertEqual(harness.elements.desktopStart.disabled, true, 'a registered computer cannot be created');
  assertEqual(harness.elements.desktopStop.disabled, true, 'a registered computer cannot be stopped here');
  assertEqual(harness.elements.desktopView.disabled, false, 'a registered computer can be viewed');
  assertIncludes(harness.elements.desktopStop.title, '\u4e0d\u5728\u8fd9\u91cc\u505c\u6b62', 'the stop button explains why it is off');

  harness.pickUser('bot:bot_1');
  assertEqual(harness.elements.desktopStart.disabled, false, 'an Android display can be woken');
  assertEqual(harness.elements.desktopStop.disabled, true, 'an Android display stops on its own');
  assertEqual(harness.elements.desktopView.disabled, false, 'an Android display can be viewed');

  harness.pickUser('user:u_alice');
  assertEqual(harness.elements.desktopStart.disabled, false, 'a Linux desktop can be created');
  assertEqual(harness.elements.desktopStop.disabled, false, 'a Linux desktop can be stopped');
}

async function testViewRequestCarriesTheDesktopTarget() {
  console.log('  Test: viewing a bot or a computer names that target in the request');
  const harness = createHarness({
    desktops: [
      { id: 'bot:bot_1', user_id: 'u_alice', label: 'alice@example.com', kind: 'android_phone', bot_id: 'bot_1', bot_name: 'Bot 1', online: true, start: true, view: true },
      { id: 'computer:dsrv_1', user_id: 'u_bob', label: 'bob@example.com', kind: 'macos', server_id: 'dsrv_1', node_id: 'n_mac', node_name: 'MacBook', online: true, view: true }
    ]
  });
  harness.mount();
  await harness.load();

  harness.pickUser('bot:bot_1');
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  let call = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; })[0];
  assertEqual(call.body, JSON.stringify({ user_id: 'u_alice', bot_id: 'bot_1', desktop_type: 'android_phone' }), 'the bot view names the bot and its kind');

  harness.fire(harness.elements.desktopVncClose, 'click');
  harness.pickUser('computer:dsrv_1');
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  call = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; })[1];
  assertEqual(call.body, JSON.stringify({ user_id: 'u_bob', node_id: 'n_mac' }), 'the computer view pins the node');

  harness.pickUser('bot:bot_1');
  harness.fire(harness.elements.desktopStart, 'click');
  await flush();
  const create = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops'; })[0];
  assertEqual(create.body, JSON.stringify({ user_id: 'u_alice', bot_id: 'bot_1', desktop_type: 'android_phone' }), 'waking a bot names the bot and its kind');
}

async function testUserListCarriesOnlyAuthorizedUsers() {
  console.log('  Test: the check-desktop dropdown lists only the users the backend authorized');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopUser.innerHTML;
  assertIncludes(html, 'u_alice', 'an assigned user is listed');
  assertIncludes(html, 'u_bob', 'a department-covered user is listed');
  assert(html.indexOf('u_stranger') === -1, 'an org user without an assignment is not listed');
}

async function testUserListEmptyShowsTheAssignmentHint() {
  console.log('  Test: without authorized users the dropdown explains the assignment step');
  const harness = createHarness({ viewUsers: [] });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopUser.innerHTML;
  assertIncludes(html, '\u5148\u5728\u5f00\u901a\u8303\u56f4\u91cc\u6388\u6743', 'the empty list tells the admin to enable someone and assign a service');
  assert(html.indexOf('u_alice') === -1, 'no unauthorized user is listed');
}

async function testViewButtonFollowsStopButton() {
  console.log('  Test: the VNC button sits right after Stop desktop');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  const panel = harness.elements.botDesktopHost.innerHTML;
  const stop = panel.indexOf('id="desktopStop"');
  const view = panel.indexOf('id="desktopView"');
  assert(stop >= 0 && view > stop, 'VNC button is rendered after the stop button');
  assert(harness.elements.desktopView && harness.elements.desktopStop, 'both run buttons exist');
}

async function testViewOpensFramedDesktop() {
  console.log('  Test: viewing a desktop opens the Hub noVNC page in a frame');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();

  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; })[0];
  assert(!!call, 'the view request is sent');
  assertEqual(call.method, 'POST', 'the view request is a POST');
  assertEqual(call.body, JSON.stringify({ user_id: 'u_alice' }), 'the view request carries the chosen user');
  const overlay = harness.overlay();
  assert(!!overlay && overlay.classList.contains('show'), 'the viewer is shown');
  const frames = harness.frames();
  assertEqual(frames.length, 1, 'one noVNC frame is created');
  assertEqual(frames[0].src, HANDOFF, 'the frame points at the Hub handoff path');
  assertEqual(harness.elements.desktopRunStatus.textContent, 'VNC \u5df2\u6253\u5f00', 'the run status says the viewer opened');
  assertEqual(harness.elements.desktopVncTitle.textContent, 'VNC \u67e5\u770b \u00b7 alice@example.com \u00b7 Linux \u7535\u8111', 'the viewer names the desktop');
  assertIncludes(harness.elements.desktopVncNote.textContent, '30 \u5206\u949f', 'the viewer explains that the desktop stays up');
}

async function testCloseButtonDropsTheFrame() {
  console.log('  Test: closing the viewer removes the noVNC frame');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  assert(harness.frames().length === 1, 'the frame is open before closing');

  harness.fire(harness.elements.desktopVncClose, 'click');
  const overlay = harness.overlay();
  assert(!overlay.classList.contains('show'), 'the viewer is hidden again');
  assertEqual(harness.elements.desktopVncBody.innerHTML, '', 'the frame is dropped so the websocket ends');
}

async function testEscapeClosesTheViewer() {
  console.log('  Test: Escape closes the viewer');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();

  harness.pressKey('Escape');
  assert(!harness.overlay().classList.contains('show'), 'Escape hides the viewer');
  assertEqual(harness.elements.desktopVncBody.innerHTML, '', 'Escape drops the frame');
}

async function testBackdropClickClosesTheViewer() {
  console.log('  Test: clicking the backdrop closes the viewer');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();

  const overlay = harness.overlay();
  harness.fire(overlay, 'click', { target: overlay });
  assert(!overlay.classList.contains('show'), 'a backdrop click hides the viewer');
}

async function testViewRefusesAnUnsafeAddress() {
  console.log('  Test: a non-http noVNC address never reaches the frame');
  const harness = createHarness({ novncURL: 'javascript:alert(1)' });
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();

  assertEqual(harness.frames().length, 0, 'no frame is created for a javascript: address');
  assert(!harness.overlay().classList.contains('show'), 'the viewer stays closed');
  const errors = harness.toasts.filter(function (t) { return t.kind === 'error'; });
  assert(errors.length === 1, 'the admin is told the address was unusable');
}

async function testClosingWhileLoadingDoesNotReopen() {
  console.log('  Test: closing during the request stops the viewer from reopening');
  const harness = createHarness({ holdView: true });
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  harness.fire(harness.elements.desktopVncClose, 'click');

  harness.releaseView();
  await flush();
  assert(!harness.overlay().classList.contains('show'), 'the viewer stays closed');
  assertEqual(harness.frames().length, 0, 'a late reply does not open a frame');
}

async function testSecondClickKeepsTheSession() {
  console.log('  Test: viewing again while the frame is open does not reconnect');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  const frame = harness.frames()[0];
  let focused = 0;
  frame.contentWindow = { focus: function () { focused += 1; } };

  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; }).length, 1, 'no second request is sent');
  assertEqual(harness.frames().length, 1, 'the same frame stays open');
  assertEqual(focused, 1, 'the keyboard goes back to the running desktop');

  harness.fire(harness.elements.desktopVncClose, 'click');
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; }).length, 2, 'after closing, viewing asks again');
}

async function testSwitchingUserOpensThatDesktop() {
  console.log('  Test: viewing another user replaces the frame');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  harness.pickUser();
  harness.fire(harness.elements.desktopView, 'click');
  await flush();
  assert(harness.frames().length === 1, 'the first desktop is open');

  harness.elements.desktopUser.value = 'user:u_bob';
  harness.elements.desktopUser.selectedIndex = 2;
  harness.elements.desktopUser.options = [{ textContent: '\u8bf7\u9009\u62e9' }, { textContent: 'Alice' }, { textContent: 'Bob' }];
  harness.fire(harness.elements.desktopUser, 'change');
  harness.fire(harness.elements.desktopView, 'click');
  await flush();

  const calls = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/desktops/view'; });
  assertEqual(calls.length, 2, 'the new user is requested');
  assertEqual(calls[1].body, JSON.stringify({ user_id: 'u_bob' }), 'the request carries the new user');
  assertEqual(harness.elements.desktopVncTitle.textContent, 'VNC \u67e5\u770b \u00b7 bob@example.com \u00b7 Linux \u7535\u8111', 'the viewer names the new desktop');
}

async function testNodeSettingsTurnsTheNodeSrvIntoTheServiceNode() {
  console.log('  Test: the node settings switch makes the node srv the service node');
  const harness = createHarness({
    servers: [],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, has_srv: true, owner_user_id: 'u_alice', srv_linked: true, srv_admin_ready: true, srv_active: false, srv_pinned_users: [] }]
  });
  harness.mount();
  await harness.load();
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  const box = harness.elements.desktopNodeEditSrv;
  assert(!!box, 'the dialog carries the srv switch');
  assertEqual(box.checked, false, 'the switch starts on the state the Hub reports');
  assertEqual(box.disabled, false, 'a node with a srv can be a service node');
  assertEqual(harness.elements.desktopNodeEditSrvSecretField.hidden, true, 'the secret field waits for the switch');
  box.checked = true;
  harness.fire(box, 'change');
  assertEqual(harness.elements.desktopNodeEditSrvSecretField.hidden, false, 'the secret field shows while the switch is on');
  harness.elements.desktopNodeEditSrvSecret.value = 'typed-secret';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; })[0];
  assert(!!call, 'the settings request is sent');
  const body = JSON.parse(call.body);
  assertEqual(body.use_srv, true, 'the switch rides along with the save');
  assertEqual(body.srv_admin_secret, 'typed-secret', 'the typed secret rides along');
}

async function testNodeSettingsLeavesTheNodeSrvAloneWhenTheSwitchIsUntouched() {
  console.log('  Test: an untouched srv switch does not decide where the bots run');
  const harness = createHarness({
    servers: [],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, has_srv: true, owner_user_id: 'u_alice', srv_linked: true, srv_admin_ready: true, srv_active: true, srv_pinned_users: ['u_alice'] }]
  });
  harness.mount();
  await harness.load();
  assertIncludes(harness.elements.desktopNodeList.innerHTML, 'Alice', 'the account that runs on that srv is named');
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  assertEqual(harness.elements.desktopNodeEditSrv.checked, true, 'the switch shows the state the Hub reports');
  harness.elements.desktopNodeEditName.value = 'lab-west';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; })[0];
  const body = JSON.parse(call.body);
  assert(!('use_srv' in body), 'an untouched switch decides nothing');
  assertEqual(body.name, 'lab-west', 'the rename still rides along');
}

async function testNodeSettingsReportsAStoppedNodeSrv() {
  console.log('  Test: turning the node srv off is reported to the admin');
  const harness = createHarness({
    servers: [],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, has_srv: true, owner_user_id: 'u_alice', srv_linked: true, srv_admin_ready: true, srv_active: true, srv_pinned_users: ['u_alice'] }],
    nodeSrvWarning: true
  });
  harness.mount();
  await harness.load();
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  harness.elements.desktopNodeEditSrv.checked = false;
  harness.fire(harness.elements.desktopNodeEditSrv, 'change');
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; })[0];
  assertEqual(JSON.parse(call.body).use_srv, false, 'the switch rides along with the save');
  const warned = harness.toasts.filter(function (t) { return t.kind === 'warn'; });
  assertEqual(warned.length, 1, 'the warning is toasted once');
  assert(warned[0] && warned[0].msg.indexOf('maclawsrv') >= 0, 'the warning names the node srv');
}

async function testNodeSettingsAsksForAnAccountBeforeTheNodeSrv() {
  console.log('  Test: a node srv needs an account before it serves anyone');
  const harness = createHarness({
    servers: [],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, has_srv: true, owner_user_id: '', srv_linked: true, srv_admin_ready: true, srv_active: false, srv_pinned_users: [] }]
  });
  harness.mount();
  await harness.load();
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  harness.elements.desktopNodeEditSrv.checked = true;
  harness.fire(harness.elements.desktopNodeEditSrv, 'change');
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; }).length, 0, 'nothing is saved without an account');
  const last = harness.toasts[harness.toasts.length - 1];
  assertEqual(last && last.kind, 'error', 'the admin is told to pick an account first');
}

async function testNodeSettingsEditsNameAndOwnership() {
  console.log('  Test: node settings edits the name and shared vs personal owner');
  const harness = createHarness({
    servers: [
      { id: 's1', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', owner_user_id: 'u_alice', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' },
      { id: 's2', name: 'cloud', base_url: 'http://cloud.example', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }
    ],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true, owner_user_id: 'u_alice', direct_base: 'http://192.168.1.20:18081' }]
  });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopNodeList.innerHTML;
  assertIncludes(html, 'data-node-settings="n1"', 'a node offers the settings button');
  const serverHtml = harness.elements.desktopServerList.innerHTML;
  assertIncludes(serverHtml, '独享', 'a personal service is marked');
  assertIncludes(serverHtml, 'Alice', 'the owner resolves to the org label');
  assertIncludes(serverHtml, '共用', 'a shared service is marked');
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  const overlay = harness.elements.desktopNodeSettingsOverlay;
  assert(!!overlay, 'the settings dialog is created');
  assertEqual(overlay.classList.contains('show'), true, 'the settings dialog opens');
  assertIncludes(overlay.innerHTML, 'desktopNodeSettingsTitle', 'the dialog is a real modal panel');
  assertIncludes(overlay.innerHTML, 'display:grid;gap:12px', 'the field grid carries its own spacing');
  assertIncludes(overlay.innerHTML, 'justify-content:flex-end', 'the action row carries its own layout');
  assertIncludes(overlay.innerHTML, 'aria-modal="true"', 'the panel is announced as a modal');
  assertIncludes(overlay.dataset.title, 'lab', 'the dialog names the node');
  assertEqual(harness.elements.desktopNodeEditName.value, 'lab', 'the name is prefilled');
  const ownerHtml = harness.elements.desktopNodeEditOwner.innerHTML;
  assertIncludes(ownerHtml, 'u_alice', 'the owner select offers the org user');
  assertIncludes(ownerHtml, 'value=""', 'the owner select offers shared');
  assertEqual(harness.elements.desktopNodeEditOwner.value, 'u_alice', 'the current owner is selected');
  assertEqual(harness.elements.desktopNodeEditDirect.value, 'http://192.168.1.20:18081', 'the direct address is prefilled');
  harness.elements.desktopNodeEditName.value = 'lab-west';
  harness.elements.desktopNodeEditOwner.value = '';
  harness.elements.desktopNodeEditDirect.value = 'http://192.168.1.30:18081';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; })[0];
  assert(!!call, 'the settings request is sent');
  assertEqual(call && call.method, 'POST', 'the settings save is a POST');
  assertEqual(call && call.body, JSON.stringify({ name: 'lab-west', owner_user_id: '', direct_base: 'http://192.168.1.30:18081' }), 'name, shared owner, and direct address are posted');
  assertEqual(overlay.classList.contains('show'), false, 'the dialog closes after saving');

  // An emptied direct URL is the documented way to clear the override: the
  // dialog must keep posting the field, not skip it.
  const reopen = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: reopen });
  assertEqual(harness.elements.desktopNodeEditDirect.value, 'http://192.168.1.20:18081', 'the direct address is prefilled again');
  harness.elements.desktopNodeEditDirect.value = '';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const clearCall = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; })[1];
  assert(!!clearCall, 'the clear request is sent');
  assertEqual(clearCall && JSON.parse(clearCall.body).direct_base, '', 'an emptied direct URL posts the clear');
  assertEqual(harness.elements.desktopNodeSettingsOverlay.classList.contains('show'), false, 'the dialog closes after clearing');
}

async function testNodeSettingsWarnsAboutANodeWithoutDesktop() {
  console.log('  Test: a scope change that cannot reach a computer list is reported');
  const harness = createHarness({
    servers: [],
    nodes: [{ id: 'n1', name: 'private-srv', online: true, has_srv: true, owner_user_id: '' }],
    nodeSettingsWarning: true
  });
  harness.mount();
  await harness.load();
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
  harness.elements.desktopNodeEditOwner.value = 'u_alice';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const warned = harness.toasts.filter(function (t) { return t.kind === 'warn'; });
  assertEqual(warned.length, 1, 'the warning is toasted once');
  assert(warned[0] && warned[0].msg.indexOf('desktopd') >= 0, 'the warning says the node needs desktopd');
  assertEqual(harness.elements.desktopNodeSettingsOverlay.classList.contains('show'), false, 'the dialog still closes after saving');
}

async function testNodeSettingsDialogClosesWithoutSaving() {
  console.log('  Test: node settings dialog closes on Esc, backdrop, and cancel without a request');
  const harness = createHarness({
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true }]
  });
  harness.mount();
  await harness.load();
  const settings = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]')[0];
  const open = function () {
    harness.fire(harness.elements.desktopNodeList, 'click', { target: settings });
    return harness.elements.desktopNodeSettingsOverlay;
  };

  // A keyboard admin has tabbed to the settings button before pressing it.
  harness.context.document.activeElement = settings;
  const esc = open();
  assertEqual(harness.elements.body.style.overflow, 'hidden', 'the dialog locks page scroll');
  assertEqual(harness.context.document.activeElement, harness.elements.desktopNodeEditName, 'opening moves focus into the dialog');
  harness.pressKey('Escape', { isComposing: true });
  assertEqual(esc.classList.contains('show'), true, 'Escape during an IME composition does not close');
  harness.pressKey('Escape', { keyCode: 229 });
  assertEqual(esc.classList.contains('show'), true, 'a keyCode-229 Escape does not close either');
  harness.pressKey('Escape');
  assertEqual(esc.classList.contains('show'), false, 'Escape closes the dialog');
  assertEqual(harness.context.document.activeElement, settings, 'closing hands focus back to the settings button');
  assertEqual(harness.elements.body.style.overflow, '', 'closing restores page scroll');
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; }).length, 0, 'Escape saves nothing');

  const backdrop = open();
  harness.fire(backdrop, 'click', { target: backdrop });
  assertEqual(backdrop.classList.contains('show'), false, 'a backdrop click closes the dialog');

  const cancel = open();
  harness.elements.desktopNodeEditName.value = 'renamed';
  harness.fire(harness.elements.desktopNodeEditCancel, 'click');
  assertEqual(cancel.classList.contains('show'), false, 'cancel closes the dialog');
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; }).length, 0, 'cancel saves nothing');
  const again = open();
  assertEqual(again.classList.contains('show'), true, 'the dialog reopens after closing');
  assertEqual(harness.elements.desktopNodeEditName.value, 'lab', 'a reopened dialog is prefilled fresh');
  const beforeBadDirect = harness.calls.length;
  harness.elements.desktopNodeEditDirect.value = 'http://desktopd.n1.node.invalid';
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  assertEqual(harness.calls.length, beforeBadDirect, 'a virtual-host direct URL is not saved');
  assertIncludes(harness.toasts[harness.toasts.length - 1].msg, '\u76f4\u8fde', 'the admin is told the direct URL is wrong');
  harness.elements.desktopNodeEditDirect.value = 'http://192.168.1.30:18081';
  harness.fire(harness.elements.desktopNodeEditName, 'keydown', { key: 'Enter', isComposing: true });
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; }).length, 0, 'an IME-composition Enter does not save');
  harness.fire(harness.elements.desktopNodeEditName, 'keydown', { key: 'Enter' });
  await flush();
  const settingsCalls = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n1/settings'; });
  assertEqual(settingsCalls.length, 1, 'Enter in the name field saves');
  assertEqual(JSON.parse(settingsCalls[0].body).direct_base, 'http://192.168.1.30:18081', 'a valid direct URL rides the save');
}

async function testServiceCardShowsPictureOriginAndStatus() {
  console.log('  Test: a service card shows where its picture comes from and if it works');
  const harness = createHarness({
    servers: [
      { id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: false, origin_kind: 'node', picture_ready: false, picture_reason: 'node_offline', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' },
      { id: 's-direct', name: 'cloud', base_url: 'http://cloud.example', origin_kind: 'direct', picture_ready: true, picture_reason: 'ok', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' },
      { id: 's-ask', name: 'lab2', base_url: 'http://cloud2.example', origin_kind: 'direct', picture_ready: false, picture_reason: 'no_node', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }
    ],
    nodes: [{ id: 'n1', name: 'lab', online: false, has_desktopd: true }]
  });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopServerList.innerHTML;
  assertIncludes(html, '<span class="bot-node-tag bot-node-tag-dim">节点隧道</span>', 'a node-backed service says where its picture comes from');
  assertIncludes(html, '<span class="bot-node-tag bot-node-tag-dim">直连地址</span>', 'a direct service says where its picture comes from');
  assertIncludes(html, '<span class="bot-node-tag bot-node-tag-own">节点隧道离线</span>', 'an offline node tunnel is called out');
  assertIncludes(html, '<span class="bot-node-tag">画面可用</span>', 'a ready picture says so');
  assertIncludes(html, '<span class="bot-node-tag bot-node-tag-dim">未绑定节点，需检查</span>', 'a direct service nobody checked is a question, not a fault');
  assertIncludes(html, 'data-desktop-probe="s-node"', 'the check button is offered');
  assertIncludes(html, 'data-desktop-edit="s-node"', 'the edit button still works');
  assertIncludes(html, 'data-desktop-delete="s-node"', 'the delete button still works');
}

async function testCheckButtonExplainsTheService() {
  console.log('  Test: the check button reports what it found');
  const harness = createHarness({
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: true, origin_kind: 'node', picture_ready: true, picture_reason: 'ok', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true }]
  });
  harness.mount();
  await harness.load();
  const check = harness.elements.desktopServerList.querySelectorAll('[data-desktop-probe]')[0];
  harness.fire(check, 'click');
  await flush();
  const probeCall = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/s-node/probe'; })[0];
  assert(!!probeCall, 'the probe request is sent');
  assertEqual(probeCall && probeCall.method, 'POST', 'the probe request is a POST');
  const html = harness.elements.desktopServerList.innerHTML;
  assertIncludes(html, '>可达</span>', 'the answer says the service answers');
  assertIncludes(html, '版本 v9', 'the answer carries the desktopd version');
  assertIncludes(html, '发布地址: http://published.example', 'the answer carries the published address');
  assertIncludes(html, '实际地址: http://desktopd.n1.node.invalid', 'the answer carries the effective address');
  assertIncludes(html, '原因: 画面可用', 'the answer carries the reason');

  const broken = createHarness({
    servers: [{ id: 's-direct', name: 'cloud', base_url: 'http://cloud.example', origin_kind: 'direct', picture_ready: false, picture_reason: 'base_undialable', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    probe: { server_id: 's-direct', name: 'cloud', reachable: false, detail: 'connection refused', version: '', published_base: 'http://cloud.example', effective_origin: 'http://cloud.example', reason: 'unreachable', picture_ready: false }
  });
  broken.mount();
  await broken.load();
  const brokenCheck = broken.elements.desktopServerList.querySelectorAll('[data-desktop-probe]')[0];
  broken.fire(brokenCheck, 'click');
  await flush();
  const brokenHtml = broken.elements.desktopServerList.innerHTML;
  assertIncludes(brokenHtml, '>不可达</span>', 'a service that does not answer says so');
  assertIncludes(brokenHtml, '详情: connection refused', 'the failure carries the detail');
}

async function testServiceEditBindsAndUnbindsANode() {
  console.log('  Test: editing a service binds it to a node and can take it off again');
  const harness = createHarness({
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: true, token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    nodes: [{ id: 'n1', name: 'lab', online: true, has_desktopd: true }]
  });
  harness.mount();
  await harness.load();
  const edit = harness.elements.desktopServerList.querySelectorAll('[data-desktop-edit]')[0];
  harness.fire(edit, 'click');
  assertEqual(harness.elements.desktopServiceEditNodeSelect.value, 'n1', 'the bound node is selected');
  assertIncludes(harness.elements.desktopServiceEditNodeSelect.innerHTML, 'lab', 'the node list names the node');
  assertEqual(harness.elements.desktopServiceEditUrl.value, 'http://desktopd.n1.node.invalid', 'the node address is shown');
  assertEqual(harness.elements.desktopServiceEditUrl.readOnly, true, 'the node address cannot be typed over');
  assertEqual(harness.elements.desktopServiceEditNodeField.hidden, false, 'the node pick is offered in the dialog');
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  const patches = function () {
    return harness.calls.filter(function (c) { return c.method === 'PATCH' && c.path === '/api/admin/desktop-services/s-node'; });
  };
  assertEqual(patches().length, 1, 'the service is saved');
  const body = JSON.parse(patches()[0].body);
  assertEqual(body.node_id, 'n1', 'the binding rides along with the edit');
  assertEqual(body.base_url, 'http://desktopd.n1.node.invalid', 'the node address is sent');

  // Taking the service off the node needs a real address.
  harness.fire(edit, 'click');
  harness.elements.desktopServiceEditNodeSelect.value = '';
  harness.fire(harness.elements.desktopServiceEditNodeSelect, 'change');
  assertEqual(harness.elements.desktopServiceEditUrl.readOnly, false, 'the address is editable again');
  harness.elements.desktopServiceEditUrl.value = 'http://desktopd.n1.node.invalid';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(patches().length, 1, 'a virtual address is not posted when unbinding');
  assertIncludes(harness.toasts[harness.toasts.length - 1].msg, 'http://', 'the admin is told the address has to be a real one');
  harness.elements.desktopServiceEditUrl.value = 'http://cloud.example';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assertEqual(patches().length, 2, 'the unbind is saved');
  const unbound = JSON.parse(patches()[1].body);
  assertEqual(unbound.node_id, '', 'the unbind is posted');
  assertEqual(unbound.base_url, 'http://cloud.example', 'the real address is posted');
}

async function testServiceEditDialogClosesWithoutSaving() {
  console.log('  Test: the service edit dialog closes on Esc, backdrop, and cancel without a request');
  const harness = createHarness({});
  harness.mount();
  await harness.load();
  const edit = harness.elements.desktopServerList.querySelectorAll('[data-desktop-edit]')[0];
  const open = function () {
    harness.fire(edit, 'click');
    return harness.elements.desktopServiceEditOverlay;
  };

  // A keyboard admin has tabbed to the edit button before pressing it.
  harness.context.document.activeElement = edit;
  const esc = open();
  assertEqual(harness.elements.body.style.overflow, 'hidden', 'the dialog locks page scroll');
  assertEqual(harness.context.document.activeElement, harness.elements.desktopServiceEditName, 'opening moves focus into the dialog');
  harness.pressKey('Escape', { isComposing: true });
  assertEqual(esc.classList.contains('show'), true, 'Escape during an IME composition does not close');
  harness.pressKey('Escape');
  assertEqual(esc.classList.contains('show'), false, 'Escape closes the dialog');
  assertEqual(harness.context.document.activeElement, edit, 'closing hands focus back to the edit button');
  assertEqual(harness.elements.body.style.overflow, '', 'closing restores page scroll');
  assertEqual(harness.calls.filter(function (c) { return c.method === 'PATCH'; }).length, 0, 'Escape saves nothing');

  const backdrop = open();
  harness.fire(backdrop, 'click', { target: backdrop });
  assertEqual(backdrop.classList.contains('show'), false, 'a backdrop click closes the dialog');

  const cancel = open();
  harness.elements.desktopServiceEditName.value = 'renamed';
  harness.fire(harness.elements.desktopServiceEditCancel, 'click');
  assertEqual(cancel.classList.contains('show'), false, 'cancel closes the dialog');
  assertEqual(harness.calls.filter(function (c) { return c.method === 'PATCH'; }).length, 0, 'cancel saves nothing');
  const again = open();
  assertEqual(again.classList.contains('show'), true, 'the dialog reopens after closing');
  assertEqual(harness.elements.desktopServiceEditName.value, 'dockerd-a', 'a reopened dialog is prefilled fresh');
  assertEqual(harness.elements.desktopServiceEditToken.value, '', 'a reopened dialog asks for a token again');

  // Enter in the name field saves; an IME-composition Enter does not.
  harness.fire(harness.elements.desktopServiceEditName, 'keydown', { key: 'Enter', isComposing: true });
  assertEqual(harness.calls.filter(function (c) { return c.method === 'PATCH'; }).length, 0, 'an IME-composition Enter does not save');
  harness.fire(harness.elements.desktopServiceEditName, 'keydown', { key: 'Enter' });
  await flush();
  const patches = harness.calls.filter(function (c) { return c.method === 'PATCH' && c.path === '/api/admin/desktop-services/s1'; });
  assertEqual(patches.length, 1, 'Enter in the name field saves');
  assertEqual(JSON.parse(patches[0].body).name, 'dockerd-a', 'the prefilled name is kept');
  assertEqual(harness.elements.desktopServiceEditOverlay.classList.contains('show'), false, 'saving closes the dialog');

  // Enter in the address field saves the same way.
  harness.fire(edit, 'click');
  harness.fire(harness.elements.desktopServiceEditUrl, 'keydown', { key: 'Enter' });
  await flush();
  assertEqual(harness.calls.filter(function (c) { return c.method === 'PATCH' && c.path === '/api/admin/desktop-services/s1'; }).length, 2, 'Enter in the address field saves too');
  assertEqual(harness.elements.desktopServiceEditOverlay.classList.contains('show'), false, 'the dialog closes after the address save');
}

async function testNodeRowNamesItsDesktopService() {
  console.log('  Test: a node row names the desktop service on it');
  const harness = createHarness({
    loadBotTab: true,
    servers: [{ id: 's-node', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', node_online: true, token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }],
    assignments: [{ id: 'a1', scope: 'global', target_id: '', server_id: 's-node' }],
    nodes: [
      { id: 'n1', name: 'lab', online: true, has_desktopd: true, direct_base: 'http://192.168.1.20:18081' },
      { id: 'n2', name: 'ops', online: false, has_desktopd: true }
    ]
  });
  harness.mount();
  await harness.load();
  const html = harness.elements.desktopNodeList.innerHTML;
  assertIncludes(html, '节点 ID n1', 'the node id is shown');
  assertIncludes(html, 'http://192.168.1.20:18081', 'the direct address is shown');
  assertIncludes(html, '桌面服务: lab (已分配)', 'the bound desktop service is named with its state');
  assertIncludes(html, '尚未绑定桌面服务', 'a node with desktopd but no service says so');
}

async function testCapabilityReportNamesTheDeviceKindsAndOffersTheRepair() {
  console.log('  Test: the capability report names the device kinds and offers the missing repair');
  const harness = createHarness({});
  harness.mount();
  await harness.load();
  const check = harness.elements.desktopServerList.querySelectorAll('[data-desktop-capability]')[0];
  assert(!!check, 'the service row offers a capability check');
  harness.fire(check, 'click');
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/s1/capabilities'; })[0];
  assert(!!call, 'the capability report is requested');
  const html = harness.elements.desktopServerList.innerHTML;
  assertIncludes(html, 'Android \u624b\u673a', 'the phone kind is named');
  assertIncludes(html, '\u4e3b\u673a\u6ca1\u6709 binderfs', 'the missing prerequisite is named');
  assertIncludes(html, 'maclaw-redroid:12', 'the image that is missing is named');
  assertIncludes(html, 'data-desktop-repair-target="image"', 'the missing image can be fetched');
  assertIncludes(html, 'data-desktop-repair-target="binder"', 'the binderfs can be mounted');
  assertIncludes(html, '\u5b9e\u65f6', 'the report says it is live');

  const repair = harness.elements.desktopServerList.querySelectorAll('[data-desktop-repair]')[0];
  harness.fire(repair, 'click');
  await flush();
  const repairCall = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/s1/repair'; })[0];
  assert(!!repairCall, 'the repair request is sent');
  assertEqual(repairCall.method, 'POST', 'the repair request is a POST');
  assertEqual(JSON.parse(repairCall.body).target, 'image', 'the repair names what is missing');
  assertEqual(JSON.parse(repairCall.body).image, 'maclaw-redroid:12', 'the repair names the image that is missing');
}

async function testCapabilityOfAServiceThatDoesNotAnswerSaysSo() {
  console.log('  Test: a service that cannot answer says so instead of showing nothing');
  const harness = createHarness({ capabilityError: 'service is unreachable' });
  harness.mount();
  await harness.load();
  const check = harness.elements.desktopServerList.querySelectorAll('[data-desktop-capability]')[0];
  harness.fire(check, 'click');
  await flush();
  const html = harness.elements.desktopServerList.innerHTML;
  assertIncludes(html, '\u8bfb\u53d6\u5931\u8d25', 'the failure is named');
  assertIncludes(html, 'service is unreachable', 'the failure carries the detail');
}

async function testCapabilityReportIsReadWhenTheTabOpens() {
  console.log('  Test: the capability report is read without a click');
  const harness = createHarness({});
  harness.mount();
  await harness.load();
  await flush();
  const call = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/s1/capabilities'; })[0];
  assert(!!call, 'the report is read when the tab opens');
  assertIncludes(harness.elements.desktopServerList.innerHTML, 'Android \u624b\u673a', 'the device kinds are shown right away');
  assertIncludes(harness.elements.desktopServerList.innerHTML, 'data-desktop-repair-target="binder"', 'the missing repair is offered right away');
}

async function testRunningRepairSaysSoOnTheButton() {
  console.log('  Test: a repair that runs shows as running on the button');
  const harness = createHarness({});
  harness.mount();
  await harness.load();
  await flush();
  const repair = harness.elements.desktopServerList.querySelectorAll('[data-desktop-repair]')[0];
  harness.fire(repair, 'click');
  const during = harness.elements.desktopServerList.innerHTML;
  assertIncludes(during, '\u4fee\u590d\u4e2d', 'the running repair says so');
  await flush();
}

async function testCapabilityPanelShowsPerImageStatesAndLocalizedTypes() {
  console.log('  Test: the capability panel localizes Windows/macOS and renders per-image states');
  const harness = createHarness({
    capability: {
      server_id: 's1',
      live: true,
      capabilities: {
        at: '2027-01-02T09:56:56Z',
        docker: { ok: true, version: '29.6.2', arch: 'arm64' },
        isolation: { enabled: true },
        adb: { available: true, version: '1.0' },
        binder: { available: true, path: '/dev/binderfs' },
        desktop_types: [
          { type: 'linux', supported: true },
          { type: 'windows', supported: false, reason: 'Windows image missing' },
          { type: 'macos', supported: true }
        ],
        images: [
          { name: 'maclaw-gui:2', present: true, state: 'present' },
          { name: 'maclaw-win:1', present: false, state: 'failed', detail: 'network timeout' },
          { name: 'maclaw-redroid:12', present: false, state: 'pulling' },
          { name: 'maclaw-macos:1', present: false, state: 'missing' }
        ]
      }
    }
  });
  harness.mount();
  await harness.load();
  await flush();
  const html = harness.elements.desktopServerList.innerHTML;
  assertIncludes(html, 'Windows \u7535\u8111', 'windows type is localized');
  assertIncludes(html, 'macOS \u7535\u8111', 'macos type is localized');
  assertIncludes(html, '\u5df2\u5c31\u7eea', 'present image says ready');
  assertIncludes(html, '\u62c9\u53d6\u5931\u8d25', 'failed image says failed');
  assertIncludes(html, 'network timeout', 'failed image shows detail');
  assertIncludes(html, '\u91cd\u8bd5', 'failed image offers retry');
  assertIncludes(html, '\u62c9\u53d6\u4e2d', 'pulling image says pulling');
  assert(!html.includes('2027-01-02T09:56:56Z<'), 'raw ISO timestamp is formatted in visible text');

  const repairs = harness.elements.desktopServerList.querySelectorAll('[data-desktop-repair]');
  assertEqual(repairs.length, 3, 'each non-ready image has its own repair control');
  const macosBtn = repairs[2];
  assertEqual(macosBtn.getAttribute('data-desktop-repair-image'), 'maclaw-macos:1', 'button targets the specific image');
  harness.fire(macosBtn, 'click');
  const during = harness.elements.desktopServerList.innerHTML;
  const repairingMatches = during.match(/\u4fee\u590d\u4e2d/g) || [];
  assertEqual(repairingMatches.length, 1, 'only the clicked image button shows repairing');
  await flush();
  const repairCall = harness.calls.filter(function (c) { return c.path === '/api/admin/desktop-services/s1/repair'; })[0];
  assertEqual(JSON.parse(repairCall.body).image, 'maclaw-macos:1', 'repair sends the clicked image name');
}
async function testAddingAServiceRunsThroughTheDialog() {
  console.log('  Test: adding a service opens the dialog and POSTs the form');
  const harness = createHarness();
  harness.mount();
  await harness.load();
  // The section is a list plus one button; the form lives in the dialog.
  assertEqual(harness.elements.desktopName, undefined, 'the section keeps no flat add form');
  harness.fire(harness.elements.desktopAdd, 'click');
  const dialog = harness.elements.desktopServiceEditOverlay;
  assert(!!dialog, 'the add dialog is created');
  assertEqual(dialog.classList.contains('show'), true, 'the add dialog opens');
  assertEqual(harness.elements.desktopServiceEditTitle.textContent, '\u6dfb\u52a0\u670d\u52a1', 'the dialog is titled as adding');
  assertEqual(harness.elements.desktopServiceEditName.value, '', 'the name starts empty');
  assertEqual(harness.elements.desktopServiceEditUrl.value, '', 'the address starts empty');
  assertEqual(harness.elements.desktopServiceEditToken.value, '', 'the token starts empty');
  assertEqual(harness.elements.desktopServiceEditImage.value, 'maclaw-gui:2', 'the image default is prefilled');
  assertEqual(harness.elements.desktopServiceEditMemory.value, '3g', 'the memory default is prefilled');
  assertEqual(harness.elements.desktopServiceEditCpus.value, '1.5', 'the cpu default is prefilled');
  assertEqual(harness.elements.desktopServiceEditShm.value, '1g', 'the shared-memory default is prefilled');
  assertEqual(harness.elements.desktopServiceEditNodeField.hidden, true, 'a new service is not asked to bind a node');
  // A new service cannot keep a token: blank is refused, nothing is sent.
  harness.elements.desktopServiceEditName.value = 'lab';
  harness.elements.desktopServiceEditUrl.value = 'http://docker-host:18081';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  assert(!harness.calls.some(function (call) { return call.method === 'POST'; }), 'a blank token refuses the save');
  assertEqual(dialog.classList.contains('show'), true, 'a refused save keeps the dialog open');
  // Filling the token POSTs the service without a node binding.
  harness.elements.desktopServiceEditToken.value = 'secret';
  harness.fire(harness.elements.desktopServiceEditSave, 'click');
  await flush();
  const posts = harness.calls.filter(function (call) { return call.method === 'POST' && call.path === '/api/admin/desktop-services'; });
  assertEqual(posts.length, 1, 'the dialog POSTs the new service');
  const body = JSON.parse(posts[0].body);
  assertEqual(body.name, 'lab', 'the name is sent');
  assertEqual(body.base_url, 'http://docker-host:18081', 'the address is sent');
  assertEqual(body.access_token, 'secret', 'the token is sent');
  assertEqual(body.node_id, undefined, 'no node binding rides along');
  assertEqual(body.image, 'maclaw-gui:2', 'the image default is sent');
  assertEqual(dialog.classList.contains('show'), false, 'a saved add closes the dialog');
  // A reopened dialog starts fresh.
  harness.fire(harness.elements.desktopAdd, 'click');
  assertEqual(harness.elements.desktopServiceEditName.value, '', 'a reopened add dialog starts with an empty name');
  assertEqual(harness.elements.desktopServiceEditToken.value, '', 'a reopened add dialog asks for the token again');
  harness.fire(harness.elements.desktopServiceEditCancel, 'click');
  assertEqual(dialog.classList.contains('show'), false, 'cancel closes the dialog');
  assertEqual(posts.length, 1, 'cancel sends nothing');
}

async function testNodeSettingsReportsNodeIsolationState() {
  console.log('  Test: the node dialog reports the node user-isolation state read-only');
  const harness = createHarness({
    servers: [
      { id: 's1', name: 'lab', base_url: 'http://desktopd.n1.node.invalid', node_id: 'n1', token_set: true, image: 'maclaw-gui:1', memory: '3g', cpus: '1.5', shm_size: '1g' }
    ],
    nodes: [
      { id: 'n1', name: 'lab', online: true, has_desktopd: true },
      { id: 'n2', name: 'bare', online: true, has_srv: true }
    ],
    capability: { server_id: 's1', live: true, capabilities: { isolation: { enabled: false } } }
  });
  harness.mount();
  await harness.load();
  const openNode = function (nodeId) {
    const btns = harness.elements.desktopNodeList.querySelectorAll('[data-node-settings]');
    const btn = btns.filter(function (b) { return b.getAttribute('data-node-settings') === nodeId; })[0];
    harness.fire(harness.elements.desktopNodeList, 'click', { target: btn });
    return harness.elements.desktopNodeSettingsOverlay;
  };
  // A node with a bound desktop service reads that service's own report:
  // isolation off renders as 未开启, using the same words as the capability view.
  const overlay = openNode('n1');
  assertIncludes(overlay.innerHTML, 'desktopNodeEditIsolation', 'the dialog carries an isolation row');
  assertEqual(harness.elements.desktopNodeEditIsolation.textContent, '\u672a\u5f00\u542f', 'a bound node reports isolation off');
  harness.fire(overlay, 'click', { target: overlay });
  assertEqual(harness.elements.desktopNodeSettingsOverlay.classList.contains('show'), false, 'the dialog closed');
  // A node with no bound desktop service has nothing to report: the row says so
  // instead of guessing, and the save payload is unchanged (no isolation field).
  openNode('n2');
  assertEqual(harness.elements.desktopNodeEditIsolation.textContent, '\u672a\u62a5\u544a', 'a bare node shows not-reported');
  harness.fire(harness.elements.desktopNodeEditSave, 'click');
  await flush();
  const save = harness.calls.filter(function (c) { return c.path === '/api/admin/bots/nodes/n2/settings'; })[0];
  assertEqual(save && JSON.stringify(JSON.parse(save.body)), JSON.stringify({ name: 'bare', owner_user_id: '', direct_base: '' }), 'the save does not invent an isolation field');
}

async function testIntranetNodeCodeUsesReadonlyInputAndCopyButton() {
  console.log('  Test: intranet registration code displays in a read-only input with a copy button');
  const copied = [];
  const harness = createHarness({
    nodes: [{ id: 'n1', name: '177-win', online: true, has_desktopd: true, has_srv: false }],
    issuedCode: 'F3FEC6CA7765B5FB',
    rotatedCode: '9988776655443322'
  });
  harness.context.navigator = {
    clipboard: {
      writeText: function (val) {
        copied.push(val);
        return Promise.resolve();
      }
    }
  };
  harness.mount();
  await harness.load();
  const hostHtml = harness.elements.botDesktopHost.innerHTML;
  assertIncludes(hostHtml, 'id="desktopNodeCodeValue"', 'a dedicated input element is mounted for the code');
  assertIncludes(hostHtml, 'readonly', 'the registration code input is read-only');
  assertIncludes(hostHtml, 'id="desktopNodeCodeCopy"', 'a copy button is mounted next to the code');
  assertIncludes(hostHtml, 'id="desktopNodeCodeOut" hidden', 'code output starts hidden in markup');
  harness.elements.desktopNodeCodeOut.hidden = true;

  harness.elements.desktopNodeName.value = '177-win';
  harness.fire(harness.elements.desktopNodeCode, 'click');
  await flush();
  assertEqual(harness.elements.desktopNodeCodeOut.hidden, false, 'code output becomes visible after issuing');
  assertEqual(harness.elements.desktopNodeCodeValue.value, 'F3FEC6CA7765B5FB', 'issued code is placed into the read-only input');
  assertEqual(harness.elements.desktopNodeCodeCopy.textContent, '\u590d\u5236', 'copy button shows Copy label');

  let selected = 0;
  harness.elements.desktopNodeCodeValue.select = function () { selected += 1; };
  harness.fire(harness.elements.desktopNodeCodeValue, 'click');
  assertEqual(selected, 1, 'clicking the read-only input selects its text for manual copy');

  harness.fire(harness.elements.desktopNodeCodeCopy, 'click');
  await flush();
  assertEqual(copied.length, 1, 'clicking copy writes to clipboard');
  assertEqual(copied[0], 'F3FEC6CA7765B5FB', 'clipboard receives the exact registration code');
  assertEqual(harness.elements.desktopNodeCodeCopy.textContent, '\u5df2\u590d\u5236', 'copy button reflects copied state');
  assert(harness.toasts.some(function (t) { return t.kind === 'success' && t.msg === '\u6ce8\u518c\u7801\u5df2\u590d\u5236'; }), 'success toast confirms copy');

  // Rotating a node secret populates the same read-only input and resets the copy label.
  const rotateBtn = { getAttribute: function (k) { return k === 'data-node-rotate' ? 'n1' : null; } };
  harness.fire(harness.elements.desktopNodeList, 'click', { target: rotateBtn });
  await flush();
  assertEqual(harness.elements.desktopNodeCodeValue.value, '9988776655443322', 'rotated code replaces the input value');
  assertEqual(harness.elements.desktopNodeCodeCopy.textContent, '\u590d\u5236', 'copy button label resets for the new code');

  // Fallback path when navigator.clipboard rejects or is unavailable uses execCommand('copy').
  harness.context.navigator = {
    clipboard: {
      writeText: function () { return Promise.reject(new Error('denied')); }
    }
  };
  let execCopied = 0;
  harness.context.document.execCommand = function (cmd) {
    if (cmd === 'copy') { execCopied += 1; return true; }
    return false;
  };
  harness.fire(harness.elements.desktopNodeCodeCopy, 'click');
  await flush();
  assertEqual(execCopied, 1, 'fallback copies via execCommand when clipboard API rejects');
  // Re-issue to clear the pending button-label reset timer so Node exits immediately.
  harness.fire(harness.elements.desktopNodeCode, 'click');
  await flush();
}

Promise.resolve()
  .then(testRelayHintShowsWhenTheDesktopIsOnAnotherNode)
  .then(testEditingANodeKeepsItsVirtualAddress)
  .then(testAddingAServiceRunsThroughTheDialog)
  .then(testServiceCardShowsPictureOriginAndStatus)
  .then(testCapabilityReportIsReadWhenTheTabOpens)
  .then(testCapabilityReportNamesTheDeviceKindsAndOffersTheRepair)
  .then(testCapabilityOfAServiceThatDoesNotAnswerSaysSo)
  .then(testRunningRepairSaysSoOnTheButton)
  .then(testCapabilityPanelShowsPerImageStatesAndLocalizedTypes)
  .then(testCheckButtonExplainsTheService)
  .then(testServiceEditBindsAndUnbindsANode)
  .then(testServiceEditDialogClosesWithoutSaving)
  .then(testNodeRowNamesItsDesktopService)
  .then(testIntranetNodesStayHiddenUntilTheFeatureIsOn)
  .then(testIntranetNodeListShowsStatusCapabilityAndVersion)
  .then(testIntranetNodeCodeUsesReadonlyInputAndCopyButton)
  .then(testIntranetNodeNamesTheRegistrant)
  .then(testNodeSettingsEditsNameAndOwnership)
  .then(testNodeSettingsTurnsTheNodeSrvIntoTheServiceNode)
  .then(testNodeSettingsLeavesTheNodeSrvAloneWhenTheSwitchIsUntouched)
  .then(testNodeSettingsReportsAStoppedNodeSrv)
  .then(testNodeSettingsAsksForAnAccountBeforeTheNodeSrv)
  .then(testNodeSettingsReportsNodeIsolationState)
  .then(testNodeSettingsWarnsAboutANodeWithoutDesktop)
  .then(testNodeSettingsDialogClosesWithoutSaving)
  .then(testNodeBackedServiceAndUserShowHostOnlineState)
  .then(testUserListCarriesOnlyAuthorizedUsers)
  .then(testUserListEmptyShowsTheAssignmentHint)
  .then(testDesktopListShowsEveryType)
  .then(testButtonsFollowTheDesktopType)
  .then(testViewRequestCarriesTheDesktopTarget)
  .then(testViewButtonFollowsStopButton)
  .then(testViewOpensFramedDesktop)
  .then(testCloseButtonDropsTheFrame)
  .then(testEscapeClosesTheViewer)
  .then(testBackdropClickClosesTheViewer)
  .then(testViewRefusesAnUnsafeAddress)
  .then(testClosingWhileLoadingDoesNotReopen)
  .then(testSecondClickKeepsTheSession)
  .then(testSwitchingUserOpensThatDesktop)
  .then(function () {
    console.log('desktop-tab tests: ' + passed + ' passed, ' + failed + ' failed');
    if (failed) process.exit(1);
  })
  .catch(function (err) {
    console.error(err);
    process.exit(1);
  });
