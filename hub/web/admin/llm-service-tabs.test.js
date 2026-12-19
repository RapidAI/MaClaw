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
  // Eager shared scripts: the language pick (hubDict), the Mongolian overlay
  // data, and the built-in group display names used by the render helpers.
  ['admin-lang.js', 'mn-pack-rest.js', 'builtin-group-names.js'].forEach(function(name) {
    var shared = fs.readFileSync(path.join(__dirname, name), 'utf8');
    vm.runInContext(shared, vm.createContext(context), { filename: name });
  });
  var code = fs.readFileSync(path.join(__dirname, 'llm-service-tabs.js'), 'utf8');
  code += '\nthis.__setLLMServiceCache = function(value) { llmServiceAdminCache = value; };\n';
  code += 'this.__getLLMServiceCache = function() { return llmServiceAdminCache; };\n';
  code += 'this.__visibleLLMUserBindings = function() { return llmServiceVisibleUserBindings(llmServiceAdminCache && llmServiceAdminCache.user_bindings); };\n';
  code += 'this.__llsGroupOptionLabel = llsGroupOptionLabel;\n';
  code += 'this.__llsGroupName = llsGroupName;\n';
  code += 'this.__llsGroupDescription = llsGroupDescription;\n';
  code += 'this.__llsProviderDisplay = llmServiceProviderDisplay;\n';
  code += 'this.__llsIsOfficialGroup = llsIsOfficialGroup;\n';
  code += 'this.__lsx = lsx;\n';
  code += 'this.__llsNormalizeProviderRef = normalizeLLMServiceProviderRef;\n';
  code += 'this.__setLLMProviderOptions = function(list) { setLLMServiceProviderOptions(list); };\n';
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

// Minimal DOM for the welfare panel tests: two tab sections plus a registry
// of extra elements the tests can plug in per case (doc._els).
function makeWelfareDocument() {
  function makeEl(id) {
    return {
      id: id, className: '', innerHTML: '', children: [], options: [], style: {},
      classList: { add: function() {}, remove: function() {}, toggle: function() {} },
      appendChild: function(child) { child.parentElement = this; this.children.push(child); },
      insertBefore: function(child, anchor) {
        child.parentElement = this;
        var idx = this.children.indexOf(anchor);
        if (idx >= 0) this.children.splice(idx, 0, child); else this.children.push(child);
      },
      remove: function() {},
      querySelector: function() { return null; },
      querySelectorAll: function() { return []; }
    };
  }
  var els = {};
  var tabTenants = makeEl('tab-tenants');
  var edge = makeEl('tenantEdgePolicy');
  edge.parentElement = tabTenants;
  tabTenants.children.push(edge);
  els['tab-tenants'] = tabTenants;
  els['tenantEdgePolicy'] = edge;
  els['tab-system'] = makeEl('tab-system');
  var doc = {
    getElementById: function(id) { return els[id] || null; },
    createElement: function() { return makeEl(''); },
    body: makeEl('body'),
    querySelector: function() { return null; },
    querySelectorAll: function() { return []; },
    addEventListener: function() {},
    _els: els
  };
  return doc;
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

  {
    console.log('  Test: builtin service group names localize by ID in every admin language');
    var official = {
      id: 'maclaw_official_group',
      name: 'MaClaw 官方服务组',
      description: 'MaClaw 官方 LLM 服务，通过 HubCenter 提供算力'
    };
    var ctx = createContext();
    assertEqual(ctx.__llsGroupOptionLabel(official), 'maclaw_official_group - MaClaw Official Service Group', 'en picker label localizes the zh seed');
    ctx.currentLang = 'zh';
    assertEqual(ctx.__llsGroupOptionLabel(official), 'maclaw_official_group - MaClaw 官方服务组', 'zh picker label keeps the seed name');
    ctx.currentLang = 'mn';
    assertEqual(ctx.__llsGroupOptionLabel(official), 'maclaw_official_group - MaClaw Official үйлчилгээний бүлэг', 'mn picker label uses the overlay pack');
  }

  {
    console.log('  Test: system-free and default localize too');
    var ctx = createContext();
    ctx.currentLang = 'zh';
    assertEqual(ctx.__llsGroupOptionLabel({ id: 'system-free', name: 'System Free' }), 'system-free - 系统免费服务组', 'zh system-free option label');
    assertEqual(ctx.__llsGroupOptionLabel({ id: 'default', name: 'Default (No Model Access)' }), 'default - 默认（无模型权限）', 'zh default option label');
    ctx.currentLang = 'en';
    assertEqual(ctx.__llsGroupOptionLabel({ id: 'default', name: '' }), 'default - Default (No Model Access)', 'missing builtin falls back to the localized seed label');
  }

  {
    console.log('  Test: card name and description localize; renames and custom text pass through');
    var ctx = createContext();
    var official = { id: 'maclaw_official_group', name: 'MaClaw 官方服务组', description: 'MaClaw 官方 LLM 服务，通过 HubCenter 提供算力' };
    assertEqual(ctx.__llsGroupName(official), 'MaClaw Official Service Group', 'en card name localizes');
    assertEqual(ctx.__llsGroupDescription(official), 'Official MaClaw LLM service. Compute is served through HubCenter.', 'en card description localizes');
    ctx.currentLang = 'zh';
    assertEqual(ctx.__llsGroupName(official), 'MaClaw 官方服务组', 'zh card name unchanged');
    var renamed = { id: 'maclaw_official_group', name: '我的官方组', description: '自定义说明' };
    assertEqual(ctx.__llsGroupName(renamed), '我的官方组', 'renamed group shows the stored name');
    assertEqual(ctx.__llsGroupDescription(renamed), '自定义说明', 'custom description passes through');
    assertEqual(ctx.__llsGroupName({ id: 'coding', name: 'Coding' }), 'Coding', 'non-builtin group untouched');
  }

  {
    console.log('  Test: the builtin official provider displays localized in every language');
    var ctx = createContext();
    assertEqual(ctx.__llsProviderDisplay({ id: 'maclaw_official', name: 'MaClaw 官方' }), 'MaClaw Official (maclaw_official)', 'en provider display');
    ctx.currentLang = 'zh';
    assertEqual(ctx.__llsProviderDisplay({ id: 'maclaw_official', name: 'MaClaw 官方' }), 'MaClaw 官方 (maclaw_official)', 'zh provider display');
    ctx.currentLang = 'mn';
    assertEqual(ctx.__llsProviderDisplay({ id: 'maclaw_official', name: 'MaClaw 官方' }), 'MaClaw Official (maclaw_official)', 'mn provider display');
    ctx.currentLang = 'en';
    assertEqual(ctx.__llsProviderDisplay({ id: 'coding', name: 'Coding' }), 'Coding (coding)', 'custom provider untouched');
  }

  {
    console.log('  Test: llsIsOfficialGroup recognizes both official spellings');
    var ctx = createContext();
    assert(ctx.__llsIsOfficialGroup('maclaw_official_group'), 'hub official group id matches');
    assert(ctx.__llsIsOfficialGroup('MaClaw_Official_Group'), 'matching is case-insensitive');
    assert(ctx.__llsIsOfficialGroup('maclaw-official'), 'hubcenter official convention id matches');
    assert(!ctx.__llsIsOfficialGroup('coding'), 'custom ids do not match');
  }

  {
    console.log('  Test: the system-free remove toast is localized');
    var ctx = createContext();
    ctx.currentLang = 'zh';
    assertEqual(ctx.__lsx('systemFreeCannotRemove'), 'system-free 组不能删除。', 'zh toast');
    ctx.currentLang = 'mn';
    assertEqual(ctx.__lsx('systemFreeCannotRemove'), 'system-free бүлгийг хасах боломжгүй.', 'mn toast');
  }

  {
    console.log('  Test: typed provider refs resolve in every display language');
    var ctx = createContext();
    ctx.__setLLMProviderOptions([{ id: 'maclaw_official', name: 'MaClaw 官方' }, { id: 'coding', name: 'Coding' }]);
    assertEqual(ctx.__llsNormalizeProviderRef('maclaw_official'), 'maclaw_official', 'exact id wins');
    assertEqual(ctx.__llsNormalizeProviderRef('MaClaw 官方'), 'maclaw_official', 'seed zh name matches by name');
    ctx.currentLang = 'en';
    assertEqual(ctx.__llsNormalizeProviderRef('MaClaw Official'), 'maclaw_official', 'localized en display name resolves as an alias');
    ctx.currentLang = 'mn';
    assertEqual(ctx.__llsNormalizeProviderRef('MaClaw Official'), 'maclaw_official', 'localized mn display name resolves as an alias');
    ctx.currentLang = 'en';
    ctx.__setLLMProviderOptions([{ id: 'maclaw_official', name: 'MaClaw 官方' }, { id: 'custom', name: 'MaClaw Official' }]);
    assertEqual(ctx.__llsNormalizeProviderRef('MaClaw Official'), 'custom', 'a custom provider with the same name wins over the alias');
    assertEqual(ctx.__llsNormalizeProviderRef('unknown provider'), 'unknown provider', 'unknown refs pass through untouched');
  }

  {
    console.log('  Test: welfare mounts into the Tenants tab before the edge-policy card');
    var ctx = createContext();
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    var doc = makeWelfareDocument();
    ctx.document = doc;
    ctx.ensureLLMTenantWelfareUI();
    var tenants = doc.getElementById('tab-tenants');
    var host = tenants.children[0];
    assertEqual(tenants.children.length, 2, 'welfare card and edge policy are the only children');
    assertEqual(host.id, 'tenantWelfareRoot', 'welfare card id');
    assertEqual(host.className, 'item tenant-welfare-card', 'welfare card uses the tenant design language');
    assertEqual(tenants.children[1].id, 'tenantEdgePolicy', 'welfare card sits before the edge-policy card');
    assert(host.innerHTML.indexOf('llmWelfareBenefitSectionLabel') >= 0, 'benefit section label present');
    assert(host.innerHTML.indexOf('llmWelfareVoucherSectionLabel') >= 0, 'voucher section label present');
    assertEqual(doc.getElementById('tab-system').children.length, 0, 'system tab stays clean');
  }

  {
    console.log('  Test: welfare hides for global admins and does not duplicate on reopen');
    var ctx = createContext();
    var doc = makeWelfareDocument();
    ctx.document = doc;
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    ctx.ensureLLMTenantWelfareUI();
    var host = doc.getElementById('tab-tenants').children[0];
    doc._els['tenantWelfareRoot'] = host;
    var hiddenAdds = [];
    host.classList.add = function(cls) { hiddenAdds.push(cls); };
    ctx.adminProfile = function() { return { scope: 'global' }; };
    ctx.ensureLLMTenantWelfareUI();
    assertEqual(hiddenAdds.join(','), 'hidden', 'global admins get the welfare card hidden');
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    ctx.ensureLLMTenantWelfareUI();
    assertEqual(doc.getElementById('tab-tenants').children.length, 2, 'reopening the tab does not duplicate the welfare card');
  }

  {
    console.log('  Test: zero-target benefit issue reports info and keeps the dialog open');
    var ctx = createContext();
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    var doc = makeWelfareDocument();
    var removed = false;
    doc._els['llmNewUserBenefitGroups'] = { options: [{ value: 'g1', selected: true }, { value: '', selected: true }, { value: 'g2', selected: false }] };
    doc._els['llmNewUserBenefitConfirm'] = { disabled: false };
    doc._els['llmNewUserBenefitDialogOverlay'] = { remove: function() { removed = true; } };
    ctx.document = doc;
    var toasts = [];
    ctx.showToast = function(msg, kind) { toasts.push([msg, kind]); };
    ctx.AdminUI = { confirmDialog: function() { return Promise.resolve(true); } };
    var posts = [];
    var baseApi = ctx.api;
    ctx.api = function(url, opts) {
      posts.push({ url: url, body: opts && opts.body });
      if (url === '/api/admin/llm/services/new-user-benefit') return Promise.resolve({ issued: 0, revoked: 0 });
      return baseApi(url, opts);
    };
    await ctx.manageLLMNewUserBenefit('issue');
    assertEqual(posts.length, 1, 'issue posts once');
    assertEqual(JSON.parse(posts[0].body).group_ids.join(','), 'g1', 'empty and unselected options are filtered');
    assertEqual(toasts.length, 1, 'one toast for zero targets');
    assertEqual(toasts[0][0], ctx.__lsx('newUserBenefitNoneEligible'), 'zero targets use the dedicated message');
    assertEqual(toasts[0][1], 'info', 'zero targets are reported as info, not success');
    assert(!removed, 'dialog stays open so the admin can adjust the selection');
    assertEqual(doc._els['llmNewUserBenefitConfirm'].disabled, false, 'confirm button re-enables');
  }

  {
    console.log('  Test: revoke confirms via AdminUI.confirmDialog and success closes the dialog');
    var ctx = createContext();
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    var doc = makeWelfareDocument();
    var removed = false;
    doc._els['llmNewUserBenefitGroups'] = { options: [] };
    doc._els['llmNewUserBenefitConfirm'] = { disabled: false };
    doc._els['llmNewUserBenefitDialogOverlay'] = { remove: function() { removed = true; } };
    ctx.document = doc;
    var toasts = [];
    ctx.showToast = function(msg, kind) { toasts.push([msg, kind]); };
    var confirmCalls = [];
    ctx.AdminUI = { confirmDialog: function(message, options) { confirmCalls.push([message, options]); return Promise.resolve(false); } };
    await ctx.manageLLMNewUserBenefit('revoke');
    assertEqual(confirmCalls.length, 1, 'a declined revoke still asked the custom confirm');
    assert(!!confirmCalls[0][1] && confirmCalls[0][1].danger === true, 'revoke confirm is marked danger');
    assertEqual(toasts.length, 0, 'a declined confirm sends nothing');
    ctx.AdminUI = { confirmDialog: function() { return Promise.resolve(true); } };
    var baseApi = ctx.api;
    ctx.api = function(url, opts) {
      if (url === '/api/admin/llm/services/new-user-benefit') return Promise.resolve({ issued: 2, revoked: 3 });
      return baseApi(url, opts);
    };
    await ctx.manageLLMNewUserBenefit('revoke');
    assertEqual(toasts.length, 1, 'revoked count reported');
    assertEqual(toasts[0][1], 'success', 'non-zero revoke is success');
    assert(removed, 'success closes the dialog');
  }

  {
    console.log('  Test: invalid welfare values abort the save instead of silently defaulting');
    var ctx = createContext();
    ctx.adminProfile = function() { return { scope: 'tenant' }; };
    var doc = makeWelfareDocument();
    doc._els['tenantWelfareRoot'] = { className: '', classList: { add: function() {}, remove: function() {} } };
    doc._els['llmServiceSystemGroups'] = { options: [] };
    doc._els['llmServiceSystemDays'] = { value: '' };
    ctx.document = doc;
    var toasts = [];
    ctx.showToast = function(msg, kind) { toasts.push([msg, kind]); };
    ctx.__setLLMServiceCache(sampleCache());
    await ctx.saveLLMTenantWelfareSettings();
    assertEqual(toasts.length, 1, 'invalid days surface an error toast');
    assertEqual(toasts[0][1], 'error', 'the toast is an error');
    assertEqual(putBody(ctx), null, 'an invalid save sends no PUT');
    doc._els['llmServiceSystemDays'] = { value: '14' };
    doc._els['llmServiceSystemCredits'] = { value: '' };
    await ctx.saveLLMTenantWelfareSettings();
    assertEqual(toasts.length, 2, 'invalid credits surface an error too');
    assertEqual(putBody(ctx), null, 'still no PUT');
  }

  {
    console.log('  Test: welfare i18n keys resolve in en and zh');
    var ctx = createContext();
    ctx.currentLang = 'en';
    assertEqual(ctx.__lsx('welfareTitle'), 'Welfare', 'en title');
    ctx.currentLang = 'zh';
    assertEqual(ctx.__lsx('welfareTitle'), '\u798f\u5229', 'zh title');
    assertEqual(ctx.__lsx('welfareSectionVoucher'), '\u9650\u989d\u91cd\u7f6e\u5238', 'zh voucher section label');
    assert(ctx.__lsx('newUserBenefitNoneEligible') !== 'newUserBenefitNoneEligible', 'zero-target message resolves');
    ctx.currentLang = 'en';
  }

  {
    console.log('  Test: welfare source invariants (mount target, no window.confirm, dialog-only vouchers)');
    var source = fs.readFileSync(path.join(__dirname, 'llm-service-tabs.js'), 'utf8');
    assert(!source.includes('window.confirm'), 'no window.confirm anywhere in the welfare module');
    assert(source.includes('confirmDialog('), 'dangerous welfare actions confirm via AdminUI.confirmDialog');
    assert(!source.includes('fromDialog'), 'reset voucher issuance has no dead non-dialog branch');
    assert(!source.includes('window.issueLLMResetVouchers'), 'the dead issueLLMResetVouchers export is gone');
    assert(source.includes("getElementById('tab-tenants')"), 'welfare mounts into the tenants tab');
    assert(!source.includes("getElementById('tab-system')"), 'welfare no longer touches the system tab');
    assert(source.includes('welfareTitle:'), 'welfare title key exists');
    assert(source.includes('newUserBenefitNoneEligible:'), 'zero-target message key exists');
  }
}

runTests().then(function() {
  console.log('\n=== Results: ' + passed + '/' + (passed + failed) + ' passed ===');
  if (failed > 0) process.exit(1);
}).catch(function(err) {
  console.error(err);
  process.exit(1);
});
