/*
 * Lazy-load admin modules that are only needed after their navigation tab is
 * opened. Keep this file ASCII-only because it is part of the admin bundle.
 */
(function(global) {
  var modulesByTab = {
    security: 'security-tab.js',
    approvalroles: 'security-tab.js',
    'digital-assets': 'digital-assets-tab.js',
    tools: 'tools-tab.js',
    llmproviders: 'llm-provider-tab.js',
    // Model Services renders the provider list (and the add-provider entry)
    // from llm-provider-tab.js, and its tab handler calls
    // window.loadLlmProviders(). Load the provider module as a dependency so a
    // fresh reload straight into Model Services does not leave the list empty.
    modelservices: ['llm-provider-tab.js', 'llm-service-tabs.js'],
    servicecards: 'llm-service-tabs.js',
    // The Tenants tab renders the Welfare panel (new-user benefits and quota
    // reset vouchers) from this module. Load it before opening the page so
    // the panel is available without first visiting Model Services.
    tenants: 'llm-service-tabs.js'
  };
  var loads = Object.create(null);
  var navigationRequest = 0;
  var eagerOpenTab = global.openTab;

  function normalizeTabID(tab) {
    return String(tab || '').trim().toLowerCase();
  }

  function loadModule(filename) {
    if (!filename) return Promise.resolve();
    if (loads[filename]) return loads[filename].promise;
    var entry = { loaded: false, promise: null };
    loads[filename] = entry;
    entry.promise = new Promise(function(resolve, reject) {
      var script = document.createElement('script');
      script.src = '/admin/' + filename;
      script.async = false;
      script.onload = function() {
        // Modules may register translations after the initial i18n pass. Apply
        // the active locale as part of loading so both navigation and callers
        // of loadAdminLazyModule receive a fully localized module.
        if (typeof global.applyI18n === 'function') global.applyI18n();
        if (global.AdminTabRegistry && typeof global.AdminTabRegistry.notifyLanguageChange === 'function') {
          global.AdminTabRegistry.notifyLanguageChange(global.currentLang);
        }
        entry.loaded = true;
        resolve();
      };
      script.onerror = function() {
        if (loads[filename] === entry) delete loads[filename];
        reject(new Error('Unable to load admin module: ' + filename));
      };
      document.head.appendChild(script);
    });
    return entry.promise;
  }

  function loadModules(entry) {
    if (Array.isArray(entry)) {
      return entry.reduce(function(chain, filename) {
        return chain.then(function() { return loadModule(filename); });
      }, Promise.resolve());
    }
    return loadModule(entry);
  }

  global.loadAdminLazyModule = loadModule;
  global.isAdminLazyModuleLoaded = function(filename) {
    return !!(loads[filename] && loads[filename].loaded);
  };
  global.openTab = function(name) {
    var request = ++navigationRequest;
    var filename = modulesByTab[normalizeTabID(name)];
    if (!filename || typeof eagerOpenTab !== 'function') return eagerOpenTab(name);
    return loadModules(filename).then(function() {
      if (request === navigationRequest) eagerOpenTab(name);
    }).catch(function(err) {
      console.error(err);
      if (typeof global.showToast === 'function') global.showToast(err.message || String(err), 'error');
    });
  };
})(window);
