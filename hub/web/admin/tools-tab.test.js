/*
 * Tenant tool policy admin tab tests.
 * Run with: node hub/web/admin/tools-tab.test.js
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

function createHarness() {
  const calls = [];
  const toasts = [];
  const styles = [];
  const elems = {};
  let listHTML = '';
  let langListener = null;

  function makeEl(id) {
    return {
      id: id,
      textContent: '',
      disabled: false,
      get innerHTML() { return id === 'toolsPolicyList' ? listHTML : ''; },
      set innerHTML(v) { if (id === 'toolsPolicyList') listHTML = String(v); },
      querySelectorAll: function() { return []; }
    };
  }

  ['toolsTabHeading', 'toolsTabSub', 'toolsTabHint', 'toolsTabReloadBtn', 'toolsTabEnableAllBtn', 'toolsPolicyList']
    .forEach(function(id) { elems[id] = makeEl(id); });

  const doc = {
    getElementById: function(id) {
      return elems[id] || styles.find(function(s) { return s.id === id; }) || null;
    },
    createElement: function(tag) { return { tag: tag, id: '', textContent: '' }; },
    head: { appendChild: function(el) { styles.push(el); } }
  };

  let policyItems = [
    { key: 'mcp-server', enabled: false },
    { key: 'desktop-env', enabled: true },
    { key: 'remote-control', enabled: true },
    { key: 'hub-deploy', enabled: true },
    { key: 'bot-node', enabled: true }
  ];

  const ctx = {
    window: null,
    document: doc,
    currentLang: 'zh',
    showToast: function(msg, kind) { toasts.push({ msg: msg, kind: kind }); },
    AdminTabRegistry: {
      registerTab: function() {},
      onLanguageChange: function(fn) { langListener = fn; }
    },
    api: function(url, opts) {
      calls.push({ url: url, opts: opts || null });
      if (opts && opts.method === 'PUT') {
        const body = JSON.parse(opts.body);
        const updates = body.items || [{ key: body.key, enabled: body.enabled }];
        updates.forEach(function(u) {
          policyItems = policyItems.map(function(row) {
            return row.key === u.key ? Object.assign({}, row, { enabled: u.enabled }) : row;
          });
        });
      }
      return Promise.resolve({
        tenant_id: 'tenant_alpha',
        items: policyItems.slice(),
        disabled_tools: policyItems.filter(function(r) { return !r.enabled; }).map(function(r) { return r.key; })
      });
    }
  };
  ctx.window = ctx;

  const src = fs.readFileSync(path.join(__dirname, 'tools-tab.js'), 'utf8');
  vm.runInNewContext(src, ctx);

  return {
    ctx: ctx,
    calls: calls,
    toasts: toasts,
    styles: styles,
    elems: elems,
    getHTML: function() { return listHTML; },
    triggerLangChange: function() { if (langListener) langListener(); }
  };
}

async function run() {
  const h = createHarness();
  await h.ctx.loadToolPolicies();

  const html = h.getHTML();
  const hasSwitch = function(key) { return html.includes('data-toggle-tool="' + key + '"'); };
  const hasCard = function(key) { return html.includes('data-tool-key="' + key + '"'); };

  const manageable = ['mcp-server', 'desktop-env', 'remote-control', 'hub-deploy', 'bot-node'];
  const builtin = ['vscode', 'vscode-ext', 'virtual-repository', 'github-repo-maint', 'survey', 'meeting', 'browser-extension'];

  manageable.forEach(function(key) {
    assert(hasCard(key), 'manageable card rendered: ' + key);
    assert(hasSwitch(key), 'manageable tool has toggle switch: ' + key);
  });

  builtin.forEach(function(key) {
    assert(hasCard(key), 'builtin always-enabled card rendered: ' + key);
    assert(!hasSwitch(key), 'builtin always-enabled tool has NO toggle switch: ' + key);
  });

  const css = (h.styles[0] && h.styles[0].textContent) || '';
  assert(css.includes('#tab-tools button.tools-policy-switch'), 'switch CSS scoped under #tab-tools button');
  assert(css.includes('width:40px') && css.includes('height:22px') && css.includes('min-height:22px'), 'switch overrides global button min-height');
  assert(css.includes('transform:none'), 'switch disables global button hover jump');

  assertEqual(h.elems.toolsTabEnableAllBtn.disabled, false, 'enable-all button enabled when 1 tool is disabled');

  h.ctx.enableAllTools();
  await new Promise(function(r) { setTimeout(r, 0); });
  const putCall = h.calls.find(function(c) { return c.opts && c.opts.method === 'PUT'; });
  assert(!!putCall, 'enableAllTools issues PUT request');
  const putPayload = JSON.parse(putCall.opts.body);
  assertEqual(putPayload.items.length, 1, 'enableAllTools only sends currently disabled tools');
  assertEqual(putPayload.items[0].key, 'mcp-server', 'enableAllTools targets disabled mcp-server');
  assertEqual(h.elems.toolsTabEnableAllBtn.disabled, true, 'enable-all button disabled once all tools are enabled');

  h.ctx.currentLang = 'en';
  h.triggerLangChange();
  assertEqual(h.elems.toolsTabHeading.textContent, 'Tools', 'language switch updates heading to English');

  console.log('tools-tab.test.js:', passed, 'passed,', failed, 'failed');
  if (failed > 0) process.exit(1);
}

run().catch(function(err) {
  console.error(err);
  process.exit(1);
});
