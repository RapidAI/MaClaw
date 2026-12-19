/*
 * Lazy admin module loader tests.
 * Run with: node hub/web/admin/admin-lazy-module-loader.test.js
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

function createRuntime() {
  const scripts = [];
  const opened = [];
  let deferScriptLoad = false;
  let translationsRegistered = false;
  let i18nCalls = 0;
  let languageNotifications = 0;
  const global = {
    Promise: Promise,
    Error: Error,
    String: String,
    Object: Object,
    console: console,
    currentLang: 'zh',
    openTab: function(name) {
      opened.push({ name: name, i18nCalls: i18nCalls });
    },
    applyI18n: function() {
      assertEqual(translationsRegistered, true, 'translations must register before i18n runs');
      i18nCalls += 1;
    },
    AdminTabRegistry: {
      notifyLanguageChange: function(lang) {
        assertEqual(lang, 'zh', 'language notification should use the active language');
        languageNotifications += 1;
      }
    },
    document: {
      createElement: function() {
        return { async: true, src: '', onload: null, onerror: null };
      },
      head: {
        appendChild: function(script) {
          scripts.push(script);
          translationsRegistered = true;
          if (!deferScriptLoad) script.onload();
        }
      }
    }
  };
  global.window = global;
  return {
    global: global,
    scripts: scripts,
    opened: opened,
    deferScriptLoad: function() { deferScriptLoad = true; },
    finishScriptLoad: function(index) { scripts[index].onload(); },
    getI18nCalls: function() { return i18nCalls; },
    getLanguageNotifications: function() { return languageNotifications; }
  };
}

async function runTests() {
  {
    const runtime = createRuntime();
    const source = fs.readFileSync(path.join(__dirname, 'admin-lazy-module-loader.js'), 'utf8');
    vm.runInNewContext(source, runtime.global, { filename: 'admin-lazy-module-loader.js' });

    await runtime.global.loadAdminLazyModule('digital-assets-tab.js');
    assertEqual(runtime.scripts.length, 1, 'direct lazy-module load should insert one script');
    assertEqual(runtime.getI18nCalls(), 1, 'direct lazy-module load should re-apply i18n once');
    assertEqual(runtime.getLanguageNotifications(), 1, 'direct lazy-module load should notify module language listeners');
    assertEqual(runtime.opened.length, 0, 'direct lazy-module load should not navigate');
  }

  const runtime = createRuntime();
  const source = fs.readFileSync(path.join(__dirname, 'admin-lazy-module-loader.js'), 'utf8');
  vm.runInNewContext(source, runtime.global, { filename: 'admin-lazy-module-loader.js' });

  await runtime.global.openTab('digital-assets');
  assertEqual(runtime.scripts.length, 1, 'first lazy tab open should insert one script');
  assertEqual(runtime.scripts[0].src, '/admin/digital-assets-tab.js', 'digital assets should load its module');
  assertEqual(runtime.getI18nCalls(), 1, 'first lazy module load should re-apply i18n once');
  assertEqual(runtime.getLanguageNotifications(), 1, 'first lazy module load should notify module language listeners');
  assertEqual(runtime.opened.length, 1, 'first lazy tab open should reach the original handler');
  assertEqual(runtime.opened[0].i18nCalls, 1, 'i18n should finish before opening the lazy tab');

  await runtime.global.openTab('digital-assets');
  assertEqual(runtime.scripts.length, 1, 'cached lazy module should not insert another script');
  assertEqual(runtime.getI18nCalls(), 1, 'cached lazy module should not repeat full-page i18n');
  assertEqual(runtime.getLanguageNotifications(), 1, 'cached lazy module should not repeat language notifications');
  assertEqual(runtime.opened.length, 2, 'cached lazy tab should still open normally');

  {
    const tenantsRuntime = createRuntime();
    vm.runInNewContext(source, tenantsRuntime.global, { filename: 'admin-lazy-module-loader.js' });
    await tenantsRuntime.global.openTab('tenants');
    assertEqual(tenantsRuntime.scripts.length, 1, 'the tenants tab should load the LLM welfare module');
    assertEqual(tenantsRuntime.scripts[0].src, '/admin/llm-service-tabs.js', 'tenant welfare should load the LLM benefits module');
    assertEqual(tenantsRuntime.opened.length, 1, 'the tenants tab should open after the welfare module loads');
  }

  {
    const systemRuntime = createRuntime();
    vm.runInNewContext(source, systemRuntime.global, { filename: 'admin-lazy-module-loader.js' });
    await systemRuntime.global.openTab('system');
    assertEqual(systemRuntime.scripts.length, 0, 'system settings no longer need the LLM benefits module');
    assertEqual(systemRuntime.opened.length, 1, 'system settings should open without a lazy module');
  }

  {
    const modelRuntime = createRuntime();
    vm.runInNewContext(source, modelRuntime.global, { filename: 'admin-lazy-module-loader.js' });
    await modelRuntime.global.openTab('modelservices');
    assertEqual(modelRuntime.scripts.length, 2, 'Model Services should load both the provider module and the service-group module');
    assertEqual(modelRuntime.scripts[0].src, '/admin/llm-provider-tab.js', 'Model Services should load the provider module first so the add-provider entry renders');
    assertEqual(modelRuntime.scripts[1].src, '/admin/llm-service-tabs.js', 'Model Services should load the service-group module');
    assertEqual(modelRuntime.opened.length, 1, 'Model Services should open after its modules finish loading');
  }

  {
    const providerRuntime = createRuntime();
    vm.runInNewContext(source, providerRuntime.global, { filename: 'admin-lazy-module-loader.js' });
    await providerRuntime.global.openTab('llmproviders');
    assertEqual(providerRuntime.scripts.length, 1, 'LLM EndPoint should load only the provider module');
    assertEqual(providerRuntime.scripts[0].src, '/admin/llm-provider-tab.js', 'LLM EndPoint should load the provider module');
    assertEqual(providerRuntime.opened.length, 1, 'LLM EndPoint should open after the provider module loads');
    assertEqual(providerRuntime.opened[0].name, 'llmproviders', 'LLM EndPoint should open its own tab');
  }

  {
    const pendingRuntime = createRuntime();
    pendingRuntime.deferScriptLoad();
    vm.runInNewContext(source, pendingRuntime.global, { filename: 'admin-lazy-module-loader.js' });
    const pendingLoad = pendingRuntime.global.loadAdminLazyModule('digital-assets-tab.js');
    assertEqual(pendingRuntime.global.isAdminLazyModuleLoaded('digital-assets-tab.js'), false, 'in-flight module should not report as loaded');
    pendingRuntime.finishScriptLoad(0);
    await pendingLoad;
    assertEqual(pendingRuntime.global.isAdminLazyModuleLoaded('digital-assets-tab.js'), true, 'loaded module should report as loaded after its script finishes');
  }
}

runTests().then(function() {
  console.log('\n=== Results: ' + passed + '/' + (passed + failed) + ' passed ===');
  if (failed > 0) process.exit(1);
}).catch(function(err) {
  console.error(err);
  process.exit(1);
});
