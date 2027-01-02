/*
 * Hub Admin RDP Service tab (same level as MBot / bots).
 * Manages public relays (default Hub built-in or external), private relays,
 * bound users, and register passwords.
 * ASCII only.
 */
(function(global) {
  'use strict';

  var MODAL_ID = 'rdpAddPublicModal';
  var ADMIN_TOKEN_KEY = 'maclawHubAdminToken';

  var state = {
    loading: false,
    loaded: false,
    loadSeq: 0,
    error: '',
    data: null,
    busyMap: Object.create(null),
    revealedPasswords: Object.create(null),
    modalOpen: false,
    modalSubmitting: false,
    modalError: '',
    modalShowPwd: false
  };

  var rootBound = false;

  function isZH() {
    var lang = String(global.currentLang || document.documentElement.lang || 'zh').toLowerCase();
    return lang.indexOf('zh') === 0;
  }

  function t(en, zh) {
    return isZH() ? zh : en;
  }

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function notify(msg, kind) {
    if (typeof global.showToast === 'function') {
      global.showToast(msg, kind || 'info');
    }
  }

  function getTenantParam() {
    var profile = typeof global.adminProfile === 'function' ? global.adminProfile() : null;
    var tenantID = profile && String(profile.scope || '').toLowerCase() === 'tenant'
      ? String(profile.tenant_id || '').trim()
      : '';
    return tenantID ? ('?tenant_id=' + encodeURIComponent(tenantID)) : '';
  }

  function syncNavLabels() {
    var navTitle = document.getElementById('navRDPService');
    var navDesc = document.getElementById('navRDPServiceDesc');
    var titleText = t('RDP Service', 'RDP\u670d\u52a1');
    var descText = t('Public & private relays', '\u516c\u6709\u4e0e\u79c1\u6709\u4e2d\u7ee7');
    if (navTitle) navTitle.textContent = titleText;
    if (navDesc) navDesc.textContent = descText;
    var main = document.querySelector('.main');
    if (main && main.dataset && main.dataset.activeTab === 'rdpservice') {
      var crumbLeaf = document.querySelector('#adminTopCrumb .crumb-leaf');
      if (crumbLeaf) crumbLeaf.textContent = titleText;
      var pageTitle = document.getElementById('pageTitle');
      if (pageTitle) pageTitle.textContent = titleText;
    }
  }

  async function api(method, path, body) {
    var opts = { method: method };
    if (body !== undefined) {
      opts.body = JSON.stringify(body);
    }
    if (typeof global.api === 'function') {
      return await global.api(path, opts);
    }
    var token = '';
    try {
      token = localStorage.getItem(ADMIN_TOKEN_KEY) || '';
    } catch (e) {
      token = '';
    }
    opts.credentials = 'same-origin';
    opts.headers = {};
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
    }
    if (token) {
      opts.headers.Authorization = 'Bearer ' + token;
    }
    var resp = await fetch(path, opts);
    var json = null;
    try { json = await resp.json(); } catch (e) { json = null; }
    if (!resp.ok) {
      var msg = (json && (json.message || json.error || json.code)) || ('HTTP ' + resp.status);
      throw new Error(msg);
    }
    return json;
  }

  function isBusy(key) {
    return Boolean(state.busyMap[key]);
  }

  function setBusy(key, active) {
    if (active) state.busyMap[key] = true;
    else delete state.busyMap[key];
  }

  async function loadData(silent) {
    var seq = ++state.loadSeq;
    if (!silent) {
      state.loading = true;
      state.error = '';
      render();
    }
    try {
      var res = await api('GET', '/api/admin/rdp-relays' + getTenantParam());
      if (seq !== state.loadSeq) return;
      state.data = res;
      state.error = '';
      state.loaded = true;
    } catch (err) {
      if (seq !== state.loadSeq) return;
      state.error = err && err.message ? err.message : t('Failed to load RDP relays', '\u52a0\u8f7d RDP Relay \u5931\u8d25');
    } finally {
      if (seq === state.loadSeq) {
        state.loading = false;
        render();
      }
    }
  }

  function dismissError() {
    state.error = '';
    render();
  }

  async function toggleRevealPassword(relayID) {
    if (Object.prototype.hasOwnProperty.call(state.revealedPasswords, relayID)) {
      delete state.revealedPasswords[relayID];
      render();
      return;
    }
    var busyKey = 'pwd:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      var res = await api('GET', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/password' + getTenantParam());
      state.revealedPasswords[relayID] = res && res.register_password ? res.register_password : '';
    } catch (err) {
      state.error = err.message || t('Failed to read password', '\u8bfb\u53d6\u5bc6\u7801\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function copyPassword(relayID) {
    var pwd = state.revealedPasswords[relayID];
    if (!pwd) {
      var busyKey = 'copy:' + relayID;
      var fetchFailed = false;
      setBusy(busyKey, true);
      render();
      try {
        var res = await api('GET', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/password' + getTenantParam());
        pwd = res && res.register_password ? res.register_password : '';
      } catch (err) {
        state.error = err.message || t('Failed to read password', '\u8bfb\u53d6\u5bc6\u7801\u5931\u8d25');
        fetchFailed = true;
      } finally {
        setBusy(busyKey, false);
      }
      if (fetchFailed) {
        render();
        return;
      }
    }
    if (!pwd) {
      render();
      return;
    }
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        await navigator.clipboard.writeText(pwd);
      } else {
        var ta = document.createElement('textarea');
        ta.value = pwd;
        ta.style.position = 'fixed';
        ta.style.left = '-9999px';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      }
      notify(t('Password copied', '\u5bc6\u7801\u5df2\u590d\u5236'), 'success');
    } catch (err) {
      notify(t('Copy failed', '\u590d\u5236\u5931\u8d25'), 'error');
    }
    render();
  }

  async function rotatePassword(relayID) {
    if (!global.AdminUI || !global.AdminUI.promptDialog) return;
    var next = await global.AdminUI.promptDialog(
      t('Enter new register password (min 12 chars):', '\u8bf7\u8f93\u5165\u65b0\u7684\u6ce8\u518c\u5bc6\u7801\uff08\u81f3\u5c11 12 \u4f4d\uff09\uff1a'),
      ''
    );
    if (!next) return;
    var trimmed = String(next).trim();
    if (trimmed.length < 12) {
      notify(t('Password must be at least 12 characters', '\u6ce8\u518c\u5bc6\u7801\u957f\u5ea6\u81f3\u5c11\u9700\u8981 12 \u4f4d'), 'error');
      return;
    }
    var revoke = false;
    if (global.AdminUI.confirmDialog) {
      revoke = await global.AdminUI.confirmDialog(
        t('Also unbind other shared members and disconnect active sessions?', '\u662f\u5426\u540c\u65f6\u89e3\u7ed1\u5176\u4ed6\u5171\u4eab\u6210\u5458\u5e76\u65ad\u5f00\u6d3b\u8dc3\u4f1a\u8bdd\uff1f')
      );
    }
    var busyKey = 'rotate:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      await api('PUT', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/password' + getTenantParam(), {
        new_password: trimmed,
        revoke_other_members: Boolean(revoke)
      });
      delete state.revealedPasswords[relayID];
      notify(t('Password updated', '\u6ce8\u518c\u5bc6\u7801\u5df2\u66f4\u65b0'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Failed to rotate password', '\u4fee\u6539\u5bc6\u7801\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function setDefaultPublic(mode, relayID) {
    var busyKey = 'default:' + (relayID || 'builtin');
    setBusy(busyKey, true);
    render();
    try {
      await api('PUT', '/api/admin/rdp-relays/public/default' + getTenantParam(), {
        mode: mode,
        relay_id: relayID || ''
      });
      notify(t('Default public channel updated', '\u9ed8\u8ba4\u516c\u6709\u901a\u9053\u5df2\u66f4\u65b0'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Failed to set default public relay', '\u8bbe\u7f6e\u9ed8\u8ba4\u901a\u9053\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function probeRelay(relayID) {
    var busyKey = 'probe:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      await api('POST', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/probe' + getTenantParam());
      notify(t('Probe completed', '\u63a2\u6d4b\u5b8c\u6210'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Probe failed', '\u63a2\u6d4b\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function resyncRelay(relayID) {
    if (!global.AdminUI || !global.AdminUI.promptDialog) return;
    var pwd = await global.AdminUI.promptDialog(
      t('Enter current register password on node to resync:', '\u8bf7\u8f93\u5165\u8282\u70b9\u5f53\u524d\u6ce8\u518c\u5bc6\u7801\u4ee5\u91cd\u65b0\u540c\u6b65\uff1a'),
      ''
    );
    if (!pwd) return;
    var trimmed = String(pwd).trim();
    if (!trimmed) return;
    var busyKey = 'resync:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      await api('POST', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/resync' + getTenantParam(), {
        register_password: trimmed
      });
      delete state.revealedPasswords[relayID];
      notify(t('Relay resynced', '\u8282\u70b9\u5df2\u91cd\u65b0\u540c\u6b65'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Resync failed', '\u91cd\u65b0\u540c\u6b65\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function toggleEnabled(relayID, nextEnabled) {
    var busyKey = 'toggle:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      await api('PUT', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + getTenantParam(), {
        enabled: Boolean(nextEnabled)
      });
      notify(nextEnabled ? t('Relay enabled', '\u5df2\u542f\u7528 Relay') : t('Relay disabled', '\u5df2\u7981\u7528 Relay'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Update failed', '\u66f4\u65b0\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function deleteRelay(relayID, name) {
    if (!global.AdminUI || !global.AdminUI.confirmDialog) return;
    var ok = await global.AdminUI.confirmDialog(
      t('Delete relay "', '\u786e\u8ba4\u5220\u9664 Relay \u201c') + name + t('"?', '\u201d\u5417\uff1f')
    );
    if (!ok) return;
    var busyKey = 'del:' + relayID;
    setBusy(busyKey, true);
    render();
    try {
      await api('DELETE', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + getTenantParam());
      delete state.revealedPasswords[relayID];
      notify(t('Relay deleted', '\u5df2\u5220\u9664 Relay'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Delete failed', '\u5220\u9664\u5931\u8d25');
    } finally {
      setBusy(busyKey, false);
      render();
    }
  }

  async function unbindMember(relayID, userID) {
    if (!global.AdminUI || !global.AdminUI.confirmDialog) return;
    var ok = await global.AdminUI.confirmDialog(
      t('Unbind user ', '\u786e\u8ba4\u89e3\u7ed1\u7528\u6237 ') + userID + '?'
    );
    if (!ok) return;
    try {
      await api('DELETE', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/bindings/' + encodeURIComponent(userID) + getTenantParam());
      notify(t('User unbound', '\u5df2\u89e3\u7ed1\u7528\u6237'), 'success');
      await loadData(true);
    } catch (err) {
      state.error = err.message || t('Unbind failed', '\u89e3\u7ed1\u5931\u8d25');
      render();
    }
  }

  function closeAddPublicModal() {
    state.modalOpen = false;
    state.modalSubmitting = false;
    state.modalError = '';
    state.modalShowPwd = false;
    var el = document.getElementById(MODAL_ID);
    if (el && el.parentNode) el.parentNode.removeChild(el);
  }

  function openAddPublicModal() {
    state.modalOpen = true;
    state.modalSubmitting = false;
    state.modalError = '';
    state.modalShowPwd = false;
    renderModal(false);
  }

  function toggleModalPwd() {
    state.modalShowPwd = !state.modalShowPwd;
    var input = document.getElementById('rdpPublicPwdInput');
    var btn = document.getElementById('rdpPublicPwdToggle');
    if (input) input.type = state.modalShowPwd ? 'text' : 'password';
    if (btn) btn.textContent = state.modalShowPwd ? t('Hide', '\u9690\u85cf') : t('Show', '\u663e\u793a');
  }

  async function submitAddPublicModal(evt) {
    if (evt && evt.preventDefault) evt.preventDefault();
    if (state.modalSubmitting) return;
    var urlEl = document.getElementById('rdpPublicUrlInput');
    var nameEl = document.getElementById('rdpPublicNameInput');
    var pwdEl = document.getElementById('rdpPublicPwdInput');
    var prioEl = document.getElementById('rdpPublicPrioInput');
    var url = urlEl ? String(urlEl.value || '').trim() : '';
    var name = nameEl ? String(nameEl.value || '').trim() : '';
    var pwd = pwdEl ? String(pwdEl.value || '').trim() : '';
    var priority = prioEl ? parseInt(String(prioEl.value || '100'), 10) : 100;
    if (!isFinite(priority)) priority = 100;

    if (!url || !/^https?:\/\//i.test(url)) {
      state.modalError = t('Please enter a valid http(s) relay URL.', '\u8bf7\u8f93\u5165\u6709\u6548\u7684 Relay \u5730\u5740\uff08\u4ee5 http:// \u6216 https:// \u5f00\u5934\uff09\u3002');
      renderModalError();
      return;
    }
    if (pwd.length < 12) {
      state.modalError = t('Register password must be at least 12 characters.', '\u6ce8\u518c\u5bc6\u7801\u957f\u5ea6\u81f3\u5c11\u9700\u8981 12 \u4f4d\u3002');
      renderModalError();
      return;
    }

    state.modalSubmitting = true;
    state.modalError = '';
    var submitBtn = document.getElementById('rdpPublicSubmitBtn');
    if (submitBtn) {
      submitBtn.disabled = true;
      submitBtn.textContent = t('Registering...', '\u6ce8\u518c\u4e2d...');
    }
    renderModalError();
    try {
      await api('POST', '/api/admin/rdp-relays/public' + getTenantParam(), {
        endpoint_url: url,
        register_password: pwd,
        name: name,
        priority: priority
      });
      closeAddPublicModal();
      notify(t('Public relay registered', '\u516c\u6709 Relay \u5df2\u6ce8\u518c'), 'success');
      await loadData(true);
    } catch (err) {
      state.modalSubmitting = false;
      state.modalError = err && err.message ? err.message : t('Failed to register public relay', '\u6ce8\u518c\u516c\u6709 Relay \u5931\u8d25');
      if (submitBtn) {
        submitBtn.disabled = false;
        submitBtn.textContent = t('Register', '\u786e\u8ba4\u6ce8\u518c');
      }
      renderModalError();
    }
  }

  function renderModalError() {
    var box = document.getElementById('rdpPublicModalError');
    if (!box) return;
    if (state.modalError) {
      box.style.display = '';
      box.textContent = state.modalError;
    } else {
      box.style.display = 'none';
      box.textContent = '';
    }
  }

  function renderModal(preserveValues) {
    var saved = null;
    if (preserveValues) {
      var prevUrl = document.getElementById('rdpPublicUrlInput');
      var prevName = document.getElementById('rdpPublicNameInput');
      var prevPwd = document.getElementById('rdpPublicPwdInput');
      var prevPrio = document.getElementById('rdpPublicPrioInput');
      saved = {
        url: prevUrl ? prevUrl.value : '',
        name: prevName ? prevName.value : '',
        pwd: prevPwd ? prevPwd.value : '',
        prio: prevPrio ? prevPrio.value : '100'
      };
    }

    var existing = document.getElementById(MODAL_ID);
    if (existing && existing.parentNode) existing.parentNode.removeChild(existing);
    if (!state.modalOpen) return;

    var wrap = document.createElement('div');
    wrap.id = MODAL_ID;
    wrap.className = 'rdp-modal-overlay';
    wrap.setAttribute('role', 'dialog');
    wrap.setAttribute('aria-modal', 'true');
    wrap.setAttribute('aria-labelledby', 'rdpAddPublicModalTitle');
    wrap.innerHTML = '' +
      '<div class="rdp-modal">' +
        '<div class="rdp-modal-head">' +
          '<h4 id="rdpAddPublicModalTitle">' + t('Register Public Relay', '\u6ce8\u518c\u516c\u6709 Relay') + '</h4>' +
          '<button type="button" class="rdp-modal-close" aria-label="' + t('Close', '\u5173\u95ed') + '" data-modal-action="close">&times;</button>' +
        '</div>' +
        '<form id="rdpPublicForm">' +
          '<div class="rdp-modal-body">' +
            '<div id="rdpPublicModalError" class="rdp-modal-error" style="display:none;"></div>' +
            '<div class="rdp-field">' +
              '<label for="rdpPublicUrlInput">' + t('Relay Endpoint URL', 'Relay \u5730\u5740') + ' *</label>' +
              '<input id="rdpPublicUrlInput" type="url" required placeholder="https://relay.example.com:19200" autocomplete="off">' +
            '</div>' +
            '<div class="rdp-field">' +
              '<label for="rdpPublicNameInput">' + t('Display Name', '\u663e\u793a\u540d\u79f0') + '</label>' +
              '<input id="rdpPublicNameInput" type="text" placeholder="' + t('Optional, e.g. East China Relay', '\u53ef\u9009\uff0c\u5982\uff1a\u534e\u4e1c\u4e2d\u7ee7\u8282\u70b9') + '" autocomplete="off">' +
            '</div>' +
            '<div class="rdp-field">' +
              '<label for="rdpPublicPwdInput">' + t('Register Password', '\u6ce8\u518c\u5bc6\u7801') + ' *</label>' +
              '<div class="rdp-field-row">' +
                '<input id="rdpPublicPwdInput" type="' + (state.modalShowPwd ? 'text' : 'password') + '" required minlength="12" placeholder="' + t('At least 12 characters', '\u81f3\u5c11 12 \u4f4d\u5b57\u7b26') + '" autocomplete="new-password">' +
                '<button id="rdpPublicPwdToggle" type="button" class="btn-ghost rdp-btn-sm" data-modal-action="toggle-pwd">' + (state.modalShowPwd ? t('Hide', '\u9690\u85cf') : t('Show', '\u663e\u793a')) + '</button>' +
              '</div>' +
              '<span class="rdp-field-hint">' + t('Must match the register password configured on the relay node.', '\u9700\u4e0e\u76ee\u6807 Relay \u8282\u70b9\u4e0a\u914d\u7f6e\u7684\u6ce8\u518c\u5bc6\u7801\u4e00\u81f4\u3002') + '</span>' +
            '</div>' +
            '<div class="rdp-field">' +
              '<label for="rdpPublicPrioInput">' + t('Priority', '\u4f18\u5148\u7ea7') + '</label>' +
              '<input id="rdpPublicPrioInput" type="number" value="100" min="0" max="9999">' +
            '</div>' +
          '</div>' +
          '<div class="rdp-modal-foot">' +
            '<button type="button" class="btn-ghost" data-modal-action="close">' + t('Cancel', '\u53d6\u6d88') + '</button>' +
            '<button id="rdpPublicSubmitBtn" type="submit" class="btn-primary">' + (state.modalSubmitting ? t('Registering...', '\u6ce8\u518c\u4e2d...') : t('Register', '\u786e\u8ba4\u6ce8\u518c')) + '</button>' +
          '</div>' +
        '</form>' +
      '</div>';

    wrap.addEventListener('click', function(e) {
      if (e.target === wrap && !state.modalSubmitting) {
        closeAddPublicModal();
        return;
      }
      var actionBtn = e.target.closest ? e.target.closest('[data-modal-action]') : null;
      if (!actionBtn) return;
      var action = actionBtn.getAttribute('data-modal-action');
      if (action === 'close' && !state.modalSubmitting) closeAddPublicModal();
      else if (action === 'toggle-pwd') toggleModalPwd();
    });

    document.body.appendChild(wrap);

    var form = document.getElementById('rdpPublicForm');
    if (form) form.addEventListener('submit', submitAddPublicModal);

    if (saved) {
      var u = document.getElementById('rdpPublicUrlInput');
      var n = document.getElementById('rdpPublicNameInput');
      var p = document.getElementById('rdpPublicPwdInput');
      var pr = document.getElementById('rdpPublicPrioInput');
      if (u) u.value = saved.url;
      if (n) n.value = saved.name;
      if (p) p.value = saved.pwd;
      if (pr) pr.value = saved.prio;
    } else {
      var urlInput = document.getElementById('rdpPublicUrlInput');
      if (urlInput) {
        setTimeout(function() { try { urlInput.focus(); } catch (e) {} }, 20);
      }
    }

    if (state.modalSubmitting) {
      var submitBtn = document.getElementById('rdpPublicSubmitBtn');
      if (submitBtn) submitBtn.disabled = true;
    }
    renderModalError();
  }

  function handleRootClick(e) {
    var btn = e.target.closest ? e.target.closest('[data-rdp-action]') : null;
    if (!btn || btn.disabled) return;
    var action = btn.getAttribute('data-rdp-action');
    var id = btn.getAttribute('data-id') || '';
    if (action === 'refresh') loadData(false);
    else if (action === 'dismiss-error') dismissError();
    else if (action === 'add-public') openAddPublicModal();
    else if (action === 'reveal') toggleRevealPassword(id);
    else if (action === 'copy-pwd') copyPassword(id);
    else if (action === 'probe') probeRelay(id);
    else if (action === 'set-default') setDefaultPublic(btn.getAttribute('data-mode') || 'hub_builtin', id);
    else if (action === 'toggle') toggleEnabled(id, btn.getAttribute('data-enabled') === '1');
    else if (action === 'rotate') rotatePassword(id);
    else if (action === 'resync') resyncRelay(id);
    else if (action === 'delete') deleteRelay(id, btn.getAttribute('data-name') || id);
    else if (action === 'unbind') unbindMember(id, btn.getAttribute('data-user-id') || '');
  }

  function ensureRootBinding(root) {
    if (rootBound || !root) return;
    root.addEventListener('click', handleRootClick);
    rootBound = true;
  }

  function statusBadge(status, enabled) {
    if (enabled === false) {
      return '<span class="badge warn"><span class="rdp-status-dot"></span>' + t('Disabled', '\u5df2\u7981\u7528') + '</span>';
    }
    var s = String(status || '').toLowerCase();
    var cls = 'badge info';
    var label = status || t('Unknown', '\u672a\u77e5');
    if (s === 'online') {
      cls = 'badge ok';
      label = t('Online', '\u5728\u7ebf');
    } else if (s === 'offline') {
      cls = 'badge danger';
      label = t('Offline', '\u79bb\u7ebf');
    }
    return '<span class="' + cls + '"><span class="rdp-status-dot"></span>' + esc(label) + '</span>';
  }

  function renderRelayRow(r, isPublic) {
    var revealed = Object.prototype.hasOwnProperty.call(state.revealedPasswords, r.id);
    var hasPwd = r.has_password !== false;
    var pwdVal = revealed ? state.revealedPasswords[r.id] : (r.password_masked || '******');
    var pwdBusy = isBusy('pwd:' + r.id);
    var copyBusy = isBusy('copy:' + r.id);
    var probeBusy = isBusy('probe:' + r.id);
    var toggleBusy = isBusy('toggle:' + r.id);
    var defaultBusy = isBusy('default:' + r.id);
    var rotateBusy = isBusy('rotate:' + r.id);
    var resyncBusy = isBusy('resync:' + r.id);
    var delBusy = isBusy('del:' + r.id);

    var pwdHTML = hasPwd
      ? '<div class="rdp-pwd-wrap">' +
          '<code class="mono rdp-pwd-code" title="' + esc(pwdVal) + '">' + esc(pwdVal) + '</code>' +
          '<button type="button" class="btn-ghost rdp-btn-sm" ' + (pwdBusy ? 'disabled ' : '') +
            'data-rdp-action="reveal" data-id="' + esc(r.id) + '">' +
            (pwdBusy ? '...' : (revealed ? t('Hide', '\u9690\u85cf') : t('Show', '\u663e\u793a'))) +
          '</button>' +
          '<button type="button" class="btn-ghost rdp-btn-sm" ' + (copyBusy ? 'disabled ' : '') +
            'data-rdp-action="copy-pwd" data-id="' + esc(r.id) + '">' +
            (copyBusy ? '...' : t('Copy', '\u590d\u5236')) +
          '</button>' +
        '</div>'
      : '<span class="subtle">-</span>';

    var bindingsHTML = '';
    if (!isPublic) {
      var list = Array.isArray(r.bindings) ? r.bindings : [];
      if (list.length) {
        bindingsHTML = '<div class="rdp-bindings-list">' + list.map(function(b) {
          var roleText = b.role ? '<span class="rdp-binding-role">' + esc(b.role) + '</span>' : '';
          return '<span class="rdp-binding-chip">' +
            '<span title="' + esc(b.user_id) + '">' + esc(b.user_id) + '</span>' +
            roleText +
            '<button type="button" class="rdp-binding-remove" title="' + t('Unbind', '\u89e3\u7ed1') + '" ' +
              'data-rdp-action="unbind" data-id="' + esc(r.id) + '" data-user-id="' + esc(b.user_id) + '">&times;</button>' +
          '</span>';
        }).join('') + '</div>';
      } else {
        bindingsHTML = '<span class="subtle">-</span>';
      }
    }

    var actions = '<div class="rdp-actions">' +
      '<button type="button" class="btn-ghost rdp-btn-sm" ' + (probeBusy ? 'disabled ' : '') +
        'data-rdp-action="probe" data-id="' + esc(r.id) + '">' +
        (probeBusy ? t('Probing...', '\u63a2\u6d4b\u4e2d...') : t('Probe', '\u63a2\u6d4b')) +
      '</button>';
    if (isPublic && !r.is_default_public) {
      actions += '<button type="button" class="btn-ghost rdp-btn-sm" ' + (defaultBusy ? 'disabled ' : '') +
        'data-rdp-action="set-default" data-mode="external_relay" data-id="' + esc(r.id) + '">' +
        t('Set Default', '\u8bbe\u4e3a\u9ed8\u8ba4') +
      '</button>';
    }
    actions += '' +
      '<button type="button" class="btn-ghost rdp-btn-sm" ' + (toggleBusy ? 'disabled ' : '') +
        'data-rdp-action="toggle" data-id="' + esc(r.id) + '" data-enabled="' + (r.enabled ? '0' : '1') + '">' +
        (r.enabled ? t('Disable', '\u7981\u7528') : t('Enable', '\u542f\u7528')) +
      '</button>' +
      '<button type="button" class="btn-ghost rdp-btn-sm" ' + (rotateBusy ? 'disabled ' : '') +
        'data-rdp-action="rotate" data-id="' + esc(r.id) + '">' +
        t('Password', '\u6539\u5bc6') +
      '</button>' +
      '<button type="button" class="btn-ghost rdp-btn-sm" ' + (resyncBusy ? 'disabled ' : '') +
        'data-rdp-action="resync" data-id="' + esc(r.id) + '">' +
        t('Resync', '\u540c\u6b65') +
      '</button>' +
      '<button type="button" class="btn-ghost rdp-btn-sm is-danger" ' + (delBusy ? 'disabled ' : '') +
        'data-rdp-action="delete" data-id="' + esc(r.id) + '" data-name="' + esc(r.name || r.endpoint_url) + '">' +
        t('Delete', '\u5220\u9664') +
      '</button>' +
    '</div>';

    var metaParts = [];
    if (isPublic && r.priority) {
      metaParts.push('<span class="rdp-meta-pill">P' + esc(r.priority) + '</span>');
    }
    if (r.relay_version) {
      metaParts.push('<span class="rdp-meta-pill">' + esc(r.relay_version) + '</span>');
    }
    var metaLine = metaParts.length ? '<div class="rdp-meta-line">' + metaParts.join('') + '</div>' : '';

    var rowClass = r.enabled === false ? ' class="rdp-row-disabled"' : '';
    var rttHTML = r.last_rtt_ms ? '<span class="rdp-rtt">' + esc(r.last_rtt_ms) + 'ms</span>' : '';
    var errCodeHTML = (r.enabled !== false && r.health_status === 'offline' && r.last_error_code)
      ? '<div class="mono rdp-err-code">' + esc(r.last_error_code) + '</div>'
      : '';
    var defaultBadge = r.is_default_public ? '<span class="badge ok">' + t('Default', '\u9ed8\u8ba4') + '</span>' : '';

    return '<tr' + rowClass + '>' +
      '<td class="rdp-name-cell">' +
        '<div class="rdp-name-line"><strong>' + esc(r.name || r.endpoint_url) + '</strong>' + defaultBadge + '</div>' +
        '<div class="mono rdp-endpoint">' + esc(r.endpoint_url) + '</div>' +
        metaLine +
      '</td>' +
      '<td class="rdp-status-cell"><div class="rdp-status-wrap">' + statusBadge(r.health_status, r.enabled) + rttHTML + '</div>' + errCodeHTML + '</td>' +
      '<td><span class="rdp-rooms"><strong>' + esc(r.active_rooms || 0) + '</strong><span>/ ' + esc(r.max_rooms || 32) + '</span></span></td>' +
      '<td class="rdp-pwd-cell">' + pwdHTML + '</td>' +
      (isPublic ? '' : '<td class="rdp-bindings-cell">' + bindingsHTML + '</td>') +
      '<td class="rdp-actions-cell">' + actions + '</td>' +
    '</tr>';
  }

  function render() {
    var root = document.getElementById('tab-rdpservice');
    if (!root) return;
    ensureRootBinding(root);
    var d = state.data || {
      public_mode: 'hub_builtin',
      builtin_active: true,
      builtin_rooms: 0,
      builtin_max: 32,
      active_sessions: 0,
      public_relays: [],
      private_relays: []
    };
    var pubList = Array.isArray(d.public_relays) ? d.public_relays : [];
    var privList = Array.isArray(d.private_relays) ? d.private_relays : [];
    var pubOnline = pubList.filter(function(r) { return r.enabled !== false && r.health_status === 'online'; }).length;
    var privBoundUsers = privList.reduce(function(sum, r) {
      if (typeof r.binding_count === 'number' && r.binding_count >= 0) return sum + r.binding_count;
      return sum + (Array.isArray(r.bindings) ? r.bindings.length : 0);
    }, 0);
    var isBuiltin = d.public_mode === 'hub_builtin';
    var defaultLabel = isBuiltin ? t('Hub Built-in', 'Hub \u5185\u7f6e') : t('External Relay', '\u5916\u90e8 Relay');
    var builtinDefaultBusy = isBusy('default:builtin');

    var html = '' +
      '<div class="head">' +
        '<div>' +
          '<h3>' + t('RDP Relay Service', 'RDP \u4e2d\u7ee7\u670d\u52a1') + '</h3>' +
          '<div class="desc">' + t('Manage public default relay (Hub or external) and user-registered private relays.', '\u7ba1\u7406\u516c\u6709\u9ed8\u8ba4 Relay\uff08Hub \u5185\u7f6e\u6216\u5916\u90e8\u8282\u70b9\uff09\u4e0e\u7528\u6237\u6ce8\u518c\u7684\u79c1\u6709 Relay\u3002') + '</div>' +
        '</div>' +
        '<div class="rdp-head-actions">' +
          '<button type="button" class="btn-ghost" ' + (state.loading ? 'disabled ' : '') + 'data-rdp-action="refresh">' +
            (state.loading ? t('Refreshing...', '\u5237\u65b0\u4e2d...') : t('Refresh', '\u5237\u65b0')) +
          '</button>' +
          '<button type="button" class="btn-primary" data-rdp-action="add-public">' +
            t('+ Register Public Relay', '+ \u6ce8\u518c\u516c\u6709 Relay') +
          '</button>' +
        '</div>' +
      '</div>';

    if (state.error) {
      html += '' +
        '<div class="rdp-alert" role="alert">' +
          '<div class="rdp-alert-body">' + esc(state.error) + '</div>' +
          '<div class="rdp-alert-actions">' +
            '<button type="button" class="btn-ghost rdp-btn-sm" data-rdp-action="refresh">' + t('Retry', '\u91cd\u8bd5') + '</button>' +
            '<button type="button" class="btn-ghost rdp-btn-sm" data-rdp-action="dismiss-error">' + t('Dismiss', '\u5173\u95ed') + '</button>' +
          '</div>' +
        '</div>';
    }

    html += '' +
      '<div class="rdp-metrics">' +
        '<div class="metric">' +
          '<label>' + t('Default Public Channel', '\u9ed8\u8ba4\u516c\u6709\u901a\u9053') + '</label>' +
          '<strong>' + esc(defaultLabel) + '</strong>' +
          '<span>' + (isBuiltin ? t('Built-in MRDP/3 relay', 'Hub \u5185\u7f6e MRDP/3 \u4e2d\u7ee7') : t('Routed via external node', '\u901a\u8fc7\u5916\u90e8\u8282\u70b9\u8f6c\u53d1')) + '</span>' +
        '</div>' +
        '<div class="metric">' +
          '<label>' + t('Public Relays', '\u516c\u6709 Relay') + '</label>' +
          '<strong>' + esc(pubList.length) + '</strong>' +
          '<span>' + esc(pubOnline) + ' ' + t('external online', '\u4e2a\u5916\u90e8\u8282\u70b9\u5728\u7ebf') + '</span>' +
        '</div>' +
        '<div class="metric">' +
          '<label>' + t('Private Relays', '\u79c1\u6709 Relay') + '</label>' +
          '<strong>' + esc(privList.length) + '</strong>' +
          '<span>' + esc(privBoundUsers) + ' ' + t('bound users', '\u4e2a\u7ed1\u5b9a\u7528\u6237') + '</span>' +
        '</div>' +
        '<div class="metric">' +
          '<label>' + t('Active Sessions', '\u6d3b\u8dc3\u4f1a\u8bdd') + '</label>' +
          '<strong>' + esc(d.active_sessions || 0) + '</strong>' +
          '<span>' + t('Built-in rooms', '\u5185\u7f6e\u623f\u95f4') + ': ' + esc(d.builtin_rooms || 0) + ' / ' + esc(d.builtin_max || 32) + '</span>' +
        '</div>' +
      '</div>';

    if (state.loading && !state.loaded) {
      html += '<div class="rdp-section"><div class="rdp-loading">' + t('Loading RDP relay status...', '\u6b63\u5728\u52a0\u8f7d RDP \u4e2d\u7ee7\u670d\u52a1\u72b6\u6001...') + '</div></div>';
      root.innerHTML = html;
      return;
    }

    // Public Relays section
    html += '' +
      '<div class="rdp-section">' +
        '<div class="rdp-section-head">' +
          '<div class="rdp-section-title">' +
            '<h4>' + t('Public Relays', '\u516c\u6709 Relay\uff08\u9ed8\u8ba4\u901a\u9053\uff09') + '</h4>' +
            '<span class="rdp-count-pill">' + esc(pubList.length + 1) + '</span>' +
          '</div>' +
          '<span class="rdp-section-desc">' + t('Fallback channel used when no private relay is configured.', '\u672a\u914d\u7f6e\u79c1\u6709 Relay \u65f6\u9ed8\u8ba4\u4f7f\u7528\u7684\u516c\u5171\u4e2d\u7ee7\u901a\u9053\u3002') + '</span>' +
        '</div>' +
        '<div class="rdp-table-wrap">' +
          '<table class="rdp-table">' +
            '<thead><tr>' +
              '<th>' + t('Name / Endpoint', '\u540d\u79f0 / \u5730\u5740') + '</th>' +
              '<th>' + t('Status', '\u72b6\u6001') + '</th>' +
              '<th>' + t('Rooms', '\u623f\u95f4') + '</th>' +
              '<th>' + t('Register Password', '\u6ce8\u518c\u5bc6\u7801') + '</th>' +
              '<th>' + t('Actions', '\u64cd\u4f5c') + '</th>' +
            '</tr></thead>' +
            '<tbody>' +
              '<tr>' +
                '<td class="rdp-name-cell">' +
                  '<div class="rdp-name-line"><strong>' + t('Hub Built-in Default', 'Hub \u5185\u7f6e\u9ed8\u8ba4\u901a\u9053') + '</strong>' +
                    (d.builtin_active ? '<span class="badge ok">' + t('Default', '\u9ed8\u8ba4') + '</span>' : '') +
                  '</div>' +
                  '<div class="mono rdp-endpoint">/api/v1/rdp-relay</div>' +
                '</td>' +
                '<td class="rdp-status-cell"><div class="rdp-status-wrap">' + statusBadge('online', true) + '</div></td>' +
                '<td><span class="rdp-rooms"><strong>' + esc(d.builtin_rooms || 0) + '</strong><span>/ ' + esc(d.builtin_max || 32) + '</span></span></td>' +
                '<td class="rdp-pwd-cell"><span class="subtle">-</span></td>' +
                '<td class="rdp-actions-cell">' +
                  (d.builtin_active
                    ? '<span class="rdp-active-label">' + t('Current default', '\u5f53\u524d\u9ed8\u8ba4') + '</span>'
                    : '<button type="button" class="btn-ghost rdp-btn-sm" ' + (builtinDefaultBusy ? 'disabled ' : '') +
                        'data-rdp-action="set-default" data-mode="hub_builtin" data-id="">' +
                        t('Set Default', '\u8bbe\u4e3a\u9ed8\u8ba4') +
                      '</button>') +
                '</td>' +
              '</tr>' +
              pubList.map(function(r) { return renderRelayRow(r, true); }).join('') +
            '</tbody>' +
          '</table>' +
        '</div>' +
      '</div>';

    // Private Relays section
    html += '' +
      '<div class="rdp-section">' +
        '<div class="rdp-section-head">' +
          '<div class="rdp-section-title">' +
            '<h4>' + t('Private Relays & Bound Users', '\u79c1\u6709 Relay \u4e0e\u7ed1\u5b9a\u7528\u6237') + '</h4>' +
            '<span class="rdp-count-pill">' + esc(privList.length) + '</span>' +
          '</div>' +
          '<span class="rdp-section-desc">' + t('Dedicated relay nodes registered by users in the desktop client.', '\u7531\u7528\u6237\u5728\u5ba2\u6237\u7aef\u6ce8\u518c\u5e76\u7ed1\u5b9a\u7684\u4e13\u5c5e\u4e2d\u7ee7\u8282\u70b9\u3002') + '</span>' +
        '</div>';

    if (privList.length) {
      html += '' +
        '<div class="rdp-table-wrap">' +
          '<table class="rdp-table">' +
            '<thead><tr>' +
              '<th>' + t('Name / Endpoint', '\u540d\u79f0 / \u5730\u5740') + '</th>' +
              '<th>' + t('Status', '\u72b6\u6001') + '</th>' +
              '<th>' + t('Rooms', '\u623f\u95f4') + '</th>' +
              '<th>' + t('Register Password', '\u6ce8\u518c\u5bc6\u7801') + '</th>' +
              '<th>' + t('Bound Users', '\u7ed1\u5b9a\u7528\u6237') + '</th>' +
              '<th>' + t('Actions', '\u64cd\u4f5c') + '</th>' +
            '</tr></thead>' +
            '<tbody>' + privList.map(function(r) { return renderRelayRow(r, false); }).join('') + '</tbody>' +
          '</table>' +
        '</div>';
    } else {
      html += '' +
        '<div class="rdp-empty">' +
          '<div class="rdp-empty-title">' + t('No private relays registered yet', '\u6682\u65e0\u5df2\u6ce8\u518c\u7684\u79c1\u6709 Relay') + '</div>' +
          '<div>' + t('Users can register private relays from MaClaw desktop settings.', '\u7528\u6237\u53ef\u5728 MaClaw \u5ba2\u6237\u7aef\u8bbe\u7f6e\u4e2d\u6ce8\u518c\u5e76\u7ed1\u5b9a\u81ea\u5efa\u79c1\u6709 Relay\u3002') + '</div>' +
        '</div>';
    }
    html += '</div>';

    root.innerHTML = html;
  }

  document.addEventListener('keydown', function(e) {
    if (e.key === 'Escape' && state.modalOpen && !state.modalSubmitting) {
      closeAddPublicModal();
    }
  });

  global.RDPServiceTab = {
    refresh: function() { return loadData(false); },
    dismissError: dismissError,
    addPublic: openAddPublicModal,
    closeModal: closeAddPublicModal,
    toggleModalPwd: toggleModalPwd,
    submitPublic: submitAddPublicModal,
    reveal: toggleRevealPassword,
    copyPwd: copyPassword,
    rotate: rotatePassword,
    resync: resyncRelay,
    probe: probeRelay,
    toggle: toggleEnabled,
    del: deleteRelay,
    unbind: unbindMember,
    setDefault: setDefaultPublic
  };

  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.registerTab === 'function') {
    global.AdminTabRegistry.registerTab({
      id: 'rdpservice',
      title: function() { return t('RDP Service', 'RDP\u670d\u52a1'); },
      subtitle: function() { return t('Public & private MRDP/3 relay nodes and user bindings', '\u516c\u6709/\u79c1\u6709 MRDP/3 \u4e2d\u7ee7\u8282\u70b9\u4e0e\u7528\u6237\u7ed1\u5b9a'); },
      onOpen: function() {
        syncNavLabels();
        loadData(false);
      }
    });
    if (typeof global.AdminTabRegistry.onLanguageChange === 'function') {
      global.AdminTabRegistry.onLanguageChange(function() {
        syncNavLabels();
        render();
        if (state.modalOpen) renderModal(true);
      });
    }
  }

  syncNavLabels();
})(window);
