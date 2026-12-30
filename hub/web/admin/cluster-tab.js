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
    busyAction: '',
    activeSubtab: 'overview',
    dirty: false,
    autoRefresh: false,
    nodeFilter: '',
    configData: null,
    statusData: null,
    joinBundleText: '',
    error: ''
  };

  var autoRefreshTimer = null;
  var loadSeq = 0;
  var statusSeq = 0;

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
      retryBtn: zh('Retry', '\u91cd\u8bd5'),
      updatedAt: zh('Updated', '\u66f4\u65b0\u4e8e'),
      autoRefreshOn: zh('Auto 10s: ON', '\u81ea\u52a8\u5237\u65b0: \u5f00'),
      autoRefreshOff: zh('Auto 10s: OFF', '\u81ea\u52a8\u5237\u65b0: \u5173'),
      clickToCopy: zh('Click to copy', '\u70b9\u51fb\u590d\u5236'),
      copied: zh('Copied to clipboard', '\u5df2\u590d\u5236\u5230\u526a\u8d34\u677f'),

      subtabOverview: zh('Topology & Status', '\u62d3\u6251\u4e0e\u72b6\u6001'),
      subtabOnboard: zh('New-Node Onboarding', '\u65b0\u8282\u70b9\u5165\u7fa4'),
      subtabConfig: zh('Cluster Configuration', '\u96c6\u7fa4\u914d\u7f6e'),

      statusLabel: zh('Runtime State', '\u8fd0\u884c\u72b6\u6001'),
      roleShardLabel: zh('Node / Role / Shard', '\u8282\u70b9 / \u89d2\u8272 / \u5206\u7247'),
      routableLabel: zh('Routing & Score', '\u8def\u7531\u4e0e\u8bc4\u5206'),
      membersLabel: zh('Cluster Members', '\u96c6\u7fa4\u6210\u5458\u6570'),
      leasesLabel: zh('Held Quorum Leases', '\u6301\u6709\u79df\u7ea6\u6570'),
      routableYes: zh('Routable', '\u53ef\u8def\u7531'),
      routableNo: zh('Unroutable', '\u4e0d\u53ef\u8def\u7531'),
      activeConnsNote: zh('Active Conns', '\u6d3b\u8dc3\u8fde\u63a5'),
      quorumActiveNote: zh('Quorum active', '\u4ef2\u88c1\u79df\u7ea6\u8fd0\u884c\u4e2d'),
      standaloneNote: zh('Standalone mode', '\u5355\u673a\u6a21\u5f0f'),
      healthyNodesNote: zh('healthy', '\u5065\u5eb7'),
      drainingNodesNote: zh('draining', '\u6458\u6d41\u4e2d'),
      clusterChipLabel: zh('Cluster', '\u96c6\u7fa4'),
      nodeChipLabel: zh('Node', '\u8282\u70b9'),
      shardChipLabel: zh('Shard', '\u5206\u7247'),

      restartPendingTitle: zh('Configuration Pending Restart', '\u914d\u7f6e\u5df2\u4fdd\u5b58\uff0c\u7b49\u5f85\u91cd\u542f\u751f\u6548'),
      restartPendingBanner: zh(
        'Saved cluster configuration differs from the running process. Restart Hub to apply changes.',
        '\u5df2\u4fdd\u5b58\u7684\u96c6\u7fa4\u914d\u7f6e\u4e0e\u5f53\u524d\u8fd0\u884c\u8fdb\u7a0b\u4e0d\u4e00\u81f4\uff0c\u8bf7\u91cd\u542f Hub \u8fdb\u7a0b\u4f7f\u5176\u751f\u6548\u3002'
      ),
      goToConfigBtn: zh('Open Configuration', '\u524d\u5f80\u914d\u7f6e'),
      goToOnboardBtn: zh('Join Existing Cluster', '\u52a0\u5165\u5df2\u6709\u96c6\u7fa4'),

      onboardExportTitle: zh('Export Join Bundle (Existing Node)', '\u5bfc\u51fa\u52a0\u5165\u51ed\u8bc1\uff08\u5df2\u6709\u8282\u70b9\uff09'),
      onboardExportDesc: zh(
        'Generate a one-click JSON bundle containing shared Cluster ID, Secret, Seed URLs, Domains, and Witness settings.',
        '\u4e00\u952e\u751f\u6210\u5305\u542b\u96c6\u7fa4 ID\u3001\u5171\u4eab\u5bc6\u94a5\u3001\u79cd\u5b50\u5730\u5740\u3001\u591a\u57df\u540d\u4e0e Witness \u53c2\u6570\u7684\u52a0\u5165\u51ed\u8bc1\u3002'
      ),
      onboardJoinTitle: zh('Join Existing Cluster (New Machine)', '\u52a0\u5165\u5df2\u6709\u96c6\u7fa4\uff08\u65b0\u673a\u5668\uff09'),
      onboardJoinDesc: zh(
        'Paste a Join Bundle exported from an existing node to auto-fill all shared settings and jump straight to review.',
        '\u7c98\u8d34\u4ece\u5df2\u6709\u8282\u70b9\u5bfc\u51fa\u7684\u52a0\u5165\u51ed\u8bc1 JSON\uff0c\u4e00\u952e\u586b\u5145\u5171\u4eab\u914d\u7f6e\u5e76\u8df3\u8f6c\u6838\u5bf9\u3002'
      ),
      onboardStep1: zh('Save cluster_id & cluster_secret on the primary node first.', '\u5148\u5728\u4e3b\u8282\u70b9\u914d\u7f6e\u5e76\u4fdd\u5b58 cluster_id \u4e0e\u5171\u4eab\u5bc6\u94a5\u3002'),
      onboardStep2: zh('Click "Generate Join Bundle" and copy the JSON payload securely.', '\u70b9\u51fb\u201c\u751f\u6210\u52a0\u5165\u51ed\u8bc1\u201d\u5e76\u5b89\u5168\u590d\u5236 JSON \u5185\u5bb9\u3002'),
      onboardStep3: zh('Paste on the new Hub, verify its Node ID & URLs, then Save & Restart.', '\u5728\u65b0 Hub \u7c98\u8d34\u89e3\u6790\uff0c\u786e\u8ba4\u672c\u673a Node ID \u548c\u5730\u5740\u540e\u201c\u4fdd\u5b58\u5e76\u91cd\u542f\u201d\u3002'),
      bundleSecurityHint: zh('Contains cluster_secret. Share only over a trusted channel.', '\u5305\u542b\u96c6\u7fa4\u5171\u4eab\u5bc6\u94a5\uff0c\u8bf7\u4ec5\u901a\u8fc7\u53ef\u4fe1\u901a\u9053\u4f20\u8f93\u3002'),
      exportBundleBtn: zh('Generate Join Bundle', '\u751f\u6210\u52a0\u5165\u51ed\u8bc1'),
      exportingBtn: zh('Generating...', '\u751f\u6210\u4e2d...'),
      copyBundleBtn: zh('Copy Bundle', '\u590d\u5236\u51ed\u8bc1'),
      clearBundleBtn: zh('Clear', '\u6e05\u7a7a'),
      bundleCopied: zh('Join bundle copied to clipboard', '\u52a0\u5165\u51ed\u8bc1\u5df2\u590d\u5236\u5230\u526a\u8d34\u677f'),
      bundleGenerated: zh('Join bundle generated. Click "Copy Bundle" to copy.', '\u52a0\u5165\u51ed\u8bc1\u5df2\u751f\u6210\uff0c\u8bf7\u70b9\u51fb\u201c\u590d\u5236\u51ed\u8bc1\u201d\u624b\u52a8\u590d\u5236\u3002'),
      pasteBundleLabel: zh('Paste Join Bundle JSON', '\u7c98\u8d34\u52a0\u5165\u51ed\u8bc1 JSON'),
      pasteBundlePlaceholder: '{"version":1,"cluster_id":"...","cluster_secret":"...","seed_urls":["https://hub1.example.com"]}',
      applyBundleBtn: zh('Parse & Auto-Fill Config', '\u4e00\u952e\u89e3\u6790\u5e76\u586b\u5145\u914d\u7f6e'),
      bundleApplied: zh('Join bundle applied. Verify Node ID & URLs below, then Save & Restart.', '\u5df2\u81ea\u52a8\u586b\u5145\u96c6\u7fa4\u53c2\u6570\u3002\u8bf7\u786e\u8ba4\u672c\u673a\u8282\u70b9 ID \u548c\u5730\u5740\u540e\u70b9\u51fb\u201c\u4fdd\u5b58\u5e76\u91cd\u542f\u751f\u6548\u201d\u3002'),
      bundleInvalid: zh('Invalid join bundle JSON (cluster_id and cluster_secret are required)', '\u52a0\u5165\u51ed\u8bc1 JSON \u65e0\u6548\uff08\u9700\u5305\u542b cluster_id \u548c cluster_secret\uff09'),

      liveJoinTitle: zh('Live Seed-Join (Running Cluster)', '\u52a8\u6001\u79cd\u5b50\u5165\u7fa4\uff08\u8fd0\u884c\u65f6\uff09'),
      liveJoinDesc: zh('Pull live topology and synchronize membership immediately from a seed node.', '\u7acb\u5373\u4ece\u79cd\u5b50\u8282\u70b9\u62c9\u53d6\u5b9e\u65f6\u62d3\u6251\u5e76\u540c\u6b65\u96c6\u7fa4\u6210\u5458\u3002'),
      liveJoinBtn: zh('Live Seed-Join Now', '\u7acb\u5373\u62c9\u53d6\u5e76\u5165\u7fa4'),
      liveJoiningBtn: zh('Joining...', '\u5165\u7fa4\u4e2d...'),
      liveJoinSeedPlaceholder: zh('Seed node URL (e.g. https://hub1.example.com)', '\u79cd\u5b50\u8282\u70b9\u5730\u5740\uff08\u5982 https://hub1.example.com\uff09'),
      liveJoinNeedSeed: zh('Please enter a valid seed node URL first', '\u8bf7\u5148\u586b\u5199\u6709\u6548\u7684\u79cd\u5b50\u8282\u70b9\u5730\u5740'),
      liveJoinDone: zh('Seed-Join succeeded', '\u52a8\u6001\u5165\u7fa4\u6210\u529f'),
      liveJoinNotRunning: zh('Enable cluster mode and restart Hub first to use Live Seed-Join.', '\u8bf7\u5148\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f\u5e76\u91cd\u542f Hub\uff0c\u518d\u4f7f\u7528\u52a8\u6001\u79cd\u5b50\u5165\u7fa4\u3002'),

      drainBtn: zh('Graceful Drain', '\u4f18\u96c5\u6458\u6d41'),
      drainingBtn: zh('Draining...', '\u6458\u6d41\u4e2d...'),
      drainedBtn: zh('Drained', '\u5df2\u6458\u6d41'),
      drainConfirmTitle: zh('Confirm Graceful Drain', '\u786e\u8ba4\u4f18\u96c5\u6458\u6d41'),
      drainConfirmMsg: zh(
        'This will mark this node unroutable, release its Quorum Leases, flush pending CDC data, and disconnect WebSocket clients with close(1001) so they move to sibling nodes.',
        '\u6b64\u64cd\u4f5c\u5c06\u628a\u672c\u8282\u70b9\u6807\u8bb0\u4e3a\u4e0d\u53ef\u8def\u7531\u3001\u7acb\u5373\u91ca\u653e\u79df\u7ea6\u3001\u5237\u51fa\u5c3e\u90e8 CDC \u6570\u636e\uff0c\u5e76\u53d1\u9001 close(1001) \u5f15\u5bfc\u5ba2\u6237\u7aef\u5207\u6362\u5230\u5144\u5f1f\u8282\u70b9\u3002'
      ),
      drainDone: zh('Node drained cleanly', '\u672c\u8282\u70b9\u5df2\u5b8c\u6210\u4f18\u96c5\u6458\u6d41'),

      configTitle: zh('Cluster Configuration', '\u96c6\u7fa4\u914d\u7f6e'),
      configDesc: zh('Persisted atomically to config.yaml. Restart Hub after enabling or changing topology.', '\u539f\u5b50\u5199\u5165 config.yaml\uff0c\u542f\u7528\u6216\u4fee\u6539\u62d3\u6251\u540e\u91cd\u542f Hub \u751f\u6548\u3002'),
      enabledLabel: zh('Enable Cluster Mode', '\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f'),
      enabledDesc: zh('Participate in horizontal sharding, quorum leases, and peer CDC replication.', '\u5f00\u542f\u6a2a\u5411\u5206\u7247\u3001\u4ef2\u88c1\u79df\u7ea6\u4e0e\u8282\u70b9\u95f4 CDC \u5b9e\u65f6\u540c\u6b65\u3002'),

      secIdentity: zh('Identity & Topology', '\u8eab\u4efd\u4e0e\u62d3\u6251'),
      secNetwork: zh('Network & Multi-Domain', '\u7f51\u7edc\u4e0e\u591a\u57df\u540d'),
      secSecurity: zh('Security & 2-Node Witness', '\u5b89\u5168\u5bc6\u94a5\u4e0e\u53cc\u8282\u70b9\u88c1\u51b3'),
      secAdvanced: zh('Advanced Tuning (Optional)', '\u9ad8\u7ea7\u8c03\u4f18\u53c2\u6570\uff08\u53ef\u9009\uff09'),
      useSuggestedBtn: zh('Use Suggested URLs', '\u586b\u5165\u63a8\u8350\u5730\u5740'),
      genNodeIDBtn: zh('Generate', '\u968f\u673a\u751f\u6210'),

      clusterIDLabel: zh('Cluster ID', '\u96c6\u7fa4 ID (cluster_id)'),
      nodeIDLabel: zh('Node ID', '\u672c\u673a\u8282\u70b9 ID (node_id)'),
      nodeNameLabel: zh('Node Display Name', '\u8282\u70b9\u663e\u793a\u540d\u79f0'),
      shardIDLabel: zh('Shard ID', '\u5206\u7247 ID (shard_id)'),
      roleLabel: zh('Node Role', '\u8282\u70b9\u89d2\u8272 (role)'),
      maxConnsLabel: zh('Max Connections', '\u6700\u5927\u8fde\u63a5\u6570'),
      advertiseURLLabel: zh('Internal Advertise URL', '\u8282\u70b9\u95f4\u901a\u4fe1\u5730\u5740 (advertise_url)'),
      publicURLLabel: zh('Node Public URL', '\u672c\u8282\u70b9\u516c\u7f51\u5730\u5740 (public_url)'),
      canonicalURLLabel: zh('Canonical Cluster URL', '\u96c6\u7fa4\u7edf\u4e00\u4e3b\u57df\u540d (canonical_public_url)'),
      publicDomainsLabel: zh('Cluster Public Domains (one per line)', '\u96c6\u7fa4\u591a\u57df\u540d\u5217\u8868\uff08\u6bcf\u884c\u4e00\u4e2a\uff09'),
      seedURLsLabel: zh('Seed Node URLs (one per line)', '\u79cd\u5b50\u8282\u70b9\u5730\u5740\uff08\u6bcf\u884c\u4e00\u4e2a\uff09'),
      clusterSecretLabel: zh('Cluster Shared Secret', '\u96c6\u7fa4\u5171\u4eab\u5bc6\u94a5 (cluster_secret)'),
      clusterSecretKeepHint: zh('Configured. Leave blank to keep existing.', '\u5df2\u914d\u7f6e\u5bc6\u94a5\uff0c\u7559\u7a7a\u5219\u4fdd\u7559\u73b0\u6709\u5bc6\u94a5'),
      secretConfiguredBadge: zh('Configured', '\u5df2\u914d\u7f6e'),
      secretMissingBadge: zh('Not Set', '\u672a\u914d\u7f6e'),
      generateSecretLabel: zh('Auto-generate 256-bit secret on save (if empty)', '\u4fdd\u5b58\u65f6\u82e5\u4e3a\u7a7a\u5219\u81ea\u52a8\u751f\u6210 256-bit \u5bc6\u94a5'),
      witnessURLLabel: zh('2-Node Witness URL (Optional)', '\u53cc\u8282\u70b9\u88c1\u51b3 Witness URL\uff08\u53ef\u9009\uff09'),
      witnessTokenLabel: zh('Witness Auth Token (Optional)', 'Witness \u9274\u6743\u4ee4\u724c\uff08\u53ef\u9009\uff09'),
      selfFQDNLabel: zh('Self FQDN (Optional)', '\u672c\u673a FQDN\uff08\u53ef\u9009\uff09'),
      pullIntervalLabel: zh('CDC Pull Interval (ms)', 'CDC \u62c9\u53d6\u95f4\u9694 (ms)'),
      pullBatchLabel: zh('CDC Pull Batch Size', 'CDC \u5355\u6279\u6761\u6570'),
      leaseTTLLabel: zh('Quorum Lease TTL (ms)', '\u79df\u7ea6 TTL (ms)'),
      replFactorLabel: zh('Blob Replication Factor', 'Blob \u526f\u672c\u6570'),

      unsavedChanges: zh('Unsaved changes', '\u6709\u672a\u4fdd\u5b58\u7684\u66f4\u6539'),
      resetBtn: zh('Reset', '\u91cd\u7f6e'),
      saveBtn: zh('Save Configuration', '\u4fdd\u5b58\u914d\u7f6e'),
      savingBtn: zh('Saving...', '\u4fdd\u5b58\u4e2d...'),
      saveRestartBtn: zh('Save & Restart Hub', '\u4fdd\u5b58\u5e76\u91cd\u542f\u751f\u6548'),
      restartingBtn: zh('Restarting...', '\u91cd\u542f\u4e2d...'),
      saveRestartConfirmTitle: zh('Save & Restart Hub?', '\u4fdd\u5b58\u5e76\u91cd\u542f Hub\uff1f'),
      saveRestartConfirmMsg: zh(
        'Hub will save config.yaml and restart immediately to apply cluster settings. On Windows, restart manually if the process exits.',
        'Hub \u5c06\u5199\u5165 config.yaml \u5e76\u7acb\u5373\u91cd\u542f\u4ee5\u5e94\u7528\u96c6\u7fa4\u914d\u7f6e\uff08Windows \u73af\u5883\u9000\u51fa\u540e\u8bf7\u7531\u5b88\u62a4\u8fdb\u7a0b\u6216\u624b\u52a8\u62c9\u8d77\uff09\u3002'
      ),
      savedOk: zh('Cluster configuration saved', '\u96c6\u7fa4\u914d\u7f6e\u5df2\u4fdd\u5b58'),
      savedWithSecretOk: zh('Cluster configuration saved and 256-bit secret generated', '\u96c6\u7fa4\u914d\u7f6e\u5df2\u4fdd\u5b58\uff0c\u5e76\u5df2\u81ea\u52a8\u751f\u6210 256-bit \u5171\u4eab\u5bc6\u94a5'),
      restartingOk: zh('Saved! Hub is restarting...', '\u5df2\u4fdd\u5b58\uff0cHub \u6b63\u5728\u91cd\u542f...'),
      suggestedApplied: zh('Suggested URLs filled in', '\u5df2\u586b\u5165\u63a8\u8350\u5730\u5740'),
      formResetDone: zh('Form reset to saved configuration', '\u5df2\u91cd\u7f6e\u4e3a\u5df2\u4fdd\u5b58\u7684\u914d\u7f6e'),

      errClusterIDRequired: zh('Cluster ID is required when Cluster Mode is enabled', '\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f\u65f6\u5fc5\u987b\u586b\u5199\u96c6\u7fa4 ID'),
      errNodeIDRequired: zh('Node ID is required when Cluster Mode is enabled', '\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f\u65f6\u5fc5\u987b\u586b\u5199\u672c\u673a\u8282\u70b9 ID'),
      errSecretRequired: zh('Provide a Cluster Shared Secret or enable Auto-generate', '\u8bf7\u586b\u5199\u96c6\u7fa4\u5171\u4eab\u5bc6\u94a5\uff0c\u6216\u52fe\u9009\u81ea\u52a8\u751f\u6210\u5bc6\u94a5'),
      errInvalidURL: zh('must be a valid http:// or https:// URL', '\u5fc5\u987b\u662f\u6709\u6548\u7684 http:// \u6216 https:// \u5730\u5740'),

      nodesTitle: zh('Live Cluster Nodes', '\u96c6\u7fa4\u8282\u70b9\u62d3\u6251'),
      nodesDesc: zh('Real-time membership directory, roles, routing status, and peer circuit breakers.', '\u5b9e\u65f6\u5c55\u793a\u96c6\u7fa4\u6210\u5458\u3001\u89d2\u8272\u5206\u7247\u3001\u8fd0\u884c\u72b6\u6001\u4e0e\u8282\u70b9\u95f4\u7194\u65ad\u5668\u3002'),
      nodesFilterPlaceholder: zh('Filter node ID, shard, URL...', '\u7b5b\u9009\u8282\u70b9 ID\u3001\u5206\u7247\u3001\u5730\u5740...'),
      noNodesTitle: zh('Running in Standalone Mode', '\u5f53\u524d\u5904\u4e8e\u5355\u673a\u6a21\u5f0f\u6216\u6682\u65e0\u8282\u70b9'),
      noNodes: zh('No cluster nodes discovered yet. Enable Cluster Mode in Configuration or paste a Join Bundle to join an existing cluster.', '\u6682\u65e0\u96c6\u7fa4\u8282\u70b9\u3002\u60a8\u53ef\u5728\u201c\u96c6\u7fa4\u914d\u7f6e\u201d\u4e2d\u542f\u7528\u96c6\u7fa4\u6a21\u5f0f\uff0c\u6216\u5728\u201c\u65b0\u8282\u70b9\u5165\u7fa4\u201d\u7c98\u8d34\u52a0\u5165\u51ed\u8bc1\u3002'),
      noMatchingNodes: zh('No nodes match the current filter.', '\u6ca1\u6709\u5339\u914d\u5f53\u524d\u7b5b\u9009\u6761\u4ef6\u7684\u8282\u70b9\u3002'),
      selfTag: zh('SELF', '\u672c\u673a'),
      colNode: zh('Node', '\u8282\u70b9'),
      colShard: zh('Shard', '\u5206\u7247'),
      colRole: zh('Role', '\u89d2\u8272'),
      colState: zh('State', '\u72b6\u6001'),
      colPriority: zh('Priority', '\u4f18\u5148\u7ea7'),
      colAdvertise: zh('Advertise URL', '\u5185\u7f51\u901a\u4fe1\u5730\u5740'),
      colPublic: zh('Public URL', '\u516c\u7f51\u8bbf\u95ee\u5730\u5740'),
      colCircuit: zh('Circuit', '\u7194\u65ad\u72b6\u6001'),

      leasesTitle: zh('Held Quorum Leases', '\u672c\u8282\u70b9\u6301\u6709\u7684\u4ef2\u88c1\u79df\u7ea6'),
      leasesDesc: zh('Active monotonic-clock leases protected by fencing tokens.', '\u7531\u5355\u8c03\u65f6\u949f\u4e0e Fencing Token \u4fdd\u62a4\u7684\u6d3b\u8dc3\u5206\u5e03\u5f0f\u79df\u7ea6\u3002'),
      noLeases: zh('No quorum leases are currently held by this node.', '\u672c\u8282\u70b9\u5f53\u524d\u672a\u6301\u6709\u4efb\u4f55\u79df\u7ea6\u3002'),
      colLeaseKey: zh('Lease Key', '\u79df\u7ea6\u952e'),
      colFencingToken: zh('Fencing Token', 'Fencing Token'),
      colTTL: zh('TTL', '\u6709\u6548\u671f'),
      incarnationsLabel: zh('DB Incarnations', '\u6570\u636e\u5e93\u4ee3\u6b21 (Incarnations)'),

      syncGapsTitle: zh('CDC Sync Gaps Detected', '\u68c0\u6d4b\u5230 CDC \u540c\u6b65\u65ad\u5c42'),
      syncGapsDesc: zh('One or more peers reported lag or missing WAL segments. Check peer connectivity.', '\u90e8\u5206\u8282\u70b9\u5b58\u5728\u540c\u6b65\u5ef6\u8fdf\u6216\u65e5\u5fd7\u65ad\u5c42\uff0c\u8bf7\u68c0\u67e5\u8282\u70b9\u95f4\u7f51\u7edc\u8fde\u901a\u6027\u3002')
    };
  }

  function roleLabel(role) {
    var r = String(role || 'active').toLowerCase();
    var map = {
      active: zh('active (Primary / Serving)', 'active\uff08\u4e3b\u670d\u52a1\u8282\u70b9\uff09'),
      standby: zh('standby (Hot Replica)', 'standby\uff08\u70ed\u5907\u526f\u672c\uff09'),
      gateway_edge: zh('gateway_edge (Edge Gateway)', 'gateway_edge\uff08\u8fb9\u7f18\u7f51\u5173\uff09'),
      worker: zh('worker (Compute Worker)', 'worker\uff08\u5de5\u4f5c\u8282\u70b9\uff09'),
      witness: zh('witness (Quorum Arbiter)', 'witness\uff08\u88c1\u51b3\u89c1\u8bc1\u8282\u70b9\uff09')
    };
    return map[r] || r;
  }

  function roleShortLabel(role) {
    var r = String(role || 'active').toLowerCase();
    var map = {
      active: zh('Active', '\u4e3b\u8282\u70b9'),
      standby: zh('Standby', '\u70ed\u5907'),
      gateway_edge: zh('Edge', '\u8fb9\u7f18\u7f51\u5173'),
      worker: zh('Worker', '\u5de5\u4f5c\u8282\u70b9'),
      witness: zh('Witness', '\u88c1\u51b3\u8282\u70b9')
    };
    return map[r] || r;
  }

  function stateMeta(rawState, draining) {
    var s = String(rawState || 'disabled').toLowerCase();
    if (draining || s === 'draining') {
      return { text: zh('Draining', '\u6458\u6d41\u4e2d'), tone: 'is-warn' };
    }
    if (s === 'active' || s === 'serving' || s === 'healthy' || s === 'ready') {
      return { text: zh('Active', '\u8fd0\u884c\u4e2d'), tone: 'is-ok' };
    }
    if (s === 'joining' || s === 'syncing' || s === 'booting' || s === 'starting') {
      return { text: zh('Joining', '\u5165\u7fa4\u540c\u6b65\u4e2d'), tone: 'is-info' };
    }
    if (s === 'degraded' || s === 'suspect') {
      return { text: zh('Degraded', '\u964d\u7ea7'), tone: 'is-warn' };
    }
    if (s === 'isolated' || s === 'down' || s === 'failed' || s === 'dead' || s === 'unhealthy') {
      return { text: zh('Isolated', '\u5df2\u9694\u79bb'), tone: 'is-danger' };
    }
    if (s === 'disabled' || s === 'standalone') {
      return { text: zh('Standalone', '\u5355\u673a\u6a21\u5f0f'), tone: '' };
    }
    return { text: rawState || '-', tone: '' };
  }

  function circuitMeta(cb) {
    var c = String(cb || '-').toLowerCase();
    if (c === 'self') return { text: zh('Self', '\u672c\u673a'), tone: 'is-info' };
    if (c === 'closed' || c === 'ok' || c === 'healthy') return { text: zh('Closed', '\u6b63\u5e38'), tone: 'is-ok' };
    if (c === 'half_open' || c === 'half-open') return { text: zh('Half-Open', '\u534a\u5f00\u63a2\u6d4b'), tone: 'is-warn' };
    if (c === 'open' || c === 'tripped') return { text: zh('Open', '\u5df2\u7194\u65ad'), tone: 'is-danger' };
    return { text: cb || '-', tone: '' };
  }

  function formatTime(iso) {
    if (!iso) return '';
    try {
      var d = new Date(iso);
      if (isNaN(d.getTime())) return '';
      var hh = String(d.getHours()).padStart(2, '0');
      var mm = String(d.getMinutes()).padStart(2, '0');
      var ss = String(d.getSeconds()).padStart(2, '0');
      return hh + ':' + mm + ':' + ss;
    } catch (_) {
      return '';
    }
  }

  function splitLines(val) {
    return String(val || '').split(/[\n,]/).map(function(s) { return s.trim(); }).filter(Boolean);
  }

  function randomNodeSuffix() {
    return (Math.random().toString(36) + '0000').slice(2, 6);
  }

  function isValidHTTPURL(raw) {
    var s = String(raw || '').trim();
    if (!s) return true;
    try {
      var u = new URL(s);
      return (u.protocol === 'http:' || u.protocol === 'https:') && !!u.hostname;
    } catch (_) {
      return false;
    }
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

  function isTabVisible() {
    var sec = $id('tab-cluster');
    return !!(sec && sec.classList && sec.classList.contains('active') && !document.hidden);
  }

  function syncDirtyIndicators() {
    var dot = $id('clusterConfigDirtyDot');
    var pill = $id('clusterFooterDirtyPill');
    var resetBtn = $id('clusterResetFormBtn');
    if (dot) dot.classList.toggle('is-visible', !!state.dirty);
    if (pill) pill.classList.toggle('is-visible', !!state.dirty);
    if (resetBtn) resetBtn.disabled = !state.dirty || !!state.busyAction;
  }

  function markDirty(flag) {
    state.dirty = !!flag;
    syncDirtyIndicators();
  }

  function isNodeDraining(st) {
    return !!(st && (st.draining || String(st.state || '').toLowerCase() === 'draining'));
  }

  function syncBusyButtons() {
    var t = T();
    var busy = state.busyAction;
    var cfgWrap = state.configData || {};
    var st = state.statusData || {};
    var runtimeEnabled = !!cfgWrap.runtime_enabled || !!st.enabled;
    var alreadyDraining = isNodeDraining(st);
    var saveBtn = $id('clusterSaveBtn');
    var restartBtn = $id('clusterSaveRestartBtn');
    var bannerRestartBtn = $id('clusterBannerRestartBtn');
    var exportBtn = $id('clusterExportBundleBtn');
    var liveJoinBtn = $id('clusterLiveJoinBtn');
    var liveJoinSeed = $id('clusterLiveJoinSeed');
    var drainBtn = $id('clusterDrainBtn');
    var refreshBtn = $id('clusterRefreshBtn');
    if (saveBtn) {
      saveBtn.disabled = !!busy;
      saveBtn.textContent = busy === 'save' ? t.savingBtn : t.saveBtn;
    }
    if (restartBtn) {
      restartBtn.disabled = !!busy;
      restartBtn.textContent = busy === 'restart' ? t.restartingBtn : t.saveRestartBtn;
    }
    if (bannerRestartBtn) {
      bannerRestartBtn.disabled = !!busy;
      bannerRestartBtn.textContent = busy === 'restart' ? t.restartingBtn : t.saveRestartBtn;
    }
    if (exportBtn) {
      exportBtn.disabled = !!busy;
      exportBtn.textContent = busy === 'export' ? t.exportingBtn : t.exportBundleBtn;
    }
    if (liveJoinSeed) {
      liveJoinSeed.disabled = !runtimeEnabled || !!busy;
    }
    if (liveJoinBtn) {
      liveJoinBtn.disabled = !runtimeEnabled || !!busy;
      liveJoinBtn.textContent = busy === 'join' ? t.liveJoiningBtn : t.liveJoinBtn;
    }
    if (drainBtn) {
      drainBtn.disabled = !!busy || alreadyDraining;
      drainBtn.textContent = busy === 'drain' ? t.drainingBtn : (alreadyDraining ? t.drainedBtn : t.drainBtn);
    }
    if (refreshBtn) {
      refreshBtn.disabled = !!state.loading || !!busy;
    }
    syncDirtyIndicators();
  }

  function renderMetaChip(label, val, copyHint) {
    if (val && val !== '-') {
      return '<button type="button" class="cl-meta-chip is-copyable" data-copy="' + esc(val) + '" title="' + esc(copyHint) + '" onclick="copyHubClusterText(this)">' +
        '<span class="cl-meta-chip-label">' + esc(label) + '</span>' +
        '<span class="cl-meta-chip-val">' + esc(val) + '</span>' +
      '</button>';
    }
    return '<span class="cl-meta-chip">' +
      '<span class="cl-meta-chip-label">' + esc(label) + '</span>' +
      '<span class="cl-meta-chip-val">-</span>' +
    '</span>';
  }

  function buildHeroHtml(cfgWrap, cfg, st, runtimeEnabled, t) {
    var sm = stateMeta(st.state || (runtimeEnabled ? 'active' : 'disabled'), st.draining);
    var cid = st.cluster_id || cfg.cluster_id || '-';
    var nid = st.node_id || cfg.node_id || '-';
    var sid = st.shard_id || cfg.shard_id || 'shard-0';
    var ts = formatTime(st.generated_at);

    return '<div class="cl-hero">' +
      '<div class="cl-hero-main">' +
        '<span class="cl-status-pill ' + sm.tone + '"><span class="cl-status-dot"></span>' + esc(sm.text) + '</span>' +
        renderMetaChip(t.clusterChipLabel, cid, t.clickToCopy) +
        renderMetaChip(t.nodeChipLabel, nid, t.clickToCopy) +
        '<span class="cl-meta-chip">' +
          '<span class="cl-meta-chip-label">' + esc(t.shardChipLabel) + '</span>' +
          '<span class="cl-meta-chip-val">' + esc(sid) + '</span>' +
        '</span>' +
      '</div>' +
      '<div class="cl-hero-actions">' +
        (ts ? '<span class="cl-timestamp">' + esc(t.updatedAt) + ' ' + esc(ts) + '</span>' : '') +
        '<button type="button" class="cl-poll-toggle' + (state.autoRefresh ? ' is-on' : '') + '" onclick="toggleHubClusterAutoRefresh()" aria-pressed="' + (state.autoRefresh ? 'true' : 'false') + '">' +
          '<span class="cl-poll-dot"></span>' + esc(state.autoRefresh ? t.autoRefreshOn : t.autoRefreshOff) +
        '</button>' +
        (runtimeEnabled
          ? '<button id="clusterDrainBtn" type="button" class="btn-danger" onclick="drainHubClusterNode()">' + esc(t.drainBtn) + '</button>'
          : '') +
      '</div>' +
    '</div>';
  }

  function buildBannersHtml(cfgWrap, st, t) {
    var parts = [];
    if (state.error) {
      parts.push(
        '<div class="cl-alert cl-alert-danger">' +
          '<div class="cl-alert-body"><div class="cl-alert-title">' + esc(t.loadFailed) + '</div><div>' + esc(state.error) + '</div></div>' +
          '<button type="button" class="btn-ghost" onclick="loadClusterTab()">' + esc(t.retryBtn) + '</button>' +
        '</div>'
      );
    }
    if (cfgWrap && cfgWrap.restart_pending) {
      parts.push(
        '<div class="cl-alert cl-alert-warn">' +
          '<div class="cl-alert-body"><div class="cl-alert-title">' + esc(t.restartPendingTitle) + '</div><div>' + esc(t.restartPendingBanner) + '</div></div>' +
          '<button id="clusterBannerRestartBtn" type="button" class="btn-primary" onclick="saveHubClusterConfig(true)">' + esc(t.saveRestartBtn) + '</button>' +
        '</div>'
      );
    }
    if (st && st.peer_sync_gaps && Object.keys(st.peer_sync_gaps).length > 0) {
      var gapPills = Object.keys(st.peer_sync_gaps).map(function(k) {
        return '<span class="cl-gap-pill">' + esc(k) + ': ' + esc(st.peer_sync_gaps[k]) + '</span>';
      }).join('');
      parts.push(
        '<div class="cl-alert cl-alert-warn">' +
          '<div class="cl-alert-body">' +
            '<div class="cl-alert-title">' + esc(t.syncGapsTitle) + '</div>' +
            '<div>' + esc(t.syncGapsDesc) + '</div>' +
            '<div class="cl-gap-list">' + gapPills + '</div>' +
          '</div>' +
        '</div>'
      );
    }
    return parts.join('');
  }

  function buildKpiHtml(cfgWrap, cfg, st, runtimeEnabled, t) {
    var sm = stateMeta(st.state || (runtimeEnabled ? 'active' : 'disabled'), st.draining);
    var score = Math.max(0, Math.min(100, Number(st.quality_score || 0)));
    var scoreTone = score >= 80 ? '' : (score >= 50 ? 'is-warn' : 'is-danger');
    var nodes = Array.isArray(st.nodes) ? st.nodes : [];
    var healthyCount = 0;
    var drainingCount = 0;
    nodes.forEach(function(n) {
      var ns = String(n.state || '').toLowerCase();
      if (n.draining || ns === 'draining') drainingCount += 1;
      else if (ns === 'active' || ns === 'serving' || ns === 'healthy' || ns === 'ready' || (!ns && n.enabled)) healthyCount += 1;
    });
    var memberNote = nodes.length > 0
      ? (healthyCount + ' ' + t.healthyNodesNote + (drainingCount > 0 ? ' / ' + drainingCount + ' ' + t.drainingNodesNote : ''))
      : (cfgWrap.config_path || 'config.yaml');
    var leases = Array.isArray(st.held_leases) ? st.held_leases : [];
    var nodeRole = roleShortLabel(st.role || cfg.role || 'active');
    var shardVal = st.shard_id || cfg.shard_id || 'shard-0';
    var nodeShardNote = (st.node_id || cfg.node_id || '-') + ' / ' + shardVal;
    var clusterNote = cfg.cluster_id || '-';
    var routableTone = st.routable ? 'is-accent' : (runtimeEnabled ? 'is-warn' : '');
    var membersTone = nodes.length === 0 ? '' : (healthyCount === 0 ? 'is-danger' : (healthyCount < nodes.length ? 'is-warn' : 'is-ok'));

    return '<div class="cl-kpi-grid">' +
      '<div class="cl-kpi ' + (sm.tone || '') + '">' +
        '<div class="cl-kpi-label">' + esc(t.statusLabel) + '</div>' +
        '<div class="cl-kpi-val">' + esc(sm.text) + '</div>' +
        '<div class="cl-kpi-note mono" title="' + esc(clusterNote) + '">' + esc(clusterNote) + '</div>' +
      '</div>' +
      '<div class="cl-kpi is-primary">' +
        '<div class="cl-kpi-label">' + esc(t.roleShardLabel) + '</div>' +
        '<div class="cl-kpi-val">' + esc(nodeRole) + '</div>' +
        '<div class="cl-kpi-note mono" title="' + esc(nodeShardNote) + '">' + esc(nodeShardNote) + '</div>' +
      '</div>' +
      '<div class="cl-kpi ' + routableTone + '">' +
        '<div class="cl-kpi-label">' + esc(t.routableLabel) + '</div>' +
        '<div class="cl-kpi-val">' + esc(st.routable ? t.routableYes : t.routableNo) + ' \u00b7 ' + esc(String(score)) + '</div>' +
        '<div class="cl-score-bar"><div class="cl-score-fill ' + scoreTone + '" style="width:' + score + '%"></div></div>' +
        '<div class="cl-kpi-note">' + esc(t.activeConnsNote) + ': ' + esc(String(st.active_conns || 0)) + '</div>' +
      '</div>' +
      '<div class="cl-kpi ' + membersTone + '">' +
        '<div class="cl-kpi-label">' + esc(t.membersLabel) + '</div>' +
        '<div class="cl-kpi-val">' + esc(String(nodes.length)) + '</div>' +
        '<div class="cl-kpi-note" title="' + esc(memberNote) + '">' + esc(memberNote) + '</div>' +
      '</div>' +
      '<div class="cl-kpi ' + (leases.length > 0 ? 'is-primary' : '') + '">' +
        '<div class="cl-kpi-label">' + esc(t.leasesLabel) + '</div>' +
        '<div class="cl-kpi-val">' + esc(String(leases.length)) + '</div>' +
        '<div class="cl-kpi-note">' + esc(runtimeEnabled ? t.quorumActiveNote : t.standaloneNote) + '</div>' +
      '</div>' +
    '</div>';
  }

  function renderNodesTable(status, t) {
    var nodes = (status && Array.isArray(status.nodes)) ? status.nodes : [];
    var circuits = (status && status.peer_circuits) ? status.peer_circuits : {};
    if (!nodes.length) {
      return '<div class="cl-empty">' +
        '<div class="cl-empty-icon" aria-hidden="true">' +
          '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' +
            '<circle cx="6" cy="6" r="3"></circle><circle cx="18" cy="6" r="3"></circle><circle cx="12" cy="18" r="3"></circle>' +
            '<path d="M8.6 7.5 15.4 7.5"></path><path d="M7.5 8.6 10.7 15.4"></path><path d="M16.5 8.6 13.3 15.4"></path>' +
          '</svg>' +
        '</div>' +
        '<div class="cl-empty-title">' + esc(t.noNodesTitle) + '</div>' +
        '<div class="cl-empty-desc">' + esc(t.noNodes) + '</div>' +
        '<div class="cl-empty-actions">' +
          '<button type="button" class="btn-primary" onclick="switchHubClusterSubtab(\'config\')">' + esc(t.goToConfigBtn) + '</button>' +
          '<button type="button" class="btn-ghost" onclick="switchHubClusterSubtab(\'onboard\')">' + esc(t.goToOnboardBtn) + '</button>' +
        '</div>' +
      '</div>';
    }
    var q = (nodes.length > 2) ? String(state.nodeFilter || '').trim().toLowerCase() : '';
    var filtered = q ? nodes.filter(function(n) {
      var hay = [n.node_id, n.node_name, n.shard_id, n.role, n.state, n.advertise_url, n.public_url].join(' ').toLowerCase();
      return hay.indexOf(q) >= 0;
    }) : nodes;

    if (!filtered.length) {
      return '<div class="cl-empty"><div class="cl-empty-desc">' + esc(t.noMatchingNodes) + '</div></div>';
    }

    var rows = filtered.map(function(n) {
      var isSelf = status && n.node_id === status.node_id;
      var cbRaw = circuits[n.node_id] || (isSelf ? 'self' : '-');
      var cb = circuitMeta(cbRaw);
      var sm = stateMeta(n.state, n.draining);
      var advUrl = n.advertise_url || '';
      var pubUrl = n.public_url || '';
      var seenTs = n.updated_at_ms ? formatTime(n.updated_at_ms) : '';
      var stateTitle = seenTs ? (t.updatedAt + ' ' + seenTs) : '';
      return '<tr class="' + (isSelf ? 'is-self' : '') + '">' +
        '<td>' +
          '<div class="cl-node-cell">' +
            '<span class="cl-node-id-row mono">' + esc(n.node_id) + (isSelf ? '<span class="cl-self-tag">' + esc(t.selfTag) + '</span>' : '') + '</span>' +
            (n.node_name ? '<span class="cl-node-sub">' + esc(n.node_name) + '</span>' : '') +
          '</div>' +
        '</td>' +
        '<td><span class="cl-pill no-dot">' + esc(n.shard_id || 'shard-0') + '</span></td>' +
        '<td><span class="cl-pill no-dot is-accent">' + esc(roleShortLabel(n.role || 'active')) + '</span></td>' +
        '<td><span class="cl-pill ' + sm.tone + '"' + (stateTitle ? ' title="' + esc(stateTitle) + '"' : '') + '>' + esc(sm.text) + '</span></td>' +
        '<td class="mono">' + esc(String(n.priority || 0)) + '</td>' +
        '<td>' + (advUrl ? '<button type="button" class="cl-url-copy" data-copy="' + esc(advUrl) + '" title="' + esc(advUrl) + '" onclick="copyHubClusterText(this)"><span>' + esc(advUrl) + '</span></button>' : '-') + '</td>' +
        '<td>' + (pubUrl ? '<button type="button" class="cl-url-copy" data-copy="' + esc(pubUrl) + '" title="' + esc(pubUrl) + '" onclick="copyHubClusterText(this)"><span>' + esc(pubUrl) + '</span></button>' : '-') + '</td>' +
        '<td><span class="cl-pill ' + cb.tone + '">' + esc(cb.text) + '</span></td>' +
      '</tr>';
    }).join('');

    return '<div class="cl-table-wrap"><table class="cl-table"><thead><tr>' +
      '<th>' + esc(t.colNode) + '</th>' +
      '<th>' + esc(t.colShard) + '</th>' +
      '<th>' + esc(t.colRole) + '</th>' +
      '<th>' + esc(t.colState) + '</th>' +
      '<th>' + esc(t.colPriority) + '</th>' +
      '<th>' + esc(t.colAdvertise) + '</th>' +
      '<th>' + esc(t.colPublic) + '</th>' +
      '<th>' + esc(t.colCircuit) + '</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>';
  }

  function renderLeasesTable(status, t) {
    var leases = (status && Array.isArray(status.held_leases)) ? status.held_leases : [];
    var inc = (status && status.db_incarnations && typeof status.db_incarnations === 'object') ? status.db_incarnations : null;
    var incKeys = inc ? Object.keys(inc) : [];

    var body = '';
    if (!leases.length) {
      body = '<div class="cl-empty" style="padding:18px 16px"><div class="cl-empty-desc">' + esc(t.noLeases) + '</div></div>';
    } else {
      var rows = leases.map(function(l) {
        var key = l.LeaseKey || l.lease_key || '';
        var tok = l.FencingToken || l.fencing_token || 0;
        var ttl = l.TTLMs || l.ttl_ms || 0;
        return '<tr>' +
          '<td class="mono">' + esc(key) + '</td>' +
          '<td class="mono">' + esc(String(tok)) + '</td>' +
          '<td class="mono">' + esc(String(ttl)) + ' ms</td>' +
        '</tr>';
      }).join('');
      body = '<div class="cl-table-wrap"><table class="cl-table"><thead><tr>' +
        '<th>' + esc(t.colLeaseKey) + '</th>' +
        '<th>' + esc(t.colFencingToken) + '</th>' +
        '<th>' + esc(t.colTTL) + '</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>';
    }

    if (incKeys.length > 0) {
      var chips = incKeys.map(function(k) {
        return '<span class="cl-meta-chip"><span class="cl-meta-chip-label">' + esc(k) + '</span><span class="cl-meta-chip-val">#' + esc(String(inc[k])) + '</span></span>';
      }).join('');
      body += '<div class="cl-incarnations">' +
        '<span class="cl-meta-chip-label" style="align-self:center">' + esc(t.incarnationsLabel) + ':</span>' +
        chips +
      '</div>';
    }
    return body;
  }

  function buildTopoPaneHtml(st, t) {
    var nodes = (st && Array.isArray(st.nodes)) ? st.nodes : [];
    var showFilter = nodes.length > 2;
    if (!showFilter && state.nodeFilter) state.nodeFilter = '';
    return '<div class="cl-card">' +
      '<div class="cl-card-head">' +
        '<div><h4 class="cl-card-title">' + esc(t.nodesTitle) + '</h4><div class="cl-card-desc">' + esc(t.nodesDesc) + '</div></div>' +
        (showFilter
          ? '<div class="cl-table-toolbar"><input id="clusterNodeFilterInput" type="search" class="cl-search-input" value="' + esc(state.nodeFilter) + '" placeholder="' + esc(t.nodesFilterPlaceholder) + '" oninput="filterHubClusterNodes(this.value)"></div>'
          : '') +
      '</div>' +
      '<div id="clusterNodesTableWrap">' + renderNodesTable(st, t) + '</div>' +
    '</div>' +
    '<div class="cl-card">' +
      '<div class="cl-card-head">' +
        '<div><h4 class="cl-card-title">' + esc(t.leasesTitle) + '</h4><div class="cl-card-desc">' + esc(t.leasesDesc) + '</div></div>' +
      '</div>' +
      '<div id="clusterLeasesTableWrap">' + renderLeasesTable(st, t) + '</div>' +
    '</div>';
  }

  function buildOnboardPaneHtml(cfg, runtimeEnabled, t) {
    var seedDefault = (cfg.seed_urls && cfg.seed_urls[0]) || '';
    return '<div class="cl-onboard-grid">' +
      '<div class="cl-step-card">' +
        '<div class="cl-step-head">' +
          '<span class="cl-step-num">01</span>' +
          '<div><h4 class="cl-step-title">' + esc(t.onboardExportTitle) + '</h4><div class="cl-step-desc">' + esc(t.onboardExportDesc) + '</div></div>' +
        '</div>' +
        '<ul class="cl-checklist">' +
          '<li><span class="cl-checklist-dot">1</span><span>' + esc(t.onboardStep1) + '</span></li>' +
          '<li><span class="cl-checklist-dot">2</span><span>' + esc(t.onboardStep2) + '</span></li>' +
          '<li><span class="cl-checklist-dot">3</span><span>' + esc(t.onboardStep3) + '</span></li>' +
        '</ul>' +
        '<div class="cl-card-actions">' +
          '<button id="clusterExportBundleBtn" class="btn-primary" type="button" onclick="exportHubClusterJoinBundle()">' + esc(t.exportBundleBtn) + '</button>' +
          '<button id="clusterCopyBundleBtn" class="btn-ghost" type="button" style="' + (state.joinBundleText ? '' : 'display:none') + '" onclick="copyHubClusterJoinBundle()">' + esc(t.copyBundleBtn) + '</button>' +
          '<button id="clusterClearBundleBtn" class="btn-ghost" type="button" style="' + (state.joinBundleText ? '' : 'display:none') + '" onclick="clearHubClusterJoinBundle()">' + esc(t.clearBundleBtn) + '</button>' +
        '</div>' +
        '<div id="clusterExportBundleSlot">' + buildExportBundleSlotHtml(t) + '</div>' +
      '</div>' +
      '<div class="cl-step-card is-join">' +
        '<div class="cl-step-head">' +
          '<span class="cl-step-num">02</span>' +
          '<div><h4 class="cl-step-title">' + esc(t.onboardJoinTitle) + '</h4><div class="cl-step-desc">' + esc(t.onboardJoinDesc) + '</div></div>' +
        '</div>' +
        '<div class="cl-bundle-box">' +
          '<label for="clusterPasteBundleInput" style="font-size:12px;font-weight:600;color:#334155">' + esc(t.pasteBundleLabel) + '</label>' +
          '<textarea id="clusterPasteBundleInput" rows="4" class="mono" placeholder="' + esc(t.pasteBundlePlaceholder) + '"></textarea>' +
          '<div class="cl-card-actions">' +
            '<button class="btn-primary" type="button" onclick="applyHubClusterJoinBundle()">' + esc(t.applyBundleBtn) + '</button>' +
          '</div>' +
        '</div>' +
        '<div class="cl-live-join-box">' +
          '<div><div style="font-size:13px;font-weight:700;color:#0f172a">' + esc(t.liveJoinTitle) + '</div>' +
          '<div id="clusterLiveJoinHint" class="cl-bundle-hint">' + esc(runtimeEnabled ? t.liveJoinDesc : t.liveJoinNotRunning) + '</div></div>' +
          '<div class="cl-live-join-row">' +
            '<input id="clusterLiveJoinSeed" type="text" placeholder="' + esc(t.liveJoinSeedPlaceholder) + '" value="' + esc(seedDefault) + '"' + (runtimeEnabled ? '' : ' disabled') + '>' +
            '<button id="clusterLiveJoinBtn" class="btn-primary" type="button" onclick="triggerHubLiveSeedJoin()"' + (runtimeEnabled ? '' : ' disabled') + '>' + esc(t.liveJoinBtn) + '</button>' +
          '</div>' +
        '</div>' +
      '</div>' +
    '</div>';
  }

  function buildExportBundleSlotHtml(t) {
    if (!state.joinBundleText) return '';
    return '<div class="cl-bundle-box">' +
      '<textarea id="clusterExportedBundle" rows="4" readonly class="mono">' + esc(state.joinBundleText) + '</textarea>' +
      '<div class="cl-bundle-hint">' + esc(t.bundleSecurityHint) + '</div>' +
    '</div>';
  }

  function buildConfigPaneHtml(cfgWrap, cfg, t) {
    var roles = ['active', 'standby', 'gateway_edge', 'worker', 'witness'];
    var curRole = cfg.role || 'active';
    var roleOpts = roles.map(function(r) {
      return '<option value="' + esc(r) + '"' + (curRole === r ? ' selected' : '') + '>' + esc(roleLabel(r)) + '</option>';
    }).join('');

    var advDefault = cfg.advertise_url || cfgWrap.suggested_advertise_url || '';
    var pubDefault = cfg.public_url || cfgWrap.suggested_public_url || '';
    var domainsText = Array.isArray(cfg.public_domains) ? cfg.public_domains.join('\n') : '';
    var seedsText = Array.isArray(cfg.seed_urls) ? cfg.seed_urls.join('\n') : '';
    var hasSuggested = !!(cfgWrap.suggested_advertise_url || cfgWrap.suggested_public_url);
    var secretBadge = cfg.cluster_secret_configured
      ? '<span class="cl-secret-badge is-set">' + esc(t.secretConfiguredBadge) + '</span>'
      : '<span class="cl-secret-badge is-unset">' + esc(t.secretMissingBadge) + '</span>';
    var witnessBadge = cfg.witness_auth_token_configured
      ? '<span class="cl-secret-badge is-set">' + esc(t.secretConfiguredBadge) + '</span>'
      : '';

    return '<div class="cl-card">' +
      '<div class="cl-card-head">' +
        '<div><h4 class="cl-card-title">' + esc(t.configTitle) + '</h4><div class="cl-card-desc">' + esc(t.configDesc) + '</div></div>' +
      '</div>' +

      '<div id="clusterEnableBanner" class="cl-enable-banner' + (cfg.enabled ? ' is-enabled' : '') + '">' +
        '<label class="cl-switch-label" for="clusterCfgEnabled">' +
          '<input id="clusterCfgEnabled" class="cl-switch" type="checkbox"' + (cfg.enabled ? ' checked' : '') + '>' +
          '<span class="cl-switch-copy">' +
            '<span class="cl-switch-title">' + esc(t.enabledLabel) + '</span>' +
            '<span class="cl-switch-desc">' + esc(t.enabledDesc) + '</span>' +
          '</span>' +
        '</label>' +
      '</div>' +

      '<div class="cl-form-section is-first">' +
        '<div class="cl-section-label"><span class="cl-section-label-left">' + esc(t.secIdentity) + '</span></div>' +
        '<div class="cl-form-grid">' +
          '<div class="cl-field"><label for="clusterCfgClusterID"><span>' + esc(t.clusterIDLabel) + '<span class="cl-field-req">*</span></span></label>' +
            '<input id="clusterCfgClusterID" type="text" value="' + esc(cfg.cluster_id || '') + '" placeholder="hub-prod-cluster"></div>' +
          '<div class="cl-field"><label for="clusterCfgNodeID"><span>' + esc(t.nodeIDLabel) + '<span class="cl-field-req">*</span></span></label>' +
            '<div class="cl-input-group">' +
              '<input id="clusterCfgNodeID" type="text" value="' + esc(cfg.node_id || '') + '" placeholder="hub-s0-n1">' +
              '<button type="button" class="btn-ghost cl-inline-btn" onclick="generateHubClusterNodeID()">' + esc(t.genNodeIDBtn) + '</button>' +
            '</div>' +
          '</div>' +
          '<div class="cl-field"><label for="clusterCfgNodeName">' + esc(t.nodeNameLabel) + '</label>' +
            '<input id="clusterCfgNodeName" type="text" value="' + esc(cfg.node_name || '') + '" placeholder="Node 1"></div>' +
          '<div class="cl-field"><label for="clusterCfgShardID">' + esc(t.shardIDLabel) + '</label>' +
            '<input id="clusterCfgShardID" type="text" value="' + esc(cfg.shard_id || 'shard-0') + '" placeholder="shard-0"></div>' +
          '<div class="cl-field"><label for="clusterCfgRole">' + esc(t.roleLabel) + '</label>' +
            '<select id="clusterCfgRole">' + roleOpts + '</select></div>' +
          '<div class="cl-field"><label for="clusterCfgMaxConns">' + esc(t.maxConnsLabel) + '</label>' +
            '<input id="clusterCfgMaxConns" type="number" min="100" value="' + esc(String(cfg.max_connections || 10000)) + '"></div>' +
        '</div>' +
      '</div>' +

      '<div class="cl-form-section">' +
        '<div class="cl-section-label">' +
          '<span class="cl-section-label-left">' + esc(t.secNetwork) + '</span>' +
          (hasSuggested ? '<button type="button" class="btn-ghost" style="height:26px;min-height:26px;padding:0 10px;font-size:11.5px" onclick="applyHubClusterSuggestedURLs()">' + esc(t.useSuggestedBtn) + '</button>' : '') +
        '</div>' +
        '<div class="cl-form-grid">' +
          '<div class="cl-field"><label for="clusterCfgAdvertiseURL">' + esc(t.advertiseURLLabel) + '</label>' +
            '<input id="clusterCfgAdvertiseURL" type="text" class="mono" value="' + esc(advDefault) + '" placeholder="https://10.0.1.11:9388"></div>' +
          '<div class="cl-field"><label for="clusterCfgPublicURL">' + esc(t.publicURLLabel) + '</label>' +
            '<input id="clusterCfgPublicURL" type="text" class="mono" value="' + esc(pubDefault) + '" placeholder="https://hub1.example.com"></div>' +
          '<div class="cl-field"><label for="clusterCfgCanonicalURL">' + esc(t.canonicalURLLabel) + '</label>' +
            '<input id="clusterCfgCanonicalURL" type="text" class="mono" value="' + esc(cfg.canonical_public_url || '') + '" placeholder="https://hub.example.com"></div>' +
        '</div>' +
        '<div class="cl-form-grid cols-2" style="margin-top:12px">' +
          '<div class="cl-field"><label for="clusterCfgPublicDomains">' + esc(t.publicDomainsLabel) + '</label>' +
            '<textarea id="clusterCfgPublicDomains" rows="3" class="mono" placeholder="https://hub1.example.com&#10;https://hub2.example.com">' + esc(domainsText) + '</textarea></div>' +
          '<div class="cl-field"><label for="clusterCfgSeedURLs">' + esc(t.seedURLsLabel) + '</label>' +
            '<textarea id="clusterCfgSeedURLs" rows="3" class="mono" placeholder="https://hub1.example.com">' + esc(seedsText) + '</textarea></div>' +
        '</div>' +
      '</div>' +

      '<div class="cl-form-section">' +
        '<div class="cl-section-label"><span class="cl-section-label-left">' + esc(t.secSecurity) + '</span></div>' +
        '<div class="cl-form-grid">' +
          '<div class="cl-field"><label for="clusterCfgSecret"><span>' + esc(t.clusterSecretLabel) + '</span>' + secretBadge + '</label>' +
            '<input id="clusterCfgSecret" type="password" value="" autocomplete="new-password" placeholder="' + esc(cfg.cluster_secret_configured ? t.clusterSecretKeepHint : 'shared-secret') + '"></div>' +
          '<div class="cl-field"><label for="clusterCfgWitnessURL">' + esc(t.witnessURLLabel) + '</label>' +
            '<input id="clusterCfgWitnessURL" type="text" class="mono" value="' + esc(cfg.witness_url || '') + '" placeholder="https://center.example.com/api/hubs/{id}/cluster/witness/vote"></div>' +
          '<div class="cl-field"><label for="clusterCfgWitnessToken"><span>' + esc(t.witnessTokenLabel) + '</span>' + witnessBadge + '</label>' +
            '<input id="clusterCfgWitnessToken" type="password" value="" autocomplete="new-password" placeholder="' + esc(cfg.witness_auth_token_configured ? t.clusterSecretKeepHint : '') + '"></div>' +
        '</div>' +
        '<label class="cl-check-inline"><input id="clusterCfgGenSecret" type="checkbox"' + (!cfg.cluster_secret_configured ? ' checked' : '') + '> ' + esc(t.generateSecretLabel) + '</label>' +
      '</div>' +

      '<details class="cl-advanced">' +
        '<summary>' + esc(t.secAdvanced) + '</summary>' +
        '<div class="cl-advanced-body">' +
          '<div class="cl-form-grid">' +
            '<div class="cl-field"><label for="clusterCfgSelfFQDN">' + esc(t.selfFQDNLabel) + '</label>' +
              '<input id="clusterCfgSelfFQDN" type="text" class="mono" value="' + esc(cfg.self_fqdn || '') + '" placeholder="hub1.internal.local"></div>' +
            '<div class="cl-field"><label for="clusterCfgPullIntervalMs">' + esc(t.pullIntervalLabel) + '</label>' +
              '<input id="clusterCfgPullIntervalMs" type="number" min="50" value="' + esc(cfg.pull_interval_ms ? String(cfg.pull_interval_ms) : '') + '" placeholder="1000"></div>' +
            '<div class="cl-field"><label for="clusterCfgPullBatchSize">' + esc(t.pullBatchLabel) + '</label>' +
              '<input id="clusterCfgPullBatchSize" type="number" min="1" value="' + esc(cfg.pull_batch_size ? String(cfg.pull_batch_size) : '') + '" placeholder="500"></div>' +
            '<div class="cl-field"><label for="clusterCfgLeaseTTLMs">' + esc(t.leaseTTLLabel) + '</label>' +
              '<input id="clusterCfgLeaseTTLMs" type="number" min="1000" value="' + esc(cfg.lease_ttl_ms ? String(cfg.lease_ttl_ms) : '') + '" placeholder="15000"></div>' +
            '<div class="cl-field"><label for="clusterCfgReplicationFactor">' + esc(t.replFactorLabel) + '</label>' +
              '<input id="clusterCfgReplicationFactor" type="number" min="1" value="' + esc(cfg.replication_factor ? String(cfg.replication_factor) : '') + '" placeholder="2"></div>' +
          '</div>' +
        '</div>' +
      '</details>' +

      '<div class="cl-form-footer">' +
        '<div class="cl-footer-meta">' +
          '<span class="mono" title="' + esc(cfgWrap.config_path || 'config.yaml') + '">' + esc(cfgWrap.config_path || 'config.yaml') + '</span>' +
          '<span id="clusterFooterDirtyPill" class="cl-dirty-pill' + (state.dirty ? ' is-visible' : '') + '">' + esc(t.unsavedChanges) + '</span>' +
        '</div>' +
        '<div class="cl-footer-actions">' +
          '<button id="clusterResetFormBtn" class="btn-ghost" type="button" onclick="resetHubClusterForm()"' + (state.dirty ? '' : ' disabled') + '>' + esc(t.resetBtn) + '</button>' +
          '<button id="clusterSaveBtn" class="btn-ghost" type="button" onclick="saveHubClusterConfig(false)">' + esc(t.saveBtn) + '</button>' +
          '<button id="clusterSaveRestartBtn" class="btn-primary" type="button" onclick="saveHubClusterConfig(true)">' + esc(t.saveRestartBtn) + '</button>' +
        '</div>' +
      '</div>' +
    '</div>';
  }

  function wireFormListeners() {
    var configPane = $id('clusterPaneConfig');
    if (configPane && configPane.dataset.wired !== '1') {
      configPane.dataset.wired = '1';
      var onEdit = function(ev) {
        var target = ev && ev.target;
        if (target && target.classList) {
          target.classList.remove('is-invalid');
        }
        if (target && target.id === 'clusterCfgEnabled') {
          var b = $id('clusterEnableBanner');
          if (b) b.classList.toggle('is-enabled', !!target.checked);
        } else if (target && target.id === 'clusterCfgSecret' && String(target.value || '').trim()) {
          var genEl = $id('clusterCfgGenSecret');
          if (genEl && genEl.checked) genEl.checked = false;
        } else if (target && target.id === 'clusterCfgGenSecret' && target.checked) {
          var secEl = $id('clusterCfgSecret');
          if (secEl && secEl.classList) secEl.classList.remove('is-invalid');
        }
        markDirty(true);
      };
      configPane.addEventListener('input', onEdit);
      configPane.addEventListener('change', onEdit);
    }
    var onboardPane = $id('clusterPaneOnboard');
    if (onboardPane && onboardPane.dataset.wired !== '1') {
      onboardPane.dataset.wired = '1';
      onboardPane.addEventListener('input', function(ev) {
        if (ev && ev.target && ev.target.classList) {
          ev.target.classList.remove('is-invalid');
        }
      });
      onboardPane.addEventListener('keydown', function(ev) {
        if (ev && ev.key === 'Enter' && ev.target && ev.target.id === 'clusterLiveJoinSeed' && !ev.target.disabled) {
          if (ev.preventDefault) ev.preventDefault();
          triggerHubLiveSeedJoin();
        }
      });
    }
    var tablist = $id('clusterSubtabs');
    if (tablist && tablist.dataset.wired !== '1') {
      tablist.dataset.wired = '1';
      tablist.addEventListener('keydown', function(ev) {
        var key = ev && ev.key;
        if (key !== 'ArrowLeft' && key !== 'ArrowRight' && key !== 'Home' && key !== 'End') return;
        var order = ['overview', 'onboard', 'config'];
        var btnIds = { overview: 'clusterSubtabOverview', onboard: 'clusterSubtabOnboard', config: 'clusterSubtabConfig' };
        var idx = order.indexOf(state.activeSubtab || 'overview');
        if (idx < 0) idx = 0;
        if (key === 'ArrowRight') idx = (idx + 1) % order.length;
        else if (key === 'ArrowLeft') idx = (idx + order.length - 1) % order.length;
        else if (key === 'Home') idx = 0;
        else if (key === 'End') idx = order.length - 1;
        if (ev.preventDefault) ev.preventDefault();
        var nextSub = order[idx];
        switchHubClusterSubtab(nextSub);
        var nextBtn = $id(btnIds[nextSub]);
        if (nextBtn && typeof nextBtn.focus === 'function') nextBtn.focus();
      });
    }
  }

  function captureFormDraft() {
    if (!$id('clusterCfgClusterID')) return null;
    return {
      enabled: !!($id('clusterCfgEnabled') && $id('clusterCfgEnabled').checked),
      cluster_id: ($id('clusterCfgClusterID') && $id('clusterCfgClusterID').value) || '',
      node_id: ($id('clusterCfgNodeID') && $id('clusterCfgNodeID').value) || '',
      node_name: ($id('clusterCfgNodeName') && $id('clusterCfgNodeName').value) || '',
      shard_id: ($id('clusterCfgShardID') && $id('clusterCfgShardID').value) || '',
      role: ($id('clusterCfgRole') && $id('clusterCfgRole').value) || 'active',
      max_connections: ($id('clusterCfgMaxConns') && $id('clusterCfgMaxConns').value) || '',
      advertise_url: ($id('clusterCfgAdvertiseURL') && $id('clusterCfgAdvertiseURL').value) || '',
      public_url: ($id('clusterCfgPublicURL') && $id('clusterCfgPublicURL').value) || '',
      canonical_public_url: ($id('clusterCfgCanonicalURL') && $id('clusterCfgCanonicalURL').value) || '',
      public_domains: ($id('clusterCfgPublicDomains') && $id('clusterCfgPublicDomains').value) || '',
      seed_urls: ($id('clusterCfgSeedURLs') && $id('clusterCfgSeedURLs').value) || '',
      cluster_secret: ($id('clusterCfgSecret') && $id('clusterCfgSecret').value) || '',
      generate_secret: !!($id('clusterCfgGenSecret') && $id('clusterCfgGenSecret').checked),
      witness_url: ($id('clusterCfgWitnessURL') && $id('clusterCfgWitnessURL').value) || '',
      witness_auth_token: ($id('clusterCfgWitnessToken') && $id('clusterCfgWitnessToken').value) || '',
      self_fqdn: ($id('clusterCfgSelfFQDN') && $id('clusterCfgSelfFQDN').value) || '',
      pull_interval_ms: ($id('clusterCfgPullIntervalMs') && $id('clusterCfgPullIntervalMs').value) || '',
      pull_batch_size: ($id('clusterCfgPullBatchSize') && $id('clusterCfgPullBatchSize').value) || '',
      lease_ttl_ms: ($id('clusterCfgLeaseTTLMs') && $id('clusterCfgLeaseTTLMs').value) || '',
      replication_factor: ($id('clusterCfgReplicationFactor') && $id('clusterCfgReplicationFactor').value) || '',
      paste_bundle: ($id('clusterPasteBundleInput') && $id('clusterPasteBundleInput').value) || '',
      live_join_seed: ($id('clusterLiveJoinSeed') && $id('clusterLiveJoinSeed').value) || ''
    };
  }

  function restoreFormDraft(draft) {
    if (!draft) return;
    if ($id('clusterCfgEnabled')) {
      $id('clusterCfgEnabled').checked = !!draft.enabled;
      var b = $id('clusterEnableBanner');
      if (b) b.classList.toggle('is-enabled', !!draft.enabled);
    }
    var map = {
      clusterCfgClusterID: draft.cluster_id,
      clusterCfgNodeID: draft.node_id,
      clusterCfgNodeName: draft.node_name,
      clusterCfgShardID: draft.shard_id,
      clusterCfgRole: draft.role,
      clusterCfgMaxConns: draft.max_connections,
      clusterCfgAdvertiseURL: draft.advertise_url,
      clusterCfgPublicURL: draft.public_url,
      clusterCfgCanonicalURL: draft.canonical_public_url,
      clusterCfgPublicDomains: draft.public_domains,
      clusterCfgSeedURLs: draft.seed_urls,
      clusterCfgSecret: draft.cluster_secret,
      clusterCfgWitnessURL: draft.witness_url,
      clusterCfgWitnessToken: draft.witness_auth_token,
      clusterCfgSelfFQDN: draft.self_fqdn,
      clusterCfgPullIntervalMs: draft.pull_interval_ms,
      clusterCfgPullBatchSize: draft.pull_batch_size,
      clusterCfgLeaseTTLMs: draft.lease_ttl_ms,
      clusterCfgReplicationFactor: draft.replication_factor,
      clusterPasteBundleInput: draft.paste_bundle,
      clusterLiveJoinSeed: draft.live_join_seed
    };
    Object.keys(map).forEach(function(id) {
      var el = $id(id);
      if (el && map[id] !== undefined) el.value = map[id];
    });
    if ($id('clusterCfgGenSecret')) $id('clusterCfgGenSecret').checked = !!draft.generate_secret;
  }

  function render(preserveDraft) {
    var root = $id('clusterTabBody');
    if (!root) return;
    var t = T();
    applyText(t);

    if (state.loading && !state.configData) {
      root.innerHTML = '<div class="cl-empty"><div class="cl-empty-desc">' + esc(t.loading) + '</div></div>';
      return;
    }
    if (!state.configData && state.error) {
      root.innerHTML = '<div class="cl-shell"><div id="clusterBannerSlot" class="cl-alerts">' + buildBannersHtml({}, null, t) + '</div></div>';
      syncBusyButtons();
      return;
    }

    var draft = preserveDraft ? captureFormDraft() : null;
    var cfgWrap = state.configData || {};
    var cfg = cfgWrap.config || {};
    var st = state.statusData || { enabled: false, state: 'disabled', nodes: [], held_leases: [] };
    var runtimeEnabled = !!cfgWrap.runtime_enabled || !!st.enabled;
    var nodeCount = (st.nodes && st.nodes.length) || 0;

    var sub = state.activeSubtab || 'overview';
    var subtabBar =
      '<div class="cl-subtab-bar">' +
        '<div id="clusterSubtabs" class="cl-subtabs" role="tablist">' +
          '<button id="clusterSubtabOverview" type="button" role="tab" aria-controls="clusterPaneOverview" tabindex="' + (sub === 'overview' ? '0' : '-1') + '" class="cl-subtab' + (sub === 'overview' ? ' is-active' : '') + '" data-cl-subtab="overview" aria-selected="' + (sub === 'overview' ? 'true' : 'false') + '" onclick="switchHubClusterSubtab(\'overview\')">' +
            esc(t.subtabOverview) + '<span id="clusterSubtabCountNodes" class="cl-subtab-count">' + esc(String(nodeCount)) + '</span>' +
          '</button>' +
          '<button id="clusterSubtabOnboard" type="button" role="tab" aria-controls="clusterPaneOnboard" tabindex="' + (sub === 'onboard' ? '0' : '-1') + '" class="cl-subtab' + (sub === 'onboard' ? ' is-active' : '') + '" data-cl-subtab="onboard" aria-selected="' + (sub === 'onboard' ? 'true' : 'false') + '" onclick="switchHubClusterSubtab(\'onboard\')">' +
            esc(t.subtabOnboard) +
          '</button>' +
          '<button id="clusterSubtabConfig" type="button" role="tab" aria-controls="clusterPaneConfig" tabindex="' + (sub === 'config' ? '0' : '-1') + '" class="cl-subtab' + (sub === 'config' ? ' is-active' : '') + '" data-cl-subtab="config" aria-selected="' + (sub === 'config' ? 'true' : 'false') + '" onclick="switchHubClusterSubtab(\'config\')">' +
            esc(t.subtabConfig) + '<span id="clusterConfigDirtyDot" class="cl-dirty-dot' + (state.dirty ? ' is-visible' : '') + '"></span>' +
          '</button>' +
        '</div>' +
      '</div>';

    root.innerHTML =
      '<div class="cl-shell">' +
        '<div id="clusterHeroSlot">' + buildHeroHtml(cfgWrap, cfg, st, runtimeEnabled, t) + '</div>' +
        '<div id="clusterBannerSlot" class="cl-alerts">' + buildBannersHtml(cfgWrap, st, t) + '</div>' +
        '<div id="clusterKpiSlot">' + buildKpiHtml(cfgWrap, cfg, st, runtimeEnabled, t) + '</div>' +
        subtabBar +
        '<div id="clusterPaneOverview" role="tabpanel" aria-labelledby="clusterSubtabOverview" class="cl-pane' + (sub === 'overview' ? ' is-active' : '') + '">' + buildTopoPaneHtml(st, t) + '</div>' +
        '<div id="clusterPaneOnboard" role="tabpanel" aria-labelledby="clusterSubtabOnboard" class="cl-pane' + (sub === 'onboard' ? ' is-active' : '') + '">' + buildOnboardPaneHtml(cfg, runtimeEnabled, t) + '</div>' +
        '<div id="clusterPaneConfig" role="tabpanel" aria-labelledby="clusterSubtabConfig" class="cl-pane' + (sub === 'config' ? ' is-active' : '') + '">' + buildConfigPaneHtml(cfgWrap, cfg, t) + '</div>' +
      '</div>';

    wireFormListeners();
    if (draft) {
      restoreFormDraft(draft);
    }
    syncBusyButtons();
  }

  function renderTelemetryOnly() {
    var cfgWrap = state.configData || {};
    var cfg = cfgWrap.config || {};
    var st = state.statusData || { enabled: false, state: 'disabled', nodes: [], held_leases: [] };
    var runtimeEnabled = !!cfgWrap.runtime_enabled || !!st.enabled;
    var t = T();

    var heroSlot = $id('clusterHeroSlot');
    var bannerSlot = $id('clusterBannerSlot');
    var kpiSlot = $id('clusterKpiSlot');
    var topoPane = $id('clusterPaneOverview');
    var countBadge = $id('clusterSubtabCountNodes');

    if (!heroSlot || !kpiSlot || !topoPane) {
      render(state.dirty);
      return;
    }
    heroSlot.innerHTML = buildHeroHtml(cfgWrap, cfg, st, runtimeEnabled, t);
    if (bannerSlot) bannerSlot.innerHTML = buildBannersHtml(cfgWrap, st, t);
    kpiSlot.innerHTML = buildKpiHtml(cfgWrap, cfg, st, runtimeEnabled, t);
    var nodesWrap = $id('clusterNodesTableWrap');
    var leasesWrap = $id('clusterLeasesTableWrap');
    var hasFilter = !!$id('clusterNodeFilterInput');
    var wantFilter = (st.nodes && st.nodes.length > 2);
    if (nodesWrap && leasesWrap && hasFilter === wantFilter) {
      nodesWrap.innerHTML = renderNodesTable(st, t);
      leasesWrap.innerHTML = renderLeasesTable(st, t);
    } else {
      topoPane.innerHTML = buildTopoPaneHtml(st, t);
    }
    if (countBadge) countBadge.textContent = String((st.nodes && st.nodes.length) || 0);
    var liveJoinHint = $id('clusterLiveJoinHint');
    if (liveJoinHint) liveJoinHint.textContent = runtimeEnabled ? t.liveJoinDesc : t.liveJoinNotRunning;
    syncBusyButtons();
  }

  function switchHubClusterSubtab(sub) {
    if (sub !== 'overview' && sub !== 'onboard' && sub !== 'config') return;
    state.activeSubtab = sub;
    var tabs = document.querySelectorAll('#tab-cluster .cl-subtab[data-cl-subtab]');
    for (var i = 0; i < tabs.length; i++) {
      var active = tabs[i].getAttribute('data-cl-subtab') === sub;
      tabs[i].classList.toggle('is-active', active);
      tabs[i].setAttribute('aria-selected', active ? 'true' : 'false');
      tabs[i].setAttribute('tabindex', active ? '0' : '-1');
    }
    var panes = {
      overview: $id('clusterPaneOverview'),
      onboard: $id('clusterPaneOnboard'),
      config: $id('clusterPaneConfig')
    };
    Object.keys(panes).forEach(function(k) {
      if (panes[k]) panes[k].classList.toggle('is-active', k === sub);
    });
  }

  function refreshStatusOnly() {
    var seq = ++statusSeq;
    return api('/api/admin/cluster/status').then(function(st) {
      if (seq !== statusSeq) return st;
      state.statusData = st || {};
      state.error = '';
      renderTelemetryOnly();
      return st;
    }).catch(function() {});
  }

  function syncAutoRefreshTimer() {
    if (autoRefreshTimer) {
      clearInterval(autoRefreshTimer);
      autoRefreshTimer = null;
    }
    if (state.autoRefresh) {
      autoRefreshTimer = setInterval(function() {
        if (!state.autoRefresh) return;
        if (isTabVisible() && !state.loading && !state.busyAction) {
          refreshStatusOnly();
        }
      }, 10000);
    }
  }

  function toggleHubClusterAutoRefresh() {
    state.autoRefresh = !state.autoRefresh;
    syncAutoRefreshTimer();
    renderTelemetryOnly();
    if (state.autoRefresh) {
      refreshStatusOnly();
    }
  }

  function filterHubClusterNodes(val) {
    state.nodeFilter = String(val || '');
    var wrap = $id('clusterNodesTableWrap');
    if (wrap) {
      wrap.innerHTML = renderNodesTable(state.statusData || {}, T());
    }
  }

  function loadClusterTab() {
    var seq = ++loadSeq;
    state.loading = true;
    state.error = '';
    syncBusyButtons();
    if (!state.configData) render(false);
    return Promise.all([
      api('/api/admin/cluster/config'),
      api('/api/admin/cluster/status')
    ]).then(function(results) {
      if (seq !== loadSeq) return results;
      state.configData = results[0] || {};
      state.statusData = results[1] || {};
      state.loading = false;
      state.dirty = false;
      render(false);
      return results;
    }).catch(function(err) {
      if (seq !== loadSeq) return;
      state.loading = false;
      state.error = (err && err.message) ? err.message : T().loadFailed;
      render(state.dirty);
      notify(state.error, 'error');
      throw err;
    });
  }

  function parseOptionalInt(id) {
    var el = $id(id);
    if (!el) return 0;
    var raw = String(el.value || '').trim();
    if (!raw) return 0;
    var n = Number(raw);
    return (isFinite(n) && n > 0) ? Math.floor(n) : 0;
  }

  function collectFormPayload(restart) {
    var maxConnsRaw = Number(($id('clusterCfgMaxConns') && $id('clusterCfgMaxConns').value) || 10000);
    var maxConns = (isFinite(maxConnsRaw) && maxConnsRaw > 0) ? Math.floor(maxConnsRaw) : 10000;
    var payload = {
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
      self_fqdn: ($id('clusterCfgSelfFQDN') && $id('clusterCfgSelfFQDN').value || '').trim(),
      restart: !!restart
    };
    var pullInterval = parseOptionalInt('clusterCfgPullIntervalMs');
    var pullBatch = parseOptionalInt('clusterCfgPullBatchSize');
    var leaseTTL = parseOptionalInt('clusterCfgLeaseTTLMs');
    var replFactor = parseOptionalInt('clusterCfgReplicationFactor');
    if (pullInterval > 0) payload.pull_interval_ms = pullInterval;
    if (pullBatch > 0) payload.pull_batch_size = pullBatch;
    if (leaseTTL > 0) payload.lease_ttl_ms = leaseTTL;
    if (replFactor > 0) payload.replication_factor = replFactor;
    return payload;
  }

  function validateFormPayload(payload) {
    var t = T();
    var cfg = (state.configData && state.configData.config) || {};
    var invalidEls = document.querySelectorAll('#tab-cluster .is-invalid');
    for (var i = 0; i < invalidEls.length; i++) invalidEls[i].classList.remove('is-invalid');

    function failField(id, msg) {
      switchHubClusterSubtab('config');
      var el = $id(id);
      if (el) {
        el.classList.add('is-invalid');
        try { el.focus(); } catch (_) {}
      }
      notify(msg, 'error');
      return false;
    }

    if (payload.enabled) {
      if (!payload.cluster_id) return failField('clusterCfgClusterID', t.errClusterIDRequired);
      if (!payload.node_id) return failField('clusterCfgNodeID', t.errNodeIDRequired);
      if (!payload.cluster_secret && !cfg.cluster_secret_configured && !payload.generate_secret) {
        return failField('clusterCfgSecret', t.errSecretRequired);
      }
    }
    var urlChecks = [
      ['clusterCfgAdvertiseURL', payload.advertise_url, t.advertiseURLLabel],
      ['clusterCfgPublicURL', payload.public_url, t.publicURLLabel],
      ['clusterCfgCanonicalURL', payload.canonical_public_url, t.canonicalURLLabel],
      ['clusterCfgWitnessURL', payload.witness_url, t.witnessURLLabel]
    ];
    for (var j = 0; j < urlChecks.length; j++) {
      if (!isValidHTTPURL(urlChecks[j][1])) {
        return failField(urlChecks[j][0], urlChecks[j][2] + ' ' + t.errInvalidURL);
      }
    }
    for (var k = 0; k < payload.seed_urls.length; k++) {
      if (!isValidHTTPURL(payload.seed_urls[k])) {
        return failField('clusterCfgSeedURLs', t.seedURLsLabel + ' ' + t.errInvalidURL);
      }
    }
    return true;
  }

  function saveHubClusterConfig(restart) {
    if (state.saving || state.busyAction) return Promise.resolve();
    var payload = collectFormPayload(restart);
    if (!validateFormPayload(payload)) return Promise.resolve();

    var t = T();
    var proceed = restart
      ? confirmAction(t.saveRestartConfirmTitle, t.saveRestartConfirmMsg)
      : Promise.resolve(true);
    return proceed.then(function(ok) {
      if (!ok) return;
      state.saving = true;
      state.busyAction = restart ? 'restart' : 'save';
      syncBusyButtons();
      return api('/api/admin/cluster/config', {
        method: 'POST',
        body: JSON.stringify(payload)
      }).then(function(res) {
        state.saving = false;
        state.busyAction = '';
        state.dirty = false;
        state.joinBundleText = '';
        if (restart) {
          notify(t.restartingOk, 'success');
          syncBusyButtons();
          setTimeout(function() { loadClusterTab().catch(function() {}); }, 2500);
          return res;
        }
        notify(res && res.generated_secret ? t.savedWithSecretOk : t.savedOk, 'success');
        return loadClusterTab();
      }).catch(function(err) {
        state.saving = false;
        state.busyAction = '';
        syncBusyButtons();
        var msg = (err && err.message) ? err.message : String(err);
        notify(msg, 'error');
      });
    });
  }

  function generateHubClusterNodeID() {
    var el = $id('clusterCfgNodeID');
    if (!el) return;
    var shard = (($id('clusterCfgShardID') && $id('clusterCfgShardID').value) || 's0').trim().replace(/[^a-zA-Z0-9-]/g, '');
    el.value = 'hub-' + (shard || 's0') + '-' + randomNodeSuffix();
    el.classList.remove('is-invalid');
    el.classList.remove('is-autofilled');
    void el.offsetWidth;
    el.classList.add('is-autofilled');
    markDirty(true);
  }

  function applyHubClusterSuggestedURLs() {
    var cfgWrap = state.configData || {};
    var changed = false;
    var advEl = $id('clusterCfgAdvertiseURL');
    var pubEl = $id('clusterCfgPublicURL');
    if (advEl && cfgWrap.suggested_advertise_url && advEl.value !== cfgWrap.suggested_advertise_url) {
      advEl.value = cfgWrap.suggested_advertise_url;
      flashField('clusterCfgAdvertiseURL');
      changed = true;
    }
    if (pubEl && cfgWrap.suggested_public_url && pubEl.value !== cfgWrap.suggested_public_url) {
      pubEl.value = cfgWrap.suggested_public_url;
      flashField('clusterCfgPublicURL');
      changed = true;
    }
    if (changed) {
      markDirty(true);
      notify(T().suggestedApplied, 'success');
    }
  }

  function resetHubClusterForm() {
    if (!state.configData) return;
    state.dirty = false;
    render(false);
    notify(T().formResetDone, 'info');
  }

  function renderJoinBundleSlot() {
    var slot = $id('clusterExportBundleSlot');
    var copyBtn = $id('clusterCopyBundleBtn');
    var clearBtn = $id('clusterClearBundleBtn');
    if (copyBtn) copyBtn.style.display = state.joinBundleText ? '' : 'none';
    if (clearBtn) clearBtn.style.display = state.joinBundleText ? '' : 'none';
    if (!slot) {
      render(state.dirty);
      return;
    }
    slot.innerHTML = buildExportBundleSlotHtml(T());
  }

  function clearHubClusterJoinBundle() {
    state.joinBundleText = '';
    renderJoinBundleSlot();
  }

  function exportHubClusterJoinBundle() {
    if (state.busyAction) return Promise.resolve();
    state.busyAction = 'export';
    syncBusyButtons();
    return api('/api/admin/cluster/join-bundle', { method: 'POST', body: '{}' }).then(function(res) {
      state.busyAction = '';
      syncBusyButtons();
      if (res && res.bundle) {
        state.joinBundleText = JSON.stringify(res.bundle, null, 2);
        renderJoinBundleSlot();
        copyString(state.joinBundleText, T().bundleCopied, T().bundleGenerated);
      }
      return res;
    }).catch(function(err) {
      state.busyAction = '';
      syncBusyButtons();
      notify((err && err.message) ? err.message : String(err), 'error');
    });
  }

  function fallbackCopyText(txt, toastMsg, fallbackMsg) {
    var ok = false;
    try {
      var ta = document.createElement('textarea');
      ta.value = txt;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.left = '-9999px';
      document.body.appendChild(ta);
      ta.select();
      ok = !!(document.execCommand && document.execCommand('copy'));
      document.body.removeChild(ta);
    } catch (_) {}
    if (ok) {
      notify(toastMsg || T().copied, 'success');
    } else if (fallbackMsg) {
      notify(fallbackMsg, 'info');
    }
  }

  function copyString(txt, toastMsg, fallbackMsg) {
    if (!txt || txt === '-') return;
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(txt).then(function() {
        notify(toastMsg || T().copied, 'success');
      }).catch(function() {
        fallbackCopyText(txt, toastMsg, fallbackMsg);
      });
      return;
    }
    fallbackCopyText(txt, toastMsg, fallbackMsg);
  }

  function copyHubClusterText(elOrText) {
    var txt = typeof elOrText === 'string'
      ? elOrText
      : (elOrText && elOrText.getAttribute ? elOrText.getAttribute('data-copy') : '');
    copyString(txt, T().copied);
  }

  function copyHubClusterJoinBundle() {
    var txt = state.joinBundleText || ($id('clusterExportedBundle') && $id('clusterExportedBundle').value) || '';
    copyString(txt, T().bundleCopied);
  }

  function flashField(id) {
    var el = $id(id);
    if (!el) return;
    el.classList.remove('is-invalid');
    el.classList.remove('is-autofilled');
    void el.offsetWidth;
    el.classList.add('is-autofilled');
  }

  function applyHubClusterJoinBundle() {
    var pasteEl = $id('clusterPasteBundleInput');
    var raw = (pasteEl && pasteEl.value || '').trim();
    function failPaste() {
      if (pasteEl) {
        pasteEl.classList.add('is-invalid');
        try { pasteEl.focus(); } catch (_) {}
      }
      notify(T().bundleInvalid, 'error');
    }
    if (!raw) {
      failPaste();
      return;
    }
    var parsed;
    try {
      parsed = JSON.parse(raw);
      if (parsed && parsed.bundle && typeof parsed.bundle === 'object') parsed = parsed.bundle;
    } catch (_) {
      failPaste();
      return;
    }
    var clusterID = (parsed && typeof parsed.cluster_id === 'string') ? parsed.cluster_id.trim() : '';
    var clusterSecret = (parsed && typeof parsed.cluster_secret === 'string') ? parsed.cluster_secret.trim() : '';
    if (!clusterID || !clusterSecret) {
      failPaste();
      return;
    }
    if (pasteEl) pasteEl.classList.remove('is-invalid');

    var touched = ['clusterCfgClusterID', 'clusterCfgSecret'];
    if ($id('clusterCfgEnabled')) {
      $id('clusterCfgEnabled').checked = true;
      var b = $id('clusterEnableBanner');
      if (b) b.classList.add('is-enabled');
    }
    if ($id('clusterCfgClusterID')) $id('clusterCfgClusterID').value = clusterID;
    if ($id('clusterCfgSecret')) $id('clusterCfgSecret').value = clusterSecret;
    if ($id('clusterCfgGenSecret')) $id('clusterCfgGenSecret').checked = false;
    if ($id('clusterCfgShardID') && typeof parsed.default_shard_id === 'string' && parsed.default_shard_id.trim()) {
      $id('clusterCfgShardID').value = parsed.default_shard_id.trim();
      touched.push('clusterCfgShardID');
    }
    if ($id('clusterCfgCanonicalURL')) {
      $id('clusterCfgCanonicalURL').value = (typeof parsed.canonical_public_url === 'string') ? parsed.canonical_public_url.trim() : '';
      touched.push('clusterCfgCanonicalURL');
    }
    if ($id('clusterCfgPublicDomains') && Array.isArray(parsed.public_domains)) {
      $id('clusterCfgPublicDomains').value = parsed.public_domains.join('\n');
      touched.push('clusterCfgPublicDomains');
    }
    if ($id('clusterCfgSeedURLs') && Array.isArray(parsed.seed_urls)) {
      $id('clusterCfgSeedURLs').value = parsed.seed_urls.join('\n');
      touched.push('clusterCfgSeedURLs');
      if ($id('clusterLiveJoinSeed') && parsed.seed_urls.length > 0) {
        $id('clusterLiveJoinSeed').value = String(parsed.seed_urls[0] || '').trim();
      }
    }
    if ($id('clusterCfgWitnessURL')) {
      $id('clusterCfgWitnessURL').value = (typeof parsed.witness_url === 'string') ? parsed.witness_url.trim() : '';
      touched.push('clusterCfgWitnessURL');
    }
    if ($id('clusterCfgWitnessToken')) {
      $id('clusterCfgWitnessToken').value = (typeof parsed.witness_auth_token === 'string') ? parsed.witness_auth_token.trim() : '';
      touched.push('clusterCfgWitnessToken');
    }
    if ($id('clusterCfgNodeID') && !$id('clusterCfgNodeID').value.trim()) {
      $id('clusterCfgNodeID').value = 'hub-node-' + randomNodeSuffix();
      touched.push('clusterCfgNodeID');
    }

    markDirty(true);
    switchHubClusterSubtab('config');
    touched.forEach(flashField);
    notify(T().bundleApplied, 'success');
  }

  function triggerHubLiveSeedJoin() {
    if (state.busyAction) return Promise.resolve();
    var seedEl = $id('clusterLiveJoinSeed');
    var seed = (seedEl && seedEl.value || '').trim();
    if (!seed || !isValidHTTPURL(seed)) {
      if (seedEl) {
        seedEl.classList.add('is-invalid');
        try { seedEl.focus(); } catch (_) {}
      }
      notify(T().liveJoinNeedSeed, 'error');
      return Promise.resolve();
    }
    if (seedEl) seedEl.classList.remove('is-invalid');
    state.busyAction = 'join';
    syncBusyButtons();
    return api('/api/admin/cluster/join', {
      method: 'POST',
      body: JSON.stringify({ seed_url: seed })
    }).then(function() {
      state.busyAction = '';
      syncBusyButtons();
      notify(T().liveJoinDone, 'success');
      switchHubClusterSubtab('overview');
      return (state.dirty && state.configData) ? refreshStatusOnly() : loadClusterTab();
    }).catch(function(err) {
      state.busyAction = '';
      syncBusyButtons();
      notify((err && err.message) ? err.message : String(err), 'error');
    });
  }

  function drainHubClusterNode() {
    if (state.busyAction || isNodeDraining(state.statusData)) return Promise.resolve();
    var t = T();
    return confirmAction(t.drainConfirmTitle, t.drainConfirmMsg).then(function(ok) {
      if (!ok) return;
      state.busyAction = 'drain';
      syncBusyButtons();
      return api('/api/admin/cluster/drain', { method: 'POST', body: '{}' }).then(function() {
        state.busyAction = '';
        syncBusyButtons();
        notify(t.drainDone, 'success');
        return (state.dirty && state.configData) ? refreshStatusOnly() : loadClusterTab();
      }).catch(function(err) {
        state.busyAction = '';
        syncBusyButtons();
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
      onOpen: function() {
        if (state.dirty && state.configData) {
          refreshStatusOnly();
          return;
        }
        loadClusterTab();
      }
    });
  }

  global.adminGlobalOnlyTabs = Object.assign({}, global.adminGlobalOnlyTabs || {}, { cluster: true });
  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(function() { render(state.dirty); });
  }

  global.loadClusterTab = loadClusterTab;
  global.saveHubClusterConfig = saveHubClusterConfig;
  global.exportHubClusterJoinBundle = exportHubClusterJoinBundle;
  global.copyHubClusterJoinBundle = copyHubClusterJoinBundle;
  global.clearHubClusterJoinBundle = clearHubClusterJoinBundle;
  global.applyHubClusterJoinBundle = applyHubClusterJoinBundle;
  global.triggerHubLiveSeedJoin = triggerHubLiveSeedJoin;
  global.drainHubClusterNode = drainHubClusterNode;
  global.switchHubClusterSubtab = switchHubClusterSubtab;
  global.toggleHubClusterAutoRefresh = toggleHubClusterAutoRefresh;
  global.generateHubClusterNodeID = generateHubClusterNodeID;
  global.applyHubClusterSuggestedURLs = applyHubClusterSuggestedURLs;
  global.resetHubClusterForm = resetHubClusterForm;
  global.copyHubClusterText = copyHubClusterText;
  global.filterHubClusterNodes = filterHubClusterNodes;

  registerClusterTab();
  applyText();
})(window);
