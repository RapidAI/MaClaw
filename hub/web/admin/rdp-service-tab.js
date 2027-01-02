/*
 * Hub Admin RDP Service tab (same level as MBot / bots).
 * Manages public relays (default Hub built-in or external), private relays,
 * bound users, and register passwords.
 * ASCII only.
 */
(function(global) {
  'use strict';

  var state = {
    loading: false,
    error: '',
    data: null,
    revealedPasswords: Object.create(null)
  };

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
      .replace(/"/g, '&quot;');
  }

  function getTenantParam() {
    if (typeof global.selectedTenantID === 'string' && global.selectedTenantID) {
      return '?tenant_id=' + encodeURIComponent(global.selectedTenantID);
    }
    return '';
  }

  async function api(method, path, body) {
    var opts = { method: method, credentials: 'same-origin', headers: {} };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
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

  async function loadData() {
    state.loading = true;
    state.error = '';
    render();
    try {
      state.data = await api('GET', '/api/admin/rdp-relays' + getTenantParam());
    } catch (err) {
      state.error = err && err.message ? err.message : 'Failed to load RDP relays';
    } finally {
      state.loading = false;
      render();
    }
  }

  async function revealPassword(relayID) {
    try {
      var res = await api('GET', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/password' + getTenantParam());
      state.revealedPasswords[relayID] = res.register_password || '';
      render();
    } catch (err) {
      state.error = err.message || 'Failed to read password';
      render();
    }
  }

  async function rotatePassword(relayID) {
    if (!global.AdminUI || !global.AdminUI.promptDialog) return;
    var next = await global.AdminUI.promptDialog(
      t('Enter new register password (min 12 chars):', '\u8bf7\u8f93\u5165\u65b0\u7684\u6ce8\u518c\u5bc6\u7801\uff08\u81f3\u5c11 12 \u4f4d\uff09\uff1a'),
      ''
    );
    if (!next) return;
    var revoke = false;
    if (global.AdminUI.confirmDialog) {
      revoke = await global.AdminUI.confirmDialog(
        t('Also unbind other shared members and disconnect active sessions?', '\u662f\u5426\u540c\u65f6\u89e3\u7ed1\u5176\u4ed6\u5171\u4eab\u6210\u5458\u5e76\u65ad\u5f00\u6d3b\u8dc3\u4f1a\u8bdd\uff1f')
      );
    }
    try {
      await api('PUT', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/password' + getTenantParam(), {
        new_password: String(next).trim(),
        revoke_other_members: Boolean(revoke)
      });
      delete state.revealedPasswords[relayID];
      await loadData();
    } catch (err) {
      state.error = err.message || 'Failed to rotate password';
      render();
    }
  }

  async function setDefaultPublic(mode, relayID) {
    try {
      await api('PUT', '/api/admin/rdp-relays/public/default' + getTenantParam(), {
        mode: mode,
        relay_id: relayID || ''
      });
      await loadData();
    } catch (err) {
      state.error = err.message || 'Failed to set default public relay';
      render();
    }
  }

  async function probeRelay(relayID) {
    try {
      await api('POST', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/probe' + getTenantParam());
      await loadData();
    } catch (err) {
      state.error = err.message || 'Probe failed';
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
    try {
      await api('POST', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + '/resync' + getTenantParam(), {
        register_password: String(pwd).trim()
      });
      delete state.revealedPasswords[relayID];
      await loadData();
    } catch (err) {
      state.error = err.message || 'Resync failed';
      render();
    }
  }

  async function toggleEnabled(relayID, nextEnabled) {
    try {
      await api('PUT', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + getTenantParam(), {
        enabled: Boolean(nextEnabled)
      });
      await loadData();
    } catch (err) {
      state.error = err.message || 'Update failed';
      render();
    }
  }

  async function deleteRelay(relayID, name) {
    if (!global.AdminUI || !global.AdminUI.confirmDialog) return;
    var ok = await global.AdminUI.confirmDialog(
      t('Delete relay "', '\u786e\u8ba4\u5220\u9664 Relay \u201c') + name + t('"?', '\u201d\u5417\uff1f')
    );
    if (!ok) return;
    try {
      await api('DELETE', '/api/admin/rdp-relays/' + encodeURIComponent(relayID) + getTenantParam());
      await loadData();
    } catch (err) {
      state.error = err.message || 'Delete failed';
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
      await loadData();
    } catch (err) {
      state.error = err.message || 'Unbind failed';
      render();
    }
  }

  async function registerPublicPrompt() {
    if (!global.AdminUI || !global.AdminUI.promptDialog) return;
    var url = await global.AdminUI.promptDialog(t('Public Relay URL (e.g. https://1.2.3.4:19200):', '\u516c\u6709 Relay \u5730\u5740\uff08\u5982 https://1.2.3.4:19200\uff09\uff1a'), '');
    if (!url) return;
    var pwd = await global.AdminUI.promptDialog(t('Register password (min 12 chars):', '\u6ce8\u518c\u5bc6\u7801\uff08\u81f3\u5c11 12 \u4f4d\uff09\uff1a'), '');
    if (!pwd) return;
    var name = await global.AdminUI.promptDialog(t('Display name (optional):', '\u663e\u793a\u540d\u79f0\uff08\u53ef\u9009\uff09\uff1a'), '');
    try {
      await api('POST', '/api/admin/rdp-relays/public' + getTenantParam(), {
        endpoint_url: String(url).trim(),
        register_password: String(pwd).trim(),
        name: String(name || '').trim(),
        priority: 100
      });
      await loadData();
    } catch (err) {
      state.error = err.message || 'Failed to register public relay';
      render();
    }
  }

  function statusBadge(status) {
    var cls = status === 'online' ? 'badge ok' : (status === 'offline' ? 'badge err' : 'badge');
    return '<span class="' + cls + '">' + esc(status || 'unknown') + '</span>';
  }

  function renderRelayRow(r, isPublic) {
    var pwdText = state.revealedPasswords[r.id]
      ? '<code class="mono">' + esc(state.revealedPasswords[r.id]) + '</code>'
      : '<code class="mono">' + esc(r.password_masked || '******') + '</code>';
    var bindingsHTML = '';
    if (!isPublic) {
      var list = Array.isArray(r.bindings) ? r.bindings : [];
      bindingsHTML = list.map(function(b) {
        return '<span style="display:inline-flex;align-items:center;gap:4px;margin:2px 4px 2px 0;padding:2px 6px;border-radius:4px;background:#eef2f7;font-size:12px;">' +
          esc(b.user_id) + ' (' + esc(b.role) + ')' +
          '<button type="button" class="btn-ghost" style="padding:0 4px;font-size:11px;" onclick="RDPServiceTab.unbind(\'' + esc(r.id) + '\',\'' + esc(b.user_id) + '\')">x</button>' +
          '</span>';
      }).join('');
      if (!bindingsHTML) bindingsHTML = '<span class="subtle">-</span>';
    }
    var actions = '' +
      '<button type="button" class="btn-ghost" onclick="RDPServiceTab.reveal(\'' + esc(r.id) + '\')">' + t('Reveal', '\u67e5\u770b\u5bc6\u7801') + '</button> ' +
      '<button type="button" class="btn-ghost" onclick="RDPServiceTab.rotate(\'' + esc(r.id) + '\')">' + t('Change pwd', '\u4fee\u6539\u5bc6\u7801') + '</button> ' +
      '<button type="button" class="btn-ghost" onclick="RDPServiceTab.resync(\'' + esc(r.id) + '\')">' + t('Resync', '\u91cd\u65b0\u540c\u6b65') + '</button> ' +
      '<button type="button" class="btn-ghost" onclick="RDPServiceTab.probe(\'' + esc(r.id) + '\')">' + t('Probe', '\u63a2\u6d4b') + '</button> ' +
      '<button type="button" class="btn-ghost" onclick="RDPServiceTab.toggle(\'' + esc(r.id) + '\',' + (r.enabled ? 'false' : 'true') + ')">' + (r.enabled ? t('Disable', '\u7981\u7528') : t('Enable', '\u542f\u7528')) + '</button> ';
    if (isPublic && !r.is_default_public) {
      actions += '<button type="button" class="btn-ghost" onclick="RDPServiceTab.setDefault(\'external_relay\',\'' + esc(r.id) + '\')">' + t('Set default', '\u8bbe\u4e3a\u9ed8\u8ba4') + '</button> ';
    }
    actions += '<button type="button" class="btn-ghost" onclick="RDPServiceTab.del(\'' + esc(r.id) + '\',\'' + esc(r.name) + '\')">' + t('Delete', '\u5220\u9664') + '</button>';

    return '<tr>' +
      '<td><strong>' + esc(r.name) + '</strong><br><span class="mono subtle" style="font-size:12px;">' + esc(r.endpoint_url) + '</span>' +
      (r.is_default_public ? ' <span class="badge ok">' + t('Default', '\u9ed8\u8ba4') + '</span>' : '') + '</td>' +
      '<td>' + statusBadge(r.health_status) + ' ' + (r.last_rtt_ms ? esc(r.last_rtt_ms) + 'ms' : '') + '</td>' +
      '<td>' + esc(r.active_rooms || 0) + ' / ' + esc(r.max_rooms || 32) + '</td>' +
      '<td>' + pwdText + '</td>' +
      (isPublic ? '' : '<td>' + bindingsHTML + '</td>') +
      '<td style="white-space:nowrap;">' + actions + '</td>' +
      '</tr>';
  }

  function render() {
    var root = document.getElementById('tab-rdpservice');
    if (!root) return;
    var d = state.data || { public_mode: 'hub_builtin', builtin_active: true, builtin_rooms: 0, builtin_max: 32, active_sessions: 0, public_relays: [], private_relays: [] };
    var pubList = d.public_relays || [];
    var privList = d.private_relays || [];
    var html = '' +
      '<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:16px;">' +
        '<div><h3 style="margin:0;">' + t('RDP Relay Service', 'RDP \u4e2d\u7ee7\u670d\u52a1') + '</h3>' +
        '<div class="subtle">' + t('Manage public default relay (Hub or external) and user-registered private relays.', '\u7ba1\u7406\u516c\u6709\u9ed8\u8ba4 Relay\uff08Hub \u6216\u5916\u90e8\u8282\u70b9\uff09\u4e0e\u7528\u6237\u6ce8\u518c\u7684\u79c1\u6709 Relay\u3002') + '</div></div>' +
        '<div style="display:flex;gap:8px;">' +
          '<button type="button" class="btn-ghost" onclick="RDPServiceTab.refresh()">' + t('Refresh', '\u5237\u65b0') + '</button>' +
          '<button type="button" class="btn" onclick="RDPServiceTab.addPublic()">' + t('+ Register Public Relay', '+ \u6ce8\u518c\u516c\u6709 Relay') + '</button>' +
        '</div>' +
      '</div>';

    if (state.error) {
      html += '<div class="hint" style="color:#b91c1c;margin-bottom:12px;">' + esc(state.error) + '</div>';
    }

    html += '<div class="grid4" style="margin-bottom:16px;">' +
      '<div class="metric"><label>' + t('Default Public Channel', '\u9ed8\u8ba4\u516c\u6709\u901a\u9053') + '</label><strong>' + esc(d.public_mode === 'hub_builtin' ? t('Hub Built-in', 'Hub \u5185\u7f6e') : t('External Relay', '\u5916\u90e8 Relay')) + '</strong></div>' +
      '<div class="metric"><label>' + t('Public Relays', '\u516c\u6709 Relay') + '</label><strong>' + esc(pubList.length) + '</strong></div>' +
      '<div class="metric"><label>' + t('Private Relays', '\u79c1\u6709 Relay') + '</label><strong>' + esc(privList.length) + '</strong></div>' +
      '<div class="metric"><label>' + t('Active Sessions', '\u6d3b\u8dc3\u4f1a\u8bdd') + '</label><strong>' + esc(d.active_sessions || 0) + '</strong></div>' +
      '</div>';

    html += '<h4 style="margin:12px 0 8px;">' + t('Public Relays', '\u516c\u6709 Relay\uff08\u9ed8\u8ba4\u901a\u9053\uff09') + '</h4>' +
      '<div class="table-wrap"><table class="table"><thead><tr>' +
      '<th>' + t('Name / Endpoint', '\u540d\u79f0 / \u5730\u5740') + '</th>' +
      '<th>' + t('Status', '\u72b6\u6001') + '</th>' +
      '<th>' + t('Rooms', '\u623f\u95f4') + '</th>' +
      '<th>' + t('Password', '\u6ce8\u518c\u5bc6\u7801') + '</th>' +
      '<th>' + t('Actions', '\u64cd\u4f5c') + '</th>' +
      '</tr></thead><tbody>' +
      '<tr><td><strong>' + t('Hub Built-in Default', 'Hub \u5185\u7f6e\u9ed8\u8ba4\u901a\u9053') + '</strong>' +
      (d.builtin_active ? ' <span class="badge ok">' + t('Default', '\u9ed8\u8ba4') + '</span>' : '') + '</td>' +
      '<td><span class="badge ok">online</span></td>' +
      '<td>' + esc(d.builtin_rooms || 0) + ' / ' + esc(d.builtin_max || 32) + '</td>' +
      '<td><span class="subtle">-</span></td>' +
      '<td>' + (d.builtin_active ? '<span class="subtle">' + t('Active', '\u5f53\u524d\u9ed8\u8ba4') + '</span>' : '<button type="button" class="btn-ghost" onclick="RDPServiceTab.setDefault(\'hub_builtin\',\'\')">' + t('Set default', '\u8bbe\u4e3a\u9ed8\u8ba4') + '</button>') + '</td></tr>' +
      pubList.map(function(r) { return renderRelayRow(r, true); }).join('') +
      '</tbody></table></div>';

    html += '<h4 style="margin:20px 0 8px;">' + t('Private Relays & Bound Users', '\u79c1\u6709 Relay \u4e0e\u7ed1\u5b9a\u7528\u6237') + '</h4>' +
      '<div class="table-wrap"><table class="table"><thead><tr>' +
      '<th>' + t('Name / Endpoint', '\u540d\u79f0 / \u5730\u5740') + '</th>' +
      '<th>' + t('Status', '\u72b6\u6001') + '</th>' +
      '<th>' + t('Rooms', '\u623f\u95f4') + '</th>' +
      '<th>' + t('Password', '\u6ce8\u518c\u5bc6\u7801') + '</th>' +
      '<th>' + t('Bound Users', '\u7ed1\u5b9a\u7528\u6237') + '</th>' +
      '<th>' + t('Actions', '\u64cd\u4f5c') + '</th>' +
      '</tr></thead><tbody>' +
      (privList.length
        ? privList.map(function(r) { return renderRelayRow(r, false); }).join('')
        : '<tr><td colspan="6" class="subtle">' + t('No private relays registered yet.', '\u6682\u65e0\u5df2\u6ce8\u518c\u7684\u79c1\u6709 Relay\u3002') + '</td></tr>') +
      '</tbody></table></div>';

    root.innerHTML = html;
  }

  global.RDPServiceTab = {
    refresh: loadData,
    addPublic: registerPublicPrompt,
    reveal: revealPassword,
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
      title: function() { return t('RDP Service', 'RDP \u670d\u52a1'); },
      subtitle: function() { return t('Public & private MRDP/3 relay nodes and user bindings', '\u516c\u6709/\u79c1\u6709 MRDP/3 \u4e2d\u7ee7\u8282\u70b9\u4e0e\u7528\u6237\u7ed1\u5b9a'); },
      onOpen: function() { loadData(); }
    });
    if (typeof global.AdminTabRegistry.onLanguageChange === 'function') {
      global.AdminTabRegistry.onLanguageChange(function() { render(); });
    }
  }
})(window);
