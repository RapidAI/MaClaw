/*
 * Model service admin binding tests.
 * Run with: node hub/web/admin/llm-service-tabs.test.js
 */
'use strict';

const vm = require('vm');
const fs = require('fs');
const path = require('path');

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
    console.error('  FAIL:', message, '| expected:', JSON.stringify(expected), '| got:', JSON.stringify(actual));
  }
}

function createContext() {
  var apiCalls = [];
  var context = {
    currentLang: 'en',
    console: console,
    JSON: JSON,
    Object: Object,
    String: String,
    Number: Number,
    Array: Array,
    Promise: Promise,
    encodeURIComponent: encodeURIComponent,
    setTimeout: setTimeout,
    clearTimeout: clearTimeout,
    apiCalls: apiCalls,
    api: function(url, opts) {
      apiCalls.push({ url: url, opts: opts || {} });
      if (opts && opts.method === 'PUT') return Promise.resolve(JSON.parse(opts.body));
      return Promise.resolve({});
    },
    showToast: function() {},
    setOutput: function() {},
    escapeHtml: function(value) { return String(value || ''); },
    _s: function() {},
    document: {
      getElementById: function() { return null; },
      createElement: function() { return { id: '', style: {}, classList: { add: function() {}, remove: function() {}, toggle: function() {} }, appendChild: function() {} }; },
      body: { appendChild: function() {} },
      addEventListener: function() {}
    }
  };
  context.window = context;
  var code = fs.readFileSync(path.join(__dirname, 'llm-service-tabs.js'), 'utf8');
  code += '\nthis.__setLLMServiceCache = function(value) { llmServiceAdminCache = value; };\n';
  code += 'this.__getLLMServiceCache = function() { return llmServiceAdminCache; };\n';
  code += 'this.__visibleLLMUserBindings = function() { return llmServiceVisibleUserBindings(llmServiceAdminCache && llmServiceAdminCache.user_bindings); };\n';
  vm.runInContext(code, vm.createContext(context), { filename: 'llm-service-tabs.js' });
  return context;
}

function sampleCache() {
  return {
    model_service_groups: [{ id: 'coding', name: 'Coding' }],
    global_service_group_ids: ['coding'],
    default_new_user_service_groups: ['coding'],
    default_model_roles: { foreground: 'tenant-strong' },
    grants: [{ id: 'grant-1', service_group_id: 'coding' }],
    cards: [{ id: 'card-1' }],
    user_bindings: [
      { email: 'alice@example.com', user_id: 'u-alice', service_group_ids: ['coding'], model_roles: { background: 'worker' } },
      { email: 'bob@example.com', user_id: 'u-bob', model_roles: { foreground: 'fast' } },
      { email: 'carol@example.com', service_group_ids: ['coding'] }
    ]
  };
}

function putBody(context) {
  var call = context.apiCalls.filter(function(item) {
    return item.url === '/api/admin/llm/services?include_cards=false' && item.opts.method === 'PUT';
  }).pop();
  if (!call) return null;
  return JSON.parse(call.opts.body);
}

async function runTests() {
  {
    console.log('  Test: role-only users stay out of the service-group list');
    var ctx = createContext();
    ctx.__setLLMServiceCache(sampleCache());
    var visible = ctx.__visibleLLMUserBindings();
    assertEqual(visible.length, 2, 'only users with service groups are listed');
    assertEqual(visible[0].binding.email, 'alice@example.com', 'first listed user is alice');
    assertEqual(visible[0].idx, 0, 'alice keeps her cache index');
    assertEqual(visible[1].binding.email, 'carol@example.com', 'carol stays listed');
    assertEqual(visible[1].idx, 2, 'carol keeps her cache index behind the hidden role pin');
  }

  {
    console.log('  Test: removing a user clears service groups and keeps the role pin');
    var ctx = createContext();
    ctx.__setLLMServiceCache(sampleCache());
    await ctx.removeLLMServiceUserBinding(0);
    var body = putBody(ctx);
    assert(!!body, 'remove should save the registry');
    assertEqual(body.default_model_roles, undefined, 'model service save should omit tenant loop roles');
    assertEqual(body.grants, undefined, 'model service save should omit grants');
    assertEqual(body.cards, undefined, 'model service save should omit cards');
    var alice = body.user_bindings.find(function(binding) { return binding.email === 'alice@example.com'; });
    var bob = body.user_bindings.find(function(binding) { return binding.email === 'bob@example.com'; });
    var carol = body.user_bindings.find(function(binding) { return binding.email === 'carol@example.com'; });
    assert(!!alice && !!bob && !!carol, 'role pins and the other group binding should stay');
    assertEqual(alice.service_group_ids.length, 0, 'alice service groups should be cleared');
    assertEqual(alice.model_roles.background, 'worker', 'alice role pin should stay');
    assertEqual(alice.user_id, 'u-alice', 'alice user id should stay');
    assertEqual(bob.model_roles.foreground, 'fast', 'hidden role-only binding should stay');
    var visible = ctx.__visibleLLMUserBindings();
    assertEqual(visible.length, 1, 'alice should leave the list after her groups are cleared');
    assertEqual(visible[0].binding.email, 'carol@example.com', 'carol remains the listed binding');
  }

  {
    console.log('  Test: removing a group-only user drops that binding');
    var ctx = createContext();
    ctx.__setLLMServiceCache(sampleCache());
    await ctx.removeLLMServiceUserBinding(2);
    var body = putBody(ctx);
    assert(!!body, 'remove should save the registry');
    assert(!body.user_bindings.some(function(binding) { return binding.email === 'carol@example.com'; }), 'carol should be removed');
    assert(body.user_bindings.some(function(binding) { return binding.email === 'bob@example.com' && binding.model_roles.foreground === 'fast'; }), 'bob role pin should stay');
    var visible = ctx.__visibleLLMUserBindings();
    assertEqual(visible.length, 1, 'only alice remains listed');
    assertEqual(visible[0].binding.email, 'alice@example.com', 'alice remains listed');
  }

  {
    console.log('  Test: a failed remove restores service groups and the role pin');
    var ctx = createContext();
    ctx.api = function() { return Promise.reject(new Error('down')); };
    ctx.__setLLMServiceCache(sampleCache());
    await ctx.removeLLMServiceUserBinding(0);
    var cache = ctx.__getLLMServiceCache();
    assertEqual(cache.user_bindings.length, 3, 'failed remove should keep every binding');
    assertEqual(cache.user_bindings[0].service_group_ids[0], 'coding', 'failed remove should restore alice service groups');
    assertEqual(cache.user_bindings[0].model_roles.background, 'worker', 'failed remove should keep alice role pin');
    assertEqual(cache.user_bindings[0].user_id, 'u-alice', 'failed remove should keep alice user id');
    assertEqual(cache.default_model_roles.foreground, 'tenant-strong', 'failed remove should keep tenant role pins in memory');
    await ctx.removeLLMServiceUserBinding(2);
    cache = ctx.__getLLMServiceCache();
    assert(cache.user_bindings.some(function(binding) { return binding.email === 'carol@example.com'; }), 'failed remove should put a group-only user back');
  }
}

runTests().then(function() {
  console.log('\n=== Results: ' + passed + '/' + (passed + failed) + ' passed ===');
  if (failed > 0) process.exit(1);
}).catch(function(err) {
  console.error(err);
  process.exit(1);
});
