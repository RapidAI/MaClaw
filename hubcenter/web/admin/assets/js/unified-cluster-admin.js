/*
 * HubCenter Unified Cluster Management (corelib/cluster) + Per-Hub Multi-Node / Multi-Domain Inspector.
 */
(function (global) {
  function isZh() {
    var lang = String(global.currentLang || (global.localStorage && localStorage.getItem('maclaw_admin_lang')) || 'zh').toLowerCase();
    return lang.indexOf('zh') === 0;
  }
  function zh(en, cn) {
    return isZh() ? cn : en;
  }
  function $id(id) {
    return document.getElementById(id);
  }
  function esc(v) {
    if (typeof global.escapeHtml === 'function') return global.escapeHtml(v == null ? '' : String(v));
    return String(v == null ? '' : v)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }
  function notify(msg, kind) {
    if (typeof global.showToast === 'function') global.showToast(msg, kind || 'info');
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
      sectionTitle: zh('Unified Cluster Engine (corelib/cluster)', '统一集群底座 (corelib/cluster)'),
      sectionDesc: zh(
        'Manage horizontal shards, vertical HA replicas, multi-domain binding, and one-click new-machine onboarding via Join Bundle.',
        '配置横向分片、纵向冗余副本、多域名绑定，以及通过“加入凭证”让新机器一键加入集群。'
      ),
      refresh: zh('Refresh', '刷新'),
      loading: zh('Loading unified cluster state...', '正在加载统一集群状态...'),
      loadFailed: zh('Failed to load unified cluster info', '加载统一集群信息失败'),
      runtimeState: zh('Runtime State', '运行状态'),
      nodeRoleShard: zh('Node / Role / Shard', '节点 / 角色 / 分片'),
      routableScore: zh('Routable / Score', '可路由 / 评分'),
      membersCount: zh('Cluster Members', '集群成员数'),
      leasesCount: zh('Held Quorum Leases', '持有租约数'),
      restartPending: zh(
        'Saved cluster configuration differs from running process. Restart HubCenter to apply.',
        '已保存的统一集群配置尚未生效，请重启 HubCenter 后生效。'
      ),
      onboardTitle: zh('Quick New-Machine Onboarding', '新机器快速入群向导'),
      onboardDesc: zh(
        'Export a Join Bundle from an existing HubCenter node and paste it on a brand-new machine to auto-fill all shared settings.',
        '在已有 HubCenter 节点点击“生成加入凭证”，到新机器后台粘贴即可一键填充共享集群参数并加入集群。'
      ),
      exportBundle: zh('Generate Join Bundle', '生成新机器加入凭证'),
      copyBundle: zh('Copy Bundle', '复制凭证'),
      bundleCopied: zh('Join bundle copied to clipboard', '加入凭证已复制到剪贴板'),
      pasteLabel: zh('Join Existing Cluster (Paste Join Bundle JSON)', '新机器加入已有集群（粘贴加入凭证 JSON）'),
      applyBundle: zh('Parse & Auto-Fill Form', '一键解析并填充表单'),
      bundleApplied: zh('Join bundle applied. Verify Node ID & URLs below, then Save & Restart.', '已自动填充集群参数，请确认本机节点 ID 与地址后保存并重启。'),
      bundleInvalid: zh('Invalid join bundle JSON', '加入凭证 JSON 格式无效'),
      liveJoinBtn: zh('Live Seed-Join Now', '立即动态拉取入群'),
      liveJoinPlaceholder: zh('Seed node URL (e.g. https://hc1.example.com)', '种子节点地址（如 https://hc1.example.com）'),
      liveJoinDone: zh('Live Seed-Join succeeded', '动态入群成功'),
      drainBtn: zh('Graceful Drain Node', '优雅摘流本节点'),
      drainConfirm: zh(
        'Drain this HubCenter node? It will become unroutable, release Quorum Leases, and flush trailing CDC data.',
        '确认优雅摘流本 HubCenter 节点？节点将变为不可路由、释放租约并刷出尾部 CDC 数据。'
      ),
      drainDone: zh('Node drained cleanly', '本节点已完成优雅摘流'),
      configTitle: zh('Unified Cluster Configuration', '统一集群配置 (config.yaml)'),
      enabledLabel: zh('Enable Unified Cluster Mode', '启用统一集群模式'),
      clusterID: zh('Cluster ID', '集群 ID (cluster_id)'),
      nodeID: zh('Node ID (Unique per Machine)', '本机节点 ID (node_id)'),
      nodeName: zh('Node Display Name', '节点显示名称'),
      shardID: zh('Shard ID', '分片 ID (shard_id)'),
      role: zh('Node Role', '节点角色 (role)'),
      advertiseURL: zh('Internal Advertise URL', '节点间通信地址 (advertise_url)'),
      publicURL: zh('Node Public URL', '本节点公网地址 (public_url)'),
      canonicalURL: zh('Canonical Cluster Public URL', '集群统一主域名 (canonical_public_url)'),
      publicDomains: zh('Cluster Public Domains (one per line)', '集群多域名列表（每行一个）'),
      seedURLs: zh('Seed Node URLs (one per line)', '种子节点地址（每行一个）'),
      secret: zh('Cluster Shared Secret', '集群共享密钥 (cluster_secret)'),
      secretKeepHint: zh('Already configured. Leave blank to keep existing secret.', '已配置密钥，留空则保留现有密钥。'),
      genSecret: zh('Auto-generate 256-bit secret on save (if empty)', '保存时若为空自动生成 256-bit 密钥'),
      witnessURL: zh('Witness URL (optional)', 'Witness 裁决地址（可选）'),
      witnessToken: zh('Witness Auth Token (optional)', 'Witness 鉴权令牌（可选）'),
      maxConns: zh('Max Connections', '最大连接数'),
      saveBtn: zh('Save Configuration', '保存配置'),
      saveRestartBtn: zh('Save & Restart HubCenter', '保存并重启生效'),
      restartConfirm: zh(
        'Save unified cluster config and restart this HubCenter process now?',
        '确认保存统一集群配置并立即重启当前 HubCenter 进程？'
      ),
      savedOK: zh('Cluster configuration saved.', '统一集群配置已保存。'),
      restartingMsg: zh('Configuration saved. HubCenter is restarting...', '配置已保存，HubCenter 正在重启，请几秒后刷新...'),
      nodesTitle: zh('Live Cluster Nodes', '集群节点拓扑'),
      noNodes: zh('Cluster engine is not running or no nodes registered yet.', '统一集群引擎未启动或暂无节点记录。'),
      leasesTitle: zh('Held Quorum Leases', '本机持有的分布式租约'),
      noLeases: zh('No active leases held by this node.', '本机当前未持有租约。'),
      // Per-Hub Cluster Modal strings
      hubClusterBtn: zh('Cluster Nodes', '集群节点'),
      hubClusterModalTitle: zh('Hub Cluster Nodes & Multi-Domain Bindings', 'Hub 集群节点与多域名绑定'),
      hubClusterLoading: zh('Loading Hub cluster endpoints...', '正在加载 Hub 集群节点与域名...'),
      hubClusterDomainsTitle: zh('Bound Cluster Domains', '已绑定的集群多域名'),
      hubClusterNoDomains: zh('No multi-domain cluster bindings recorded for this Hub yet (single-node or legacy registration).', '该 Hub 尚未上报多域名集群绑定（单机模式或旧版注册）。'),
      hubClusterNodesTitle: zh('Physical Cluster Nodes', '物理节点列表'),
      hubClusterNoNodes: zh('No cluster nodes reported yet.', '暂无集群物理节点上报。'),
      hubClusterDrainAction: zh('Drain', '摘流'),
      hubClusterUndrainAction: zh('Restore', '恢复接流'),
      hubClusterDrainConfirm: zh('Set this Hub node to draining? Clients will stop routing to it and fail over to sibling nodes.', '确认对该 Hub 节点执行摘流？客户端将不再路由至此节点并自动切换至兄弟节点。'),
      hubClusterUndrainConfirm: zh('Restore this Hub node to routable traffic?', '确认恢复该 Hub 节点正常接流？'),
      hubClusterDrainUpdated: zh('Hub node drain state updated.', 'Hub 节点摘流状态已更新。'),
      closeBtn: zh('Close', '关闭')
    };
  }

  function randomSuffix() {
    return (Math.random().toString(36) + '0000').slice(2, 6);
  }

  function parseLines(val) {
    return String(val || '')
      .split(/[\n,]+/)
      .map(function (s) { return s.trim(); })
      .filter(Boolean);
  }

  function ensureUnifiedClusterHost() {
    var tabHA = $id('tab-ha');
    if (!tabHA) return null;
    var host = $id('hcUnifiedClusterCard');
    if (!host) {
      host = document.createElement('div');
      host.id = 'hcUnifiedClusterCard';
      host.className = 'item section-gap-lg';
      tabHA.appendChild(host);
    }
    return host;
  }

  function renderUnifiedNodesTable(status, t) {
    var nodes = status && Array.isArray(status.nodes) ? status.nodes : [];
    var circuits = (status && status.peer_circuits) || {};
    if (!nodes.length) {
      return '<div class="hint">' + esc(t.noNodes) + '</div>';
    }
    var tdStyle = ' style="padding:6px;border-bottom:1px solid var(--border,#f1f5f9)"';
    var rows = nodes.map(function (n) {
      var cb = circuits[n.node_id] || (n.node_id === status.node_id ? 'self' : '-');
      var st = String(n.state || '-') + (n.draining ? ' (draining)' : '');
      return '<tr>' +
        '<td class="mono"' + tdStyle + '>' + esc(n.node_id) + '</td>' +
        '<td' + tdStyle + '>' + esc(n.shard_id || 'shard-0') + '</td>' +
        '<td' + tdStyle + '>' + esc(n.role || 'active') + '</td>' +
        '<td' + tdStyle + '>' + esc(st) + '</td>' +
        '<td' + tdStyle + '>' + esc(String(n.priority || 0)) + '</td>' +
        '<td class="mono"' + tdStyle + '>' + esc(n.advertise_url || '-') + '</td>' +
        '<td class="mono"' + tdStyle + '>' + esc(n.public_url || '-') + '</td>' +
        '<td' + tdStyle + '>' + esc(cb) + '</td>' +
        '</tr>';
    }).join('');
    return '<div style="overflow-x:auto"><table style="width:100%;border-collapse:collapse;font-size:12px">' +
      '<thead><tr style="text-align:left;border-bottom:1px solid var(--border,#e5e7eb)">' +
      '<th style="padding:6px">Node ID</th><th style="padding:6px">Shard</th><th style="padding:6px">Role</th>' +
      '<th style="padding:6px">State</th><th style="padding:6px">Priority</th><th style="padding:6px">Advertise URL</th>' +
      '<th style="padding:6px">Public URL</th><th style="padding:6px">Circuit</th></tr></thead>' +
      '<tbody>' + rows + '</tbody></table></div>';
  }

  function renderUnifiedLeasesTable(status, t) {
    var leases = status && Array.isArray(status.held_leases) ? status.held_leases : [];
    if (!leases.length) {
      return '<div class="hint">' + esc(t.noLeases) + '</div>';
    }
    var rows = leases.map(function (l) {
      return '<tr><td class="mono" style="padding:6px">' + esc(l.LeaseKey || l.lease_key || '') + '</td>' +
        '<td style="padding:6px">' + esc(String(l.FencingToken || l.fencing_token || 0)) + '</td>' +
        '<td style="padding:6px">' + esc(String(l.TTLMs || l.ttl_ms || 0)) + ' ms</td></tr>';
    }).join('');
    return '<div style="overflow-x:auto"><table style="width:100%;border-collapse:collapse;font-size:12px">' +
      '<thead><tr style="text-align:left;border-bottom:1px solid var(--border,#e5e7eb)">' +
      '<th style="padding:6px">Lease Key</th><th style="padding:6px">Fencing Token</th><th style="padding:6px">TTL</th></tr></thead>' +
      '<tbody>' + rows + '</tbody></table></div>';
  }

  function renderUnifiedCluster() {
    var host = ensureUnifiedClusterHost();
    if (!host) return;
    var t = T();
    var header = '<div class="head meta-spaced"><div>' +
      '<div class="item-title" data-icon="server">' + esc(t.sectionTitle) + '</div>' +
      '<div class="item-meta">' + esc(t.sectionDesc) + '</div>' +
      '</div><button class="btn-ghost" type="button" onclick="loadHubCenterUnifiedCluster()">' + esc(t.refresh) + '</button></div>';

    if (state.loading && !state.configData) {
      host.innerHTML = header + '<div class="hint">' + esc(t.loading) + '</div>';
      return;
    }
    if (state.error && !state.configData) {
      host.innerHTML = header + '<div class="hint">' + esc(t.loadFailed + ': ' + state.error) + '</div>';
      return;
    }

    var cfgWrap = state.configData || {};
    var cfg = cfgWrap.config || {};
    var st = state.statusData || {};
    var runtimeEnabled = !!cfgWrap.runtime_enabled || !!st.enabled;
    var restartPending = !!cfgWrap.restart_pending;
    var pubDefault = cfg.public_url || cfgWrap.suggested_public_url || '';
    var advDefault = cfg.advertise_url || cfgWrap.suggested_advertise_url || pubDefault;
    var nodesCount = Array.isArray(st.nodes) ? st.nodes.length : 0;
    var leasesCount = Array.isArray(st.held_leases) ? st.held_leases.length : 0;
    var role = cfg.role || 'active';

    var banner = '';
    if (state.error) {
      banner += '<div class="status-card warn section-bottom" style="border-color:#ef4444;color:#b91c1c"><strong>' + esc(t.loadFailed + ': ' + state.error) + '</strong></div>';
    }
    if (restartPending) {
      banner += '<div class="status-card warn section-bottom"><strong>' + esc(t.restartPending) + '</strong></div>';
    }
    if (st.peer_sync_gaps && Object.keys(st.peer_sync_gaps).length > 0) {
      var gapRows = Object.keys(st.peer_sync_gaps).map(function (k) {
        return '<div class="mono" style="font-size:12px">' + esc(k + ': ' + st.peer_sync_gaps[k]) + '</div>';
      }).join('');
      banner += '<div class="status-card warn section-bottom"><strong>CDC Sync Gaps</strong>' + gapRows + '</div>';
    }

    var summary = '<div class="ha-overview-grid section-bottom">' +
      '<div class="ha-overview-card"><div class="item-title">' + esc(t.runtimeState) + '</div><strong>' +
        esc(runtimeEnabled ? (st.state || 'active') : 'disabled') + '</strong><div class="item-meta">' +
        esc(st.cluster_id || cfg.cluster_id || '-') + '</div></div>' +
      '<div class="ha-overview-card"><div class="item-title">' + esc(t.nodeRoleShard) + '</div><strong>' +
        esc(st.node_id || cfg.node_id || '-') + '</strong><div class="item-meta">' +
        esc((st.role || role) + ' / ' + (st.shard_id || cfg.shard_id || 'shard-0')) + '</div></div>' +
      '<div class="ha-overview-card"><div class="item-title">' + esc(t.routableScore) + '</div><strong>' +
        esc((st.routable === false ? 'NO' : 'YES') + ' / ' + String(st.quality_score != null ? st.quality_score : 100)) +
        '</strong><div class="item-meta">' + esc(t.membersCount + ': ' + nodesCount + ' | ' + t.leasesCount + ': ' + leasesCount) + '</div></div>' +
      '</div>';

    var bundleBox = '<div id="hcClusterExportBundleSlot">' +
      (state.joinBundleText
        ? '<textarea id="hcClusterExportBundleBox" class="mono stack-gap-sm" rows="4" readonly>' + esc(state.joinBundleText) + '</textarea>'
        : '') +
      '</div>';

    var onboard = '<div class="stage-card section-bottom">' +
      '<div class="item-title">' + esc(t.onboardTitle) + '</div>' +
      '<div class="item-meta section-bottom">' + esc(t.onboardDesc) + '</div>' +
      '<div class="actions section-bottom">' +
        '<button class="btn-secondary" type="button" onclick="exportHCClusterJoinBundle()">' + esc(t.exportBundle) + '</button>' +
        '<button id="hcClusterCopyBundleBtn" class="btn-ghost" type="button" style="' + (state.joinBundleText ? '' : 'display:none') + '" onclick="copyHCClusterJoinBundle()">' + esc(t.copyBundle) + '</button>' +
        (runtimeEnabled ? '<button class="btn-danger" type="button" onclick="drainHCClusterNode()">' + esc(t.drainBtn) + '</button>' : '') +
      '</div>' +
      bundleBox +
      '<div class="stack-gap-sm">' +
        '<label for="hcClusterPasteBundle">' + esc(t.pasteLabel) + '</label>' +
        '<textarea id="hcClusterPasteBundle" class="mono" rows="3" placeholder=\'{"version":1,"cluster_id":"...","cluster_secret":"...","seed_urls":["https://hc1.example.com"]}\'></textarea>' +
        '<div class="actions stack-gap-xs"><button class="btn-secondary" type="button" onclick="applyHCClusterJoinBundle()">' + esc(t.applyBundle) + '</button></div>' +
      '</div>' +
      (runtimeEnabled
        ? '<div class="inline-actions stack-gap-sm"><input id="hcClusterLiveJoinSeed" type="text" placeholder="' + esc(t.liveJoinPlaceholder) + '" value="' + esc((cfg.seed_urls && cfg.seed_urls[0]) || '') + '">' +
          '<button class="btn-secondary" type="button" onclick="triggerHCClusterLiveJoin()">' + esc(t.liveJoinBtn) + '</button></div>'
        : '') +
      '</div>';

    var form = '<div class="stage-card section-bottom">' +
      '<div class="item-title">' + esc(t.configTitle) + '</div>' +
      '<div class="item-meta section-bottom mono">' + esc(cfgWrap.config_path || 'config.yaml') + '</div>' +
      '<div class="inline-check meta-spaced"><label for="hcClusterEnabled" class="inline-label">' + esc(t.enabledLabel) + '</label>' +
        '<input type="checkbox" id="hcClusterEnabled" class="auto-check"' + (cfg.enabled ? ' checked' : '') + '></div>' +
      '<div class="grid3">' +
        '<div><label for="hcClusterID">' + esc(t.clusterID) + '</label><input id="hcClusterID" value="' + esc(cfg.cluster_id || '') + '" placeholder="hc-cluster-prod"></div>' +
        '<div><label for="hcClusterNodeID">' + esc(t.nodeID) + '</label><input id="hcClusterNodeID" value="' + esc(cfg.node_id || '') + '" placeholder="hc-node-1"></div>' +
        '<div><label for="hcClusterNodeName">' + esc(t.nodeName) + '</label><input id="hcClusterNodeName" value="' + esc(cfg.node_name || '') + '" placeholder="HubCenter Node 1"></div>' +
      '</div>' +
      '<div class="grid3 stack-gap-sm">' +
        '<div><label for="hcClusterShardID">' + esc(t.shardID) + '</label><input id="hcClusterShardID" value="' + esc(cfg.shard_id || 'shard-0') + '"></div>' +
        '<div><label for="hcClusterRole">' + esc(t.role) + '</label><select id="hcClusterRole">' +
          '<option value="active"' + (role === 'active' ? ' selected' : '') + '>active</option>' +
          '<option value="standby"' + (role === 'standby' ? ' selected' : '') + '>standby</option>' +
          '<option value="gateway_edge"' + (role === 'gateway_edge' ? ' selected' : '') + '>gateway_edge</option>' +
          '<option value="worker"' + (role === 'worker' ? ' selected' : '') + '>worker</option>' +
          '<option value="witness"' + (role === 'witness' ? ' selected' : '') + '>witness</option>' +
        '</select></div>' +
        '<div><label for="hcClusterMaxConns">' + esc(t.maxConns) + '</label><input id="hcClusterMaxConns" type="number" min="100" value="' + esc(String(cfg.max_connections || 10000)) + '"></div>' +
      '</div>' +
      '<div class="grid3 stack-gap-sm">' +
        '<div><label for="hcClusterAdvertiseURL">' + esc(t.advertiseURL) + '</label><input id="hcClusterAdvertiseURL" value="' + esc(advDefault) + '"></div>' +
        '<div><label for="hcClusterPublicURL">' + esc(t.publicURL) + '</label><input id="hcClusterPublicURL" value="' + esc(pubDefault) + '"></div>' +
        '<div><label for="hcClusterCanonicalURL">' + esc(t.canonicalURL) + '</label><input id="hcClusterCanonicalURL" value="' + esc(cfg.canonical_public_url || '') + '"></div>' +
      '</div>' +
      '<div class="grid2 stack-gap-sm">' +
        '<div><label for="hcClusterPublicDomains">' + esc(t.publicDomains) + '</label><textarea id="hcClusterPublicDomains" class="mono" rows="3">' + esc((cfg.public_domains || []).join('\n')) + '</textarea></div>' +
        '<div><label for="hcClusterSeedURLs">' + esc(t.seedURLs) + '</label><textarea id="hcClusterSeedURLs" class="mono" rows="3">' + esc((cfg.seed_urls || []).join('\n')) + '</textarea></div>' +
      '</div>' +
      '<div class="grid2 stack-gap-sm">' +
        '<div><label for="hcClusterSecret">' + esc(t.secret) + '</label><input id="hcClusterSecret" type="password" autocomplete="new-password" placeholder="' + esc(cfg.cluster_secret_configured ? t.secretKeepHint : '') + '">' +
          '<div class="inline-check stack-gap-xs"><label for="hcClusterGenSecret" class="inline-label">' + esc(t.genSecret) + '</label>' +
          '<input type="checkbox" id="hcClusterGenSecret" class="auto-check"' + (cfg.cluster_secret_configured ? '' : ' checked') + '></div></div>' +
        '<div><label for="hcClusterWitnessURL">' + esc(t.witnessURL) + '</label><input id="hcClusterWitnessURL" value="' + esc(cfg.witness_url || '') + '">' +
          '<label for="hcClusterWitnessToken" class="stack-gap-xs">' + esc(t.witnessToken) + '</label><input id="hcClusterWitnessToken" type="password" autocomplete="new-password" placeholder="' + esc(cfg.witness_auth_token_configured ? t.secretKeepHint : '') + '"></div>' +
      '</div>' +
      '<div class="actions section-gap">' +
        '<button class="btn-secondary" type="button" onclick="saveHCUnifiedClusterConfig(false)">' + esc(t.saveBtn) + '</button>' +
        '<button class="btn-primary" type="button" onclick="saveHCUnifiedClusterConfig(true)">' + esc(t.saveRestartBtn) + '</button>' +
      '</div>' +
      '</div>';

    var topo = '<div class="grid2">' +
      '<div class="stage-card"><div class="item-title section-bottom">' + esc(t.nodesTitle) + '</div>' + renderUnifiedNodesTable(st, t) + '</div>' +
      '<div class="stage-card"><div class="item-title section-bottom">' + esc(t.leasesTitle) + '</div>' + renderUnifiedLeasesTable(st, t) + '</div>' +
      '</div>';

    host.innerHTML = header + banner + summary + onboard + form + topo;
  }

  var loadSeq = 0;

  async function loadHubCenterUnifiedCluster() {
    var seq = ++loadSeq;
    state.loading = true;
    state.error = '';
    if (!state.configData) renderUnifiedCluster();
    try {
      var results = await Promise.all([
        global.api('/api/admin/cluster/config'),
        global.api('/api/admin/cluster/status')
      ]);
      if (seq !== loadSeq) return;
      state.configData = results[0];
      state.statusData = results[1];
    } catch (err) {
      if (seq !== loadSeq) return;
      state.error = err && err.message ? err.message : String(err);
      notify(state.error, 'error');
    } finally {
      if (seq === loadSeq) {
        state.loading = false;
        renderUnifiedCluster();
      }
    }
  }

  async function saveHCUnifiedClusterConfig(restart) {
    if (state.saving) return;
    var t = T();
    if (restart && !global.confirm(t.restartConfirm)) return;
    var maxConnsRaw = Number(($id('hcClusterMaxConns') && $id('hcClusterMaxConns').value) || 10000);
    var maxConns = (isFinite(maxConnsRaw) && maxConnsRaw > 0) ? Math.floor(maxConnsRaw) : 10000;
    var payload = {
      enabled: !!($id('hcClusterEnabled') && $id('hcClusterEnabled').checked),
      cluster_id: ($id('hcClusterID') && $id('hcClusterID').value || '').trim(),
      node_id: ($id('hcClusterNodeID') && $id('hcClusterNodeID').value || '').trim(),
      node_name: ($id('hcClusterNodeName') && $id('hcClusterNodeName').value || '').trim(),
      shard_id: ($id('hcClusterShardID') && $id('hcClusterShardID').value || '').trim() || 'shard-0',
      role: ($id('hcClusterRole') && $id('hcClusterRole').value) || 'active',
      advertise_url: ($id('hcClusterAdvertiseURL') && $id('hcClusterAdvertiseURL').value || '').trim(),
      public_url: ($id('hcClusterPublicURL') && $id('hcClusterPublicURL').value || '').trim(),
      canonical_public_url: ($id('hcClusterCanonicalURL') && $id('hcClusterCanonicalURL').value || '').trim(),
      public_domains: parseLines($id('hcClusterPublicDomains') && $id('hcClusterPublicDomains').value),
      seed_urls: parseLines($id('hcClusterSeedURLs') && $id('hcClusterSeedURLs').value),
      cluster_secret: ($id('hcClusterSecret') && $id('hcClusterSecret').value || '').trim(),
      generate_secret: !!($id('hcClusterGenSecret') && $id('hcClusterGenSecret').checked),
      witness_url: ($id('hcClusterWitnessURL') && $id('hcClusterWitnessURL').value || '').trim(),
      witness_auth_token: ($id('hcClusterWitnessToken') && $id('hcClusterWitnessToken').value || '').trim(),
      max_connections: maxConns,
      restart: !!restart
    };
    state.saving = true;
    try {
      await global.api('/api/admin/cluster/config', {
        method: 'POST',
        body: JSON.stringify(payload)
      });
      state.joinBundleText = '';
      notify(restart ? t.restartingMsg : t.savedOK, 'success');
      if (restart) {
        setTimeout(function () { loadHubCenterUnifiedCluster(); }, 2500);
      } else {
        await loadHubCenterUnifiedCluster();
      }
    } catch (err) {
      notify((err && err.message) || String(err), 'error');
    } finally {
      state.saving = false;
    }
  }

  function renderHCExportBundleSlot() {
    var slot = $id('hcClusterExportBundleSlot');
    var copyBtn = $id('hcClusterCopyBundleBtn');
    if (copyBtn) copyBtn.style.display = state.joinBundleText ? '' : 'none';
    if (!slot) {
      renderUnifiedCluster();
      return;
    }
    slot.innerHTML = state.joinBundleText
      ? '<textarea id="hcClusterExportBundleBox" class="mono stack-gap-sm" rows="4" readonly>' + esc(state.joinBundleText) + '</textarea>'
      : '';
  }

  async function exportHCClusterJoinBundle() {
    try {
      var res = await global.api('/api/admin/cluster/join-bundle', { method: 'POST', body: '{}' });
      state.joinBundleText = JSON.stringify((res && res.bundle) || {}, null, 2);
      renderHCExportBundleSlot();
      copyHCClusterJoinBundle();
    } catch (err) {
      notify((err && err.message) || String(err), 'error');
    }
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

  function copyHCClusterJoinBundle() {
    if (!state.joinBundleText) return;
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      navigator.clipboard.writeText(state.joinBundleText).then(function () {
        notify(T().bundleCopied, 'success');
      }).catch(function () {
        fallbackCopyText(state.joinBundleText);
      });
      return;
    }
    fallbackCopyText(state.joinBundleText);
  }

  function applyHCClusterJoinBundle() {
    var t = T();
    var raw = ($id('hcClusterPasteBundle') && $id('hcClusterPasteBundle').value || '').trim();
    if (!raw) {
      notify(t.bundleInvalid, 'error');
      return;
    }
    var parsed;
    try {
      parsed = JSON.parse(raw);
      if (parsed && parsed.bundle && typeof parsed.bundle === 'object') parsed = parsed.bundle;
    } catch (_) {
      notify(t.bundleInvalid, 'error');
      return;
    }
    var clusterID = (parsed && typeof parsed.cluster_id === 'string') ? parsed.cluster_id.trim() : '';
    var clusterSecret = (parsed && typeof parsed.cluster_secret === 'string') ? parsed.cluster_secret.trim() : '';
    if (!clusterID || !clusterSecret) {
      notify(t.bundleInvalid, 'error');
      return;
    }
    if ($id('hcClusterEnabled')) $id('hcClusterEnabled').checked = true;
    if ($id('hcClusterID')) $id('hcClusterID').value = clusterID;
    if ($id('hcClusterSecret')) $id('hcClusterSecret').value = clusterSecret;
    if ($id('hcClusterGenSecret')) $id('hcClusterGenSecret').checked = false;
    if ($id('hcClusterShardID') && typeof parsed.default_shard_id === 'string' && parsed.default_shard_id.trim()) {
      $id('hcClusterShardID').value = parsed.default_shard_id.trim();
    }
    if ($id('hcClusterCanonicalURL')) {
      $id('hcClusterCanonicalURL').value = (typeof parsed.canonical_public_url === 'string') ? parsed.canonical_public_url.trim() : '';
    }
    if ($id('hcClusterPublicDomains') && Array.isArray(parsed.public_domains)) {
      $id('hcClusterPublicDomains').value = parsed.public_domains.join('\n');
    }
    if ($id('hcClusterSeedURLs') && Array.isArray(parsed.seed_urls)) {
      $id('hcClusterSeedURLs').value = parsed.seed_urls.join('\n');
      if ($id('hcClusterLiveJoinSeed') && parsed.seed_urls.length > 0) {
        $id('hcClusterLiveJoinSeed').value = String(parsed.seed_urls[0] || '').trim();
      }
    }
    if ($id('hcClusterWitnessURL')) {
      $id('hcClusterWitnessURL').value = (typeof parsed.witness_url === 'string') ? parsed.witness_url.trim() : '';
    }
    if ($id('hcClusterWitnessToken')) {
      $id('hcClusterWitnessToken').value = (typeof parsed.witness_auth_token === 'string') ? parsed.witness_auth_token.trim() : '';
    }
    if ($id('hcClusterNodeID') && !$id('hcClusterNodeID').value.trim()) {
      $id('hcClusterNodeID').value = 'hc-node-' + randomSuffix();
    }
    notify(t.bundleApplied, 'success');
  }

  async function triggerHCClusterLiveJoin() {
    var seed = ($id('hcClusterLiveJoinSeed') && $id('hcClusterLiveJoinSeed').value || '').trim();
    try {
      await global.api('/api/admin/cluster/join', {
        method: 'POST',
        body: JSON.stringify({ seed_url: seed })
      });
      notify(T().liveJoinDone, 'success');
      await loadHubCenterUnifiedCluster();
    } catch (err) {
      notify((err && err.message) || String(err), 'error');
    }
  }

  async function drainHCClusterNode() {
    var t = T();
    if (!global.confirm(t.drainConfirm)) return;
    try {
      await global.api('/api/admin/cluster/drain', { method: 'POST', body: '{}' });
      notify(t.drainDone, 'success');
      await loadHubCenterUnifiedCluster();
    } catch (err) {
      notify((err && err.message) || String(err), 'error');
    }
  }

  // ---- Per-Hub Cluster Nodes & Multi-Domain Inspector Modal ----
  var activeHubModal = { hubID: '', hubName: '' };
  var hubModalKeydownHandler = null;

  function closeHubClusterEndpointsModal() {
    if (hubModalKeydownHandler) {
      document.removeEventListener('keydown', hubModalKeydownHandler);
      hubModalKeydownHandler = null;
    }
    var overlay = $id('hubClusterEndpointsModalOverlay');
    if (overlay) overlay.remove();
    activeHubModal = { hubID: '', hubName: '' };
  }

  function formatMsTime(ms) {
    if (!ms || Number(ms) <= 0) return '-';
    var d = new Date(Number(ms));
    return isNaN(d.getTime()) ? '-' : d.toLocaleString();
  }

  function renderHubClusterModalBody(data) {
    var body = $id('hubClusterEndpointsModalBody');
    if (!body) return;
    var t = T();
    var domains = (data && Array.isArray(data.domains)) ? data.domains : [];
    var endpoints = (data && Array.isArray(data.endpoints)) ? data.endpoints : [];

    var domainsHtml;
    if (!domains.length) {
      domainsHtml = '<div class="hint">' + esc(t.hubClusterNoDomains) + '</div>';
    } else {
      domainsHtml = '<div style="overflow-x:auto"><table style="width:100%;border-collapse:collapse;font-size:12px">' +
        '<thead><tr style="text-align:left;border-bottom:1px solid var(--border,#e5e7eb)">' +
        '<th style="padding:6px">Domain</th><th style="padding:6px">Base URL</th><th style="padding:6px">Shard / Node</th><th style="padding:6px">Flags</th></tr></thead><tbody>' +
        domains.map(function (d) {
          var flags = (d.is_primary ? '<span class="badge info">primary</span> ' : '') +
            (d.enabled === false ? '<span class="badge warn">disabled</span>' : '<span class="badge ok">enabled</span>');
          return '<tr style="border-bottom:1px solid var(--border,#f1f5f9)">' +
            '<td class="mono" style="padding:6px">' + esc(d.domain || '-') + '</td>' +
            '<td class="mono" style="padding:6px">' + esc(d.base_url || '-') + '</td>' +
            '<td class="mono" style="padding:6px">' + esc((d.shard_id || '-') + ' / ' + (d.node_id || '-')) + '</td>' +
            '<td style="padding:6px">' + flags + '</td></tr>';
        }).join('') + '</tbody></table></div>';
    }

    var nodesHtml;
    if (!endpoints.length) {
      nodesHtml = '<div class="hint">' + esc(t.hubClusterNoNodes) + '</div>';
    } else {
      nodesHtml = '<div style="overflow-x:auto"><table style="width:100%;border-collapse:collapse;font-size:12px">' +
        '<thead><tr style="text-align:left;border-bottom:1px solid var(--border,#e5e7eb)">' +
        '<th style="padding:6px">Node ID</th><th style="padding:6px">Shard</th><th style="padding:6px">Role</th>' +
        '<th style="padding:6px">Base URL</th><th style="padding:6px">Status</th><th style="padding:6px">Score / Conns</th>' +
        '<th style="padding:6px">Last Seen</th><th style="padding:6px">Action</th></tr></thead><tbody>' +
        endpoints.map(function (ep) {
          var nextDrain = !ep.draining;
          var btnCls = ep.draining ? 'btn-secondary' : 'btn-danger';
          var btnLabel = ep.draining ? t.hubClusterUndrainAction : t.hubClusterDrainAction;
          var statusBadge = ep.draining
            ? '<span class="badge warn">draining</span>'
            : (ep.routable ? '<span class="badge ok">' + esc(ep.status || 'online') + '</span>' : '<span class="badge warn">' + esc(ep.status || 'offline') + '</span>');
          return '<tr style="border-bottom:1px solid var(--border,#f1f5f9)">' +
            '<td class="mono" style="padding:6px">' + esc(ep.node_id) + '</td>' +
            '<td style="padding:6px">' + esc(ep.shard_id || 'shard-0') + '</td>' +
            '<td style="padding:6px">' + esc(ep.role || 'active') + '</td>' +
            '<td class="mono" style="padding:6px">' + esc(ep.base_url || ep.fqdn || '-') + '</td>' +
            '<td style="padding:6px">' + statusBadge + '</td>' +
            '<td style="padding:6px">' + esc(String(ep.quality_score || 0) + ' / ' + String(ep.active_conns || 0) + '/' + String(ep.max_conns || 0)) + '</td>' +
            '<td style="padding:6px">' + esc(formatMsTime(ep.last_seen_at_ms)) + '</td>' +
            '<td style="padding:6px"><button type="button" class="' + btnCls + '"' +
              ' data-hub-id="' + esc(activeHubModal.hubID) + '"' +
              ' data-node-id="' + esc(ep.node_id) + '"' +
              ' data-draining="' + (nextDrain ? 'true' : 'false') + '"' +
              ' onclick="toggleHubClusterNodeDrain(this.dataset.hubId,this.dataset.nodeId,this.dataset.draining===\'true\')">' +
              esc(btnLabel) + '</button></td></tr>';
        }).join('') + '</tbody></table></div>';
    }

    body.innerHTML =
      '<div class="section-bottom"><div class="item-title" style="margin-bottom:6px">' + esc(t.hubClusterDomainsTitle) + ' (' + domains.length + ')</div>' + domainsHtml + '</div>' +
      '<div><div class="item-title" style="margin-bottom:6px">' + esc(t.hubClusterNodesTitle) + ' (' + endpoints.length + ')</div>' + nodesHtml + '</div>';
  }

  var hubModalLoadSeq = 0;

  async function refreshHubClusterEndpointsModal() {
    var targetHubID = activeHubModal.hubID;
    if (!targetHubID) return;
    var seq = ++hubModalLoadSeq;
    var body = $id('hubClusterEndpointsModalBody');
    if (body) body.innerHTML = '<div class="hint">' + esc(T().hubClusterLoading) + '</div>';
    try {
      var data = await global.api('/api/admin/hubs/' + encodeURIComponent(targetHubID) + '/cluster/endpoints');
      if (seq !== hubModalLoadSeq || activeHubModal.hubID !== targetHubID) return;
      renderHubClusterModalBody(data || {});
    } catch (err) {
      if (seq !== hubModalLoadSeq || activeHubModal.hubID !== targetHubID) return;
      if (body) body.innerHTML = '<div class="hint">' + esc((err && err.message) || String(err)) + '</div>';
    }
  }

  async function openHubClusterEndpointsModal(hubID, hubName) {
    closeHubClusterEndpointsModal();
    activeHubModal = { hubID: String(hubID || ''), hubName: String(hubName || hubID || '') };
    var t = T();
    var overlay = document.createElement('div');
    overlay.id = 'hubClusterEndpointsModalOverlay';
    overlay.className = 've-auth-overlay';
    overlay.innerHTML =
      '<div class="ve-auth-dialog" role="dialog" aria-modal="true" style="max-width:920px;width:94vw;max-height:85vh;overflow-y:auto">' +
        '<div class="head" style="margin-bottom:12px"><div>' +
          '<h3 style="margin:0">' + esc(t.hubClusterModalTitle) + '</h3>' +
          '<div class="item-meta mono">' + esc(activeHubModal.hubName + ' (' + activeHubModal.hubID + ')') + '</div>' +
        '</div><div class="actions">' +
          '<button type="button" class="btn-ghost" onclick="refreshHubClusterEndpointsModal()">' + esc(t.refresh) + '</button>' +
          '<button type="button" class="btn-secondary" onclick="closeHubClusterEndpointsModal()">' + esc(t.closeBtn) + '</button>' +
        '</div></div>' +
        '<div id="hubClusterEndpointsModalBody"><div class="hint">' + esc(t.hubClusterLoading) + '</div></div>' +
      '</div>';
    overlay.addEventListener('click', function (e) {
      if (e.target === overlay) closeHubClusterEndpointsModal();
    });
    hubModalKeydownHandler = function (e) {
      if (e.key === 'Escape') {
        e.preventDefault();
        closeHubClusterEndpointsModal();
      }
    };
    document.addEventListener('keydown', hubModalKeydownHandler);
    document.body.appendChild(overlay);
    await refreshHubClusterEndpointsModal();
  }

  async function toggleHubClusterNodeDrain(hubID, nodeID, draining) {
    var t = T();
    if (!global.confirm(draining ? t.hubClusterDrainConfirm : t.hubClusterUndrainConfirm)) return;
    try {
      await global.api(
        '/api/admin/hubs/' + encodeURIComponent(hubID) + '/cluster/nodes/' + encodeURIComponent(nodeID) + '/drain',
        { method: 'POST', body: JSON.stringify({ draining: !!draining }) }
      );
      notify(t.hubClusterDrainUpdated, 'success');
      await refreshHubClusterEndpointsModal();
    } catch (err) {
      notify((err && err.message) || String(err), 'error');
    }
  }

  global.loadHubCenterUnifiedCluster = loadHubCenterUnifiedCluster;
  global.saveHCUnifiedClusterConfig = saveHCUnifiedClusterConfig;
  global.exportHCClusterJoinBundle = exportHCClusterJoinBundle;
  global.copyHCClusterJoinBundle = copyHCClusterJoinBundle;
  global.applyHCClusterJoinBundle = applyHCClusterJoinBundle;
  global.triggerHCClusterLiveJoin = triggerHCClusterLiveJoin;
  global.drainHCClusterNode = drainHCClusterNode;
  global.openHubClusterEndpointsModal = openHubClusterEndpointsModal;
  global.refreshHubClusterEndpointsModal = refreshHubClusterEndpointsModal;
  global.closeHubClusterEndpointsModal = closeHubClusterEndpointsModal;
  global.toggleHubClusterNodeDrain = toggleHubClusterNodeDrain;
  global.hubClusterButtonLabel = function () { return T().hubClusterBtn; };
})(window);
