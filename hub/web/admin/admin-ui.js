/*
 * Shared admin UI helpers.
 * ASCII only.
 */
(function(global) {
  function attrsToString(attrs) {
    return Object.keys(attrs || {}).map(function(key) {
      const value = attrs[key];
      if (value === null || typeof value === 'undefined' || value === false) return '';
      if (value === true) return ' ' + key;
      return ' ' + key + '="' + escapeHtml(String(value)) + '"';
    }).join('');
  }
  function hint(message, extraClass) {
    return '<div class="hint' + (extraClass ? ' ' + extraClass : '') + '">' + escapeHtml(message || '') + '</div>';
  }
  function meta(text, extraClass, inlineStyle) {
    const cls = 'item-meta' + (extraClass ? ' ' + extraClass : '');
    const style = inlineStyle ? ' style="' + escapeHtml(inlineStyle) + '"' : '';
    return '<div class="' + cls + '"' + style + '>' + escapeHtml(text || '') + '</div>';
  }
  function badge(text, type, attrs) {
    return '<span class="badge ' + escapeHtml(type || 'info') + '"' + attrsToString(attrs) + '>' + escapeHtml(text || '') + '</span>';
  }
  function actionButton(text, className, onclick, attrs) {
    const nextAttrs = Object.assign({}, attrs || {});
    if (!nextAttrs.type) nextAttrs.type = 'button';
    if (onclick) nextAttrs.onclick = onclick;
    return '<button class="' + escapeHtml(className || 'btn-secondary') + '"' + attrsToString(nextAttrs) + '>' + escapeHtml(text || '') + '</button>';
  }
  function enhanceButtonTypes(root) {
    const scope = root || global.document;
    if (!scope || !scope.querySelectorAll) return;
    scope.querySelectorAll('button:not([type])').forEach(function(button) {
      button.type = 'button';
    });
  }
  function enhanceLanguageSwitchStates(root) {
    const scope = root || global.document;
    if (!scope || !scope.querySelectorAll) return;
    scope.querySelectorAll('.lang-switch button').forEach(function(button) {
      button.setAttribute('aria-pressed', button.classList.contains('active') ? 'true' : 'false');
    });
  }
  function isNavButtonHidden(button) {
    if (!button || button.classList.contains('hidden') || button.classList.contains('nav-filter-miss')) return true;
    var group = button.closest ? button.closest('.nav-group') : null;
    if (!group) return false;
    if (group.classList.contains('hidden') || group.classList.contains('nav-group-filter-miss')) return true;
    if (group.classList.contains('is-collapsed') && !group.classList.contains('is-force-open')) return true;
    return false;
  }
  function enhanceAdminNavigation(root) {
    const scope = root || global.document;
    if (!scope || !scope.querySelectorAll) return;
    scope.querySelectorAll('.nav button[data-tab]').forEach(function(button) {
      const active = button.classList.contains('active');
      button.setAttribute('aria-current', active ? 'page' : 'false');
      button.tabIndex = (active && !isNavButtonHidden(button)) ? 0 : -1;
    });
  }
  function bindAdminNavigationKeyboard() {
    if (!global.document || bindAdminNavigationKeyboard.done) return;
    bindAdminNavigationKeyboard.done = true;
    global.document.addEventListener('keydown', function(event) {
      const nav = event.target && event.target.closest ? event.target.closest('.nav') : null;
      if (!nav) return;
      const keys = ['ArrowDown', 'ArrowRight', 'ArrowUp', 'ArrowLeft', 'Home', 'End'];
      if (keys.indexOf(event.key) === -1) return;
      const buttons = Array.prototype.slice.call(nav.querySelectorAll('button[data-tab]')).filter(function(btn) {
        return !isNavButtonHidden(btn);
      });
      const index = buttons.indexOf(global.document.activeElement);
      if (index < 0) return;
      event.preventDefault();
      let next = index;
      if (event.key === 'Home') next = 0;
      else if (event.key === 'End') next = buttons.length - 1;
      else next = (index + (event.key === 'ArrowUp' || event.key === 'ArrowLeft' ? -1 : 1) + buttons.length) % buttons.length;
      buttons[next].focus();
      buttons[next].click();
    });
  }
  bindAdminNavigationKeyboard.done = false;
  function installButtonTypeNormalizer() {
    if (!global.document || installButtonTypeNormalizer.done) return;
    installButtonTypeNormalizer.done = true;
    enhanceButtonTypes(global.document);
    enhanceLanguageSwitchStates(global.document);
    enhanceAdminNavigation(global.document);
    if (!global.MutationObserver) return;
    const observer = new global.MutationObserver(function(records) {
      records.forEach(function(record) {
        record.addedNodes.forEach(function(node) {
          if (!node || node.nodeType !== 1) return;
          if (node.matches && node.matches('button:not([type])')) node.type = 'button';
          enhanceButtonTypes(node);
          enhanceLanguageSwitchStates(node);
          enhanceAdminNavigation(node);
        });
        if (record.type === 'attributes' && record.target && record.target.matches && record.target.matches('.lang-switch button')) {
          enhanceLanguageSwitchStates(record.target.parentElement || global.document);
        }
        if (record.type === 'attributes' && record.target && record.target.matches && record.target.matches('.nav button[data-tab]')) {
          enhanceAdminNavigation(record.target.closest('.nav') || global.document);
        }
      });
    });
    observer.observe(global.document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['class'] });
  }
  installButtonTypeNormalizer.done = false;
  function simpleCard(options) {
    const opts = options || {};
    const style = opts.style ? ' style="' + escapeHtml(opts.style) + '"' : '';
    const attrs = attrsToString(opts.attrs || {});
    const title = opts.title ? '<div class="item-title">' + escapeHtml(opts.title) + '</div>' : '';
    const titleMeta = opts.titleMeta ? '<div class="item-meta' + (opts.titleMetaClass ? ' ' + opts.titleMetaClass : '') + '">' + escapeHtml(opts.titleMeta) + '</div>' : '';
    const headRight = opts.headRight || '';
    const body = Array.isArray(opts.body) ? opts.body.join('') : (opts.body || '');
    return '<div class="item"' + style + attrs + '><div class="item-head"><div>' + title + titleMeta + '</div>' + headRight + '</div>' + body + '</div>';
  }
  function renderList(items, renderItem, emptyMessage) {
    const list = Array.isArray(items) ? items : [];
    if (!list.length) return hint(emptyMessage || '');
    return list.map(function(item, index) {
      return renderItem(item, index);
    }).join('');
  }
  function rememberBackdropPointer(event, overlay) {
    if (!overlay) return;
    overlay.__adminBackdropPointerStarted = !!(event && event.target === overlay);
  }
  function dismissBackdropClick(event, overlay, closeFn) {
    if (!overlay || !event || event.target !== overlay) return;
    const startedOnBackdrop = !!overlay.__adminBackdropPointerStarted;
    overlay.__adminBackdropPointerStarted = false;
    if (!startedOnBackdrop) return;
    if (typeof closeFn === 'function') closeFn();
  }
  function bindModalOverlayDismiss(overlay, closeFn) {
    if (!overlay) return;
    overlay.onclick = null;
    overlay.onpointerdown = function(event) { rememberBackdropPointer(event, overlay); };
    overlay.onmousedown = function(event) { rememberBackdropPointer(event, overlay); };
    overlay.onclick = function(event) { dismissBackdropClick(event, overlay, closeFn); };
  }
  function installModalBackdropGuard() {
    if (!global.document || installModalBackdropGuard.done) return;
    installModalBackdropGuard.done = true;
    const markStart = function(event) {
      const overlay = event && event.target && event.target.classList && event.target.classList.contains('session-modal-overlay') ? event.target : null;
      if (overlay) rememberBackdropPointer(event, overlay);
    };
    const guardClick = function(event) {
      const overlay = event && event.target && event.target.classList && event.target.classList.contains('session-modal-overlay') ? event.target : null;
      if (!overlay) return;
      if (!overlay.__adminBackdropPointerStarted) {
        overlay.__adminBackdropPointerStarted = false;
        event.stopImmediatePropagation();
        event.preventDefault();
      }
    };
    global.document.addEventListener('pointerdown', markStart, true);
    global.document.addEventListener('mousedown', markStart, true);
    global.document.addEventListener('click', guardClick, true);
  }
  installModalBackdropGuard.done = false;
  installModalBackdropGuard();
  bindAdminNavigationKeyboard();
  installButtonTypeNormalizer();

  function dialogEsc(s) {
    if (typeof global.escapeHtml === 'function') return global.escapeHtml(s);
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }
  function dialogLang() {
    if (typeof global.getAdminLang === 'function') {
      return global.getAdminLang() || 'zh';
    }
    return 'zh';
  }
  function dialogTrFallback(en, zh) {
    if (global.hubLine) return global.hubLine('ADMIN_DIALOG', zh, en);
    return dialogLang() === 'zh' ? zh : en;
  }
  function dialogCancelLabel(options) {
    if (options && options.cancelText) return options.cancelText;
    if (typeof global.tr === 'function') {
      var t = global.tr('closeDialog');
      if (t && t !== 'closeDialog') return t;
    }
    return dialogTrFallback('Cancel', '\u53d6\u6d88');
  }
  function dialogOkLabel(options) {
    if (options && options.confirmText) return options.confirmText;
    return dialogTrFallback('OK', '\u786e\u5b9a');
  }
  function dialogConfirmTitle(options) {
    if (options && options.title) return options.title;
    return dialogTrFallback('Confirm', '\u786e\u8ba4');
  }
  function dialogPromptTitle(options) {
    if (options && options.title) return options.title;
    return dialogTrFallback('Input', '\u8f93\u5165');
  }
  function dialogRequiredHint(options) {
    if (options && options.requiredText) return options.requiredText;
    return dialogTrFallback('This field is required.', '\u6b64\u9879\u4e3a\u5fc5\u586b\u3002');
  }
  // Must sit above feature overlays (digital-assets content=11000, progress=12000).
  var DIALOG_Z_INDEX = 20000;
  var activeDialogSession = null;
  var bodyScrollLockCount = 0;
  var bodyScrollLockPrev = '';

  function removeDialogOverlay(overlay) {
    if (overlay && overlay.parentNode) overlay.parentNode.removeChild(overlay);
  }

  function isNodeConnected(node) {
    if (!node) return false;
    if (typeof node.isConnected === 'boolean') return node.isConnected;
    return !!(global.document && global.document.contains && global.document.contains(node));
  }

  function lockBodyScroll() {
    if (!global.document || !global.document.body) return;
    if (bodyScrollLockCount === 0) {
      bodyScrollLockPrev = global.document.body.style.overflow || '';
      global.document.body.style.overflow = 'hidden';
    }
    bodyScrollLockCount += 1;
  }

  function unlockBodyScroll() {
    if (!global.document || !global.document.body) return;
    if (bodyScrollLockCount <= 0) {
      bodyScrollLockCount = 0;
      return;
    }
    bodyScrollLockCount -= 1;
    if (bodyScrollLockCount === 0) {
      global.document.body.style.overflow = bodyScrollLockPrev;
      bodyScrollLockPrev = '';
    }
  }

  function createDialogOverlay(id) {
    // Drop orphan DOM with the same id (e.g. interrupted previous paint). Active
    // sessions are closed via dismissActiveDialog before mount, not here.
    var existing = global.document.getElementById(id);
    if (existing && existing.parentNode) {
      if (!activeDialogSession || activeDialogSession.overlay !== existing) {
        existing.parentNode.removeChild(existing);
      }
    }
    var overlay = global.document.createElement('div');
    overlay.id = id;
    overlay.className = 'session-modal-overlay show admin-ui-dialog-overlay';
    overlay.style.cssText = 'position:fixed;inset:0;z-index:' + DIALOG_Z_INDEX
      + ';background:rgba(15,23,42,.42);padding:18px;display:flex;align-items:center;justify-content:center;box-sizing:border-box';
    return overlay;
  }

  function dialogPanelStyle() {
    return 'width:min(420px,100%);max-height:min(90vh,720px);overflow:auto;border:1px solid var(--border,#d8dee9);border-radius:12px;padding:16px;box-shadow:0 18px 60px rgba(15,23,42,.22);background:var(--panel-strong,var(--panel,#fff));box-sizing:border-box';
  }

  function focusableIn(root) {
    if (!root || !root.querySelectorAll) return [];
    var nodes = root.querySelectorAll('button:not([disabled]), [href], input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])');
    return Array.prototype.slice.call(nodes).filter(function(el) {
      if (el.getAttribute && el.getAttribute('aria-hidden') === 'true') return false;
      return !!(el.offsetWidth || el.offsetHeight || el.getClientRects().length);
    });
  }

  function isDialogOpen() {
    return !!(activeDialogSession && activeDialogSession.overlay
      && activeDialogSession.overlay.parentNode);
  }

  // Cancel any open AdminUI dialog so its Promise settles (avoids leaks when reopening).
  // Always uses the previous session's own cancelValue (confirm=false, prompt=null).
  function dismissActiveDialog() {
    if (!activeDialogSession || typeof activeDialogSession.close !== 'function') return;
    var session = activeDialogSession;
    activeDialogSession = null;
    session.close(session.cancelValue);
  }

  function isImeComposing(event) {
    // CJK IME: do not treat Enter/Esc as dialog actions while composing.
    return !!(event && (event.isComposing || event.keyCode === 229 || event.which === 229));
  }

  // Shared lifecycle: previous dialog cancel, key handlers, focus restore/trap.
  // cancelValue: value used for Esc / backdrop / superseded dialog.
  // opts.skipDismiss: when caller already dismissed (confirm/prompt pre-dismiss).
  function mountDialogSession(overlay, opts) {
    opts = opts || {};
    var cancelValue = Object.prototype.hasOwnProperty.call(opts, 'cancelValue') ? opts.cancelValue : null;
    var onEnter = typeof opts.onEnter === 'function' ? opts.onEnter : null;
    var focusEl = opts.focusEl || null;
    var selectOnFocus = !!opts.selectOnFocus;
    var settled = false;

    // Supersede previous dialog first, THEN capture focus restore target.
    // Capturing before dismiss would point at controls inside the dying dialog.
    if (!opts.skipDismiss) dismissActiveDialog();
    var previousFocus = global.document.activeElement;

    var close = function(value) {
      if (settled) return;
      settled = true;
      if (activeDialogSession && activeDialogSession.overlay === overlay) {
        activeDialogSession = null;
      }
      global.document.removeEventListener('keydown', onKey, true);
      removeDialogOverlay(overlay);
      unlockBodyScroll();
      if (previousFocus && typeof previousFocus.focus === 'function' && isNodeConnected(previousFocus)) {
        try { previousFocus.focus(); } catch (_) {}
      }
      if (typeof opts.resolve === 'function') opts.resolve(value);
    };

    var onKey = function(event) {
      if (!overlay || !overlay.parentNode || settled) return;
      // Ignore events that another dialog already handled.
      if (event.defaultPrevented) return;
      if (isImeComposing(event)) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        if (typeof event.stopImmediatePropagation === 'function') event.stopImmediatePropagation();
        else event.stopPropagation();
        close(cancelValue);
        return;
      }
      // Confirm Enter only when not typing in multiline fields.
      if (event.key === 'Enter' && onEnter) {
        var tag = event.target && event.target.tagName ? String(event.target.tagName).toLowerCase() : '';
        if (tag === 'textarea') return;
        // Let focused Cancel activate natively (do not force confirm).
        if (tag === 'button' && event.target.id && /Cancel/i.test(event.target.id)) return;
        event.preventDefault();
        if (typeof event.stopImmediatePropagation === 'function') event.stopImmediatePropagation();
        else event.stopPropagation();
        onEnter();
        return;
      }
      // Basic focus trap inside the dialog.
      if (event.key === 'Tab') {
        var list = focusableIn(overlay);
        if (!list.length) return;
        var first = list[0];
        var last = list[list.length - 1];
        var active = global.document.activeElement;
        if (event.shiftKey) {
          if (active === first || !overlay.contains(active)) {
            event.preventDefault();
            last.focus();
          }
        } else if (active === last || !overlay.contains(active)) {
          event.preventDefault();
          first.focus();
        }
      }
    };

    activeDialogSession = { overlay: overlay, close: close, cancelValue: cancelValue };
    global.document.body.appendChild(overlay);
    lockBodyScroll();
    bindModalOverlayDismiss(overlay, function() { close(cancelValue); });
    global.document.addEventListener('keydown', onKey, true);

    // Prevent wheel/touch scroll chaining to the page behind the dialog (desktop + iOS).
    var blockBackdropScroll = function(event) {
      if (event.target === overlay) event.preventDefault();
    };
    overlay.addEventListener('wheel', blockBackdropScroll, { passive: false });
    overlay.addEventListener('touchmove', blockBackdropScroll, { passive: false });

    // Clicks inside the panel must not be treated as backdrop dismiss.
    var panel = overlay.firstElementChild;
    if (panel && panel.addEventListener) {
      panel.addEventListener('click', function(event) {
        event.stopPropagation();
      });
    }

    if (focusEl) {
      try {
        focusEl.focus();
        if (selectOnFocus && typeof focusEl.select === 'function' && focusEl.value) focusEl.select();
      } catch (_) {}
    }

    return { close: close, settled: function() { return settled; } };
  }

  // Shared custom confirm (never uses window.confirm).
  // options: { title, confirmText, cancelText, danger:boolean }
  // resolves true/false
  function confirmDialog(message, options) {
    options = options || {};
    return new Promise(function(resolve) {
      if (!global.document || !global.document.body) {
        resolve(false);
        return;
      }
      // Close any prior dialog before creating DOM (avoids same-id orphans).
      dismissActiveDialog();
      var danger = options.danger === true || options.variant === 'danger';
      var overlay = createDialogOverlay('adminUiConfirmDialogOverlay');
      var titleText = dialogConfirmTitle(options);
      var confirmText = dialogOkLabel(options);
      var cancelText = dialogCancelLabel(options);
      var okClass = danger ? 'btn-danger' : 'btn-primary';
      var msgId = 'adminUiConfirmDialogMessage';
      overlay.innerHTML = '<div class="session-modal" role="dialog" aria-modal="true" aria-labelledby="adminUiConfirmDialogTitle" aria-describedby="' + msgId + '" style="' + dialogPanelStyle() + '">'
        + '<div class="item-title" id="adminUiConfirmDialogTitle" style="margin-bottom:8px'
        + (danger ? ';color:var(--danger,#e53935)' : '') + '">' + dialogEsc(titleText) + '</div>'
        + '<div class="item-meta" id="' + msgId + '" style="margin-bottom:16px;white-space:pre-wrap">' + dialogEsc(message || '') + '</div>'
        + '<div class="actions" style="display:flex;justify-content:flex-end;gap:8px;flex-wrap:wrap">'
        + '<button type="button" class="btn-ghost" id="adminUiConfirmCancelBtn">' + dialogEsc(cancelText) + '</button>'
        + '<button type="button" class="' + okClass + '" id="adminUiConfirmOkBtn">' + dialogEsc(confirmText) + '</button>'
        + '</div></div>';

      var cancel = overlay.querySelector('#adminUiConfirmCancelBtn');
      var ok = overlay.querySelector('#adminUiConfirmOkBtn');
      var session = mountDialogSession(overlay, {
        cancelValue: false,
        skipDismiss: true,
        // Match native confirm: primary action focused (Enter confirms).
        focusEl: ok,
        resolve: function(v) { resolve(!!v); },
        onEnter: function() { session.close(true); }
      });
      if (cancel) cancel.addEventListener('click', function() { session.close(false); });
      if (ok) ok.addEventListener('click', function() { session.close(true); });
    });
  }

  // Shared custom prompt (never uses window.prompt).
  // options: { title, defaultValue, placeholder, confirmText, cancelText, required, requiredText, inputType, multiline }
  // resolves trimmed string, or null when cancelled
  function promptDialog(message, options) {
    options = options || {};
    return new Promise(function(resolve) {
      if (!global.document || !global.document.body) {
        resolve(null);
        return;
      }
      dismissActiveDialog();
      var overlay = createDialogOverlay('adminUiPromptDialogOverlay');
      var titleText = dialogPromptTitle(options);
      var confirmText = dialogOkLabel(options);
      var cancelText = dialogCancelLabel(options);
      var required = !!options.required;
      var multiline = !!options.multiline;
      // Restrict type to safe allowlist (avoid attribute injection / unexpected controls).
      var allowedTypes = { text: 1, password: 1, email: 1, url: 1, search: 1, number: 1 };
      var inputType = allowedTypes[options.inputType] ? options.inputType : 'text';
      var defaultValue = options.defaultValue != null ? String(options.defaultValue) : '';
      var placeholder = options.placeholder != null ? String(options.placeholder) : '';
      var msgId = 'adminUiPromptDialogMessage';
      var inputHtml = multiline
        ? '<textarea id="adminUiPromptInput" rows="4" style="width:100%;box-sizing:border-box;resize:vertical;font-size:13px;padding:8px 10px;border-radius:8px;border:1px solid rgba(31,34,48,.12);margin-bottom:4px" placeholder="' + dialogEsc(placeholder) + '">' + dialogEsc(defaultValue) + '</textarea>'
        : '<input id="adminUiPromptInput" type="' + dialogEsc(inputType) + '" value="' + dialogEsc(defaultValue) + '" placeholder="' + dialogEsc(placeholder) + '" autocomplete="off" style="width:100%;height:36px;box-sizing:border-box;margin-bottom:4px">';

      overlay.innerHTML = '<div class="session-modal" role="dialog" aria-modal="true" aria-labelledby="adminUiPromptDialogTitle"'
        + (message ? ' aria-describedby="' + msgId + '"' : '')
        + ' style="' + dialogPanelStyle() + '">'
        + '<div class="item-title" id="adminUiPromptDialogTitle" style="margin-bottom:8px">' + dialogEsc(titleText) + '</div>'
        + (message ? '<div class="item-meta" id="' + msgId + '" style="margin-bottom:12px;white-space:pre-wrap">' + dialogEsc(message) + '</div>' : '')
        + inputHtml
        + '<div id="adminUiPromptError" role="alert" style="color:var(--danger,#e53935);font-size:12px;min-height:18px;margin-bottom:8px"></div>'
        + '<div class="actions" style="display:flex;justify-content:flex-end;gap:8px;flex-wrap:wrap">'
        + '<button type="button" class="btn-ghost" id="adminUiPromptCancelBtn">' + dialogEsc(cancelText) + '</button>'
        + '<button type="button" class="btn-primary" id="adminUiPromptOkBtn">' + dialogEsc(confirmText) + '</button>'
        + '</div></div>';

      var input = overlay.querySelector('#adminUiPromptInput');
      var errorEl = overlay.querySelector('#adminUiPromptError');
      var cancel = overlay.querySelector('#adminUiPromptCancelBtn');
      var ok = overlay.querySelector('#adminUiPromptOkBtn');
      var session = null;

      var submit = function() {
        if (!session) return;
        var val = input ? String(input.value || '') : '';
        if (required && !val.trim()) {
          if (errorEl) errorEl.textContent = dialogRequiredHint(options);
          if (input) {
            try { input.focus(); } catch (_) {}
          }
          return;
        }
        if (errorEl) errorEl.textContent = '';
        session.close(val.trim());
      };

      session = mountDialogSession(overlay, {
        cancelValue: null,
        skipDismiss: true,
        focusEl: input,
        selectOnFocus: !!defaultValue,
        resolve: resolve,
        onEnter: multiline ? null : submit
      });
      if (cancel) cancel.addEventListener('click', function() { session.close(null); });
      if (ok) ok.addEventListener('click', submit);
      if (input) {
        input.addEventListener('input', function() {
          if (errorEl && errorEl.textContent) errorEl.textContent = '';
        });
      }
    });
  }

  var NAV_COLLAPSED_GROUPS_KEY = 'hub_admin_nav_collapsed_v1';
  var SIDEBAR_COLLAPSED_KEY = 'hub_admin_sidebar_collapsed_v1';
  var DENSITY_COMPACT_KEY = 'hub_admin_density_compact_v1';

  function workspaceUiText(key) {
    var lang = 'en';
    try {
      if (typeof global.getAdminLang === 'function') lang = String(global.getAdminLang() || 'en').toLowerCase();
      else if (document.documentElement && document.documentElement.lang) lang = String(document.documentElement.lang).toLowerCase();
    } catch (_) {}
    var zh = lang.indexOf('zh') === 0;
    var mn = lang.indexOf('mn') === 0;
    var dict = {
      searchPlaceholder: zh ? '\u641c\u7d22\u83dc\u5355\u2026' : (mn ? '\u0426\u044d\u0441 \u0445\u0430\u0439\u0445...' : 'Search menu...'),
      searchEmpty: zh ? '\u672a\u627e\u5230\u5339\u914d\u7684\u529f\u80fd' : (mn ? '\u0422\u0430\u0430\u0440\u0430\u0445 \u0446\u044d\u0441 \u043e\u043b\u0434\u0441\u043e\u043d\u0433\u04af\u0439' : 'No matching menu items'),
      clearSearch: zh ? '\u6e05\u7a7a\u641c\u7d22' : 'Clear search',
      collapseSide: zh ? '\u6536\u8d77\u4fa7\u8fb9\u680f' : 'Collapse sidebar',
      expandSide: zh ? '\u5c55\u5f00\u4fa7\u8fb9\u680f' : 'Expand sidebar',
      copy: zh ? '\u590d\u5236' : (mn ? '\u0425\u0443\u0443\u043b\u0430\u0445' : 'Copy'),
      copied: zh ? '\u5df2\u590d\u5236' : (mn ? '\u0425\u0443\u0443\u043b\u0441\u0430\u043d' : 'Copied'),
      compactOn: zh ? '\u5207\u6362\u4e3a\u7d27\u51d1\u89c6\u56fe' : 'Switch to compact view',
      compactOff: zh ? '\u5207\u6362\u4e3a\u8212\u9002\u89c6\u56fe' : 'Switch to comfortable view'
    };
    return dict[key] || '';
  }

  function loadCollapsedGroups() {
    try {
      var raw = global.localStorage && global.localStorage.getItem(NAV_COLLAPSED_GROUPS_KEY);
      var parsed = raw ? JSON.parse(raw) : {};
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch (_) {
      return {};
    }
  }

  function saveCollapsedGroups(map) {
    try {
      if (global.localStorage) global.localStorage.setItem(NAV_COLLAPSED_GROUPS_KEY, JSON.stringify(map || {}));
    } catch (_) {}
  }

  function navGroupKey(group, idx) {
    if (!group) return 'group-' + idx;
    var label = group.querySelector('.nav-group-label');
    var i18nKey = label ? label.getAttribute('data-i18n') : '';
    if (i18nKey) return i18nKey;
    var firstBtn = group.querySelector('button[data-tab]');
    if (firstBtn && firstBtn.dataset && firstBtn.dataset.tab) return 'g-' + firstBtn.dataset.tab;
    return 'group-' + idx;
  }

  function installWorkspaceEnhancements() {
    if (!document || !document.body) return;
    if (document.body.dataset.hubWorkspaceEnhanced === '1') return;
    var nav = document.querySelector('.side .nav');
    if (!nav) return;
    document.body.dataset.hubWorkspaceEnhanced = '1';

    // 1. Desktop sidebar collapse toggle
    var brand = document.querySelector('.side .brand');
    var topBar = document.querySelector('.main .top');
    var collapseSvg = '<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="2" y="2.5" width="12" height="11" rx="2"/><path d="M6 2.5v11"/></svg>';
    var isNarrowViewport = function() {
      return (global.innerWidth || document.documentElement.clientWidth || 1280) <= 960;
    };
    var setDrawerOpen = function(open) {
      document.body.classList.toggle('admin-drawer-open', !!open);
    };
    var drawerBackdrop = document.querySelector('.admin-drawer-backdrop');
    if (!drawerBackdrop) {
      drawerBackdrop = document.createElement('div');
      drawerBackdrop.className = 'admin-drawer-backdrop';
      drawerBackdrop.addEventListener('click', function() { setDrawerOpen(false); });
      document.body.appendChild(drawerBackdrop);
    }
    var applySidebarState = function(collapsed) {
      document.body.classList.toggle('admin-sidebar-collapsed', !!collapsed);
      try {
        if (global.localStorage) global.localStorage.setItem(SIDEBAR_COLLAPSED_KEY, collapsed ? '1' : '0');
      } catch (_) {}
    };
    if (brand && !brand.querySelector('.admin-side-toggle')) {
      var collapseBtn = document.createElement('button');
      collapseBtn.type = 'button';
      collapseBtn.className = 'admin-side-toggle';
      collapseBtn.innerHTML = collapseSvg;
      collapseBtn.title = workspaceUiText('collapseSide');
      collapseBtn.setAttribute('aria-label', workspaceUiText('collapseSide'));
      collapseBtn.addEventListener('click', function() {
        if (isNarrowViewport()) { setDrawerOpen(false); return; }
        applySidebarState(true);
      });
      brand.appendChild(collapseBtn);
    }
    if (topBar && !topBar.querySelector('.admin-side-expand-btn')) {
      var expandBtn = document.createElement('button');
      expandBtn.type = 'button';
      expandBtn.className = 'admin-side-toggle admin-side-expand-btn';
      expandBtn.innerHTML = collapseSvg;
      expandBtn.title = workspaceUiText('expandSide');
      expandBtn.setAttribute('aria-label', workspaceUiText('expandSide'));
      expandBtn.addEventListener('click', function() {
        if (isNarrowViewport()) { setDrawerOpen(!document.body.classList.contains('admin-drawer-open')); return; }
        applySidebarState(false);
      });
      var firstChild = topBar.firstElementChild;
      if (firstChild) {
        var wrap = document.createElement('div');
        wrap.className = 'top-left';
        topBar.insertBefore(wrap, firstChild);
        wrap.appendChild(expandBtn);
        wrap.appendChild(firstChild);
      } else {
        topBar.appendChild(expandBtn);
      }
    }
    document.addEventListener('keydown', function(event) {
      if (event.key === 'Escape' && document.body.classList.contains('admin-drawer-open')) {
        setDrawerOpen(false);
      }
    });
    global.addEventListener('resize', function() {
      if (!isNarrowViewport() && document.body.classList.contains('admin-drawer-open')) {
        setDrawerOpen(false);
      }
    });
    try {
      if (global.localStorage && global.localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1') {
        document.body.classList.add('admin-sidebar-collapsed');
      }
    } catch (_) {}

    // 2. Sidebar quick search
    var searchWrap = document.createElement('div');
    searchWrap.className = 'nav-search-wrap';
    searchWrap.innerHTML = '<span class="nav-search-icon" aria-hidden="true">'
      + '<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="7" cy="7" r="4.8"/><path d="M10.8 10.8L14 14"/></svg>'
      + '</span>'
      + '<input type="search" class="nav-search-input" id="adminNavSearchInput" autocomplete="off" spellcheck="false" placeholder="' + workspaceUiText('searchPlaceholder') + '" aria-label="' + workspaceUiText('searchPlaceholder') + '">'
      + '<span class="nav-search-kbd">Ctrl+K</span>'
      + '<button type="button" class="nav-search-clear" id="adminNavSearchClear" aria-label="' + workspaceUiText('clearSearch') + '">&times;</button>';
    nav.parentNode.insertBefore(searchWrap, nav);

    var emptyHint = document.createElement('div');
    emptyHint.className = 'nav-search-empty';
    emptyHint.id = 'adminNavSearchEmpty';
    emptyHint.textContent = workspaceUiText('searchEmpty');
    nav.appendChild(emptyHint);

    var searchInput = searchWrap.querySelector('#adminNavSearchInput');
    var clearBtn = searchWrap.querySelector('#adminNavSearchClear');

    var applyNavFilter = function() {
      var q = String(searchInput ? searchInput.value : '').trim().toLowerCase();
      searchWrap.classList.toggle('has-query', !!q);
      var groups = nav.querySelectorAll('.nav-group');
      var totalMatches = 0;
      groups.forEach(function(group) {
        if (group.classList.contains('hidden')) {
          group.classList.remove('nav-group-filter-miss', 'is-force-open');
          return;
        }
        var btns = group.querySelectorAll('button[data-tab]');
        var groupMatches = 0;
        btns.forEach(function(btn) {
          if (btn.classList.contains('hidden')) {
            btn.classList.remove('nav-filter-miss');
            return;
          }
          if (!q) {
            btn.classList.remove('nav-filter-miss');
            groupMatches++;
            return;
          }
          var hay = ((btn.textContent || '') + ' ' + (btn.dataset.tab || '')).toLowerCase();
          var hit = hay.indexOf(q) !== -1;
          btn.classList.toggle('nav-filter-miss', !hit);
          if (hit) groupMatches++;
        });
        group.classList.toggle('nav-group-filter-miss', !!q && groupMatches === 0);
        group.classList.toggle('is-force-open', !!q && groupMatches > 0);
        totalMatches += groupMatches;
      });
      emptyHint.classList.toggle('is-visible', !!q && totalMatches === 0);
    };

    if (searchInput) {
      searchInput.addEventListener('input', applyNavFilter);
      searchInput.addEventListener('keydown', function(event) {
        if (event.key === 'Escape') {
          searchInput.value = '';
          applyNavFilter();
          searchInput.blur();
        } else if (event.key === 'Enter') {
          var firstMatch = null;
          var candidates = nav.querySelectorAll('button[data-tab]:not(.hidden):not(.nav-filter-miss)');
          for (var ci = 0; ci < candidates.length; ci++) {
            var candGroup = candidates[ci].closest ? candidates[ci].closest('.nav-group') : null;
            if (candGroup && (candGroup.classList.contains('hidden') || candGroup.classList.contains('nav-group-filter-miss'))) continue;
            firstMatch = candidates[ci];
            break;
          }
          if (firstMatch) {
            event.preventDefault();
            firstMatch.click();
            searchInput.value = '';
            applyNavFilter();
            searchInput.blur();
          }
        }
      });
    }
    if (clearBtn) {
      clearBtn.addEventListener('click', function() {
        if (searchInput) {
          searchInput.value = '';
          applyNavFilter();
          searchInput.focus();
        }
      });
    }

    // Global shortcut Ctrl+K / Cmd+K or / to focus sidebar search
    document.addEventListener('keydown', function(event) {
      if (!searchInput) return;
      var appView = document.getElementById('appView');
      if (appView && appView.classList.contains('hidden')) return;
      var k = String(event.key || '').toLowerCase();
      var isModK = (event.ctrlKey || event.metaKey) && k === 'k';
      var activeTag = document.activeElement ? document.activeElement.tagName : '';
      var inField = activeTag === 'INPUT' || activeTag === 'TEXTAREA' || activeTag === 'SELECT' || (document.activeElement && document.activeElement.isContentEditable);
      if (isModK || (!inField && !event.ctrlKey && !event.metaKey && !event.altKey && event.key === '/')) {
        event.preventDefault();
        if (isNarrowViewport()) {
          setDrawerOpen(true);
        } else if (document.body.classList.contains('admin-sidebar-collapsed')) {
          applySidebarState(false);
        }
        setTimeout(function() {
          searchInput.focus();
          searchInput.select();
        }, 30);
      }
    });

    // 3. Collapsible nav groups
    var collapsedMap = loadCollapsedGroups();
    var groups = nav.querySelectorAll('.nav-group');
    groups.forEach(function(group, idx) {
      var label = group.querySelector('.nav-group-label');
      if (!label) return;
      var key = navGroupKey(group, idx);
      group.dataset.navGroupKey = key;
      label.setAttribute('role', 'button');
      label.setAttribute('tabindex', '0');
      var setCollapsed = function(collapsed) {
        group.classList.toggle('is-collapsed', !!collapsed);
        label.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
      };
      var hasActive = !!group.querySelector('button[data-tab].active');
      setCollapsed(!hasActive && !!collapsedMap[key]);
      var toggle = function() {
        var next = !group.classList.contains('is-collapsed');
        setCollapsed(next);
        collapsedMap[key] = next;
        saveCollapsedGroups(collapsedMap);
      };
      label.addEventListener('click', toggle);
      label.addEventListener('keydown', function(event) {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          toggle();
        }
      });
    });

    // 4. Keep active tab's group expanded and scrolled into view
    var syncActiveGroup = function() {
      var activeBtn = nav.querySelector('button[data-tab].active');
      if (!activeBtn) return;
      var parentGroup = activeBtn.closest('.nav-group');
      if (parentGroup && parentGroup.classList.contains('is-collapsed')) {
        parentGroup.classList.remove('is-collapsed');
        var lbl = parentGroup.querySelector('.nav-group-label');
        if (lbl) lbl.setAttribute('aria-expanded', 'true');
      }
      try {
        activeBtn.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
      } catch (_) {}
    };
    nav.addEventListener('click', function(event) {
      var btn = event.target && event.target.closest ? event.target.closest('button[data-tab]') : null;
      if (btn) setTimeout(syncActiveGroup, 20);
    });
    if (typeof global.MutationObserver === 'function') {
      var navActiveSyncTimer = 0;
      var lastActiveTab = '';
      var initActiveBtn = nav.querySelector('button[data-tab].active');
      if (initActiveBtn) lastActiveTab = initActiveBtn.dataset.tab || '';
      var navActiveObs = new global.MutationObserver(function(records) {
        var changed = false;
        for (var ri = 0; ri < records.length; ri++) {
          var rec = records[ri];
          if (rec.type === 'attributes' && rec.target && rec.target.matches && rec.target.matches('button[data-tab]')) {
            changed = true;
            break;
          }
        }
        if (changed) {
          clearTimeout(navActiveSyncTimer);
          navActiveSyncTimer = setTimeout(function() {
            var curActiveBtn = nav.querySelector('button[data-tab].active');
            var curTab = curActiveBtn ? (curActiveBtn.dataset.tab || '') : '';
            if (curTab !== lastActiveTab) {
              lastActiveTab = curTab;
              syncActiveGroup();
              if (typeof syncTopCrumb === 'function') syncTopCrumb();
            }
          }, 24);
        }
      });
      navActiveObs.observe(nav, { attributes: true, attributeFilter: ['class'], subtree: true });
    }

    // Refresh localized labels when language changes
    var syncUiLabels = function() {
      if (searchInput) {
        var ph = workspaceUiText('searchPlaceholder');
        searchInput.placeholder = ph;
        searchInput.setAttribute('aria-label', ph);
      }
      if (emptyHint) emptyHint.textContent = workspaceUiText('searchEmpty');
      if (clearBtn) clearBtn.setAttribute('aria-label', workspaceUiText('clearSearch'));
      var cBtn = brand && brand.querySelector('.admin-side-toggle');
      if (cBtn) {
        cBtn.title = workspaceUiText('collapseSide');
        cBtn.setAttribute('aria-label', workspaceUiText('collapseSide'));
      }
      var eBtn = topBar && topBar.querySelector('.admin-side-expand-btn');
      if (eBtn) {
        eBtn.title = workspaceUiText('expandSide');
        eBtn.setAttribute('aria-label', workspaceUiText('expandSide'));
      }
      rebuildSectionJumpBars();
    };

    // 5. In-page section quick-jump pills for long multi-card pages
    var buildSectionJumpBar = function(sectionId) {
      var section = document.getElementById(sectionId);
      if (!section) return;
      var head = section.querySelector(':scope > .head');
      if (!head) return;
      var bar = section.querySelector(':scope > .page-section-pills');
      if (!bar) {
        bar = document.createElement('div');
        bar.className = 'page-section-pills';
        bar.setAttribute('role', 'navigation');
        head.insertAdjacentElement('afterend', bar);
      }
      bar.innerHTML = '';
      var cards = section.querySelectorAll(':scope > .item');
      var pairs = [];
      cards.forEach(function(card) {
        if (card.classList.contains('hidden') || card.hidden) return;
        var titleEl = card.querySelector('.item-title');
        var label = titleEl ? String(titleEl.textContent || '').trim() : '';
        if (!label) return;
        var pill = document.createElement('button');
        pill.type = 'button';
        pill.className = 'page-section-pill';
        pill.textContent = label;
        pill.addEventListener('click', function() {
          pairs.forEach(function(p) { p.pill.classList.toggle('is-active', p.pill === pill); });
          try {
            card.scrollIntoView({ behavior: 'smooth', block: 'start' });
          } catch (_) {
            card.scrollIntoView(true);
          }
          card.classList.remove('section-flash');
          void card.offsetWidth;
          card.classList.add('section-flash');
          setTimeout(function() { card.classList.remove('section-flash'); }, 1100);
        });
        bar.appendChild(pill);
        pairs.push({ card: card, pill: pill });
      });
      if (pairs.length > 0) pairs[0].pill.classList.add('is-active');
      bar._sectionPairs = pairs;
      bar.classList.toggle('hidden', pairs.length < 3);
    };

    var syncSectionScrollSpy = function() {
      ['tab-system', 'tab-virtualemployees'].forEach(function(id) {
        var sec = document.getElementById(id);
        if (!sec || !sec.classList.contains('active')) return;
        var bar = sec.querySelector(':scope > .page-section-pills');
        var pairs = bar && bar._sectionPairs;
        if (!pairs || pairs.length < 3) return;
        var activeIdx = 0;
        for (var i = 0; i < pairs.length; i++) {
          var rect = pairs[i].card.getBoundingClientRect();
          if (rect.top <= 160) activeIdx = i;
        }
        for (var j = 0; j < pairs.length; j++) {
          pairs[j].pill.classList.toggle('is-active', j === activeIdx);
        }
      });
    };
    global.addEventListener('scroll', syncSectionScrollSpy, { passive: true });

    var rebuildSectionJumpBars = function() {
      buildSectionJumpBar('tab-system');
      buildSectionJumpBar('tab-virtualemployees');
      syncSectionScrollSpy();
    };

    // 6. One-click copy buttons for key read-only endpoint mono fields
    var attachCopyBtn = function(elId) {
      var el = document.getElementById(elId);
      if (!el || !el.parentNode || el.parentNode.classList.contains('mono-copy-wrap')) return;
      var wrap = document.createElement('div');
      wrap.className = 'mono-copy-wrap';
      el.parentNode.insertBefore(wrap, el);
      wrap.appendChild(el);
      var btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'mono-copy-btn';
      btn.textContent = 'Copy';
      btn.addEventListener('click', function() {
        var val = String(el.textContent || '').trim();
        if (!val || val === '-') return;
        var done = function() {
          btn.classList.add('is-copied');
          var prev = btn.textContent;
          btn.textContent = 'OK';
          setTimeout(function() {
            btn.classList.remove('is-copied');
            btn.textContent = prev;
          }, 1200);
        };
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(val).then(done).catch(function() {});
        } else {
          try {
            var ta = document.createElement('textarea');
            ta.value = val;
            ta.style.position = 'fixed';
            ta.style.opacity = '0';
            document.body.appendChild(ta);
            ta.select();
            document.execCommand('copy');
            document.body.removeChild(ta);
            done();
          } catch (_) {}
        }
      });
      wrap.appendChild(btn);
    };
    ['centerAdvertisedURL', 'llmProvidersAPIBaseURL', 'llmProvidersExposeURL', 'llmProvidersModelsURL'].forEach(attachCopyBtn);

    // 7. Consistent Enter-to-search bindings across filter inputs
    var bindEnterClick = function(inputId, btnId) {
      var inp = document.getElementById(inputId);
      if (!inp || inp.dataset.enterBound === '1') return;
      inp.dataset.enterBound = '1';
      inp.addEventListener('keydown', function(event) {
        if (event.key !== 'Enter') return;
        var btn = document.getElementById(btnId);
        if (btn && !btn.disabled) {
          event.preventDefault();
          btn.click();
        }
      });
    };
    bindEnterClick('machineEmailSearch', 'machineEmailSearchButton');
    bindEnterClick('userReferralSearch', 'userReferralSearchBtn');
    var bindEnterFn = function(inputId, fnName) {
      var inp = document.getElementById(inputId);
      if (!inp || inp.dataset.enterBound === '1') return;
      inp.dataset.enterBound = '1';
      inp.addEventListener('keydown', function(event) {
        if (event.key !== 'Enter') return;
        if (typeof global[fnName] === 'function') {
          event.preventDefault();
          global[fnName]();
        }
      });
    };
    bindEnterFn('failureLogsKeyword', 'searchFailureLogs');
    bindEnterFn('knowledgeUserFilter', 'searchKnowledgeShares');
    bindEnterFn('knowledgeKeywordFilter', 'searchKnowledgeShares');

    // 8. Subtle floating back-to-top button
    if (!document.getElementById('adminBackToTopBtn')) {
      var topBtn = document.createElement('button');
      topBtn.id = 'adminBackToTopBtn';
      topBtn.type = 'button';
      topBtn.className = 'admin-back-to-top';
      topBtn.setAttribute('aria-label', 'Back to top');
      topBtn.innerHTML = '<svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 13V3"/><path d="M3.5 7.5L8 3l4.5 4.5"/></svg>';
      topBtn.addEventListener('click', function() {
        try { global.scrollTo({ top: 0, behavior: 'smooth' }); } catch (_) { global.scrollTo(0, 0); }
      });
      document.body.appendChild(topBtn);
      global.addEventListener('scroll', function() {
        topBtn.classList.toggle('is-visible', (global.scrollY || document.documentElement.scrollTop || 0) > 420);
      }, { passive: true });
    }

    // 9. Universal password visibility eye toggles
    var eyeShowSvg = '<svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1.5 8s2.5-4.2 6.5-4.2S14.5 8 14.5 8s-2.5 4.2-6.5 4.2S1.5 8 1.5 8z"/><circle cx="8" cy="8" r="2"/></svg>';
    var eyeHideSvg = '<svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.2 2.2l11.6 11.6"/><path d="M6.5 6.6A2 2 0 0 0 9.4 9.5"/><path d="M4.1 4.8C2.5 6 1.5 8 1.5 8s2.5 4.2 6.5 4.2c1.2 0 2.3-.3 3.2-.8"/><path d="M11.9 11.2C13.5 10 14.5 8 14.5 8s-2.5-4.2-6.5-4.2c-.5 0-1 .1-1.5.2"/></svg>';
    var enhancePasswordFields = function(root) {
      var scope = root || document;
      scope.querySelectorAll('input[type="password"]').forEach(function(inp) {
        if (!inp || inp.dataset.pwEnhanced === '1') return;
        if (inp.closest && inp.closest('.pw-field-wrap')) return;
        if (!inp.parentNode) return;
        inp.dataset.pwEnhanced = '1';
        var wrap = document.createElement('div');
        wrap.className = 'pw-field-wrap';
        inp.parentNode.insertBefore(wrap, inp);
        wrap.appendChild(inp);
        var toggle = document.createElement('button');
        toggle.type = 'button';
        toggle.className = 'pw-toggle-btn';
        toggle.setAttribute('aria-label', 'Show password');
        toggle.setAttribute('aria-pressed', 'false');
        toggle.innerHTML = eyeShowSvg;
        toggle.addEventListener('click', function() {
          var revealing = inp.type === 'password';
          inp.type = revealing ? 'text' : 'password';
          toggle.setAttribute('aria-pressed', revealing ? 'true' : 'false');
          toggle.setAttribute('aria-label', revealing ? 'Hide password' : 'Show password');
          toggle.innerHTML = revealing ? eyeHideSvg : eyeShowSvg;
        });
        wrap.appendChild(toggle);
      });
    };
    enhancePasswordFields(document);
    var pwObserverTimer = null;
    if (typeof MutationObserver === 'function') {
      var pwObserver = new MutationObserver(function() {
        if (pwObserverTimer) return;
        pwObserverTimer = setTimeout(function() {
          pwObserverTimer = null;
          enhancePasswordFields(document);
        }, 120);
      });
      pwObserver.observe(document.body, { childList: true, subtree: true });
    }

    // 10. Topbar active group/page breadcrumb pill & Console copy button
    var topCrumb = document.getElementById('adminTopCrumb');
    if (!topCrumb && topBar) {
      topCrumb = document.createElement('div');
      topCrumb.id = 'adminTopCrumb';
      topCrumb.className = 'admin-top-crumb';
      topCrumb.setAttribute('aria-live', 'polite');
      var topLeft = topBar.querySelector('.top-left');
      if (topLeft) {
        topLeft.appendChild(topCrumb);
      } else {
        topBar.insertBefore(topCrumb, topBar.firstChild);
      }
    }
    var syncTopCrumb = function() {
      if (!topCrumb) return;
      var activeBtn = nav.querySelector('button[data-tab].active');
      if (!activeBtn) {
        topCrumb.style.display = 'none';
        return;
      }
      var grp = activeBtn.closest ? activeBtn.closest('.nav-group') : null;
      var grpLabelEl = grp ? grp.querySelector('.nav-group-label') : null;
      var grpText = grpLabelEl ? String(grpLabelEl.textContent || '').trim() : '';
      var titleEl = activeBtn.querySelector('.nav-copy > span') || activeBtn.querySelector('span:not(.nav-icon)');
      var tabText = String((titleEl ? titleEl.textContent : activeBtn.textContent) || '').trim();
      if (!tabText) {
        topCrumb.style.display = 'none';
        return;
      }
      topCrumb.style.display = '';
      topCrumb.textContent = '';
      if (grpText) {
        var gSpan = document.createElement('span');
        gSpan.textContent = grpText;
        var sep = document.createElement('span');
        sep.className = 'crumb-sep';
        sep.textContent = '/';
        topCrumb.appendChild(gSpan);
        topCrumb.appendChild(sep);
      }
      var leaf = document.createElement('span');
      leaf.className = 'crumb-leaf';
      leaf.textContent = tabText;
      topCrumb.appendChild(leaf);
    };

    var consolePanel = document.getElementById('tab-console');
    var consoleOut = document.getElementById('output');
    if (consolePanel && consoleOut && !document.getElementById('consoleCopyBtn')) {
      var cHead = consolePanel.querySelector('.head');
      var clearBtnEl = cHead ? cHead.querySelector('button') : null;
      if (cHead && clearBtnEl) {
        var actionsWrap = document.createElement('div');
        actionsWrap.className = 'console-head-actions';
        var copyConsoleBtn = document.createElement('button');
        copyConsoleBtn.type = 'button';
        copyConsoleBtn.id = 'consoleCopyBtn';
        copyConsoleBtn.className = 'btn-ghost';
        copyConsoleBtn.style.height = '34px';
        copyConsoleBtn.style.padding = '0 12px';
        copyConsoleBtn.style.fontSize = '12px';
        copyConsoleBtn.textContent = workspaceUiText('copy');
        copyConsoleBtn.addEventListener('click', function() {
          var txt = String(consoleOut.textContent || '').trim();
          if (!txt) return;
          var done = function() {
            copyConsoleBtn.textContent = workspaceUiText('copied');
            setTimeout(function() { copyConsoleBtn.textContent = workspaceUiText('copy'); }, 1500);
          };
          if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(txt).then(done).catch(done);
          } else {
            done();
          }
        });
        cHead.insertBefore(actionsWrap, clearBtnEl);
        actionsWrap.appendChild(copyConsoleBtn);
        actionsWrap.appendChild(clearBtnEl);
      }
    }

    bindEnterFn('marketplaceSearchQuery', 'searchMarketplaceExternal');
    bindEnterFn('machineEmailSearch', 'searchMachinesByEmail');

    // 11. Topbar compact density toggle & clickable KPI strip shortcuts
    var topbarActions = document.querySelector('.main .top .topbar');
    var densityBtn = document.getElementById('adminDensityBtn');
    var applyDensity = function(compact) {
      document.body.classList.toggle('admin-compact', !!compact);
      if (densityBtn) {
        densityBtn.setAttribute('aria-pressed', compact ? 'true' : 'false');
        var label = workspaceUiText(compact ? 'compactOff' : 'compactOn');
        densityBtn.title = label;
        densityBtn.setAttribute('aria-label', label);
      }
      try { if (global.localStorage) global.localStorage.setItem(DENSITY_COMPACT_KEY, compact ? '1' : '0'); } catch (_) {}
    };
    if (topbarActions && !densityBtn) {
      densityBtn = document.createElement('button');
      densityBtn.type = 'button';
      densityBtn.id = 'adminDensityBtn';
      densityBtn.className = 'admin-density-btn';
      densityBtn.innerHTML = '<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true"><path d="M2.5 4h11"/><path d="M2.5 8h11"/><path d="M2.5 12h11"/></svg>';
      densityBtn.addEventListener('click', function() {
        applyDensity(!document.body.classList.contains('admin-compact'));
      });
      var langSwitch = topbarActions.querySelector('.lang-switch');
      if (langSwitch && langSwitch.nextSibling) {
        topbarActions.insertBefore(densityBtn, langSwitch.nextSibling);
      } else {
        topbarActions.insertBefore(densityBtn, topbarActions.firstChild);
      }
    }
    var quickSearchBtn = document.getElementById('adminQuickSearchBtn');
    if (topbarActions && !quickSearchBtn) {
      quickSearchBtn = document.createElement('button');
      quickSearchBtn.type = 'button';
      quickSearchBtn.id = 'adminQuickSearchBtn';
      quickSearchBtn.className = 'admin-quick-search-btn';
      quickSearchBtn.innerHTML = '<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="7" cy="7" r="4.8"/><path d="M10.8 10.8L14 14"/></svg><kbd>Ctrl+K</kbd>';
      quickSearchBtn.title = workspaceUiText('searchPlaceholder');
      quickSearchBtn.setAttribute('aria-label', workspaceUiText('searchPlaceholder'));
      quickSearchBtn.addEventListener('click', function() {
        if (isNarrowViewport()) {
          setDrawerOpen(true);
        } else if (document.body.classList.contains('admin-sidebar-collapsed')) {
          applySidebarState(false);
        }
        setTimeout(function() {
          if (searchInput) {
            searchInput.focus();
            searchInput.select();
          }
        }, 40);
      });
      topbarActions.insertBefore(quickSearchBtn, topbarActions.firstChild);
    }
    try {
      applyDensity(global.localStorage && global.localStorage.getItem(DENSITY_COMPACT_KEY) === '1');
    } catch (_) { applyDensity(false); }

    var kpiTargets = [
      { heroId: 'centerStatusHero', tab: 'center' },
      { heroId: 'machineCountHero', tab: 'machines' },
      { heroId: 'blockedCountHero', tab: 'governance' },
      { heroId: 'inviteCountHero', tab: 'governance' },
      { heroId: 'digitalEmployeeHero', tab: 'virtualemployees' }
    ];
    kpiTargets.forEach(function(item) {
      var heroEl = document.getElementById(item.heroId);
      var card = heroEl && heroEl.closest ? heroEl.closest('.metric') : null;
      if (!card || card.dataset.kpiBound === '1') return;
      card.dataset.kpiBound = '1';
      card.classList.add('is-clickable');
      card.setAttribute('role', 'button');
      card.setAttribute('tabindex', '0');
      var jump = function() {
        var targetBtn = nav.querySelector('button[data-tab="' + item.tab + '"]:not(.hidden)');
        if (targetBtn) targetBtn.click();
      };
      card.addEventListener('click', jump);
      card.addEventListener('keydown', function(event) {
        if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); jump(); }
      });
    });

    nav.addEventListener('click', function(event) {
      var btn = event.target && event.target.closest ? event.target.closest('button[data-tab]') : null;
      if (btn) {
        if (isNarrowViewport()) setDrawerOpen(false);
        if ((global.scrollY || document.documentElement.scrollTop || 0) > 120) {
          global.scrollTo(0, 0);
        }
        setTimeout(function() {
          rebuildSectionJumpBars();
          syncTopCrumb();
        }, 80);
      }
    });
    document.querySelectorAll('.lang-btn, .lang-switch button').forEach(function(btn) {
      btn.addEventListener('click', function() {
        setTimeout(function() {
          syncUiLabels();
          syncTopCrumb();
          var cCopy = document.getElementById('consoleCopyBtn');
          if (cCopy) cCopy.textContent = workspaceUiText('copy');
          applyDensity(document.body.classList.contains('admin-compact'));
        }, 60);
      });
    });
    // 12. Global Escape key closes the topmost open modal cleanly
    document.addEventListener('keydown', function(event) {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      var openDialogs = document.querySelectorAll('dialog[open]');
      if (openDialogs.length) {
        var topDlg = openDialogs[openDialogs.length - 1];
        if (typeof topDlg.close === 'function') topDlg.close();
        return;
      }
      var overlays = document.querySelectorAll('.session-modal-overlay, .modal-overlay');
      for (var i = overlays.length - 1; i >= 0; i--) {
        var ov = overlays[i];
        if (!ov || ov.classList.contains('hidden') || ov.hidden) continue;
        var st = global.getComputedStyle ? global.getComputedStyle(ov) : null;
        if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
        var closeBtn = ov.querySelector('.session-modal-close, .modal-close, button[data-close], button[aria-label="Close"]');
        if (closeBtn) {
          closeBtn.click();
        } else {
          ov.click();
        }
        event.preventDefault();
        return;
      }
    });
    setTimeout(function() {
      syncUiLabels();
      syncActiveGroup();
      enhancePasswordFields(document);
      syncTopCrumb();
    }, 180);
    setTimeout(rebuildSectionJumpBars, 650);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', installWorkspaceEnhancements);
  } else {
    installWorkspaceEnhancements();
  }

  global.AdminUI = {
    hint: hint,
    meta: meta,
    badge: badge,
    actionButton: actionButton,
    simpleCard: simpleCard,
    renderList: renderList,
    enhanceButtonTypes: enhanceButtonTypes,
    enhanceLanguageSwitchStates: enhanceLanguageSwitchStates,
    enhanceAdminNavigation: enhanceAdminNavigation,
    bindAdminNavigationKeyboard: bindAdminNavigationKeyboard,
    installButtonTypeNormalizer: installButtonTypeNormalizer,
    installWorkspaceEnhancements: installWorkspaceEnhancements,
    rememberBackdropPointer: rememberBackdropPointer,
    dismissBackdropClick: dismissBackdropClick,
    bindModalOverlayDismiss: bindModalOverlayDismiss,
    installModalBackdropGuard: installModalBackdropGuard,
    confirmDialog: confirmDialog,
    promptDialog: promptDialog,
    dismissActiveDialog: dismissActiveDialog,
    isDialogOpen: isDialogOpen,
    dialogZIndex: DIALOG_Z_INDEX
  };
})(window);
