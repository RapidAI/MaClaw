/*
 * Tenant tool policy admin module.
 * ASCII only.
 */
(function(global) {
  var ICONS = {
    'mcp-server': '<rect x="3" y="4" width="18" height="6" rx="1.5"></rect><path d="M7 7h.01M12 7h5M8 14h8M10 14v4M14 14v4"></path>',
    'desktop-env': '<rect x="3" y="4" width="18" height="12" rx="1.5"></rect><path d="M8 20h8M12 16v4"></path>',
    'remote-control': '<rect x="2" y="4" width="14" height="10" rx="1.5"></rect><rect x="8" y="10" width="14" height="10" rx="1.5"></rect>',
    'hub-deploy': '<rect x="3" y="4" width="18" height="6" rx="1.5"></rect><rect x="3" y="14" width="18" height="6" rx="1.5"></rect><path d="M7 7h.01M7 17h.01"></path>',
    'virtual-repository': '<path d="M3 6.5h7l2 2h9v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"></path><path d="M8 13h8M12 10v6"></path>',
    'github-repo-maint': '<path d="M9 19c-4 1-4-2-6-2m12 4v-3.5c0-1 .1-1.4-.5-2 2.8-.3 5.5-1.4 5.5-6a4.6 4.6 0 0 0-1.3-3.2 4.2 4.2 0 0 0-.1-3.2s-1.1-.3-3.5 1.3a12.3 12.3 0 0 0-6.2 0C6.5 2.8 5.4 3.1 5.4 3.1a4.2 4.2 0 0 0-.1 3.2A4.6 4.6 0 0 0 4 9.5c0 4.6 2.7 5.7 5.5 6-.6.6-.6 1.2-.5 2V21"></path>',
    survey: '<rect x="8" y="2" width="8" height="4" rx="1"></rect><path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2M9 11h6M9 15h4"></path>',
    meeting: '<rect x="9" y="2" width="6" height="12" rx="3"></rect><path d="M5 10v1a7 7 0 0 0 14 0v-1M12 18v4M8 22h8"></path>',
    vscode: '<path d="m8 7-5 5 5 5M16 7l5 5-5 5"></path>',
    'browser-extension': '<path d="M8 4h8a2 2 0 0 1 2 2v3"></path><rect x="3" y="8" width="12" height="10" rx="2"></rect><path d="M7 13h4"></path>',
    'vscode-ext': '<path d="m8 7-5 5 5 5M16 7l5 5-5 5M13 5l-2 14"></path>',
    'bot-node': '<circle cx="6" cy="12" r="2.2"></circle><circle cx="18" cy="7" r="2.2"></circle><circle cx="18" cy="17" r="2.2"></circle><path d="M8.2 11.2 15.8 8M8.2 12.8 15.8 16"></path>'
  };

  var TOOL_CATALOG = [
    {
      key: 'mcp-server',
      manageable: true,
      zh: 'MCP\u670d\u52a1\u5668',
      en: 'MCP Server',
      descZh: '\u8ba9 Cursor\u3001Claude\u3001Codex \u5728\u8fd9\u53f0\u7535\u8111\u4e0a\u521b\u5efa\u4efb\u52a1\u5e76\u53d6\u56de\u7ed3\u679c',
      descEn: 'Let Cursor, Claude, and Codex create tasks on this computer and retrieve results'
    },
    {
      key: 'desktop-env',
      manageable: true,
      zh: '\u684c\u9762\u73af\u5883\u670d\u52a1',
      en: 'Desktop Environment',
      descZh: '\u628a\u8fd9\u53f0\u7535\u8111\u6ce8\u518c\u5230 Hub\uff0c\u8ba9 Bot \u5728\u7535\u8111\u533a\u770b\u5230\u753b\u9762\u5e76\u63a5\u7ba1\u952e\u9f20',
      descEn: 'Register this computer to Hub so Bot can view the screen and control keyboard/mouse'
    },
    {
      key: 'remote-control',
      manageable: true,
      zh: '\u8fdc\u7a0b\u63a7\u5236',
      en: 'Remote Control',
      descZh: '\u6dfb\u52a0\u5bf9\u7aef username\uff0c\u5bf9\u65b9\u901a\u8fc7\u901a\u77e5\u786e\u8ba4\u540e\u53ef\u8fdc\u7a0b\u63a7\u5236',
      descEn: 'Add peer username for remote control after confirmation'
    },
    {
      key: 'hub-deploy',
      manageable: true,
      zh: 'HUB\u90e8\u7f72\u5de5\u5177',
      en: 'Deploy Hub',
      descZh: '\u586b\u5199 IP\u3001SSH \u8d26\u53f7\u540e\uff0c\u4ece\u6e90\u7801\u5b89\u88c5 Hub \u5e76\u5411 Hub Center \u6ce8\u518c',
      descEn: 'Install Hub from source over SSH and register with Hub Center'
    },
    {
      key: 'bot-node',
      manageable: true,
      zh: 'MBot\u53caMaClawSrv\u5b89\u88c5',
      en: 'MBot and MaClawSrv Install',
      descZh: '\u5b89\u88c5 desktopd \u4e0e MBot \u8282\u70b9\uff0c\u53ef\u9009 MaClawSrv \u5e76\u6ce8\u518c',
      descEn: 'Install desktopd and MBot node with optional MaClawSrv registration'
    },
    {
      key: 'vscode',
      manageable: false,
      zh: '\u542f\u52a8 VS Code',
      en: 'Launch VS Code',
      descZh: '\u81ea\u52a8\u5f00\u542f Gateway\u3001\u914d\u7f6e ACP Bridge\uff0c\u5728 VS Code \u4e2d\u8c03\u7528',
      descEn: 'Start Gateway and configure ACP Bridge for VS Code'
    },
    {
      key: 'vscode-ext',
      manageable: false,
      zh: '\u542f\u52a8 VS Code\uff08\u6269\u5c55\uff09',
      en: 'Launch VS Code (Extension)',
      descZh: '\u5b89\u88c5 MaClaw \u4e00\u65b9\u6269\u5c55\uff0c\u804a\u5929\u56fa\u5b9a\u5728 VS Code \u5e95\u90e8\u9762\u677f',
      descEn: 'Install the MaClaw extension with chat docked in the VS Code bottom panel'
    },
    {
      key: 'virtual-repository',
      manageable: false,
      zh: '\u865a\u62df\u4ed3\u5e93',
      en: 'Virtual Repository',
      descZh: '\u5c06 Git\u3001SVN \u4e0e\u7f16\u8bd1\u8f93\u51fa\u7b49\u672c\u5730\u76ee\u5f55\u7ec4\u7ec7\u6210\u4e00\u68f5\u53ef\u79fb\u690d\u7684\u865a\u62df\u76ee\u5f55\u6811',
      descEn: 'Organize local Git, SVN, and build outputs into a portable virtual directory tree'
    },
    {
      key: 'github-repo-maint',
      manageable: false,
      zh: 'GitHub \u4ed3\u5e93\u81ea\u52a8\u7ef4\u62a4',
      en: 'GitHub Repository Maintenance',
      descZh: '\u4ed3\u5e93\u51fa\u73b0\u8bae\u9898\u3001\u62c9\u53d6\u8bf7\u6c42\u3001\u63a8\u9001\u6216\u68c0\u67e5\u5931\u8d25\u65f6\u5728\u672c\u5730\u81ea\u52a8\u5904\u7406',
      descEn: 'Automatically handle repository issues, pull requests, and failed checks locally'
    },
    {
      key: 'survey',
      manageable: false,
      zh: '\u8c03\u67e5\u95ee\u5377',
      en: 'Surveys',
      descZh: '\u521b\u5efa\u95ee\u5377\u3001\u7ed1\u5b9a\u7fa4\u3001\u67e5\u770b\u7ed3\u679c\u5e76\u5bfc\u51fa Excel',
      descEn: 'Create surveys, bind groups, inspect responses, and export Excel'
    },
    {
      key: 'meeting',
      manageable: false,
      zh: '\u4f1a\u8bae\u8bb0\u5f55',
      en: 'Meeting Notes',
      descZh: '\u6253\u5f00\u65b0\u7684 Agent \u4f1a\u8bdd\u5e76\u5f00\u59cb\u5f55\u5236\u4f1a\u8bae',
      descEn: 'Open a new agent session and start meeting recording'
    },
    {
      key: 'browser-extension',
      manageable: false,
      zh: '\u6d4f\u89c8\u5668\u63d2\u4ef6',
      en: 'Browser Extension',
      descZh: '\u4ece Chrome\u3001Edge \u6216 Safari \u628a\u8bba\u6587\u4e0b\u8f7d\u5230\u4f34\u8bfb',
      descEn: 'Download papers from Chrome, Edge, or Safari to Companion'
    }
  ];

  var I18N = {
    zh: {
      title: '\u5de5\u5177\u7ba1\u7406',
      subtitle: '\u7edf\u4e00\u7ba1\u7406 MaClaw \u7528\u6237\u7aef\u300c\u4e13\u4e1a\u529f\u80fd \u2192 \u5de5\u5177\u300d\u4e2d\u7684\u53ef\u89c1\u5de5\u5177\uff0c\u9ed8\u8ba4\u5168\u90e8\u542f\u7528\u3002',
      hint: '\u88ab\u7981\u7528\u7684\u5de5\u5177\u5c06\u4e0d\u518d\u663e\u793a\u5728\u7528\u6237\u7aef\u5de5\u5177\u754c\u9762\u4e2d\uff1b\u5185\u7f6e\u5fc5\u663e\u5de5\u5177\u59cb\u7ec8\u542f\u7528\uff0c\u4ec5\u5c55\u793a\u4e0d\u63d0\u4f9b\u5f00\u5173\u3002',
      reload: '\u5237\u65b0',
      enableAll: '\u5168\u90e8\u542f\u7528',
      sectionManageable: '\u53ef\u63a7\u5de5\u5177',
      sectionManageableDesc: '\u7ba1\u7406\u5458\u53ef\u6309\u9700\u542f\u7528\u6216\u7981\u7528\uff0c\u53d8\u66f4\u5373\u65f6\u4fdd\u5b58\u5e76\u540c\u6b65\u81f3\u672c\u79df\u6237\u7528\u6237\u7aef\u3002',
      sectionBuiltin: '\u5185\u7f6e\u5fc5\u663e\u5de5\u5177',
      sectionBuiltinDesc: '\u4ee5\u4e0b\u5de5\u5177\u4e0d\u53d7\u7b56\u7565\u9650\u5236\uff0c\u5728\u7528\u6237\u7aef\u59cb\u7ec8\u53ef\u89c1\u3002',
      metricTotal: '\u5de5\u5177\u603b\u6570',
      metricEnabled: '\u5df2\u542f\u7528\uff08\u53ef\u63a7\uff09',
      metricDisabled: '\u5df2\u7981\u7528',
      metricBuiltin: '\u59cb\u7ec8\u542f\u7528',
      enabled: '\u5df2\u542f\u7528',
      disabled: '\u5df2\u7981\u7528',
      alwaysEnabled: '\u59cb\u7ec8\u542f\u7528',
      loading: '\u52a0\u8f7d\u4e2d...',
      saved: '\u5de5\u5177\u72b6\u6001\u5df2\u66f4\u65b0\u3002',
      allEnabled: '\u5df2\u5168\u90e8\u542f\u7528\u53ef\u63a7\u5de5\u5177\u3002',
      loadFailed: '\u52a0\u8f7d\u5de5\u5177\u7b56\u7565\u5931\u8d25: {error}',
      saveFailed: '\u4fdd\u5b58\u5de5\u5177\u7b56\u7565\u5931\u8d25: {error}',
      updatedAt: '\u66f4\u65b0\u4e8e {time}'
    },
    en: {
      title: 'Tools',
      subtitle: 'Manage which tools appear in MaClaw clients (Professional Features -> Tools). All tools are enabled by default.',
      hint: 'Disabled tools are hidden from the client tools page. Built-in always-on tools are display-only with no toggle switch.',
      reload: 'Reload',
      enableAll: 'Enable all',
      sectionManageable: 'Manageable tools',
      sectionManageableDesc: 'Toggle availability on demand. Changes are saved immediately and synced to this tenant\'s clients.',
      sectionBuiltin: 'Always-enabled tools',
      sectionBuiltinDesc: 'These tools are not restricted by policy and always remain visible to users.',
      metricTotal: 'Total tools',
      metricEnabled: 'Enabled',
      metricDisabled: 'Disabled',
      metricBuiltin: 'Always on',
      enabled: 'Enabled',
      disabled: 'Disabled',
      alwaysEnabled: 'Always enabled',
      loading: 'Loading...',
      saved: 'Tool policy updated.',
      allEnabled: 'All manageable tools are now enabled.',
      loadFailed: 'Failed to load tool policies: {error}',
      saveFailed: 'Failed to save tool policy: {error}',
      updatedAt: 'Updated {time}'
    }
  };

  var policyState = Object.create(null);
  var currentTenantID = '';
  var loadSeq = 0;
  var loadError = '';
  var loading = false;
  var savingAll = false;
  var savingKeys = Object.create(null);

  function lang() {
    return global.hubAdminLang ? global.hubAdminLang() : (global.currentLang === 'zh' ? 'zh' : 'en');
  }

  function t(key, vars) {
    var pack = I18N[lang()] || I18N.en;
    var text = pack[key] || I18N.en[key] || key;
    Object.keys(vars || {}).forEach(function(name) {
      text = String(text).split('{' + name + '}').join(vars[name] == null ? '' : String(vars[name]));
    });
    return text;
  }

  function byID(id) {
    return global.document.getElementById(id);
  }

  function esc(value) {
    return String(value == null ? '' : value)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function toast(msg, kind) {
    if (typeof global.showToast === 'function') global.showToast(msg, kind || 'info');
  }

  function fmtTime(raw) {
    if (!raw) return '';
    var d = new Date(raw);
    if (isNaN(d.getTime())) return String(raw);
    return d.toLocaleString();
  }

  function toolSvg(key) {
    var path = ICONS[key] || '<rect x="4" y="4" width="16" height="16" rx="2"></rect>';
    return '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + path + '</svg>';
  }

  function ensureStyles() {
    if (byID('toolsTabStyles')) return;
    var style = global.document.createElement('style');
    style.id = 'toolsTabStyles';
    style.textContent = [
      '#tab-tools .tools-policy-metrics{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin:14px 0 20px}',
      '@media (max-width:900px){#tab-tools .tools-policy-metrics{grid-template-columns:repeat(2,minmax(0,1fr))}}',
      '#tab-tools .tools-policy-metric{padding:13px 16px;border:1px solid var(--line,#e6e9f0);border-radius:12px;background:#fff;box-shadow:0 1px 2px rgba(15,23,42,.03)}',
      '#tab-tools .tools-policy-metric-label{font-size:11px;font-weight:600;color:var(--muted,#64748b);letter-spacing:.02em}',
      '#tab-tools .tools-policy-metric-value{margin-top:6px;font-size:24px;font-weight:700;font-variant-numeric:tabular-nums;color:var(--text,#0f172a);line-height:1.1}',
      '#tab-tools .tools-policy-metric-value.is-ok{color:#15803d}',
      '#tab-tools .tools-policy-metric-value.is-danger{color:#dc2626}',
      '#tab-tools .tools-policy-metric-value.is-info{color:#2563eb}',
      '#tab-tools .tools-policy-section{margin-top:22px}',
      '#tab-tools .tools-policy-section-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px;padding-bottom:8px;border-bottom:1px solid var(--line,#e8ecf2)}',
      '#tab-tools .tools-policy-section-title{font-size:14px;font-weight:700;color:var(--text,#0f172a)}',
      '#tab-tools .tools-policy-section-desc{font-size:12px;color:var(--muted,#64748b)}',
      '#tab-tools .tools-policy-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}',
      '@media (max-width:980px){#tab-tools .tools-policy-grid{grid-template-columns:1fr}}',
      '#tab-tools .tools-policy-card{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:14px 16px;border:1px solid #e5e9f0;border-radius:12px;background:#fff;transition:border-color .16s ease,box-shadow .16s ease,background-color .16s ease}',
      '#tab-tools .tools-policy-card:hover{border-color:#cfd7e3;box-shadow:0 4px 14px rgba(15,23,42,.05)}',
      '#tab-tools .tools-policy-card.is-disabled{background:#fafbfc;border-color:#eaedf2}',
      '#tab-tools .tools-policy-card.is-disabled:hover{box-shadow:0 2px 8px rgba(15,23,42,.03)}',
      '#tab-tools .tools-policy-card.is-readonly{background:#f8fafc;border-color:#e8edf4}',
      '#tab-tools .tools-policy-card.is-readonly:hover{box-shadow:none;border-color:#dce3ee}',
      '#tab-tools .tools-policy-main{min-width:0;flex:1 1 auto;display:flex;align-items:flex-start;gap:12px}',
      '#tab-tools .tools-policy-icon{flex:0 0 38px;width:38px;height:38px;border-radius:10px;display:flex;align-items:center;justify-content:center;background:#f1f5f9;border:1px solid #e2e8f0;color:#1e293b;margin-top:1px}',
      '#tab-tools .tools-policy-card.is-disabled .tools-policy-icon{background:#f5f6f8;border-color:#eceff3;color:#94a3b8}',
      '#tab-tools .tools-policy-card.is-readonly .tools-policy-icon{background:#fff;border-color:#e2e8f0;color:#475569}',
      '#tab-tools .tools-policy-info{min-width:0;display:grid;gap:3px}',
      '#tab-tools .tools-policy-title{font-size:14px;font-weight:650;color:#0f172a;line-height:1.35}',
      '#tab-tools .tools-policy-card.is-disabled .tools-policy-title{color:#64748b}',
      '#tab-tools .tools-policy-desc{font-size:12px;color:#64748b;line-height:1.48}',
      '#tab-tools .tools-policy-card.is-disabled .tools-policy-desc{color:#94a3b8}',
      '#tab-tools .tools-policy-meta{margin-top:2px;font-size:11px;color:#94a3b8;font-family:Consolas,monospace}',
      '#tab-tools .tools-policy-ctrl{flex:0 0 auto;display:inline-flex;align-items:center;gap:10px}',
      '#tab-tools .tools-policy-ctrl .badge{font-size:11px;font-weight:600;padding:3px 9px;line-height:1.3;white-space:nowrap}',
      '#tab-tools button.tools-policy-switch{position:relative;display:inline-flex;align-items:center;justify-content:flex-start;box-sizing:border-box;width:40px;min-width:40px;height:22px;min-height:22px;padding:0;margin:0;border:0;border-radius:999px;background:#cbd5e1;cursor:pointer;box-shadow:inset 0 1px 2px rgba(15,23,42,.12);transition:background-color .18s ease,box-shadow .18s ease;transform:none}',
      '#tab-tools button.tools-policy-switch:hover,#tab-tools button.tools-policy-switch:active{transform:none}',
      '#tab-tools button.tools-policy-switch:hover:not(:disabled){background:#94a3b8}',
      '#tab-tools button.tools-policy-switch.is-on{background:#16a34a;box-shadow:inset 0 1px 2px rgba(21,128,61,.2)}',
      '#tab-tools button.tools-policy-switch.is-on:hover:not(:disabled){background:#15803d}',
      '#tab-tools button.tools-policy-switch:focus-visible{outline:none;box-shadow:0 0 0 3px rgba(22,163,74,.22)}',
      '#tab-tools button.tools-policy-switch:disabled{opacity:.55;cursor:wait}',
      '#tab-tools .tools-policy-switch-knob{position:absolute;top:3px;left:3px;width:16px;height:16px;border-radius:50%;background:#fff;box-shadow:0 1px 3px rgba(15,23,42,.22);transition:transform .18s cubic-bezier(.4,0,.2,1);transform:translateX(0);pointer-events:none}',
      '#tab-tools button.tools-policy-switch.is-on .tools-policy-switch-knob{transform:translateX(18px)}'
    ].join('\n');
    global.document.head.appendChild(style);
  }

  function applyStaticCopy() {
    var titleEl = byID('toolsTabHeading');
    var subEl = byID('toolsTabSub');
    var hintEl = byID('toolsTabHint');
    var reloadBtn = byID('toolsTabReloadBtn');
    var enableAllBtn = byID('toolsTabEnableAllBtn');
    if (titleEl) titleEl.textContent = t('title');
    if (subEl) subEl.textContent = t('subtitle');
    if (hintEl) hintEl.textContent = t('hint');
    if (reloadBtn) reloadBtn.textContent = t('reload');
    if (enableAllBtn) enableAllBtn.textContent = t('enableAll');
  }

  function renderCard(item) {
    var isZh = lang() === 'zh';
    var title = isZh ? item.zh : item.en;
    var desc = isZh ? item.descZh : item.descEn;
    var entry = policyState[item.key] || { enabled: true };
    var enabled = item.manageable ? entry.enabled !== false : true;
    var metaParts = [item.key];
    if (item.manageable && entry.updated_at) {
      metaParts.push(t('updatedAt', { time: fmtTime(entry.updated_at) }));
    }
    var cardClass = 'tools-policy-card';
    if (!item.manageable) cardClass += ' is-readonly';
    else if (!enabled) cardClass += ' is-disabled';

    var html = '<div class="' + cardClass + '" data-tool-key="' + esc(item.key) + '">';
    html += '<div class="tools-policy-main">';
    html += '<div class="tools-policy-icon">' + toolSvg(item.key) + '</div>';
    html += '<div class="tools-policy-info">';
    html += '<div class="tools-policy-title">' + esc(title) + '</div>';
    html += '<div class="tools-policy-desc">' + esc(desc) + '</div>';
    html += '<div class="tools-policy-meta">' + esc(metaParts.join(' | ')) + '</div>';
    html += '</div></div>';
    html += '<div class="tools-policy-ctrl">';
    if (item.manageable) {
      var busy = !!savingKeys[item.key] || savingAll;
      html += '<span class="badge ' + (enabled ? 'ok' : 'danger') + '">' + esc(enabled ? t('enabled') : t('disabled')) + '</span>';
      html += '<button type="button" class="tools-policy-switch' + (enabled ? ' is-on' : '') + '"'
        + ' role="switch" aria-checked="' + (enabled ? 'true' : 'false') + '"'
        + ' aria-label="' + esc(title) + '"'
        + (busy ? ' disabled' : '')
        + ' data-toggle-tool="' + esc(item.key) + '">'
        + '<span class="tools-policy-switch-knob"></span></button>';
    } else {
      html += '<span class="badge info">' + esc(t('alwaysEnabled')) + '</span>';
    }
    html += '</div></div>';
    return html;
  }

  function render() {
    ensureStyles();
    applyStaticCopy();
    var container = byID('toolsPolicyList');
    if (!container) return;
    if (loading && !Object.keys(policyState).length) {
      container.innerHTML = '<div class="hint" style="margin-top:12px">' + esc(t('loading')) + '</div>';
      return;
    }

    var errorBanner = loadError
      ? '<div class="hint" style="margin-top:12px;border-color:#f1c2c2;background:#fff5f5;color:#b84a4a" role="alert">' + esc(t('loadFailed', { error: loadError })) + '</div>'
      : '';

    var manageable = TOOL_CATALOG.filter(function(item) { return item.manageable; });
    var builtin = TOOL_CATALOG.filter(function(item) { return !item.manageable; });
    var enabledCount = 0;
    var disabledCount = 0;
    manageable.forEach(function(item) {
      var isOn = policyState[item.key] ? policyState[item.key].enabled !== false : true;
      if (isOn) enabledCount += 1;
      else disabledCount += 1;
    });

    var enableAllBtn = byID('toolsTabEnableAllBtn');
    if (enableAllBtn) {
      enableAllBtn.disabled = savingAll || loading || disabledCount === 0 || Object.keys(savingKeys).length > 0;
    }

    var html = errorBanner + '<div class="tools-policy-metrics">';
    html += '<div class="tools-policy-metric"><div class="tools-policy-metric-label">' + esc(t('metricTotal')) + '</div><div class="tools-policy-metric-value">' + TOOL_CATALOG.length + '</div></div>';
    html += '<div class="tools-policy-metric"><div class="tools-policy-metric-label">' + esc(t('metricEnabled')) + '</div><div class="tools-policy-metric-value is-ok">' + enabledCount + '</div></div>';
    html += '<div class="tools-policy-metric"><div class="tools-policy-metric-label">' + esc(t('metricDisabled')) + '</div><div class="tools-policy-metric-value' + (disabledCount > 0 ? ' is-danger' : '') + '">' + disabledCount + '</div></div>';
    html += '<div class="tools-policy-metric"><div class="tools-policy-metric-label">' + esc(t('metricBuiltin')) + '</div><div class="tools-policy-metric-value is-info">' + builtin.length + '</div></div>';
    html += '</div>';

    html += '<div class="tools-policy-section">';
    html += '<div class="tools-policy-section-head">';
    html += '<div class="tools-policy-section-title">' + esc(t('sectionManageable')) + ' (' + manageable.length + ')</div>';
    html += '<div class="tools-policy-section-desc">' + esc(t('sectionManageableDesc')) + '</div>';
    html += '</div>';
    html += '<div class="tools-policy-grid">' + manageable.map(renderCard).join('') + '</div>';
    html += '</div>';

    html += '<div class="tools-policy-section">';
    html += '<div class="tools-policy-section-head">';
    html += '<div class="tools-policy-section-title">' + esc(t('sectionBuiltin')) + ' (' + builtin.length + ')</div>';
    html += '<div class="tools-policy-section-desc">' + esc(t('sectionBuiltinDesc')) + '</div>';
    html += '</div>';
    html += '<div class="tools-policy-grid">' + builtin.map(renderCard).join('') + '</div>';
    html += '</div>';

    container.innerHTML = html;
    container.querySelectorAll('[data-toggle-tool]').forEach(function(btn) {
      btn.addEventListener('click', function() {
        var key = btn.getAttribute('data-toggle-tool');
        if (!key || savingKeys[key] || savingAll) return;
        var current = policyState[key] ? policyState[key].enabled !== false : true;
        toggleToolPolicy(key, !current);
      });
    });
  }

  function applyResponse(data, forceKey) {
    if (data && data.tenant_id && currentTenantID && data.tenant_id !== currentTenantID) {
      policyState = Object.create(null);
    }
    if (data && data.tenant_id) {
      currentTenantID = String(data.tenant_id);
    }
    var items = (data && Array.isArray(data.items)) ? data.items : [];
    items.forEach(function(row) {
      if (!row || !row.key) return;
      if (forceKey !== '*' && row.key !== forceKey && savingKeys[row.key]) {
        return;
      }
      policyState[row.key] = {
        enabled: row.enabled !== false,
        updated_by: row.updated_by || '',
        updated_at: row.updated_at || ''
      };
    });
  }

  function loadToolPolicies() {
    if (typeof global.api !== 'function') return Promise.resolve();
    var seq = ++loadSeq;
    loading = true;
    loadError = '';
    render();
    return global.api('/api/admin/tools/policy').then(function(data) {
      if (seq !== loadSeq) return;
      applyResponse(data, '');
    }).catch(function(err) {
      if (seq !== loadSeq) return;
      var msg = (err && err.message) ? err.message : String(err || 'unknown');
      loadError = msg;
      toast(t('loadFailed', { error: msg }), 'error');
    }).finally(function() {
      if (seq !== loadSeq) return;
      loading = false;
      render();
    });
  }

  function toggleToolPolicy(key, nextEnabled) {
    if (typeof global.api !== 'function') return;
    var prev = policyState[key] ? Object.assign({}, policyState[key]) : { enabled: true };
    savingKeys[key] = true;
    policyState[key] = Object.assign({}, prev, { enabled: nextEnabled });
    render();
    global.api('/api/admin/tools/policy', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ key: key, enabled: nextEnabled })
    }).then(function(data) {
      loadError = '';
      applyResponse(data, key);
      toast(t('saved'), 'success');
    }).catch(function(err) {
      policyState[key] = prev;
      var msg = (err && err.message) ? err.message : String(err || 'unknown');
      toast(t('saveFailed', { error: msg }), 'error');
    }).finally(function() {
      delete savingKeys[key];
      render();
    });
  }

  function enableAllTools() {
    if (typeof global.api !== 'function' || savingAll || Object.keys(savingKeys).length > 0) return;
    var items = TOOL_CATALOG
      .filter(function(item) {
        return item.manageable && policyState[item.key] && policyState[item.key].enabled === false;
      })
      .map(function(item) { return { key: item.key, enabled: true }; });
    if (!items.length) return;
    savingAll = true;
    render();
    global.api('/api/admin/tools/policy', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items: items })
    }).then(function(data) {
      loadError = '';
      applyResponse(data, '*');
      toast(t('allEnabled'), 'success');
    }).catch(function(err) {
      var msg = (err && err.message) ? err.message : String(err || 'unknown');
      toast(t('saveFailed', { error: msg }), 'error');
    }).finally(function() {
      savingAll = false;
      render();
    });
  }

  if (global.AdminTabRegistry) {
    global.AdminTabRegistry.registerTab({
      id: 'tools',
      title: function() { return t('title'); },
      subtitle: function() { return t('subtitle'); },
      onOpen: function() { loadToolPolicies(); }
    });
    global.AdminTabRegistry.onLanguageChange(function() {
      render();
    });
  }

  global.loadToolPolicies = loadToolPolicies;
  global.enableAllTools = enableAllTools;
  global.renderToolsTab = render;
})(window);
