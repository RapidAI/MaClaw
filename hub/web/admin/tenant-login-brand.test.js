/*
 * Tenant brand logo tests: login scope dropdown shows the tenant logo with a
 * monogram placeholder, and the console brand mark swaps to the tenant logo
 * for tenant admins (fixed-size box, aspect ratio preserved).
 * Run with: node hub/web/admin/tenant-login-brand.test.js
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
  assert(String(haystack || '').indexOf(needle) !== -1, message + ' | missing: ' + JSON.stringify(needle));
}

const dir = __dirname;

function read(name) {
  return fs.readFileSync(path.join(dir, name), 'utf8');
}

function makeClassList(el) {
  const set = new Set(String(el.className || '').split(/\s+/).filter(Boolean));
  return {
    contains(name) { return set.has(name); },
    add(name) { set.add(name); el.className = Array.from(set).join(' '); },
    remove(name) { set.delete(name); el.className = Array.from(set).join(' '); },
    toggle(name, force) {
      const next = force === undefined ? !set.has(name) : !!force;
      if (next) set.add(name); else set.delete(name);
      el.className = Array.from(set).join(' ');
      return next;
    }
  };
}

function makeElement(tag) {
  const el = {
    tagName: tag || 'div',
    id: '',
    className: '',
    dataset: {},
    style: {},
    attrs: {},
    children: [],
    listeners: {},
    textContent: '',
    value: '',
    _html: '',
    appendChild(child) { el.children.push(child); return child; },
    setAttribute(name, value) { el.attrs[name] = String(value); },
    getAttribute(name) { return Object.prototype.hasOwnProperty.call(el.attrs, name) ? el.attrs[name] : null; },
    removeAttribute(name) { delete el.attrs[name]; },
    addEventListener(type, fn) { (el.listeners[type] || (el.listeners[type] = [])).push(fn); },
    remove() {},
    focus() {},
    scrollIntoView() {},
    contains() { return false; },
    querySelector() { return null; },
    querySelectorAll() { return []; }
  };
  el.classList = makeClassList(el);
  Object.defineProperty(el, 'innerHTML', {
    configurable: true,
    get() { return el._html; },
    set(html) {
      el._html = String(html || '');
      el.children = [];
    }
  });
  return el;
}

function baseContext(elements, options) {
  const opts = options || {};
  const store = {};
  const created = [];
  const documentStub = {
    title: '',
    documentElement: { lang: '' },
    activeElement: null,
    getElementById(id) { return elements[id] || null; },
    createElement(tag) { const el = makeElement(tag); created.push(el); return el; },
    querySelector(selector) { return opts.querySelector ? opts.querySelector(selector) : null; },
    querySelectorAll() { return []; },
    addEventListener() {}
  };
  return {
    document: documentStub,
    window: null,
    localStorage: {
      getItem(key) { return Object.prototype.hasOwnProperty.call(store, key) ? store[key] : null; },
      setItem(key, value) { store[key] = String(value); },
      removeItem(key) { delete store[key]; }
    },
    currentLang: 'zh',
    requestAnimationFrame(fn) { fn(); },
    Event: function Event(type) { this.type = type; },
    console,
    setTimeout,
    fetch: opts.fetch || function () { return Promise.resolve({ ok: true, json: function () { return Promise.resolve({}); } }); }
  };
}

async function flush() {
  for (let i = 0; i < 20; i += 1) await new Promise((resolve) => setImmediate(resolve));
}

// --- Static contract assertions -------------------------------------------

const indexHTML = read('index.html');
assertIncludes(indexHTML, 'id="loginTenant"', 'login keeps the native select as the value carrier');
assert(!indexHTML.includes('select id="loginTenant" class="tenant-login-native"'), 'native login select ships visible so a failed module load still leaves a usable control');
assertIncludes(indexHTML, 'id="loginTenantSelect"', 'custom login scope dropdown mount exists');
assertIncludes(indexHTML, 'id="tenantLogoURL"', 'create tenant panel has the logo URL field');
assertIncludes(indexHTML, '.brand-mark .brand-mark-logo{width:100%;height:100%;object-fit:contain', 'brand mark keeps the logo aspect ratio inside the fixed box');
assertIncludes(indexHTML, '.brand-mark{flex:0 0 auto;', 'brand mark box cannot be squeezed by the flex row');
assertIncludes(indexHTML, '.tenant-login-option', 'login dropdown option styles exist');
assertIncludes(indexHTML, 'tenant-logo-20261217', 'login page caches are busted');

const adminJS = read('admin.js');
assertIncludes(adminJS, 'function applyTenantBrandMark', 'brand mark renderer exists');
assertIncludes(adminJS, "document.querySelector('#appView .brand-mark')", 'brand mark renderer targets the sidebar mark');
assertIncludes(adminJS, "profile.tenant_logo_url = String(tenant.logo_url || '').trim()", 'tenant context refresh carries the logo');
assertIncludes(adminJS, "!('tenant_logo_url' in profile)", 'admin payloads without the logo key keep the remembered value');

const tenantTab = read('tenant-tab.js');
assertIncludes(tenantTab, 'function renderLoginTenantSelectWidget', 'login dropdown widget renderer exists');
assertIncludes(tenantTab, "select.classList.add('tenant-login-native')", 'widget mounting is what hides the native select');
assertIncludes(tenantTab, 'function tenantLoginLogoHTML', 'tenant option logo chip builder exists');
assertIncludes(tenantTab, 'onerror="this.remove()"', 'logo fallback removes broken images so the monogram shows');
assertIncludes(tenantTab, 'webp/png/jpg/svg', 'logo field label names supported formats');
assertIncludes(tenantTab, "logo_url: val('tenantLogoURL')", 'create tenant sends the logo URL');
assertIncludes(tenantTab, "setText('tenantLogoURLLabel', 'logoURL')", 'create panel logo label is localized');
assertIncludes(tenantTab, "label.addEventListener('click'", 'scope label opens the custom dropdown');

const professionalCSS = read('professional.css');
assertIncludes(professionalCSS, '.tenant-avatar img{position:absolute;inset:0;width:100%;height:100%;object-fit:contain', 'tenant list avatar keeps the logo aspect ratio');

const mnPack = read('mn-pack-core.js');
assertIncludes(mnPack, 'webp/png/jpg/svg', 'Mongolian logo label names supported formats');

// --- VM: brand mark behaviour ---------------------------------------------

function loadAdminModule(elements, options) {
  const context = vm.createContext(baseContext(elements, options));
  context.window = context;
  context.globalThis = context;
  vm.runInContext(read('admin.js'), context, { filename: 'admin.js' });
  return context;
}

(async function testBrandMark() {
  const elements = { appView: makeElement('div'), brandMark: makeElement('div') };
  const mark = elements.brandMark;
  mark.textContent = 'MH';
  const context = loadAdminModule(elements, {
    querySelector(selector) {
      return selector === '#appView .brand-mark' ? mark : null;
    }
  });

  // Global session: placeholder stays.
  context.localStorage.setItem('maclawHubAdminToken', 'token-global');
  context.applyTenantBrandMark();
  assert(mark.textContent === 'MH' && !mark.classList.contains('has-logo'), 'global admin keeps the MH placeholder');

  // Tenant session without a logo: placeholder stays.
  context.localStorage.setItem('maclawHubAdminProfile', JSON.stringify({ scope: 'tenant', tenant_id: 'tenant_default', tenant_name: 'CallPro' }));
  context.applyTenantBrandMark();
  assert(mark.textContent === 'MH' && !mark.classList.contains('has-logo'), 'tenant admin without logo keeps the MH placeholder');

  // Tenant session with a logo: mark swaps to the image.
  context.localStorage.setItem('maclawHubAdminProfile', JSON.stringify({ scope: 'tenant', tenant_id: 'tenant_default', tenant_name: 'CallPro', tenant_logo_url: 'https://cdn.example.com/logo.webp' }));
  context.applyTenantBrandMark();
  assert(mark.classList.contains('has-logo'), 'tenant logo marks the brand box');
  assert(mark.children.length === 1 && String(mark.children[0].src) === 'https://cdn.example.com/logo.webp', 'brand box contains the logo image');
  assert(mark.textContent === '' , 'MH text is replaced by the logo');

  // A fresh admin payload without the logo key keeps the remembered logo...
  context.setAdminProfile({ scope: 'tenant', tenant_id: 'tenant_default', tenant_name: 'CallPro', username: 'admin' });
  assert(String(context.adminProfile().tenant_logo_url) === 'https://cdn.example.com/logo.webp', 'admin payload without the logo key preserves the remembered logo');
  // ...while the tenant-detail refresh carrying an explicit empty value clears it.
  context.updateCurrentTenantContext({ id: 'tenant_default', name: 'CallPro', slug: 'callpro', logo_url: '' });
  assert(context.adminProfile().tenant_logo_url === '', 'tenant refresh with an empty logo clears the remembered logo');
  context.applyTenantBrandMark();
  assert(mark.textContent === 'MH' && !mark.classList.contains('has-logo'), 'cleared logo restores the MH placeholder');

  // Broken logo URL: fall back to the placeholder.
  mark.children[0].onerror();
  assert(mark.textContent === 'MH' && !mark.classList.contains('has-logo'), 'broken logo restores the MH placeholder');

  // Logout: placeholder restored.
  context.localStorage.setItem('maclawHubAdminProfile', JSON.stringify({ scope: 'tenant', tenant_id: 'tenant_default', tenant_name: 'CallPro', tenant_logo_url: 'https://cdn.example.com/logo.webp' }));
  context.applyTenantBrandMark();
  context.localStorage.removeItem('maclawHubAdminToken');
  context.applyTenantBrandMark();
  assert(mark.textContent === 'MH' && !mark.classList.contains('has-logo'), 'logout restores the MH placeholder');
})();

// --- VM: login scope dropdown ---------------------------------------------

(async function testLoginDropdown() {
  const elements = {
    loginTenant: makeElement('select'),
    loginTenantSelect: makeElement('div'),
    loginTenantHint: makeElement('div')
  };
  elements.loginTenant.id = 'loginTenant';
  elements.loginTenant.tagName = 'select';
  const tenants = [
    { id: 'tenant_callpro', slug: 'callpro', name: 'CallPro', logo_url: 'https://cdn.example.com/callpro.webp', domains: ['callpro.mn'] },
    { id: 'tenant_plain', slug: 'plain', name: 'Plain', domains: [] }
  ];
  const context = vm.createContext(baseContext(elements, {
    fetch() {
      return Promise.resolve({ ok: true, json() { return Promise.resolve({ tenants }); } });
    }
  }));
  context.window = context;
  vm.runInContext(read('tenant-tab.js'), context, { filename: 'tenant-tab.js' });

  await context.loadLoginTenants();
  await flush();

  const selectHTML = elements.loginTenant.innerHTML;
  assertIncludes(selectHTML, 'value="tenant_callpro"', 'native select keeps the tenant option');
  assertIncludes(selectHTML, 'value="__global__"', 'native select keeps the global admin option');

  const widgetHTML = elements.loginTenantSelect.innerHTML;
  assertIncludes(widgetHTML, 'class="tenant-login-button"', 'widget renders the dropdown button');
  assertIncludes(widgetHTML, 'class="tenant-login-list"', 'widget renders the option list');
  assertIncludes(widgetHTML, 'data-value="tenant_callpro"', 'option list carries the tenant id');
  assertIncludes(widgetHTML, '<img src="https://cdn.example.com/callpro.webp"', 'branded tenant shows its logo');
  assertIncludes(widgetHTML, 'https://cdn.example.com/callpro.webp" alt="" onerror="this.remove()"', 'logo image falls back on error');
  assertIncludes(widgetHTML, 'CallPro (callpro.mn)', 'option label keeps the tenant name');
  assertIncludes(widgetHTML, 'data-value="tenant_plain"', 'logo-less tenant is listed');
  const plainIdx = widgetHTML.indexOf('data-value="tenant_plain"');
  const nextIdx = widgetHTML.indexOf('data-value=', plainIdx + 1);
  const plainChunk = widgetHTML.slice(plainIdx, nextIdx === -1 ? widgetHTML.length : nextIdx);
  assertIncludes(plainChunk, 'class="tenant-login-logo"', 'logo-less tenant keeps the monogram placeholder chip');
  assert(!plainChunk.includes('<img'), 'logo-less tenant renders no image element');

  // Selecting a tenant updates the value carrier; re-renders keep it.
  const select = elements.loginTenant;
  select.value = 'tenant_callpro';
  await context.loadLoginTenants();
  assert(select.value === 'tenant_callpro', 're-render preserves the selected tenant');
  assertIncludes(elements.loginTenantSelect.innerHTML, '<span class="tenant-login-logo"><img src="https://cdn.example.com/callpro.webp"', 'button shows the selected tenant logo');

  console.log('tenant-login-brand tests: ' + passed + ' passed, ' + failed + ' failed');
  process.exit(failed ? 1 : 0);
})().catch(function (err) {
  console.error('  FAIL: harness error:', err);
  process.exit(1);
});
