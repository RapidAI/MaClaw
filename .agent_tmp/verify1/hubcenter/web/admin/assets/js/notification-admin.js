// HubCenter Admin \u2014 Notification Management Module
// Provides cross-Hub notification creation, listing, cascade status monitoring, and revocation.
// API endpoints:
//   POST   /api/v1/admin/notifications         \u2014 create cross-Hub notification
//   GET    /api/v1/admin/notifications         \u2014 list with cascade status
//   GET    /api/v1/admin/notifications/{id}    \u2014 detail with per-Hub delivery status
//   POST   /api/v1/admin/notifications/{id}/revoke \u2014 revoke (cascade)

// --- i18n ---
Object.assign(I18N_EN, {
  navNotifications: 'Notifications',
  navNotificationsDesc: 'Cross-Hub push notifications management',
  notifTitle: 'Notification Management',
  notifDesc: 'Create, monitor, and revoke cross-Hub push notifications to end users.',
  notifRefresh: 'Refresh',
  notifCreate: 'Create Notification',
  notifSectionContent: 'Notification content',
  notifSectionLanguage: 'Language variants',
  notifSectionDelivery: 'Delivery settings',
  notifSectionDisplay: 'Display & push',
  notifFilterAll: 'All',
  notifFilterPublished: 'Published',
  notifFilterExpired: 'Expired',
  notifFilterRevoked: 'Revoked',
  notifFilterDraft: 'Draft',
  notifPagePrevious: 'Previous page',
  notifPageNext: 'Next page',
  notifEmpty: 'No notifications yet.',
  notifLoading: 'Loading notifications...',
  notifLoadFailed: 'Load notifications failed: {error}',
  notifStatusPublished: 'Published',
  notifStatusExpired: 'Expired',
  notifStatusRevoked: 'Revoked',
  notifStatusDraft: 'Draft',
  notifCategorySystem: 'System',
  notifCategoryFeature: 'Feature',
  notifCategorySecurity: 'Security',
  notifCategoryMaintenance: 'Maintenance',
  notifCategoryCustom: 'Custom',
  notifPriorityNormal: 'Normal',
  notifPriorityImportant: 'Important',
  notifPriorityUrgent: 'Urgent',
  notifAudienceAllHubs: 'All Hubs (Broadcast)',
  notifAudienceHubs: 'Selected Hubs',
  notifAudienceTenant: 'Hub + Tenant',
  notifFormTitle: 'Title',
  notifFormContent: 'Content (Markdown)',
  notifFormCategory: 'Category',
  notifFormAudience: 'Audience',
  notifFormPriority: 'Priority',
  notifFormPublishAt: 'Publish at',
  notifFormExpireAt: 'Expire at',
  notifFormImPush: 'Also push to IM channels',
  notifFormPinned: 'Pinned message (floating banner)',
  notifFormPinnedForever: 'Permanent pin (always leftmost)',
  notifFormRepeat: 'After the button',
  notifFormRepeatOnce: 'Once',
  notifFormRepeatMany: 'Many times',
  notifFormCycle: 'Show again',
  notifFormCycleAlways: 'Always show',
  notifFormCycleNone: 'Do not show again',
  notifFormCycleDay: 'Daily',
  notifFormCycleWeek: 'Weekly',
  notifFormCycleMonth: 'Monthly',
  notifFormCycleYear: 'Yearly',
  notifFormLimit: 'Times',
  notifFormScheduleHint: 'Once hides the banner after the button until the next period, or forever when no period is set. Many times can stay up permanently, or hide after the set number of clicks and start the count over next period. Default is once.',
  notifFormLink: 'Link (optional)',
  notifFormLinkPlaceholder: 'https://... opened by the banner button',
  notifFormGuiNav: 'Feature',
  notifFormGuiNavCustom: 'Custom link',
  notifNavGroupFeatures: 'Features',
  notifNavGroupExtensions: 'Extensions',
  notifNavGroupLibrary: 'Library',
  notifNavGroupConnect: 'Connect',
  notifNavWorkbench: 'Workbench',
  notifNavTasks: 'Tasks',
  notifNavCreateTask: 'Create task',
  notifTaskWhere: 'Where to run',
  notifTaskPlaceLocal: 'This computer',
  notifTaskPlaceCloud: 'Cloud',
  notifTaskPlaceRemote: 'Remote server',
  notifTaskStepType: 'Task type',
  notifTaskTypeChat: 'Chat',
  notifTaskTypeCoding: 'Coding',
  notifTaskHost: 'IP',
  notifTaskPort: 'Port',
  notifTaskUser: 'User',
  notifTaskPass: 'Password',
  notifTaskDir: 'Working directory',
  notifTaskPassHint: 'The password is stored in this notification and sent to clients that open the link.',
  notifTaskStepCommand: 'Start command',
  notifTaskCommandHint: 'This text is sent as the task\'s first message.',
  notifTaskLocalCodingHint: 'Coding on this computer opens the new-task page so the user can choose a working directory before it starts.',
  notifTaskBack: 'Back',
  notifTaskNext: 'Next',
  notifTaskDone: 'Done',
  notifTaskCancel: 'Cancel',
  notifTaskRequired: 'Complete this step',
  notifTaskTooLong: 'The link is over 500 characters. Shorten the start command.',
  notifTaskBadPort: 'Port must be from 1 to 65535',
  notifTaskRemoteNote: 'A task on a remote server is a coding task.',
  notifTaskWizardEdit: 'Edit parameters',
  notifTaskOneLine: 'The start command must be one line',
  notifNavApps: 'Mini apps',
  notifNavExperts: 'AI Experts',
  notifNavWorkflows: 'Workflows',
  notifNavTools: 'Tools',
  notifNavEmployees: 'Digital employees',
  notifNavSkills: 'Skills',
  notifNavMcp: 'Connectors',
  notifNavPlugins: 'Plugins',
  notifNavFiles: 'Cloud drive',
  notifNavKnowledge: 'Knowledge base',
  notifNavCompanion: 'Companion',
  notifNavLatex: 'LaTeX templates',
  notifNavIm: 'IM',
  notifNavEmail: 'Email',
  notifNavGithub: 'GitHub',
  notifNavHardware: 'Hardware',
  notifNavSettings: 'Settings',
  notifNavGroupSettingsEssentials: 'Essentials',
  notifNavGroupSettingsAi: 'AI & Models',
  notifNavGroupSettingsData: 'Data & Memory',
  notifNavGroupSettingsIntegration: 'Integrations',
  notifNavGroupSettingsSystem: 'System',
  notifNavSettingsGeneral: 'General',
  notifNavSettingsProxy: 'Proxy',
  notifNavSettingsUi: 'UI Config',
  notifNavSettingsPet: 'Pet',
  notifNavSettingsPetStore: 'Pet \u00b7 Pet Store',
  notifNavSettingsProgramming: 'Coding Settings',
  notifNavSettingsLatex: 'LaTeX',
  notifNavSettingsPpt: 'PPT Styles',
  notifNavSettingsPdf: 'PDF Styles',
  notifNavSettingsSearch: 'Search Engine',
  notifNavSettingsLlm: 'LLM Config',
  notifNavSettingsLlmProviders: 'LLM Config \u00b7 Provider management',
  notifNavSettingsLlmCache: 'Cache Service',
  notifNavSettingsEmbedding: 'AI Model',
  notifNavSettingsMemory: 'Memory',
  notifNavSettingsBotCatalog: 'Bot Catalog',
  notifNavSettingsAgentGroup: 'Agent Groups',
  notifNavSettingsSharedPages: 'Shared Pages',
  notifNavSettingsKnowledge: 'Knowledge',
  notifNavSettingsMis: 'MIS data',
  notifNavSettingsMigration: 'Move Out & In',
  notifNavSettingsEmployees: 'Employees',
  notifNavSettingsIm: 'IM',
  notifNavSettingsEmail: 'Email',
  notifNavSettingsGithub: 'GitHub & GitLab',
  notifNavSettingsCloudAgent: 'Cloud Agent',
  notifNavSettingsHardware: 'Hardware Access',
  notifNavSettingsRedeem: 'Service Redeem',
  notifNavSettingsTokenBank: 'Token Bank',
  notifNavSettingsSecurity: 'Security',
  notifNavSettingsSystem: 'System',
  notifNavSettingsAssets: 'Asset Management',
  notifNavCheckin: 'Check-in',
  notifNavBots: 'Bot',
  notifNavAbout: 'About',
  notifNavOnlineUpdate: 'Online Update',
  notifFormButtonText: 'Button label',
  notifFormButtonTextPlaceholder: 'View details',
  notifFormSourceLang: 'Written in',
  notifFormTranslateTargets: 'Also save in',
  notifFormTranslateHint: 'Checked languages are translated from the original. The link is not translated.',
  notifLangZhHans: 'Simplified Chinese',
  notifLangZhHant: 'Traditional Chinese',
  notifLangEn: 'English',
  notifLangMn: 'Cyrillic Mongolian',
  notifBadgePinned: 'Pinned',
  notifFormPublishNow: 'Publish now',
  notifFormSaveDraft: 'Save draft',
  notifFormCancel: 'Cancel',
  notifFormTitlePlaceholder: 'Notification title (max 100 characters)',
  notifFormContentPlaceholder: 'Notification content, Markdown (max 2000 characters)',
  notifFormSelectHubs: 'Select Hub instances...',
  notifFormSelectTenant: 'Select a Hub and tenant...',
  notifFormHub: 'Hub',
  notifFormTenant: 'Tenant',
  notifFormAddTenant: 'Add target',
  notifFormSelectedTenants: 'Selected targets',
  notifFormNoHubs: 'No hubs available',
  notifFormNoTenants: 'No tenants available',
  notifFormTenantAlreadyAdded: 'That Hub and tenant is already selected.',
  notifFormRemoveTenant: 'Remove',
  notifFormImmediate: 'Now',
  notifFormScheduled: 'Scheduled',
  notifFormPublishScheduled: 'Scheduled publish',
  notifRevoke: 'Revoke',
  notifRevokeConfirm: 'Revoke this notification? It will be removed from every client.',
  notifRevoked: 'Notification revoked.',
  notifRevokeFailed: 'Revoke failed: {error}',
  notifDelete: 'Delete',
  notifDeleteConfirm: 'Permanently delete this notification? A published notification must be revoked first.',
  notifDeleted: 'Notification deleted.',
  notifDeleteFailed: 'Delete failed: {error}',
  notifCreated: 'Notification created.',
  notifScheduledSaved: 'Saved. It will be sent at the scheduled time.',
  notifSavedWithUnsavedChanges: 'Saved the submitted version. Your newer edits are still unsaved.',
  notifCreateFailed: 'Create failed: {error}',
  notifCascadeTitle: 'Cascade delivery',
  notifCascadeHub: 'Hub',
  notifCascadeTime: 'Pushed at',
  notifCascadeStatus: 'Status',
  notifCascadeSuccess: 'Succeeded',
  notifCascadeFailed: 'Failed',
  notifCascadePending: 'Pending',
  notifCascadeTimeout: 'Timed out',
  notifCascadeAuthFailed: 'Sign-in failed',
  notifDetailBack: 'Back to list',
  notifDetailStats: 'Delivery statistics',
  notifDetailTotal: 'Total pushed',
  notifDetailRead: 'Read',
  notifDetailReadRate: 'Read rate',
  notifValidationTitle: 'Title is required (max 100 characters)',
  notifValidationContent: 'Content is required (max 2000 characters)',
  notifValidationAudience: 'Choose an audience',
  notifValidationLink: 'Link must be an http(s) URL or a MaClaw feature from the list',
  notifErrDisplayLimit: 'Enter a click count from 1 to 999.',
  notifValidationPublishAt: 'Choose a publish time',
  notifValidationPublishFuture: 'Publish time must be in the future',
  notifValidationExpireAt: 'Expire time is not a valid date',
  notifValidationExpireOrder: 'Expire time must be after the publish time',
  notifHubCount: '{count} Hubs',
  notifHubCountOne: '1 Hub'
});

Object.assign(I18N_ZH, {
  navNotifications: '\u901a\u77e5\u7ba1\u7406',
  navNotificationsDesc: '\u8de8 Hub \u63a8\u9001\u901a\u77e5',
  notifTitle: '\u901a\u77e5\u7ba1\u7406',
  notifDesc: '\u521b\u5efa\u3001\u76d1\u63a7\u5e76\u64a4\u56de\u9762\u5411\u7ec8\u7aef\u7528\u6237\u7684\u8de8 Hub \u63a8\u9001\u901a\u77e5\u3002',
  notifRefresh: '\u5237\u65b0',
  notifCreate: '\u521b\u5efa\u901a\u77e5',
  notifSectionContent: '\u901a\u77e5\u5185\u5bb9',
  notifSectionLanguage: '\u591a\u8bed\u8a00\u7248\u672c',
  notifSectionDelivery: '\u6295\u653e\u8bbe\u7f6e',
  notifSectionDisplay: '\u5c55\u793a\u4e0e\u63a8\u9001',
  notifFilterAll: '\u5168\u90e8',
  notifFilterPublished: '\u5df2\u53d1\u5e03',
  notifFilterExpired: '\u5df2\u8fc7\u671f',
  notifFilterRevoked: '\u5df2\u64a4\u56de',
  notifFilterDraft: '\u8349\u7a3f',
  notifPagePrevious: '\u4e0a\u4e00\u9875',
  notifPageNext: '\u4e0b\u4e00\u9875',
  notifEmpty: '\u8fd8\u6ca1\u6709\u901a\u77e5\u3002',
  notifLoading: '\u6b63\u5728\u52a0\u8f7d\u901a\u77e5\u2026',
  notifLoadFailed: '\u52a0\u8f7d\u901a\u77e5\u5931\u8d25\uff1a{error}',
  notifStatusPublished: '\u5df2\u53d1\u5e03',
  notifStatusExpired: '\u5df2\u8fc7\u671f',
  notifStatusRevoked: '\u5df2\u64a4\u56de',
  notifStatusDraft: '\u8349\u7a3f',
  notifCategorySystem: '\u7cfb\u7edf',
  notifCategoryFeature: '\u529f\u80fd',
  notifCategorySecurity: '\u5b89\u5168',
  notifCategoryMaintenance: '\u7ef4\u62a4',
  notifCategoryCustom: '\u81ea\u5b9a\u4e49',
  notifPriorityNormal: '\u666e\u901a',
  notifPriorityImportant: '\u91cd\u8981',
  notifPriorityUrgent: '\u7d27\u6025',
  notifAudienceAllHubs: '\u5168\u90e8 Hub\uff08\u5e7f\u64ad\uff09',
  notifAudienceHubs: '\u6307\u5b9a Hub',
  notifAudienceTenant: 'Hub + \u79df\u6237',
  notifFormTitle: '\u6807\u9898',
  notifFormContent: '\u5185\u5bb9\uff08Markdown\uff09',
  notifFormCategory: '\u5206\u7c7b',
  notifFormAudience: '\u53d7\u4f17',
  notifFormPriority: '\u4f18\u5148\u7ea7',
  notifFormPublishAt: '\u53d1\u5e03\u65f6\u95f4',
  notifFormExpireAt: '\u8fc7\u671f\u65f6\u95f4',
  notifFormImPush: '\u540c\u65f6\u63a8\u9001\u5230 IM',
  notifFormPinned: '\u7f6e\u9876\u6d88\u606f\uff08\u60ac\u6d6e\u6761\uff09',
  notifFormPinnedForever: '\u6c38\u4e45\u7f6e\u9876\uff08\u59cb\u7ec8\u5728\u6700\u5de6\uff09',
  notifFormRepeat: '\u70b9\u51fb\u4e4b\u540e',
  notifFormRepeatOnce: '\u4e00\u6b21',
  notifFormRepeatMany: '\u591a\u6b21',
  notifFormCycle: '\u518d\u6b21\u663e\u793a',
  notifFormCycleAlways: '\u6c38\u4e45\u663e\u793a',
  notifFormCycleNone: '\u4e0d\u518d\u663e\u793a',
  notifFormCycleDay: '\u6bcf\u5929',
  notifFormCycleWeek: '\u6bcf\u5468',
  notifFormCycleMonth: '\u6bcf\u6708',
  notifFormCycleYear: '\u6bcf\u5e74',
  notifFormLimit: '\u6b21\u6570',
  notifFormScheduleHint: '\u4e00\u6b21\uff1a\u70b9\u51fb\u6309\u94ae\u540e\uff0c\u672c\u5468\u671f\u5185\u4e0d\u518d\u663e\u793a\uff1b\u4e0d\u9009\u5468\u671f\u5219\u6c38\u8fdc\u4e0d\u518d\u663e\u793a\u3002\u591a\u6b21\uff1a\u53ef\u4ee5\u6c38\u4e45\u663e\u793a\uff0c\u6a2a\u5e45\u4e00\u76f4\u7559\u7740\uff1b\u4e5f\u53ef\u4ee5\u8bbe\u5b9a\u6b21\u6570\uff0c\u70b9\u591f\u540e\u4e0d\u518d\u663e\u793a\uff0c\u6709\u5468\u671f\u5219\u4e0b\u4e2a\u5468\u671f\u91cd\u65b0\u8ba1\u6570\u3002\u9ed8\u8ba4\u662f\u4e00\u6b21\u3002',
  notifFormLink: '\u94fe\u63a5\uff08\u53ef\u9009\uff09',
  notifFormLinkPlaceholder: 'https://... \u7531\u6a2a\u5e45\u6309\u94ae\u6253\u5f00',
  notifFormGuiNav: '\u529f\u80fd',
  notifFormGuiNavCustom: '\u81ea\u5b9a\u4e49\u94fe\u63a5',
  notifNavGroupFeatures: '\u4e13\u4e1a\u529f\u80fd',
  notifNavGroupExtensions: '\u6269\u5c55',
  notifNavGroupLibrary: '\u8d44\u6599\u5e93',
  notifNavGroupConnect: '\u8fde\u63a5',
  notifNavWorkbench: '\u5de5\u4f5c\u53f0',
  notifNavTasks: '\u4efb\u52a1',
  notifNavCreateTask: '\u521b\u5efa\u4efb\u52a1',
  notifTaskWhere: '\u5728\u54ea\u91cc\u6267\u884c',
  notifTaskPlaceLocal: '\u672c\u673a',
  notifTaskPlaceCloud: '\u4e91\u7aef',
  notifTaskPlaceRemote: '\u8fdc\u7a0b\u670d\u52a1\u5668',
  notifTaskStepType: '\u4efb\u52a1\u7c7b\u578b',
  notifTaskTypeChat: '\u4f1a\u8bdd',
  notifTaskTypeCoding: '\u7f16\u7a0b',
  notifTaskHost: 'IP',
  notifTaskPort: '\u7aef\u53e3',
  notifTaskUser: '\u7528\u6237',
  notifTaskPass: '\u5bc6\u7801',
  notifTaskDir: '\u5de5\u4f5c\u76ee\u5f55',
  notifTaskPassHint: '\u5bc6\u7801\u4f1a\u5199\u8fdb\u8fd9\u6761\u901a\u77e5\uff0c\u5e76\u968f\u94fe\u63a5\u53d1\u7ed9\u6253\u5f00\u5b83\u7684\u5ba2\u6237\u7aef\u3002',
  notifTaskStepCommand: '\u542f\u52a8\u547d\u4ee4',
  notifTaskCommandHint: '\u8fd9\u6bb5\u6587\u5b57\u4f1a\u4f5c\u4e3a\u4efb\u52a1\u7684\u7b2c\u4e00\u6761\u6d88\u606f\u53d1\u51fa\u3002',
  notifTaskLocalCodingHint: '\u672c\u673a\u7f16\u7a0b\u4f1a\u6253\u5f00\u65b0\u5efa\u4efb\u52a1\uff0c\u7531\u4f7f\u7528\u8005\u5148\u9009\u62e9\u5de5\u4f5c\u76ee\u5f55\uff0c\u518d\u5f00\u59cb\u3002',
  notifTaskBack: '\u4e0a\u4e00\u6b65',
  notifTaskNext: '\u4e0b\u4e00\u6b65',
  notifTaskDone: '\u5b8c\u6210',
  notifTaskCancel: '\u53d6\u6d88',
  notifTaskRequired: '\u8bf7\u628a\u8fd9\u4e00\u6b65\u586b\u5b8c\u6574',
  notifTaskTooLong: '\u94fe\u63a5\u8d85\u8fc7 500 \u5b57\uff0c\u8bf7\u7f29\u77ed\u542f\u52a8\u547d\u4ee4',
  notifTaskBadPort: '\u7aef\u53e3\u987b\u5728 1\u201365535',
  notifTaskRemoteNote: '\u8fdc\u7a0b\u670d\u52a1\u5668\u4e0a\u7684\u4efb\u52a1\u662f\u7f16\u7a0b\u4efb\u52a1\u3002',
  notifTaskWizardEdit: '\u7f16\u8f91\u53c2\u6570',
  notifTaskOneLine: '\u542f\u52a8\u547d\u4ee4\u4e0d\u80fd\u6362\u884c',
  notifNavApps: '\u5c0f\u7a0b\u5e8f',
  notifNavExperts: 'AI \u4e13\u5bb6',
  notifNavWorkflows: '\u5de5\u4f5c\u6d41',
  notifNavTools: '\u5de5\u5177',
  notifNavEmployees: '\u6570\u5b57\u5458\u5de5',
  notifNavSkills: '\u6280\u80fd',
  notifNavMcp: '\u8fde\u63a5\u5668',
  notifNavPlugins: '\u63d2\u4ef6',
  notifNavFiles: '\u4e91\u76d8',
  notifNavKnowledge: '\u77e5\u8bc6\u5e93',
  notifNavCompanion: '\u4f34\u8bfb',
  notifNavLatex: 'Latex\u6a21\u677f',
  notifNavIm: 'IM',
  notifNavEmail: '\u90ae\u7bb1',
  notifNavGithub: 'GitHub',
  notifNavHardware: '\u786c\u4ef6',
  notifNavSettings: '\u8bbe\u7f6e',
  notifNavGroupSettingsEssentials: '\u57fa\u7840\u8bbe\u7f6e',
  notifNavGroupSettingsAi: 'AI \u4e0e\u6a21\u578b',
  notifNavGroupSettingsData: '\u6570\u636e\u4e0e\u8bb0\u5fc6',
  notifNavGroupSettingsIntegration: '\u96c6\u6210\u4e0e\u63a5\u5165',
  notifNavGroupSettingsSystem: '\u7cfb\u7edf',
  notifNavSettingsGeneral: '\u901a\u7528\u8bbe\u7f6e',
  notifNavSettingsProxy: '\u4ee3\u7406\u8bbe\u7f6e',
  notifNavSettingsUi: 'UI \u914d\u7f6e',
  notifNavSettingsPet: '\u5ba0\u7269',
  notifNavSettingsPetStore: '\u5ba0\u7269 \u00b7 \u5ba0\u7269\u5e02\u573a',
  notifNavSettingsProgramming: '\u7f16\u7a0b\u8bbe\u7f6e',
  notifNavSettingsLatex: 'LaTeX',
  notifNavSettingsPpt: 'PPT \u98ce\u683c',
  notifNavSettingsPdf: 'PDF \u98ce\u683c',
  notifNavSettingsSearch: '\u641c\u7d22\u5f15\u64ce',
  notifNavSettingsLlm: '\u5927\u6a21\u578b\u914d\u7f6e',
  notifNavSettingsLlmProviders: '\u5927\u6a21\u578b\u914d\u7f6e \u00b7 \u670d\u52a1\u5546\u7ba1\u7406',
  notifNavSettingsLlmCache: '\u7f13\u5b58\u670d\u52a1',
  notifNavSettingsEmbedding: 'AI \u6a21\u578b',
  notifNavSettingsMemory: '\u8bb0\u5fc6\u7ba1\u7406',
  notifNavSettingsBotCatalog: '\u673a\u5668\u4eba\u6280\u80fd\u76ee\u5f55',
  notifNavSettingsAgentGroup: '\u667a\u80fd\u4f53\u7f16\u7ec4',
  notifNavSettingsSharedPages: '\u5171\u4eab\u4ea7\u51fa\u9875',
  notifNavSettingsKnowledge: '\u77e5\u8bc6\u5e93',
  notifNavSettingsMis: 'MIS\u6570\u636e',
  notifNavSettingsMigration: '\u8fc1\u51fa\u4e0e\u8fc1\u5165',
  notifNavSettingsEmployees: '\u6570\u5b57\u5458\u5de5',
  notifNavSettingsIm: 'IM',
  notifNavSettingsEmail: '\u90ae\u7bb1',
  notifNavSettingsGithub: 'GitHub & GitLab',
  notifNavSettingsCloudAgent: '\u4e91\u7aef Agent',
  notifNavSettingsHardware: '\u786c\u4ef6\u63a5\u5165',
  notifNavSettingsRedeem: '\u670d\u52a1\u5151\u6362',
  notifNavSettingsTokenBank: 'Token \u94f6\u884c',
  notifNavSettingsSecurity: '\u5b89\u5168\u7b56\u7565',
  notifNavSettingsSystem: '\u7cfb\u7edf',
  notifNavSettingsAssets: '\u8d44\u4ea7\u7ba1\u7406',
  notifNavCheckin: '\u7b7e\u5230',
  notifNavBots: 'Bot',
  notifNavAbout: '\u5173\u4e8e',
  notifNavOnlineUpdate: '\u5728\u7ebf\u66f4\u65b0',
  notifFormButtonText: '\u6309\u94ae\u6587\u5b57',
  notifFormButtonTextPlaceholder: '\u67e5\u770b\u8be6\u60c5',
  notifFormSourceLang: '\u539f\u6587\u8bed\u8a00',
  notifFormTranslateTargets: '\u540c\u65f6\u4fdd\u5b58\u4e3a',
  notifFormTranslateHint: '\u52fe\u9009\u7684\u8bed\u8a00\u4f1a\u4ece\u539f\u6587\u7ffb\u8bd1\u3002\u94fe\u63a5\u4e0d\u7ffb\u8bd1\u3002',
  notifLangZhHans: '\u7b80\u4f53\u4e2d\u6587',
  notifLangZhHant: '\u7e41\u4f53\u4e2d\u6587',
  notifLangEn: '\u82f1\u6587',
  notifLangMn: '\u897f\u91cc\u5c14\u8499\u53e4\u6587',
  notifBadgePinned: '\u7f6e\u9876',
  notifFormPublishNow: '\u7acb\u5373\u53d1\u5e03',
  notifFormSaveDraft: '\u4fdd\u5b58\u8349\u7a3f',
  notifFormCancel: '\u53d6\u6d88',
  notifFormTitlePlaceholder: '\u901a\u77e5\u6807\u9898\uff08\u6700\u591a 100 \u5b57\u7b26\uff09',
  notifFormContentPlaceholder: '\u901a\u77e5\u5185\u5bb9\uff0cMarkdown \u683c\u5f0f\uff08\u6700\u591a 2000 \u5b57\u7b26\uff09',
  notifFormSelectHubs: '\u9009\u62e9 Hub \u5b9e\u4f8b...',
  notifFormSelectTenant: '\u9009\u62e9 Hub \u548c\u79df\u6237...',
  notifFormHub: 'Hub',
  notifFormTenant: '\u79df\u6237',
  notifFormAddTenant: '\u6dfb\u52a0\u76ee\u6807',
  notifFormSelectedTenants: '\u5df2\u9009\u76ee\u6807',
  notifFormNoHubs: '\u6682\u65e0\u53ef\u9009 Hub',
  notifFormNoTenants: '\u6682\u65e0\u53ef\u9009\u79df\u6237',
  notifFormTenantAlreadyAdded: '\u8be5 Hub \u548c\u79df\u6237\u5df2\u9009\u62e9\u3002',
  notifFormRemoveTenant: '\u79fb\u9664',
  notifFormImmediate: '\u7acb\u5373',
  notifFormScheduled: '\u5b9a\u65f6',
  notifFormPublishScheduled: '\u5b9a\u65f6\u53d1\u5e03',
  notifRevoke: '\u64a4\u56de',
  notifRevokeConfirm: '\u786e\u8ba4\u64a4\u56de\u6b64\u901a\u77e5\uff1f\u5b83\u4f1a\u4ece\u6240\u6709\u5ba2\u6237\u7aef\u79fb\u9664\u3002',
  notifRevoked: '\u901a\u77e5\u5df2\u64a4\u56de\u3002',
  notifRevokeFailed: '\u64a4\u56de\u5931\u8d25\uff1a{error}',
  notifDelete: '\u5220\u9664',
  notifDeleteConfirm: '\u786e\u8ba4\u6c38\u4e45\u5220\u9664\u6b64\u901a\u77e5\uff1f\u5df2\u53d1\u5e03\u7684\u901a\u77e5\u987b\u5148\u64a4\u56de\u3002',
  notifDeleted: '\u901a\u77e5\u5df2\u5220\u9664\u3002',
  notifDeleteFailed: '\u5220\u9664\u5931\u8d25\uff1a{error}',
  notifCreated: '\u901a\u77e5\u5df2\u521b\u5efa\u3002',
  notifScheduledSaved: '\u5df2\u4fdd\u5b58\uff0c\u5230\u53d1\u5e03\u65f6\u95f4\u540e\u53d1\u51fa\u3002',
  notifSavedWithUnsavedChanges: '\u63d0\u4ea4\u7684\u5185\u5bb9\u5df2\u4fdd\u5b58\uff1b\u4e4b\u540e\u7684\u4fee\u6539\u5c1a\u672a\u4fdd\u5b58\u3002',
  notifCreateFailed: '\u521b\u5efa\u901a\u77e5\u5931\u8d25\uff1a{error}',
  notifCascadeTitle: '\u7ea7\u8054\u63a8\u9001',
  notifCascadeHub: 'Hub',
  notifCascadeTime: '\u63a8\u9001\u65f6\u95f4',
  notifCascadeStatus: '\u72b6\u6001',
  notifCascadeSuccess: '\u6210\u529f',
  notifCascadeFailed: '\u5931\u8d25',
  notifCascadePending: '\u5f85\u63a8\u9001',
  notifCascadeTimeout: '\u8d85\u65f6',
  notifCascadeAuthFailed: '\u8ba4\u8bc1\u5931\u8d25',
  notifDetailBack: '\u8fd4\u56de\u5217\u8868',
  notifDetailStats: '\u9001\u8fbe\u7edf\u8ba1',
  notifDetailTotal: '\u603b\u63a8\u9001\u6570',
  notifDetailRead: '\u5df2\u8bfb',
  notifDetailReadRate: '\u5df2\u8bfb\u7387',
  notifValidationTitle: '\u6807\u9898\u4e0d\u80fd\u4e3a\u7a7a\uff08\u6700\u591a 100 \u5b57\u7b26\uff09',
  notifValidationContent: '\u5185\u5bb9\u4e0d\u80fd\u4e3a\u7a7a\uff08\u6700\u591a 2000 \u5b57\u7b26\uff09',
  notifValidationAudience: '\u8bf7\u9009\u62e9\u53d7\u4f17',
  notifValidationLink: '\u94fe\u63a5\u987b\u662f http(s) \u7f51\u5740\uff0c\u6216\u4ece\u529f\u80fd\u5217\u8868\u9009\u62e9',
  notifErrDisplayLimit: '\u8bf7\u586b\u5199 1 \u5230 999 \u7684\u70b9\u51fb\u6b21\u6570\u3002',
  notifValidationPublishAt: '\u8bf7\u9009\u62e9\u53d1\u5e03\u65f6\u95f4',
  notifValidationPublishFuture: '\u53d1\u5e03\u65f6\u95f4\u987b\u665a\u4e8e\u73b0\u5728',
  notifValidationExpireAt: '\u8fc7\u671f\u65f6\u95f4\u4e0d\u662f\u6709\u6548\u65e5\u671f',
  notifValidationExpireOrder: '\u8fc7\u671f\u65f6\u95f4\u987b\u665a\u4e8e\u53d1\u5e03\u65f6\u95f4',
  notifHubCount: '{count} \u4e2a Hub',
  notifHubCountOne: '1 \u4e2a Hub'
});

Object.assign(I18N_MN, {
  notifPagePrevious: '\u04e8\u043c\u043d\u04e9\u0445 \u0445\u0443\u0443\u0434\u0430\u0441',
  notifPageNext: '\u0414\u0430\u0440\u0430\u0430\u0433\u0438\u0439\u043d \u0445\u0443\u0443\u0434\u0430\u0441',
  notifSectionContent: '\u041c\u044d\u0434\u044d\u0433\u0434\u044d\u043b\u0438\u0439\u043d \u0430\u0433\u0443\u0443\u043b\u0433\u0430',
  notifSectionLanguage: '\u0425\u044d\u043b\u043d\u0438\u0439 \u0445\u0443\u0432\u0438\u043b\u0431\u0430\u0440',
  notifSectionDelivery: '\u0418\u043b\u0433\u044d\u044d\u0445 \u0442\u043e\u0445\u0438\u0440\u0433\u043e\u043e',
  notifSectionDisplay: '\u0425\u0430\u0440\u0443\u0443\u043b\u0430\u0445 \u0431\u0430 \u0438\u043b\u0433\u044d\u044d\u0445',
  notifFormPinned: '\u0411\u044d\u0445\u044d\u043b\u0441\u044d\u043d \u043c\u044d\u0434\u044d\u0433\u0434\u044d\u043b (\u0445\u04e9\u0432\u04e9\u0433\u0447 \u0442\u0443\u0443\u0437)',
  notifFormPinnedForever: '\u0411\u0430\u0439\u043d\u0433\u0430 \u0431\u044d\u0445\u043b\u044d\u0445 (\u04af\u0440\u0433\u044d\u043b\u0436 \u0437\u04af\u04af\u043d \u0442\u0430\u043b\u0434)',
  notifFormRepeat: '\u0422\u043e\u0432\u0447 \u0434\u0430\u0440\u0441\u043d\u044b \u0434\u0430\u0440\u0430\u0430',
  notifFormRepeatOnce: '\u041d\u044d\u0433 \u0443\u0434\u0430\u0430',
  notifFormRepeatMany: '\u041e\u043b\u043e\u043d \u0443\u0434\u0430\u0430',
  notifFormCycle: '\u0414\u0430\u0445\u0438\u043d \u0445\u0430\u0440\u0443\u0443\u043b\u0430\u0445',
  notifFormCycleAlways: '\u0411\u0430\u0439\u043d\u0433\u0430 \u0445\u0430\u0440\u0443\u0443\u043b\u0430\u0445',
  notifFormCycleNone: '\u0414\u0430\u0445\u0438\u0436 \u0445\u0430\u0440\u0443\u0443\u043b\u0430\u0445\u0433\u04af\u0439',
  notifFormCycleDay: '\u04e8\u0434\u04e9\u0440 \u0431\u04af\u0440',
  notifFormCycleWeek: '\u0414\u043e\u043b\u043e\u043e \u0445\u043e\u043d\u043e\u0433 \u0431\u04af\u0440',
  notifFormCycleMonth: '\u0421\u0430\u0440 \u0431\u04af\u0440',
  notifFormCycleYear: '\u0416\u0438\u043b \u0431\u04af\u0440',
  notifFormLimit: '\u0422\u043e\u043e',
  notifFormScheduleHint: '\u041d\u044d\u0433 \u0443\u0434\u0430\u0430: \u0442\u043e\u0432\u0447 \u0434\u0430\u0440\u0441\u043d\u044b \u0434\u0430\u0440\u0430\u0430 \u044d\u043d\u044d \u043c\u04e9\u0447\u043b\u04e9\u0433\u0442 \u0434\u0430\u0445\u0438\u0436 \u0445\u0430\u0440\u0430\u0433\u0434\u0430\u0445\u0433\u04af\u0439. \u041c\u04e9\u0447\u043b\u04e9\u0433\u0433\u04af\u0439 \u0431\u043e\u043b \u0434\u0430\u0445\u0438\u0436 \u0445\u044d\u0437\u044d\u044d \u0447 \u04af\u0433\u04af\u0439. \u041e\u043b\u043e\u043d \u0443\u0434\u0430\u0430: \u0431\u0430\u0439\u043d\u0433\u0430 \u0445\u0430\u0440\u0443\u0443\u043b\u0436 \u0431\u043e\u043b\u043d\u043e, \u044d\u0441\u0432\u044d\u043b \u0442\u043e\u0433\u0442\u043e\u043e\u0441\u043e\u043d \u0442\u043e\u043e\u043d\u0434 \u0445\u04af\u0440\u0441\u043d\u0438\u0439 \u0434\u0430\u0440\u0430\u0430 \u043d\u0443\u0443\u043d\u0430. \u041c\u04e9\u0447\u043b\u04e9\u0433\u0442\u044d\u0439 \u0431\u043e\u043b \u0434\u0430\u0440\u0430\u0430\u0433\u0438\u0439\u043d \u043c\u04e9\u0447\u043b\u04e9\u0433\u0442 \u0434\u0430\u0445\u0438\u043d \u0442\u043e\u043e\u043b\u043d\u043e. \u0410\u043d\u0445\u0434\u0430\u0433\u0447 \u043d\u044c \u043d\u044d\u0433 \u0443\u0434\u0430\u0430.',
  notifFormLink: '\u0425\u043e\u043b\u0431\u043e\u043e\u0441 (\u0437\u0430\u0430\u0432\u0430\u043b \u0431\u0438\u0448)',
  notifFormLinkPlaceholder: 'https://... \u0442\u0443\u0443\u0437\u043d\u044b \u0442\u043e\u0432\u0447\u043e\u043e\u0440 \u043d\u044d\u044d\u0433\u0434\u044d\u043d\u044d',
  notifFormGuiNav: '\u0425\u044d\u0441\u044d\u0433',
  notifFormGuiNavCustom: '\u04e8\u04e9\u0440\u0438\u0439\u043d \u0445\u043e\u043b\u0431\u043e\u043e\u0441',
  notifNavGroupFeatures: '\u0411\u043e\u043b\u043e\u043c\u0436\u0443\u0443\u0434',
  notifNavGroupExtensions: '\u04e8\u0440\u0433\u04e9\u0442\u0433\u04e9\u043b',
  notifNavGroupLibrary: '\u0421\u0430\u043d',
  notifNavGroupConnect: '\u0425\u043e\u043b\u0431\u043e\u0445',
  notifNavWorkbench: '\u0410\u0436\u043b\u044b\u043d \u0442\u0430\u043b\u0431\u0430\u0440',
  notifNavTasks: '\u0414\u0430\u0430\u043b\u0433\u0430\u0432\u0440\u0443\u0443\u0434',
  notifNavCreateTask: '\u0414\u0430\u0430\u043b\u0433\u0430\u0432\u0430\u0440 \u04af\u04af\u0441\u0433\u044d\u0445',
  notifTaskWhere: '\u0425\u0430\u0430\u043d\u0430 \u0433\u04af\u0439\u0446\u044d\u0442\u0433\u044d\u0445',
  notifTaskPlaceLocal: '\u042d\u043d\u044d \u043a\u043e\u043c\u043f\u044c\u044e\u0442\u0435\u0440',
  notifTaskPlaceCloud: '\u04ae\u04af\u043b',
  notifTaskPlaceRemote: '\u0410\u043b\u0441\u044b\u043d \u0441\u0435\u0440\u0432\u0435\u0440',
  notifTaskStepType: '\u0414\u0430\u0430\u043b\u0433\u0430\u0432\u0440\u044b\u043d \u0442\u04e9\u0440\u04e9\u043b',
  notifTaskTypeChat: '\u042f\u0440\u0438\u0430',
  notifTaskTypeCoding: '\u041f\u0440\u043e\u0433\u0440\u0430\u043c\u0447\u043b\u0430\u043b',
  notifTaskHost: 'IP',
  notifTaskPort: '\u041f\u043e\u0440\u0442',
  notifTaskUser: '\u0425\u044d\u0440\u044d\u0433\u043b\u044d\u0433\u0447',
  notifTaskPass: '\u041d\u0443\u0443\u0446 \u04af\u0433',
  notifTaskDir: '\u0410\u0436\u043b\u044b\u043d \u0445\u0430\u0432\u0442\u0430\u0441',
  notifTaskPassHint: '\u041d\u0443\u0443\u0446 \u04af\u0433 \u043c\u044d\u0434\u044d\u0433\u0434\u044d\u043b\u0434 \u0445\u0430\u0434\u0433\u0430\u043b\u0430\u0433\u0434\u0430\u0436, \u0445\u043e\u043b\u0431\u043e\u043e\u0441\u044b\u0433 \u043d\u044d\u044d\u0441\u044d\u043d \u043a\u043b\u0438\u0435\u043d\u0442\u044d\u0434 \u043e\u0447\u043d\u043e.',
  notifTaskStepCommand: '\u042d\u0445\u043b\u04af\u04af\u043b\u044d\u0445 \u043a\u043e\u043c\u0430\u043d\u0434',
  notifTaskCommandHint: '\u042d\u043d\u044d \u0442\u0435\u043a\u0441\u0442 \u0434\u0430\u0430\u043b\u0433\u0430\u0432\u0440\u044b\u043d \u044d\u0445\u043d\u0438\u0439 \u0437\u0443\u0440\u0432\u0430\u0441 \u0431\u043e\u043b\u043d\u043e.',
  notifTaskLocalCodingHint: '\u042d\u043d\u044d \u043a\u043e\u043c\u043f\u044c\u044e\u0442\u0435\u0440 \u0434\u044d\u044d\u0440\u0445 \u043f\u0440\u043e\u0433\u0440\u0430\u043c\u0447\u043b\u0430\u043b \u0448\u0438\u043d\u044d \u0434\u0430\u0430\u043b\u0433\u0430\u0432\u0430\u0440 \u043d\u044d\u044d\u0436, \u0445\u044d\u0440\u044d\u0433\u043b\u044d\u0433\u0447 \u0430\u0436\u043b\u044b\u043d \u0445\u0430\u0432\u0442\u0441\u0430\u0430 \u0441\u043e\u043d\u0433\u043e\u0441\u043d\u044b \u0434\u0430\u0440\u0430\u0430 \u044d\u0445\u044d\u043b\u043d\u044d.',
  notifTaskBack: '\u0411\u0443\u0446\u0430\u0445',
  notifTaskNext: '\u0414\u0430\u0440\u0430\u0430\u0445',
  notifTaskDone: '\u0414\u0443\u0443\u0441\u0433\u0430\u0445',
  notifTaskCancel: '\u0411\u043e\u043b\u0438\u0445',
  notifTaskRequired: '\u042d\u043d\u044d \u0430\u043b\u0445\u043c\u044b\u0433 \u0431\u04af\u0440\u044d\u043d \u0431\u04e9\u0433\u043b\u04e9\u043d\u04e9 \u04af\u04af',
  notifTaskTooLong: '\u0425\u043e\u043b\u0431\u043e\u043e\u0441 500 \u0442\u044d\u043c\u0434\u044d\u0433\u0442\u044d\u044d\u0441 \u0443\u0440\u0442 \u0431\u0430\u0439\u043d\u0430. \u041a\u043e\u043c\u0430\u043d\u0434\u044b\u0433 \u0431\u043e\u0433\u0438\u043d\u043e\u0441\u0433\u043e\u043d\u043e \u0443\u0443',
  notifTaskBadPort: '\u041f\u043e\u0440\u0442 1\u201365535 \u0445\u043e\u043e\u0440\u043e\u043d\u0434 \u0431\u0430\u0439\u043d\u0430',
  notifTaskRemoteNote: '\u0410\u043b\u0441\u044b\u043d \u0441\u0435\u0440\u0432\u0435\u0440 \u0434\u044d\u044d\u0440\u0445 \u0434\u0430\u0430\u043b\u0433\u0430\u0432\u0430\u0440 \u043d\u044c \u043f\u0440\u043e\u0433\u0440\u0430\u043c\u0447\u043b\u0430\u043b\u044b\u043d \u0434\u0430\u0430\u043b\u0433\u0430\u0432\u0430\u0440.',
  notifTaskWizardEdit: '\u0417\u0430\u0441\u0430\u0445',
  notifTaskOneLine: '\u042d\u0445\u043b\u04af\u04af\u043b\u044d\u0445 \u043a\u043e\u043c\u0430\u043d\u0434 \u043d\u044d\u0433 \u043c\u04e9\u0440 \u0431\u0430\u0439\u043d\u0430',
  notifNavApps: 'MiniAPP',
  notifNavExperts: 'AI \u044d\u043a\u0441\u043f\u0435\u0440\u0442',
  notifNavWorkflows: '\u0410\u0436\u043b\u044b\u043d \u0443\u0440\u0441\u0433\u0430\u043b',
  notifNavTools: '\u0411\u0430\u0433\u0430\u0436',
  notifNavEmployees: '\u0422\u043e\u043e\u043d \u0430\u0436\u0438\u043b\u0442\u0430\u043d',
  notifNavSkills: '\u0423\u0440 \u0447\u0430\u0434\u0432\u0430\u0440',
  notifNavMcp: '\u0425\u043e\u043b\u0431\u043e\u0433\u0447',
  notifNavPlugins: '\u041f\u043b\u0430\u0433\u0438\u043d',
  notifNavFiles: '\u04ae\u04af\u043b\u044d\u043d \u0434\u0438\u0441\u043a',
  notifNavKnowledge: '\u041c\u044d\u0434\u043b\u044d\u0433\u0438\u0439\u043d \u0441\u0430\u043d',
  notifNavCompanion: '\u0414\u0430\u0433\u0430\u043b\u0434\u0430\u043d \u0443\u043d\u0448\u0438\u0445',
  notifNavLatex: 'LaTeX \u0437\u0430\u0433\u0432\u0430\u0440',
  notifNavIm: 'IM',
  notifNavEmail: '\u0418\u043c\u044d\u0439\u043b',
  notifNavGithub: 'GitHub',
  notifNavHardware: '\u0422\u0435\u0445\u043d\u0438\u043a',
  notifNavSettings: '\u0422\u043e\u0445\u0438\u0440\u0433\u043e\u043e',
  notifNavGroupSettingsEssentials: '\u04ae\u043d\u0434\u0441\u044d\u043d',
  notifNavGroupSettingsAi: 'AI \u0431\u0430 \u0437\u0430\u0433\u0432\u0430\u0440',
  notifNavGroupSettingsData: '\u04e8\u0433\u04e9\u0433\u0434\u04e9\u043b \u0431\u0430 \u0441\u0430\u043d\u0430\u0445 \u043e\u0439',
  notifNavGroupSettingsIntegration: '\u0425\u043e\u043b\u0431\u043e\u043b\u0442',
  notifNavGroupSettingsSystem: '\u0421\u0438\u0441\u0442\u0435\u043c',
  notifNavSettingsGeneral: '\u0415\u0440\u04e9\u043d\u0445\u0438\u0439',
  notifNavSettingsProxy: '\u041f\u0440\u043e\u043a\u0441\u0438',
  notifNavSettingsUi: '\u0418\u043d\u0442\u0435\u0440\u0444\u044d\u0439\u0441',
  notifNavSettingsPet: '\u0410\u043c\u044c\u0442\u0430\u043d',
  notifNavSettingsPetStore: '\u0410\u043c\u044c\u0442\u0430\u043d \u00b7 \u0422\u044d\u0436\u044d\u044d\u0432\u0440\u0438\u0439\u043d \u0437\u0430\u0445',
  notifNavSettingsProgramming: '\u041f\u0440\u043e\u0433\u0440\u0430\u043c\u0447\u043b\u0430\u043b',
  notifNavSettingsLatex: 'LaTeX',
  notifNavSettingsPpt: 'PPT \u0445\u044d\u0432 \u043c\u0430\u044f\u0433',
  notifNavSettingsPdf: 'PDF \u0445\u044d\u0432 \u043c\u0430\u044f\u0433',
  notifNavSettingsSearch: '\u0425\u0430\u0439\u043b\u0442\u044b\u043d \u0441\u0438\u0441\u0442\u0435\u043c',
  notifNavSettingsLlm: 'LLM \u0442\u043e\u0445\u0438\u0440\u0433\u043e\u043e',
  notifNavSettingsLlmProviders: 'LLM \u0442\u043e\u0445\u0438\u0440\u0433\u043e\u043e \u00b7 \u04ae\u0439\u043b\u0447\u0438\u043b\u0433\u044d\u044d \u04af\u0437\u04af\u04af\u043b\u044d\u0433\u0447',
  notifNavSettingsLlmCache: '\u041a\u044d\u0448 \u04af\u0439\u043b\u0447\u0438\u043b\u0433\u044d\u044d',
  notifNavSettingsEmbedding: 'AI \u0437\u0430\u0433\u0432\u0430\u0440',
  notifNavSettingsMemory: '\u0421\u0430\u043d\u0430\u0445 \u043e\u0439',
  notifNavSettingsBotCatalog: 'Bot \u043a\u0430\u0442\u0430\u043b\u043e\u0433',
  notifNavSettingsAgentGroup: '\u0410\u0433\u0435\u043d\u0442\u044b\u043d \u0431\u04af\u043b\u044d\u0433',
  notifNavSettingsSharedPages: '\u0425\u0443\u0432\u0430\u0430\u043b\u0446\u0441\u0430\u043d \u0445\u0443\u0443\u0434\u0430\u0441',
  notifNavSettingsKnowledge: '\u041c\u044d\u0434\u043b\u044d\u0433',
  notifNavSettingsMis: 'MIS \u04e9\u0433\u04e9\u0433\u0434\u04e9\u043b',
  notifNavSettingsMigration: '\u0413\u0430\u0440\u0433\u0430\u0445 \u0431\u0430 \u043e\u0440\u0443\u0443\u043b\u0430\u0445',
  notifNavSettingsEmployees: '\u0422\u043e\u043e\u043d \u0430\u0436\u0438\u043b\u0442\u043d\u0443\u0443\u0434',
  notifNavSettingsIm: 'IM',
  notifNavSettingsEmail: '\u0418\u043c\u044d\u0439\u043b',
  notifNavSettingsGithub: 'GitHub & GitLab',
  notifNavSettingsCloudAgent: '\u04ae\u04af\u043b\u044d\u043d \u0430\u0433\u0435\u043d\u0442',
  notifNavSettingsHardware: '\u0422\u0435\u0445\u043d\u0438\u043a \u0445\u0430\u043d\u0434\u0430\u043b\u0442',
  notifNavSettingsRedeem: '\u04ae\u0439\u043b\u0447\u0438\u043b\u0433\u044d\u044d \u0438\u0434\u044d\u0432\u0445\u0436\u04af\u04af\u043b\u044d\u0445',
  notifNavSettingsTokenBank: 'Token \u0431\u0430\u043d\u043a',
  notifNavSettingsSecurity: '\u0410\u044e\u0443\u043b\u0433\u04af\u0439 \u0431\u0430\u0439\u0434\u0430\u043b',
  notifNavSettingsSystem: '\u0421\u0438\u0441\u0442\u0435\u043c',
  notifNavSettingsAssets: '\u0425\u04e9\u0440\u04e9\u043d\u0433\u0438\u0439\u043d \u0443\u0434\u0438\u0440\u0434\u043b\u0430\u0433\u0430',
  notifNavCheckin: '\u0411\u04af\u0440\u0442\u0433\u044d\u043b',
  notifNavBots: 'Bot',
  notifNavAbout: '\u0422\u0443\u0445\u0430\u0439',
  notifNavOnlineUpdate: '\u041e\u043d\u043b\u0430\u0439\u043d \u0448\u0438\u043d\u044d\u0447\u043b\u044d\u043b',
  notifFormButtonText: '\u0422\u043e\u0432\u0447\u043d\u044b \u043d\u044d\u0440',
  notifFormButtonTextPlaceholder: '\u0414\u044d\u043b\u0433\u044d\u0440\u044d\u043d\u0433\u04af\u0439 \u0445\u0430\u0440\u0430\u0445',
  notifFormSourceLang: '\u042d\u0445 \u0445\u044d\u043b',
  notifFormTranslateTargets: '\u041c\u04e9\u043d \u0445\u0430\u0434\u0433\u0430\u043b\u0430\u0445',
  notifFormTranslateHint: '\u0421\u043e\u043d\u0433\u043e\u0441\u043e\u043d \u0445\u044d\u043b\u0438\u0439\u0433 \u044d\u0445\u044d\u044d\u0441 \u043e\u0440\u0447\u0443\u0443\u043b\u043d\u0430. \u0425\u043e\u043b\u0431\u043e\u043e\u0441 \u043e\u0440\u0447\u0443\u0443\u043b\u0430\u0433\u0434\u0430\u0445\u0433\u04af\u0439.',
  notifLangZhHans: '\u0425\u044f\u043b\u0431\u0430\u0440\u0448\u0443\u0443\u043b\u0441\u0430\u043d \u0445\u044f\u0442\u0430\u0434',
  notifLangZhHant: '\u0423\u043b\u0430\u043c\u0436\u043b\u0430\u043b\u0442 \u0445\u044f\u0442\u0430\u0434',
  notifLangEn: '\u0410\u043d\u0433\u043b\u0438',
  notifLangMn: '\u041a\u0438\u0440\u0438\u043b\u043b \u043c\u043e\u043d\u0433\u043e\u043b',
  notifBadgePinned: '\u0411\u044d\u0445\u044d\u043b\u0441\u044d\u043d',
  notifHubCount: '{count} Hub',
  notifHubCountOne: '1 Hub',
  notifValidationLink: '\u0425\u043e\u043b\u0431\u043e\u043e\u0441 http(s) \u0445\u0430\u044f\u0433 \u044d\u0441\u0432\u044d\u043b \u0436\u0430\u0433\u0441\u0430\u0430\u043b\u0442\u0430\u0430\u0441 \u0441\u043e\u043d\u0433\u043e\u0441\u043e\u043d \u0445\u044d\u0441\u044d\u0433 \u0431\u0430\u0439\u0445 \u0451\u0441\u0442\u043e\u0439',
  notifErrDisplayLimit: '1-\u044d\u044d\u0441 999 \u0445\u04af\u0440\u0442\u044d\u043b\u0445 \u0442\u043e\u043e \u043e\u0440\u0443\u0443\u043b\u043d\u0430 \u0443\u0443.',
  notifValidationPublishAt: '\u041d\u0438\u0439\u0442\u043b\u044d\u0445 \u0446\u0430\u0433\u0430\u0430 \u0441\u043e\u043d\u0433\u043e\u043d\u043e \u0443\u0443',
  notifValidationPublishFuture: '\u041d\u0438\u0439\u0442\u043b\u044d\u0445 \u0446\u0430\u0433 \u043e\u0434\u043e\u043e\u0433\u043e\u043e\u0441 \u0445\u043e\u0439\u0448 \u0431\u0430\u0439\u0445 \u0451\u0441\u0442\u043e\u0439',
  notifValidationExpireAt: '\u0414\u0443\u0443\u0441\u0430\u0445 \u0446\u0430\u0433 \u0431\u0443\u0440\u0443\u0443 \u0431\u0430\u0439\u043d\u0430',
  notifValidationExpireOrder: '\u0414\u0443\u0443\u0441\u0430\u0445 \u0446\u0430\u0433 \u043d\u0438\u0439\u0442\u043b\u044d\u0445 \u0446\u0430\u0433\u0430\u0430\u0441 \u0445\u043e\u0439\u0448 \u0431\u0430\u0439\u0445 \u0451\u0441\u0442\u043e\u0439',
  notifScheduledSaved: '\u0425\u0430\u0434\u0433\u0430\u043b\u0441\u0430\u043d. \u0422\u043e\u0432\u043b\u043e\u0441\u043e\u043d \u0446\u0430\u0433\u0442 \u0438\u043b\u0433\u044d\u044d\u043d\u044d.',
  notifSavedWithUnsavedChanges: '\u0418\u043b\u0433\u044d\u044d\u0441\u044d\u043d \u0445\u0443\u0432\u0438\u043b\u0431\u0430\u0440\u044b\u0433 \u0445\u0430\u0434\u0433\u0430\u043b\u043b\u0430\u0430. \u0414\u0430\u0440\u0430\u0430 \u043d\u044c \u0445\u0438\u0439\u0441\u044d\u043d \u0437\u0430\u0441\u0432\u0430\u0440\u0443\u0443\u0434 \u0445\u0430\u0434\u0433\u0430\u043b\u0430\u0433\u0430\u0434\u0430\u0430\u0433\u04af\u0439 \u0445\u044d\u0432\u044d\u044d\u0440 \u0431\u0430\u0439\u043d\u0430.',
  notifFormPublishScheduled: '\u0422\u043e\u0432\u043b\u043e\u0436 \u043d\u0438\u0439\u0442\u043b\u044d\u0445',
  notifCascadeTimeout: '\u0425\u0443\u0433\u0430\u0446\u0430\u0430 \u0445\u044d\u0442\u044d\u0440\u0441\u044d\u043d',
  notifCascadeAuthFailed: '\u041d\u044d\u0432\u0442\u0440\u044d\u043b\u0442 \u0430\u043c\u0436\u0438\u043b\u0442\u0433\u04af\u0439',
  notifDetailRead: '\u0423\u043d\u0448\u0441\u0430\u043d',
  notifDetailReadRate: '\u0423\u043d\u0448\u0441\u0430\u043d \u0445\u0443\u0432\u044c'
});

// --- Tab metadata ---
tabMeta.notifications = ['notifTitle', 'notifDesc'];
TAB_ICONS.notifications = '<svg viewBox="0 0 24 24"><path d="M12 2a7 7 0 0 0-7 7c0 3.53-.8 5.74-1.64 7.13A1 1 0 0 0 4.2 18h15.6a1 1 0 0 0 .84-1.87C19.8 14.74 19 12.53 19 9a7 7 0 0 0-7-7Z"></path><path d="M9.1 19a3 3 0 0 0 5.8 0"></path></svg>';

// --- State ---
var notifPage = 1;
var notifPageSize = 20;
var notifPaintLang = '';
var notifListEpoch = 0;
var notifDetailEpoch = 0;
var notifCreateEpoch = 0;
var notifCreateSession = 0;
var notifCreateRevision = 0;
var notifLastList = null;
var notifLastDetail = null;
var notifDeferListReload = false;
var notifStatusFilter = '';
var notifViewMode = 'list'; // 'list' | 'create' | 'detail'
var notifSubmitting = false;
var notifMutations = new Set();
var notifCurrentId = null;
var notifHubListCache = null;
var notifTenantTargets = [];

// --- API helpers ---
function notifApiGet(path) {
  return api(path);
}
function notifApiPost(path, body) {
  return api(path, { method: 'POST', body: JSON.stringify(body || {}) });
}
function notifApiDelete(path) {
  return api(path, { method: 'DELETE' });
}

function notifToast(message, type) {
  if (typeof showToast === 'function') showToast(message, type === 'danger' ? 'error' : type);
  else alert(message);
}

function notifJsArg(value) {
  return escapeHtml(JSON.stringify(String(value || '')));
}

function notifCanDelete(n) {
  return !!n && (n.status === 'revoked' || n.status === 'draft' || n.status === 'expired');
}

function notifUnwrapItem(item) {
  if (!item) return null;
  if (item.notification) {
    var n = item.notification;
    n.cascade_results = item.cascade_results || n.cascade_results || [];
    return n;
  }
  return item;
}

function notifUnwrapList(data) {
  var raw = Array.isArray(data) ? data : (data && (data.items || data.notifications) || []);
  return raw.map(notifUnwrapItem).filter(Boolean);
}

function notifUnwrapDetail(data) {
  var n = notifUnwrapItem(data);
  if (data && data.notification) {
    n = data.notification;
    n.cascade_results = data.cascade_results || n.cascade_results || [];
  }
  return n || {};
}

// --- Load hub list for audience selector ---
var notifHubListInflight = null;
var notifHubListQueuedRefresh = null;
var notifHubListRequestFresh = false;
function notifLoadHubList(force) {
  if (!force && notifHubListCache) return Promise.resolve(notifHubListCache);
  if (notifHubListQueuedRefresh) return notifHubListQueuedRefresh;
  if (notifHubListInflight) {
    if (!force || notifHubListRequestFresh) return notifHubListInflight;
    notifHubListQueuedRefresh = notifHubListInflight.then(function() {
      notifHubListQueuedRefresh = null;
      return notifLoadHubList(true);
    });
    return notifHubListQueuedRefresh;
  }
  notifHubListRequestFresh = true;
  Promise.resolve().then(function() { notifHubListRequestFresh = false; });
  var request = notifApiGet('/api/admin/hubs').then(function(data) {
    notifHubListCache = Array.isArray(data) ? data : (data.hubs || []);
    return notifHubListCache;
  }, function() {
    return notifHubListCache || [];
  }).then(function(list) {
    if (notifHubListInflight === request) notifHubListInflight = null;
    return list;
  });
  notifHubListInflight = request;
  return request;
}

function notifHubID(hub) {
  return String(hub && (hub.id || hub.hub_id) || '');
}

function notifHubName(hub) {
  var id = notifHubID(hub);
  return String(hub && (hub.name || hub.hub_name) || id || 'Hub');
}

function notifTenantID(tenant) {
  return String(tenant && tenant.tenant_id || '');
}

function notifTenantName(tenant) {
  var id = notifTenantID(tenant);
  if (id === 'tenant_default') return String(tenant && tenant.tenant_name || tr('defaultTenant'));
  return String(tenant && tenant.tenant_name || id || tr('notifFormTenant'));
}

function notifTenantsForHub(hub) {
  var items = Array.isArray(hub && hub.tenants) ? hub.tenants.slice() : [];
  var hasDefault = items.some(function(t) { return notifTenantID(t) === 'tenant_default'; });
  if (!hasDefault && hub) {
    items.unshift({ tenant_id: 'tenant_default', tenant_name: tr('defaultTenant') });
  }
  return items;
}

// --- Render tab section (injected into DOM on load) ---
function initNotificationTab() {
  var main = document.querySelector('.main');
  if (!main || document.getElementById('tab-notifications')) return;
  var section = document.createElement('section');
  section.id = 'tab-notifications';
  section.className = 'panel card';
  section.innerHTML = '<div id="notifContent"></div>';
  var before = document.getElementById('tab-news') || document.getElementById('tab-system');
  main.insertBefore(section, before || null);
  renderNotifList();
  notifDeferListReload = true;
}

// --- Navigation button injection ---
function initNotificationNav() {
  var nav = document.querySelector('.nav');
  if (!nav || nav.querySelector('[data-tab="notifications"]')) return;
  var btn = document.createElement('button');
  btn.type = 'button';
  btn.setAttribute('data-tab', 'notifications');
  btn.onclick = function() { openTab('notifications'); };
  btn.innerHTML = '<span class="nav-icon" aria-hidden="true">' + TAB_ICONS.notifications + '</span>'
    + '<span data-i18n="navNotifications">' + tr('navNotifications') + '</span>'
    + '<small data-i18n="navNotificationsDesc">' + tr('navNotificationsDesc') + '</small>';
  // Insert into content group after news (or before failurelogs/system fallback)
  var newsBtn = nav.querySelector('[data-tab="news"]');
  var group = (newsBtn && newsBtn.closest('.nav-group')) || nav.querySelector('.nav-group[data-nav-group="community"]') || nav;
  if (newsBtn && newsBtn.parentNode === group) {
    group.insertBefore(btn, newsBtn.nextSibling);
  } else {
    var before = nav.querySelector('[data-tab="failurelogs"],[data-tab="system"]');
    group.insertBefore(btn, before || null);
  }
  if (typeof syncNavGroups === 'function') syncNavGroups();
}

// --- List view ---
function renderNotifList(opts) {
  notifListEpoch += 1;
  notifDetailEpoch += 1;
  notifCreateEpoch += 1;
  notifPaintLang = window.currentLang || '';
  notifViewMode = 'list';
  var root = document.getElementById('notifContent');
  if (!root) return;
  var relabel = !!(opts && opts.relabel && notifLastList
    && notifLastList.filter === notifStatusFilter
    && notifLastList.page === notifPage);
  var filterHtml = '<div class="notif-filters" role="group" aria-label="' + escapeHtml(tr('notifTitle')) + '">'
    + '<button type="button" class="notif-filter-button' + (notifStatusFilter === '' ? ' active' : '') + '" aria-pressed="' + (notifStatusFilter === '' ? 'true' : 'false') + '" onclick="notifSetFilter(\'\')">' + tr('notifFilterAll') + '</button>'
    + '<button type="button" class="notif-filter-button' + (notifStatusFilter === 'published' ? ' active' : '') + '" aria-pressed="' + (notifStatusFilter === 'published' ? 'true' : 'false') + '" onclick="notifSetFilter(\'published\')">' + tr('notifFilterPublished') + '</button>'
    + '<button type="button" class="notif-filter-button' + (notifStatusFilter === 'expired' ? ' active' : '') + '" aria-pressed="' + (notifStatusFilter === 'expired' ? 'true' : 'false') + '" onclick="notifSetFilter(\'expired\')">' + tr('notifFilterExpired') + '</button>'
    + '<button type="button" class="notif-filter-button' + (notifStatusFilter === 'revoked' ? ' active' : '') + '" aria-pressed="' + (notifStatusFilter === 'revoked' ? 'true' : 'false') + '" onclick="notifSetFilter(\'revoked\')">' + tr('notifFilterRevoked') + '</button>'
    + '<button type="button" class="notif-filter-button' + (notifStatusFilter === 'draft' ? ' active' : '') + '" aria-pressed="' + (notifStatusFilter === 'draft' ? 'true' : 'false') + '" onclick="notifSetFilter(\'draft\')">' + tr('notifFilterDraft') + '</button>'
    + '</div>';
  root.innerHTML = '<div class="notif-page-head"><div><span class="notif-eyebrow">HubCenter</span><h3>' + tr('notifTitle') + '</h3><div class="desc">' + tr('notifDesc') + '</div></div></div>'
    + '<div class="notif-toolbar">' + filterHtml + '<div class="notif-toolbar-actions">'
    + '<button type="button" class="notif-action" onclick="loadNotifList()">' + tr('notifRefresh') + '</button>'
    + '<button type="button" class="notif-action primary" onclick="renderNotifCreate()">' + tr('notifCreate') + '</button></div></div>'
    + '<div id="notifList" class="notif-list" role="region" aria-live="polite" aria-atomic="false" aria-label="' + escapeHtml(tr('notifTitle')) + '">' + (relabel ? '' : '<div class="notif-empty">' + tr('notifLoading') + '</div>') + '</div>';
  if (relabel) notifPaintListBody(notifLastList.items, notifLastList.total);
  else loadNotifList();
}

function notifSetFilter(s) { notifStatusFilter = s; notifPage = 1; renderNotifList(); }

function notifPaintListBody(items, total, listEl) {
  if (!listEl) listEl = document.getElementById('notifList');
  if (!listEl) return;
  var limit = notifPageSize;
  if (!items || !items.length) {
    listEl.innerHTML = '<div class="notif-empty">' + tr('notifEmpty') + '</div>';
    notifRenderPager(0, 0, limit);
    return;
  }
  listEl.innerHTML = items.map(notifCardHtml).join('');
  notifRenderPager(total, items.length, limit);
}

function loadNotifList() {
  var epoch = ++notifListEpoch;
  var listEl = document.getElementById('notifList');
  if (!listEl) return Promise.resolve();
  listEl.innerHTML = '<div class="notif-empty">' + tr('notifLoading') + '</div>';
  var limit = notifPageSize;
  var page = notifPage;
  var filter = notifStatusFilter;
  var offset = Math.max(0, (page - 1) * limit);
  var url = '/api/v1/admin/notifications?limit=' + limit + '&offset=' + offset;
  if (filter) url += '&status=' + encodeURIComponent(filter);
  return notifApiGet(url).then(function(data) {
    if (epoch !== notifListEpoch) return;
    var live = document.getElementById('notifList');
    if (!live || notifViewMode !== 'list') return;
    var items = notifUnwrapList(data);
    var total = Number(data && data.total || items.length || 0);
    if (items.length === 0 && total > 0 && page > 1 && notifPage === page) {
      notifPage -= 1;
      return loadNotifList();
    }
    notifLastList = { items: items, total: total, filter: filter, page: page };
    notifPaintListBody(items, total, live);
  }).catch(function(err) {
    if (epoch !== notifListEpoch) return;
    var live = document.getElementById('notifList');
    if (!live || notifViewMode !== 'list') return;
    live.innerHTML = '<div class="hint danger">' + tr('notifLoadFailed', { error: escapeHtml(err.message) }) + '</div>';
    notifRenderPager(0, 0, limit);
  });
}

function notifRenderPager(total, count, limit) {
  var listEl = document.getElementById('notifList');
  if (!listEl) return;
  var old = document.getElementById('notifPager');
  if (old) old.remove();
  if (total <= limit) return;
  var totalPages = Math.max(1, Math.ceil(total / limit));
  notifPage = Math.min(Math.max(1, notifPage), totalPages);
  var start = (notifPage - 1) * limit + 1;
  var end = Math.min(start + count - 1, total);
  var pager = document.createElement('div');
  pager.id = 'notifPager';
  pager.className = 'pager pager-compact';
  pager.innerHTML = '<div class="pager-meta">' + escapeHtml(start + '-' + end + ' / ' + total) + '</div>'
    + '<div class="pager-actions"><button class="btn-ghost" type="button" onclick="notifChangePage(-1)" aria-label="' + escapeHtml(tr('notifPagePrevious')) + '" title="' + escapeHtml(tr('notifPagePrevious')) + '" ' + (notifPage <= 1 ? 'disabled' : '') + '>&larr;</button>'
    + '<button class="btn-ghost" type="button" onclick="notifChangePage(1)" aria-label="' + escapeHtml(tr('notifPageNext')) + '" title="' + escapeHtml(tr('notifPageNext')) + '" ' + (notifPage >= totalPages ? 'disabled' : '') + '>&rarr;</button></div>';
  listEl.insertAdjacentElement('afterend', pager);
}

function notifChangePage(delta) {
  notifPage = Math.max(1, notifPage + (Number(delta) || 0));
  loadNotifList();
}

function notifFormatTime(value) {
  if (!value) return '';
  var parsed = new Date(value);
  if (isNaN(parsed.getTime())) return String(value);
  return parsed.toLocaleString();
}

function notifAudienceText(n) {
  var type = n && n.audience_type || '';
  var key = type === 'hub' ? 'notifAudienceHubs' : type === 'hub_tenant' ? 'notifAudienceTenant' : (type === 'all' ? 'notifAudienceAllHubs' : '');
  if (!key) return '';
  var label = tr(key);
  var ids = ((n && n.audience_ids) || []).filter(Boolean);
  if (type !== 'all' && ids.length) label += ': ' + ids.join(', ');
  return label;
}

function notifScheduleMeta(n) {
  var parts = [];
  if (n && n.publish_at) parts.push(tr('notifFormPublishAt') + ': ' + notifFormatTime(n.publish_at));
  if (n && n.expire_at) parts.push(tr('notifFormExpireAt') + ': ' + notifFormatTime(n.expire_at));
  var audience = notifAudienceText(n);
  if (audience) parts.push(audience);
  return parts.join(' \u00b7 ');
}

function notifCardHtml(n) {
  var statusBadge = notifStatusBadge(n.status);
  var catLabel = notifCategoryLabel(n.category);
  var prioLabel = n.priority === 'urgent' ? '<span class="badge danger">' + tr('notifPriorityUrgent') + '</span>' :
    n.priority === 'important' ? '<span class="badge warn">' + tr('notifPriorityImportant') + '</span>' : '';
  var pinnedLabel = n.pinned ? '<span class="badge warn">' + tr('notifBadgePinned') + '</span>' : '';
  var time = n.created_at ? notifFormatTime(n.created_at) : '';
  if (n.publish_at) time += (time ? ' \u00b7 ' : '') + tr('notifFormPublishAt') + ' ' + notifFormatTime(n.publish_at);
  var cascadeCount = (n.cascade_results || []).length;
  var cascadeHint = cascadeCount > 0 ? '<span class="notif-cascade-hint">' + notifHubCountText(cascadeCount) + '</span>' : '';
  var deleteBtn = notifCanDelete(n)
    ? '<button class="notif-action danger" type="button" onclick="event.stopPropagation();notifDelete(' + notifJsArg(n.id) + ')">' + escapeHtml(tr('notifDelete')) + '</button>'
    : '';
  return '<article class="notif-row" data-status="' + escapeHtml(n.status || 'draft') + '" onclick="renderNotifDetail(' + notifJsArg(n.id) + ')">'
    + '<div class="notif-row-main"><div class="notif-row-badges">' + catLabel + statusBadge + pinnedLabel + prioLabel + '</div>'
    + '<h4 class="notif-row-title"><button type="button" class="notif-row-open" onclick="event.stopPropagation();renderNotifDetail(' + notifJsArg(n.id) + ')">' + escapeHtml(n.title || '') + '</button></h4>'
    + '<div class="notif-row-meta"><span>' + escapeHtml(time) + '</span>' + cascadeHint + '</div></div>'
    + '<div class="notif-row-actions">' + deleteBtn + '<span class="notif-row-arrow" aria-hidden="true">&rsaquo;</span></div></article>';
}

function notifHubCountText(count) {
  var n = Number(count) || 0;
  if (n === 1) return tr('notifHubCountOne');
  return tr('notifHubCount', { count: String(n) });
}

function notifStatusBadge(status) {
  status = status || 'draft';
  var cls = status === 'published' ? 'ok' : status === 'revoked' ? 'danger' : status === 'expired' ? 'warn' : 'info';
  var key = 'notifStatus' + status.charAt(0).toUpperCase() + status.slice(1);
  return '<span class="badge ' + cls + '">' + tr(key) + '</span>';
}

function notifCategoryLabel(cat) {
  var map = { system_announcement: 'notifCategorySystem', feature_update: 'notifCategoryFeature',
    security_alert: 'notifCategorySecurity', maintenance: 'notifCategoryMaintenance', custom: 'notifCategoryCustom' };
  return '<span class="badge info">' + tr(map[cat] || 'notifCategoryCustom') + '</span>';
}

// --- Detail view ---
function notifCascadeCounts(results) {
  var total = 0;
  var success = 0;
  var failed = 0;
  var pending = 0;
  (results || []).forEach(function(r) {
    if (!r) return;
    total += 1;
    var status = r.status || '';
    if (status === 'success') success += 1;
    else if (status === 'failed' || status === 'timeout' || status === 'auth_failed') failed += 1;
    else if (status === 'pending' || status === '') pending += 1;
  });
  return { total: total, success: success, failed: failed, pending: pending };
}

function notifKnownHubName(id) {
  var wanted = String(id || '');
  if (!wanted || !notifHubListCache) return '';
  var hub = notifHubListCache.find(function(item) { return notifHubID(item) === wanted; });
  return hub ? notifHubName(hub) : '';
}

function notifCascadeNeedsHubNames(results) {
  return (results || []).some(function(r) {
    return !!(r && r.hub_id && !r.hub_name && !notifKnownHubName(r.hub_id));
  });
}

// Names arrive with the hub list, which the detail request does not include.
// A missing name forces a refresh so newly registered Hubs do not stay anonymous.
function notifResolveCascadeHubNames() {
  var epoch = notifDetailEpoch;
  notifLoadHubList(true).then(function(list) {
    if (!list || !list.length) return;
    if (epoch !== notifDetailEpoch || notifViewMode !== 'detail') return;
    var live = document.getElementById('notifContent');
    if (!live || !notifLastDetail) return;
    notifPaintDetail(live, notifLastDetail.notification, false);
  });
}

function notifPaintDetail(root, n, resolveHubNames) {
  var statusBadge = notifStatusBadge(n.status);
  var catLabel = notifCategoryLabel(n.category);
  var canRevoke = n.status === 'published';
  var revokeBtn = canRevoke ? '<button type="button" class="notif-action danger" onclick="notifRevoke(' + notifJsArg(n.id) + ')">' + tr('notifRevoke') + '</button>' : '';
  var deleteBtn = notifCanDelete(n) ? '<button type="button" class="notif-action danger" onclick="notifDelete(' + notifJsArg(n.id) + ')">' + tr('notifDelete') + '</button>' : '';
  var counts = notifCascadeCounts(n.cascade_results);
  var pendingNote = counts.pending > 0
    ? '<div class="notif-field-meta notif-pending-note">' + escapeHtml(tr('notifCascadePending')) + ' ' + counts.pending + '</div>'
    : '';
  var statsHtml = '<div class="notif-stat-grid"><div class="notif-stat"><span>' + tr('notifDetailTotal') + '</span><strong>' + counts.total + '</strong></div>'
    + '<div class="notif-stat"><span>' + tr('notifCascadeSuccess') + '</span><strong>' + counts.success + '</strong></div>'
    + '<div class="notif-stat danger"><span>' + tr('notifCascadeFailed') + '</span><strong>' + counts.failed + '</strong></div></div>' + pendingNote;
  var cascadeHtml = notifCascadeTableHtml(n.cascade_results || []);
  var scheduleMeta = notifScheduleMeta(n);
  var contentHtml = '<section class="notif-section"><div class="notif-section-heading"><h4>' + tr('notifFormContent') + '</h4></div><div class="notif-content-preview">' + escapeHtml(n.content || '') + '</div>'
    + (n.pinned ? '<div class="notif-detail-link"><span>' + escapeHtml(notifScheduleSummary(n)) + '</span></div>' : '')
    + (n.link_url ? '<div class="notif-detail-link"><span>' + escapeHtml(tr('notifFormButtonText')) + ': ' + escapeHtml(n.button_text || '') + '</span>' + notifLinkValueHTML(n.link_url) + '</div>' : '')
    + '</section>';
  root.innerHTML = '<div class="notif-detail">'
    + '<div class="notif-editor-header"><div><span class="notif-eyebrow">HubCenter</span><h3>' + tr('notifTitle') + '</h3></div>'
    + '<button type="button" class="notif-back-button" onclick="renderNotifList()">' + tr('notifDetailBack') + '</button></div>'
    + '<section class="notif-section notif-detail-summary"><div class="notif-row-badges">' + catLabel + ' ' + statusBadge + (n.pinned ? '<span class="badge warn">' + tr('notifBadgePinned') + '</span>' : '') + '</div>'
    + '<h2 class="notif-detail-title">' + escapeHtml(n.title || '') + '</h2>'
    + (scheduleMeta ? '<div class="notif-detail-meta">' + escapeHtml(scheduleMeta) + '</div>' : '') + '</section>'
    + '<div class="notif-detail-layout">' + contentHtml + '<section class="notif-section"><div class="notif-section-heading"><h4>' + tr('notifDetailStats') + '</h4></div>' + statsHtml + '</section></div>'
    + cascadeHtml
    + ((revokeBtn || deleteBtn) ? '<div class="notif-detail-actions">' + revokeBtn + deleteBtn + '</div>' : '') + '</div>';
  if (resolveHubNames !== false && notifCascadeNeedsHubNames(n.cascade_results)) notifResolveCascadeHubNames();
}

function renderNotifDetail(id, opts) {
  var epoch = ++notifDetailEpoch;
  notifListEpoch += 1;
  notifCreateEpoch += 1;
  notifViewMode = 'detail';
  notifCurrentId = id;
  notifPaintLang = window.currentLang || '';
  var root = document.getElementById('notifContent');
  if (!root) return Promise.resolve();
  if (opts && opts.relabel && notifLastDetail && String(notifLastDetail.id) === String(id)) {
    notifPaintDetail(root, notifLastDetail.notification);
    return Promise.resolve();
  }
  root.innerHTML = '<div class="hint">' + tr('notifLoading') + '</div>';
  return notifApiGet('/api/v1/admin/notifications/' + encodeURIComponent(id)).then(function(data) {
    if (epoch !== notifDetailEpoch) return;
    var live = document.getElementById('notifContent');
    if (!live || notifViewMode !== 'detail') return;
    var n = notifUnwrapDetail(data);
    notifLastDetail = { id: id, notification: n };
    notifPaintDetail(live, n);
  }).catch(function(err) {
    if (epoch !== notifDetailEpoch) return;
    var live = document.getElementById('notifContent');
    if (!live || notifViewMode !== 'detail') return;
    live.innerHTML = '<div class="hint danger">' + tr('notifLoadFailed', { error: escapeHtml(err.message) }) + '</div>'
      + '<button type="button" class="btn-ghost" onclick="renderNotifList()">' + tr('notifDetailBack') + '</button>';
  });
}

function notifCascadeStatusLabel(status) {
  var map = {
    success: 'notifCascadeSuccess',
    failed: 'notifCascadeFailed',
    pending: 'notifCascadePending',
    timeout: 'notifCascadeTimeout',
    auth_failed: 'notifCascadeAuthFailed'
  };
  if (map[status]) return tr(map[status]);
  return status ? String(status) : tr('notifCascadePending');
}

function notifCascadeTableHtml(results) {
  if (!results || results.length === 0) return '';
  var rows = results.map(function(r) {
    if (!r) return '';
    var status = r.status || '';
    var statusCls = status === 'success' ? 'ok' : (status === 'failed' || status === 'timeout' || status === 'auth_failed') ? 'danger' : 'warn';
    var time = r.pushed_at ? new Date(r.pushed_at).toLocaleString() : '-';
    var hubLabel = r.hub_name || notifKnownHubName(r.hub_id) || r.hub_id || '-';
    var errHtml = r.error_message ? '<div class="item-meta">' + escapeHtml(r.error_message) + '</div>' : '';
    return '<tr><td>' + escapeHtml(hubLabel) + '</td><td>' + escapeHtml(time) + '</td><td><span class="badge ' + statusCls + '">' + escapeHtml(notifCascadeStatusLabel(status)) + '</span>' + errHtml + '</td></tr>';
  }).join('');
  return '<section class="notif-section notif-cascade-section"><div class="notif-section-heading"><h4>' + tr('notifCascadeTitle') + '</h4></div>'
    + '<div class="notif-table-wrap"><table class="notif-cascade-table"><thead><tr><th>' + tr('notifCascadeHub') + '</th><th>' + tr('notifCascadeTime') + '</th><th>' + tr('notifCascadeStatus') + '</th></tr></thead>'
    + '<tbody>' + rows + '</tbody></table></div></section>';
}

function notifDefaultSourceLang() {
  var lang = (typeof currentLang === 'string') ? currentLang : 'en';
  if (lang === 'zh') return 'zh-Hans';
  if (lang === 'mn') return 'mn';
  return 'en';
}

// Empty pinned buttons are stored as the source language's own label.
// The placeholder has to show that label, not the console language.
function notifDefaultButtonText(lang) {
  switch (lang) {
    case 'zh-Hant': return '\u67e5\u770b\u8a73\u60c5';
    case 'en': return 'View details';
    case 'mn': return '\u0414\u044d\u043b\u0433\u044d\u0440\u044d\u043d\u0433\u04af\u0439 \u0445\u0430\u0440\u0430\u0445';
    default: return '\u67e5\u770b\u8be6\u60c5';
  }
}

function notifSyncButtonPlaceholder() {
  var input = document.getElementById('notifButtonTextInput');
  if (!input) return;
  var sel = document.getElementById('notifSourceLang');
  var lang = (sel && sel.value) || notifDefaultSourceLang();
  input.placeholder = notifDefaultButtonText(lang);
}

function notifSetSubmitLocked(locked) {
  ['notifSubmitDraft', 'notifSubmitPublish'].forEach(function(id) {
    var el = document.getElementById(id);
    if (el) el.disabled = locked;
  });
}

function notifMarkCreateEdited() {
  notifCreateRevision += 1;
}

var notifLangChoices = [
  ['zh-Hans', 'notifLangZhHans'],
  ['zh-Hant', 'notifLangZhHant'],
  ['en', 'notifLangEn'],
  ['mn', 'notifLangMn']
];

function notifSourceLangOptions() {
  var selected = notifDefaultSourceLang();
  return notifLangChoices.map(function(opt) {
    return '<option value="' + opt[0] + '"' + (opt[0] === selected ? ' selected' : '') + '>' + escapeHtml(tr(opt[1])) + '</option>';
  }).join('');
}

function notifTargetLangChecks() {
  return notifLangChoices.map(function(opt) {
    return '<label class="notif-language-option"><input type="checkbox" class="notif-target-lang auto-check" value="' + opt[0] + '" checked> <span>' + escapeHtml(tr(opt[1])) + '</span></label>';
  }).join('');
}

function notifSelectedTargetLangs() {
  var langs = [];
  document.querySelectorAll('.notif-target-lang:checked').forEach(function(el) { langs.push(el.value); });
  return langs;
}

function notifReadCreateDraft() {
  if (!document.getElementById('notifTitleInput')) return null;
  function val(id) {
    var el = document.getElementById(id);
    return el ? el.value : '';
  }
  function on(id) {
    var el = document.getElementById(id);
    return !!(el && el.checked);
  }
  var hubs = [];
  document.querySelectorAll('#notifHubCheckboxes input[type="checkbox"]:checked').forEach(function(box) {
    hubs.push(box.value);
  });
  var langs = [];
  document.querySelectorAll('.notif-target-lang').forEach(function(el) {
    langs.push({ value: el.value, checked: !!el.checked });
  });
  return {
    title: val('notifTitleInput'),
    content: val('notifContentInput'),
    sourceLang: val('notifSourceLang'),
    category: val('notifCategorySelect'),
    priority: val('notifPrioritySelect'),
    publish: val('notifPublishSelect'),
    publishAt: val('notifPublishAtInput'),
    expireAt: val('notifExpireAtInput'),
    audience: val('notifAudienceSelect'),
    tenantHub: val('notifTenantHubSelect'),
    tenant: val('notifTenantSelect'),
    imPush: on('notifImPush'),
    pinned: on('notifPinned'),
    pinnedForever: on('notifPinnedForever'),
    repeat: val('notifRepeatSelect') || 'once',
    cycle: val('notifCycleSelect') || '',
    limit: val('notifLimitInput') || '3',
    link: val('notifLinkUrlInput'),
    customLink: notifRememberedCustomLink(document.getElementById('notifLinkUrlInput')),
    button: val('notifButtonTextInput'),
    hubs: hubs,
    langs: langs,
    targets: notifTenantTargets.slice()
  };
}

function notifSetField(id, value) {
  var el = document.getElementById(id);
  if (el && value != null) el.value = value;
}

// Ids match corelib/guinav. Picking one stores maclaw://nav/<id>.
var GUI_NAV_FEATURES = [
  { id: 'workbench', key: 'notifNavWorkbench' },
  { id: 'tasks', key: 'notifNavTasks' },
  { id: 'create-task', key: 'notifNavCreateTask' },
  { id: 'apps', key: 'notifNavApps' },
  { id: 'experts', key: 'notifNavExperts', group: 'notifNavGroupFeatures' },
  { id: 'workflows', key: 'notifNavWorkflows', group: 'notifNavGroupFeatures' },
  { id: 'tools', key: 'notifNavTools', group: 'notifNavGroupFeatures' },
  { id: 'employees', key: 'notifNavEmployees' },
  { id: 'skills', key: 'notifNavSkills', group: 'notifNavGroupExtensions' },
  { id: 'mcp', key: 'notifNavMcp', group: 'notifNavGroupExtensions' },
  { id: 'plugins', key: 'notifNavPlugins', group: 'notifNavGroupExtensions' },
  { id: 'files', key: 'notifNavFiles', group: 'notifNavGroupLibrary' },
  { id: 'knowledge', key: 'notifNavKnowledge', group: 'notifNavGroupLibrary' },
  { id: 'companion', key: 'notifNavCompanion', group: 'notifNavGroupLibrary' },
  { id: 'latex-templates', key: 'notifNavLatex', group: 'notifNavGroupLibrary' },
  { id: 'im', key: 'notifNavIm', group: 'notifNavGroupConnect' },
  { id: 'email', key: 'notifNavEmail', group: 'notifNavGroupConnect' },
  { id: 'github', key: 'notifNavGithub', group: 'notifNavGroupConnect' },
  { id: 'hardware', key: 'notifNavHardware', group: 'notifNavGroupConnect' },
  { id: 'settings', key: 'notifNavSettings' },
  { id: 'settings-general', key: 'notifNavSettingsGeneral', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-proxy', key: 'notifNavSettingsProxy', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-ui', key: 'notifNavSettingsUi', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-pet', key: 'notifNavSettingsPet', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-pet-store', key: 'notifNavSettingsPetStore', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-programming', key: 'notifNavSettingsProgramming', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-latex', key: 'notifNavSettingsLatex', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-ppt-styles', key: 'notifNavSettingsPpt', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-pdf-styles', key: 'notifNavSettingsPdf', group: 'notifNavGroupSettingsEssentials' },
  { id: 'settings-search', key: 'notifNavSettingsSearch', group: 'notifNavGroupSettingsAi' },
  { id: 'settings-llm', key: 'notifNavSettingsLlm', group: 'notifNavGroupSettingsAi' },
  { id: 'settings-llm-providers', key: 'notifNavSettingsLlmProviders', group: 'notifNavGroupSettingsAi' },
  { id: 'settings-llm-cache', key: 'notifNavSettingsLlmCache', group: 'notifNavGroupSettingsAi' },
  { id: 'settings-embedding', key: 'notifNavSettingsEmbedding', group: 'notifNavGroupSettingsAi' },
  { id: 'settings-memory', key: 'notifNavSettingsMemory', group: 'notifNavGroupSettingsData' },
  { id: 'settings-bot-catalog', key: 'notifNavSettingsBotCatalog', group: 'notifNavGroupSettingsData' },
  { id: 'settings-agent-group', key: 'notifNavSettingsAgentGroup', group: 'notifNavGroupSettingsData' },
  { id: 'settings-shared-pages', key: 'notifNavSettingsSharedPages', group: 'notifNavGroupSettingsData' },
  { id: 'settings-knowledge', key: 'notifNavSettingsKnowledge', group: 'notifNavGroupSettingsData' },
  { id: 'settings-mis', key: 'notifNavSettingsMis', group: 'notifNavGroupSettingsData' },
  { id: 'settings-migration', key: 'notifNavSettingsMigration', group: 'notifNavGroupSettingsData' },
  { id: 'settings-employees', key: 'notifNavSettingsEmployees', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-im', key: 'notifNavSettingsIm', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-email', key: 'notifNavSettingsEmail', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-github', key: 'notifNavSettingsGithub', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-cloud-agent', key: 'notifNavSettingsCloudAgent', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-hardware', key: 'notifNavSettingsHardware', group: 'notifNavGroupSettingsIntegration' },
  { id: 'settings-redeem', key: 'notifNavSettingsRedeem', group: 'notifNavGroupSettingsSystem' },
  { id: 'settings-token-bank', key: 'notifNavSettingsTokenBank', group: 'notifNavGroupSettingsSystem' },
  { id: 'settings-security', key: 'notifNavSettingsSecurity', group: 'notifNavGroupSettingsSystem' },
  { id: 'settings-system', key: 'notifNavSettingsSystem', group: 'notifNavGroupSettingsSystem' },
  { id: 'settings-assets', key: 'notifNavSettingsAssets', group: 'notifNavGroupSettingsSystem' },
  { id: 'checkin', key: 'notifNavCheckin' },
  { id: 'bots', key: 'notifNavBots' },
  { id: 'about', key: 'notifNavAbout' },
  { id: 'online-update', key: 'notifNavOnlineUpdate' }
];

function notifGuiNavURL(id) {
  if (!id || id === 'create-task') return '';
  return 'maclaw://nav/' + id;
}

function notifGuiNavID(url) {
  var original = String(url || '').trim();
  if (typeof notifParseCreateTaskLink === 'function' && typeof notifFormatCreateTaskLink === 'function') {
    var task = notifParseCreateTaskLink(original);
    if (task && notifFormatCreateTaskLink(task)) return 'create-task';
  }
  if (original.toLowerCase().indexOf('maclaw://nav/create-task') === 0) return '';
  var raw = original.toLowerCase();
  var prefix = 'maclaw://nav/';
  if (raw.indexOf(prefix) !== 0) return '';
  var id = raw.slice(prefix.length).replace(/\/+$/, '');
  if (!id || id.indexOf('/') >= 0 || id.indexOf('?') >= 0 || id.indexOf('#') >= 0) return '';
  for (var i = 0; i < GUI_NAV_FEATURES.length; i++) {
    if (GUI_NAV_FEATURES[i].id === id) return id;
  }
  return '';
}

function notifGuiNavLabel(id) {
  for (var i = 0; i < GUI_NAV_FEATURES.length; i++) {
    if (GUI_NAV_FEATURES[i].id === id) return tr(GUI_NAV_FEATURES[i].key);
  }
  return id;
}

function notifGuiNavOptions() {
  var html = '<option value="">' + escapeHtml(tr('notifFormGuiNavCustom')) + '</option>';
  var open = '';
  GUI_NAV_FEATURES.forEach(function(item) {
    var group = item.group || '';
    if (group !== open) {
      if (open) html += '</optgroup>';
      if (group) html += '<optgroup label="' + escapeHtml(tr(group)) + '">';
      open = group;
    }
    html += '<option value="' + item.id + '">' + escapeHtml(tr(item.key)) + '</option>';
  });
  if (open) html += '</optgroup>';
  return html;
}

function notifHttpURL(url) {
  if (!/^https?:\/\//i.test(url) || /[\s\\\u0000-\u001f]/.test(url)) return false;
  try {
    var parsed = new URL(url);
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.hostname;
  } catch (e) {
    return false;
  }
}

function notifLinkValueHTML(url) {
  var id = notifGuiNavID(url);
  if (id) return escapeHtml(notifGuiNavLabel(id));
  if (!notifHttpURL(url)) return escapeHtml(url);
  return '<a href="' + escapeHtml(url) + '" target="_blank" rel="noopener noreferrer">' + escapeHtml(url) + '</a>';
}

function notifLinkAllowed(url) {
  return notifHttpURL(url) || !!notifGuiNavID(url);
}

// The custom https URL lives on the input while a feature is selected.
// Language changes rebuild the form, so the draft has to carry it too.
function notifRememberedCustomLink(input) {
  if (!input) return '';
  var visible = String(input.value || '');
  if (!notifGuiNavID(visible)) return visible;
  var saved = input.dataset && input.dataset.customLink ? String(input.dataset.customLink) : '';
  return notifGuiNavID(saved) ? '' : saved;
}

function notifScheduleFields(repeatId, cycleId, limitId) {
  return '<div class="notif-field"><label for="' + repeatId + '">' + escapeHtml(tr('notifFormRepeat')) + '</label><select id="' + repeatId + '" onchange="notifScheduleRepeatChanged()">'
    + '<option value="once">' + escapeHtml(tr('notifFormRepeatOnce')) + '</option>'
    + '<option value="many">' + escapeHtml(tr('notifFormRepeatMany')) + '</option></select></div>'
    + '<div class="notif-field" id="' + limitId + 'Row" style="display:none"><label for="' + limitId + '">' + escapeHtml(tr('notifFormLimit')) + '</label>'
    + '<input id="' + limitId + '" type="number" min="1" max="999" step="1" value="3"></div>'
    + '<div class="notif-field"><label for="' + cycleId + '">' + escapeHtml(tr('notifFormCycle')) + '</label><select id="' + cycleId + '" onchange="notifScheduleRepeatChanged()">'
    + '<option value="always" hidden>' + escapeHtml(tr('notifFormCycleAlways')) + '</option>'
    + '<option value="">' + escapeHtml(tr('notifFormCycleNone')) + '</option>'
    + '<option value="day">' + escapeHtml(tr('notifFormCycleDay')) + '</option>'
    + '<option value="week">' + escapeHtml(tr('notifFormCycleWeek')) + '</option>'
    + '<option value="month">' + escapeHtml(tr('notifFormCycleMonth')) + '</option>'
    + '<option value="year">' + escapeHtml(tr('notifFormCycleYear')) + '</option></select>'
    + '<div class="notif-field-meta">' + escapeHtml(tr('notifFormScheduleHint')) + '</div></div>';
}

function notifScheduleLimit(data) {
  if (!data || data.display_limit == null || data.display_limit === '') return 0;
  var limit = Math.floor(Number(data.display_limit));
  return isFinite(limit) ? limit : 0;
}

function notifScheduleSummary(data) {
  var many = !(data && data.display_repeat === 'once');
  var repeat = many ? tr('notifFormRepeatMany') : tr('notifFormRepeatOnce');
  var limit = notifScheduleLimit(data);
  if (many && limit < 1) {
    return tr('notifFormRepeat') + ': ' + repeat + ' / ' + tr('notifFormCycle') + ': ' + tr('notifFormCycleAlways');
  }
  var cycles = { day: 'notifFormCycleDay', week: 'notifFormCycleWeek', month: 'notifFormCycleMonth', year: 'notifFormCycleYear' };
  var cycle = tr(cycles[data && data.display_cycle] || 'notifFormCycleNone');
  var text = tr('notifFormRepeat') + ': ' + repeat + ' / ' + tr('notifFormCycle') + ': ' + cycle;
  if (many && limit >= 1) text += ' / ' + tr('notifFormLimit') + ': ' + String(limit);
  return text;
}

function notifScheduleRepeatChanged() {
  var repeat = document.getElementById('notifRepeatSelect');
  var cycle = document.getElementById('notifCycleSelect');
  var row = document.getElementById('notifLimitInputRow');
  var many = !!(repeat && repeat.value === 'many');
  var alwaysOpt = cycle && cycle.querySelector('option[value="always"]');
  if (alwaysOpt) {
    alwaysOpt.hidden = !many;
    alwaysOpt.disabled = !many;
  }
  if (!many && cycle && cycle.value === 'always') cycle.value = '';
  var always = many && cycle && cycle.value === 'always';
  if (row) row.style.display = many && !always ? '' : 'none';
}

// Link and button belong to the pin card. A hidden leftover must not be
// validated or stored after the pin box is closed.
function notifBannerFields(pinned, linkUrl, buttonText) {
  if (!pinned) return { link_url: '', button_text: '' };
  return { link_url: linkUrl || '', button_text: buttonText || '' };
}

function notifGuiNavChanged() {
  var sel = document.getElementById('notifGuiNavSelect');
  var input = document.getElementById('notifLinkUrlInput');
  if (!sel || !input) return;
  if (sel.value === 'create-task' && typeof notifHandleGuiNavChange !== 'function') return;
  if (typeof notifHandleGuiNavChange === 'function') {
    notifHandleGuiNavChange(sel, input, notifGuiNavID);
    return;
  }
  var id = sel.value;
  if (id) {
    if (!notifGuiNavID(input.value)) input.dataset.customLink = input.value;
    input.value = notifGuiNavURL(id);
    input.readOnly = true;
    return;
  }
  input.readOnly = false;
  if (notifGuiNavID(input.value)) {
    var saved = input.dataset.customLink || '';
    input.value = notifGuiNavID(saved) ? '' : saved;
  }
}

function notifGuiNavSyncFromLink() {
  var sel = document.getElementById('notifGuiNavSelect');
  var input = document.getElementById('notifLinkUrlInput');
  if (!sel || !input) return;
  if (typeof notifSyncGuiNavFromLink === 'function') {
    notifSyncGuiNavFromLink(sel, input, notifGuiNavID);
    return;
  }
  var id = notifGuiNavID(input.value);
  if (id === 'create-task') return;
  if (sel.value !== id) sel.value = id;
  var lock = !!id;
  if (input.readOnly !== lock) input.readOnly = lock;
  if (!id) return;
  var canonical = notifGuiNavURL(id);
  if (canonical && input.value !== canonical) input.value = canonical;
}

function notifApplyCreateDraft(draft) {
  if (!draft) return;
  notifSetField('notifTitleInput', draft.title);
  notifSetField('notifContentInput', draft.content);
  notifSetField('notifSourceLang', draft.sourceLang);
  notifSetField('notifCategorySelect', draft.category);
  notifSetField('notifPrioritySelect', draft.priority);
  notifSetField('notifPublishSelect', draft.publish);
  notifSetField('notifPublishAtInput', draft.publishAt);
  notifSetField('notifExpireAtInput', draft.expireAt);
  notifSetField('notifAudienceSelect', draft.audience);
  notifSetField('notifLinkUrlInput', draft.link);
  notifSetField('notifButtonTextInput', draft.button);
  var im = document.getElementById('notifImPush');
  if (im) im.checked = !!draft.imPush;
  var pinned = document.getElementById('notifPinned');
  if (pinned) pinned.checked = !!draft.pinned;
  var forever = document.getElementById('notifPinnedForever');
  if (forever) forever.checked = !!draft.pinnedForever;
  notifSetField('notifRepeatSelect', draft.repeat || 'once');
  notifSetField('notifCycleSelect', draft.cycle || '');
  notifSetField('notifLimitInput', draft.limit != null && String(draft.limit) !== '' ? String(draft.limit) : '3');
  if (draft.langs) {
    var wanted = {};
    draft.langs.forEach(function(item) { wanted[item.value] = !!item.checked; });
    document.querySelectorAll('.notif-target-lang').forEach(function(el) {
      if (Object.prototype.hasOwnProperty.call(wanted, el.value)) el.checked = wanted[el.value];
    });
  }
  notifToggleSchedule();
  notifToggleAudience();
  notifTogglePinned();
  notifTogglePriorityIM();
  notifScheduleRepeatChanged();
  notifSyncButtonPlaceholder();
  notifGuiNavSyncFromLink();
  var linkEl = document.getElementById('notifLinkUrlInput');
  if (linkEl) linkEl.dataset.customLink = draft.customLink || '';
}

// --- Create view ---
function renderNotifCreate(draft, opts) {
  var epoch = ++notifCreateEpoch;
  if (!opts || !opts.relabel) {
    notifCreateSession += 1;
    notifCreateRevision += 1;
  }
  notifListEpoch += 1;
  notifDetailEpoch += 1;
  notifViewMode = 'create';
  notifPaintLang = window.currentLang || '';
  var root = document.getElementById('notifContent');
  if (!root) return;
  root.innerHTML = '<div class="notif-editor">'
    + '<div class="notif-editor-header"><div><span class="notif-eyebrow">HubCenter</span><h3>' + tr('notifCreate') + '</h3></div>'
    + '<button type="button" class="notif-back-button" onclick="renderNotifList()">' + tr('notifFormCancel') + '</button></div>'
    + '<div class="notif-editor-layout"><div class="notif-editor-primary">'
    + '<section class="notif-section"><div class="notif-section-heading"><span class="notif-section-number">01</span><h4>' + tr('notifSectionContent') + '</h4></div>'
    + '<div class="notif-field"><label for="notifTitleInput">' + tr('notifFormTitle') + '</label>'
    + '<input id="notifTitleInput" maxlength="100" placeholder="' + escapeHtml(tr('notifFormTitlePlaceholder')) + '"></div>'
    + '<div class="notif-field"><label for="notifContentInput">' + tr('notifFormContent') + '</label>'
    + '<textarea id="notifContentInput" class="notif-content-input" maxlength="2000" rows="10" placeholder="' + escapeHtml(tr('notifFormContentPlaceholder')) + '"></textarea></div></section>'
    + '<section class="notif-section"><div class="notif-section-heading"><span class="notif-section-number">02</span><h4>' + tr('notifSectionLanguage') + '</h4></div>'
    + '<div class="notif-localization-grid"><div class="notif-field"><label for="notifSourceLang">' + tr('notifFormSourceLang') + '</label>'
    + '<select id="notifSourceLang" onchange="notifSyncButtonPlaceholder()">' + notifSourceLangOptions() + '</select></div>'
    + '<div class="notif-field"><span class="notif-field-label">' + tr('notifFormTranslateTargets') + '</span>'
    + '<div class="notif-language-options" role="group" aria-label="' + escapeHtml(tr('notifFormTranslateTargets')) + '">' + notifTargetLangChecks() + '</div></div></div>'
    + '<div class="notif-field-meta notif-translate-hint">' + tr('notifFormTranslateHint') + '</div></section>'
    + '</div><aside class="notif-editor-secondary">'
    + '<section class="notif-section"><div class="notif-section-heading"><span class="notif-section-number">03</span><h4>' + tr('notifSectionDelivery') + '</h4></div>'
    + '<div class="notif-field"><label for="notifCategorySelect">' + tr('notifFormCategory') + '</label><select id="notifCategorySelect">'
    + '<option value="system_announcement">' + tr('notifCategorySystem') + '</option><option value="feature_update">' + tr('notifCategoryFeature') + '</option>'
    + '<option value="security_alert">' + tr('notifCategorySecurity') + '</option><option value="maintenance">' + tr('notifCategoryMaintenance') + '</option>'
    + '<option value="custom">' + tr('notifCategoryCustom') + '</option></select></div>'
    + '<div class="notif-field"><label for="notifPrioritySelect">' + tr('notifFormPriority') + '</label><select id="notifPrioritySelect">'
    + '<option value="normal">' + tr('notifPriorityNormal') + '</option><option value="important">' + tr('notifPriorityImportant') + '</option>'
    + '<option value="urgent">' + tr('notifPriorityUrgent') + '</option></select></div>'
    + '<div id="notifImPushRow" class="notif-switch-row hidden"><input type="checkbox" id="notifImPush" class="auto-check"><label for="notifImPush">' + tr('notifFormImPush') + '</label></div>'
    + '<div class="notif-field"><label for="notifPublishSelect">' + tr('notifFormPublishAt') + '</label><select id="notifPublishSelect" onchange="notifToggleSchedule()">'
    + '<option value="now">' + tr('notifFormImmediate') + '</option><option value="scheduled">' + tr('notifFormScheduled') + '</option></select></div>'
    + '<div id="notifScheduleRow" class="notif-field hidden"><label for="notifPublishAtInput">' + tr('notifFormPublishAt') + '</label><input id="notifPublishAtInput" type="datetime-local"></div>'
    + '<div class="notif-field"><label for="notifExpireAtInput">' + tr('notifFormExpireAt') + '</label><input id="notifExpireAtInput" type="datetime-local"></div></section>'
    + '<section class="notif-section"><div class="notif-section-heading"><span class="notif-section-number">04</span><h4>' + tr('notifFormAudience') + '</h4></div>'
    + '<div class="notif-field"><label for="notifAudienceSelect">' + tr('notifFormAudience') + '</label><select id="notifAudienceSelect" onchange="notifToggleAudience()">'
    + '<option value="all">' + tr('notifAudienceAllHubs') + '</option><option value="hub">' + tr('notifAudienceHubs') + '</option>'
    + '<option value="hub_tenant">' + tr('notifAudienceTenant') + '</option></select></div>'
    + '<div id="notifAudienceHubsRow" class="notif-field hidden"><span class="notif-field-label">' + tr('notifFormSelectHubs') + '</span><div id="notifHubCheckboxes" class="notif-hub-checkboxes"></div></div>'
    + '<div id="notifAudienceTenantRow" class="notif-field hidden"><span class="notif-field-label">' + tr('notifFormSelectTenant') + '</span><div class="notif-tenant-picker">'
    + '<div><label for="notifTenantHubSelect">' + tr('notifFormHub') + '</label><select id="notifTenantHubSelect" onchange="notifSyncTenantSelect()"></select></div>'
    + '<div><label for="notifTenantSelect">' + tr('notifFormTenant') + '</label><select id="notifTenantSelect"></select></div>'
    + '<div class="notif-tenant-add"><button class="notif-action" type="button" onclick="notifAddTenantTarget()">' + tr('notifFormAddTenant') + '</button></div></div>'
    + '<span class="notif-field-label notif-targets-label">' + tr('notifFormSelectedTenants') + '</span><div id="notifTenantTargets" class="notif-tenant-targets"></div></div></section>'
    + '<section class="notif-section"><div class="notif-section-heading"><span class="notif-section-number">05</span><h4>' + tr('notifSectionDisplay') + '</h4></div>'
    + '<label class="notif-switch-row"><input type="checkbox" id="notifPinned" class="auto-check" onchange="notifTogglePinned()"><span>' + tr('notifFormPinned') + '</span></label>'
    + '<div id="notifPinnedExtras" class="notif-pinned-extras hidden">'
    + '<label class="notif-switch-row"><input type="checkbox" id="notifPinnedForever" class="auto-check"><span>' + tr('notifFormPinnedForever') + '</span></label>'
    + notifScheduleFields('notifRepeatSelect', 'notifCycleSelect', 'notifLimitInput')
    + '<div class="notif-field"><label for="notifGuiNavSelect">' + tr('notifFormGuiNav') + '</label><div style="display:flex;gap:8px;align-items:center"><select id="notifGuiNavSelect" style="flex:1;min-width:0" onchange="notifGuiNavChanged()">' + notifGuiNavOptions() + '</select><button type="button" id="notifTaskWizardEdit" style="display:none;white-space:nowrap" onclick="notifEditCreateTaskLink()">' + escapeHtml(tr('notifTaskWizardEdit')) + '</button></div></div>'
    + '<div class="notif-field"><label for="notifLinkUrlInput">' + tr('notifFormLink') + '</label><input id="notifLinkUrlInput" maxlength="500" placeholder="' + escapeHtml(tr('notifFormLinkPlaceholder')) + '" oninput="notifGuiNavSyncFromLink()"></div>'
    + '<div class="notif-field"><label for="notifButtonTextInput">' + tr('notifFormButtonText') + '</label><input id="notifButtonTextInput" maxlength="20" placeholder="' + escapeHtml(notifDefaultButtonText(notifDefaultSourceLang())) + '"></div></div></section>'
    + '</aside></div>'
    + '<div class="notif-form-actions"><span class="notif-form-note">' + tr('notifDesc') + '</span><div>'
    + '<button id="notifSubmitDraft" class="notif-action" type="button" onclick="notifSubmit(\'draft\')">' + tr('notifFormSaveDraft') + '</button>'
    + '<button id="notifSubmitPublish" class="notif-action primary" type="button" onclick="notifSubmit(\'published\')">' + tr('notifFormPublishNow') + '</button>'
    + '</div></div></div>';
  notifTenantTargets = draft && draft.targets ? draft.targets.slice() : [];
  notifApplyCreateDraft(draft);
  notifScheduleRepeatChanged();
  var editor = root.querySelector('.notif-editor');
  if (editor) {
    editor.addEventListener('input', notifMarkCreateEdited);
    editor.addEventListener('change', notifMarkCreateEdited);
  }
  notifSetSubmitLocked(notifSubmitting);
  notifLoadHubCheckboxes(draft && draft.hubs, epoch, true);
  notifLoadTenantSelector(draft, epoch, true);
  var prioritySelect = document.getElementById('notifPrioritySelect');
  if (prioritySelect) prioritySelect.addEventListener('change', notifTogglePriorityIM);
}

function notifToggleSchedule() {
  var sel = document.getElementById('notifPublishSelect');
  var row = document.getElementById('notifScheduleRow');
  var scheduled = !!(sel && sel.value === 'scheduled');
  if (row) row.classList.toggle('hidden', !scheduled);
  var btn = document.getElementById('notifSubmitPublish');
  if (btn) btn.textContent = tr(scheduled ? 'notifFormPublishScheduled' : 'notifFormPublishNow');
}

function notifToggleAudience() {
  var sel = document.getElementById('notifAudienceSelect');
  var hubsRow = document.getElementById('notifAudienceHubsRow');
  var tenantRow = document.getElementById('notifAudienceTenantRow');
  if (hubsRow) hubsRow.classList.toggle('hidden', sel.value !== 'hub');
  if (tenantRow) tenantRow.classList.toggle('hidden', sel.value !== 'hub_tenant');
}

function notifTogglePriorityIM() {
  var sel = document.getElementById('notifPrioritySelect');
  var row = document.getElementById('notifImPushRow');
  if (row) row.classList.toggle('hidden', !sel || sel.value !== 'urgent');
}

function notifTogglePinned() {
  var pinned = document.getElementById('notifPinned');
  var extras = document.getElementById('notifPinnedExtras');
  if (pinned && extras) extras.classList.toggle('hidden', !pinned.checked);
}

function notifLoadHubCheckboxes(selected, epoch, force) {
  notifLoadHubList(force).then(function(hubs) {
    if (epoch != null && epoch !== notifCreateEpoch) return;
    var container = document.getElementById('notifHubCheckboxes');
    if (!container) return;
    if (hubs.length === 0) { container.innerHTML = '<div class="hint">' + tr('notifFormNoHubs') + '</div>'; return; }
    container.innerHTML = hubs.map(function(h) {
      var name = h.name || h.hub_name || h.id || h.hub_id || 'Hub';
      var id = h.id || h.hub_id || '';
      return '<label class="notif-hub-check"><input type="checkbox" value="' + escapeHtml(id) + '"> ' + escapeHtml(name) + '</label>';
    }).join('');
    if (selected && selected.length) {
      container.querySelectorAll('input[type="checkbox"]').forEach(function(box) {
        box.checked = selected.indexOf(box.value) >= 0;
      });
    }
  });
}

function notifLoadTenantSelector(draft, epoch, force) {
  notifLoadHubList(force).then(function(hubs) {
    if (epoch != null && epoch !== notifCreateEpoch) return;
    var hubSelect = document.getElementById('notifTenantHubSelect');
    if (!hubSelect) return;
    if (!hubs.length) {
      hubSelect.innerHTML = '<option value="">' + escapeHtml(tr('notifFormNoHubs')) + '</option>';
      hubSelect.disabled = true;
      notifSyncTenantSelect();
      notifRenderTenantTargets();
      return;
    }
    hubSelect.disabled = false;
    hubSelect.innerHTML = hubs.map(function(h) {
      var id = notifHubID(h);
      return '<option value="' + escapeHtml(id) + '">' + escapeHtml(notifHubName(h) + ' (' + id + ')') + '</option>';
    }).join('');
    if (draft && draft.tenantHub) hubSelect.value = draft.tenantHub;
    notifSyncTenantSelect();
    if (draft && draft.tenant) notifSetField('notifTenantSelect', draft.tenant);
    notifRenderTenantTargets();
  });
}

function notifSyncTenantSelect() {
  var hubSelect = document.getElementById('notifTenantHubSelect');
  var tenantSelect = document.getElementById('notifTenantSelect');
  if (!tenantSelect) return;
  var hubID = String(hubSelect && hubSelect.value || '');
  var hub = (notifHubListCache || []).find(function(h) { return notifHubID(h) === hubID; });
  var tenants = notifTenantsForHub(hub);
  if (!hubID || !tenants.length) {
    tenantSelect.innerHTML = '<option value="">' + escapeHtml(tr('notifFormNoTenants')) + '</option>';
    tenantSelect.disabled = true;
    return;
  }
  tenantSelect.disabled = false;
  tenantSelect.innerHTML = tenants.map(function(t) {
    var id = notifTenantID(t);
    return '<option value="' + escapeHtml(id) + '">' + escapeHtml(notifTenantName(t) + ' (' + id + ')') + '</option>';
  }).join('');
}

function notifAddTenantTarget() {
  var hubID = String((document.getElementById('notifTenantHubSelect') || {}).value || '');
  var tenantID = String((document.getElementById('notifTenantSelect') || {}).value || '');
  if (!hubID || !tenantID) { notifToast(tr('notifValidationAudience'), 'warn'); return; }
  var value = hubID + ':' + tenantID;
  if (notifTenantTargets.some(function(t) { return t.value === value; })) {
    notifToast(tr('notifFormTenantAlreadyAdded'), 'warn');
    return;
  }
  var hub = (notifHubListCache || []).find(function(h) { return notifHubID(h) === hubID; });
  var tenant = notifTenantsForHub(hub).find(function(t) { return notifTenantID(t) === tenantID; });
  notifTenantTargets.push({ value: value, hub_id: hubID, tenant_id: tenantID, label: notifHubName(hub) + ' / ' + notifTenantName(tenant) });
  notifRenderTenantTargets();
}

function notifRemoveTenantTarget(value) {
  notifTenantTargets = notifTenantTargets.filter(function(t) { return t.value !== value; });
  notifRenderTenantTargets();
}

function notifRenderTenantTargets() {
  var root = document.getElementById('notifTenantTargets');
  if (!root) return;
  if (!notifTenantTargets.length) {
    root.innerHTML = '<div class="hint">' + escapeHtml(tr('notifValidationAudience')) + '</div>';
    return;
  }
  root.innerHTML = notifTenantTargets.map(function(t) {
    return '<span class="notif-tenant-chip"><span>' + escapeHtml(t.label) + '</span><small class="mono">' + escapeHtml(t.value) + '</small><button type="button" class="btn-ghost tiny-btn" onclick="notifRemoveTenantTarget(' + notifJsArg(t.value) + ')">' + escapeHtml(tr('notifFormRemoveTenant')) + '</button></span>';
  }).join('');
}

function notifParseLocalDate(value) {
  var raw = String(value || '').trim();
  if (!raw) return null;
  var parsed = new Date(raw);
  if (isNaN(parsed.getTime())) return null;
  return parsed;
}

// --- Submit notification ---
function notifSubmit(status) {
  var createSession = notifCreateSession;
  var createRevision = notifCreateRevision;
  var title = ((document.getElementById('notifTitleInput') || {}).value || '').trim();
  var content = ((document.getElementById('notifContentInput') || {}).value || '').trim();
  var category = (document.getElementById('notifCategorySelect') || {}).value || 'system_announcement';
  var priority = (document.getElementById('notifPrioritySelect') || {}).value || 'normal';
  var audienceType = (document.getElementById('notifAudienceSelect') || {}).value || 'all';
  var publishSelect = (document.getElementById('notifPublishSelect') || {}).value || 'now';
  var publishAt = publishSelect === 'scheduled' ? (document.getElementById('notifPublishAtInput') || {}).value || '' : '';
  var expireAt = (document.getElementById('notifExpireAtInput') || {}).value || '';
  var imPush = priority === 'urgent' && (document.getElementById('notifImPush') || {}).checked;
  var pinned = !!(document.getElementById('notifPinned') || {}).checked;
  var pinnedForever = pinned && !!(document.getElementById('notifPinnedForever') || {}).checked;
  var linkUrl = ((document.getElementById('notifLinkUrlInput') || {}).value || '').trim();
  var buttonText = ((document.getElementById('notifButtonTextInput') || {}).value || '').trim();

  // Validation runs before the submit lock. A bad date used to throw inside
  // toISOString after the lock was taken, and the form stayed disabled.
  if (!title || title.length > 100) { notifToast(tr('notifValidationTitle'), 'warn'); return; }
  if (!content || content.length > 2000) { notifToast(tr('notifValidationContent'), 'warn'); return; }
  if (pinned && linkUrl && !notifLinkAllowed(linkUrl)) {
    notifToast(tr('notifValidationLink'), 'warn');
    return;
  }
  var banner = notifBannerFields(pinned, linkUrl, buttonText);
  var publishDate = null;
  if (publishSelect === 'scheduled') {
    publishDate = notifParseLocalDate(publishAt);
    if (!publishDate) { notifToast(tr('notifValidationPublishAt'), 'warn'); return; }
    if (publishDate.getTime() <= Date.now()) {
      notifToast(tr('notifValidationPublishFuture'), 'warn');
      return;
    }
  }
  var expireDate = null;
  if (String(expireAt || '').trim()) {
    expireDate = notifParseLocalDate(expireAt);
    if (!expireDate) { notifToast(tr('notifValidationExpireAt'), 'warn'); return; }
    var earliest = publishDate ? publishDate.getTime() : Date.now();
    if (expireDate.getTime() <= earliest) { notifToast(tr('notifValidationExpireOrder'), 'warn'); return; }
  }

  // Build audience_ids based on audience type
  var audienceIds = [];
  if (audienceType === 'hub') {
    var checks = document.querySelectorAll('#notifHubCheckboxes input[type="checkbox"]:checked');
    checks.forEach(function(c) { audienceIds.push(c.value); });
    if (audienceIds.length === 0) { notifToast(tr('notifValidationAudience'), 'warn'); return; }
  } else if (audienceType === 'hub_tenant') {
    audienceIds = notifTenantTargets.map(function(t) { return t.value; }).filter(Boolean);
    if (audienceIds.length === 0) { notifToast(tr('notifValidationAudience'), 'warn'); return; }
  }
  var repeatValue = pinned ? (((document.getElementById('notifRepeatSelect') || {}).value) || 'once') : '';
  var cycleValue = pinned ? (((document.getElementById('notifCycleSelect') || {}).value) || '') : '';
  var limitValue = 0;
  if (pinned && repeatValue === 'many' && cycleValue === 'always') {
    cycleValue = '';
    limitValue = 0;
  } else if (pinned && repeatValue === 'many') {
    limitValue = parseInt((document.getElementById('notifLimitInput') || {}).value, 10);
    if (!(limitValue >= 1 && limitValue <= 999)) {
      notifToast(tr('notifErrDisplayLimit'), 'warn');
      return;
    }
  } else if (pinned) {
    if (cycleValue === 'always') cycleValue = '';
    limitValue = 1;
  }
  if (notifSubmitting) return;
  notifSubmitting = true;
  notifSetSubmitLocked(true);

  var body = {
    title: title,
    content: content,
    category: category,
    priority: priority,
    audience_type: audienceType,
    audience_ids: audienceIds,
    status: status,
    im_push: imPush,
    pinned: pinned,
    pinned_forever: pinnedForever,
    display_repeat: repeatValue,
    display_cycle: cycleValue,
    display_limit: limitValue,
    link_url: banner.link_url,
    button_text: banner.button_text,
    source_lang: (document.getElementById('notifSourceLang') || {}).value || notifDefaultSourceLang(),
    target_langs: notifSelectedTargetLangs()
  };
  if (publishDate) body.publish_at = publishDate.toISOString();
  if (expireDate) body.expire_at = expireDate.toISOString();

  notifApiPost('/api/v1/admin/notifications', body).then(function(data) {
    if (createSession !== notifCreateSession || notifViewMode !== 'create') return;
    if (createRevision !== notifCreateRevision) {
      notifToast(tr('notifSavedWithUnsavedChanges'), 'ok');
      return;
    }
    var saved = data && data.notification;
    var scheduled = !!(saved && saved.status === 'draft' && saved.publish_at);
    notifToast(tr(scheduled ? 'notifScheduledSaved' : 'notifCreated'), 'ok');
    notifPage = 1;
    notifStatusFilter = '';
    renderNotifList();
  }).catch(function(err) {
    if (createSession === notifCreateSession && notifViewMode === 'create') {
      notifToast(tr('notifCreateFailed', { error: err.message }), 'danger');
    }
  }).then(function() {
    notifSubmitting = false;
    notifSetSubmitLocked(false);
  });
}

// --- Revoke notification ---
function notifRevoke(id) {
  var key = 'revoke:' + id;
  if (notifMutations.has(key) || !confirm(tr('notifRevokeConfirm'))) return;
  notifMutations.add(key);
  notifApiPost('/api/v1/admin/notifications/' + encodeURIComponent(id) + '/revoke', {}).then(function() {
    notifToast(tr('notifRevoked'), 'ok');
    if (notifViewMode === 'detail' && String(notifCurrentId) === String(id)) return renderNotifDetail(id);
    if (notifViewMode === 'list') return loadNotifList();
  }).catch(function(err) {
    notifToast(tr('notifRevokeFailed', { error: err.message }), 'danger');
  }).then(function() {
    notifMutations.delete(key);
  });
}

function notifDelete(id) {
  var key = 'delete:' + id;
  if (notifMutations.has(key) || !confirm(tr('notifDeleteConfirm'))) return;
  notifMutations.add(key);
  notifApiDelete('/api/v1/admin/notifications/' + encodeURIComponent(id)).then(function() {
    notifToast(tr('notifDeleted'), 'ok');
    if (notifViewMode === 'detail' && String(notifCurrentId) === String(id)) renderNotifList();
    else if (notifViewMode === 'list') return loadNotifList();
  }).catch(function(err) {
    notifToast(tr('notifDeleteFailed', { error: err.message }), 'danger');
  }).then(function() {
    notifMutations.delete(key);
  });
}

Object.assign(window, {
  renderNotifList: renderNotifList,
  notifSetFilter: notifSetFilter,
  loadNotifList: loadNotifList,
  renderNotifDetail: renderNotifDetail,
  renderNotifCreate: renderNotifCreate,
  notifToggleSchedule: notifToggleSchedule,
  notifToggleAudience: notifToggleAudience,
  notifTogglePinned: notifTogglePinned,
  notifScheduleRepeatChanged: notifScheduleRepeatChanged,
  notifScheduleSummary: notifScheduleSummary,
  notifSyncTenantSelect: notifSyncTenantSelect,
  notifAddTenantTarget: notifAddTenantTarget,
  notifRemoveTenantTarget: notifRemoveTenantTarget,
  notifChangePage: notifChangePage,
  notifSubmit: notifSubmit,
  notifPaintDetail: notifPaintDetail,
  notifCardHtml: notifCardHtml,
  notifSyncButtonPlaceholder: notifSyncButtonPlaceholder,
  notifRevoke: notifRevoke,
  notifDelete: notifDelete
});

// --- Initialize on app ready ---
(function() {
  var origOpenTab = window._notifOrigOpenTab || window.openTab;
  if (!window._notifOrigOpenTab) window._notifOrigOpenTab = origOpenTab;

  function activateSavedNotificationTab() {
    if (localStorage.getItem('maclawHubCenterActiveTab') === 'notifications' && typeof window.openTab === 'function') {
      window.openTab('notifications');
    }
  }

  function bootNotificationTab() {
    initNotificationNav();
    initNotificationTab();
    activateSavedNotificationTab();
    // The defer flag only skips the reload that boot itself just triggered.
    // A later visit to the tab still refreshes.
    notifDeferListReload = false;
  }

  // Patch openTab to lazy-init notification content
  var patchedOpenTab = function(tab) {
    if (typeof origOpenTab === 'function') origOpenTab(tab);
    if (tab === 'notifications') {
      if (!document.getElementById('tab-notifications')) initNotificationTab();
      else if (notifPaintLang !== (window.currentLang || '')) {
        var draft = notifViewMode === 'create' ? notifReadCreateDraft() : null;
        notifPaintLang = window.currentLang || '';
        if (notifViewMode === 'create') renderNotifCreate(draft, { relabel: true });
        else if (notifViewMode === 'detail' && notifCurrentId) renderNotifDetail(notifCurrentId, { relabel: true });
        else renderNotifList({ relabel: true });
      } else if (notifViewMode === 'list') {
        if (notifDeferListReload) notifDeferListReload = false;
        else loadNotifList();
      }
    }
  };
  window.openTab = patchedOpenTab;

  // Wait for DOM and inject nav + tab section
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', bootNotificationTab);
  } else {
    setTimeout(bootNotificationTab, 0);
  }
})();
