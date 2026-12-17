/*
 * Global shared help-source tab. ASCII only; Chinese goes through Unicode
 * escapes. One MaClawSrv has one source checkout and one docs checkout.
 */
(function(global) {
  var state = { view: null };

  function zh(en, cn) {
    if (global.hubLine) return global.hubLine('HELP_SOURCE', cn, en);
    return String(global.currentLang || 'en') === 'zh' ? cn : en;
  }
  function $id(id) { return document.getElementById(id); }
  function esc(v) { return typeof global.escapeHtml === 'function' ? global.escapeHtml(v || '') : String(v || ''); }
  function api(path, opts) { return global.api(path, opts); }
  function notify(message, kind) {
    if (!message) return;
    if (typeof global.showToast === 'function') global.showToast(message, kind || 'info');
  }
  function setText(id, text) { var el = $id(id); if (el) el.textContent = text; }
  function valueOf(id) { var el = $id(id); return el ? String(el.value || '') : ''; }
  function shortRevision(value) {
    var text = String(value || '').trim();
    if (text.length <= 12) return text;
    return text.slice(0, 12);
  }

  function applyText() {
    setText('navHelpSource', zh('Help source', '\u5e2e\u52a9\u6e90\u7801'));
    setText('navHelpSourceDesc', zh('Shared source and docs', '\u5171\u4eab\u6e90\u7801\u4e0e\u6587\u6863'));
    setText('helpSourceTitle', zh('Shared help source', '\u5171\u4eab\u5e2e\u52a9\u6e90\u7801'));
    setText('helpSourceSubtitle', zh('One source checkout and one documentation checkout for every MaClaw Help employee on a MaClawSrv.', '\u4e00\u53f0 MaClawSrv \u4e0a\u7684\u5168\u90e8 MaClaw Help \u5458\u5de5\u5171\u7528\u4e00\u4efd\u6e90\u7801\u548c\u4e00\u4efd\u6587\u6863\u3002'));
    setText('helpSourceGitURLLabel', zh('Source repository', '\u6e90\u7801\u4ed3\u5e93'));
    setText('helpSourceGitBranchLabel', zh('Branch', '\u5206\u652f'));
    setText('helpSourceGitTokenLabel', zh('Git token', 'Git \u4ee4\u724c'));
    setText('helpSourceDocGitURLLabel', zh('Documentation repository', '\u6587\u6863\u4ed3\u5e93'));
    setText('helpSourceDocGitBranchLabel', zh('Branch', '\u5206\u652f'));
    setText('helpSourceDocGitTokenLabel', zh('Documentation token', '\u6587\u6863\u4ed3\u5e93\u4ee4\u724c'));
    setText('helpSourceSave', zh('Save', '\u4fdd\u5b58'));
    setText('helpSourceSync', zh('Sync now', '\u7acb\u5373\u540c\u6b65'));
    setText('helpSourceServersTitle', zh('MaClawSrv', 'MaClawSrv'));
    render();
  }

  function paint(id, value) {
    var el = $id(id);
    if (!el) return;
    if (document.activeElement === el) return;
    el.value = value || '';
  }

  function render() {
    var view = state.view || {};
    paint('helpSourceGitURL', view.git_url);
    paint('helpSourceGitBranch', view.git_branch);
    paint('helpSourceDocGitURL', view.doc_git_url);
    paint('helpSourceDocGitBranch', view.doc_git_branch);
    setText('helpSourceGitTokenState', view.git_token_set ? zh('A token is saved.', '\u5df2\u4fdd\u5b58\u4ee4\u724c\u3002') : zh('No token saved. Public repositories clone without one.', '\u8fd8\u6ca1\u6709\u4ee4\u724c\u3002\u516c\u5f00\u4ed3\u5e93\u65e0\u9700\u4ee4\u724c\u5373\u53ef\u514b\u9686\u3002'));
    setText('helpSourceDocGitTokenState', view.doc_git_token_set ? zh('A documentation token is saved.', '\u5df2\u4fdd\u5b58\u6587\u6863\u4ed3\u5e93\u4ee4\u724c\u3002') : zh('No documentation token saved.', '\u8fd8\u6ca1\u6709\u6587\u6863\u4ed3\u5e93\u4ee4\u724c\u3002'));
    var syncing = helpSourceSyncing(view);
    var syncBtn = $id('helpSourceSync');
    if (syncBtn) syncBtn.disabled = syncing;
    var box = $id('helpSourceServers');
    if (!box) {
      if (syncing) startHelpSourcePoll();
      return;
    }
    var servers = view.servers || [];
    if (!servers.length) {
      box.textContent = zh('No MaClawSrv connection yet.', '\u8fd8\u6ca1\u6709 MaClawSrv \u8fde\u63a5\u3002');
      return;
    }
    box.innerHTML = servers.map(function(row) {
      var parts = [row.base_url || ''];
      if (row.sync_pending) parts.push(zh('syncing', '\u540c\u6b65\u4e2d'));
      if (row.mirror_ready) parts.push(zh('source ', '\u6e90\u7801 ') + shortRevision(row.last_success_revision));
      if (row.doc_mirror_ready) parts.push(zh('docs ', '\u6587\u6863 ') + shortRevision(row.doc_last_success_revision));
      if (row.last_error) parts.push(row.last_error);
      if (row.doc_last_error) parts.push(row.doc_last_error);
      return '<div class="hint">' + esc(parts.filter(Boolean).join(' \u00b7 ')) + '</div>';
    }).join('');
    if (syncing) startHelpSourcePoll();
  }

  var HELP_SOURCE_POLL_MS = 4000;
  var HELP_SOURCE_POLL_CAP = 45 * 60 * 1000;
  var helpSourcePollTimer = null;
  var helpSourcePollDeadline = 0;
  var helpSourcePollWatch = null;

  function helpSourcePendingKeys(view) {
    var keys = {};
    var servers = (view && view.servers) || [];
    for (var i = 0; i < servers.length; i++) {
      var row = servers[i];
      if (row && row.sync_pending) keys[row.base_url || String(i)] = true;
    }
    return keys;
  }

  function helpSourceSyncing(view) {
    var servers = (view && view.servers) || [];
    for (var i = 0; i < servers.length; i++) {
      if (servers[i] && servers[i].sync_pending) return true;
    }
    return false;
  }

  function stopHelpSourcePoll() {
    if (helpSourcePollTimer && global.clearTimeout) global.clearTimeout(helpSourcePollTimer);
    helpSourcePollTimer = null;
    var syncBtn = $id('helpSourceSync');
    if (syncBtn) syncBtn.disabled = helpSourceSyncing(state.view);
  }

  function finishHelpSourcePollWatch() {
    if (helpSourcePollTimer && global.clearTimeout) global.clearTimeout(helpSourcePollTimer);
    helpSourcePollTimer = null;
    var syncBtn = $id('helpSourceSync');
    if (syncBtn) syncBtn.disabled = false;
    notify(zh('The clone is still running. Sync checks it again.', '\u514b\u9686\u8fd8\u5728\u8fdb\u884c\u3002\u518d\u70b9\u540c\u6b65\u53ef\u4ee5\u770b\u6700\u65b0\u72b6\u6001\u3002'), 'info');
  }

  function pollHelpSourceOnce() {
    if (!helpSourcePollTimer) return;
    var lastLook = global.Date.now() >= helpSourcePollDeadline;
    var refresh = loadHelpSource(true);
    if (!refresh || typeof refresh.then !== 'function') refresh = global.Promise.resolve();
    refresh.then(function() {
      if (!helpSourcePollTimer) return;
      if (helpSourceSyncing(state.view)) {
        if (lastLook) {
          finishHelpSourcePollWatch();
          return;
        }
        var extra = helpSourcePendingKeys(state.view);
        helpSourcePollWatch = helpSourcePollWatch || {};
        for (var key in extra) {
          if (Object.prototype.hasOwnProperty.call(extra, key)) helpSourcePollWatch[key] = true;
        }
        helpSourcePollTimer = global.setTimeout(pollHelpSourceOnce, HELP_SOURCE_POLL_MS);
        return;
      }
      var servers = (state.view && state.view.servers) || [];
      var error = '';
      var published = false;
      var watch = helpSourcePollWatch;
      for (var i = 0; i < servers.length; i++) {
        var row = servers[i] || {};
        var rowKey = row.base_url || String(i);
        if (watch && !watch[rowKey]) continue;
        if (!error && (row.last_error || row.doc_last_error)) error = row.last_error || row.doc_last_error;
        if (row.mirror_ready || row.doc_mirror_ready) published = true;
      }
      stopHelpSourcePoll();
      if (error) notify(String(error), 'error');
      else if (published) notify(zh('Shared source is published.', '\u5171\u4eab\u6e90\u7801\u5df2\u53d1\u5e03\u3002'), 'success');
    }).catch(function() {
      if (!helpSourcePollTimer) return;
      if (lastLook) {
        finishHelpSourcePollWatch();
        return;
      }
      helpSourcePollTimer = global.setTimeout(pollHelpSourceOnce, HELP_SOURCE_POLL_MS);
    });
  }

  function startHelpSourcePoll() {
    if (helpSourcePollTimer || !global.setTimeout || !global.Date) return;
    helpSourcePollDeadline = global.Date.now() + HELP_SOURCE_POLL_CAP;
    helpSourcePollWatch = helpSourcePendingKeys(state.view);
    helpSourcePollTimer = global.setTimeout(pollHelpSourceOnce, HELP_SOURCE_POLL_MS);
  }

  function loadHelpSource(quiet) {
    return api('/api/admin/help-source').then(function(data) {
      state.view = data || {};
      render();
      return data;
    }).catch(function(err) {
      if (quiet) throw err;
      notify(err && err.message, 'error');
    });
  }

  function savePayload() {
    var payload = {
      git_url: valueOf('helpSourceGitURL').trim(),
      git_branch: valueOf('helpSourceGitBranch').trim(),
      doc_git_url: valueOf('helpSourceDocGitURL').trim(),
      doc_git_branch: valueOf('helpSourceDocGitBranch').trim()
    };
    var token = valueOf('helpSourceGitToken').trim();
    var docToken = valueOf('helpSourceDocGitToken').trim();
    if (token) payload.git_token = token;
    if (docToken) payload.doc_git_token = docToken;
    return payload;
  }

  function putHelpSource() {
    return api('/api/admin/help-source', { method: 'PUT', body: JSON.stringify(savePayload()) }).then(function(data) {
      state.view = data || {};
      var token = $id('helpSourceGitToken'); if (token) token.value = '';
      var docToken = $id('helpSourceDocGitToken'); if (docToken) docToken.value = '';
      render();
      return data;
    });
  }

  global.saveHelpSource = function() {
    return putHelpSource().then(function() {
      notify(zh('Shared help source saved.', '\u5171\u4eab\u5e2e\u52a9\u6e90\u7801\u5df2\u4fdd\u5b58\u3002'), 'success');
    }).catch(function(err) {
      notify(err && err.message, 'error');
    });
  };

  global.syncHelpSource = function() {
    // Sync the repositories on screen. A fetch of the last saved remote
    // would clone something the operator is no longer looking at, then the
    // reload would wipe the fields they had just typed.
    return putHelpSource().then(function() {
      return api('/api/admin/help-source/sync', { method: 'POST', body: '{}' });
    }).then(function(data) {
      if (data && data.servers) {
        state.view = state.view || {};
        state.view.servers = data.servers;
        render();
      }
      notify(zh('Sync requested.', '\u5df2\u8bf7\u6c42\u540c\u6b65\u3002'), 'success');
      return loadHelpSource();
    }).catch(function(err) {
      notify(err && err.message, 'error');
    });
  };

  function registerHelpSourceTab() {
    if (!global.AdminTabRegistry || typeof global.AdminTabRegistry.registerTab !== 'function') return;
    global.AdminTabRegistry.registerTab({
      id: 'helpsource',
      title: function() { return zh('Shared help source', '\u5171\u4eab\u5e2e\u52a9\u6e90\u7801'); },
      subtitle: function() { return zh('One checkout per MaClawSrv', '\u6bcf\u53f0 MaClawSrv \u4e00\u4efd\u68c0\u51fa'); },
      onOpen: function() { loadHelpSource(); }
    });
  }

  global.adminGlobalOnlyTabs = Object.assign({}, global.adminGlobalOnlyTabs || {}, { helpsource: true });
  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(function() { render(); applyText(); });
  }
  global.loadHelpSource = loadHelpSource;
  registerHelpSourceTab();
  applyText();
})(window);
