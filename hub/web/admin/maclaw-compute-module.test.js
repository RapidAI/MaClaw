/*
 * MaClaw compute provider gating tests.
 * Run with: node hub/web/admin/maclaw-compute-module.test.js
 */
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

let passed = 0;
let failed = 0;
function assertEqual(actual, expected, message) {
  if (actual === expected) {
    passed += 1;
  } else {
    failed += 1;
    console.error('  FAIL:', message, '| expected:', expected, '| got:', actual);
  }
}

async function runTests() {
  const elements = {};
  const toasts = [];
  let resolveStatus = null;
  const statusPromise = new Promise(function(resolve) { resolveStatus = resolve; });
  const global = {
    Promise: Promise,
    Error: Error,
    String: String,
    Object: Object,
    Array: Array,
    Number: Number,
    Date: Date,
    Math: Math,
    JSON: JSON,
    URLSearchParams: URLSearchParams,
    console: console,
    setTimeout: setTimeout,
    currentLang: 'zh',
    adminProfile: function() { return { scope: 'tenant', tenant_id: 'tenant_default' }; },
    api: function() { return statusPromise; },
    showToast: function(msg, kind) { toasts.push({ msg: msg, kind: kind }); },
    getElementById: function(id) { return elements[id] || null; },
  };
  global.window = global;
  global.document = {
    readyState: 'complete',
    documentElement: { lang: 'zh' },
    body: null,
    getElementById: function(id) { return elements[id] || null; },
    addEventListener: function() {},
    querySelectorAll: function() { return []; },
  };

  vm.runInNewContext(fs.readFileSync(path.join(__dirname, 'maclaw-compute-module.js'), 'utf8'), global, { filename: 'maclaw-compute-module.js' });
  await Promise.resolve();

  // Simulate the lazy-loaded provider module appearing after the compute module
  // has already evaluated: its globals are wrapped by the install hook.
  let originalAddCalls = 0;
  global.addLLMProvider = function() { originalAddCalls += 1; };
  global.renderLLMProviders = function() {};
  global.openLLMProviderDialog = function() {};

  // Buttons are created by the provider renderer, after the compute module ran.
  const btn = { hidden: false, disabled: false, style: {}, title: '', attrs: {}, setAttribute: function(k, v) { this.attrs[k] = v; } };
  elements.llmProviderCreateInlineBtn = btn;

  assertEqual(typeof global.installMaClawComputeGate, 'function', 'compute module should export the late-install hook');
  global.installMaClawComputeGate();
  assertEqual(btn.hidden, true, 'provider entry must stay hidden before compute auth resolves');
  global.addLLMProvider();
  assertEqual(originalAddCalls, 0, 'add provider must be blocked before compute auth is confirmed');
  assertEqual(toasts.length, 1, 'blocked add should show the unlock hint');
  assertEqual(toasts[0].kind, 'info', 'unlock hint should be informational');
  assertEqual(String(toasts[0].msg || '').indexOf('HubCenter') >= 0, true, 'unlock hint should explain the HubCenter grant requirement');

  resolveStatus({ allow_external_providers: true, hub_id: 'hub_test' });
  await new Promise(function(resolve) { setTimeout(resolve, 0); });
  assertEqual(global.canAddExternalProvider(), true, 'compute authorization should unlock external providers');

  global.renderLLMProviders();
  assertEqual(btn.hidden, false, 'provider entry should be visible after the provider list renders with a grant');
  assertEqual(btn.style.display, '', 'provider entry display should be restored');

  global.addLLMProvider();
  assertEqual(originalAddCalls, 1, 'add provider should invoke the original action once authorized');
}

runTests().then(function() {
  console.log('\n=== Results: ' + passed + '/' + (passed + failed) + ' passed ===');
  if (failed > 0) process.exit(1);
}).catch(function(err) {
  console.error(err);
  process.exit(1);
});
