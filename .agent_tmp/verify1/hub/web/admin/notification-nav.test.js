/*
 * Pinned-banner link behavior in both admin forms.
 * Run: node hub/web/admin/notification-nav.test.js
 */
'use strict';

const fs = require('fs');
const path = require('path');
const { JSDOM } = require('../../../guiapp/frontend/node_modules/jsdom');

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

function hubWindow() {
  const dom = new JSDOM('<!DOCTYPE html><body><div id="tab-notifications"></div></body>', {
    url: 'http://127.0.0.1/admin/',
    runScripts: 'dangerously',
  });
  const w = dom.window;
  w.I18N = { en: {}, zh: {}, mn: {} };
  w.tr = function (key) { return key; };
  w.escapeHtml = function (value) { return String(value == null ? '' : value); };
  w.toasts = [];
  w.showToast = function (message) { w.toasts.push(String(message)); };
  w.posted = [];
  w.api = function (_url, opts) {
    if (!opts || !opts.body) return Promise.resolve({ items: [] });
    w.posted.push(JSON.parse(opts.body));
    return Promise.resolve({ notification: { status: 'draft' } });
  };
  w.currentLang = 'en';
  w.langHooks = [];
  w.notifTabDef = null;
  w.AdminTabRegistry = {
    registerTab: function (def) { w.notifTabDef = def; },
    onLanguageChange: function (fn) { w.langHooks.push(fn); },
  };
  w.eval(fs.readFileSync(path.join(__dirname, 'create-task-nav.js'), 'utf8'));
  w.eval(fs.readFileSync(path.join(__dirname, 'notification-tab.js'), 'utf8'));
  return w;
}

function centerWindow() {
  const dom = new JSDOM('<!DOCTYPE html><body><div class="main"><section id="tab-notifications" class="panel active"><div id="notifContent"></div></section></div></body>', {
    url: 'http://127.0.0.1/admin/',
    runScripts: 'dangerously',
  });
  const w = dom.window;
  w.I18N_EN = {};
  w.I18N_ZH = {};
  w.I18N_MN = {};
  w.tr = function (key) { return key; };
  w.escapeHtml = function (value) { return String(value == null ? '' : value); };
  w.tabMeta = {};
  w.TAB_ICONS = {};
  w.currentLang = 'zh';
  w.openTab = function () {};
  w.toasts = [];
  w.showToast = function (message) { w.toasts.push(String(message)); };
  w.posted = [];
  w.api = function (_url, opts) {
    if (!opts || !opts.body) return Promise.resolve({ items: [] });
    w.posted.push(JSON.parse(opts.body));
    return Promise.resolve({ notification: { status: 'draft' } });
  };
  w.eval(fs.readFileSync(path.join(__dirname, '../../../hubcenter/web/admin/assets/js/create-task-nav.js'), 'utf8'));
  w.eval(fs.readFileSync(path.join(__dirname, '../../../hubcenter/web/admin/assets/js/notification-admin.js'), 'utf8'));
  return w;
}

function field(doc, id, tag) {
  const el = doc.createElement(tag || 'input');
  el.id = id;
  doc.body.appendChild(el);
  return el;
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise(function(res, rej) { resolve = res; reject = rej; });
  return { promise: promise, resolve: resolve, reject: reject };
}

function flush() {
  return new Promise(function(resolve) { setImmediate(resolve); });
}

function futureLocal() {
  const date = new Date(Date.now() + 2 * 60 * 60 * 1000);
  const local = new Date(date.getTime() - date.getTimezoneOffset() * 60000);
  return local.toISOString().slice(0, 16);
}

function fillHubCreate(w, title) {
  w.document.getElementById('notifInputTitle').value = title;
  w.document.getElementById('notifInputContent').value = 'Body';
}

function fillCenterCreate(w, title) {
  w.document.getElementById('notifTitleInput').value = title;
  w.document.getElementById('notifContentInput').value = 'Body';
}

async function testHubKeepsCustomLinkAcrossLanguageChange() {
  const w = hubWindow();
  w.notifShowCreate();
  const link = w.document.getElementById('notifInputLinkUrl');
  const sel = w.document.getElementById('notifInputGuiNav');
  link.value = 'https://example.com/a';
  sel.value = 'knowledge';
  w.notifGuiNavChanged();
  assertEqual(link.value, 'maclaw://nav/knowledge', 'hub select stores the feature link');
  assert(link.readOnly === true, 'hub feature link is read-only');
  w.currentLang = 'zh';
  w.notifTabDef.onOpen();
  const link2 = w.document.getElementById('notifInputLinkUrl');
  const sel2 = w.document.getElementById('notifInputGuiNav');
  assertEqual(sel2.value, 'knowledge', 'hub language rebuild keeps the feature');
  assertEqual(link2.value, 'maclaw://nav/knowledge', 'hub language rebuild keeps the feature url');
  sel2.value = '';
  w.notifGuiNavChanged();
  assertEqual(link2.value, 'https://example.com/a', 'hub custom https survives the rebuild');
  assert(link2.readOnly === false, 'hub custom link is editable again');
  w.close();
}

async function testHubSubmitDropsHiddenBannerFields() {
  const w = hubWindow();
  w.notifShowCreate();
  w.document.getElementById('notifInputTitle').value = 'Title';
  w.document.getElementById('notifInputContent').value = 'Body';
  w.document.getElementById('notifInputLinkUrl').value = 'javascript:alert(1)';
  w.document.getElementById('notifInputButtonText').value = 'Go';
  await w.notifSubmitCreate('draft');
  assertEqual(w.posted.length, 1, 'hub unpinned create submits');
  assertEqual(w.posted[0].link_url, '', 'hub unpinned create drops the hidden link');
  assertEqual(w.posted[0].button_text, '', 'hub unpinned create drops the hidden button');
  assertEqual(w.posted[0].pinned, false, 'hub unpinned create stays unpinned');
  assertEqual(w.toasts.indexOf('notifErrLink'), -1, 'hub unpinned create does not complain about the hidden link');

  w.notifShowCreate();
  w.document.getElementById('notifInputTitle').value = 'Title';
  w.document.getElementById('notifInputContent').value = 'Body';
  w.document.getElementById('notifInputPinned').checked = true;
  w.document.getElementById('notifInputLinkUrl').value = 'javascript:alert(1)';
  w.toasts.length = 0;
  const before = w.posted.length;
  await w.notifSubmitCreate('draft');
  assertEqual(w.posted.length, before, 'hub pinned bad link does not submit');
  assert(w.toasts.indexOf('notifErrLink') >= 0, 'hub pinned bad link is rejected');

  w.document.getElementById('notifInputGuiNav').value = 'knowledge';
  w.notifGuiNavChanged();
  w.toasts.length = 0;
  await w.notifSubmitCreate('publish');
  const saved = w.posted[w.posted.length - 1];
  assertEqual(saved.pinned, true, 'hub pinned feature create stays pinned');
  assertEqual(saved.link_url, 'maclaw://nav/knowledge', 'hub pinned feature create stores the feature link');
  await flush();
  w.close();
}

async function testCenterKeepsCustomLinkAcrossRebuild() {
  const w = centerWindow();
  const doc = w.document;
  field(doc, 'notifTitleInput');
  field(doc, 'notifContentInput', 'textarea');
  field(doc, 'notifSourceLang', 'select');
  field(doc, 'notifCategorySelect', 'select');
  field(doc, 'notifPrioritySelect', 'select');
  field(doc, 'notifPublishSelect', 'select').value = 'now';
  field(doc, 'notifPublishAtInput');
  field(doc, 'notifExpireAtInput');
  field(doc, 'notifAudienceSelect', 'select').value = 'all';
  field(doc, 'notifImPush').type = 'checkbox';
  field(doc, 'notifPinned').type = 'checkbox';
  field(doc, 'notifPinnedForever').type = 'checkbox';
  const link = field(doc, 'notifLinkUrlInput');
  field(doc, 'notifButtonTextInput');
  const sel = field(doc, 'notifGuiNavSelect', 'select');
  const email = doc.createElement('option');
  email.value = 'email';
  sel.appendChild(email);
  link.value = 'https://example.com/docs';
  sel.value = 'email';
  w.notifGuiNavChanged();
  const draft = w.notifReadCreateDraft();
  assertEqual(draft.customLink, 'https://example.com/docs', 'center draft remembers the custom https');
  link.value = '';
  link.readOnly = false;
  delete link.dataset.customLink;
  sel.value = '';
  w.notifApplyCreateDraft(draft);
  const link2 = doc.getElementById('notifLinkUrlInput');
  const sel2 = doc.getElementById('notifGuiNavSelect');
  assertEqual(sel2.value, 'email', 'center rebuild selects the feature');
  assertEqual(link2.value, 'maclaw://nav/email', 'center rebuild restores the feature url');
  sel2.value = '';
  w.notifGuiNavChanged();
  assertEqual(link2.value, 'https://example.com/docs', 'center custom https survives the rebuild');
  assert(link2.readOnly === false, 'center custom link is editable again');
  w.close();
}

async function testCenterSubmitDropsHiddenBannerFields() {
  const w = centerWindow();
  const doc = w.document;
  field(doc, 'notifTitleInput').value = 'Title';
  field(doc, 'notifContentInput', 'textarea').value = 'Body';
  field(doc, 'notifCategorySelect', 'select');
  field(doc, 'notifPrioritySelect', 'select').value = 'normal';
  field(doc, 'notifAudienceSelect', 'select').value = 'all';
  field(doc, 'notifPublishSelect', 'select').value = 'now';
  field(doc, 'notifPublishAtInput');
  field(doc, 'notifExpireAtInput');
  field(doc, 'notifImPush').type = 'checkbox';
  const pinned = field(doc, 'notifPinned');
  pinned.type = 'checkbox';
  field(doc, 'notifPinnedForever').type = 'checkbox';
  const link = field(doc, 'notifLinkUrlInput');
  link.value = 'javascript:alert(1)';
  field(doc, 'notifButtonTextInput').value = 'Go';
  field(doc, 'notifSourceLang', 'select').value = 'zh-Hans';
  const sel = field(doc, 'notifGuiNavSelect', 'select');
  const email = doc.createElement('option');
  email.value = 'email';
  sel.appendChild(email);
  w.notifSubmit('draft');
  await new Promise(function (resolve) { setImmediate(resolve); });
  assertEqual(w.posted.length, 1, 'center unpinned create submits');
  assertEqual(w.posted[0].link_url, '', 'center unpinned create drops the hidden link');
  assertEqual(w.posted[0].button_text, '', 'center unpinned create drops the hidden button');

  pinned.checked = true;
  link.value = 'javascript:alert(1)';
  w.toasts.length = 0;
  const before = w.posted.length;
  w.notifSubmit('published');
  assertEqual(w.posted.length, before, 'center pinned bad link does not submit');
  assert(w.toasts.indexOf('notifValidationLink') >= 0, 'center pinned bad link is rejected');

  doc.getElementById('notifGuiNavSelect').value = 'email';
  w.notifGuiNavChanged();
  w.toasts.length = 0;
  w.notifSubmit('published');
  await new Promise(function (resolve) { setImmediate(resolve); });
  const saved = w.posted[w.posted.length - 1];
  assertEqual(saved.pinned, true, 'center pinned feature create stays pinned');
  assertEqual(saved.link_url, 'maclaw://nav/email', 'center pinned feature create stores the feature link');
  await flush();
  w.close();
}

async function testHubIgnoresStaleListAndDetailResponses() {
  const w = hubWindow();
  const requests = [];
  w.api = function() {
    const request = deferred();
    requests.push(request);
    return request.promise;
  };
  w.notifTabDef.onOpen();
  w.document.getElementById('notifStatusFilter').value = 'draft';
  w.notifApplyFilters();
  requests[1].resolve({ items: [{ id: 'new', title: 'New result', status: 'draft', category: 'custom' }] });
  await flush();
  requests[0].resolve({ items: [{ id: 'old', title: 'Old result', status: 'published', category: 'custom' }] });
  await flush();
  assertEqual(w.document.querySelector('.notif-row-title').textContent, 'New result', 'hub stale list response is ignored');

  w.notifShowDetail('old-detail');
  w.notifShowCreate();
  requests[2].resolve({ notification: { id: 'old-detail', title: 'Stale detail', status: 'draft', content: '' } });
  await flush();
  assert(!!w.document.getElementById('notifInputTitle'), 'hub stale detail cannot replace a new create form');
  w.close();
}

async function testHubSubmitCannotOverwriteNewForm() {
  const w = hubWindow();
  const request = deferred();
  w.api = function(_url, opts) {
    if (opts && opts.method === 'POST') return request.promise;
    return Promise.resolve({ items: [] });
  };
  w.notifShowCreate();
  fillHubCreate(w, 'Old form');
  const submitting = w.notifSubmitCreate('draft');
  w.notifShowCreate();
  fillHubCreate(w, 'New form');
  request.resolve({ notification: { id: 'saved', status: 'draft' } });
  await submitting;
  assertEqual(w.document.getElementById('notifInputTitle').value, 'New form', 'hub old submit cannot destroy a newer form');
  assertEqual(w.document.getElementById('notifSubmitDraft').disabled, false, 'hub newer form is unlocked after the old request');
  await flush();
  w.close();
}

async function testHubScheduledDraftAndAudienceValidation() {
  const w = hubWindow();
  w.notifShowCreate();
  fillHubCreate(w, 'Scheduled draft');
  w.document.querySelector('input[name="notifPublishMode"][value="scheduled"]').checked = true;
  w.document.getElementById('notifInputPublishAt').value = futureLocal();
  await w.notifSubmitCreate('draft');
  assertEqual(w.posted[0].status, 'draft', 'hub scheduled draft stays a draft');
  assert(!!w.posted[0].publish_at, 'hub scheduled draft retains publish_at');

  w.notifShowCreate();
  fillHubCreate(w, 'Targeted');
  w.document.getElementById('notifInputAudience').value = 'user';
  const before = w.posted.length;
  await w.notifSubmitCreate('draft');
  assertEqual(w.posted.length, before, 'hub empty targeted audience does not submit');
  assertEqual(w.document.getElementById('notifInputAudienceIds').getAttribute('aria-invalid'), 'true', 'hub empty audience is marked invalid');
  await flush();
  w.close();
}

async function testHubDetailStatsAndMarkdownCode() {
  const w = hubWindow();
  w.api = function() {
    return Promise.resolve({ notification: {
      id: 'detail', title: 'Detail', status: 'published', category: 'custom', content: 'Use `**literal**`',
      stats: { total_push: 8, read_count: 2 }
    } });
  };
  await w.notifShowDetail('detail');
  const stats = w.document.querySelector('.notif-stat-grid').textContent;
  assert(stats.indexOf('8') >= 0 && stats.indexOf('25%') >= 0, 'hub detail uses total_push for read rate');
  const code = w.document.querySelector('.notif-detail-content code');
  assert(!!code && code.textContent === '**literal**', 'hub markdown code keeps literal emphasis markers');
  assertEqual(w.document.querySelector('.notif-detail-content strong'), null, 'hub markdown code is not parsed as bold');
  w.close();
}

async function testCenterRowSemanticsAndStaleSubmit() {
  const w = centerWindow();
  w.api = function(_url, opts) {
    if (opts && opts.body) return Promise.resolve({ notification: { id: 'saved', status: 'draft' } });
    return Promise.resolve({ items: [{ id: 'row', title: 'Open me', status: 'draft', category: 'custom' }], total: 1 });
  };
  w.renderNotifList();
  await flush();
  const row = w.document.querySelector('.notif-row');
  assertEqual(row.getAttribute('role'), null, 'center row is not a nested button');
  assertEqual(row.getAttribute('tabindex'), null, 'center row is not a duplicate tab stop');
  assertEqual(row.querySelector('.notif-row-open').tagName, 'BUTTON', 'center title opens detail with a real button');

  const request = deferred();
  w.api = function(_url, opts) {
    if (opts && opts.method === 'POST') return request.promise;
    return Promise.resolve({ hubs: [] });
  };
  w.renderNotifCreate();
  fillCenterCreate(w, 'Old center form');
  w.notifSubmit('draft');
  w.renderNotifCreate();
  fillCenterCreate(w, 'New center form');
  request.resolve({ notification: { id: 'saved', status: 'draft' } });
  await flush();
  assertEqual(w.document.getElementById('notifTitleInput').value, 'New center form', 'center old submit cannot destroy a newer form');
  assertEqual(w.document.getElementById('notifSubmitDraft').disabled, false, 'center newer form is unlocked after the old request');
  await flush();
  w.close();
}

async function testCenterScheduledDraftAndPagerNames() {
  const w = centerWindow();
  w.api = function(_url, opts) {
    if (opts && opts.body) {
      w.posted.push(JSON.parse(opts.body));
      return Promise.resolve({ notification: { id: 'saved', status: 'draft' } });
    }
    return Promise.resolve({ items: [], total: 0, hubs: [] });
  };
  w.renderNotifCreate();
  fillCenterCreate(w, 'Scheduled center draft');
  w.document.getElementById('notifPublishSelect').value = 'scheduled';
  w.document.getElementById('notifPublishAtInput').value = futureLocal();
  w.notifSubmit('draft');
  await flush();
  assertEqual(w.posted[0].status, 'draft', 'center scheduled draft stays a draft');
  assert(!!w.posted[0].publish_at, 'center scheduled draft retains publish_at');

  w.notifPage = 2;
  w.notifPaintListBody([{ id: 'row', title: 'Row', status: 'draft', category: 'custom' }], 21);
  const buttons = w.document.querySelectorAll('#notifPager button');
  assertEqual(buttons[0].getAttribute('aria-label'), 'notifPagePrevious', 'center previous pager is named');
  assertEqual(buttons[1].getAttribute('aria-label'), 'notifPageNext', 'center next pager is named');
  await flush();
  w.close();
}

async function testHubScheduledDraftRequiresTimeAndClearsAudienceError() {
  const w = hubWindow();
  w.notifShowCreate();
  fillHubCreate(w, 'Scheduled without time');
  w.document.querySelector('input[name="notifPublishMode"][value="scheduled"]').checked = true;
  await w.notifSubmitCreate('draft');
  assertEqual(w.posted.length, 0, 'hub scheduled draft without time does not submit');
  assert(w.toasts.indexOf('notifErrPublishAt') >= 0, 'hub scheduled draft without time reports validation');

  w.document.querySelector('input[name="notifPublishMode"][value="now"]').checked = true;
  w.document.getElementById('notifInputAudience').value = 'user';
  await w.notifSubmitCreate('draft');
  const ids = w.document.getElementById('notifInputAudienceIds');
  assertEqual(ids.getAttribute('aria-invalid'), 'true', 'hub targeted audience starts invalid');
  ids.value = 'user-1';
  ids.dispatchEvent(new w.Event('input', { bubbles: true }));
  assertEqual(ids.getAttribute('aria-invalid'), null, 'hub audience input clears its invalid state');

  ids.value = '';
  await w.notifSubmitCreate('draft');
  w.document.getElementById('notifInputAudience').value = 'all';
  w.notifAudienceChanged();
  assertEqual(ids.getAttribute('aria-invalid'), null, 'hub audience change clears its invalid state');
  w.close();
}

async function testHubFiltersInvalidatePendingDetail() {
  const w = hubWindow();
  const requests = [];
  w.api = function() {
    const request = deferred();
    requests.push(request);
    return request.promise;
  };
  w.notifTabDef.onOpen();
  requests[0].resolve({ items: [{ id: 'row', title: 'Row', status: 'published', category: 'custom' }] });
  await flush();
  w.notifShowDetail('pending-detail');
  w.document.getElementById('notifStatusFilter').value = 'draft';
  w.notifApplyFilters();
  requests[1].resolve({ notification: { id: 'pending-detail', title: 'Stale detail', status: 'published', content: '' } });
  await flush();
  assertEqual(w.document.querySelector('.notif-detail'), null, 'hub stale detail cannot replace a filtered list');
  requests[2].resolve({ items: [{ id: 'draft', title: 'Filtered draft', status: 'draft', category: 'custom' }] });
  await flush();
  assertEqual(w.document.querySelector('.notif-row-title').textContent, 'Filtered draft', 'hub filtered list remains visible');
  w.close();
}

async function testHubMutationLockWaitsForListRefresh() {
  const w = hubWindow();
  const refresh = deferred();
  let refreshing = false;
  let revokeCalls = 0;
  w.confirm = function() { return true; };
  w.api = function(_url, opts) {
    if (opts && opts.method === 'POST') {
      revokeCalls += 1;
      return Promise.resolve({});
    }
    if (refreshing) return refresh.promise;
    return Promise.resolve({ items: [{ id: 'row', title: 'Row', status: 'published', category: 'custom' }] });
  };
  w.notifTabDef.onOpen();
  await flush();
  refreshing = true;
  const revoking = w.notifRevokeItem('row');
  await flush();
  w.notifRevokeItem('row');
  assertEqual(revokeCalls, 1, 'hub revoke stays locked until the list refresh finishes');
  refresh.resolve({ items: [{ id: 'row', title: 'Row', status: 'revoked', category: 'custom' }] });
  await revoking;
  assertEqual(w.document.querySelector('.notif-row').getAttribute('data-status'), 'revoked', 'hub revoke refreshes the row before unlocking');
  w.close();
}

async function testHubMutationLockWaitsForSupersedingRefresh() {
  const w = hubWindow();
  const firstRefresh = deferred();
  const secondRefresh = deferred();
  let getCalls = 0;
  let revokeCalls = 0;
  w.confirm = function() { return true; };
  w.api = function(_url, opts) {
    if (opts && opts.method === 'POST') {
      revokeCalls += 1;
      return Promise.resolve({});
    }
    getCalls += 1;
    if (getCalls === 2) return firstRefresh.promise;
    if (getCalls === 3) return secondRefresh.promise;
    return Promise.resolve({ items: [{ id: 'row', title: 'Row', status: 'published', category: 'custom' }] });
  };
  w.notifTabDef.onOpen();
  await flush();
  const revoking = w.notifRevokeItem('row');
  await flush();
  w.document.getElementById('notifStatusFilter').value = 'revoked';
  w.notifApplyFilters();
  firstRefresh.resolve({ items: [{ id: 'row', title: 'Row', status: 'published', category: 'custom' }] });
  await flush();
  w.notifRevokeItem('row');
  assertEqual(revokeCalls, 1, 'hub superseded refresh cannot unlock a pending mutation');
  secondRefresh.resolve({ items: [{ id: 'row', title: 'Row', status: 'revoked', category: 'custom' }] });
  await revoking;
  assertEqual(w.document.querySelector('.notif-row').getAttribute('data-status'), 'revoked', 'hub mutation waits for the newest filtered refresh');
  w.notifRevokeItem('row');
  await flush();
  assertEqual(revokeCalls, 2, 'hub mutation unlocks after the newest refresh completes');
  w.close();
}

async function testCenterSubmitKeepsEditsMadeAfterLanguageRelabel() {
  const w = centerWindow();
  const request = deferred();
  w.api = function(_url, opts) {
    if (opts && opts.method === 'POST') return request.promise;
    return Promise.resolve({ hubs: [] });
  };
  w.renderNotifCreate();
  fillCenterCreate(w, 'Submitted version');
  w.notifSubmit('draft');
  w.currentLang = 'en';
  w.openTab('notifications');
  const title = w.document.getElementById('notifTitleInput');
  title.value = 'Newer unsaved edit';
  title.dispatchEvent(new w.Event('input', { bubbles: true }));
  request.resolve({ notification: { id: 'saved', status: 'draft' } });
  await flush();
  await flush();
  assertEqual(w.document.getElementById('notifTitleInput').value, 'Newer unsaved edit', 'center old submit keeps newer edits after relabel');
  assert(w.toasts.indexOf('notifSavedWithUnsavedChanges') >= 0, 'center old submit explains that newer edits remain unsaved');
  assertEqual(w.document.getElementById('notifSubmitDraft').disabled, false, 'center form unlocks after the stale submit');
  w.close();
}

async function testCenterRefreshesHubCacheForCreateAndDetail() {
  const w = centerWindow();
  let hubLoads = 0;
  w.api = function(url) {
    if (url === '/api/admin/hubs') {
      hubLoads += 1;
      return Promise.resolve({ hubs: hubLoads < 3 ? [] : [{ id: 'new-hub', name: 'New Hub', tenants: [] }] });
    }
    if (url.indexOf('/api/v1/admin/notifications/') === 0) {
      return Promise.resolve({ notification: {
        id: 'detail', title: 'Detail', status: 'published', category: 'custom', content: '',
        cascade_results: [{ hub_id: 'new-hub', status: 'success' }]
      } });
    }
    return Promise.resolve({ items: [], total: 0 });
  };
  w.renderNotifCreate();
  await flush();
  assertEqual(hubLoads, 1, 'center first create loads hubs');
  w.renderNotifList();
  w.renderNotifCreate();
  await flush();
  assertEqual(hubLoads, 2, 'center new create refreshes an empty hub cache');
  w.renderNotifDetail('detail');
  await flush();
  await flush();
  assertEqual(hubLoads, 3, 'center detail refreshes hubs when a cascade name is unknown');
  assert(w.document.querySelector('.notif-cascade-table').textContent.indexOf('New Hub') >= 0, 'center detail resolves the newly registered hub name');
  w.close();
}

async function testCenterForcedHubRefreshWaitsForOlderRequest() {
  const w = centerWindow();
  const firstLoad = deferred();
  let hubLoads = 0;
  w.api = function(url) {
    if (url === '/api/admin/hubs') {
      hubLoads += 1;
      if (hubLoads === 1) return firstLoad.promise;
      return Promise.resolve({ hubs: [{ id: 'new-hub', name: 'New Hub', tenants: [] }] });
    }
    if (url.indexOf('/api/v1/admin/notifications/') === 0) {
      return Promise.resolve({ notification: {
        id: 'detail', title: 'Detail', status: 'published', category: 'custom', content: '',
        cascade_results: [{ hub_id: 'new-hub', status: 'success' }]
      } });
    }
    return Promise.resolve({ items: [], total: 0 });
  };
  w.renderNotifCreate();
  await flush();
  assertEqual(hubLoads, 1, 'center create starts the older hub request');
  w.renderNotifDetail('detail');
  await flush();
  assertEqual(hubLoads, 1, 'center forced refresh waits for the older hub request');
  firstLoad.resolve({ hubs: [] });
  await flush();
  await flush();
  await flush();
  assertEqual(hubLoads, 2, 'center forced refresh issues a newer hub request');
  assert(w.document.querySelector('.notif-cascade-table').textContent.indexOf('New Hub') >= 0, 'center forced refresh resolves a hub registered after the older request');
  w.close();
}

async function testCenterScheduledDraftRequiresTime() {
  const w = centerWindow();
  w.api = function() { return Promise.resolve({ hubs: [] }); };
  w.renderNotifCreate();
  fillCenterCreate(w, 'Scheduled without time');
  w.document.getElementById('notifPublishSelect').value = 'scheduled';
  w.notifSubmit('draft');
  await flush();
  assertEqual(w.posted.length, 0, 'center scheduled draft without time does not submit');
  assert(w.toasts.indexOf('notifValidationPublishAt') >= 0, 'center scheduled draft without time reports validation');
  assertEqual(w.document.getElementById('notifSubmitDraft').disabled, false, 'center validation failure leaves the form unlocked');
  w.close();
}

async function testFeatureLinksIncludeSettingsTabsAndCheckin() {
  const w = hubWindow();
  w.notifShowCreate();
  const sel = w.document.getElementById('notifInputGuiNav');
  const values = Array.from(sel.options).map(function(option) { return option.value; });
  assertEqual(values.length, 57, 'hub feature list has the blank choice plus every page');
  assert(values.indexOf('create-task') === values.indexOf('tasks') + 1, 'hub lists create-task directly after tasks');
  ['settings-general', 'settings-llm', 'settings-llm-providers', 'settings-assets', 'checkin', 'companion', 'settings-pet-store', 'online-update', 'settings-bot-catalog', 'bots'].forEach(function(id) {
    assert(values.indexOf(id) >= 0, 'hub feature list includes ' + id);
  });
  const llm = values.indexOf('settings-llm');
  const providers = values.indexOf('settings-llm-providers');
  assert(llm >= 0 && providers === llm + 1, 'hub lists provider management directly after LLM config');
  assert(values.indexOf('companion') === values.indexOf('knowledge') + 1, 'hub lists the companion directly after knowledge');
  assert(values.indexOf('settings-pet-store') === values.indexOf('settings-pet') + 1, 'hub lists the pet store directly after pet');
  assert(values[values.length - 1] === 'online-update', 'hub lists online update last');
  assert(sel.innerHTML.indexOf('notifNavGroupSettingsEssentials') >= 0, 'hub groups the settings tabs');
  sel.value = 'settings-llm-providers';
  w.notifGuiNavChanged();
  assertEqual(w.document.getElementById('notifInputLinkUrl').value, 'maclaw://nav/settings-llm-providers', 'hub provider management stores its feature link');
  sel.value = 'checkin';
  w.notifGuiNavChanged();
  assertEqual(w.document.getElementById('notifInputLinkUrl').value, 'maclaw://nav/checkin', 'hub check-in stores its feature link');
  sel.value = 'companion';
  w.notifGuiNavChanged();
  assertEqual(w.document.getElementById('notifInputLinkUrl').value, 'maclaw://nav/companion', 'hub companion stores its feature link');
  sel.value = 'settings-pet-store';
  w.notifGuiNavChanged();
  assertEqual(w.document.getElementById('notifInputLinkUrl').value, 'maclaw://nav/settings-pet-store', 'hub pet store stores its feature link');
  sel.value = 'online-update';
  w.notifGuiNavChanged();
  assertEqual(w.document.getElementById('notifInputLinkUrl').value, 'maclaw://nav/online-update', 'hub online update stores its feature link');
  await flush();
  w.close();

  const center = centerWindow();
  center.renderNotifCreate();
  const centerSel = center.document.getElementById('notifGuiNavSelect');
  const centerValues = Array.from(centerSel.options).map(function(option) { return option.value; });
  assertEqual(centerValues.length, 57, 'center feature list has the blank choice plus every page');
  assert(centerValues.indexOf('create-task') === centerValues.indexOf('tasks') + 1, 'center lists create-task directly after tasks');
  assert(centerValues.indexOf('settings-llm-providers') === centerValues.indexOf('settings-llm') + 1, 'center lists provider management directly after LLM config');
  assert(centerValues.indexOf('companion') === centerValues.indexOf('knowledge') + 1, 'center lists the companion directly after knowledge');
  assert(centerValues.indexOf('settings-pet-store') === centerValues.indexOf('settings-pet') + 1, 'center lists the pet store directly after pet');
  assert(centerValues[centerValues.length - 1] === 'online-update', 'center lists online update last');
  assert(centerValues.indexOf('checkin') >= 0, 'center feature list includes check-in');
  centerSel.value = 'checkin';
  center.notifGuiNavChanged();
  assertEqual(center.document.getElementById('notifLinkUrlInput').value, 'maclaw://nav/checkin', 'center check-in stores its feature link');
  centerSel.value = 'companion';
  center.notifGuiNavChanged();
  assertEqual(center.document.getElementById('notifLinkUrlInput').value, 'maclaw://nav/companion', 'center companion stores its feature link');
  centerSel.value = 'settings-pet-store';
  center.notifGuiNavChanged();
  assertEqual(center.document.getElementById('notifLinkUrlInput').value, 'maclaw://nav/settings-pet-store', 'center pet store stores its feature link');
  centerSel.value = 'online-update';
  center.notifGuiNavChanged();
  assertEqual(center.document.getElementById('notifLinkUrlInput').value, 'maclaw://nav/online-update', 'center online update stores its feature link');
  await flush();
  center.close();
}

const LOCAL_TASK_URL = 'maclaw://nav/create-task?cmd=hello+world&place=local&type=chat';
const REMOTE_TASK_URL = 'maclaw://nav/create-task?cmd=fix+it&dir=%2Fsrv%2Fapp&host=10.0.0.8&pass=p%40ss&place=remote&port=22&type=coding&user=root';

function pickRemote(doc) {
  doc.getElementById('notifTaskPlaceLocal').checked = false;
  doc.getElementById('notifTaskPlaceCloud').checked = false;
  doc.getElementById('notifTaskPlaceRemote').checked = true;
}

async function testCreateTaskWizard() {
  const w = hubWindow();
  w.notifShowCreate();
  const sel = w.document.getElementById('notifInputGuiNav');
  const input = w.document.getElementById('notifInputLinkUrl');
  sel.value = 'knowledge';
  w.notifGuiNavChanged();
  sel.value = 'create-task';
  w.notifGuiNavChanged();
  assert(!!w.document.getElementById('notifTaskWizard'), 'choosing create-task opens the wizard');
  assertEqual(input.value, 'maclaw://nav/knowledge', 'opening the wizard keeps the previous link');
  w.document.getElementById('notifTaskWizardNext').click();
  w.document.getElementById('notifTaskWizardNext').click();
  assert(w.document.getElementById('notifTaskStepCommand').style.display !== 'none', 'two Next clicks reach the command step');
  w.document.getElementById('notifTaskCommand').value = 'hello world';
  w.document.getElementById('notifTaskWizardNext').click();
  assertEqual(input.value, LOCAL_TASK_URL, 'local chat wizard writes the canonical link');
  assert(!w.document.getElementById('notifTaskWizard'), 'finishing the wizard closes it');
  assertEqual(sel.value, 'create-task', 'finishing selects create-task');
  const edit = w.document.getElementById('notifTaskWizardEdit');
  assert(!!edit && edit.style.display !== 'none', 'a saved create-task link shows edit');
  edit.click();
  assertEqual(w.document.getElementById('notifTaskCommand').value, 'hello world', 'edit reopens the command');
  w.document.getElementById('notifTaskWizardCancel').click();
  assertEqual(input.value, LOCAL_TASK_URL, 'cancel from edit keeps the link');
  assertEqual(sel.value, 'create-task', 'cancel from edit keeps the selection');

  sel.value = 'knowledge';
  w.notifGuiNavChanged();
  sel.value = 'create-task';
  w.notifGuiNavChanged();
  w.document.getElementById('notifTaskWizardCancel').click();
  assertEqual(sel.value, 'knowledge', 'cancel restores the previous feature');
  assertEqual(input.value, 'maclaw://nav/knowledge', 'cancel keeps the knowledge link');

  sel.value = 'create-task';
  w.notifGuiNavChanged();
  pickRemote(w.document);
  w.document.getElementById('notifTaskWizardNext').click();
  assert(w.document.getElementById('notifTaskStepServer').style.display !== 'none', 'remote skips type and shows the server step');
  w.document.getElementById('notifTaskHost').value = '10.0.0.8';
  w.document.getElementById('notifTaskPort').value = '22';
  w.document.getElementById('notifTaskUser').value = 'root';
  w.document.getElementById('notifTaskPass').value = 'p@ss';
  w.document.getElementById('notifTaskDir').value = '/srv/app';
  w.document.getElementById('notifTaskWizardNext').click();
  w.document.getElementById('notifTaskCommand').value = 'fix it';
  w.document.getElementById('notifTaskWizardNext').click();
  assertEqual(input.value, REMOTE_TASK_URL, 'remote wizard writes the canonical link');

  sel.value = 'knowledge';
  w.notifGuiNavChanged();
  sel.value = 'create-task';
  w.notifGuiNavChanged();
  w.document.getElementById('notifTaskWizardNext').click();
  w.document.getElementById('notifTaskWizardNext').click();
  w.document.getElementById('notifTaskCommand').value = 'a'.repeat(450);
  w.document.getElementById('notifTaskWizardNext').click();
  assert(!!w.document.getElementById('notifTaskWizard'), 'an over-long command stays on the wizard');
  assertEqual(w.document.getElementById('notifTaskWizardError').textContent, 'notifTaskTooLong', 'an over-long command reports the length error');
  assertEqual(input.value, 'maclaw://nav/knowledge', 'an over-long command does not write the link');
  w.document.getElementById('notifTaskWizardCancel').click();

  const html = w.notifLinkValueHTML(REMOTE_TASK_URL);
  assert(html.indexOf('p@ss') < 0 && html.indexOf('p%40ss') < 0, 'hub list hides the password');
  assert(html.indexOf('notifNavCreateTask') >= 0, 'hub list shows the create-task label');
  assertEqual(w.notifFormatCreateTaskLink({ place: 'local', type: 'chat', command: 'a*b' }), 'maclaw://nav/create-task?cmd=a%2Ab&place=local&type=chat', 'star is encoded like Go');
  assertEqual(w.notifParseCreateTaskLink('maclaw://nav/create-task?cmd=a%2Ab&place=local&type=chat').command, 'a*b', 'star decodes');
  assertEqual(w.notifFormatCreateTaskLink({ place: 'cloud', type: 'coding', command: '\u4f60\u597d' }), 'maclaw://nav/create-task?cmd=%E4%BD%A0%E5%A5%BD&place=cloud&type=coding', 'unicode is encoded like Go');
  await flush();
  w.close();

  const center = centerWindow();
  center.renderNotifCreate();
  const centerSel = center.document.getElementById('notifGuiNavSelect');
  const centerInput = center.document.getElementById('notifLinkUrlInput');
  centerSel.value = 'knowledge';
  center.notifGuiNavChanged();
  centerSel.value = 'create-task';
  center.notifGuiNavChanged();
  assert(!!center.document.getElementById('notifTaskWizard'), 'center wizard opens');
  assertEqual(centerInput.value, 'maclaw://nav/knowledge', 'center wizard does not write a bare url');
  center.document.getElementById('notifTaskWizardNext').click();
  center.document.getElementById('notifTaskWizardNext').click();
  center.document.getElementById('notifTaskCommand').value = 'hello world';
  center.document.getElementById('notifTaskWizardNext').click();
  assertEqual(centerInput.value, LOCAL_TASK_URL, 'center wizard writes the canonical link');
  const centerHTML = center.notifLinkValueHTML(REMOTE_TASK_URL);
  assert(centerHTML.indexOf('p@ss') < 0 && centerHTML.indexOf('p%40ss') < 0, 'center list hides the password');
  assert(centerHTML.indexOf('notifNavCreateTask') >= 0, 'center list shows the create-task label');
  await flush();
  center.close();
}

async function testPermanentDisplayKeepsTheBannerUp() {
  const w = hubWindow();
  w.notifShowCreate();
  fillHubCreate(w, 'Stay up');
  w.document.getElementById('notifInputPinned').checked = true;
  const always = w.document.querySelector('#notifInputCycle option[value="always"]');
  assert(!!always && always.hidden, 'hub hides permanent display until many');
  w.document.getElementById('notifInputRepeat').value = 'many';
  w.notifScheduleRepeatChanged();
  assert(always.hidden === false && always.disabled === false, 'hub shows permanent display for many');
  w.document.getElementById('notifInputCycle').value = 'always';
  w.notifScheduleRepeatChanged();
  assertEqual(w.document.getElementById('notifInputLimitRow').style.display, 'none', 'hub permanent display hides the click count');
  w.document.getElementById('notifInputRepeat').value = 'once';
  w.notifScheduleRepeatChanged();
  assertEqual(w.document.getElementById('notifInputCycle').value, '', 'hub once drops permanent display');
  w.document.getElementById('notifInputRepeat').value = 'many';
  w.document.getElementById('notifInputCycle').value = '';
  w.document.getElementById('notifInputLimit').value = '0';
  w.notifScheduleRepeatChanged();
  w.toasts.length = 0;
  const before = w.posted.length;
  await w.notifSubmitCreate('publish');
  assertEqual(w.posted.length, before, 'hub many still requires a click count');
  assert(w.toasts.indexOf('notifErrDisplayLimit') >= 0, 'hub many without a count is rejected in the form');
  w.document.getElementById('notifInputCycle').value = 'always';
  w.notifScheduleRepeatChanged();
  w.toasts.length = 0;
  await w.notifSubmitCreate('publish');
  const saved = w.posted[w.posted.length - 1];
  assertEqual(saved.display_repeat, 'many', 'hub permanent display stores many');
  assertEqual(saved.display_cycle, '', 'hub permanent display stores no cycle');
  assertEqual(saved.display_limit, 0, 'hub permanent display stores no click limit');
  assert(w.notifScheduleSummary({ display_repeat: 'many', display_cycle: '', display_limit: 0 }).indexOf('notifFormCycleAlways') >= 0, 'hub summary names permanent display');
  assert(w.notifScheduleSummary({ display_repeat: 'many', display_cycle: 'week', display_limit: 4 }).indexOf('notifFormCycleWeek') >= 0, 'hub summary keeps a counted week');
  await flush();
  w.close();

  const center = centerWindow();
  center.renderNotifCreate();
  fillCenterCreate(center, 'Stay up');
  center.document.getElementById('notifPinned').checked = true;
  const centerAlways = center.document.querySelector('#notifCycleSelect option[value="always"]');
  assert(!!centerAlways && centerAlways.hidden, 'center hides permanent display until many');
  center.document.getElementById('notifRepeatSelect').value = 'many';
  center.notifScheduleRepeatChanged();
  assert(centerAlways.hidden === false, 'center shows permanent display for many');
  center.document.getElementById('notifCycleSelect').value = 'always';
  center.notifScheduleRepeatChanged();
  assertEqual(center.document.getElementById('notifLimitInputRow').style.display, 'none', 'center permanent display hides the click count');
  center.document.getElementById('notifRepeatSelect').value = 'once';
  center.notifScheduleRepeatChanged();
  assertEqual(center.document.getElementById('notifCycleSelect').value, '', 'center once drops permanent display');
  center.document.getElementById('notifRepeatSelect').value = 'many';
  center.document.getElementById('notifCycleSelect').value = '';
  center.document.getElementById('notifLimitInput').value = '0';
  center.notifScheduleRepeatChanged();
  center.toasts.length = 0;
  const centerBefore = center.posted.length;
  center.notifSubmit('published');
  assertEqual(center.posted.length, centerBefore, 'center many still requires a click count');
  assert(center.toasts.indexOf('notifErrDisplayLimit') >= 0, 'center many without a count is rejected in the form');
  center.document.getElementById('notifCycleSelect').value = 'always';
  center.notifScheduleRepeatChanged();
  center.toasts.length = 0;
  center.notifSubmit('published');
  await flush();
  const centerSaved = center.posted[center.posted.length - 1];
  assertEqual(centerSaved.display_repeat, 'many', 'center permanent display stores many');
  assertEqual(centerSaved.display_cycle, '', 'center permanent display stores no cycle');
  assertEqual(centerSaved.display_limit, 0, 'center permanent display stores no click limit');
  assert(center.notifScheduleSummary({ display_repeat: 'many' }).indexOf('notifFormCycleAlways') >= 0, 'center summary treats a missing count as permanent');
  center.close();
}

async function main() {
  await testPermanentDisplayKeepsTheBannerUp();
  await testFeatureLinksIncludeSettingsTabsAndCheckin();
  await testCreateTaskWizard();
  await testHubKeepsCustomLinkAcrossLanguageChange();
  await testHubSubmitDropsHiddenBannerFields();
  await testCenterKeepsCustomLinkAcrossRebuild();
  await testCenterSubmitDropsHiddenBannerFields();
  await testHubIgnoresStaleListAndDetailResponses();
  await testHubSubmitCannotOverwriteNewForm();
  await testHubScheduledDraftAndAudienceValidation();
  await testHubDetailStatsAndMarkdownCode();
  await testCenterRowSemanticsAndStaleSubmit();
  await testCenterScheduledDraftAndPagerNames();
  await testHubScheduledDraftRequiresTimeAndClearsAudienceError();
  await testHubFiltersInvalidatePendingDetail();
  await testHubMutationLockWaitsForListRefresh();
  await testHubMutationLockWaitsForSupersedingRefresh();
  await testCenterSubmitKeepsEditsMadeAfterLanguageRelabel();
  await testCenterRefreshesHubCacheForCreateAndDetail();
  await testCenterForcedHubRefreshWaitsForOlderRequest();
  await testCenterScheduledDraftRequiresTime();
  if (failed) {
    console.error(failed + ' failed, ' + passed + ' passed');
    process.exit(1);
  }
  console.log(passed + ' passed');
}

main().catch(function (err) {
  console.error(err);
  process.exit(1);
});
