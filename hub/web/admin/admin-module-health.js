/*
 * Admin module health checks.
 * ASCII only.
 */
(function(global) {
  const checks = [
    { name: 'AdminTabRegistry', ok: function() { return !!global.AdminTabRegistry; } },
    { name: 'AdminUI', ok: function() { return !!global.AdminUI; } },
    { name: 'TenantTab', ok: function() { return typeof global.loadTenants === 'function' && typeof global.createTenantAdmin === 'function' && typeof global.loadLoginTenants === 'function'; } },
    { name: 'CenterTab', ok: function() { return typeof global.loadCenterStatus === 'function'; } },
    { name: 'GovernanceTab', ok: function() { return typeof global.loadBlockedEmails === 'function' && typeof global.loadBoundUsers === 'function'; } },
    { name: 'SecurityTab', ok: function() { return typeof global.loadSecurityTab === 'function' || typeof global.loadAdminLazyModule === 'function'; } },
    { name: 'MachinesTab', ok: function() { return typeof global.loadMachines === 'function' && typeof global.renderMachineList === 'function'; } },
    { name: 'VETab', ok: function() { return typeof global.loadVEList === 'function'; } },
    { name: 'ImTab', ok: function() { return typeof global.openImSub === 'function'; } },
    { name: 'FeishuTab', ok: function() { return typeof global.loadFeishuConfig === 'function'; } },
    { name: 'InvitationTab', ok: function() { return typeof global.loadInvitationCodes === 'function'; } },
    { name: 'SystemTab', ok: function() { return typeof global.loadMailConfig === 'function' && typeof global.loadTlsConfig === 'function'; } },
    { name: 'ComputeTab', ok: function() { return typeof global.openComputePane === 'function'; } },
    { name: 'LlmProviderTab', ok: function() { return (typeof global.openLlmProviderTab === 'function' && typeof global.loadLlmProviders === 'function' && typeof global.saveLLMProviders === 'function') || typeof global.loadAdminLazyModule === 'function'; } },
    { name: 'LlmServiceTabs', ok: function() { return (typeof global.openLlmServiceGroupTab === 'function' && typeof global.loadLlmServiceGroups === 'function' && typeof global.saveLLMServiceAdmin === 'function') || typeof global.loadAdminLazyModule === 'function'; } },
    { name: 'UsageStatsTab', ok: function() { return typeof global.loadUsageStats === 'function' || typeof global.renderUsageStatsCharts === 'function'; } },
    { name: 'LinkHealthTab', ok: function() { return typeof global.loadLinkHealth === 'function'; } },
    { name: 'ClusterTab', ok: function() { return typeof global.loadClusterTab === 'function'; } }
  ];

  function runChecks() {
    const failed = checks.filter(function(item) {
      try {
        return !item.ok();
      } catch (_) {
        return true;
      }
    }).map(function(item) { return item.name; });
    global.__adminModuleHealth = {
      ok: failed.length === 0,
      failed: failed,
      checkedAt: new Date().toISOString()
    };
    if (failed.length) {
      console.error('Admin module health check failed:', failed.join(', '));
    }
    return global.__adminModuleHealth;
  }

  global.runAdminModuleHealthCheck = runChecks;
  runChecks();
})(window);
