/*
 * Bot access picker tests.
 * Run with: node hub/web/admin/bot-tab.test.js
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

function assertIncludes(haystack, needle, message) {
  if (String(haystack || '').indexOf(needle) !== -1) passed += 1;
  else {
    failed += 1;
    console.error('  FAIL:', message, '| missing:', JSON.stringify(needle));
  }
}

function assertNotIncludes(haystack, needle, message) {
  if (String(haystack || '').indexOf(needle) === -1) passed += 1;
  else {
    failed += 1;
    console.error('  FAIL:', message, '| should not include:', JSON.stringify(needle));
  }
}

function attrValues(html, name) {
  const re = new RegExp(name + '="([^"]*)"', 'g');
  const out = [];
  let match;
  while ((match = re.exec(String(html || '')))) out.push(match[1]);
  return out;
}

async function flush() {
  for (let i = 0; i < 40; i += 1) {
    await new Promise(function (resolve) { setImmediate(resolve); });
  }
}

function createHarness(options) {
  const opts = options || {};
  const elements = Object.create(null);
  const calls = [];
  const toasts = [];
  const settings = {
    base_url: 'http://maclaw.example',
    token_set: true,
    admin_secret_set: false,
    bots: [],
    grants: []
  };
  const groups = opts.groups || {
    tree: {
      id: 'root',
      name: 'Company',
      children: [
        { id: 'dept-finance', name: 'Finance', children: [] },
        {
          id: 'dept-research',
          name: 'Research',
          children: [
            { id: 'dept-platform', name: 'Platform', children: [] }
          ]
        }
      ]
    }
  };
  const users = opts.users || {
    users: [
      { id: 'u_alice', email: 'alice@example.com' },
      { id: 'u_carol', email: 'carol@example.com', emails: ['carol.alt@example.com'] }
    ]
  };
  const members = opts.members || {
    root: [],
    'dept-finance': ['alice@example.com', 'ghost@example.com', 'alice@example.com'],
    'dept-research': [],
    'dept-platform': ['carol@example.com']
  };
  let failGroups = !!opts.failGroups;
  let financeFails = opts.failFinanceOnce ? 1 : 0;
  let releaseUsers = function () {};
  const usersGate = opts.delayUsers ? new Promise(function (resolve) { releaseUsers = resolve; }) : Promise.resolve();
  let releaseSettings = function () {};
  const settingsGate = opts.delaySettings ? new Promise(function (resolve) { releaseSettings = resolve; }) : Promise.resolve();
  let releaseModels = function () {};
  const modelsGate = opts.modelsGate ? new Promise(function (resolve) { releaseModels = resolve; }) : Promise.resolve();
  let releaseVision = function () {};
  const visionGate = opts.visionGate ? new Promise(function (resolve) { releaseVision = resolve; }) : Promise.resolve();
  let releaseForceDelete = function () {};
  const forceDeleteGate = opts.delayForceDelete ? new Promise(function (resolve) { releaseForceDelete = resolve; }) : Promise.resolve();

  function registerIds(html, parent) {
    const re = /id="([^"]+)"/g;
    let match;
    while ((match = re.exec(html))) {
      if (!elements[match[1]]) {
        elements[match[1]] = createElement(match[1]);
        elements[match[1]].parentElement = parent;
      }
    }
  }

  function createElement(id) {
    const el = {
      id: id || '',
      dataset: {},
      style: {},
      className: '',
      value: '',
      placeholder: '',
      checked: false,
      disabled: false,
      hidden: false,
      readOnly: false,
      textContent: '',
      parentElement: null,
      attrs: {},
      listeners: {},
      _html: '',
      classList: {
        _set: [],
        add: function (name) { if (this._set.indexOf(name) === -1) this._set.push(name); },
        remove: function (name) { const at = this._set.indexOf(name); if (at >= 0) this._set.splice(at, 1); },
        contains: function (name) { return this._set.indexOf(name) !== -1; }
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
        this.childNodes = this.childNodes || [];
        this.childNodes.push(child);
        child.parentElement = this;
        if (child.id) elements[child.id] = child;
        return child;
      },
      querySelectorAll: function () { return []; },
      focus: function () {}
    };
    Object.defineProperty(el, 'innerHTML', {
      configurable: true,
      get: function () { return el._html; },
      set: function (html) {
        el._html = String(html || '');
        registerIds(el._html, el);
      }
    });
    return el;
  }

  elements['tab-bots'] = createElement('tab-bots');
  const document = {
    readyState: 'complete',
    activeElement: null,
    body: createElement('body'),
    createElement: function (tag) { return createElement(tag); },
    getElementById: function (id) { return elements[id] || null; },
    querySelectorAll: function () { return []; },
    addEventListener: function () {},
    removeEventListener: function () {}
  };

  function api(url, request) {
    calls.push({ path: url, body: request && request.body, method: request && request.method });
    if (url === '/api/admin/bots/settings') {
      if (request && request.method === 'PUT') return Promise.resolve(settings);
      return settingsGate.then(function () { return settings; });
    }
    if (url === '/api/admin/bots/llm' && request && request.method === 'PUT') {
      const body = JSON.parse(request.body);
      const previous = settings.llm && Array.isArray(settings.llm.providers) ? settings.llm.providers : [];
      settings.llm = {
        default_service_group: 'maclaw_official_group',
        current: body.current || 'maclaw_official_group',
        providers: (body.providers || []).map(function (item) {
          const prior = previous.filter(function (saved) { return saved.id === item.id; })[0];
          return {
            id: item.id,
            name: item.name,
            protocol: item.protocol,
            url: item.url,
            model: item.model,
            key_set: !!item.key || !!(prior && prior.key_set)
          };
        }),
        roles: body.roles || { foreground: { mode: 'inherit' }, background: { mode: 'inherit' }, computer_use: { mode: 'inherit' }, grounder: { mode: 'unused' } }
      };
      return Promise.resolve(settings);
    }
    if (url === '/api/admin/security/groups') {
      if (failGroups) return Promise.reject(new Error('tree down'));
      return Promise.resolve(groups);
    }
    if (url === '/api/admin/users') return usersGate.then(function () { return users; });
    const memberPath = String(url || '').match(/^\/api\/admin\/security\/groups\/([^/]+)\/members$/);
    if (memberPath) {
      const groupId = decodeURIComponent(memberPath[1]);
      if (groupId === 'dept-finance' && financeFails) {
        financeFails -= 1;
        return Promise.reject(new Error('members down'));
      }
      return Promise.resolve({ members: members[groupId] || [] });
    }
    if (url === '/api/admin/bots/connection/test') {
      if (opts.testError) return Promise.reject(new Error(opts.testError));
      return Promise.resolve({ ok: true, instance_count: 3 });
    }
    if (url === '/api/admin/desktop-services/desktops' || url === '/api/admin/desktop-services/desktops/stop') {
      if (opts.failDesktop) return Promise.reject(new Error('no docker service is assigned to this user'));
      return Promise.resolve({ server_name: 'dockerd-a', status: 'running', user_id: 'u_alice' });
    }
    if (url === '/api/admin/desktop-services') {
      return Promise.resolve({
        servers: [{ id: 's1', name: 'dockerd-a', base_url: 'http://docker-host:18081', token_set: true, image: 'maclaw-gui:1', memory: '2500m', cpus: '1.5', shm_size: '512m' }],
        assignments: [{ id: 'a1', scope: 'department', target_id: 'dept-finance', server_id: 's1' }],
        users: [{ id: 'u_alice', label: 'alice@example.com' }]
      });
    }
    if (request && request.method === 'PATCH' && /^\/api\/admin\/bots\/grants\//.test(url)) {
      if (opts.failGrantPatch) return Promise.reject(new Error('cap rejected'));
      const id = decodeURIComponent(String(url).split('/').pop());
      const body = JSON.parse(request.body);
      const grant = settings.grants.filter(function (item) { return item.id === id; })[0];
      if (!grant) return Promise.reject(new Error('missing grant'));
      grant.desktop_bot_limit = body.desktop_bot_limit;
      return Promise.resolve(grant);
    }
    if (url === '/api/admin/bots/grants' && request && request.method === 'POST') {
      const body = JSON.parse(request.body);
      settings.grants.push({ id: 'g' + settings.grants.length, scope: body.scope, target_id: body.target_id });
      return Promise.resolve({ id: 'g' + (settings.grants.length - 1) });
    }
    if (url === '/api/admin/bots/llm/models' && request && request.method === 'POST') {
      if (opts.modelsError) return Promise.reject(new Error(opts.modelsError));
      if (opts.modelsGate) return modelsGate.then(function () { return { models: opts.modelsResult || [{ id: 'deepseek-chat', name: 'DeepSeek Chat' }, { id: 'deepseek-flash', name: 'DeepSeek Flash' }] }; });
      return Promise.resolve({ models: opts.modelsResult || [{ id: 'deepseek-chat', name: 'DeepSeek Chat' }, { id: 'deepseek-flash', name: 'DeepSeek Flash' }] });
    }
    if (url === '/api/admin/bots/llm/vision' && request && request.method === 'POST') {
      if (opts.visionError) return Promise.reject(new Error(opts.visionError));
      if (opts.visionGate) return visionGate.then(function () { return opts.visionResult || settings; });
      return Promise.resolve(opts.visionResult || settings);
    }
    if (url === '/api/admin/bots/servers') {
      return Promise.resolve({ servers: opts.servers || [] });
    }
    const move = String(url || '').match(/^\/api\/admin\/bots\/([^/]+)\/move$/);
    if (move && request && request.method === 'POST') {
      if (opts.moveError) return Promise.reject(new Error(opts.moveError));
      const id = decodeURIComponent(move[1]);
      const body = JSON.parse(request.body || '{}');
      settings.bots = (settings.bots || []).map(function (bot) {
        if (!bot || bot.id !== id) return bot;
        const moved = Object.assign({}, bot);
        moved.node_id = body.node_id || '';
        moved.instance_id = 'inst-moved';
        return moved;
      });
      return Promise.resolve({ from_node_id: '', to_node_id: body.node_id || '', history_stays: true });
    }
    const forceDelete = String(url || '').match(/^\/api\/admin\/bots\/([^/]+)\/force-delete$/);
    if (forceDelete && request && request.method === 'POST') {
      const id = decodeURIComponent(forceDelete[1]);
      return forceDeleteGate.then(function () {
        settings.bots = (settings.bots || []).filter(function (bot) { return bot && bot.id !== id; });
        return { status: 'deleted', instance_removed: opts.forceInstanceRemoved === true };
      });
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

  vm.runInContext(fs.readFileSync(path.join(__dirname, 'admin-tabs.js'), 'utf8'), context, { filename: 'admin-tabs.js' });
  vm.runInContext(fs.readFileSync(path.join(__dirname, 'bot-tab.js'), 'utf8'), context, { filename: 'bot-tab.js' });
  if (opts.loadDesktop) vm.runInContext(fs.readFileSync(path.join(__dirname, 'desktop-tab.js'), 'utf8'), context, { filename: 'desktop-tab.js' });

  function click(attr, value) {
    const tree = elements.botOrgTree;
    const target = {
      id: attr ? '' : 'botOrgReload',
      parentElement: tree,
      getAttribute: function (name) { return name === attr ? value : null; }
    };
    (tree.listeners.click || []).forEach(function (fn) { fn({ target: target }); });
  }

  return {
    elements: elements,
    calls: calls,
    toasts: toasts,
    settings: settings,
    context: context,
    click: click,
    succeedGroups: function () { failGroups = false; },
    releaseUsers: function () { releaseUsers(); },
    releaseSettings: function () { releaseSettings(); },
    releaseModels: function () { releaseModels(); },
    releaseVision: function () { releaseVision(); },
    releaseForceDelete: function () { releaseForceDelete(); },
    open: function () { return context.AdminTabRegistry.getTab('bots').onOpen(); }
  };
}

async function testPickerSelectsDepartmentAndUser() {
  console.log('  Test: organization picker adds department and user grants');
  const harness = createHarness();
  await harness.open();
  await flush();
  const panel = harness.elements['tab-bots']._html;
  const tree = harness.elements.botOrgTree._html;
  assertNotIncludes(panel, 'botDepartmentId', 'removes department id input');
  assertNotIncludes(panel, 'botUserId', 'removes user id input');
  assertIncludes(tree, 'Company', 'shows organization root');
  assertIncludes(tree, 'Finance', 'shows child department');
  assertIncludes(tree, 'data-org-add-dept="dept-finance"', 'department action uses the group id');
  assertNotIncludes(tree, 'alice@example.com', 'does not list people before the department is opened');

  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  const opened = harness.elements.botOrgTree._html;
  assert(attrValues(opened, 'data-org-add-user').join(',') === 'u_alice', 'user action uses the Hub user id');
  assertIncludes(opened, 'alice@example.com', 'shows the member email');
  assertIncludes(opened, '\u672a\u7ed1\u5b9a\u8d26\u53f7', 'marks a member who has no Hub account');
  assertNotIncludes(opened, 'data-org-add-user=""', 'does not grant an unbound member');

  harness.click('data-org-add-user', 'u_alice');
  await flush();
  const userPosts = harness.calls.filter(function (call) {
    return call.path === '/api/admin/bots/grants' && call.body && call.body.indexOf('"scope":"user"') !== -1;
  });
  assert(userPosts.length === 1, 'posts one user grant');
  assertIncludes(userPosts[0].body, '"target_id":"u_alice"', 'posts the user id rather than the email');
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_alice"', 'keeps the user action');
  assertIncludes(harness.elements.botOrgTree._html, 'disabled', 'marks the selected user as enabled');
  assertIncludes(harness.elements.botGrants._html, 'alice@example.com', 'lists the enabled user by email');

  harness.click('data-org-add-user', 'u_alice');
  await flush();
  assert(harness.calls.filter(function (call) {
    return call.path === '/api/admin/bots/grants' && call.body && call.body.indexOf('"target_id":"u_alice"') !== -1;
  }).length === 1, 'does not add the same user twice');

  harness.click('data-org-add-dept', 'dept-finance');
  await flush();
  const deptPosts = harness.calls.filter(function (call) {
    return call.path === '/api/admin/bots/grants' && call.body && call.body.indexOf('"scope":"department"') !== -1;
  });
  assert(deptPosts.length === 1, 'posts one department grant');
  assertIncludes(deptPosts[0].body, '"target_id":"dept-finance"', 'posts the department id from the tree');
  assertIncludes(harness.elements.botGrants._html, 'Company / Finance', 'lists the department by its organization path');

  const memberCallsBefore = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  harness.elements.botOrgFilter.value = 'carol.alt@example.com';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_carol"', 'search finds an account from the user directory');
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com / carol.alt@example.com', 'shows the alias that was typed next to the account');
  assertIncludes(harness.elements.botOrgTree._html, '\u5339\u914d\u7684\u8d26\u53f7', 'labels accounts that match outside the open departments');
  assertNotIncludes(harness.elements.botOrgTree._html, '\u6ca1\u6709\u5339\u914d', 'does not flash a no-match message');
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'search hides people who do not match');
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  const memberCallsAfter = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  assert(memberCallsAfter === memberCallsBefore, 'an account search does not load every department');

  const name = { id: '', parentElement: null, getAttribute: function () { return null; } };
  const row = {
    id: '',
    parentElement: harness.elements.botOrgTree,
    getAttribute: function (attr) { return attr === 'data-org-toggle' ? 'dept-finance' : null; }
  };
  name.parentElement = row;
  harness.elements.botOrgFilter.value = '';
  harness.elements.botOrgFilter.listeners.input[0]();
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'clearing search restores the departments that were already open');
  assertNotIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'clearing search closes departments the search had opened');
  harness.elements.botOrgTree.listeners.click[0]({ target: name });
  await flush();
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'clicking the department name collapses it');
}

async function testAccountSearchIgnoresSharedDomain() {
  console.log('  Test: an account search matches the mailbox name, not the shared domain or internal id');
  const users = [];
  for (let i = 0; i < 51; i += 1) {
    const n = String(i).padStart(2, '0');
    users.push({ id: 'u_aa' + n, email: 'aa' + n + '@example.com' });
  }
  users.push({ id: 'u_alice', email: 'alice@example.com' });
  const harness = createHarness({ users: { users: users } });
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'example';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertNotIncludes(harness.elements.botOrgTree._html, 'data-org-add-user=', 'does not list every account that shares a domain');
  assertIncludes(harness.elements.botOrgTree._html, '\u6ca1\u6709\u5339\u914d', 'says nothing matched');
  harness.elements.botOrgFilter.value = 'u_';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertNotIncludes(harness.elements.botOrgTree._html, 'data-org-add-user=', 'does not list accounts from a partial internal id');
  harness.elements.botOrgFilter.value = 'aa';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_aa00"', 'shows an account whose mailbox starts with the query');
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'hides a mailbox that does not start with the query');
  assertIncludes(harness.elements.botOrgTree._html, '\u53ea\u663e\u793a\u4e86\u524d 50 \u4e2a\u8d26\u53f7', 'says only the first accounts are shown');
  const buttons = attrValues(harness.elements.botOrgTree._html, 'data-org-add-user');
  assert(buttons.length === 50, 'caps the account list at 50');
}

async function testPhoneSearchFindsFormattedNumber() {
  console.log('  Test: a phone search finds a formatted number and ignores a short country code');
  const harness = createHarness({
    users: { users: [
      { id: 'u_ping', email: 'ping@example.com', phone: '+86 13800138000' },
      { id: 'u_room', email: 'room1380@example.com' }
    ] }
  });
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = '13800138000';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_ping"', 'finds the account from the phone digits');
  assertIncludes(harness.elements.botOrgTree._html, 'ping@example.com / +86 13800138000', 'shows the phone next to the account');
  harness.elements.botOrgFilter.value = '86';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertNotIncludes(harness.elements.botOrgTree._html, 'u_ping', 'does not match every number from the country code');
  harness.elements.botOrgFilter.value = '+86';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertNotIncludes(harness.elements.botOrgTree._html, 'u_ping', 'does not match every number from a written country code');
  harness.elements.botOrgFilter.value = 'room1380';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_room"', 'finds the mailbox that starts with those letters');
  assertNotIncludes(harness.elements.botOrgTree._html, 'u_ping', 'does not treat digits inside a mailbox as a phone search');
}

async function testDepartmentSearchSkipsOtherMembers() {
  console.log('  Test: a department search does not load every other department');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'Finance';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  const researchCalls = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-research/members') !== -1 || call.path.indexOf('/dept-platform/members') !== -1;
  });
  assert(researchCalls.length === 0, 'does not fetch members outside the matched department');
  assertIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'shows people in the matched department');
  assertNotIncludes(harness.elements.botOrgTree._html, 'Research', 'hides departments that do not match');
}

async function testParentSearchShowsNestedPeople() {
  console.log('  Test: a department search includes people in child departments');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'Research';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  const financeCalls = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-finance/members') !== -1;
  });
  assert(financeCalls.length === 0, 'does not scan unrelated departments');
  assert(harness.calls.some(function (call) {
    return call.path.indexOf('/dept-platform/members') !== -1;
  }), 'loads the child department under the matched name');
  assertIncludes(harness.elements.botOrgTree._html, 'data-org-add-user="u_carol"', 'shows a person who belongs to a child department');
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'hides people outside the matched department');

  harness.click('data-org-toggle', 'dept-research');
  await flush();
  assertNotIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'collapsing during search stays collapsed');
  harness.click('data-org-toggle', 'dept-research');
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'opening the department during search shows its people again');
}

async function testShortQueryDoesNotScanMembers() {
  console.log('  Test: one letter filters names without loading the organization');
  const harness = createHarness();
  await harness.open();
  await flush();
  const before = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  harness.elements.botOrgFilter.value = 'a';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  const after = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  assert(after === before, 'does not fetch members for a single letter');
  assertIncludes(harness.elements.botOrgTree._html, 'Finance', 'shows a department whose name contains the letter');
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'does not list people before a real search');
}

async function testSearchSurvivesRefresh() {
  console.log('  Test: opening the tab again keeps the current search');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'Research';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'search finds the nested person');
  const financeBefore = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-finance/members') !== -1;
  }).length;
  await harness.open();
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'the same person is still shown after refresh');
  const financeAfter = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-finance/members') !== -1;
  }).length;
  assert(financeAfter === financeBefore, 'refresh does not scan departments outside the search');
}

async function testDepartmentSearchShowsLoading() {
  console.log('  Test: a department search says it is loading people before they arrive');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'Research';
  harness.elements.botOrgFilter.listeners.input[0]();
  assertIncludes(harness.elements.botOrgTree._html, '\u6b63\u5728\u52a0\u8f7d\u6210\u5458', 'shows a loading state under the matched department');
  assertNotIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'does not show people before the search runs');
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'shows the nested person after loading');
  assertNotIncludes(harness.elements.botOrgTree._html, '\u6b63\u5728\u52a0\u8f7d\u6210\u5458', 'removes the loading state once people arrive');
}

async function testCollapsedDepartmentIsNotRefetched() {
  console.log('  Test: a closed department is not fetched again when the tab reopens');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  const before = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-finance/members') !== -1;
  }).length;
  assert(before === 1, 'loads the department once when it is opened');
  await harness.open();
  await flush();
  const after = harness.calls.filter(function (call) {
    return call.path.indexOf('/dept-finance/members') !== -1;
  }).length;
  assert(after === before, 'does not load a department that was closed');
}

async function testCompositionDoesNotSearchEarly() {
  console.log('  Test: an IME composition does not search until the word is chosen');
  const harness = createHarness();
  await harness.open();
  await flush();
  const before = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  harness.elements['tab-bots']._org.composing = true;
  harness.elements.botOrgFilter.value = 'ca';
  harness.elements.botOrgFilter.listeners.input[0]({ isComposing: true });
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  const during = harness.calls.filter(function (call) { return call.path.indexOf('/members') !== -1; }).length;
  assert(during === before, 'does not fetch members while a word is being composed');
  assertIncludes(harness.elements.botOrgTree._html, 'Finance', 'keeps the full tree during composition');
  harness.elements['tab-bots']._org.composing = false;
  harness.elements.botOrgFilter.value = 'Research';
  harness.elements.botOrgFilter.listeners.compositionend[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'searches after the composed word is committed');
}

async function testWideDepartmentSearchStaysBounded() {
  console.log('  Test: a wide department search leaves departments past the limit closed');
  const children = [];
  const memberMap = { root: [], labs: [] };
  const userList = [];
  for (let i = 0; i < 85; i += 1) {
    const id = 'squad-' + String(i).padStart(2, '0');
    children.push({ id: id, name: 'Squad ' + String(i).padStart(2, '0'), children: [] });
    const email = 'person' + String(i).padStart(2, '0') + '@example.com';
    memberMap[id] = [email];
    userList.push({ id: 'u_' + id, email: email });
  }
  const harness = createHarness({
    groups: {
      tree: {
        id: 'root',
        name: 'Company',
        children: [{ id: 'labs', name: 'Labs', children: children }]
      }
    },
    users: { users: userList },
    members: memberMap
  });
  await harness.open();
  await flush();
  harness.elements.botOrgFilter.value = 'Labs';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  for (let n = 0; n < 40; n += 1) await flush();
  const html = harness.elements.botOrgTree._html;
  assertIncludes(html, 'person00@example.com', 'shows a person from a child department inside the limit');
  assertIncludes(html, 'data-org-toggle="squad-84" aria-expanded="false"', 'keeps a department past the limit closed');
  assertNotIncludes(html, 'person84@example.com', 'does not show people from a department that was not loaded');
  assertIncludes(html, '\u53ea\u641c\u7d22\u4e86\u524d\u9762\u4e00\u90e8\u5206\u90e8\u95e8', 'says only part of the organization was searched');
  assert(!harness.calls.some(function (call) {
    return call.path.indexOf('/squad-84/members') !== -1;
  }), 'does not fetch a department past the limit');
  harness.click('data-org-toggle', 'squad-84');
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'person84@example.com', 'opening that department loads its people');

  const callsAfterOpen = harness.calls.filter(function (call) {
    return call.path.indexOf('/members') !== -1;
  }).length;
  harness.elements.botOrgFilter.value = 'Lab';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  for (let n = 0; n < 10; n += 1) await flush();
  const callsAfterRetype = harness.calls.filter(function (call) {
    return call.path.indexOf('/members') !== -1;
  }).length;
  assert(callsAfterRetype === callsAfterOpen, 'typing a shorter prefix does not load the next batch of departments');
  assert(harness.calls.filter(function (call) {
    return call.path.indexOf('/squad-83/members') !== -1;
  }).length === 0, 'departments past the first window stay unloaded');
}

async function testMemberLoadRetries() {
  console.log('  Test: a failed member load can be retried');
  const harness = createHarness({ failFinanceOnce: true });
  await harness.open();
  await flush();
  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, '\u6210\u5458\u52a0\u8f7d\u5931\u8d25', 'shows the member load failure');
  assertNotIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'does not treat a failure as an empty department');
  harness.click('data-org-toggle', 'dept-finance');
  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'opening the department again loads its people');
}

async function testReopenRefreshesDirectory() {
  console.log('  Test: opening the tab again refreshes the organization');
  const harness = createHarness();
  await harness.open();
  await flush();
  const first = harness.calls.filter(function (call) { return call.path === '/api/admin/security/groups'; }).length;
  await harness.open();
  await flush();
  const second = harness.calls.filter(function (call) { return call.path === '/api/admin/security/groups'; }).length;
  assert(first === 1, 'loads the organization once on the first visit');
  assert(second === 2, 'loads the organization again when the tab is opened again');
}

async function testSearchRestoresTheTree() {
  console.log('  Test: clearing a search restores the departments that were open');
  const harness = createHarness();
  await harness.open();
  await flush();
  harness.click('data-org-toggle', 'dept-finance');
  await flush();
  harness.elements.botOrgFilter.value = 'Research';
  harness.elements.botOrgFilter.listeners.input[0]();
  await new Promise(function (resolve) { setTimeout(resolve, 280); });
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'search opens the matching department');
  harness.elements.botOrgFilter.value = '';
  harness.elements.botOrgFilter.listeners.input[0]();
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'alice@example.com', 'keeps a department that was open before the search');
  assertNotIncludes(harness.elements.botOrgTree._html, 'carol@example.com', 'closes departments that the search opened');
}

async function testAssignmentLabelFollowsDirectory() {
  console.log('  Test: a Docker assignment shows the department path after the directory loads');
  const harness = createHarness({ delayUsers: true, loadDesktop: true });
  const pending = harness.open();
  await flush();
  assertIncludes(harness.elements.desktopAssignList._html, 'dept-finance', 'shows the department id until the directory is ready');
  harness.releaseUsers();
  await pending;
  await flush();
  assertIncludes(harness.elements.desktopAssignList._html, 'Company / Finance', 'replaces the department id with its path');
  assertNotIncludes(harness.elements.desktopAssignList._html, 'dept-finance', 'does not keep the raw department id');
}

async function testConnectionAndDockerUrls() {
  console.log('  Test: Docker forms reject an empty or non-http address');
  const harness = createHarness({ loadDesktop: true });
  await harness.open();
  await flush();
  function puts() {
    return harness.calls.filter(function (call) {
      return call.method === 'PUT' || (call.method === 'POST' && call.path === '/api/admin/desktop-services');
    });
  }
  // Adding a service happens in the dialog now: the add button opens it.
  harness.elements.desktopAdd.listeners.click[0]();
  harness.elements.desktopServiceEditSave.listeners.click[0]();
  harness.elements.desktopServiceEditName.value = 'dockerd';
  harness.elements.desktopServiceEditUrl.value = 'docker-host:18081';
  harness.elements.desktopServiceEditSave.listeners.click[0]();
  harness.elements.desktopServiceEditName.value = 'lab';
  harness.elements.desktopServiceEditUrl.value = 'http://desktopd.abc.NODE.INVALID';
  harness.elements.desktopServiceEditToken.value = 'secret';
  harness.elements.desktopServiceEditSave.listeners.click[0]();
  assert(puts().length === 0, 'does not save an empty, non-http, or virtual node address');
  assert(harness.toasts.filter(function (toast) { return toast.kind === 'error'; }).length >= 3, 'explains why the save did not run');
  assert(!harness.calls.some(function (call) {
    return call.path === '/api/admin/bots/settings' && call.method === 'PUT';
  }), 'the bot page does not write the maclawsrv connection');
}

async function testDockerServiceGuards() {
  console.log('  Test: assigned services and duplicate scopes are blocked before the request');
  const harness = createHarness({ loadDesktop: true });
  await harness.open();
  await flush();
  assertIncludes(harness.elements.desktopServerList._html, 'disabled', 'does not offer to delete a service that is still assigned');
  assertIncludes(harness.elements.desktopServerList._html, '\u5148\u53d6\u6d88\u5206\u914d', 'explains that assignments must be removed first');
  harness.elements.desktopServer.value = 's1';
  harness.elements.desktopScope.value = 'department';
  harness.elements.desktopTarget.value = 'dept-finance';
  harness.elements.desktopAssign.listeners.click[0]();
  assert(!harness.calls.some(function (call) {
    return call.path === '/api/admin/desktop-services/assignments';
  }), 'does not save a duplicate assignment');
  assert(harness.toasts.some(function (toast) { return toast.msg.indexOf('\u5df2\u7ecf\u5206\u914d') !== -1; }), 'explains the duplicate assignment');
  harness.elements.desktopAdd.listeners.click[0]();
  harness.elements.desktopServiceEditName.value = 'dockerd';
  harness.elements.desktopServiceEditUrl.value = 'http://docker-host:18081';
  harness.elements.desktopServiceEditToken.value = 'secret';
  harness.elements.desktopServiceEditMemory.value = 'lots';
  harness.elements.desktopServiceEditSave.listeners.click[0]();
  assert(!harness.calls.some(function (call) {
    return call.method === 'POST' && call.path === '/api/admin/desktop-services';
  }), 'does not save a service with an invalid memory value');
  assert(harness.toasts.some(function (toast) { return toast.msg.indexOf('\u5185\u5b58') !== -1; }), 'explains the resource format');
}

async function testBotPageLeavesMaclawsrvToSystemSettings() {
  console.log('  Test: the bot page shows connection state and does not edit it');
  const harness = createHarness();
  await harness.open();
  await flush();
  const html = harness.elements['tab-bots']._html;
  assertNotIncludes(html, 'botBaseUrl', 'does not host the maclawsrv address field');
  assertNotIncludes(html, 'botAdminSecret', 'does not host the admin secret field');
  assertNotIncludes(html, 'id="botSave"', 'does not host the connection save button');
  assertNotIncludes(html, 'id="botTest"', 'does not host the connection test button');
  assert(harness.elements.botStatConn.textContent === '\u5df2\u914d\u7f6e', 'still shows that maclawsrv is configured');
}

async function testDesktopCheckNamesTheService() {
  console.log('  Test: checking a desktop names the assigned Docker service');
  const harness = createHarness({ loadDesktop: true });
  await harness.open();
  await flush();
  harness.elements.desktopUser.value = 'user:u_alice';
  harness.elements.desktopStart.listeners.click[0]();
  await flush();
  assertIncludes(harness.elements.desktopRunStatus.textContent, 'dockerd-a', 'names the Docker service that was used');
  assertIncludes(harness.elements.desktopRunStatus.textContent, '\u8fd0\u884c\u4e2d', 'shows the running status in Chinese');
  assertNotIncludes(harness.elements.desktopRunStatus.textContent, 'running', 'does not leave the status in English');
  assert(harness.calls.some(function (call) {
    return call.path === '/api/admin/desktop-services/desktops' && call.body && call.body.indexOf('u_alice') !== -1;
  }), 'creates the desktop for the selected user');
}

async function testDesktopCheckKeepsTheError() {
  console.log('  Test: a failed desktop check stays on the status line');
  const harness = createHarness({ loadDesktop: true, failDesktop: true });
  await harness.open();
  await flush();
  harness.elements.desktopUser.value = 'user:u_alice';
  harness.elements.desktopStart.listeners.click[0]();
  await flush();
  assertIncludes(harness.elements.desktopRunStatus.textContent, '\u8fd8\u6ca1\u6709\u5206\u914d', 'keeps the failure on the status line');
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('\u8fd8\u6ca1\u6709\u5206\u914d') !== -1; }), 'also toasts the failure');
}

async function testDesktopQuotaColumnAndGrantLimit() {
  console.log('  Test: grant rows edit the desktop-bot cap and the list marks an over-quota desktop');
  const harness = createHarness();
  harness.settings.grants = [
    { id: 'g-global', scope: 'global' },
    { id: 'g-alice', scope: 'user', target_id: 'u_alice', desktop_bot_limit: 1 }
  ];
  harness.settings.bots = [
    { name: 'desk', owner_user_id: 'u_alice', desktop_mode: 'shared', desktop_over: true, instance_id: 'inst-desk' },
    { name: 'plain', owner_user_id: 'u_alice', desktop_mode: 'none', instance_id: 'inst-none' },
    { name: 'own', owner_user_id: 'u_carol', desktop_mode: 'isolated', instance_id: 'inst-own' }
  ];
  await harness.open();
  await flush();
  const grants = harness.elements.botGrants._html;
  assertIncludes(grants, 'data-grant-limit="g-alice"', 'a user grant has a desktop-bot limit field');
  assertIncludes(grants, 'value="1"', 'the saved cap is shown');
  assertIncludes(grants, '\u8ddf\u968f\u4e0a\u7ea7', 'an empty cap inherits the next level');
  assertIncludes(grants, '\u7535\u8111\u6570', 'the row uses a short label so the name still fits');
  assertIncludes(grants, 'title="\u9650\u989d\u6309 \u7528\u6237 \u2192 \u90e8\u95e8 \u2192 \u5168\u5c40 \u2192 \u9ed8\u8ba4 \u9010\u7ea7\u751f\u6548\uff0c\u7559\u7a7a\u8868\u793a\u8ddf\u968f\u4e0a\u4e00\u7ea7"', 'the cascade phrase stays on the field');
  assert(harness.elements.botGlobalLimitRow.hidden === false, 'the everyone grant also has a cap');
  assert(harness.elements.botOrgPane.hidden === true, 'the picker stays hidden while everyone is enabled');
  assert(harness.elements.botAccessBody.hidden !== true, 'existing caps stay visible while everyone is enabled');
  assertIncludes(harness.elements.botList._html, '\u5171\u7528 \u00b7 \u8d85\u989d', 'a desktop bot past the grant is marked over');
  assertIncludes(harness.elements.botList._html, '\u65e0', 'a bot with no desktop is labeled none');
  assertIncludes(harness.elements.botList._html, '\u72ec\u7acb', 'an isolated desktop is labeled own');
  const before = harness.calls.length;
  harness.elements.botGrants.listeners.change[0]({
    target: { value: '3', getAttribute: function (name) { return name === 'data-grant-limit' ? 'g-alice' : null; } }
  });
  await flush();
  const patch = harness.calls.slice(before).filter(function (call) { return call.method === 'PATCH'; })[0];
  assert(patch && JSON.parse(patch.body).desktop_bot_limit === 3, 'a number saves that cap');
  harness.elements.botGlobalLimit.value = '2';
  harness.elements.botGlobalLimit.setAttribute('data-grant-limit', 'g-global');
  const beforeSet = harness.calls.length;
  harness.elements.botGlobalLimit.listeners.change[0]();
  await flush();
  const setGlobal = harness.calls.slice(beforeSet).filter(function (call) { return call.method === 'PATCH'; })[0];
  assert(setGlobal && JSON.parse(setGlobal.body).desktop_bot_limit === 2, 'the everyone grant saves a cap');
  harness.elements.botGlobalLimit.value = '';
  const beforeClear = harness.calls.length;
  harness.elements.botGlobalLimit.listeners.change[0]();
  await flush();
  const cleared = harness.calls.slice(beforeClear).filter(function (call) { return call.method === 'PATCH'; })[0];
  assert(cleared && JSON.parse(cleared.body).desktop_bot_limit === null, 'a blank field clears the cap');
  const bad = { value: '-1', getAttribute: function (name) { return name === 'data-grant-limit' ? 'g-alice' : null; } };
  const beforeBad = harness.calls.length;
  harness.elements.botGrants.listeners.change[0]({ target: bad });
  await flush();
  assert(harness.calls.length === beforeBad, 'a negative cap is not sent');
  assert(bad.value === '3', 'a rejected cap is put back');
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error'; }), 'a negative cap explains the problem');
  const padded = { value: '03', getAttribute: function (name) { return name === 'data-grant-limit' ? 'g-alice' : null; } };
  const beforePadded = harness.calls.length;
  harness.elements.botGrants.listeners.change[0]({ target: padded });
  await flush();
  assert(harness.calls.length === beforePadded, 'a leading zero is the same cap');
  assert(padded.value === '3', 'a leading zero is shown as the stored number');
}

async function testDesktopCapSaveFailureRestoresTheOldNumber() {
  console.log('  Test: a rejected cap save puts the previous number back');
  const harness = createHarness({ failGrantPatch: true });
  harness.settings.grants = [{ id: 'g-alice', scope: 'user', target_id: 'u_alice', desktop_bot_limit: 1 }];
  await harness.open();
  await flush();
  const before = harness.calls.length;
  harness.elements.botGrants.listeners.change[0]({
    target: { value: '4', getAttribute: function (name) { return name === 'data-grant-limit' ? 'g-alice' : null; } }
  });
  await flush();
  assert(harness.calls.slice(before).some(function (call) { return call.method === 'PATCH'; }), 'the new cap is sent');
  assert(harness.settings.grants[0].desktop_bot_limit === 1, 'a failed save keeps the stored cap');
  assertIncludes(harness.elements.botGrants._html, 'value="1"', 'the field shows the stored cap again');
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error'; }), 'the failure is explained');
}

async function testBotOwnerUsesDirectoryName() {
  console.log('  Test: a bot lists its owner by email after the directory arrives');
  const harness = createHarness({ delayUsers: true });
  harness.settings.bots = [{
    name: 'daily',
    description: 'morning',
    owner_user_id: 'u_alice',
    instance_id: 'inst-1'
  }];
  const pending = harness.open();
  await flush();
  assertIncludes(harness.elements.botList._html, 'u_alice', 'shows the user id until the directory is ready');
  assertNotIncludes(harness.elements.botList._html, 'alice@example.com', 'does not invent an email before the directory loads');
  harness.releaseUsers();
  await pending;
  await flush();
  assertIncludes(harness.elements.botList._html, 'alice@example.com', 'replaces the user id with the directory email');
  assertNotIncludes(harness.elements.botList._html, 'u_alice', 'does not keep the raw user id once the email is known');
  assertIncludes(harness.elements.botList._html, 'inst-1', 'keeps the instance id');
  assertNotIncludes(harness.elements['tab-bots']._html, 'botName', 'does not offer a create form');
  assertNotIncludes(harness.elements.botList._html, 'data-bot-force-delete=', 'a bot without an id has no force-delete button');
}

async function testBotListFilterAndPagination() {
  console.log('  Test: the bot list paginates at 20 rows and filters by user');
  const harness = createHarness();
  for (let i = 0; i < 25; i += 1) {
    harness.settings.bots.push({ id: 'bot_a' + i, name: 'alice-bot-' + i, owner_user_id: 'u_alice', instance_id: 'inst_a' + i });
  }
  for (let i = 0; i < 3; i += 1) {
    harness.settings.bots.push({ id: 'bot_c' + i, name: 'carol-bot-' + i, owner_user_id: 'u_carol', instance_id: 'inst_c' + i });
  }
  harness.settings.bots.push({ id: 'bot_p', name: 'phone-bot', owner_user_id: 'phone:17090134628', instance_id: 'inst_p' });
  await harness.open();
  await flush();
  let html = harness.elements.botList._html;
  assert(attrValues(html, 'data-bot-force-delete').length === 20, 'the first page shows 20 rows');
  assertIncludes(html, 'data-bot-page="next"', 'a second page offers next');
  assertIncludes(html, 'data-bot-page="prev" disabled', 'the first page disables previous');
  assertNotIncludes(html, 'alice-bot-20', 'does not show page-two rows early');
  assert(harness.elements.botListCount.textContent === '\u5171 29 \u4e2a', 'the count names every matching bot');
  assertIncludes(harness.elements['tab-bots']._html, 'padding:12px 14px;border:1px solid #e2e8f0;border-radius:12px', 'the cards use the comfortable padding');
  assertIncludes(harness.elements['tab-bots']._html, 'grid-template-columns:repeat(2,minmax(0,1fr))', 'the card grid lays out two per row');
  assertIncludes(harness.elements['tab-bots']._html, '.bot-list-toolbar input:not([type=checkbox]):not([type=radio])', 'the filter input rule keeps the chain that out-specifies the global input rule');
  assertIncludes(harness.elements.botListFilter.placeholder, '\u6309\u7528\u6237\u7b5b\u9009', 'the filter names what it searches');

  function clickPage(direction) {
    harness.elements.botList.listeners.click[0]({
      target: {
        getAttribute: function (name) { return name === 'data-bot-page' ? direction : null; },
        parentElement: null
      }
    });
  }

  clickPage('next');
  await flush();
  html = harness.elements.botList._html;
  assert(attrValues(html, 'data-bot-force-delete').length === 9, 'the last page shows the remaining 9 rows');
  assertIncludes(html, 'alice-bot-20', 'the second page starts where page one stopped');
  assertIncludes(html, 'data-bot-page="next" disabled', 'the last page disables next');
  await harness.open();
  await flush();
  assert(attrValues(harness.elements.botList._html, 'data-bot-force-delete').length === 9, 'a refresh stays on the current page');

  harness.elements.botListFilter.value = 'carol';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  html = harness.elements.botList._html;
  assert(attrValues(html, 'data-bot-force-delete').length === 3, 'a user filter narrows the list to one page');
  assertIncludes(html, 'carol-bot-0', 'shows the matching user bots');
  assertNotIncludes(html, 'alice-bot-0', 'hides the other users');
  assert(harness.elements.botListCount.textContent === '\u5171 3 \u4e2a', 'the count follows the filter');

  harness.elements.botListFilter.value = '17090134628';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  html = harness.elements.botList._html;
  assert(attrValues(html, 'data-bot-force-delete').length === 1, 'a phone number finds the phone-registered owner');
  assertIncludes(html, 'phone-bot', 'the phone bot is the match');

  harness.elements.botListFilter.value = 'nobody@nowhere.example';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  assertIncludes(harness.elements.botList._html, '\u6ca1\u6709\u5339\u914d\u8fd9\u4e2a\u7528\u6237', 'a filter with no match says so');
  assert(attrValues(harness.elements.botList._html, 'data-bot-force-delete').length === 0, 'a no-match filter hides every row');

  harness.elements.botListFilter.value = '';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  assert(attrValues(harness.elements.botList._html, 'data-bot-force-delete').length === 20, 'clearing the filter restores the first page');

  // A filter that still matches more than one page paginates inside itself.
  harness.elements.botListFilter.value = 'alice';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  html = harness.elements.botList._html;
  assert(harness.elements.botListCount.textContent === '\u5171 25 \u4e2a', 'the count shows the filtered total');
  assertIncludes(html, '\u7b2c 1 / 2 \u9875', 'the pager numbers the filtered pages');
  assert(attrValues(html, 'data-bot-force-delete').length === 20, 'the filtered first page is full');
  clickPage('next');
  await flush();
  html = harness.elements.botList._html;
  assert(attrValues(html, 'data-bot-force-delete').length === 5, 'the filtered last page shows the remaining 5 rows');
  assertIncludes(html, 'alice-bot-20', 'the filtered second page continues the list');
  assertNotIncludes(html, 'carol-bot-0', 'the filtered pager never leaks other users');
  clickPage('prev');
  await flush();
  assert(attrValues(harness.elements.botList._html, 'data-bot-force-delete').length === 20, 'previous returns to the filtered first page');
  harness.elements.botListFilter.value = '';
  harness.elements.botListFilter.listeners.input[0]();
  await flush();
  assert(attrValues(harness.elements.botList._html, 'data-bot-force-delete').length === 20, 'clearing a paged filter lands back on page one');
}

async function testForceDeleteBotConfirmsThenRemovesTheRow() {
  console.log('  Test: force delete asks, then removes that bot and its row');
  const harness = createHarness({ delayForceDelete: true });
  harness.settings.bots = [
    { id: 'bot_busy', name: 'Busy', owner_user_id: 'u_alice', instance_id: 'inst_busy', desktop_active_seconds: 9000, bot_active_seconds: 90 },
    { id: 'bot_keep', name: 'Keep', owner_user_id: 'u_alice', instance_id: 'inst_keep' },
    { name: 'No id', owner_user_id: 'u_alice' }
  ];
  await harness.open();
  await flush();
  const badge = harness.elements.botListBadge;
  assert(badge && badge.hidden === true, 'the read-only badge stays hidden');
  assertIncludes(harness.elements.botListHint.textContent, '\u5f3a\u5236\u5220\u9664', 'the hint names force delete');
  assertNotIncludes(harness.elements.botListHint.textContent, '\u8fd9\u91cc\u53ea\u67e5\u770b', 'the hint no longer says the list is view-only');
  const html = harness.elements.botList._html;
  assertIncludes(html, 'data-bot-force-delete="bot_busy"', 'the busy bot has a force-delete button');
  assertIncludes(html, 'data-bot-force-delete="bot_keep"', 'the kept bot has a force-delete button');
  assertNotIncludes(html, 'data-bot-force-delete=""', 'a bot without an id has no empty button');
  assert(attrValues(html, 'data-bot-force-delete').length === 2, 'only bots with an id get a button');
  assertIncludes(html, 'bot-card', 'every bot renders as a card');
  assert(attrValues(html, 'data-bot-copy').length === 2, 'bots with an instance offer a copy affordance');
  assertNotIncludes(html, 'data-bot-copy=""', 'a bot without an instance has no copy button');
  assertIncludes(html, 'bot-card-avatar-t', 'each avatar carries a deterministic tint class');
  assertIncludes(html, '2.5 \u5c0f\u65f6', 'desktop usage renders in human units');
  assertIncludes(html, '2 \u5206\u949f', 'bot usage renders in human units');
  assertIncludes(html, '\u2014', 'a bot without usage figures reads as a dash');

  let confirms = 0;
  let confirmMessage = '';
  let confirmOptions = null;
  let answer = false;
  let releaseConfirm = function () {};
  harness.context.AdminUI = {
    confirmDialog: function (message, options) {
      confirms += 1;
      confirmMessage = message;
      confirmOptions = options;
      return new Promise(function (resolve) {
        releaseConfirm = function () { resolve(answer); };
      });
    }
  };
  function clickForce(id) {
    harness.elements.botList.listeners.click[0]({
      target: {
        getAttribute: function (name) { return name === 'data-bot-force-delete' ? id : null; },
        parentElement: null
      }
    });
  }

  clickForce('bot_busy');
  await flush();
  assert(confirms === 1, 'the first click asks once');
  assertIncludes(confirmMessage, 'Busy', 'the question names the bot');
  assert(confirmOptions && confirmOptions.danger === true, 'the question is marked dangerous');
  assert(confirmOptions && confirmOptions.title === '\u5f3a\u5236\u5220\u9664', 'the question title is force delete');
  assertIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_busy" disabled', 'the asked row is disabled while the question is open');
  assertIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_keep" disabled', 'every other force-delete button is disabled too');
  clickForce('bot_busy');
  clickForce('bot_keep');
  await flush();
  assert(confirms === 1, 'a second click while the question is open does not ask again');
  releaseConfirm();
  await flush();
  assert(!harness.calls.some(function (call) { return String(call.path).indexOf('/force-delete') !== -1; }), 'cancel does not post');
  assertIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_busy"', 'cancel leaves the button');
  assertNotIncludes(harness.elements.botList._html, 'disabled', 'cancel enables every force-delete button');

  clickForce('bot_busy');
  await flush();
  answer = true;
  releaseConfirm();
  await flush();
  const posted = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/bot_busy/force-delete'; });
  assert(posted.length === 1 && posted[0].method === 'POST' && posted[0].body === '{}', 'confirm posts one force-delete');
  assertIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_busy" disabled', 'the button stays disabled until the delete finishes');
  assertIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_keep" disabled', 'the other row stays disabled until the delete finishes');
  harness.releaseForceDelete();
  await flush();
  assert(!harness.settings.bots.some(function (bot) { return bot && bot.id === 'bot_busy'; }), 'the deleted bot leaves the stored list');
  assertIncludes(harness.elements.botList._html, 'Keep', 'the other bot stays');
  assertNotIncludes(harness.elements.botList._html, 'data-bot-force-delete="bot_busy"', 'the deleted button is gone');
  assert(harness.toasts.some(function (toast) {
    return toast.kind === 'info' && String(toast.msg).indexOf('\u8fdc\u7aef\u5b9e\u4f8b') !== -1;
  }), 'a leftover instance is an info toast');
}

async function testBotCardMovesToAnotherSrv() {
  console.log('  Test: the bot card names the srv the bot runs on and moves it to another one');
  const servers = [
    { id: '', name: '', kind: 'public', ready: true },
    { id: 'node-1', name: 'Lab node', kind: 'node', ready: true },
    { id: 'node-2', name: 'Spare node', kind: 'node', ready: false }
  ];
  const harness = createHarness({ servers: servers });
  harness.settings.bots = [
    { id: 'bot_a', name: 'Alpha', owner_user_id: 'u_alice', instance_id: 'inst_a', node_id: '' },
    { id: 'bot_b', name: 'Beta', owner_user_id: 'u_alice', instance_id: 'inst_b', node_id: 'node-1' },
    { name: 'No id', owner_user_id: 'u_alice' }
  ];
  await harness.open();
  await flush();

  const html = harness.elements.botList._html;
  assertIncludes(html, 'data-bot-move="bot_a"', 'the card offers a run-location picker');
  assertIncludes(html, 'data-bot-move="bot_b"', 'every bot card offers the picker');
  assertIncludes(html, '<option value="" selected>', 'the public srv is the selected location of a public bot');
  assertIncludes(html, '<option value="node-1" selected>', 'the node srv is the selected location of a bot that runs there');
  assertIncludes(html, 'Lab node', 'the node srv is named');
  assertIncludes(html, 'value="node-2" disabled', 'a srv the Hub has no secret for is not offered');
  assertNotIncludes(html, 'data-bot-move=""', 'a bot without an id gets no picker');

  let confirms = 0;
  let confirmMessage = '';
  let releaseConfirm = function () {};
  harness.context.AdminUI = {
    confirmDialog: function (message) {
      confirms += 1;
      confirmMessage = message;
      return new Promise(function (resolve) { releaseConfirm = function () { resolve(true); }; });
    }
  };
  function pick(botId, nodeId) {
    harness.elements.botList.listeners.change[0]({
      target: {
        value: nodeId,
        getAttribute: function (name) { return name === 'data-bot-move' ? botId : null; },
        parentElement: null
      }
    });
  }

  pick('bot_a', 'node-1');
  await flush();
  assert(confirms === 1, 'the move asks before it runs');
  assertIncludes(confirmMessage, 'Alpha', 'the question names the bot');
  releaseConfirm();
  await flush();
  const posted = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/bot_a/move'; });
  assert(posted.length === 1 && posted[0].method === 'POST', 'confirming posts one move');
  assert(posted[0].body && JSON.parse(posted[0].body).node_id === 'node-1', 'the move names the target srv');
  assert(harness.toasts.some(function (toast) { return toast.kind === 'success'; }), 'the move reports success');
  assert(harness.settings.bots.some(function (bot) { return bot && bot.id === 'bot_a' && bot.node_id === 'node-1'; }), 'the bot runs on the new srv');
  assertIncludes(harness.elements.botList._html, '<option value="node-1" selected>', 'the card shows the new location');

  const failing = createHarness({ servers: servers, moveError: 'srv down' });
  failing.settings.bots = [
    { id: 'bot_a', name: 'Alpha', owner_user_id: 'u_alice', instance_id: 'inst_a', node_id: '' }
  ];
  await failing.open();
  await flush();
  failing.context.AdminUI = {
    confirmDialog: function () { return Promise.resolve(true); }
  };
  failing.elements.botList.listeners.change[0]({
    target: {
      value: 'node-1',
      getAttribute: function (name) { return name === 'data-bot-move' ? 'bot_a' : null; },
      parentElement: null
    }
  });
  await flush();
  assert(failing.toasts.some(function (toast) { return toast.kind === 'error'; }), 'a refused move is an error toast');
}
async function testLLMSettingsProvidersAreManagedAndRolesPickTheModel() {
  console.log('  Test: providers are added and edited in a dialog; the foreground role picks the provider and model');
  const harness = createHarness();
  harness.settings.llm = {
    default_service_group: 'maclaw_official_group',
    current: 'system-free',
    providers: [{ id: 'lp_abcdef0123456789', name: 'Claude', protocol: 'anthropic', url: 'https://api.anthropic.com', model: 'claude-sonnet-4-5', key_set: true }]
  };
  await harness.open();
  await flush();
  const list = harness.elements.botLLMList._html;
  assertNotIncludes(list, 'botLLMName_', 'the list renders no inline edit fields');
  assertIncludes(list, 'botLLMEdit_lp_abcdef0123456789', 'offers an edit action per provider');
  assertIncludes(list, 'MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4', 'the default note names the official group');
  assertNotIncludes(list, 'sk-', 'does not render a provider key');
  assertIncludes(harness.elements.botLLMBadge.textContent, 'MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4', 'the badge shows the foreground provider (official default)');
  assertIncludes(harness.elements.botLLMRoles._html, 'value="maclaw_official_group" selected', 'the foreground role defaults to the official group');
  assertIncludes(harness.elements.botLLMRoles._html, 'botLLMRoleModel_foreground', 'the foreground row carries a model field');

  // Add via the dialog: rejections keep it open, a valid save closes it.
  harness.elements.botLLMAdd.listeners.click[0]();
  const modal = harness.elements.botLLMPModal;
  assert(modal.hidden === false, 'the add action opens the provider dialog');
  assertIncludes(harness.elements.botLLMPModalTitle.textContent, '\u6dfb\u52a0\u670d\u52a1\u5546', 'titles the create dialog');
  const dialogSet = function (id, value) { harness.elements[id].value = value; };
  dialogSet('botLLMPName', 'Claude');
  dialogSet('botLLMPUrl', 'https://api.openai.com/v1');
  dialogSet('botLLMPModel', 'gpt-4o');
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('\u670d\u52a1\u5546\u540d\u79f0\u4e0d\u80fd\u91cd\u590d') !== -1; }), 'rejects a duplicate provider name in the dialog');
  assert(modal.hidden === false, 'a rejected dialog stays open');
  dialogSet('botLLMPName', 'hub-llm');
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('\u4fdd\u7559') !== -1; }), 'rejects the reserved name');
  dialogSet('botLLMPName', 'OpenAI');
  harness.elements.botLLMPProtocol.value = 'openai';
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(harness.toasts.some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('API Key') !== -1; }), 'asks for a key before saving a new provider');
  dialogSet('botLLMPKey', 'sk-live-secret');
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(modal.hidden === true, 'a saved dialog closes');
  const rows = attrValues(harness.elements.botLLMList._html, 'id').filter(function (value) {
    return value.indexOf('botLLMUse_') === 0;
  });
  assert(rows.length === 2, 'the saved provider joins the list');
  const id = rows.filter(function (value) { return value !== 'botLLMUse_lp_abcdef0123456789'; })[0].slice('botLLMUse_'.length);

  // Edit via the dialog: prefilled, and a saved key starts blank with the
  // keep-on-blank placeholder while a typed-but-unsaved key is prefilled.
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMEdit_lp_abcdef0123456789'] });
  assert(modal.hidden === false, 'the edit action opens the dialog');
  assertIncludes(harness.elements.botLLMPModalTitle.textContent, '\u7f16\u8f91', 'titles the edit dialog');
  assert(harness.elements.botLLMPName.value === 'Claude', 'the edit dialog prefills the provider');
  assertIncludes(harness.elements.botLLMPKey.placeholder, '\u7559\u7a7a', 'a saved key keeps blank with the placeholder');
  assert(harness.elements.botLLMPKey.value === '', 'a saved key is never rendered');
  harness.elements.botLLMPCancel.listeners.click[0]();
  assert(modal.hidden === true, 'cancel closes the dialog without edits');
  harness.elements.botLLMAdd.listeners.click[0]();
  assert(modal.hidden === false, 'the dialog opens again');
  assert(harness.elements.botLLMPSave.textContent === '\u4fdd\u5b58', 'the dialog save button reads plain save');
  // A click on the dimmed backdrop (the overlay itself) dismisses the dialog.
  harness.elements.botLLMPModal.listeners.click[0]({ target: harness.elements.botLLMPModal });
  assert(modal.hidden === true, 'a backdrop click dismisses the dialog');
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMEdit_' + id] });
  assert(harness.elements.botLLMPKey.value === 'sk-live-secret', 'a typed-but-unsaved key is prefilled');
  dialogSet('botLLMPModel', 'gpt-4o-mini');
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(modal.hidden === true, 'the edit dialog closes on save');
  harness.elements.botLLMSave.listeners.click[0]();
  await flush();
  const saved = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/llm' && call.method === 'PUT'; });
  assert(saved.length === 1, 'saves the LLM settings once');
  const body = JSON.parse(saved[0].body);
  const created = body.providers.filter(function (item) { return item.id === id; })[0];
  const kept = body.providers.filter(function (item) { return item.id === 'lp_abcdef0123456789'; })[0];
  assert(created && created.protocol === 'openai' && created.model === 'gpt-4o-mini' && created.key === 'sk-live-secret', 'sends the dialog-saved provider and its key');
  assert(kept && !Object.prototype.hasOwnProperty.call(kept, 'key'), 'leaves a saved key out of the request when the field is blank');
  assert(body.current === 'maclaw_official_group' && body.roles.foreground.provider === 'maclaw_official_group', 'the untouched foreground stays official');

  // The foreground role drives the default route: pin it to the new provider.
  const foreground = harness.elements.botLLMRole_foreground;
  foreground.value = id;
  harness.elements.botLLMRoles.listeners.change[0]({ target: foreground });
  await flush();
  assertIncludes(harness.elements.botLLMBadge.textContent, 'OpenAI', 'the badge follows the foreground provider');
  assertIncludes(harness.elements.botLLMRoles._html, 'placeholder="\u9ed8\u8ba4 gpt-4o-mini\uff0c\u53ef\u8986\u76d6"', 'the foreground model field suggests the provider default');
  // The provider rows keep their "in use" marker in sync without a rebuild:
  // the chip moves off the old provider onto the new foreground route.
  const prevRow = harness.elements['botLLMRow_lp_abcdef0123456789'];
  const newRow = harness.elements['botLLMRow_' + id];
  assert(!prevRow.className.includes('bot-llm-row-active'), 'the old foreground row loses its active highlight');
  assert(newRow.className.includes('bot-llm-row-active'), 'the new foreground row gains the active highlight');
  assert(!harness.elements['botLLMTags_lp_abcdef0123456789']._html.includes('bot-llm-tag-use'), 'the old row drops the in-use chip');
  assertIncludes(harness.elements['botLLMTags_' + id]._html, 'bot-llm-tag-use', 'the new row shows the in-use chip');
  harness.elements.botLLMSave.listeners.click[0]();
  await flush();
  const second = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/llm' && call.method === 'PUT'; })[1];
  const secondBody = JSON.parse(second.body);
  assert(secondBody.current === id && secondBody.roles.foreground.mode === 'pin' && secondBody.roles.foreground.provider === id, 'the foreground provider becomes the default route');
  assert(!Object.prototype.hasOwnProperty.call(secondBody.roles.foreground, 'model'), 'an empty role model keeps the provider default');

  // A typed model on the foreground row rides the same save.
  const fgModel = harness.elements['botLLMRoleModel_foreground'];
  fgModel.value = 'gpt-4o-latest';
  harness.elements.botLLMRoles.listeners.input[0]({ target: fgModel });
  harness.elements.botLLMSave.listeners.click[0]();
  await flush();
  const third = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/llm' && call.method === 'PUT'; })[2];
  assert(JSON.parse(third.body).roles.foreground.model === 'gpt-4o-latest', 'sends the foreground model override');

  // A draft edit after the save click does not change what the click sent.
  const callsBeforeRace = harness.calls.length;
  harness.elements.botLLMSave.listeners.click[0]();
  fgModel.value = 'gpt-4o-race';
  harness.elements.botLLMRoles.listeners.input[0]({ target: fgModel });
  await flush();
  const raced = harness.calls.slice(callsBeforeRace).filter(function (call) { return call.path === '/api/admin/bots/llm' && call.method === 'PUT'; });
  assert(raced.length === 1 && JSON.parse(raced[0].body).roles.foreground.model === 'gpt-4o-latest', 'sends the role model from when save was clicked');
  assert(fgModel.value === 'gpt-4o-race', 'keeps a role model typed while the save was in flight');
  assert(harness.elements['tab-bots']._llmDirty === true, 'leaves the newer edit unsaved');

  // Removing the foreground provider falls the route back to the official
  // group: the stored role coerces to inherit and the badge follows.
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMRemove_' + id] });
  const left = attrValues(harness.elements.botLLMList._html, 'id').filter(function (value) {
    return value.indexOf('botLLMUse_') === 0;
  });
  assert(left.length === 1, 'the removed provider leaves the list');
  assert(harness.elements['tab-bots']._llmDraft.roles.foreground.mode === 'inherit', 'the orphaned foreground pin coerces to follow');
  assertIncludes(harness.elements.botLLMBadge.textContent, 'MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4', 'the route falls back to the official group');

  // The dialog enforces the eight-provider limit.
  let guard = 0;
  while (attrValues(harness.elements.botLLMList._html, 'id').filter(function (value) {
    return value.indexOf('botLLMUse_') === 0;
  }).length < 8 && guard < 8) {
    harness.elements.botLLMAdd.listeners.click[0]();
    dialogSet('botLLMPName', 'P' + guard);
    dialogSet('botLLMPUrl', 'https://p' + guard + '.example/v1');
    dialogSet('botLLMPModel', 'm-' + guard);
    dialogSet('botLLMPKey', 'sk-p' + guard);
    harness.elements.botLLMPSave.listeners.click[0]();
    guard += 1;
  }
  const beforeLimit = harness.toasts.length;
  harness.elements.botLLMAdd.listeners.click[0]();
  assert(harness.toasts.slice(beforeLimit).some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('8') !== -1; }), 'stops at eight providers');
}

async function testLLMRoleSettingsFollowForegroundAndPinSeparately() {
  console.log('  Test: role rows follow the foreground by default and pin provider plus model separately');
  const harness = createHarness();
  harness.settings.llm = {
    default_service_group: 'maclaw_official_group',
    current: 'maclaw_official_group',
    providers: [{ id: 'lp_abcdef0123456789', name: 'OpenAI', protocol: 'openai', url: 'https://api.openai.com/v1', model: 'gpt-4o', key_set: true }]
  };
  await harness.open();
  await flush();
  const rolesHtml = harness.elements.botLLMRoles._html;
  assertIncludes(rolesHtml, 'botLLMRole_foreground', 'shows the chat role');
  assertIncludes(rolesHtml, 'botLLMRole_background', 'shows the background role');
  assertIncludes(rolesHtml, 'botLLMRole_computer_use', 'shows the computer-use role');
  assertIncludes(rolesHtml, 'botLLMRole_grounder', 'shows the grounding role');
  assertIncludes(rolesHtml, '\u8ddf\u968f\u524d\u53f0\u4ea4\u4e92', 'offers follow-foreground');
  assertIncludes(rolesHtml, '\u4e0d\u4f7f\u7528', 'offers unused for the grounder');
  assert(/value="__unused__"[^>]*selected|selected[^>]*value="__unused__"/.test(rolesHtml), 'grounder defaults to unused');
  assertIncludes(rolesHtml, 'value="__inherit__" selected', 'background follows the foreground by default');
  assert(!harness.elements['botLLMRoleModel_background'], 'a following role hides its model field');

  const background = harness.elements.botLLMRole_background;
  background.value = 'lp_abcdef0123456789';
  harness.elements.botLLMRoles.listeners.change[0]({ target: background });
  await flush();
  assertIncludes(harness.elements.botLLMRoles._html, 'placeholder="\u9ed8\u8ba4 gpt-4o\uff0c\u53ef\u8986\u76d6"', 'the pinned background row shows the provider default model');
  assertIncludes(harness.elements.botLLMRoles._html, 'botLLMRoleVision_background', 'a custom pin shows the image-input override');
  const bgModel = harness.elements['botLLMRoleModel_background'];
  bgModel.value = 'gpt-4o-mini';
  harness.elements.botLLMRoles.listeners.input[0]({ target: bgModel });
  const official = harness.elements.botLLMRole_computer_use;
  official.value = 'maclaw_official_group';
  harness.elements.botLLMRoles.listeners.change[0]({ target: official });
  await flush();
  const follow = harness.elements.botLLMRole_grounder;
  follow.value = '__inherit__';
  harness.elements.botLLMRoles.listeners.change[0]({ target: follow });
  await flush();
  harness.elements.botLLMSave.listeners.click[0]();
  await flush();
  const saved = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/llm' && call.method === 'PUT'; });
  assert(saved.length === 1, 'saves role settings once');
  const body = JSON.parse(saved[0].body);
  assert(body.roles.foreground.mode === 'pin' && body.roles.foreground.provider === 'maclaw_official_group', 'chat pins the official group by default');
  assert(!Object.prototype.hasOwnProperty.call(body.roles.foreground, 'model'), 'the official group carries no model');
  assert(body.roles.background.mode === 'pin' && body.roles.background.provider === 'lp_abcdef0123456789', 'pins background to the custom provider');
  assert(body.roles.background.model === 'gpt-4o-mini', 'pins the background model override');
  const vision = (body.providers[0].vision || []).map(function (row) { return row.model; });
  assert(vision.indexOf('gpt-4o') !== -1 && vision.indexOf('gpt-4o-mini') !== -1, 'saves image capability per provider model');
  assert(body.roles.computer_use.mode === 'pin' && body.roles.computer_use.provider === 'maclaw_official_group', 'pins computer use to the official group');
  assert(body.roles.grounder.mode === 'inherit' && !body.roles.grounder.provider, 'grounder can follow the foreground');
  const encoded = JSON.stringify(body.roles);
  assert(encoded.indexOf('sk-') === -1 && encoded.indexOf('key') === -1, 'role payload has no key');
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements.botLLMRemove_lp_abcdef0123456789 });
  assert(JSON.parse(JSON.stringify(harness.elements['tab-bots']._llmDraft.roles)).background.mode === 'inherit', 'removing a provider falls that role back to follow-foreground');
  assert(harness.elements['tab-bots']._llmDraft.roles.computer_use.mode === 'pin', 'keeps a pin to the official group');
}

async function testReloadAfterDirectoryFailure() {
  console.log('  Test: organization reload recovers from a failed load');
  const harness = createHarness({ failGroups: true });
  await harness.open();
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'tree down', 'shows the directory error');
  assertIncludes(harness.elements.botOrgTree._html, 'id="botOrgReload"', 'offers a reload action');
  harness.succeedGroups();
  harness.click('', '');
  await harness.elements['tab-bots']._org.promise;
  await flush();
  assertIncludes(harness.elements.botOrgTree._html, 'Company', 'reload renders the organization');
  assert(harness.toasts.length === 0, 'reload does not toast after success');
}

async function testLLMModelFetchPopulatesThePicker() {
  console.log('  Test: fetching models lists the provider catalog in the dialog and the role pickers');
  const harness = createHarness();
  harness.settings.llm = {
    default_service_group: 'maclaw_official_group',
    current: 'lp_abcdef0123456789',
    providers: [{ id: 'lp_abcdef0123456789', name: 'DeepSeek', protocol: 'openai', url: 'https://api.deepseek.com/v1', model: 'deepseek-flash', key_set: true }],
    roles: { foreground: { mode: 'pin', provider: 'lp_abcdef0123456789' } }
  };
  await harness.open();
  await flush();
  const id = 'lp_abcdef0123456789';
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMEdit_' + id] });
  assert(harness.elements.botLLMPModal.hidden === false, 'the edit action opens the dialog');
  harness.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  const fetches = harness.calls.filter(function (call) { return call.path === '/api/admin/bots/llm/models'; });
  assert(fetches.length === 1, 'posts one model list request');
  const body = JSON.parse(fetches[0].body);
  assert(body.provider_id === id && body.protocol === 'openai' && body.url === 'https://api.deepseek.com/v1', 'names the provider, protocol, and url');
  assert(!Object.prototype.hasOwnProperty.call(body, 'key'), 'omits the key so the hub reuses the saved one');
  assertIncludes(harness.elements.botLLMPModelList._html, 'value="deepseek-chat"', 'lists a fetched model id');
  assertIncludes(harness.elements.botLLMPModelList._html, 'value="deepseek-flash"', 'lists the other fetched model id');
  assertIncludes(harness.elements.botLLMPModelsStatus.textContent, '2', 'reports how many models arrived');
  assertIncludes(harness.elements['botLLMRoleModelList_foreground']._html, 'value="deepseek-chat"', 'the foreground role picker shares the catalog');

  // Saving changed coordinates through the dialog retires the catalog: the
  // role pickers referencing the provider lose their suggestions.
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMEdit_' + id] });
  harness.elements.botLLMPUrl.value = 'https://api.other.example/v1';
  harness.elements.botLLMPSave.listeners.click[0]();
  assert(harness.elements.botLLMPModal.hidden === true, 'the coordinate edit closes the dialog');
  assert(harness.elements['botLLMRoleModelList_foreground']._html === '', 'the stale catalog leaves the role picker after the coordinate edit');
}

async function testLLMModelFetchDropsAResultWhoseCoordinatesChanged() {
  console.log('  Test: a model list that resolves after the endpoint changed does not fill the dialog');
  const harness = createHarness({ modelsGate: true });
  harness.settings.llm = {
    default_service_group: 'maclaw_official_group',
    current: 'lp_abcdef0123456789',
    providers: [{ id: 'lp_abcdef0123456789', name: 'DeepSeek', protocol: 'openai', url: 'https://api.deepseek.com/v1', model: '', key_set: true }]
  };
  await harness.open();
  await flush();
  const id = 'lp_abcdef0123456789';
  harness.elements.botLLMList.listeners.click[0]({ target: harness.elements['botLLMEdit_' + id] });
  harness.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  assert(harness.elements.botLLMPFetch.disabled === true, 'the fetch button is busy while the request is in flight');

  // The endpoint changes while the first request is still pending: its answer
  // describes an endpoint the form no longer holds.
  harness.elements.botLLMPUrl.value = 'https://api.other.example/v1';
  harness.elements.botLLMPModal.listeners.input[0]({ target: harness.elements.botLLMPUrl });
  await flush();
  harness.releaseModels();
  await flush();
  assert(harness.elements.botLLMPModelList._html === '', 'the stale result stays out of the suggestions');
  assert(harness.elements.botLLMPFetch.disabled === false, 'the button recovers after the stale result');
  assertIncludes(harness.elements.botLLMPFetch.textContent, '\u83b7\u53d6\u6a21\u578b\u5217\u8868', 'the button label resets after the stale result');
}

async function testLLMModelFetchExplainsFailuresAndRequiresCredentials() {
  console.log('  Test: dialog fetch failures reach the status line and new providers need credentials first');
  const failing = createHarness({ modelsError: 'invalid bot settings: llm provider key is invalid (HTTP 401)' });
  failing.settings.llm = {
    default_service_group: 'maclaw_official_group',
    current: 'lp_abcdef0123456789',
    providers: [{ id: 'lp_abcdef0123456789', name: 'DeepSeek', protocol: 'openai', url: 'https://api.deepseek.com/v1', model: '', key_set: true }]
  };
  await failing.open();
  await flush();
  failing.elements.botLLMList.listeners.click[0]({ target: failing.elements['botLLMEdit_lp_abcdef0123456789'] });
  failing.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  assertIncludes(failing.elements.botLLMPModelsStatus.textContent, 'API Key', 'explains a rejected key on the dialog status line');
  assert(failing.toasts.some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('API Key') !== -1; }), 'toasts the rejected key');

  const draft = createHarness({ modelsResult: [{ id: 'glm-4.7' }] });
  await draft.open();
  await flush();
  draft.elements.botLLMAdd.listeners.click[0]();
  assert(draft.elements.botLLMPModal.hidden === false, 'the add action opens the dialog');
  const toastsBefore = draft.toasts.length;
  const callsBefore = draft.calls.length;
  // Nothing filled: the endpoint check speaks first.
  draft.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  assert(draft.toasts.slice(toastsBefore).some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('http') !== -1; }), 'an empty dialog is asked for the url first');
  assert(draft.calls.length === callsBefore, 'an empty dialog sends no request');
  // A url without a key: the credentials check follows.
  draft.elements.botLLMPUrl.value = 'https://api.example.com/v1';
  draft.elements.botLLMPModal.listeners.input[0]({ target: draft.elements.botLLMPUrl });
  draft.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  assert(draft.toasts.slice(toastsBefore).some(function (toast) { return toast.kind === 'error' && toast.msg.indexOf('API Key') !== -1; }), 'a new provider without a key cannot fetch');
  assert(draft.calls.length === callsBefore, 'a new provider without a key sends no request');

  draft.elements.botLLMPKey.value = 'sk-typed';
  draft.elements.botLLMPFetch.listeners.click[0]();
  await flush();
  const sent = draft.calls.slice(callsBefore).filter(function (call) { return call.path === '/api/admin/bots/llm/models'; });
  assert(sent.length === 1, 'sends the fetch once the dialog has coordinates');
  const sentBody = JSON.parse(sent[0].body);
  assert(!Object.prototype.hasOwnProperty.call(sentBody, 'provider_id'), 'does not name an unsaved provider');
  assert(sentBody.key === 'sk-typed' && sentBody.url === 'https://api.example.com/v1', 'rides the typed key for an unsaved provider');
  assertIncludes(draft.elements.botLLMPModelList._html, 'value="glm-4.7"', 'fills the dialog picker from the response');
}

async function testLLMVisionDetectShowsBusyAndAnnouncesInconclusive() {
  console.log('  Test: the vision detect button goes busy and an inconclusive probe is announced');
  const settings = function () {
    return {
      default_service_group: 'maclaw_official_group',
      current: 'lp_abcdef0123456789',
      providers: [{ id: 'lp_abcdef0123456789', name: 'DeepSeek', protocol: 'openai', url: 'https://api.deepseek.com/v1', model: 'm-base', key_set: true }],
      roles: {
        foreground: { mode: 'pin', provider: 'lp_abcdef0123456789', model: 'm1' },
        background: { mode: 'pin', provider: 'lp_abcdef0123456789', model: 'm1' },
        computer_use: { mode: 'pin', provider: 'lp_abcdef0123456789', model: 'm2' },
        grounder: { mode: 'unused' }
      }
    };
  };

  // An inconclusive probe (no known record in the answer) used to be a
  // silent no-op that made the button look dead.
  const inconclusive = createHarness({
    visionResult: { llm: { providers: [{ id: 'lp_abcdef0123456789', vision: [] }] } }
  });
  inconclusive.settings.llm = settings();
  await inconclusive.open();
  await flush();
  const callsBefore = inconclusive.calls.length;
  inconclusive.elements.botLLMRoles.listeners.click[0]({ target: inconclusive.elements.botLLMRoleVisionDetect_foreground });
  await flush();
  const sent = inconclusive.calls.slice(callsBefore).filter(function (call) { return call.path === '/api/admin/bots/llm/vision'; });
  assert(sent.length === 1, 'the detect click probes the pinned model');
  assert(sent[0].body && JSON.parse(sent[0].body).model === 'm1', 'the probe names the role model');
  assert(inconclusive.toasts.some(function (toast) { return toast.kind === 'info'; }), 'an inconclusive probe toasts instead of staying silent');
  assert(inconclusive.elements.botLLMRoleVisionDetect_foreground.disabled === false, 'the button recovers after an inconclusive answer');

  // The busy label covers every role row pinned to the same provider+model;
  // a different model stays clickable and may probe concurrently, and the
  // answers refresh each row with its own state.
  const gated = createHarness({
    visionGate: true,
    visionResult: { llm: { providers: [{ id: 'lp_abcdef0123456789', vision: [
      { model: 'm1', known: true, supported: true, detected_at: '2026-11-14 09:00' },
      { model: 'm2', known: true, supported: false, detected_at: '2026-11-14 09:00' }
    ] }] } }
  });
  gated.settings.llm = settings();
  await gated.open();
  await flush();
  const visionCallsBefore = gated.calls.length;
  gated.elements.botLLMRoles.listeners.click[0]({ target: gated.elements.botLLMRoleVisionDetect_foreground });
  assert(gated.elements.botLLMRoleVisionDetect_foreground.disabled === true, 'the clicked button goes busy while the probe runs');
  assertIncludes(gated.elements.botLLMRoleVisionDetect_foreground.textContent, '\u6b63\u5728\u68c0\u6d4b', 'the busy label replaces the detect label');
  assert(gated.elements.botLLMRoleVisionDetect_background.disabled === true, 'the same model on another role goes busy too');
  assert(gated.elements.botLLMRoleVisionDetect_computer_use.disabled === false, 'a different model on another role stays clickable');
  gated.elements.botLLMRoles.listeners.click[0]({ target: gated.elements.botLLMRoleVisionDetect_computer_use });
  assert(gated.elements.botLLMRoleVisionDetect_computer_use.disabled === true, 'a second model probes concurrently');
  assert(gated.calls.slice(visionCallsBefore).filter(function (call) { return call.path === '/api/admin/bots/llm/vision'; }).length === 2, 'both probes reach the endpoint');
  gated.releaseVision();
  await flush();
  assert(gated.elements.botLLMRoleVisionDetect_foreground.disabled === false, 'the button recovers after the answer');
  assert(gated.elements.botLLMRoleVisionDetect_foreground.textContent === '\u68c0\u6d4b', 'the detect label resets after the answer');
  assert(gated.elements.botLLMRoleVisionStatus_foreground.className.indexOf('bot-llm-vision-yes') !== -1, 'a supported answer colors the chip green');
  assert(gated.elements.botLLMRoleVisionStatus_background.className.indexOf('bot-llm-vision-yes') !== -1, 'the shared answer refreshes every row showing the model');
  assert(gated.elements.botLLMRoleVisionStatus_computer_use.className.indexOf('bot-llm-vision-no') !== -1, 'an unsupported answer colors the chip amber');
  assert(gated.toasts.every(function (toast) { return toast.kind !== 'info'; }), 'a conclusive answer needs no extra toast');
}

async function testBotTasksDialogShowsCardsAndPaginates() {
  console.log('  Test: bot card view tasks button opens card grid dialog with paging and filters');
  const h = createHarness();
  h.settings.bots = [
    { id: 'bot_1', name: '小助手', owner_user_id: 'u_alice', instance_id: 'inst_1', desktop_mode: 'shared' }
  ];
  const baseApi = h.context.api;
  h.context.api = function (url, opts) {
    if (String(url).indexOf('/api/admin/bots/bot_1/tasks') === 0) {
      h.calls.push({ url: url, opts: opts });
      if (url.indexOf('status=completed') !== -1) {
        return Promise.resolve({
          bot_id: 'bot_1', bot_name: '小助手', total: 1, page: 1, page_size: 20, total_pages: 1,
          items: [{ id: 'run_done', run_id: 'run_done', title: '完成任务', status: 'completed', duration_ms: 12000 }]
        });
      }
      if (url.indexOf('page=2') !== -1) {
        return Promise.resolve({
          bot_id: 'bot_1', bot_name: '小助手', total: 22, page: 2, page_size: 20, total_pages: 2,
          items: [{ id: 'run_21', run_id: 'run_21', title: '第21个任务', status: 'completed' }]
        });
      }
      const items = [];
      for (let i = 1; i <= 20; i += 1) {
        items.push({
          id: 'run_' + i,
          run_id: 'run_' + i,
          title: i === 2 ? 'run_2' : '任务 ' + i,
          status: i === 1 ? 'running' : (i === 3 ? 'incomplete' : 'completed'),
          outcome: i === 3 ? 'unverified' : '',
          summary: ''
        });
      }
      return Promise.resolve({
        bot_id: 'bot_1', bot_name: '小助手', total: 22, page: 1, page_size: 20, total_pages: 2,
        items: items
      });
    }
    return baseApi(url, opts);
  };
  await h.open();
  await flush();
  assertIncludes(h.elements.botList._html, 'data-bot-tasks="bot_1"', 'card renders view tasks button');
  assertIncludes(h.elements.botList._html, '查看任务', 'card shows zh button label');
  h.elements.botList.listeners.click[0]({
    target: { getAttribute: function (name) { return name === 'data-bot-tasks' ? 'bot_1' : null; }, parentElement: null }
  });
  await flush();
  assert(h.elements.botTasksModal.hidden === false, 'tasks modal opens');
  assertIncludes(h.elements.botTasksBody._html, 'bot-tasks-grid', 'tasks render in card grid');
  assertIncludes(h.elements.botTasksBody._html, '进行中', 'running status label shown');
  assertIncludes(h.elements.botTasksBody._html, '未完成', 'incomplete status label shown');
  assertIncludes(h.elements.botTasksBody._html, 'bot-task-status-incomplete', 'incomplete status badge class shown');
  assertIncludes(h.elements.botTasksBody._html, '结果未通过直接核验', 'incomplete summary shown');
  assertIncludes(h.elements.botTasksFilters._html, 'data-task-filter="incomplete"', 'incomplete filter button shown');
  assertIncludes(h.elements.botTasksBody._html, '已完成', 'completed status label shown');
  assertIncludes(h.elements.botTasksBody._html, '未命名任务', 'falls back to untitled label instead of duplicating run id');
  assertIncludes(h.elements.botTasksPager._html, 'data-task-page="next"', 'pager shown when total > 20');
  h.elements.botTasksPager.listeners.click[0]({
    target: { getAttribute: function (name) { return name === 'data-task-page' ? 'next' : null; }, parentElement: null }
  });
  await flush();
  assertIncludes(h.elements.botTasksBody._html, '第21个任务', 'next page loads remaining tasks');
  h.elements.botTasksFilters.listeners.click[0]({
    target: { getAttribute: function (name) { return name === 'data-task-filter' ? 'completed' : null; }, parentElement: null }
  });
  await flush();
  assertIncludes(h.elements.botTasksBody._html, '完成任务', 'filter reloads tasks');
  assert(h.calls.some(function (c) { return String(c.url).indexOf('page_size=20') !== -1; }), 'requests 20 items per page');
}

Promise.resolve()
  .then(testPickerSelectsDepartmentAndUser)
  .then(testAccountSearchIgnoresSharedDomain)
  .then(testPhoneSearchFindsFormattedNumber)
  .then(testDepartmentSearchSkipsOtherMembers)
  .then(testParentSearchShowsNestedPeople)
  .then(testShortQueryDoesNotScanMembers)
  .then(testSearchSurvivesRefresh)
  .then(testDepartmentSearchShowsLoading)
  .then(testCollapsedDepartmentIsNotRefetched)
  .then(testCompositionDoesNotSearchEarly)
  .then(testWideDepartmentSearchStaysBounded)
  .then(testMemberLoadRetries)
  .then(testReopenRefreshesDirectory)
  .then(testSearchRestoresTheTree)
  .then(testAssignmentLabelFollowsDirectory)
  .then(testConnectionAndDockerUrls)
  .then(testDockerServiceGuards)
  .then(testBotPageLeavesMaclawsrvToSystemSettings)
  .then(testDesktopCheckNamesTheService)
  .then(testDesktopCheckKeepsTheError)
  .then(testDesktopQuotaColumnAndGrantLimit)
  .then(testDesktopCapSaveFailureRestoresTheOldNumber)
  .then(testBotOwnerUsesDirectoryName)
  .then(testBotListFilterAndPagination)
  .then(testForceDeleteBotConfirmsThenRemovesTheRow)
  .then(testBotTasksDialogShowsCardsAndPaginates)
  .then(testBotCardMovesToAnotherSrv)
  .then(testLLMSettingsProvidersAreManagedAndRolesPickTheModel)
  .then(testLLMRoleSettingsFollowForegroundAndPinSeparately)
  .then(testLLMModelFetchPopulatesThePicker)
  .then(testLLMModelFetchDropsAResultWhoseCoordinatesChanged)
  .then(testLLMModelFetchExplainsFailuresAndRequiresCredentials)
  .then(testLLMVisionDetectShowsBusyAndAnnouncesInconclusive)
  .then(testReloadAfterDirectoryFailure)
  .then(function () {
    console.log('bot-tab tests: ' + passed + ' passed, ' + failed + ' failed');
    if (failed) process.exit(1);
  })
  .catch(function (err) {
    console.error(err);
    process.exit(1);
  });
