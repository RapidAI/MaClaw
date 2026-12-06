/*
 * Security admin module tests.
 * Run with: node hub/web/admin/security-tab.test.js
 */
'use strict';

const vm = require('vm');
const fs = require('fs');
const path = require('path');

let passed = 0;
let failed = 0;

function assert(condition, message) {
  if (condition) {
    passed++;
  } else {
    failed++;
    console.error('  FAIL:', message);
  }
}

function assertEqual(actual, expected, message) {
  if (actual === expected) {
    passed++;
  } else {
    failed++;
    console.error('  FAIL:', message, '| expected:', JSON.stringify(expected), '| got:', JSON.stringify(actual));
  }
}

function assertIncludes(str, substr, message) {
  if (typeof str === 'string' && str.indexOf(substr) !== -1) {
    passed++;
  } else {
    failed++;
    console.error('  FAIL:', message, '| missing:', JSON.stringify(substr));
  }
}

function assertNotIncludes(str, substr, message) {
  if (typeof str === 'string' && str.indexOf(substr) === -1) {
    passed++;
  } else {
    failed++;
    console.error('  FAIL:', message, '| should not include:', JSON.stringify(substr));
  }
}

function createClassList() {
  var values = {};
  return {
    add: function(name) { values[name] = true; },
    remove: function(name) { delete values[name]; },
    toggle: function(name, on) { if (on) values[name] = true; else delete values[name]; },
    contains: function(name) { return !!values[name]; }
  };
}

function createMockDOM() {
  var elements = {};
  var approvalRoleRows = [];
  function decodeAttr(value) {
    return String(value || '')
      .replace(/&quot;/g, '"')
      .replace(/&#39;/g, "'")
      .replace(/&lt;/g, '<')
      .replace(/&gt;/g, '>')
      .replace(/&amp;/g, '&');
  }
  function attrsFromTag(tag) {
    var attrs = {};
    var re = /([a-zA-Z0-9_-]+(?:-[a-zA-Z0-9_-]+)*)="([^"]*)"/g;
    var match;
    while ((match = re.exec(tag))) attrs[match[1]] = decodeAttr(match[2]);
    return attrs;
  }
  function makeElement(id) {
    var attrs = {};
    var listeners = {};
    var el = {
      id: id || '',
      _innerHTML: '',
      textContent: '',
      value: '',
      disabled: false,
      checked: false,
      style: {},
      _listeners: listeners,
      classList: createClassList(),
      parentNode: null,
      setAttribute: function(name, value) { attrs[name] = String(value); },
      getAttribute: function(name) { return Object.prototype.hasOwnProperty.call(attrs, name) ? attrs[name] : null; },
      addEventListener: function(type, handler) {
        if (!listeners[type]) listeners[type] = [];
        listeners[type].push(handler);
      },
      dispatchEvent: function(event) {
        event = event || {};
        event.target = event.target || el;
        (listeners[event.type] || []).forEach(function(handler) { handler(event); });
      },
      appendChild: function(child) { if (child) child.parentNode = el; },
      removeChild: function(child) { if (child) child.parentNode = null; },
      focus: function() {},
      querySelector: function(selector) {
        if (selector && selector.charAt(0) === '#') return elements[selector.slice(1)] || null;
        if (selector === '[data-approval-assignees]') return el._approvalAssignees || null;
        if (selector === '[data-approval-assignees-json]') return el._approvalAssigneesJSON || null;
        if (selector === '[data-approval-mode]') return el._approvalMode || null;
        return null;
      },
      querySelectorAll: function() { return []; }
    };
    Object.defineProperty(el, 'innerHTML', {
      get: function() { return el._innerHTML; },
      set: function(value) {
        el._innerHTML = String(value || '');
        var idRe = /<([a-zA-Z0-9]+)([^>]*\sid="([^"]+)"[^>]*)>/g;
        var match;
        while ((match = idRe.exec(el._innerHTML))) {
          var id = match[3];
          if (!elements[id]) elements[id] = makeElement(id);
          var tagAttrs = attrsFromTag(match[0]);
          Object.keys(tagAttrs).forEach(function(name) { elements[id].setAttribute(name, tagAttrs[name]); });
          elements[id].parentNode = el;
        }
        if (el.id === 'secApprovalRolesRoot') {
          approvalRoleRows = [];
          var rowRe = /<div class="approval-role-row[^"]*"([^>]*)>/g;
          var rowMatch;
          while ((rowMatch = rowRe.exec(el._innerHTML))) {
            var start = rowMatch.index;
            var next = el._innerHTML.indexOf('<div class="approval-role-row', start + 1);
            var chunk = next === -1 ? el._innerHTML.slice(start) : el._innerHTML.slice(start, next);
            var row = makeElement('approval-role-row-' + approvalRoleRows.length);
            var rowAttrs = attrsFromTag(rowMatch[0]);
            Object.keys(rowAttrs).forEach(function(name) { row.setAttribute(name, rowAttrs[name]); });
            var assigneeMatch = /<input data-approval-assignees value="([^"]*)"/.exec(chunk);
            var jsonMatch = /<input type="hidden" data-approval-assignees-json value="([^"]*)"/.exec(chunk);
            var modeMatch = /<option value="([^"]*)" selected>/.exec(chunk);
            row._approvalAssignees = makeElement('approval-assignees-' + approvalRoleRows.length);
            row._approvalAssignees.value = assigneeMatch ? decodeAttr(assigneeMatch[1]) : '';
            row._approvalAssigneesJSON = makeElement('approval-assignees-json-' + approvalRoleRows.length);
            row._approvalAssigneesJSON.value = jsonMatch ? decodeAttr(jsonMatch[1]) : '';
            row._approvalMode = makeElement('approval-mode-' + approvalRoleRows.length);
            row._approvalMode.value = modeMatch ? decodeAttr(modeMatch[1]) : 'manual';
            approvalRoleRows.push(row);
          }
        }
      }
    });
    return el;
  }
  return {
    elements: elements,
    getElementById: function(id) {
      if (!elements[id]) elements[id] = makeElement(id);
      return elements[id];
    },
    createElement: function(tag) {
      return makeElement(tag);
    },
    querySelectorAll: function(selector) {
      if (selector === '#secApprovalRolesRoot .approval-role-row[data-approval-role-id]') return approvalRoleRows.slice();
      return [];
    },
    body: {
      appendChild: function(el) { if (el) { el.parentNode = this; if (el.id) elements[el.id] = el; } },
      removeChild: function(el) { if (el && el.id && elements[el.id] === el) delete elements[el.id]; }
    },
    addEventListener: function() {},
    readyState: 'complete'
  };
}

function createMockGlobal() {
  var apiCalls = [];
  var toasts = [];
  var registeredTabs = [];
  var languageCallbacks = [];
  var storage = {};
  var mockGlobal = {
    currentLang: 'zh',
    document: createMockDOM(),
    console: console,
    JSON: JSON,
    Date: Date,
    Object: Object,
    String: String,
    Number: Number,
    Array: Array,
    Promise: Promise,
    encodeURIComponent: encodeURIComponent,
    decodeURIComponent: decodeURIComponent,
    localStorage: {
      getItem: function(key) { return Object.prototype.hasOwnProperty.call(storage, key) ? storage[key] : null; },
      setItem: function(key, value) { storage[key] = String(value); },
      removeItem: function(key) { delete storage[key]; }
    },
    AdminTabRegistry: {
      registerTab: function(definition) { registeredTabs.push(definition); },
      onLanguageChange: function(callback) { languageCallbacks.push(callback); }
    },
    showToast: function(msg, type) { toasts.push({ msg: msg, type: type }); },
    setOutput: function() {},
    _s: function(id, prop, value) {
      var el = mockGlobal.document.getElementById(id);
      if (el) el[prop] = value;
    },
    escapeHtml: function(value) {
      return String(value || '').replace(/[&<>"']/g, function(ch) {
        return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch];
      });
    },
    confirm: function() { return true; },
    prompt: function() { return 'Custom Role'; },
    api: async function(url, opts) {
      apiCalls.push({ url: url, opts: opts || {} });
      if (url === '/api/admin/security/approval-roles') {
        if (opts && opts.method === 'PUT') {
          return JSON.parse(opts.body || '{"roles":[]}');
        }
        return { roles: [] };
      }
      if (url === '/api/admin/users') {
        return { users: [
          { email: 'alice@example.com', sn: 'A001', status: 'active' },
          { email: 'bob@example.com', sn: 'B001', status: 'active' }
        ] };
      }
      if (url === '/api/ve/list') {
        return { employees: [
          { id: 'finance-bot', name: 'Finance Bot', status: 'active', visible_group_ids: ['dept-finance'] },
          { id: 'alice-twin', name: 'Alice Twin', status: 'active', owner_email: 'alice@example.com' }
        ] };
      }
      if (url === '/api/admin/security/groups/dept-finance/members') {
        return { members: ['alice@example.com'], children: [] };
      }
      return {};
    },
    _apiCalls: apiCalls,
    _toasts: toasts,
    _registeredTabs: registeredTabs,
    _languageCallbacks: languageCallbacks
  };
  mockGlobal.window = mockGlobal;
  return mockGlobal;
}

function loadSecurityTab(mockGlobal) {
  var code = fs.readFileSync(path.join(__dirname, 'security-tab.js'), 'utf8');
  var script = new vm.Script(code, { filename: 'security-tab.js' });
  var context = vm.createContext(mockGlobal);
  script.runInContext(context);
  return context;
}

async function runTests() {
  console.log('\n--- Test Suite: Approval Roles ---');

  {
    console.log('  Test: approval roles registers as an independent admin tab');
    var g = createMockGlobal();
    loadSecurityTab(g);
    var securityTab = g._registeredTabs.find(function(tab) { return tab && tab.id === 'security'; });
    var approvalTab = g._registeredTabs.find(function(tab) { return tab && tab.id === 'approvalroles'; });
    assert(!!securityTab, 'enterprise management tab should still register');
    assert(!!approvalTab, 'approval roles should register as its own left nav tab');
    assertEqual(approvalTab.title(), '\u5ba1\u6279\u89d2\u8272', 'approval roles tab title should not reuse enterprise management');
    assertEqual(approvalTab.subtitle(), '\u6309\u7ec4\u7ec7\u6216\u804c\u80fd\u914d\u7f6e\u5ba1\u6279\u89d2\u8272\uff0c\u4f9b\u5ba1\u6279\u5de5\u4f5c\u6d41\u8bbe\u8ba1\u5668\u5f15\u7528\u3002', 'approval roles tab subtitle should explain workflow reuse');
  }

  {
    console.log('  Test: approval roles tab renders organization scopes and scoped subjects');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    g.document.getElementById('secApprovalRolesRoot');
    g.__securityAdminState.groupTree = [{
      id: 'root',
      name: 'Company',
      children: [{ id: 'dept-finance', name: 'Finance', children: [] }]
    }];
    g.__securityAdminState.approvalRoleScope = 'department:dept-finance';
    g.__securityAdminState.approvalRolesLoaded = true;
    g.__securityAdminState.approvalRoles = [];
    await ctx.loadApprovalRolesTab();
    await new Promise(function(resolve) { setTimeout(resolve, 0); });
    var html = g.document.elements.secApprovalRolesRoot.innerHTML;
    assertIncludes(html, 'Finance', 'department scope should render');
    assertIncludes(html, 'Alice Twin', 'digital twin owned by department member should render');
    assertIncludes(html, 'Finance Bot', 'department digital employee should render');
    assertNotIncludes(html, 'bob@example.com', 'non-member physical employee should not render for selected department');
  }

  {
    console.log('  Test: function scopes include presets and support add/delete');
    var g = createMockGlobal();
    g.currentLang = 'en';
    var ctx = loadSecurityTab(g);
    g.document.getElementById('secApprovalRolesRoot');
    g.document.getElementById('secApprovalRolesSaveBtn');
    g.__securityAdminState.approvalRoleView = 'function';
    g.__securityAdminState.approvalRoleScope = 'function:hr';
    g.__securityAdminState.approvalRolesLoaded = true;
    g.__securityAdminState.approvalRoles = [];
    await ctx.loadApprovalRolesTab();
    var html = g.document.elements.secApprovalRolesRoot.innerHTML;
    assertIncludes(html, 'HR', 'HR function should be available as a preset');
    assertIncludes(html, 'Sales', 'sales function should be available as a preset');
    assertIncludes(html, 'Risk &amp; Compliance', 'risk and compliance function should be available as a preset');

    g.prompt = function() { throw new Error('native prompt should not be used for approval functions'); };
    ctx.addSecApprovalFunction();
    assert(g.document.elements.approvalFunctionDialogOverlay && g.document.elements.approvalFunctionDialogOverlay.classList.contains('show'), 'add function should open the custom input dialog');
    assertEqual(g.document.elements.approvalFunctionDialogClose.getAttribute('aria-label'), 'Close', 'add function dialog close button should be localized');
    g.document.elements.approvalFunctionNameInput.value = 'Keyboard Function';
    assert((g.document.elements.approvalFunctionNameInput._listeners.keydown || []).length > 0, 'function dialog input should register keydown handlers');
    var prevented = false;
    g.document.elements.approvalFunctionNameInput.dispatchEvent({ type: 'keydown', key: 'Enter', isComposing: true, preventDefault: function() { prevented = true; } });
    assertEqual(prevented, false, 'IME composing Enter should not submit the function dialog');
    assert(!g.__securityAdminState.approvalFunctionScopes.some(function(item) { return item.scopeName === 'Keyboard Function'; }), 'IME composing Enter should not add a function');
    g.document.elements.approvalFunctionNameInput.dispatchEvent({ type: 'keydown', key: 'Enter', isComposing: false, preventDefault: function() { prevented = true; } });
    assertEqual(prevented, true, 'regular Enter should prevent default before submitting');
    assert(g.__securityAdminState.approvalFunctionScopes.some(function(item) { return item.scopeName === 'Keyboard Function'; }), 'regular Enter should submit the function dialog');
    assert(!g.document.elements.approvalFunctionDialogOverlay.classList.contains('show'), 'submitted function dialog should close');
    ctx.addSecApprovalFunction();
    g.document.elements.approvalFunctionNameInput.dispatchEvent({ type: 'keydown', key: 'Escape', preventDefault: function() { prevented = true; } });
    assert(!g.document.elements.approvalFunctionDialogOverlay.classList.contains('show'), 'Escape should close the function dialog');
    ctx.submitSecApprovalFunctionName('HR');
    assertEqual(g.__securityAdminState.approvalRoleScope, 'function:hr', 'duplicate function name should select existing scope');
    assertEqual(g.__securityAdminState.approvalFunctionScopes.filter(function(item) { return item.scopeId === 'hr'; }).length, 1, 'duplicate function name should not create a second HR scope');

    g.__securityAdminState.approvalFunctionScopes = g.__securityAdminState.approvalFunctionScopes.concat([{ scopeId: 'hr_alt', scopeName: ' HR ', custom: true }]);
    await ctx.loadApprovalRolesTab();
    assertEqual(g.__securityAdminState.approvalFunctionScopes.filter(function(item) { return String(item.scopeName || '').trim().toLowerCase() === 'hr'; }).length, 1, 'same function name with another id should be deduped');

    ctx.submitSecApprovalFunctionName('\u4eba\u4e8b');
    var zhScope = g.__securityAdminState.approvalFunctionScopes.find(function(item) { return item.scopeName === '\u4eba\u4e8b'; });
    assert(!!zhScope && /^function_[0-9a-f]{8}$/.test(zhScope.scopeId), 'non-Latin function name should get a stable generated scope id');
    ctx.submitSecApprovalFunctionName(' \u4eba\u4e8b ');
    assertEqual(g.__securityAdminState.approvalFunctionScopes.filter(function(item) { return item.scopeName === '\u4eba\u4e8b'; }).length, 1, 'duplicate non-Latin function name should select existing scope');
    ctx.removeSecApprovalFunction(zhScope.scopeId);

    ctx.submitSecApprovalFunctionName('People Ops');
    html = g.document.elements.secApprovalRolesRoot.innerHTML;
    assertIncludes(html, 'People Ops', 'custom function should render after add');
    assertEqual(g.__securityAdminState.approvalRoleScope, 'function:people_ops', 'new custom function should become selected');
    ctx.addSecApprovalRole();
    assert(g.document.elements.approvalRoleDialogOverlay && g.document.elements.approvalRoleDialogOverlay.classList.contains('show'), 'add role should open the custom input dialog');
    assertEqual(g.document.elements.approvalRoleDialogClose.getAttribute('aria-label'), 'Close', 'add role dialog close button should be localized');
    g.currentLang = 'zh';
    ctx.currentLang = 'zh';
    assert(g._languageCallbacks.length > 0, 'security tab should register a language change callback');
    g._languageCallbacks.forEach(function(callback) { callback(); });
    assertEqual(g.document.elements.approvalRoleDialogTitle.textContent, '\u65b0\u589e\u89d2\u8272', 'open add role dialog title should refresh after language change');
    assertEqual(g.document.elements.approvalRoleDialogCancel.textContent, '\u53d6\u6d88', 'open add role dialog cancel button should refresh after language change');
    assertEqual(g.document.elements.approvalRoleDialogConfirm.textContent, '\u786e\u8ba4', 'open add role dialog confirm button should refresh after language change');
    assertEqual(g.document.elements.approvalRoleDialogClose.getAttribute('aria-label'), '\u5173\u95ed', 'open add role dialog close label should refresh after language change');
    g.currentLang = 'en';
    ctx.currentLang = 'en';
    ctx.closeSecApprovalRoleDialog();
    ctx.submitSecApprovalRoleName('Budget Approver');
    assert(g.__securityAdminState.approvalRoles.some(function(item) { return item.scopeId === 'people_ops' && item.roleName === 'Budget Approver'; }), 'custom role should be added to the current function scope');

    await ctx.saveSecApprovalRoles();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/security/approval-roles' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    assert(body.functionScopes.some(function(item) { return item.scopeId === 'people_ops' && item.scopeName === 'People Ops'; }), 'save payload should include custom function scope');
    assert(!body.roles.some(function(item) { return item.scopeId === 'people_ops'; }), 'save payload should not persist empty function role templates');

    ctx.removeSecApprovalFunction('people_ops');
    html = g.document.elements.secApprovalRolesRoot.innerHTML;
    assertNotIncludes(html, 'People Ops', 'custom function should be removed from scope list');

    g.__securityAdminState.approvalFunctionScopes.slice().forEach(function(scope) {
      ctx.removeSecApprovalFunction(scope.scopeId);
    });
    html = g.document.elements.secApprovalRolesRoot.innerHTML;
    assertIncludes(html, 'No functions yet. Add a function before configuring approval roles.', 'empty function list should explain next step');
    assertNotIncludes(html, 'Add role', 'empty function list should not show add role action');
  }

  {
    console.log('  Test: save persists approval roles through the admin API');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    var saveBtn = g.document.getElementById('secApprovalRolesSaveBtn');
    g.document.getElementById('secApprovalRolesRoot');
    g.__securityAdminState.approvalRolesLoaded = true;
    g.__securityAdminState.approvalRoles = [{
      id: 'role:function:finance:finance_approver',
      view: 'function',
      scopeType: 'function',
      scopeId: 'finance',
      scopeName: 'Finance',
      roleCode: 'finance_approver',
      roleName: 'Finance Approver',
      executionMode: 'digital_review',
      assignees: [{ subjectType: 'user', subjectId: 'alice@example.com', displayName: 'alice@example.com' }]
    }];
    await ctx.saveSecApprovalRoles();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/security/approval-roles' && call.opts.method === 'PUT';
    });
    assert(!!putCall, 'save should PUT approval roles');
    var body = JSON.parse(putCall.opts.body);
    assertEqual(body.roles.length, 1, 'save should include one role');
    assertEqual(body.roles[0].assignees[0].subjectId, 'alice@example.com', 'save should preserve assignee');
    assert(body.functionScopes.some(function(item) { return item.scopeId === 'hr'; }), 'save should include default HR function scope');
    assertEqual(saveBtn.disabled, false, 'save button should be re-enabled after save');
    assert(g._toasts.some(function(item) { return item.type === 'success'; }), 'save should show success toast');
  }

  {
    console.log('  Test: subject picker writes scoped organization assignees before save');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    g.document.getElementById('secApprovalRolesRoot');
    g.document.getElementById('secApprovalRolesSaveBtn');
    g.__securityAdminState.groupTree = [{
      id: 'root',
      name: 'Company',
      children: [{ id: 'dept-finance', name: 'Finance', children: [] }]
    }];
    g.__securityAdminState.approvalRoleScope = 'department:dept-finance';
    g.__securityAdminState.approvalRolesLoaded = true;
    g.__securityAdminState.approvalRoles = [];
    await ctx.loadApprovalRolesTab();
    await ctx.openSecApprovalSubjectPicker('role:department:dept-finance:department_manager');
    assert(g.document.elements.approvalSubjectPickerOverlay && g.document.elements.approvalSubjectPickerOverlay.classList.contains('show'), 'subject picker should open as a visible custom dialog');
    assertEqual(g.document.elements.approvalSubjectPickerClose.getAttribute('aria-label'), '\u5173\u95ed', 'subject picker close button should be localized');
    var pickerHtml = g.document.elements.approvalSubjectList.innerHTML;
    assertIncludes(pickerHtml, 'alice@example.com', 'picker should list department physical employee');
    assertIncludes(pickerHtml, 'Alice Twin', 'picker should list department member digital twin');
    assertIncludes(pickerHtml, 'Finance Bot', 'picker should list department digital employee');
    assertNotIncludes(pickerHtml, 'bob@example.com', 'picker should not list non-member physical employee');
    g.document.elements.approvalSubjectSearch.value = 'no-match-filter';
    ctx.closeSecApprovalSubjectPicker();
    await ctx.openSecApprovalSubjectPicker('role:department:dept-finance:department_manager');
    assertEqual(g.document.elements.approvalSubjectSearch.value, '', 'subject picker search should reset each time it opens');
    pickerHtml = g.document.elements.approvalSubjectList.innerHTML;
    assertIncludes(pickerHtml, 'alice@example.com', 'reopened picker should not keep the previous search filter');

    ctx.toggleSecApprovalSubject('user:alice@example.com', true);
    ctx.toggleSecApprovalSubject('digital_twin:alice-twin', true);
    ctx.toggleSecApprovalSubject('digital_employee:finance-bot', true);
    ctx.confirmSecApprovalSubjectPicker();

    var role = g.__securityAdminState.approvalRoles.find(function(item) {
      return item.id === 'role:department:dept-finance:department_manager';
    });
    assert(!!role, 'confirm should create/update department manager role');
    assertEqual(role.assignees.length, 3, 'confirm should keep all selected assignees');
    assert(role.assignees.some(function(item) { return item.subjectType === 'user' && item.subjectId === 'alice@example.com'; }), 'role should include physical employee');
    assert(role.assignees.some(function(item) { return item.subjectType === 'digital_twin' && item.subjectId === 'alice-twin'; }), 'role should include digital twin');
    assert(role.assignees.some(function(item) { return item.subjectType === 'digital_employee' && item.subjectId === 'finance-bot'; }), 'role should include department digital employee');

    await ctx.saveSecApprovalRoles();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/security/approval-roles' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    var savedRole = body.roles.find(function(item) {
      return item.id === 'role:department:dept-finance:department_manager';
    });
    assert(!!savedRole, 'save payload should include selected department role');
    assertEqual(savedRole.assignees.length, 3, 'save payload should include selected assignees');
  }

  console.log('\n--- Test Suite: User model roles ---');

  {
    console.log('  Test: empty role dropdowns clear a user pin and keep other bindings');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = {
      default_model_roles: { foreground: 'tenant-strong' },
      grants: [{ id: 'grant-1' }],
      cards: [{ id: 'card-1' }],
      user_bindings: [
        { email: 'alice@example.com', user_id: 'u-alice', service_group_ids: ['coding'], model_roles: { foreground: 'old-pin', background: 'worker' } },
        { email: 'bob@example.com', service_group_ids: ['coding'], model_roles: { computer_use: 'vision' } }
      ]
    };
    g.document.getElementById('secUserModelServiceSelect').options = [
      { value: 'coding', selected: true },
      { value: 'chat', selected: false }
    ];
    g.document.getElementById('secUserRoleForeground').value = '';
    g.document.getElementById('secUserRoleBackground').value = '  ';
    g.document.getElementById('secUserRoleComputerUse').value = '';
    await ctx.saveSecUserModelService();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/llm/services' && call.opts.method === 'PUT';
    });
    assert(!!putCall, 'user model-service save should PUT the registry');
    var body = JSON.parse(putCall.opts.body);
    assertEqual(body.default_model_roles, undefined, 'enterprise save should omit tenant loop roles');
    assertEqual(body.grants, undefined, 'enterprise save should omit grants');
    assertEqual(body.cards, undefined, 'enterprise save should omit cards');
    var alice = body.user_bindings.find(function(binding) { return binding.email === 'alice@example.com'; });
    var bob = body.user_bindings.find(function(binding) { return binding.email === 'bob@example.com'; });
    assert(!!alice && !!bob, 'save should keep both user bindings');
    assertEqual(JSON.stringify(alice.model_roles), '{}', 'empty dropdowns should send an empty model_roles object');
    assertEqual(alice.user_id, 'u-alice', 'save should keep the user id');
    assertEqual(alice.service_group_ids.length, 1, 'selected service group should stay');
    assertEqual(bob.model_roles.computer_use, 'vision', 'another user pin should stay');
  }

  {
    console.log('  Test: hidden role editors keep the stored user pin');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    var realGet = g.document.getElementById;
    g.document.getElementById = function(id) {
      if (id === 'secUserRoleForeground' || id === 'secUserRoleBackground' || id === 'secUserRoleComputerUse') return null;
      return realGet(id);
    };
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = {
      user_bindings: [
        { email: 'alice@example.com', user_id: 'u-alice', service_group_ids: ['coding'], model_roles: { background: 'worker' } }
      ]
    };
    g.document.getElementById('secUserModelServiceSelect').options = [{ value: 'coding', selected: true }];
    await ctx.saveSecUserModelService();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/llm/services' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    assertEqual(body.user_bindings[0].model_roles.background, 'worker', 'hidden editors should keep the stored pin');
  }

  {
    console.log('  Test: clearing groups and roles removes that user binding');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = {
      user_bindings: [
        { email: 'alice@example.com', service_group_ids: ['coding'], model_roles: { foreground: 'old-pin' } },
        { email: 'bob@example.com', model_roles: { background: 'worker' } }
      ]
    };
    g.document.getElementById('secUserModelServiceSelect').options = [{ value: 'coding', selected: false }];
    g.document.getElementById('secUserRoleForeground').value = '';
    g.document.getElementById('secUserRoleBackground').value = '';
    g.document.getElementById('secUserRoleComputerUse').value = '';
    await ctx.saveSecUserModelService();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/llm/services' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    assertEqual(body.user_bindings.length, 1, 'cleared user should leave the binding list');
    assertEqual(body.user_bindings[0].email, 'bob@example.com', 'role-only binding for another user should stay');
    assertEqual(body.user_bindings[0].model_roles.background, 'worker', 'other user role pin should stay');
  }

  {
    console.log('  Test: user card selects the stored role pin, including a role-only binding');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    g.__securityAdminState.llmServiceCache = {
      model_service_groups: [
        { id: 'coding', name: 'Coding', models: [{ name: 'worker' }, { name: 'fast' }, { name: 'vision' }] }
      ],
      user_bindings: [
        { email: 'Alice@Example.com', service_group_ids: ['coding'], model_roles: { foreground: 'fast' } },
        { email: 'alice@example.com', model_roles: { background: 'worker', foreground: '   ' } },
        { email: 'bob@example.com', model_roles: { computer_use: 'vision' } }
      ]
    };
    await ctx.selectSecUser('alice@example.com');
    var html = g.document.getElementById('secPolicyPanel').innerHTML;
    assertIncludes(html, 'id="secUserRoleForeground"', 'user card should render the foreground dropdown');
    assertIncludes(html, 'value="fast" selected', 'foreground pin from the first row should stay selected');
    assertIncludes(html, 'value="worker" selected', 'background pin from the later row should be selected');
    assertNotIncludes(html, 'value="vision" selected', 'another user pin should not fill this card');
    await ctx.selectSecUser('bob@example.com');
    html = g.document.getElementById('secPolicyPanel').innerHTML;
    assertIncludes(html, 'value="vision" selected', 'a role-only binding should still fill the computer-use dropdown');
  }

  {
    console.log('  Test: save keeps a user id stored on a later row and both role pins');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = {
      user_bindings: [
        { email: 'Alice@Example.com', service_group_ids: ['coding'], model_roles: { foreground: 'fast' } },
        { email: 'alice@example.com', user_id: 'u-alice', model_roles: { background: 'worker' } },
        { email: 'bob@example.com', user_id: 'u-bob', model_roles: { computer_use: 'vision' } }
      ]
    };
    g.document.getElementById('secUserModelServiceSelect').options = [{ value: 'coding', selected: true }];
    g.document.getElementById('secUserRoleForeground').value = 'fast';
    g.document.getElementById('secUserRoleBackground').value = 'worker';
    g.document.getElementById('secUserRoleComputerUse').value = '';
    await ctx.saveSecUserModelService();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/llm/services' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    var alice = body.user_bindings.find(function(binding) { return binding.email === 'alice@example.com'; });
    var aliceRows = body.user_bindings.filter(function(binding) { return String(binding.email || '').toLowerCase() === 'alice@example.com'; });
    assertEqual(aliceRows.length, 1, 'matching rows should save as one binding');
    assertEqual(alice.user_id, 'u-alice', 'user id on a later row should stay');
    assertEqual(alice.model_roles.foreground, 'fast', 'foreground pin should stay');
    assertEqual(alice.model_roles.background, 'worker', 'background pin from the later row should stay');
    assertEqual(body.user_bindings.find(function(binding) { return binding.email === 'bob@example.com'; }).user_id, 'u-bob', 'another user should stay');
  }

  {
    console.log('  Test: a failed user save leaves the cached bindings unchanged');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    var stored = [
      { email: 'alice@example.com', user_id: 'u-alice', service_group_ids: ['coding'], model_roles: { background: 'worker' } },
      { email: 'bob@example.com', model_roles: { computer_use: 'vision' } }
    ];
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = { user_bindings: stored };
    g.document.getElementById('secUserModelServiceSelect').options = [{ value: 'coding', selected: false }];
    g.document.getElementById('secUserRoleForeground').value = '';
    g.document.getElementById('secUserRoleBackground').value = '';
    g.document.getElementById('secUserRoleComputerUse').value = '';
    var originalApi = g.api;
    g.api = async function(url, opts) {
      if (opts && opts.method === 'PUT') throw new Error('down');
      return originalApi(url, opts);
    };
    await ctx.saveSecUserModelService();
    assertEqual(g.__securityAdminState.llmServiceCache.user_bindings.length, 2, 'failed save should keep both cached bindings');
    assertEqual(g.__securityAdminState.llmServiceCache.user_bindings[0].model_roles.background, 'worker', 'failed save should keep the stored pin');
    assertEqual(g.__securityAdminState.llmServiceCache.user_bindings[1].model_roles.computer_use, 'vision', 'failed save should keep the other user');
  }

  {
    console.log('  Test: hidden editors merge role pins from every row of that user');
    var g = createMockGlobal();
    var ctx = loadSecurityTab(g);
    ctx.reloadSecAuditLogs = async function() {};
    ctx.selectSecUser = async function() {};
    var realGet = g.document.getElementById;
    g.document.getElementById = function(id) {
      if (id === 'secUserRoleForeground' || id === 'secUserRoleBackground' || id === 'secUserRoleComputerUse') return null;
      return realGet(id);
    };
    g.__securityAdminState.selectedUserEmail = 'alice@example.com';
    g.__securityAdminState.llmServiceCache = {
      user_bindings: [
        { email: 'alice@example.com', service_group_ids: ['coding'], model_roles: { foreground: 'fast' } },
        { email: 'alice@example.com', user_id: 'u-alice', model_roles: { background: 'worker' } }
      ]
    };
    g.document.getElementById('secUserModelServiceSelect').options = [{ value: 'coding', selected: true }];
    await ctx.saveSecUserModelService();
    var putCall = g._apiCalls.find(function(call) {
      return call.url === '/api/admin/llm/services' && call.opts.method === 'PUT';
    });
    var body = JSON.parse(putCall.opts.body);
    assertEqual(body.user_bindings.length, 1, 'hidden editors should still collapse the user to one row');
    assertEqual(body.user_bindings[0].user_id, 'u-alice', 'hidden editors should keep the user id');
    assertEqual(body.user_bindings[0].model_roles.foreground, 'fast', 'hidden editors should keep the first row pin');
    assertEqual(body.user_bindings[0].model_roles.background, 'worker', 'hidden editors should keep the later row pin');
  }
}

runTests().then(function() {
  console.log('\n=== Results: ' + passed + '/' + (passed + failed) + ' passed ===');
  if (failed > 0) process.exit(1);
}).catch(function(err) {
  console.error(err);
  process.exit(1);
});
