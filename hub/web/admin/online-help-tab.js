/*
 * Online help admin tab. ASCII only; Chinese is represented through
 * Unicode escapes because the admin static bundle enforces ASCII source.
 */
(function(global) {
  var state = {
    view: null,
    groups: [{ id: 'system-free', name: '' }],
    items: [],
    painting: false,
    request: 0,
    painted: {},
    // pendingAvatar is the data URL of a file chosen since the last save;
    // avatarCleared marks an unsaved removal. A settings reload keeps both,
    // the same way a failed save keeps the draft description.
    pendingAvatar: null,
    avatarCleared: false
  };

  function zh(en, cn) {
    if (global.hubLine) return global.hubLine('ONLINE_HELP', cn, en);
    return String(global.currentLang || 'en') === 'zh' ? cn : en;
  }
  function $id(id) { return document.getElementById(id); }
  function esc(v) { return typeof global.escapeHtml === 'function' ? global.escapeHtml(v || '') : String(v || ''); }
  function jsArg(v) { return esc(JSON.stringify(String(v || ''))); }
  function api(path, opts) { return global.api(path, opts); }
  function notify(message, kind) {
    if (!message) return;
    if (typeof global.showToast === 'function') global.showToast(message, kind || 'info');
    else if (typeof global.setOutput === 'function') global.setOutput(message);
  }
  function setText(id, text) { var el = $id(id); if (el) el.textContent = text; }
  function valueOf(id) { var el = $id(id); return el ? String(el.value || '') : ''; }
  function isSystemFree(id) { return String(id || '').trim().toLowerCase() === 'system-free'; }
  function isTenantScope() {
    var profile = typeof global.adminProfile === 'function' ? global.adminProfile() : null;
    return !!(profile && String(profile.scope || '').trim().toLowerCase() === 'tenant');
  }
  function setVisible(id, visible) {
    var el = $id(id);
    if (!el) return;
    el.hidden = !visible;
    if (el.style) el.style.display = visible ? '' : 'none';
  }
  function applyScopeUI() {
    var tenant = isTenantScope();
    var panel = $id('tab-onlinehelp');
    if (panel && typeof panel.setAttribute === 'function') panel.setAttribute('data-scope', tenant ? 'tenant' : 'global');
    setVisible('onlineHelpRuntime', !tenant);
    setVisible('onlineHelpSync', !tenant);
    // Identity (name, description, avatar, service group) is the tenant's
    // own; the shared repositories belong to the global administrator. The
    // save button below serves whichever half is on screen.
    setVisible('onlineHelpConfigCard', true);
    setVisible('onlineHelpIdentityFields', tenant);
    setVisible('onlineHelpSourceFields', !tenant);
    setVisible('onlineHelpKnowledgeCard', tenant);
  }

  // Enable and sync can legitimately take tens of seconds (the Hub waits for
  // the mirror fetch). The busy mark disables the control and appends
  // is-busy, so a double-click cannot fire a second POST while one runs.
  // Only className/disabled property writes are used; the base class is kept
  // so a forced settings repaint or language switch never loses it.
  var busyClasses = {};
  function setBusy(id, busy) {
    var el = $id(id);
    if (!el) return;
    if (busy) {
      if (!(id in busyClasses)) {
        busyClasses[id] = String(el.className || '');
        el.disabled = true;
        el.className = (busyClasses[id] ? busyClasses[id] + ' ' : '') + 'is-busy';
      }
    } else if (id in busyClasses) {
      el.disabled = false;
      el.className = busyClasses[id];
      delete busyClasses[id];
    }
  }
  // Two-arg release: the trailing reload of a failed action can reject too,
  // and a one-arg then would leave the button disabled forever.
  function busyCleared(id) {
    return function() { setBusy(id, false); };
  }

  function applyText() {
    setText('navOnlineHelp', zh('Online help', '\u8054\u673a\u5e2e\u52a9'));
    setText('navOnlineHelpDesc', zh('Customer help and knowledge', '\u5ba2\u670d\u4e0e\u77e5\u8bc6\u5e93'));
    setText('onlineHelpTitle', zh('Online help', '\u8054\u673a\u5e2e\u52a9'));
    if (isTenantScope()) {
      setText('onlineHelpSubtitle', zh('Personalize this tenant\'s MaClaw Help digital employee and manage its knowledge base. Shared source and documentation are configured by the global administrator.', '\u4e2a\u6027\u5316\u672c\u79df\u6237\u7684 MaClaw Help \u6570\u5b57\u5458\u5de5\uff0c\u5e76\u7ba1\u7406\u5b83\u7684\u77e5\u8bc6\u5e93\u3002\u5171\u4eab\u6e90\u7801\u4e0e\u6587\u6863\u7531\u5168\u5c40\u7ba1\u7406\u5458\u914d\u7f6e\u3002'));
    } else {
      setText('onlineHelpSubtitle', zh('Turn MaClaw Help on for every tenant and publish the shared source and documentation repositories. Each tenant personalizes its own digital employee.', '\u4e3a\u5168\u90e8\u79df\u6237\u5f00\u542f MaClaw Help\uff0c\u5e76\u53d1\u5e03\u5171\u4eab\u7684\u6e90\u7801\u548c\u6587\u6863\u4ed3\u5e93\u3002\u5404\u79df\u6237\u4e2a\u6027\u5316\u81ea\u5df1\u7684\u6570\u5b57\u5458\u5de5\u3002'));
    }
    setText('onlineHelpEnabledLabel', zh('Enable online help', '\u5f00\u542f\u8054\u673a\u5e2e\u52a9'));
    setText('onlineHelpServiceGroupLabel', zh('Service group', '\u670d\u52a1\u7ec4'));
    setText('onlineHelpDescriptionLabel', zh('Description', '\u8bf4\u660e'));
    setText('onlineHelpAvatarLabel', zh('Avatar image', '\u5934\u50cf\u56fe\u7247'));
    setText('onlineHelpAvatarClear', zh('Clear avatar', '\u6e05\u9664\u5934\u50cf'));
    setText('onlineHelpAvatarHint', zh('PNG, JPEG, or WebP, up to 1 MB.', '\u652f\u6301 PNG\u3001JPEG\u3001WebP\uff0c\u6700\u5927 1 MB\u3002'));
    setText('onlineHelpGitURLLabel', zh('Source repository', '\u6e90\u7801\u4ed3\u5e93'));
    setText('onlineHelpGitBranchLabel', zh('Branch', '\u5206\u652f'));
    setText('onlineHelpGitTokenLabel', zh('Git token', 'Git \u4ee4\u724c'));
    setText('onlineHelpGitTokenHint', zh('Optional. Only a private repository needs one; a public GitHub repository clones without a token.', '\u53ef\u9009\u3002\u4ec5\u79c1\u6709\u4ed3\u5e93\u9700\u8981\uff1b\u516c\u5f00\u7684 GitHub \u4ed3\u5e93\u514b\u9686\u65e0\u9700\u4ee4\u724c\u3002'));
    setText('onlineHelpClearGitTokenLabel', zh('Clear saved token', '\u6e05\u9664\u5df2\u4fdd\u5b58\u7684\u4ee4\u724c'));
    setText('onlineHelpDocGitURLLabel', zh('Documentation repository', '\u6587\u6863\u4ed3\u5e93'));
    setText('onlineHelpDocGitBranchLabel', zh('Branch', '\u5206\u652f'));
    setText('onlineHelpDocGitTokenLabel', zh('Documentation token', '\u6587\u6863\u4ed3\u5e93\u4ee4\u724c'));
    setText('onlineHelpDocGitTokenHint', zh('Optional. Used for the documentation mirror only; public repositories clone without one.', '\u53ef\u9009\u3002\u4ec5\u7528\u4e8e\u6587\u6863\u955c\u50cf\uff1b\u516c\u5f00\u4ed3\u5e93\u65e0\u9700\u4ee4\u724c\u3002'));
    setText('onlineHelpClearDocGitTokenLabel', zh('Clear saved documentation token', '\u6e05\u9664\u5df2\u4fdd\u5b58\u7684\u6587\u6863\u4ee4\u724c'));
    setText('onlineHelpSave', zh('Save', '\u4fdd\u5b58'));
    setText('onlineHelpSync', zh('Sync now', '\u7acb\u5373\u540c\u6b65'));
    setText('onlineHelpKnowledgeTitle', zh('Knowledge', '\u77e5\u8bc6\u5e93'));
    setText('onlineHelpKnowledgeTextLabel', zh('Title', '\u6807\u9898'));
    setText('onlineHelpKnowledgeBodyLabel', zh('Text', '\u6b63\u6587'));
    setText('onlineHelpAddText', zh('Add text', '\u6dfb\u52a0\u6587\u672c'));
    setText('onlineHelpKnowledgeFileLabel', zh('File', '\u6587\u4ef6'));
    setText('onlineHelpUploadFile', zh('Upload file', '\u4e0a\u4f20\u6587\u4ef6'));
    setText('onlineHelpStatusLabel', zh('Runtime status', '\u8fd0\u884c\u72b6\u6001'));
    setText('onlineHelpEnabledHint', zh('MaClaw Help answers customer questions from the knowledge base while enabled.', '\u5f00\u542f\u540e\uff0cMaClaw Help \u4f9d\u636e\u77e5\u8bc6\u5e93\u56de\u7b54\u5ba2\u6237\u54a8\u8be2\u3002'));
    setText('onlineHelpConfigTitle', zh('Configuration', '\u670d\u52a1\u914d\u7f6e'));
    if (isTenantScope()) {
      setText('onlineHelpConfigDesc', zh('The name, description, avatar, and model service group customers see for this tenant\'s digital employee.', '\u5ba2\u6237\u770b\u5230\u7684\u672c\u79df\u6237\u6570\u5b57\u5458\u5de5\u540d\u5b57\u3001\u8bf4\u660e\u3001\u5934\u50cf\u4e0e\u6a21\u578b\u670d\u52a1\u7ec4\u3002'));
    } else {
      setText('onlineHelpConfigDesc', zh('Repositories are published once for every tenant. Each tenant personalizes its own digital employee on its own page.', '\u4ed3\u5e93\u7531\u5168\u5c40\u7ba1\u7406\u5458\u4e3a\u5168\u90e8\u79df\u6237\u53d1\u5e03\u4e00\u6b21\u3002\u5404\u79df\u6237\u5728\u81ea\u5df1\u7684\u9875\u9762\u4e2a\u6027\u5316\u81ea\u5df1\u7684\u6570\u5b57\u5458\u5de5\u3002'));
    }
    setText('onlineHelpNameLabel', zh('Name', '\u540d\u5b57'));
    setText('onlineHelpNameHint', zh('Shown to customers. Leave empty to use the default MaClaw Help.', '\u5ba2\u6237\u53ef\u89c1\u7684\u540d\u5b57\u3002\u7559\u7a7a\u4f7f\u7528\u9ed8\u8ba4\u7684 MaClaw Help\u3002'));
    setText('onlineHelpKnowledgeDesc', zh('Text notes and documents MaClaw Help answers from.', 'MaClaw Help \u56de\u7b54\u65f6\u4f9d\u636e\u7684\u6587\u672c\u4e0e\u6587\u6863\u3002'));
    setText('onlineHelpUploadHint', zh('Formats from the knowledge ingest whitelist, up to 50 MB per file.', '\u652f\u6301\u77e5\u8bc6\u5165\u5e93\u767d\u540d\u5355\u7684\u6587\u6863\u683c\u5f0f\uff0c\u5355\u4e2a\u6587\u4ef6\u6700\u5927 50 MB\u3002'));
    applyScopeUI();
    renderView();
  }

  function groupLabel(group) {
    var id = String(group && group.id || '').trim();
    if (isSystemFree(id)) return zh('System free LLM (system-free)', '\u7cfb\u7edf\u514d\u8d39 LLM (system-free)');
    var name = (typeof window.llmServiceGroupDisplayName === 'function' && window.llmServiceGroupDisplayName(group)) || String(group && group.name || '').trim();
    return name && name !== id ? name + ' (' + id + ')' : id;
  }

  function normalizeGroups(data) {
    var rows = (data && data.model_service_groups) || [];
    var out = [];
    var seen = {};
    function add(group) {
      var id = String(group && group.id || '').trim();
      if (!id) return;
      var key = id.toLowerCase();
      if (seen[key]) return;
      seen[key] = true;
      out.push({ id: id, name: String(group && group.name || '').trim() });
    }
    var preset = null;
    rows.forEach(function(group) {
      if (isSystemFree(group && group.id)) preset = group;
    });
    add(preset || { id: 'system-free', name: '' });
    rows.forEach(add);
    return out;
  }

  function paintValue(el, key, next, force) {
    // A settings reload paints the notice and status. Fields the admin has
    // edited since the last paint stay as typed until a forced paint. A
    // failed save forces only the service group; the text the admin was
    // editing is still what they will retry.
    if (!el) return;
    var value = next || '';
    var baseline = state.painted[key];
    var dirty = baseline !== undefined && String(el.value || '') !== String(baseline);
    if (!force && (document.activeElement === el || dirty)) return;
    el.value = value;
    state.painted[key] = value;
  }

  function renderGroups(force) {
    var select = $id('onlineHelpServiceGroup');
    if (!select) return;
    var selected = String((state.view && state.view.service_group_id) || 'system-free').trim() || 'system-free';
    var baseline = state.painted.service_group_id;
    var dirty = baseline !== undefined && String(select.value || '') !== String(baseline);
    var keep = !force && (document.activeElement === select || dirty);
    var shown = keep ? (String(select.value || '').trim() || selected) : selected;
    var groups = state.groups && state.groups.length ? state.groups : [{ id: 'system-free', name: '' }];
    var known = groups.some(function(group) { return String(group.id || '') === shown; });
    var options = groups.map(function(group) {
      return '<option value="' + esc(group.id) + '">' + esc(groupLabel(group)) + '</option>';
    });
    if (!known) options.unshift('<option value="' + esc(shown) + '">' + esc(shown) + '</option>');
    state.painting = true;
    select.innerHTML = options.join('');
    select.value = shown;
    state.painting = false;
    if (!keep) state.painted.service_group_id = shown;
    var hint = $id('onlineHelpServiceGroupHint');
    if (hint) hint.textContent = zh('MaClaw Help uses this group. system-free is the default and cannot be deleted or recharged here.', 'MaClaw Help \u4f7f\u7528\u8fd9\u4e2a\u670d\u52a1\u7ec4\u3002\u9ed8\u8ba4\u662f system-free\uff0c\u6b64\u9875\u4e0d\u80fd\u5220\u9664\u6216\u5145\u503c\u8be5\u7ec4\u3002');
  }

  function renderView(force) {
    var view = state.view || {};
    var box = $id('onlineHelpEnabled');
    var forceFields = force === true;
    state.painting = true;
    if (box) {
      box.checked = !!view.enabled;
      box.disabled = !view.maclawsrv_ready;
    }
    // Only an in-flight fetch blocks another sync -- every repaint during
    // the poll would otherwise re-enable the button mid-clone. The switch
    // does not gate this button: the global sync pushes shared mirrors
    // only, so fetching while the feature is off is harmless (and pre-warms
    // the first enable); the tenant sync, which rebinds an employee, is
    // gated on enabled server-side.
    var syncBtn = $id('onlineHelpSync');
    if (syncBtn) syncBtn.disabled = !!view.sync_pending;
    state.painting = false;
    var gate = $id('onlineHelpGateMessage');
    if (gate) {
      if (view.maclawsrv_ready) gate.textContent = '';
      else gate.textContent = String(view.message || '');
    }
    paintValue($id('onlineHelpName'), 'display_name', view.display_name, forceFields);
    paintValue($id('onlineHelpDescription'), 'description', view.description, forceFields);
    paintValue($id('onlineHelpGitURL'), 'git_url', view.git_url, forceFields);
    paintValue($id('onlineHelpGitBranch'), 'git_branch', view.git_branch, forceFields);
    paintValue($id('onlineHelpDocGitURL'), 'doc_git_url', view.doc_git_url, forceFields);
    paintValue($id('onlineHelpDocGitBranch'), 'doc_git_branch', view.doc_git_branch, forceFields);
    setText('onlineHelpGitTokenState', view.git_token_set ? zh('A token is saved.', '\u5df2\u4fdd\u5b58\u4ee4\u724c\u3002') : zh('No token saved. Public repositories clone without one.', '\u8fd8\u6ca1\u6709\u4ee4\u724c\u3002\u516c\u5f00\u4ed3\u5e93\u65e0\u9700\u4ee4\u724c\u5373\u53ef\u514b\u9686\u3002'));
    setText('onlineHelpDocGitTokenState', view.doc_git_token_set ? zh('A documentation token is saved.', '\u5df2\u4fdd\u5b58\u6587\u6863\u4ed3\u5e93\u4ee4\u724c\u3002') : zh('No documentation token saved.', '\u8fd8\u6ca1\u6709\u6587\u6863\u4ed3\u5e93\u4ee4\u724c\u3002'));
    renderSharedRevision(view);
    renderKnowledgeNotice();
    var status = $id('onlineHelpStatus');
    if (status) {
      var parts = [];
      parts.push(view.tools_ready ? zh('Help tools are ready.', '\u5e2e\u52a9\u5de5\u5177\u5df2\u5c31\u7eea\u3002') : zh('Help tools are not ready.', '\u5e2e\u52a9\u5de5\u5177\u8fd8\u6ca1\u5c31\u7eea\u3002'));
      if (view.sync_pending) parts.push(zh('Mirror fetch is running.', '\u955c\u50cf\u540c\u6b65\u8fdb\u884c\u4e2d\u2026'));
      parts.push(view.mirror_ready ? zh('Mirror is published.', '\u6e90\u7801\u955c\u50cf\u5df2\u53d1\u5e03\u3002') : zh('Mirror is not published.', '\u6e90\u7801\u955c\u50cf\u8fd8\u6ca1\u6709\u53d1\u5e03\u3002'));
      // The documentation mirror is a second, independent tree. Paint it only
      // when the server reports the field, so an older MaClawSrv does not
      // read as a broken docs mirror.
      if (typeof view.doc_mirror_ready === 'boolean') {
        parts.push(view.doc_mirror_ready ? zh('Docs mirror is published.', '\u6587\u6863\u955c\u50cf\u5df2\u53d1\u5e03\u3002') : zh('Docs mirror is not published.', '\u6587\u6863\u955c\u50cf\u8fd8\u6ca1\u6709\u53d1\u5e03\u3002'));
      }
      if (view.last_sync_at) parts.push(String(view.last_sync_at));
      if (view.last_success_revision) parts.push(shortRevision(view.last_success_revision));
      if (view.last_error) parts.push(String(view.last_error));
      if (view.doc_last_error) parts.push(String(view.doc_last_error));
      status.textContent = parts.join(' ');
      // The dot tone mirrors the run state: an in-flight fetch wins (the old
      // error text below it belongs to the previous run), then error, then a
      // fully live service. Everything else keeps the neutral dot.
      var tone = 'oh-status-line';
      if (view.sync_pending) tone += ' is-syncing';
      else if (view.last_error) tone += ' is-error';
      else if (view.enabled && view.tools_ready && view.mirror_ready) tone += ' is-ok';
      status.className = tone;
      // A repaint that still reports an in-flight fetch re-arms the poll when
      // no poll is running (page revisited in the middle of a long clone).
      // The running poller owns completion: it stops itself and toasts.
      if (view.sync_pending && (view.enabled || !isTenantScope()) && !onlineHelpSyncPollTimer) startOnlineHelpSyncPoll();
    }
    renderAvatarPreview();
    renderGroups(force === true || force === 'group');
    renderKnowledge();
  }

  // The preview shows the pending file first, then a removal as nothing,
  // then the saved avatar. Only a data URL the backend itself accepts is
  // painted back, so a draft string never becomes a tag.
  function renderAvatarPreview() {
    var preview = $id('onlineHelpAvatarPreview');
    if (!preview) return;
    var avatar = state.pendingAvatar;
    if (!avatar && !state.avatarCleared && state.view) avatar = String(state.view.avatar_data_url || '').trim();
    if (avatar && avatar.indexOf('data:image/') === 0) {
      preview.innerHTML = '<img src="' + esc(avatar) + '" alt="">';
      preview.hidden = false;
    } else {
      preview.innerHTML = '';
      preview.hidden = true;
    }
  }

  var onlineHelpAvatarMaxBytes = 1024 * 1024;

  // global.changeOnlineHelpAvatar reads the picked file into a data URL. The
  // type and size checks run before any async read, so the mock DOM in the
  // tests (no FileReader) still exercises the rejection paths.
  global.changeOnlineHelpAvatar = function() {
    // The avatar is tenant-owned; the global page hides the field, so a
    // direct call there has nothing to do.
    if (!isTenantScope()) return;
    var input = $id('onlineHelpAvatarFile');
    var file = input && input.files && input.files[0];
    if (!file) return;
    var kind = String(file.type || '').toLowerCase();
    if (kind !== 'image/png' && kind !== 'image/jpeg' && kind !== 'image/jpg' && kind !== 'image/webp') {
      notify(zh('The avatar must be a PNG, JPEG, or WebP image.', '\u5934\u50cf\u56fe\u7247\u5fc5\u987b\u662f PNG\u3001JPEG \u6216 WebP\u3002'), 'error');
      input.value = '';
      return;
    }
    if (Number(file.size) > onlineHelpAvatarMaxBytes) {
      notify(zh('The avatar image is limited to 1 MB.', '\u5934\u50cf\u56fe\u7247\u6700\u5927 1 MB\u3002'), 'error');
      input.value = '';
      return;
    }
    if (typeof FileReader !== 'function') return;
    var reader = new FileReader();
    reader.onload = function() {
      var url = String(reader.result || '');
      if (url.indexOf('data:image/') !== 0) {
        notify(zh('The avatar could not be read.', '\u5934\u50cf\u8bfb\u53d6\u5931\u8d25\u3002'), 'error');
        return;
      }
      state.pendingAvatar = url;
      state.avatarCleared = false;
      renderAvatarPreview();
    };
    reader.onerror = function() {
      notify(zh('The avatar could not be read.', '\u5934\u50cf\u8bfb\u53d6\u5931\u8d25\u3002'), 'error');
    };
    reader.readAsDataURL(file);
  };

  global.clearOnlineHelpAvatar = function() {
    if (!isTenantScope()) return;
    state.pendingAvatar = null;
    state.avatarCleared = true;
    var input = $id('onlineHelpAvatarFile');
    if (input) input.value = '';
    renderAvatarPreview();
  };

  // The mock DOM in the tests has no addEventListener, so the wiring stays
  // test-safe.
  var avatarFileInput = $id('onlineHelpAvatarFile');
  if (avatarFileInput && typeof avatarFileInput.addEventListener === 'function') {
    avatarFileInput.addEventListener('change', function() { global.changeOnlineHelpAvatar(); });
  }

  function renderKnowledgeNotice() {
    var notice = $id('onlineHelpKnowledgeNotice');
    if (!notice) return;
    var detached = !!(state.view && state.view.knowledge_detached);
    notice.textContent = detached
      ? zh('The previous help user is gone, so that knowledge did not move. Upload it again.', '\u4e0a\u4e00\u4f4d\u5e2e\u52a9\u7528\u6237\u5df2\u7ecf\u4e0d\u5728\uff0c\u77e5\u8bc6\u4e0d\u4f1a\u8ddf\u8fc7\u6765\u3002\u8bf7\u91cd\u65b0\u4e0a\u4f20\u3002')
      : '';
  }

  function renderSharedRevision(view) {
    var el = $id('onlineHelpSharedRevision');
    if (!el) return;
    var source = shortRevision(view && view.last_success_revision);
    var docs = shortRevision(view && view.doc_last_success_revision);
    if (!source && !docs) {
      el.textContent = zh('Shared source and documentation are published by the global administrator.', '\u5171\u4eab\u6e90\u7801\u548c\u6587\u6863\u7531\u5168\u5c40\u7ba1\u7406\u5458\u53d1\u5e03\u3002');
      return;
    }
    var parts = [];
    if (source) parts.push(zh('Shared source ', '\u5171\u4eab\u6e90\u7801 ') + source);
    if (docs) parts.push(zh('Shared docs ', '\u5171\u4eab\u6587\u6863 ') + docs);
    el.textContent = parts.join(' \u00b7 ');
  }

  function shortRevision(value) {
    var text = String(value || '').trim();
    if (text.length <= 12) return text;
    return text.slice(0, 12);
  }

  function kindLabel(kind) {
    return String(kind || '') === 'file' ? zh('File', '\u6587\u4ef6') : zh('Text', '\u6587\u672c');
  }

  function formatBytes(n) {
    var bytes = Number(n || 0);
    if (!(bytes > 0)) return '';
    if (bytes < 1024) return bytes + ' B';
    if (bytes < 1048576) return (bytes / 1024).toFixed(1) + ' KB';
    return (bytes / 1048576).toFixed(1) + ' MB';
  }

  function formatTime(v) {
    return String(v || '').trim().replace('T', ' ').slice(0, 16);
  }

  function renderKnowledge() {
    var root = $id('onlineHelpKnowledgeList');
    if (!root) return;
    var items = state.items || [];
    if (!items.length) {
      root.innerHTML = '<div class="oh-empty">' + esc(zh('No knowledge yet. Add a text note or upload a document.', '\u8fd8\u6ca1\u6709\u77e5\u8bc6\u6761\u76ee\u3002\u53ef\u4ee5\u6dfb\u52a0\u6587\u672c\u6216\u4e0a\u4f20\u6587\u6863\u3002')) + '</div>';
      return;
    }
    root.innerHTML = items.map(function(item) {
      var id = String(item && item.id || '');
      var title = String(item && item.title || id || '');
      var isFile = String(item && item.kind || '') === 'file';
      var meta = [];
      var filename = String(item && item.filename || '').trim();
      if (filename) meta.push(filename);
      var size = formatBytes(item && item.bytes);
      if (size) meta.push(size);
      var updated = formatTime(item && item.updated_at);
      if (updated) meta.push(updated);
      var main = '<div class="oh-knowledge-main"><div class="oh-knowledge-row"><strong>' + esc(title) + '</strong><span class="badge info">' + esc(kindLabel(item && item.kind)) + '</span></div>';
      if (meta.length) main += '<div class="oh-knowledge-meta">' + esc(meta.join(' \u00b7 ')) + '</div>';
      main += '</div>';
      return '<article class="oh-knowledge-item"><span class="oh-kind' + (isFile ? ' is-file' : '') + '" aria-hidden="true"></span>' + main
        + '<button class="btn-ghost oh-delete" type="button" onclick="deleteOnlineHelpKnowledge(' + jsArg(id) + ')">' + esc(zh('Delete', '\u5220\u9664')) + '</button></article>';
    }).join('');
  }

  function applyView(data, force) {
    // A save response carries no live mirror state (MaClawSrv is not polled
    // for it). Keep the last known documentation-mirror line instead of
    // dropping it from the status bar until the next full load.
    var previous = state.view || {};
    state.view = data || {};
    if (typeof state.view.doc_mirror_ready !== 'boolean' && typeof previous.doc_mirror_ready === 'boolean') {
      state.view.doc_mirror_ready = previous.doc_mirror_ready;
      state.view.doc_kept_previous_tree = previous.doc_kept_previous_tree;
      state.view.doc_last_error = previous.doc_last_error;
      state.view.doc_last_success_revision = previous.doc_last_success_revision;
      state.view.doc_last_sync_at = previous.doc_last_sync_at;
    }
    if (!state.view.service_group_id) state.view.service_group_id = 'system-free';
    renderView(force);
  }

  function loadSettings(force) {
    var request = ++state.request;
    return api('/api/admin/online-help').then(function(data) {
      if (request !== state.request) return;
      applyView(data, force);
    });
  }

  function loadServiceGroups() {
    // Only the tenant page offers the selector, and it reads the tenant's
    // own LLM registry; the global page no longer picks a group.
    return api('/api/admin/llm/services?include_cards=false').then(function(data) {
      state.groups = normalizeGroups(data);
      renderGroups();
    }).catch(function() {
      state.groups = normalizeGroups(null);
      renderGroups();
    });
  }

  function loadKnowledge() {
    return api('/api/admin/online-help/knowledge').then(function(data) {
      state.items = (data && data.items) || [];
      if (data && typeof data.knowledge_detached === 'boolean') {
        state.view = state.view || {};
        state.view.knowledge_detached = data.knowledge_detached;
        renderKnowledgeNotice();
      }
      renderKnowledge();
    }).catch(function(err) {
      // Keep the last good list on a transient failure: wiping the rendered
      // items would read as an empty library, not a failed refresh.
      notify(err && err.message, 'error');
    });
  }

  function savePayload() {
    // Cleared wins over a pending file, a pending file wins over the saved
    // avatar, and an untouched form resends the saved value so the save
    // never drops the stored image. The name follows the same rule: an
    // untouched field resends the stored value, an emptied one resets the
    // public name to the default on the server.
    var avatar = String((state.view && state.view.avatar_data_url) || '').trim();
    if (state.pendingAvatar) avatar = state.pendingAvatar;
    if (state.avatarCleared) avatar = '';
    if (isTenantScope()) {
      return {
        display_name: valueOf('onlineHelpName').trim(),
        description: valueOf('onlineHelpDescription').trim(),
        avatar_data_url: avatar,
        service_group_id: valueOf('onlineHelpServiceGroup').trim() || 'system-free'
      };
    }
    // The global page owns the shared repositories only. Identity fields are
    // not sent: each tenant configures its own.
    var payload = {
      git_url: valueOf('onlineHelpGitURL').trim(),
      git_branch: valueOf('onlineHelpGitBranch').trim(),
      doc_git_url: valueOf('onlineHelpDocGitURL').trim(),
      doc_git_branch: valueOf('onlineHelpDocGitBranch').trim()
    };
    var token = valueOf('onlineHelpGitToken').trim();
    var docToken = valueOf('onlineHelpDocGitToken').trim();
    if (token) payload.git_token = token;
    if (docToken) payload.doc_git_token = docToken;
    return payload;
  }

  function clearSavedTokenInputs() {
    var token = $id('onlineHelpGitToken'); if (token) token.value = '';
    var docToken = $id('onlineHelpDocGitToken'); if (docToken) docToken.value = '';
  }

  global.toggleOnlineHelp = function() {
    if (state.painting) return;
    var box = $id('onlineHelpEnabled');
    if (!box || box.disabled) return;
    var path = box.checked ? '/api/admin/online-help/enable' : '/api/admin/online-help/disable';
    // Hold the switch while the request runs; renderView restores the
    // disabled state from maclawsrv_ready on the reload below.
    box.disabled = true;
    api(path, { method: 'POST', body: '{}' }).then(function() {
      return loadSettings();
    }).catch(function(err) {
      notify(err && err.message, 'error');
      return loadSettings();
    });
  };

  global.saveOnlineHelp = function() {
    setBusy('onlineHelpSave', true);
    api('/api/admin/online-help', { method: 'PUT', body: JSON.stringify(savePayload()) }).then(function(data) {
      state.pendingAvatar = null;
      state.avatarCleared = false;
      var file = $id('onlineHelpAvatarFile'); if (file) file.value = '';
      applyView(data, true);
      clearSavedTokenInputs();
      notify(zh('Online help saved.', '\u8054\u673a\u5e2e\u52a9\u5df2\u4fdd\u5b58\u3002'), 'success');
    }).catch(function(err) {
      notify(err && err.message, 'error');
      return loadSettings('group');
    }).then(busyCleared('onlineHelpSave'), busyCleared('onlineHelpSave'));
  };

  // The mirror fetch runs on MaClawSrv after the sync POST returns, so a
  // sync_pending answer starts a poll of the settings view (the backend
  // merges the live schedule status) until the fetch settles. The sync
  // button keeps its busy mark -- spinner included -- the whole time.
  // The cap has to cover a legitimate slow first clone (MaClawSrv allows 60
  // minutes including retries); giving up earlier left the button looking
  // idle while the fetch was still running.
  var ONLINE_HELP_SYNC_POLL_MS = 4000;
  var ONLINE_HELP_SYNC_POLL_CAP = 45 * 60 * 1000;
  var onlineHelpSyncPollTimer = null;
  var onlineHelpSyncPollDeadline = 0;

  function stopOnlineHelpSyncPoll() {
    if (onlineHelpSyncPollTimer) {
      clearTimeout(onlineHelpSyncPollTimer);
      onlineHelpSyncPollTimer = null;
      setBusy('onlineHelpSync', false);
    }
  }

  function pollOnlineHelpSyncOnce() {
    if (!onlineHelpSyncPollTimer) return;
    if (Date.now() >= onlineHelpSyncPollDeadline) {
      stopOnlineHelpSyncPoll();
      return;
    }
    var refresh = loadSettings();
    if (!refresh || typeof refresh.then !== 'function') refresh = Promise.resolve();
    refresh.then(function() {
      if (!onlineHelpSyncPollTimer) return;
      var view = state.view || {};
      if (view.sync_pending) {
        onlineHelpSyncPollTimer = setTimeout(pollOnlineHelpSyncOnce, ONLINE_HELP_SYNC_POLL_MS);
        return;
      }
      stopOnlineHelpSyncPoll();
      if (view.last_error) notify(String(view.last_error), 'error');
      else if (view.mirror_ready) notify(zh('Mirror is published.', '\u6e90\u7801\u955c\u50cf\u5df2\u53d1\u5e03\u3002'), 'success');
    }).catch(function() {
      // A failed reload keeps the poll alive; the next tick retries.
      if (onlineHelpSyncPollTimer) {
        onlineHelpSyncPollTimer = setTimeout(pollOnlineHelpSyncOnce, ONLINE_HELP_SYNC_POLL_MS);
      }
    });
  }

  function startOnlineHelpSyncPoll() {
    setBusy('onlineHelpSync', true);
    if (onlineHelpSyncPollTimer) clearTimeout(onlineHelpSyncPollTimer);
    onlineHelpSyncPollDeadline = Date.now() + ONLINE_HELP_SYNC_POLL_CAP;
    onlineHelpSyncPollTimer = setTimeout(pollOnlineHelpSyncOnce, ONLINE_HELP_SYNC_POLL_MS);
  }

  global.syncOnlineHelp = function() {
    setBusy('onlineHelpSync', true);
    var save = Promise.resolve();
    if (!isTenantScope()) {
      save = api('/api/admin/online-help', { method: 'PUT', body: JSON.stringify(savePayload()) }).then(function(data) {
        state.pendingAvatar = null;
        state.avatarCleared = false;
        applyView(data, true);
        clearSavedTokenInputs();
        return data;
      });
    }
    save.then(function() {
      return api('/api/admin/online-help/sync', { method: 'POST', body: '{}' });
    }).then(function(data) {
      // A fetch that ran and failed is HTTP 200 with ok:false. The status
      // line still reloads; the toast has to use that result or it says the
      // sync succeeded. A sync_pending answer means the fetch is still
      // running on MaClawSrv: keep the busy mark and poll until it settles.
      if (data && data.ok === false) {
        notify(String(data.last_error || zh('Sync did not finish.', '\u540c\u6b65\u6ca1\u6709\u5b8c\u6210\u3002')), 'error');
        return loadSettings();
      }
      if (data && data.sync_pending) {
        notify(zh('Sync requested. The fetch keeps running in the background; the status below refreshes itself.', '\u5df2\u8bf7\u6c42\u540c\u6b65\u3002\u6293\u53d6\u4ecd\u5728\u540e\u53f0\u8fdb\u884c\uff0c\u4e0b\u65b9\u72b6\u6001\u4f1a\u81ea\u52a8\u5237\u65b0\u3002'), 'success');
        startOnlineHelpSyncPoll();
        return loadSettings();
      }
      notify(zh('Sync requested.', '\u5df2\u8bf7\u6c42\u540c\u6b65\u3002'), 'success');
      return loadSettings();
    }).catch(function(err) {
      notify(err && err.message, 'error');
      stopOnlineHelpSyncPoll();
      return loadSettings();
    }).then(function() {
      if (!onlineHelpSyncPollTimer) setBusy('onlineHelpSync', false);
    }, function() {
      if (!onlineHelpSyncPollTimer) setBusy('onlineHelpSync', false);
    });
  };

  function reloadHelpLibrary() {
    // Knowledge belongs to the tenant page; the global page has no
    // knowledge card, so only the settings view refreshes there.
    if (isTenantScope()) return loadKnowledge();
    return loadSettings();
  }

  global.addOnlineHelpText = function() {
    if (!isTenantScope()) return;
    var title = valueOf('onlineHelpKnowledgeTextTitle').trim();
    var text = valueOf('onlineHelpKnowledgeText').trim();
    if (!text) {
      notify(zh('Text is required.', '\u6b63\u6587\u4e0d\u80fd\u4e3a\u7a7a\u3002'), 'error');
      return;
    }
    setBusy('onlineHelpAddText', true);
    api('/api/admin/online-help/knowledge', { method: 'POST', body: JSON.stringify({ title: title, text: text }) }).then(function() {
      var body = $id('onlineHelpKnowledgeText'); if (body) body.value = '';
      return reloadHelpLibrary();
    }).catch(function(err) { notify(err && err.message, 'error'); }).then(busyCleared('onlineHelpAddText'), busyCleared('onlineHelpAddText'));
  };

  global.uploadOnlineHelpFile = function() {
    if (!isTenantScope()) return;
    var input = $id('onlineHelpKnowledgeFile');
    var file = input && input.files && input.files[0];
    if (!file) {
      notify(zh('Choose a file first.', '\u8bf7\u5148\u9009\u62e9\u6587\u4ef6\u3002'), 'error');
      return;
    }
    var body = new FormData();
    body.append('file', file);
    setBusy('onlineHelpUploadFile', true);
    api('/api/admin/online-help/knowledge', { method: 'POST', body: body }).then(function() {
      if (input) input.value = '';
      return reloadHelpLibrary();
    }).catch(function(err) { notify(err && err.message, 'error'); }).then(busyCleared('onlineHelpUploadFile'), busyCleared('onlineHelpUploadFile'));
  };

  global.deleteOnlineHelpKnowledge = function(id) {
    if (!isTenantScope()) return;
    api('/api/admin/online-help/knowledge/' + encodeURIComponent(id), { method: 'DELETE' }).then(function() {
      return loadKnowledge();
    }).catch(function(err) { notify(err && err.message, 'error'); });
  };

  global.loadOnlineHelpTab = function() {
    applyText();
    applyScopeUI();
    if (isTenantScope()) {
      // The tenant page personalizes its employee (settings) and manages its
      // knowledge library; both halves reload together.
      return Promise.all([
        loadSettings(),
        loadServiceGroups(),
        loadKnowledge()
      ]).catch(function(err) {
        notify(err && err.message, 'error');
      });
    }
    return loadSettings().catch(function(err) {
      notify(err && err.message, 'error');
    });
  };

  if (global.AdminTabRegistry) {
    global.AdminTabRegistry.registerTab({
      id: 'onlinehelp',
      title: function() { return zh('Online help', '\u8054\u673a\u5e2e\u52a9'); },
      subtitle: function() { return zh('Customer help, knowledge, and the shared source and documentation', '\u5ba2\u670d\u3001\u77e5\u8bc6\u5e93\u4e0e\u5171\u4eab\u6e90\u7801\u6587\u6863'); },
      onOpen: global.loadOnlineHelpTab
    });
    global.AdminTabRegistry.onLanguageChange(applyText);
  }
  applyText();
})(window);
