/*
 * Hub Cluster Management tab unit tests.
 * Run with: node hub/web/admin/cluster-tab.test.js
 */
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

let passed = 0;
let failed = 0;
function assert(cond, message) {
  if (cond) {
    passed += 1;
  } else {
    failed += 1;
    console.error('  FAIL:', message);
  }
}

function makeClassList(initial) {
  const set = new Set((initial || '').split(/\s+/).filter(Boolean));
  return {
    add: function(c) { set.add(c); },
    remove: function(c) { set.delete(c); },
    contains: function(c) { return set.has(c); },
    toggle: function(c, force) {
      if (force === undefined) {
        if (set.has(c)) { set.delete(c); return false; }
        set.add(c); return true;
      }
      if (force) set.add(c); else set.delete(c);
      return !!force;
    },
    toString: function() { return Array.from(set).join(' '); }
  };
}

function makeElement(id, extra) {
  return Object.assign({
    id: id,
    value: '',
    checked: false,
    disabled: false,
    textContent: '',
    innerHTML: '',
    style: {},
    dataset: {},
    attrs: {},
    classList: makeClassList(''),
    listeners: {},
    offsetWidth: 100,
    focused: false,
    focus: function() { this.focused = true; },
    setAttribute: function(k, v) { this.attrs[k] = String(v); },
    getAttribute: function(k) { return this.attrs[k] || null; },
    addEventListener: function(type, fn) {
      this.listeners[type] = this.listeners[type] || [];
      this.listeners[type].push(fn);
    }
  }, extra || {});
}

function createTestHarness(apiImpl) {
  const elements = {};
  const toasts = [];
  const confirms = [];
  const copied = [];
  let langChangeCb = null;

  function ensureEl(id, extra) {
    if (!elements[id]) elements[id] = makeElement(id, extra);
    return elements[id];
  }

  ensureEl('tab-cluster', { classList: makeClassList('panel card active') });
  ensureEl('clusterTabTitle');
  ensureEl('clusterTabSubtitle');
  ensureEl('navCluster');
  ensureEl('navClusterDesc');
  ensureEl('clusterRefreshBtn');
  const root = ensureEl('clusterTabBody');

  Object.defineProperty(root, 'innerHTML', {
    get: function() { return root._html || ''; },
    set: function(html) {
      root._html = String(html || '');
      const idRe = /<(input|select|textarea|button|div|span)\b([^>]*)\bid="([^"]+)"([^>]*)>/gi;
      let m;
      while ((m = idRe.exec(root._html)) !== null) {
        const tag = m[1].toLowerCase();
        const attrs = (m[2] || '') + ' ' + (m[4] || '');
        const id = m[3];
        const el = makeElement(id);
        const valM = /\bvalue="([^"]*)"/.exec(attrs);
        if (valM) el.value = valM[1];
        if (/\bchecked\b/.test(attrs)) el.checked = true;
        if (/\bdisabled\b/.test(attrs)) el.disabled = true;
        const clsM = /\bclass="([^"]*)"/.exec(attrs);
        if (clsM) el.classList = makeClassList(clsM[1]);
        const subM = /\bdata-cl-subtab="([^"]*)"/.exec(attrs);
        if (subM) el.setAttribute('data-cl-subtab', subM[1]);
        if (tag === 'textarea') {
          const closeIdx = root._html.indexOf('</textarea>', idRe.lastIndex);
          if (closeIdx >= 0) el.value = root._html.slice(idRe.lastIndex, closeIdx);
        }
        elements[id] = el;
      }
      const subBtns = [];
      const btnRe = /<button\b([^>]*data-cl-subtab="([^"]+)"[^>]*)>/gi;
      let bm;
      while ((bm = btnRe.exec(root._html)) !== null) {
        const b = makeElement('subtab_' + bm[2]);
        b.setAttribute('data-cl-subtab', bm[2]);
        const clsM = /\bclass="([^"]*)"/.exec(bm[1]);
        if (clsM) b.classList = makeClassList(clsM[1]);
        subBtns.push(b);
      }
      root._subtabButtons = subBtns;
    }
  });

  const sandbox = {
    Promise: Promise,
    Error: Error,
    String: String,
    Object: Object,
    Array: Array,
    Number: Number,
    Date: Date,
    Math: Math,
    JSON: JSON,
    URL: URL,
    isFinite: isFinite,
    console: console,
    setTimeout: setTimeout,
    clearTimeout: clearTimeout,
    setInterval: setInterval,
    clearInterval: clearInterval,
    currentLang: 'zh',
    api: apiImpl,
    showToast: function(msg, kind) { toasts.push({ msg: msg, kind: kind }); },
    AdminUI: {
      confirmDialog: function(opts) {
        confirms.push(opts);
        return Promise.resolve(true);
      }
    },
    AdminTabRegistry: {
      registerTab: function(def) { sandbox._registeredTab = def; },
      onLanguageChange: function(cb) { langChangeCb = cb; }
    },
    navigator: {
      clipboard: {
        writeText: function(txt) {
          copied.push(txt);
          return Promise.resolve();
        }
      }
    }
  };
  sandbox.window = sandbox;
  sandbox.document = {
    hidden: false,
    body: { appendChild: function() {}, removeChild: function() {} },
    getElementById: function(id) { return elements[id] || null; },
    querySelectorAll: function(sel) {
      if (sel.indexOf('data-cl-subtab') >= 0) return root._subtabButtons || [];
      if (sel.indexOf('is-invalid') >= 0) {
        return Object.keys(elements).map(function(k) { return elements[k]; }).filter(function(el) {
          return el.classList && el.classList.contains('is-invalid');
        });
      }
      return [];
    },
    createElement: function() { return makeElement('tmp'); }
  };

  const src = fs.readFileSync(path.join(__dirname, 'cluster-tab.js'), 'utf8');
  vm.runInNewContext(src, sandbox, { filename: 'cluster-tab.js' });

  return {
    win: sandbox,
    elements: elements,
    root: root,
    toasts: toasts,
    confirms: confirms,
    copied: copied,
    triggerLangChange: function(lang) {
      sandbox.currentLang = lang;
      if (langChangeCb) langChangeCb();
    }
  };
}

async function run() {
  const apiCalls = [];
  const sampleConfig = {
    ok: true,
    runtime_enabled: true,
    restart_pending: false,
    config_path: '/etc/hub/config.yaml',
    suggested_public_url: 'https://hub1.example.com',
    suggested_advertise_url: 'https://10.0.1.11:9388',
    config: {
      enabled: true,
      cluster_id: 'hub-prod',
      node_id: 'hub-s0-n1',
      node_name: 'Primary Node',
      shard_id: 'shard-0',
      role: 'active',
      max_connections: 10000,
      advertise_url: 'https://10.0.1.11:9388',
      public_url: 'https://hub1.example.com',
      canonical_public_url: 'https://hub.example.com',
      public_domains: ['https://hub1.example.com', 'https://hub2.example.com'],
      seed_urls: ['https://hub1.example.com'],
      cluster_secret_configured: true,
      witness_url: '',
      witness_auth_token_configured: false,
      pull_interval_ms: 1000,
      pull_batch_size: 500,
      lease_ttl_ms: 15000,
      replication_factor: 2
    }
  };
  const sampleStatus = {
    enabled: true,
    cluster_id: 'hub-prod',
    shard_id: 'shard-0',
    node_id: 'hub-s0-n1',
    role: 'active',
    state: 'active',
    routable: true,
    quality_score: 96,
    active_conns: 42,
    generated_at: '2026-12-29T10:15:30Z',
    held_leases: [{ LeaseKey: 'shard-0:leader', FencingToken: 12, TTLMs: 15000 }],
    nodes: [
      { node_id: 'hub-s0-n1', node_name: 'Primary Node', shard_id: 'shard-0', role: 'active', state: 'active', priority: 100, advertise_url: 'https://10.0.1.11:9388', public_url: 'https://hub1.example.com', enabled: true, draining: false },
      { node_id: 'hub-s0-n2', node_name: 'Standby Node', shard_id: 'shard-0', role: 'standby', state: 'active', priority: 90, advertise_url: 'https://10.0.1.11:9388', public_url: 'https://hub2.example.com', enabled: true, draining: false },
      { node_id: 'hub-s1-n1', node_name: 'Shard1 Node', shard_id: 'shard-1', role: 'active', state: 'draining', priority: 80, advertise_url: 'https://10.0.1.11:9388', public_url: 'https://hub.example.com', enabled: true, draining: true }
    ],
    peer_circuits: { 'hub-s0-n2': 'closed', 'hub-s1-n1': 'open' },
    db_incarnations: { core: 3, coord: 1 }
  };

  const h = createTestHarness(function(url, opts) {
    apiCalls.push({ url: url, opts: opts || {} });
    if (url === '/api/admin/cluster/config' && (!opts || !opts.method || opts.method === 'GET')) {
      return Promise.resolve(sampleConfig);
    }
    if (url === '/api/admin/cluster/status') {
      return Promise.resolve(sampleStatus);
    }
    if (url === '/api/admin/cluster/config' && opts.method === 'POST') {
      return Promise.resolve({ ok: true, generated_secret: 'abc123' });
    }
    if (url === '/api/admin/cluster/join-bundle') {
      return Promise.resolve({
        ok: true,
        bundle: {
          version: 1,
          cluster_id: 'hub-prod',
          cluster_secret: 'super-secret',
          seed_urls: ['https://hub1.example.com'],
          default_shard_id: 'shard-0'
        }
      });
    }
    if (url === '/api/admin/cluster/join') {
      return Promise.resolve({ ok: true, state: 'active', nodes: sampleStatus.nodes });
    }
    if (url === '/api/admin/cluster/drain') {
      return Promise.resolve({ ok: true, state: 'draining' });
    }
    return Promise.reject(new Error('unexpected url: ' + url));
  });

  // 1. ASCII-only compliance check on cluster-tab.js, professional.css, and cluster-tab.test.js
  ['cluster-tab.js', 'professional.css', 'cluster-tab.test.js'].forEach(function(fname) {
    const content = fs.readFileSync(path.join(__dirname, fname), 'utf8');
    let hasNonAscii = false;
    for (let i = 0; i < content.length; i++) {
      if (content.charCodeAt(i) > 127) { hasNonAscii = true; break; }
    }
    assert(!hasNonAscii, fname + ' must be strictly ASCII-only');
  });

  // 2. Initial load renders Hero, KPIs, Subtabs, Nodes, Leases, and DB Incarnations
  await h.win.loadClusterTab();
  assert(h.root.innerHTML.indexOf('cl-hero') >= 0, 'should render cl-hero status bar');
  assert(h.root.innerHTML.indexOf('cl-kpi-grid') >= 0, 'should render cl-kpi-grid');
  assert(h.root.innerHTML.indexOf('hub-s0-n1') >= 0, 'should render self node id');
  assert(h.root.innerHTML.indexOf('cl-self-tag') >= 0, 'should badge self node in nodes table');
  assert(h.root.innerHTML.indexOf('shard-0:leader') >= 0, 'should render held quorum leases');
  assert(h.root.innerHTML.indexOf('cl-incarnations') >= 0, 'should render db incarnations');
  assert(!!h.elements.clusterNodeFilterInput, 'should show node filter input when >2 nodes');

  // 3. Subtab switching toggles active pane without unmounting form inputs
  h.win.switchHubClusterSubtab('config');
  assert(h.elements.clusterPaneConfig.classList.contains('is-active'), 'config pane should become active');
  assert(!h.elements.clusterPaneOverview.classList.contains('is-active'), 'overview pane should deactivate');
  assert(h.elements.clusterCfgClusterID.value === 'hub-prod', 'config inputs should remain populated');

  // 4. Client-side validation catches empty Cluster ID when enabled
  h.elements.clusterCfgClusterID.value = '';
  const callsBefore = apiCalls.length;
  await h.win.saveHubClusterConfig(false);
  assert(apiCalls.length === callsBefore, 'invalid config must not POST to backend');
  assert(h.elements.clusterCfgClusterID.classList.contains('is-invalid'), 'missing cluster_id input should be marked is-invalid');
  assert(h.toasts[h.toasts.length - 1].kind === 'error', 'validation failure should emit error toast');

  // 5. Client-side validation catches bad URL
  h.elements.clusterCfgClusterID.value = 'hub-prod';
  h.elements.clusterCfgAdvertiseURL.value = 'not-a-valid-url';
  await h.win.saveHubClusterConfig(false);
  assert(apiCalls.length === callsBefore, 'invalid URL must not POST to backend');
  assert(h.elements.clusterCfgAdvertiseURL.classList.contains('is-invalid'), 'invalid advertise_url should be marked is-invalid');

  // 6. Valid save sends full payload including advanced tuning fields
  h.elements.clusterCfgAdvertiseURL.value = 'https://10.0.1.11:9388';
  h.elements.clusterCfgPullIntervalMs.value = '1500';
  h.elements.clusterCfgReplicationFactor.value = '3';
  await h.win.saveHubClusterConfig(false);
  const postCall = apiCalls.find(function(c) { return c.url === '/api/admin/cluster/config' && c.opts.method === 'POST'; });
  assert(!!postCall, 'valid config should POST to /api/admin/cluster/config');
  const sentBody = JSON.parse(postCall.opts.body);
  assert(sentBody.pull_interval_ms === 1500, 'should include advanced pull_interval_ms');
  assert(sentBody.replication_factor === 3, 'should include advanced replication_factor');

  // 7. Export Join Bundle renders formatted JSON and copies to clipboard
  await h.win.exportHubClusterJoinBundle();
  assert(h.copied.length >= 1 && h.copied[h.copied.length - 1].indexOf('"cluster_secret"') >= 0, 'export should copy join bundle JSON');

  // 8. Parse & Auto-Fill Join Bundle fills form, switches to config tab, marks dirty
  h.elements.clusterCfgNodeID.value = '';
  h.elements.clusterPasteBundleInput.value = JSON.stringify({
    version: 1,
    cluster_id: 'hub-new-cluster',
    cluster_secret: 'new-secret-999',
    default_shard_id: 'shard-2',
    seed_urls: ['https://hub1.example.com']
  });
  h.win.applyHubClusterJoinBundle();
  assert(h.elements.clusterCfgClusterID.value === 'hub-new-cluster', 'bundle apply should fill cluster_id');
  assert(h.elements.clusterCfgSecret.value === 'new-secret-999', 'bundle apply should fill cluster_secret');
  assert(h.elements.clusterCfgShardID.value === 'shard-2', 'bundle apply should fill shard_id');
  assert(h.elements.clusterCfgNodeID.value.indexOf('hub-node-') === 0, 'bundle apply should auto-generate empty node_id');
  assert(h.elements.clusterPaneConfig.classList.contains('is-active'), 'bundle apply should switch to config pane');

  // 9. Language switch preserves unsaved form edits
  h.elements.clusterCfgNodeName.value = 'Unsaved Custom Name';
  h.triggerLangChange('en');
  assert(h.elements.clusterCfgNodeName.value === 'Unsaved Custom Name', 'language switch must preserve unsaved edits');
  assert(h.elements.clusterTabTitle.textContent === 'Cluster Management', 'language switch should update tab title to English');

  // 10. Graceful Drain prompts confirmation and calls /api/admin/cluster/drain
  const drainBefore = h.confirms.length;
  await h.win.drainHubClusterNode();
  assert(h.confirms.length === drainBefore + 1, 'drain should request confirmation dialog');
  assert(apiCalls.some(function(c) { return c.url === '/api/admin/cluster/drain'; }), 'drain should POST to /api/admin/cluster/drain');

  // 11. Revisiting tab via onOpen when dirty refreshes status only and keeps unsaved edits
  h.win.generateHubClusterNodeID();
  const generatedId = h.elements.clusterCfgNodeID.value;
  const configCallsBeforeReopen = apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/config'; }).length;
  const statusCallsBeforeReopen = apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/status'; }).length;
  h.win._registeredTab.onOpen();
  await new Promise(function(resolve) { setTimeout(resolve, 10); });
  assert(apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/config'; }).length === configCallsBeforeReopen, 'dirty onOpen must not overwrite config');
  assert(apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/status'; }).length === statusCallsBeforeReopen + 1, 'dirty onOpen should refresh live status');
  assert(h.elements.clusterCfgNodeID.value === generatedId, 'dirty onOpen must preserve unsaved node_id');

  // 12. applyHubClusterSuggestedURLs only flashes & marks dirty when URL actually changes
  const toastCountBefore = h.toasts.length;
  h.win.applyHubClusterSuggestedURLs();
  assert(h.toasts.length === toastCountBefore, 'suggested URLs no-op when values already match');
  h.elements.clusterCfgAdvertiseURL.value = '';
  h.win.applyHubClusterSuggestedURLs();
  assert(h.elements.clusterCfgAdvertiseURL.value === 'https://10.0.1.11:9388', 'suggested URL should populate empty advertise_url');
  assert(h.toasts.length === toastCountBefore + 1, 'suggested URL change should notify user');

  // 13. Drain and live seed join preserve unsaved config edits when dirty
  h.elements.clusterCfgNodeName.value = 'Pending Rename Before Drain';
  const cfgCallsBeforeDirtyOps = apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/config'; }).length;
  await h.win.drainHubClusterNode();
  assert(apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/config'; }).length === cfgCallsBeforeDirtyOps, 'drain while dirty must not reload/wipe config');
  assert(h.elements.clusterCfgNodeName.value === 'Pending Rename Before Drain', 'drain while dirty must preserve unsaved node_name');
  h.elements.clusterLiveJoinSeed.value = 'https://hub1.example.com';
  await h.win.triggerHubLiveSeedJoin();
  assert(apiCalls.filter(function(c) { return c.url === '/api/admin/cluster/config'; }).length === cfgCallsBeforeDirtyOps, 'live seed join while dirty must not reload/wipe config');
  assert(h.elements.clusterCfgNodeName.value === 'Pending Rename Before Drain', 'live seed join while dirty must preserve unsaved node_name');

  // 14. Invalid join bundle marks paste textarea is-invalid
  h.elements.clusterPasteBundleInput.value = '{not-json';
  h.win.applyHubClusterJoinBundle();
  assert(h.elements.clusterPasteBundleInput.classList.contains('is-invalid'), 'invalid join bundle should mark textarea is-invalid');

  // 15. Subtabs & panes expose ARIA tablist/tabpanel semantics
  assert(h.root.innerHTML.indexOf('aria-controls="clusterPaneOverview"') >= 0, 'subtabs should expose aria-controls');
  assert(h.root.innerHTML.indexOf('role="tabpanel"') >= 0, 'panes should expose role="tabpanel"');

  // 16. Isolated node with enabled=true must not be counted as healthy in KPI summary
  sampleStatus.nodes.push({
    node_id: 'hub-s1-n2',
    node_name: 'Isolated Node',
    shard_id: 'shard-1',
    role: 'standby',
    state: 'isolated',
    priority: 70,
    advertise_url: 'https://10.0.1.11:9388',
    public_url: 'https://hub2.example.com',
    enabled: true,
    draining: false
  });
  await h.win.loadClusterTab();
  assert(h.root.innerHTML.indexOf('2 healthy / 1 draining') >= 0, 'isolated node with enabled=true must not increment healthy count');

  // 17. Shrinking node list to <=2 clears stale hidden nodeFilter so remaining nodes stay visible
  h.win.filterHubClusterNodes('nonexistent-xyz');
  assert(h.elements.clusterNodesTableWrap.innerHTML.indexOf('hub-s0-n1') < 0, 'filter should hide non-matching nodes when >2 nodes');
  sampleStatus.nodes = sampleStatus.nodes.slice(0, 2);
  await h.win.loadClusterTab();
  assert(h.root.innerHTML.indexOf('hub-s0-n1') >= 0 && h.root.innerHTML.indexOf('hub-s0-n2') >= 0, 'shrinking to <=2 nodes must ignore/clear hidden filter');

  // 18. Initial load failure renders retry banner only and never exposes a blank saveable config form
  const hErr = createTestHarness(function() {
    return Promise.reject(new Error('backend unreachable'));
  });
  let loadRejected = false;
  try {
    await hErr.win.loadClusterTab();
  } catch (_) {
    loadRejected = true;
  }
  assert(loadRejected, 'initial failed loadClusterTab should reject');
  assert(hErr.root.innerHTML.indexOf('cl-alert-danger') >= 0, 'initial load failure should render danger retry banner');
  assert(hErr.root.innerHTML.indexOf('clusterSaveBtn') < 0, 'initial load failure must not render blank saveable config form');

  // 19. Already-draining node disables Drain button and prevents duplicate drain requests
  sampleStatus.state = 'draining';
  await h.win.loadClusterTab();
  assert(h.elements.clusterDrainBtn.disabled === true, 'drain button should be disabled when node is already draining');
  assert(h.elements.clusterDrainBtn.textContent === 'Drained', 'drain button should indicate Drained state');
  const confirmsBeforeDupDrain = h.confirms.length;
  await h.win.drainHubClusterNode();
  assert(h.confirms.length === confirmsBeforeDupDrain, 'already-draining node must not prompt duplicate drain');

  // 20. Members KPI card reflects unhealthy cluster state (is-danger when 0 healthy nodes)
  sampleStatus.nodes = [
    { node_id: 'hub-s0-n1', node_name: 'Primary Node', shard_id: 'shard-0', role: 'active', state: 'draining', priority: 100, advertise_url: 'https://10.0.1.11:9388', public_url: 'https://hub1.example.com', enabled: true, draining: true }
  ];
  await h.win.loadClusterTab();
  assert(h.root.innerHTML.indexOf('<div class="cl-kpi is-danger"><div class="cl-kpi-label">Cluster Members</div>') >= 0, 'members KPI should use is-danger when 0 nodes are healthy');

  // 21. Static cross-file integrity: handlers exported, DOM IDs defined, cl-* CSS classes styled
  const jsSrc = fs.readFileSync(path.join(__dirname, 'cluster-tab.js'), 'utf8');
  const htmlSrc = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');
  const cssSrc = fs.readFileSync(path.join(__dirname, 'professional.css'), 'utf8');

  const inlineHandlers = new Set();
  for (const m of jsSrc.matchAll(/on(?:click|input)="([a-zA-Z0-9_]+)\(/g)) inlineHandlers.add(m[1]);
  const exportedGlobals = new Set();
  for (const m of jsSrc.matchAll(/global\.([a-zA-Z0-9_]+)\s*=/g)) exportedGlobals.add(m[1]);
  const missingExports = Array.from(inlineHandlers).filter(function(name) { return !exportedGlobals.has(name); });
  assert(missingExports.length === 0, 'all inline handlers must be exported on window: ' + missingExports.join(','));

  const usedIds = new Set();
  for (const m of jsSrc.matchAll(/\$id\('([^']+)'\)/g)) usedIds.add(m[1]);
  const definedIds = new Set();
  for (const m of jsSrc.matchAll(/id=["']([^"']+)["']/g)) definedIds.add(m[1]);
  for (const m of htmlSrc.matchAll(/id=["']([^"']+)["']/g)) definedIds.add(m[1]);
  const missingIds = Array.from(usedIds).filter(function(id) { return !definedIds.has(id); });
  assert(missingIds.length === 0, 'all $id() targets must exist in cluster-tab.js or index.html: ' + missingIds.join(','));

  const usedClasses = new Set();
  for (const m of jsSrc.matchAll(/\b(cl-[a-z0-9-]+)\b/g)) usedClasses.add(m[1]);
  const definedClasses = new Set();
  for (const m of cssSrc.matchAll(/\.(cl-[a-z0-9-]+)\b/g)) definedClasses.add(m[1]);
  const missingClasses = Array.from(usedClasses).filter(function(cls) { return !definedClasses.has(cls); });
  assert(missingClasses.length === 0, 'all cl-* classes used in cluster-tab.js must exist in professional.css: ' + missingClasses.join(','));
  const unusedClasses = Array.from(definedClasses).filter(function(cls) { return !usedClasses.has(cls); });
  assert(unusedClasses.length === 0, 'all cl-* classes in professional.css must be used by cluster-tab.js: ' + unusedClasses.join(','));

  console.log('cluster-tab.test.js:', passed, 'passed,', failed, 'failed');
  if (failed > 0) process.exit(1);
}

run().catch(function(err) {
  console.error(err);
  process.exit(1);
});
