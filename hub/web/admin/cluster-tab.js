/*
 * Hub Cluster Management & New-Node Onboarding tab.
 * ASCII only; Chinese strings use Unicode escapes per admin bundle rules.
 */
(function(global) {
  function zh(en, cn) {
    if (global.hubLine) return global.hubLine('CLUSTER_TAB', cn, en);
    return String(global.currentLang || 'en') === 'zh' ? cn : en;
  }
  function $id(id) { return document.getElementById(id); }
  function esc(v) {
    if (typeof global.escapeHtml === 'function') return global.escapeHtml(v == null ? '' : String(v));
    return String(v == null ? '' : v)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  function api(path, opts) { return global.api(path, opts); }
  function notify(msg, kind) {
    if (typeof global.showToast === 'function') global.showToast(msg, kind || 'info');
  }
  function confirmAction(title, msg) {
    if (global.AdminUI && typeof global.AdminUI.confirmDialog === 'function') {
      return global.AdminUI.confirmDialog({ title: title, message: msg });
    }
    return Promise.resolve(true);
  }

  var state = {
    loading: false,
    saving: false,
    configData: null,
    statusData: null,
    joinBundleText: '',
    error: ''
  };

  function T() {
    return {
      title: zh('Cluster Management', '\u96c6\u7fa4\u7ba1\u7406'),
      subtitle: zh(
        'Configure horizontal shards, vertical HA replicas, multi-domain binding, and one-click new-machine onboarding.',
        '\u914d\u7f6e\u6a2a\u5411\u5206\u7247\u3001\u7eb5\u5411\u5197\u4f59\u526f\u672c\u3001\u591a\u57df\u540d\u7ed1\u5b9a\uff0c\u4e0e\u65b0\u673a\u5668\u4e00\u952e\u52a0\u5165\u96c6\u7fa4\u3002'
      ),
      nav: zh('Cluster', '\u96c6\u7fa4\u7ba1\u7406'),
      navDesc: zh('HA & new-node join', '\u9ad8\u53ef\u7528\u4e0e\u65b0\u8282\u70b9\u5165\u7fa4'),
      refresh: zh('Refresh', '\u5237\u65b0'),
      loading: zh('Loading cluster state...', '\u6b63\u5728\u52a0\u8f7d\u96c6\u7fa4\u72b6\u6001...'),
      loadFailed: zh('Failed to load cluster info', '\u52a0\u8f7d\u96c6\u7fa4\u4fe1\u606f\u5931\u8d25'),
      statusLabel: zh('Runtime State', '\u8fd0\u884c\u72b6\u6001'),
      roleShardLabel: zh('Node / Role / Shard', '\u8282\u70b9 / \u89d2\u8272 / \u5206\u7247'),
      routableLabel: zh('Routable / Score', '\u53ef\u8def\u7531 / \u8bc4\u5206'),
      membersLabel: zh('Cluster Members', '\u96c6\u7fa4\u6210\u5458\u6570'),
      leasesLabel: zh('Held Quorum Leases', '\u6301\u6709\u79df\u7ea6\u6570'),
      restartPendingBanner: zh(
        'Saved cluster configuration differs from running process. Restart Hub to apply.',
        '\u5df2\u4fdd\u5b58\u7684\u96c6\u7fa4\u914d\u7f6e\u5c1a\u672a\u751f\u6548\uff0c\u8bf7\u91cd\u542f Hub \u8fdb\u7a0b\u540e\u751f\u6548\u3002'
      ),
      onboardTitle: zh('Quick New-Machine Onboarding', '\u65b0\u673a\u5668\u5feb\u901f\u5165\u7fa4'),
      onboardDesc: zh(
        'Export a Join Bundle from an existing node, or paste one on a brand-new Hub to auto-fill all shared cluster settings.',
        '\u5728\u5df2\u6709\u96c6\u7fa4\u8282\u70b9\u751f\u6210\u201c\u52a0\u5165\u51ed\u8bc1\u201d\uff0c\u5230\u65b0\u673a\u5668\u540e\u53f0\u7c98\u8d34\u5373\u53ef\u4e00\u952e\u586b\u5145\u5171\u4eab\u914d\u7f6e\u5e76\u52a0\u5165\u96c6\u7fa4\u3002'
      ),
      exportBundleBtn: zh('Generate Join Bundle', '\u751f\u6210\u65b0\u673a\u5668\u52a0\u5165\u51ed\u8bc1'),
      copyBundleBtn: zh('Copy Bundle', '\u590d\u5236\u51ed\u8bc1'),
      bundleCopied: zh('Join bundle copied to clipboard', '\u52a0\u5165\u51ed\u8bc1\u5df2\u590d\u5236\u5230\u526a\u8d34\u677f'),
      pasteBundleLabel: zh('Join Existing Cluster (Paste Join Bundle JSON)', '\u65b0\u673a\u5668\u52a0\u5165\u5df2\u6709\u96c6\u7fa4\uff08\u7c98\u8d34\u52a0\u5165\u51ed\u8bc1 JSON\uff09'),
      pasteBundlePlaceholder: '{"version":1,"cluster_id":"...","cluster_secret":"...","seed_urls":["https://hub1.example.com"]}',
      applyBundleBtn: zh('Parse & Auto-Fill Form', '\u4e00\u952e\u89e3\u6790\u5e76\u586b\u5145\u8868\u5355'),
      bundleApplied: zh('Join bundle applied. Verify Node ID & URLs below, then Save & Restart.', '\u5df2\u81ea\u52a8\u586b\u5145\u96c6\u7fa4\u53c2\u6570\u3002\u8bf7\u786e\u8ba4\u672c\u673a\u8282\u70b9 ID \u548c\u5730\u5740\u540e\u70b9\u51fb\u201c\u4fdd\u5b58\u5e76\u91cd\u542f\u751f\u6548\u201d\u3002'),
      bundleInvalid: zh('Invalid join bundle JSON', '\u52a0\u5165\u51ed\u8bc1 JSON \u683c\u5f0f\u65e0\u6548'),
      liveJoinBtn: zh('Live Seed-Join Now', '\u7acb\u5373\u62c9\u53d6\u5e76\u5165\u7fa4'),
      liveJoinSeedPlaceholder: zh('Seed node URL (e.g. https://hub1.example.com)', '\u79cd\u5b50\u8282\u70b9\u5730\u5740\uff08\u5982 https://hub1.example.com\uff09'),
      liveJoinDone: zh('Seed-Join succeeded', '\u52a8\u6001\u5165\u7fa4\u6210\u529f'),
      drainBtn: zh('Graceful Drain Node', '\u4f18\u96c5\u6458\u6d41\u672c\u8282\u70b9'),
      drainConfirmTitle: zh('Confirm Graceful Drain', '\u786e\u8ba4\u4f18\u96c5\u6458\u6d41'),
      drainConfirmMsg: zh(
        'This will mark this node unroutable, release its Quorum Leases, flush pending CDC data, and disconnect WebSocket clients with close(1001) so they move to sibling nodes.',
        '\u6b64\u64cd\u4f5c\u5c06\u628a\u672c\u8282\u70b9\u6807\u8bb0\u4e3a\u4e0d\u53ef\u8def\u7531\u3001\u7acb\u5373\u91ca\u653e\u79df\u7ea6\u3001\u5237\u51fa\u5c3e\u90e8 CDC \u6570\u636e\uff0c\u5e76\u53d1\u9001 close(1001) \u5f15\u5bfc\u5ba2\u6237\u7aef\u5207\u6362\u5230\u5144\u5f1f\u8282\u70b9\u3002'
      ),
      drainDone: zh('Node drained cleanly', '\u672c\u8282\u70b9\u5df2\u5b8c\u6210\u4f18\u96c5\u6458\u6d41'),
      configTitle: zh('Cluster Configuration', '\u96c6\u7fa4\u914d\u7f6e'),
      configDesc: zh('Persisted atomically to config.yaml. Restart Hub after enabling or changing topology.', '\u539f\u5b50\u5199\u5165 config.yaml\uff0c\u542f\u7528\u6216\u4fee\u6539\u62d3\u6251\u540e\u91cd\u542f Hub \u751f\u6548\u3002'),
      enabledLabel: zh('Enable Cluster Mode', '\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f'),
      clusterIDLabel: zh('Cluster ID', '\u96c6\u7fa4 ID (cluster_id)'),
      nodeIDLabel: zh('Node ID (Unique per Machine)', '\u672c\u673a\u8282\u70b9 ID (node_id)'),
      nodeNameLabel: zh('Node Display Name', '\u8282\u70b9\u663e\u793a\u540d\u79f0'),
      shardIDLabel: zh('Shard ID (Horizontal Scaling)', '\u5206\u7247 ID (shard_id)'),
      roleLabel: zh('Node Role (Vertical Redundancy)', '\u8282\u70b9\u89d2\u8272 (role)'),
      advertiseURLLabel: zh('Internal Advertise URL (Peer Sync)', '\u8282\u70b9\u95f4\u901a\u4fe1\u5730\u5740 (advertise_url)'),
      publicURLLabel: zh('Node Public URL (Client Access)', '\u672c\u8282\u70b9\u516c\u7f51\u5730\u5740 (public_url)'),
      canonicalURLLabel: zh('Canonical Cluster Public URL', '\u96c6\u7fa4\u7edf\u4e00\u4e3b\u57df\u540d (canonical_public_url)'),
      publicDomainsLabel: zh('Cluster Public Domains (Multi-Domain, one per line)', '\u96c6\u7fa4\u591a\u57df\u540d\u5217\u8868\uff08\u6bcf\u884c\u4e00\u4e2a\uff09'),
      seedURLsLabel: zh('Seed Node URLs (Dynamic Join, one per line)', '\u79cd\u5b50\u8282\u70b9\u5730\u5740\uff08\u65b0\u673a\u5668\u5165\u7fa4\uff0c\u6bcf\u884c\u4e00\u4e2a\uff09'),
      clusterSecretLabel: zh('Cluster Shared Secret', '\u96c6\u7fa4\u5171\u4eab\u5bc6\u94a5 (cluster_secret)'),
      clusterSecretKeepHint: zh('Already configured. Leave blank to keep existing secret.', '\u5df2\u914d\u7f6e\u5bc6\u94a5\uff0c\u7559\u7a7a\u5219\u4fdd\u7559\u73b0\u6709\u5bc6\u94a5\u3002'),
      generateSecretLabel: zh('Auto-generate strong secret on save (if empty)', '\u4fdd\u5b58\u65f6\u82e5\u4e3a\u7a7a\u5219\u81ea\u52a8\u751f\u6210 256-bit \u5bc6\u94a5'),
      witnessURLLabel: zh('2-Node Witness URL (Optional HubCenter Witness)', '\u53cc\u8282\u70b9\u88c1\u51b3 Witness URL\uff08\u53ef\u9009\uff09'),
      witnessTokenLabel: zh('Witness Auth Token (Hub Secret, optional)', 'Witness \u9274\u6743\u4ee4\u724c\uff08Hub Secret\uff0c\u53ef\u9009\uff09'),
      maxConnsLabel: zh('Max Connections', '\u6700\u5927\u8fde\u63a5\u6570'),
      saveBtn: zh('Save Configuration', '\u4fdd\u5b58\u914d\u7f6e'),
      saveRestartBtn: zh('Save & Restart Hub', '\u4fdd\u5b58\u5e76\u91cd\u542f\u751f\u6548'),
      saveRestartConfirmTitle: zh('Save & Restart Hub?', '\u4fdd\u5b58\u5e76\u91cd\u542f Hub\uff1f'),
      saveRestartConfirmMsg: zh(
        'Hub will save config.yaml and restart immediately to apply cluster settings. On Windows, restart manually if the process exits.',
        'Hub \u5c06\u5199\u5165 config.yaml \u5e76\u7acb\u5373\u91cd\u542f\u4ee5\u5e94\u7528\u96c6\u7fa4\u914d\u7f6e\uff08Windows \u73af\u5883\u9000\u51fa\u540e\u8bf7\u7531\u5b88\u62a4\u8fdb\u7a0b\u6216\u624b\u52a8\u62c9\u8d77\uff09\u3002'
      ),
      savedOk: zh('Cluster configuration saved', '\u96c6\u7fa4\u914d\u7f6e\u5df2\u4fdd\u5b58'),
      restartingOk: zh('Saved! Hub is restarting...', '\u5df2\u4fdd\u5b58\uff0cHub \u6b63\u5728\u91cd\u542f...'),
      nodesTitle: zh('Live Cluster Nodes', '\u96c6\u7fa4\u8282\u70b9\u5217\u8868'),
      noNodes: zh('No cluster nodes discovered yet. Enable cluster mode or join via seed URL.', '\u6682\u65e0\u96c6\u7fa4\u8282\u70b9\u3002\u8bf7\u542f\u7528\u96c6\u7fa4\u6216\u901a\u8fc7\u79cd\u5b50\u5730\u5740\u52a0\u5165\u3002'),
      leasesTitle: zh('Held Quorum Leases', '\u672c\u8282\u70b9\u6301\u6709\u7684\u79df\u7ea6'),
      noLeases: zh('No leases currently held by this node.', '\u672c\u8282\u70b9\u5f53\u524d\u672a\u6301\u6709\u4efb\u4f55\u79df\u7ea6\u3002'),
      syncGapsTitle: zh('CDC Sync Gaps Detected', '\u68c0\u6d4b\u5230 CDC \u540c\u6b65\u65ad\u5c42')
    };
  }

  function splitLines(val) {
    return String(val || '').split(/[\n,]/).map(function(s) { return s.trim(); }).filter(Boolean);
  }

  function randomNodeSuffix() {
    return (Math.random().toString(36) + '0000').slice(2, 6);
  }

  function applyText(t) {
    var l = t || T();
    var map = {
      clusterTabTitle: l.title,
      clusterTabSubtitle: l.subtitle,
      navCluster: l.nav,
      navClusterDesc: l.navDesc,
      clusterRefreshBtn: l.refresh
    };
    Object.keys(map).forEach(function(id) {
      var el = $id(id);
      if (el) el.textContent = map[id];
    });
  }

  function metricCard(label, value, note) {
    return '<div class="lh-card"><div class="lh-label">' + esc(label) +
      '</div><div class="lh-value">' + esc(value) +
      '</div><div class="lh-note">' + esc(note || '') + '</div></div>';
  }

  function renderNodesTable(status, t) {
    var nodes = (status && Array.isArray(status.nodes)) ? status.nodes : [];
    var circuits = (status && status.peer_circuits) ? status.peer_circuits : {};
    if (!nodes.length) {
      return '<p class="hint">' + esc(t.noNodes) + '</p>';
    }
    var rows = nodes.map(function(n) {
      var cb = circuits[n.node_id] || (n.node_id === status.node_id ? 'self' : '-');
      var stText = String(n.state || '-') + (n.draining ? ' (draining)' : '');
      return '<tr>' +
        '<td class="mono">' + esc(n.node_id) + '</td>' +
        '<td>' + esc(n.shard_id || 'shard-0') + '</td>' +
        '<td>' + esc(n.role || 'active') + '</td>' +
        '<td>' + esc(stText) + '</td>' +
        '<td>' + esc(String(n.priority || 0)) + '</td>' +
        '<td class="mono">' + esc(n.advertise_url || '-') + '</td>' +
        '<td class="mono">' + esc(n.public_url || '-') + '</td>' +
        '<td>' + esc(cb) + '</td>' +
        '</tr>';
    }).join('');
    return '<div style="overflow-x:auto"><table class="lh-table"><thead><tr>' +
      '<th>Node ID</th><th>Shard</th><th>Role</th><th>State</th><th>Priority</th>' +
      '<th>Advertise URL</th><th>Public URL</th><th>Circuit</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>';
  }

  function renderLeasesTable(status, t) {
    var leases = (status && Array.isArray(status.held_leases)) ? status.held_leases : [];
    if (!leases.length) {
      return '<p class="hint">' + esc(t.noLeases) + '</p>';
    }
    var rows = leases.map(function(l) {
      return '<tr><td class="mono">' + esc(l.LeaseKey || l.lease_key || '') + '</td>' +
        '<td>' + esc(String(l.FencingToken || l.fencing_token || 0)) + '</td>' +
        '<td>' + esc(String(l.TTLMs || l.ttl_ms || 0)) + ' ms</td></tr>';
    }).join('');
    return '<table class="lh-table"><thead><tr><th>Lease Key</th><th>Fencing Token</th><th>TTL</th></tr></thead><tbody>' + rows + '</tbody></table>';
  }

  function render() {
    var root = $id('clusterTabBody');
    if (!root) return;
    var t = T();
    applyText(t);

    if (state.loading && !state.configData) {
      root.innerHTML = '<p class="hint">' + esc(t.loading) + '</p>';
      return;
    }

    var cfgWrap = state.configData || {};
    var cfg = cfgWrap.config || {};
    var st = state.statusData || { enabled: false, state: 'disabled', nodes: [], held_leases: [] };
    var runtimeEnabled = !!cfgWrap.runtime_enabled || !!st.enabled;
    var restartPending = !!cfgWrap.restart_pending;

    var banner = '';
    if (state.error) {
      banner += '<div class="item" style="border-color:#ef4444;color:#b91c1c;margin-bottom:12px">' + esc(state.error) + '</div>';
    }
    if (restartPending) {
      banner += '<div class="item" style="border-color:#f59e0b;color:#92400e;margin-bottom:12px">' + esc(t.restartPendingBanner) + '</div>';
    }

    var cards = '<div class="lh-grid" style="margin-bottom:14px">' +
      metricCard(t.statusLabel, String(st.state || (runtimeEnabled ? 'active' : 'disabled')), cfg.cluster_id || '-') +
      metricCard(t.roleShardLabel, (st.node_id || cfg.node_id || '-') + ' / ' + (st.role || cfg.role || 'active'), st.shard_id || cfg.shard_id || 'shard-0') +
      metricCard(t.routableLabel, (st.routable ? 'YES' : 'NO') + ' / ' + String(st.quality_score || 0), 'Conns: ' + String(st.active_conns || 0)) +
      metricCard(t.membersLabel, String((st.nodes && st.nodes.length) || 0), cfgWrap.config_path || 'config.yaml') +
      metricCard(t.leasesLabel, String((st.held_leases && st.held_leases.length) || 0), runtimeEnabled ? 'Quorum active' : 'Standalone') +
      '</div>';

    var syncGapsHtml = '';
    if (st.peer_sync_gaps && Object.keys(st.peer_sync_gaps).length > 0) {
      var gapRows = Object.keys(st.peer_sync_gaps).map(function(k) {
        return '<div class="mono" style="font-size:12px">' + esc(k) + ': ' + esc(st.peer_sync_gaps[k]) + '</div>';
      }).join('');
      syncGapsHtml = '<div class="item" style="border-color:#f59e0b;margin-bottom:12px"><b>' + esc(t.syncGapsTitle) + '</b>' + gapRows + '</div>';
    }

    var onboardCard =
      '<div class="item" style="margin-bottom:14px;padding:14px">' +
        '<div style="display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:8px">' +
          '<div><h4 style="margin:0">' + esc(t.onboardTitle) + '</h4><div class="hint">' + esc(t.onboardDesc) + '</div></div>' +
          '<div style="display:flex;gap:8px;flex-wrap:wrap">' +
            '<button class="btn-primary" type="button" onclick="exportHubClusterJoinBundle()">' + esc(t.exportBundleBtn) + '</button>' +
            '<button id="clusterCopyBundleBtn" class="btn-ghost" type="button" style="' + (state.joinBundleText ? '' : 'display:none') + '" onclick="copyHubClusterJoinBundle()">' + esc(t.copyBundleBtn) + '</button>' +
            (runtimeEnabled ? '<button class="btn-ghost" type="button" style="color:#b91c1c" onclick="drainHubClusterNode()">' + esc(t.drainBtn) + '</button>' : '') +
          '</div>' +
        '</div>' +
        '<div id="clusterExportBundleSlot">' +
        (state.joinBundleText
          ? '<div style="margin-bottom:10px"><textarea id="clusterExportedBundle" rows="3" readonly class="mono" style="width:100%;font-size:12px">' + esc(state.joinBundleText) + '</textarea></div>'
          : '') +
        '</div>' +
        '<div style="margin-top:8px">' +
          '<label for="clusterPasteBundleInput">' + esc(t.pasteBundleLabel) + '</label>' +
          '<textarea id="clusterPasteBundleInput" rows="2" class="mono" style="width:100%;font-size:12px" placeholder="' + esc(t.pasteBundlePlaceholder) + '"></textarea>' +
          '<div style="display:flex;gap:8px;flex-wrap:wrap;margin-top:8px;align-items:center">' +
            '<button class="btn-ghost" type="button" onclick="applyHubClusterJoinBundle()">' + esc(t.applyBundleBtn) + '</button>' +
            (runtimeEnabled
              ? '<input id="clusterLiveJoinSeed" type="text" style="flex:1;min-width:220px" placeholder="' + esc(t.liveJoinSeedPlaceholder) + '" value="' + esc((cfg.seed_urls && cfg.seed_urls[0]) || '') + '">' +
                '<button class="btn-primary" type="button" onclick="triggerHubLiveSeedJoin()">' + esc(t.liveJoinBtn) + '</button>'
              : '') +
          '</div>' +
        '</div>' +
      '</div>';

    var roles = ['active', 'standby', 'gateway_edge', 'worker', 'witness'];
    var curRole = cfg.role || 'active';
    var roleOpts = roles.map(function(r) {
      return '<option value="' + esc(r) + '"' + (curRole === r ? ' selected' : '') + '>' + esc(r) + '</option>';
    }).join('');

    var advDefault = cfg.advertise_url || cfgWrap.suggested_advertise_url || '';
    var pubDefault = cfg.public_url || cfgWrap.suggested_public_url || '';
    var domainsText = Array.isArray(cfg.public_domains) ? cfg.public_domains.join('\n') : '';
    var seedsText = Array.isArray(cfg.seed_urls) ? cfg.seed_urls.join('\n') : '';

    var formCard =
      '<div class="item" style="margin-bottom:14px;padding:14px">' +
        '<div style="margin-bottom:10px"><h4 style="margin:0">' + esc(t.configTitle) + '</h4><div class="hint">' + esc(t.configDesc) + '</div></div>' +
        '<div style="margin-bottom:10px"><label style="display:inline-flex;align-items:center;gap:8px;font-weight:600"><input id="clusterCfgEnabled" type="checkbox"' + (cfg.enabled ? ' checked' : '') + '> ' + esc(t.enabledLabel) + '</label></div>' +
        '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:10px">' +
          '<div><label for="clusterCfgClusterID">' + esc(t.clusterIDLabel) + '</label><input id="clusterCfgClusterID" type="text" value="' + esc(cfg.cluster_id || '') + '" placeholder="hub-prod-cluster"></div>' +
          '<div><label for="clusterCfgNodeID">' + esc(t.nodeIDLabel) + '</label><input id="clusterCfgNodeID" type="text" value="' + esc(cfg.node_id || '') + '" placeholder="hub-s0-n1"></div>' +
          '<div><label for="clusterCfgNodeName">' + esc(t.nodeNameLabel) + '</label><input id="clusterCfgNodeName" type="text" value="' + esc(cfg.node_name || '') + '" placeholder="Node 1"></div>' +
          '<div><label for="clusterCfgShardID">' + esc(t.shardIDLabel) + '</label><input id="clusterCfgShardID" type="text" value="' + esc(cfg.shard_id || 'shard-0') + '" placeholder="shard-0"></div>' +
          '<div><label for="clusterCfgRole">' + esc(t.roleLabel) + '</label><select id="clusterCfgRole">' + roleOpts + '</select></div>' +
          '<div><label for="clusterCfgMaxConns">' + esc(t.maxConnsLabel) + '</label><input id="clusterCfgMaxConns" type="number" min="100" value="' + esc(String(cfg.max_connections || 10000)) + '"></div>' +
          '<div><label for="clusterCfgAdvertiseURL">' + esc(t.advertiseURLLabel) + '</label><input id="clusterCfgAdvertiseURL" type="text" value="' + esc(advDefault) + '" placeholder="https://10.0.1.11:9388"></div>' +
          '<div><label for="clusterCfgPublicURL">' + esc(t.publicURLLabel) + '</label><input id="clusterCfgPublicURL" type="text" value="' + esc(pubDefault) + '" placeholder="https://hub1.example.com"></div>' +
          '<div><label for="clusterCfgCanonicalURL">' + esc(t.canonicalURLLabel) + '</label><input id="clusterCfgCanonicalURL" type="text" value="' + esc(cfg.canonical_public_url || '') + '" placeholder="https://hub.example.com"></div>' +
          '<div><label for="clusterCfgSecret">' + esc(t.clusterSecretLabel) + '</label><input id="clusterCfgSecret" type="password" value="" placeholder="' + esc(cfg.cluster_secret_configured ? t.clusterSecretKeepHint : 'shared-secret') + '"></div>' +
          '<div><label for="clusterCfgWitnessURL">' + esc(t.witnessURLLabel) + '</label><input id="clusterCfgWitnessURL" type="text" value="' + esc(cfg.witness_url || '') + '" placeholder="https://center.example.com/api/hubs/{id}/cluster/witness/vote"></div>' +
          '<div><label for="clusterCfgWitnessToken">' + esc(t.witnessTokenLabel) + '</label><input id="clusterCfgWitnessToken" type="password" value="" placeholder="' + esc(cfg.witness_auth_token_configured ? t.clusterSecretKeepHint : '') + '"></div>' +
        '</div>' +
        '<div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:10px;margin-top:10px">' +
          '<div><label for="clusterCfgPublicDomains">' + esc(t.publicDomainsLabel) + '</label><textarea id="clusterCfgPublicDomains" rows="3" class="mono" placeholder="https://hub1.example.com&#10;https://hub2.example.com">' + esc(domainsText) + '</textarea></div>' +
          '<div><label for="clusterCfgSeedURLs">' + esc(t.seedURLsLabel) + '</label><textarea id="clusterCfgSeedURLs" rows="3" class="mono" placeholder="https://hub1.example.com">' + esc(seedsText) + '</textarea></div>' +
        '</div>' +
        '<div style="margin-top:10px;display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap">' +
          '<label style="display:inline-flex;align-items:center;gap:6px"><input id="clusterCfgGenSecret" type="checkbox"' + (!cfg.cluster_secret_configured ? ' checked' : '') + '> ' + esc(t.generateSecretLabel) + '</label>' +
          '<div style="display:flex;gap:8px;flex-wrap:wrap">' +
            '<button class="btn-ghost" type="button" onclick="saveHubClusterConfig(false)">' + esc(t.saveBtn) + '</button>' +
            '<button class="btn-primary" type="button" onclick="saveHubClusterConfig(true)">' + esc(t.saveRestartBtn) + '</button>' +
          '</div>' +
        '</div>' +
      '</div>';

    var topoCard =
      '<div class="item" style="margin-bottom:14px;padding:14px">' +
        '<h4 style="margin:0 0 8px 0">' + esc(t.nodesTitle) + '</h4>' +
        renderNodesTable(st, t) +
      '</div>' +
      '<div class="item" style="padding:14px">' +
        '<h4 style="margin:0 0 8px 0">' + esc(t.leasesTitle) + '</h4>' +
        renderLeasesTable(st, t) +
      '</div>';

    root.innerHTML = banner + cards + syncGapsHtml + onboardCard + formCard + topoCard;
  }

  var loadSeq = 0;

  function loadClusterTab() {
    var seq = ++loadSeq;
    state.loading = true;
    state.error = '';
    if (!state.configData) render();
    return Promise.all([
      api('/api/admin/cluster/config'),
      api('/api/admin/cluster/status')
    ]).then(function(results) {
      if (seq !== loadSeq) return results;
      state.configData = results[0] || {};
      state.statusData = results[1] || {};
      state.loading = false;
      render();
      return results;
    }).catch(function(err) {
      if (seq !== loadSeq) return;
      state.loading = false;
      state.error = (err && err.message) ? err.message : T().loadFailed;
      render();
      notify(state.error, 'error');
      throw err;
    });
  }

  function collectFormPayload(restart) {
    var maxConnsRaw = Number(($id('clusterCfgMaxConns') && $id('clusterCfgMaxConns').value) || 10000);
    var maxConns = (isFinite(maxConnsRaw) && maxConnsRaw > 0) ? Math.floor(maxConnsRaw) : 10000;
    return {
      enabled: !!($id('clusterCfgEnabled') && $id('clusterCfgEnabled').checked),
      cluster_id: ($id('clusterCfgClusterID') && $id('clusterCfgClusterID').value || '').trim(),
      node_id: ($id('clusterCfgNodeID') && $id('clusterCfgNodeID').value || '').trim(),
      node_name: ($id('clusterCfgNodeName') && $id('clusterCfgNodeName').value || '').trim(),
      shard_id: ($id('clusterCfgShardID') && $id('clusterCfgShardID').value || '').trim() || 'shard-0',
      role: ($id('clusterCfgRole') && $id('clusterCfgRole').value || 'active').trim(),
      max_connections: maxConns,
      advertise_url: ($id('clusterCfgAdvertiseURL') && $id('clusterCfgAdvertiseURL').value || '').trim(),
      public_url: ($id('clusterCfgPublicURL') && $id('clusterCfgPublicURL').value || '').trim(),
      canonical_public_url: ($id('clusterCfgCanonicalURL') && $id('clusterCfgCanonicalURL').value || '').trim(),
      public_domains: splitLines($id('clusterCfgPublicDomains') && $id('clusterCfgPublicDomains').value),
      seed_urls: splitLines($id('clusterCfgSeedURLs') && $id('clusterCfgSeedURLs').value),
      cluster_secret: ($id('clusterCfgSecret') && $id('clusterCfgSecret').value || '').trim(),
      generate_secret: !!($id('clusterCfgGenSecret') && $id('clusterCfgGenSecret').checked),
      witness_url: ($id('clusterCfgWitnessURL') && $id('clusterCfgWitnessURL').value || '').trim(),
      witness_auth_token: ($id('clusterCfgWitnessToken') && $id('clusterCfgWitnessToken').value || '').trim(),
      restart: !!restart
    };
  }

  function saveHubClusterConfig(restart) {
    if (state.saving) return Promise.resolve();
    var t = T();
    var proceed = restart
      ? confirmAction(t.saveRestartConfirmTitle, t.saveRestartConfirmMsg)
      : Promise.resolve(true);
    return proceed.then(function(ok) {
      if (!ok) return;
      var payload = collectFormPayload(restart);
      state.saving = true;
      return api('/api/admin/cluster/config', {
        method: 'POST',
        body: JSON.stringify(payload)
      }).then(function(res) {
        state.saving = false;
        state.joinBundleText = '';
        notify(restart ? t.restartingOk : t.savedOk, 'success');
        if (restart) {
          setTimeout(function() { loadClusterTab().catch(function() {}); }, 2500);
          return res;
        }
        return loadClusterTab();
      }).catch(function(err) {
        state.saving = false;
        var msg = (err && err.message) ? err.message : String(err);
        notify(msg, 'error');
      });
    });
  }

  function renderJoinBundleSlot() {
    var slot = $id('clusterExportBundleSlot');
    var copyBtn = $id('clusterCopyBundleBtn');
    if (copyBtn) copyBtn.style.display = state.joinBundleText ? '' : 'none';
    if (!slot) {
      render();
      return;
    }
    slot.innerHTML = state.joinBundleText
      ? '<div style="margin-bottom:10px"><textarea id="clusterExportedBundle" rows="3" readonly class="mono" style="width:100%;font-size:12px">' + esc(state.joinBundleText) + '</textarea></div>'
      : '';
  }

  function exportHubClusterJoinBundle() {
    return api('/api/admin/cluster/join-bundle', { method: 'POST', body: '{}' }).then(function(res) {
      if (res && res.bundle) {
        state.joinBundleText = JSON.stringify(res.bundle);
        renderJoinBundleSlot();
        copyHubClusterJoinBundle();
      }
      return res;
    }).catch(function(err) {
      notify((err && err.message) ? err.message : String(err), 'error');
    });
  }

  function fallbackCopyText(txt) {
    try {
      var ta = document.createElement('textarea');
      ta.value = txt;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.left = '-9999px';
      document.body.appendChild(ta);
      ta.select();
      var ok = document.execCommand && document.execCommand('copy');
      document.body.removeChild(ta);
      if (ok) notify(T().bundleCopied, 'success');
    } catch (_) {}
  }

  function copyHubClusterJoinBundle() {
    var txt = state.joinBundleText || ($id('clusterExportedBundle') && $id('clusterExportedBundle').value) || '';
    if (!txt) return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(txt).then(function() {
        notify(T().bundleCopied, 'success');
      }).catch(function() {
        fallbackCopyText(txt);
      });
      return;
    }
    fallbackCopyText(txt);
  }

  function applyHubClusterJoinBundle() {
    var raw = ($id('clusterPasteBundleInput') && $id('clusterPasteBundleInput').value || '').trim();
    if (!raw) {
      notify(T().bundleInvalid, 'error');
      return;
    }
    var parsed;
    try {
      parsed = JSON.parse(raw);
      if (parsed && parsed.bundle && typeof parsed.bundle === 'object') parsed = parsed.bundle;
    } catch (_) {
      notify(T().bundleInvalid, 'error');
      return;
    }
    var clusterID = (parsed && typeof parsed.cluster_id === 'string') ? parsed.cluster_id.trim() : '';
    var clusterSecret = (parsed && typeof parsed.cluster_secret === 'string') ? parsed.cluster_secret.trim() : '';
    if (!clusterID || !clusterSecret) {
      notify(T().bundleInvalid, 'error');
      return;
    }
    if ($id('clusterCfgEnabled')) $id('clusterCfgEnabled').checked = true;
    if ($id('clusterCfgClusterID')) $id('clusterCfgClusterID').value = clusterID;
    if ($id('clusterCfgSecret')) $id('clusterCfgSecret').value = clusterSecret;
    if ($id('clusterCfgGenSecret')) $id('clusterCfgGenSecret').checked = false;
    if ($id('clusterCfgShardID') && typeof parsed.default_shard_id === 'string' && parsed.default_shard_id.trim()) {
      $id('clusterCfgShardID').value = parsed.default_shard_id.trim();
    }
    if ($id('clusterCfgCanonicalURL')) {
      $id('clusterCfgCanonicalURL').value = (typeof parsed.canonical_public_url === 'string') ? parsed.canonical_public_url.trim() : '';
    }
    if ($id('clusterCfgPublicDomains') && Array.isArray(parsed.public_domains)) {
      $id('clusterCfgPublicDomains').value = parsed.public_domains.join('\n');
    }
    if ($id('clusterCfgSeedURLs') && Array.isArray(parsed.seed_urls)) {
      $id('clusterCfgSeedURLs').value = parsed.seed_urls.join('\n');
      if ($id('clusterLiveJoinSeed') && parsed.seed_urls.length > 0) {
        $id('clusterLiveJoinSeed').value = String(parsed.seed_urls[0] || '').trim();
      }
    }
    if ($id('clusterCfgWitnessURL')) {
      $id('clusterCfgWitnessURL').value = (typeof parsed.witness_url === 'string') ? parsed.witness_url.trim() : '';
    }
    if ($id('clusterCfgWitnessToken')) {
      $id('clusterCfgWitnessToken').value = (typeof parsed.witness_auth_token === 'string') ? parsed.witness_auth_token.trim() : '';
    }
    if ($id('clusterCfgNodeID') && !$id('clusterCfgNodeID').value.trim()) {
      $id('clusterCfgNodeID').value = 'hub-node-' + randomNodeSuffix();
    }
    notify(T().bundleApplied, 'success');
  }

  function triggerHubLiveSeedJoin() {
    var seed = ($id('clusterLiveJoinSeed') && $id('clusterLiveJoinSeed').value || '').trim();
    return api('/api/admin/cluster/join', {
      method: 'POST',
      body: JSON.stringify({ seed_url: seed })
    }).then(function() {
      notify(T().liveJoinDone, 'success');
      return loadClusterTab();
    }).catch(function(err) {
      notify((err && err.message) ? err.message : String(err), 'error');
    });
  }

  function drainHubClusterNode() {
    var t = T();
    return confirmAction(t.drainConfirmTitle, t.drainConfirmMsg).then(function(ok) {
      if (!ok) return;
      return api('/api/admin/cluster/drain', { method: 'POST', body: '{}' }).then(function() {
        notify(t.drainDone, 'success');
        return loadClusterTab();
      }).catch(function(err) {
        notify((err && err.message) ? err.message : String(err), 'error');
      });
    });
  }

  function registerClusterTab() {
    if (!global.AdminTabRegistry || typeof global.AdminTabRegistry.registerTab !== 'function') return;
    global.AdminTabRegistry.registerTab({
      id: 'cluster',
      title: function() { return T().title; },
      subtitle: function() { return T().subtitle; },
      onOpen: function() { loadClusterTab(); }
    });
  }

  global.adminGlobalOnlyTabs = Object.assign({}, global.adminGlobalOnlyTabs || {}, { cluster: true });
  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(function() { render(); });
  }

  global.loadClusterTab = loadClusterTab;
  global.saveHubClusterConfig = saveHubClusterConfig;
  global.exportHubClusterJoinBundle = exportHubClusterJoinBundle;
  global.copyHubClusterJoinBundle = copyHubClusterJoinBundle;
  global.applyHubClusterJoinBundle = applyHubClusterJoinBundle;
  global.triggerHubLiveSeedJoin = triggerHubLiveSeedJoin;
  global.drainHubClusterNode = drainHubClusterNode;

  registerClusterTab();
  applyText();
})(window);
