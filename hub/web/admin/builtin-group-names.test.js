/*
 * Built-in LLM service group display-name tests.
 * Run with: node hub/web/admin/builtin-group-names.test.js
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

function createContext(lang, withPacks) {
  var context = {
    currentLang: lang,
    console: console,
    JSON: JSON,
    Object: Object,
    String: String
  };
  context.window = context;
  // Order matters: the shared language pick (hubDict) and the Mongolian
  // overlay data must exist before the display helper reads them.
  var files = withPacks ? ['admin-lang.js', 'mn-pack-rest.js', 'builtin-group-names.js'] : ['builtin-group-names.js'];
  files.forEach(function(name) {
    var code = fs.readFileSync(path.join(__dirname, name), 'utf8');
    vm.runInContext(code, vm.createContext(context), { filename: name });
  });
  return context;
}

// Seed spellings as stored by hub/internal/llmservice.
var ZH_OFFICIAL_NAME = 'MaClaw 官方服务组';
var ZH_OFFICIAL_DESC = 'MaClaw 官方 LLM 服务，通过 HubCenter 提供算力';
var EN_OFFICIAL_NAME = 'MaClaw Official Service Group';

function group(id, name, description) {
  return { id: id, name: name || '', description: description || '' };
}

async function runTests() {
  {
    console.log('  Test: fallback resolver localizes the seed names without hubDict');
    var ctx = createContext('en', false);
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', ZH_OFFICIAL_NAME)), EN_OFFICIAL_NAME, 'official seed name localizes to en');
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', ZH_OFFICIAL_NAME, ZH_OFFICIAL_DESC)), EN_OFFICIAL_NAME, 'official name with desc still localizes');
    assertEqual(ctx.llmServiceGroupDisplayDescription(group('maclaw_official_group', ZH_OFFICIAL_NAME, ZH_OFFICIAL_DESC)), 'Official MaClaw LLM service. Compute is served through HubCenter.', 'official seed desc localizes to en');
    assertEqual(ctx.llmServiceGroupDisplayName(group('system-free', 'System Free')), 'System Free', 'system-free stays en in en');
  }

  {
    console.log('  Test: fallback resolver localizes the zh catalog');
    var ctx = createContext('zh', false);
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', ZH_OFFICIAL_NAME)), ZH_OFFICIAL_NAME, 'zh keeps the official seed name');
    assertEqual(ctx.llmServiceGroupDisplayName(group('system-free', 'System Free')), '系统免费服务组', 'system-free localizes to zh');
    assertEqual(ctx.llmServiceGroupDisplayDescription(group('system-free', 'System Free', 'System free LLM service group for Hub/MaClawSrv server-side agents. Binding is enough; no recharge required.')), '供 Hub/MaClawSrv 服务端智能体使用的系统免费 LLM 服务组。绑定即可用，无需充值。', 'system-free desc localizes to zh');
    assertEqual(ctx.llmServiceGroupDisplayName(group('default', 'Default (No Model Access)')), '默认（无模型权限）', 'default localizes to zh');
    assertEqual(ctx.llmServiceBuiltinOfficialProviderName(), 'MaClaw 官方', 'official provider name zh');
  }

  {
    console.log('  Test: hubDict path resolves the Mongolian overlay pack');
    var ctx = createContext('mn', true);
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', ZH_OFFICIAL_NAME)), 'MaClaw Official үйлчилгээний бүлэг', 'official name localizes to mn');
    assertEqual(ctx.llmServiceGroupDisplayDescription(group('maclaw_official_group', ZH_OFFICIAL_NAME, ZH_OFFICIAL_DESC)), 'Албан ёсны MaClaw LLM үйлчилгээ. Тооцооллыг HubCenter-ээр дамжуулан үзүүлнэ.', 'official desc localizes to mn');
    assertEqual(ctx.llmServiceGroupDisplayName(group('system-free', 'System Free')), 'Системийн үнэгүй бүлэг', 'system-free name localizes to mn');
    assertEqual(ctx.llmServiceGroupDisplayName(group('default', 'Default (No Model Access)')), 'Анхдагч (загварын эрхгүй)', 'default name localizes to mn');
    assertEqual(ctx.llmServiceBuiltinOfficialProviderName(), 'MaClaw Official', 'official provider name mn');
  }

  {
    console.log('  Test: option label keeps the id - name composite');
    var ctx = createContext('en', false);
    assertEqual(ctx.llmServiceGroupOptionLabel(group('maclaw_official_group', ZH_OFFICIAL_NAME)), 'maclaw_official_group - MaClaw Official Service Group', 'en option label');
    assertEqual(ctx.llmServiceGroupOptionLabel(group('coding', 'Coding')), 'coding - Coding', 'custom group keeps its name');
    assertEqual(ctx.llmServiceGroupOptionLabel(group('coding', '')), 'coding', 'empty name falls back to the id');
    assertEqual(ctx.llmServiceGroupOptionLabel(group('coding', 'coding')), 'coding', 'name equal to id collapses to the id');
  }

  {
    console.log('  Test: an operator rename always wins over the localized seed');
    var bare = createContext('en', false);
    var renamed = group('maclaw_official_group', '我的官方组');
    assertEqual(bare.llmServiceGroupDisplayName(renamed), '我的官方组', 'en shows the rename');
    var packed = createContext('zh', true);
    packed.currentLang = 'mn';
    assertEqual(packed.llmServiceGroupDisplayName(renamed), '我的官方组', 'mn shows the rename');
    assertEqual(packed.llmServiceGroupDisplayDescription(group('maclaw_official_group', ZH_OFFICIAL_NAME, '自定义说明')), '自定义说明', 'custom description passes through');
    assertEqual(packed.llmServiceGroupDisplayDescription(group('system-free', 'System Free', '自定义说明')), '自定义说明', 'custom system-free description passes through');
  }

  {
    console.log('  Test: every stored seed spelling maps to the localized name');
    var ctx = createContext('en', false);
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', EN_OFFICIAL_NAME)), EN_OFFICIAL_NAME, 'en-stored seed stays en');
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group', ' MaClaw 官方服务组 ')), EN_OFFICIAL_NAME, 'surrounding whitespace still matches the seed');
    assertEqual(ctx.llmServiceGroupDisplayName(group('maclaw_official_group')), EN_OFFICIAL_NAME, 'empty stored name falls back to the localized seed');
  }

  {
    console.log('  Test: unknown and non-builtin ids pass through untouched');
    var ctx = createContext('zh', false);
    assertEqual(ctx.llmServiceGroupDisplayName(group('coding-basic', 'Coding Basic')), 'Coding Basic', 'custom group name untouched');
    assertEqual(ctx.llmServiceGroupDisplayDescription(group('coding-basic', 'Coding Basic', 'desc')), 'desc', 'custom group desc untouched');
  }

  console.log('builtin-group-names: ' + passed + ' passed, ' + failed + ' failed');
  if (failed) process.exit(1);
}

runTests();
