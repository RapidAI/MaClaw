/*
 * Notification management admin module.
 * ASCII only.
 */
(function(global) {
  if (typeof I18N !== 'undefined') {
    I18N.en = Object.assign({}, I18N.en, {
      navNotifications: 'Notifications',
      navNotificationsDesc: 'Manage and push notifications to users',
      notifTabTitle: 'Notification Management',
      notifTabSubtitle: 'Create, publish, and manage notifications for end users.',
      notifCreateNew: 'Create Notification',
      notifFilterAll: 'All',
      notifFilterPublished: 'Published',
      notifFilterExpired: 'Expired',
      notifFilterRevoked: 'Revoked',
      notifFilterDraft: 'Draft',
      notifCategoryAll: 'All Categories',
      notifCategorySystem: 'System Announcement',
      notifCategoryFeature: 'Feature Update',
      notifCategorySecurity: 'Security Alert',
      notifCategoryMaintenance: 'Maintenance',
      notifCategoryCustom: 'Custom',
      notifEmpty: 'No notifications match the current filters.',
      notifLoadFailed: 'Failed to load notifications: {error}',
      notifPagePrevious: 'Previous page',
      notifPageNext: 'Next page',
      notifTitle: 'Title',
      notifStatus: 'Status',
      notifCategory: 'Category',
      notifCreatedAt: 'Created',
      notifDeliveryRate: 'Delivery Rate',
      notifActions: 'Actions',
      notifView: 'View',
      notifRevoke: 'Revoke',
      notifRevokeConfirm: 'Confirm revoke this notification?',
      notifRevokeSuccess: 'Notification revoked.',
      notifRevokeFailed: 'Revoke failed: {error}',
      notifDelete: 'Delete',
      notifDeleteConfirm: 'Permanently delete this notification?',
      notifDeleteSuccess: 'Notification deleted.',
      notifDeleteFailed: 'Delete failed: {error}',
      notifCreateTitle: 'Create Notification',
      notifSectionContent: 'Notification content',
      notifSectionLanguage: 'Language variants',
      notifSectionAudience: 'Audience & category',
      notifSectionDelivery: 'Delivery & schedule',
      notifSectionDisplay: 'Display & push',
      notifFormDraftHint: 'Drafts are only saved, they are not pushed to users.',
      notifPreviewEmpty: 'The rendered notification appears here as you type.',
      notifFormTitle: 'Title',
      notifFormTitlePlaceholder: 'Notification title (max 100 chars)',
      notifFormContent: 'Content (Markdown)',
      notifFormContentPlaceholder: 'Notification content, supports Markdown (max 2000 chars)',
      notifFormCategory: 'Category',
      notifFormAudience: 'Audience',
      notifAudienceAll: 'All Users',
      notifAudienceTenant: 'Specific Tenants',
      notifAudienceDepartment: 'Specific Departments',
      notifAudienceUser: 'Specific Users',
      notifFormAudienceIds: 'Target IDs (comma separated)',
      notifFormPriority: 'Priority',
      notifPriorityNormal: 'Normal',
      notifPriorityImportant: 'Important',
      notifPriorityUrgent: 'Urgent',
      notifFormImPush: 'Push to IM channel',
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
      notifNavSettingsBotCatalog: 'MBot Catalog',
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
      notifNavBots: 'MBot',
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
      notifBadgeUrgent: 'Urgent',
      notifBadgeImportant: 'Important',
      notifFormPublishAt: 'Publish time',
      notifFormPublishNow: 'Publish now',
      notifFormPublishScheduled: 'Scheduled',
      notifFormExpireAt: 'Expire time (optional)',
      notifFormSaveDraft: 'Save draft',
      notifFormPublish: 'Publish now',
      notifCreateSuccess: 'Notification created.',
      notifScheduledSaved: 'Saved. It will be sent at the scheduled time.',
      notifCreateFailed: 'Create failed: {error}',
      notifDetailTitle: 'Notification detail',
      notifDetailBack: 'Back to list',
      notifDetailContent: 'Content',
      notifDetailSchedule: 'Schedule',
      notifDetailStats: 'Delivery statistics',
      notifStatTotal: 'Total pushed',
      notifStatRead: 'Read',
      notifStatRate: 'Read rate',
      notifPreview: 'Preview',
      notifFormContentChars: '{count}/2000',
      notifErrTitleRequired: 'Title is required',
      notifErrTitleTooLong: 'Title exceeds 100 characters',
      notifErrContentRequired: 'Content is required',
      notifErrContentTooLong: 'Content exceeds 2000 characters',
      notifErrAudienceIds: 'Enter at least one target ID',
      notifErrLink: 'Link must be an http(s) URL or a MaClaw feature from the list',
      notifErrDisplayLimit: 'Enter a click count from 1 to 999.',
      notifErrPublishAt: 'Choose a publish time',
      notifErrPublishFuture: 'Publish time must be in the future',
      notifErrExpireAt: 'Expire time is not a valid date',
      notifErrExpireOrder: 'Expire time must be after the publish time'
    });
    I18N.zh = Object.assign({}, I18N.zh, {
      navNotifications: '\u901a\u77e5\u7ba1\u7406',
      navNotificationsDesc: '\u7ba1\u7406\u5e76\u63a8\u9001\u901a\u77e5\u7ed9\u7528\u6237',
      notifTabTitle: '\u901a\u77e5\u7ba1\u7406',
      notifTabSubtitle: '\u521b\u5efa\u3001\u53d1\u5e03\u548c\u7ba1\u7406\u7ec8\u7aef\u7528\u6237\u901a\u77e5\u3002',
      notifCreateNew: '\u521b\u5efa\u65b0\u901a\u77e5',
      notifFilterAll: '\u5168\u90e8',
      notifFilterPublished: '\u5df2\u53d1\u5e03',
      notifFilterExpired: '\u5df2\u8fc7\u671f',
      notifFilterRevoked: '\u5df2\u64a4\u56de',
      notifFilterDraft: '\u8349\u7a3f',
      notifCategoryAll: '\u5168\u90e8\u5206\u7c7b',
      notifCategorySystem: '\u7cfb\u7edf\u516c\u544a',
      notifCategoryFeature: '\u529f\u80fd\u66f4\u65b0',
      notifCategorySecurity: '\u5b89\u5168\u544a\u8b66',
      notifCategoryMaintenance: '\u8fd0\u7ef4\u901a\u77e5',
      notifCategoryCustom: '\u81ea\u5b9a\u4e49',
      notifEmpty: '\u5f53\u524d\u7b5b\u9009\u6761\u4ef6\u4e0b\u6682\u65e0\u901a\u77e5\u3002',
      notifLoadFailed: '\u52a0\u8f7d\u901a\u77e5\u5931\u8d25\uff1a{error}',
      notifPagePrevious: '\u4e0a\u4e00\u9875',
      notifPageNext: '\u4e0b\u4e00\u9875',
      notifTitle: '\u6807\u9898',
      notifStatus: '\u72b6\u6001',
      notifCategory: '\u5206\u7c7b',
      notifCreatedAt: '\u521b\u5efa\u65f6\u95f4',
      notifDeliveryRate: '\u9001\u8fbe\u7387',
      notifActions: '\u64cd\u4f5c',
      notifView: '\u67e5\u770b',
      notifRevoke: '\u64a4\u56de',
      notifRevokeConfirm: '\u786e\u8ba4\u64a4\u56de\u6b64\u901a\u77e5\uff1f',
      notifRevokeSuccess: '\u901a\u77e5\u5df2\u64a4\u56de\u3002',
      notifRevokeFailed: '\u64a4\u56de\u5931\u8d25\uff1a{error}',
      notifDelete: '\u5220\u9664',
      notifDeleteConfirm: '\u786e\u8ba4\u6c38\u4e45\u5220\u9664\u6b64\u901a\u77e5\uff1f',
      notifDeleteSuccess: '\u901a\u77e5\u5df2\u5220\u9664\u3002',
      notifDeleteFailed: '\u5220\u9664\u5931\u8d25\uff1a{error}',
      notifCreateTitle: '\u521b\u5efa\u901a\u77e5',
      notifSectionContent: '\u901a\u77e5\u5185\u5bb9',
      notifSectionLanguage: '\u591a\u8bed\u8a00\u7248\u672c',
      notifSectionAudience: '\u53d7\u4f17\u4e0e\u5206\u7c7b',
      notifSectionDelivery: '\u6295\u9001\u4e0e\u65f6\u95f4',
      notifSectionDisplay: '\u5c55\u793a\u4e0e\u63a8\u9001',
      notifFormDraftHint: '\u8349\u7a3f\u53ea\u4fdd\u5b58\uff0c\u4e0d\u63a8\u9001\u7ed9\u7528\u6237\u3002',
      notifPreviewEmpty: '\u8f93\u5165\u5185\u5bb9\u540e\uff0c\u8fd9\u91cc\u4f1a\u5b9e\u65f6\u9884\u89c8\u6700\u7ec8\u5c55\u793a\u6548\u679c\u3002',
      notifFormTitle: '\u6807\u9898',
      notifFormTitlePlaceholder: '\u901a\u77e5\u6807\u9898\uff08\u6700\u591a100\u5b57\u7b26\uff09',
      notifFormContent: '\u5185\u5bb9\uff08Markdown\uff09',
      notifFormContentPlaceholder: '\u901a\u77e5\u5185\u5bb9\uff0c\u652f\u6301 Markdown\uff08\u6700\u591a2000\u5b57\u7b26\uff09',
      notifFormCategory: '\u5206\u7c7b',
      notifFormAudience: '\u53d7\u4f17',
      notifAudienceAll: '\u6240\u6709\u7528\u6237',
      notifAudienceTenant: '\u6307\u5b9a\u79df\u6237',
      notifAudienceDepartment: '\u6307\u5b9a\u90e8\u95e8',
      notifAudienceUser: '\u6307\u5b9a\u7528\u6237',
      notifFormAudienceIds: '\u76ee\u6807 ID\uff08\u82f1\u6587\u9017\u53f7\u5206\u9694\uff09',
      notifFormPriority: '\u4f18\u5148\u7ea7',
      notifPriorityNormal: '\u666e\u901a',
      notifPriorityImportant: '\u91cd\u8981',
      notifPriorityUrgent: '\u7d27\u6025',
      notifFormImPush: '\u63a8\u9001\u5230 IM \u901a\u9053',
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
      notifNavSettingsBotCatalog: 'MBot \u6280\u80fd\u76ee\u5f55',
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
      notifNavBots: 'MBot',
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
      notifBadgeUrgent: '\u7d27\u6025',
      notifBadgeImportant: '\u91cd\u8981',
      notifFormPublishAt: '\u53d1\u5e03\u65f6\u95f4',
      notifFormPublishNow: '\u7acb\u5373\u53d1\u5e03',
      notifFormPublishScheduled: '\u5b9a\u65f6\u53d1\u5e03',
      notifFormExpireAt: '\u8fc7\u671f\u65f6\u95f4\uff08\u53ef\u9009\uff09',
      notifFormSaveDraft: '\u4fdd\u5b58\u8349\u7a3f',
      notifFormPublish: '\u7acb\u5373\u53d1\u5e03',
      notifCreateSuccess: '\u901a\u77e5\u521b\u5efa\u6210\u529f\u3002',
      notifScheduledSaved: '\u5df2\u4fdd\u5b58\uff0c\u5230\u53d1\u5e03\u65f6\u95f4\u540e\u53d1\u51fa\u3002',
      notifCreateFailed: '\u521b\u5efa\u5931\u8d25\uff1a{error}',
      notifDetailTitle: '\u901a\u77e5\u8be6\u60c5',
      notifDetailBack: '\u8fd4\u56de\u5217\u8868',
      notifDetailContent: '\u5185\u5bb9',
      notifDetailSchedule: '\u53d1\u5e03\u5b89\u6392',
      notifDetailStats: '\u9001\u8fbe\u7edf\u8ba1',
      notifStatTotal: '\u603b\u63a8\u9001\u6570',
      notifStatRead: '\u5df2\u8bfb\u6570',
      notifStatRate: '\u5df2\u8bfb\u7387',
      notifPreview: '\u9884\u89c8',
      notifFormContentChars: '{count}/2000',
      notifErrTitleRequired: '\u8bf7\u586b\u5199\u6807\u9898',
      notifErrTitleTooLong: '\u6807\u9898\u4e0d\u80fd\u8d85\u8fc7 100 \u4e2a\u5b57\u7b26',
      notifErrContentRequired: '\u8bf7\u586b\u5199\u5185\u5bb9',
      notifErrContentTooLong: '\u5185\u5bb9\u4e0d\u80fd\u8d85\u8fc7 2000 \u4e2a\u5b57\u7b26',
      notifErrAudienceIds: '\u8bf7\u81f3\u5c11\u586b\u5199\u4e00\u4e2a\u76ee\u6807 ID',
      notifErrLink: '\u94fe\u63a5\u987b\u662f http(s) \u7f51\u5740\uff0c\u6216\u4ece\u529f\u80fd\u5217\u8868\u9009\u62e9',
      notifErrDisplayLimit: '\u8bf7\u586b\u5199 1 \u5230 999 \u7684\u70b9\u51fb\u6b21\u6570\u3002',
      notifErrPublishAt: '\u8bf7\u9009\u62e9\u53d1\u5e03\u65f6\u95f4',
      notifErrPublishFuture: '\u53d1\u5e03\u65f6\u95f4\u987b\u665a\u4e8e\u73b0\u5728',
      notifErrExpireAt: '\u8fc7\u671f\u65f6\u95f4\u4e0d\u662f\u6709\u6548\u65e5\u671f',
      notifErrExpireOrder: '\u8fc7\u671f\u65f6\u95f4\u987b\u665a\u4e8e\u53d1\u5e03\u65f6\u95f4'
    });
    var notificationMn = (global.HUB_ADMIN_DICT_MN && global.HUB_ADMIN_DICT_MN.NOTIFICATION) || {};
    I18N.mn = Object.assign({}, I18N.mn || {}, notificationMn);
  }

  // --- State ---
  const notifState = {
    items: [],
    total: 0,
    page: 1,
    pageSize: 20,
    statusFilter: '',
    categoryFilter: '',
    currentView: 'list', // 'list' | 'create' | 'detail'
    paintLang: '',
    listEpoch: 0,
    detailEpoch: 0,
    createEpoch: 0,
    submitting: false
  };
  const notifMutations = new Set();
  let notifDetailData = null;

  // --- Helpers ---
  function statusBadgeClass(status) {
    switch (status) {
      case 'published': return 'ok';
      case 'expired': return 'warn';
      case 'revoked': return 'danger';
      case 'draft': return 'info';
      default: return 'info';
    }
  }

  function statusLabel(status) {
    switch (status) {
      case 'published': return tr('notifFilterPublished');
      case 'expired': return tr('notifFilterExpired');
      case 'revoked': return tr('notifFilterRevoked');
      case 'draft': return tr('notifFilterDraft');
      default: return status;
    }
  }

  function categoryLabel(cat) {
    switch (cat) {
      case 'system_announcement': return tr('notifCategorySystem');
      case 'feature_update': return tr('notifCategoryFeature');
      case 'security_alert': return tr('notifCategorySecurity');
      case 'maintenance': return tr('notifCategoryMaintenance');
      case 'custom': return tr('notifCategoryCustom');
      default: return cat;
    }
  }

  function formatTime(iso) {
    if (!iso) return '-';
    try {
      const d = new Date(iso);
      return d.toLocaleString();
    } catch (_) { return iso; }
  }

  function notifAudienceLine(data) {
    var type = data && data.audience_type || '';
    var keys = {
      all: 'notifAudienceAll',
      tenant: 'notifAudienceTenant',
      department: 'notifAudienceDepartment',
      user: 'notifAudienceUser'
    };
    if (!keys[type]) return '';
    var label = tr(keys[type]);
    var ids = (data.audience_ids || []).filter(Boolean);
    if (type !== 'all' && ids.length) label += ': ' + ids.join(', ');
    return label;
  }

  function notifTimeMeta(data) {
    var parts = [];
    if (data && data.publish_at) parts.push(tr('notifFormPublishAt') + ': ' + formatTime(data.publish_at));
    if (data && data.expire_at) parts.push(tr('notifFormExpireAt') + ': ' + formatTime(data.expire_at));
    var audience = notifAudienceLine(data);
    if (audience) parts.push(audience);
    return parts.join(' | ');
  }

  function deliveryRateText(stats) {
    if (!stats || !stats.total_push) return '-';
    const rate = stats.total_push > 0
      ? Math.round((stats.read_count / stats.total_push) * 100)
      : 0;
    return rate + '% (' + stats.read_count + '/' + stats.total_push + ')';
  }

  function notificationItemsFromResponse(data) {
    if (Array.isArray(data)) return data;
    if (data && Array.isArray(data.items)) return data.items;
    if (data && Array.isArray(data.notifications)) return data.notifications;
    return [];
  }

  function notificationDetailFromResponse(data) {
    if (!data) return null;
    if (data.notification) {
      data.notification.stats = data.stats || data.notification.stats || null;
      return data.notification;
    }
    return data;
  }

  function notifJsArg(value) {
    return escapeHtml(JSON.stringify(String(value || '')));
  }

  function canDeleteNotification(item) {
    return !!item && (item.status === 'revoked' || item.status === 'draft' || item.status === 'expired');
  }

  // --- Tab Panel Container ---
  function getPanel() {
    return document.getElementById('tab-notifications');
  }

  // --- List View ---
  function renderListView() {
    const panel = getPanel();
    if (!panel) return;
    notifState.paintLang = typeof currentLang === 'string' ? currentLang : 'en';
    notifState.detailEpoch += 1;
    notifState.createEpoch += 1;
    // The shell header (pageTitle/pageSubtitle) already names this tab; the
    // panel starts straight at the toolbar so the title is never duplicated.
    const html = '<div class="notif-toolbar">'
      + '<div class="notif-filters">' + buildStatusFilter() + buildCategoryFilter() + '</div>'
      + '<button class="btn-primary notif-create-button" type="button" onclick="notifShowCreate()">' + escapeHtml(tr('notifCreateNew')) + '</button></div>'
      + '<div id="notifList" class="notif-list" role="region" aria-live="polite" aria-atomic="false" aria-label="' + escapeHtml(tr('notifTabTitle')) + '">'
      + '<div class="notif-empty"><p>' + escapeHtml(tr('notifEmpty')) + '</p>'
      + '<button class="notif-action primary" type="button" onclick="notifShowCreate()">' + escapeHtml(tr('notifCreateNew')) + '</button></div></div>';
    panel.innerHTML = html;
    loadNotifications();
  }

  function buildStatusFilter() {
    const options = [
      { value: '', label: tr('notifFilterAll') },
      { value: 'published', label: tr('notifFilterPublished') },
      { value: 'expired', label: tr('notifFilterExpired') },
      { value: 'revoked', label: tr('notifFilterRevoked') },
      { value: 'draft', label: tr('notifFilterDraft') }
    ];
    let html = '<select id="notifStatusFilter" class="notif-filter-select" aria-label="' + escapeHtml(tr('notifStatus')) + '" onchange="notifApplyFilters()">';
    options.forEach(function(opt) {
      const sel = opt.value === notifState.statusFilter ? ' selected' : '';
      html += '<option value="' + opt.value + '"' + sel + '>' + escapeHtml(opt.label) + '</option>';
    });
    html += '</select>';
    return html;
  }

  function buildCategoryFilter() {
    const options = [
      { value: '', label: tr('notifCategoryAll') },
      { value: 'system_announcement', label: tr('notifCategorySystem') },
      { value: 'feature_update', label: tr('notifCategoryFeature') },
      { value: 'security_alert', label: tr('notifCategorySecurity') },
      { value: 'maintenance', label: tr('notifCategoryMaintenance') },
      { value: 'custom', label: tr('notifCategoryCustom') }
    ];
    let html = '<select id="notifCategoryFilter" class="notif-filter-select" aria-label="' + escapeHtml(tr('notifCategory')) + '" onchange="notifApplyFilters()">';
    options.forEach(function(opt) {
      const sel = opt.value === notifState.categoryFilter ? ' selected' : '';
      html += '<option value="' + opt.value + '"' + sel + '>' + escapeHtml(opt.label) + '</option>';
    });
    html += '</select>';
    return html;
  }

  let notifListRefresh = Promise.resolve();

  async function loadNotifications() {
    const epoch = ++notifState.listEpoch;
    const request = (async function() {
      try {
        const params = new URLSearchParams();
        params.set('limit', String(notifState.pageSize));
        params.set('offset', String(Math.max(0, (notifState.page - 1) * notifState.pageSize)));
        if (notifState.statusFilter) params.set('status', notifState.statusFilter);
        if (notifState.categoryFilter) params.set('category', notifState.categoryFilter);
        const url = '/api/v1/admin/notifications?' + params.toString();
        const data = await api(url);
        if (epoch !== notifState.listEpoch || notifState.currentView !== 'list') return;
        notifState.items = notificationItemsFromResponse(data);
        notifState.total = Number(data && data.total || notifState.items.length);
        if (!notifState.items.length && notifState.total > 0 && notifState.page > 1) {
          notifState.page -= 1;
          await loadNotifications();
          return;
        }
        renderNotificationList();
      } catch (err) {
        if (epoch !== notifState.listEpoch || notifState.currentView !== 'list') return;
        const msg = tr('notifLoadFailed', { error: err.message });
        showToast(msg, 'error');
        const root = document.getElementById('notifList');
        if (root) root.innerHTML = '<div class="hint" style="color:var(--danger)">' + escapeHtml(msg) + '</div>';
      }
    })();
    notifListRefresh = request;
    await request;
    if (epoch !== notifState.listEpoch && notifState.currentView === 'list') {
      await notifListRefresh;
    }
  }

  function renderNotificationList() {
    const root = document.getElementById('notifList');
    if (!root) return;
    if (!notifState.items.length) {
      root.innerHTML = '<div class="notif-empty"><p>' + escapeHtml(tr('notifEmpty')) + '</p>'
        + '<button class="notif-action primary" type="button" onclick="notifShowCreate()">' + escapeHtml(tr('notifCreateNew')) + '</button></div>';
      notifRenderPager();
      return;
    }
    const cards = notifState.items.map(function(item) {
      const stats = item.stats || {};
      const rate = deliveryRateText(stats);
      const canRevoke = item.status === 'published';
      const canDelete = canDeleteNotification(item);
      const idArg = notifJsArg(item.id);
      const revokeBtn = canRevoke
        ? '<button class="notif-action danger" type="button" onclick="notifRevokeItem(' + idArg + ')">' + escapeHtml(tr('notifRevoke')) + '</button>'
        : '';
      const deleteBtn = canDelete
        ? '<button class="notif-action danger" type="button" onclick="notifDeleteItem(' + idArg + ')">' + escapeHtml(tr('notifDelete')) + '</button>'
        : '';
      return '<article class="notif-row" data-status="' + escapeHtml(item.status) + '">'
        + '<div class="notif-row-main">'
        + '<div class="notif-row-badges">'
        + '<span class="badge ' + statusBadgeClass(item.status) + '">' + escapeHtml(statusLabel(item.status)) + '</span>'
        + '<span class="badge info">' + escapeHtml(categoryLabel(item.category)) + '</span>'
        + (item.pinned ? '<span class="badge warn">' + escapeHtml(tr('notifBadgePinned')) + '</span>' : '')
        + (item.priority === 'urgent' ? '<span class="badge danger">' + escapeHtml(tr('notifBadgeUrgent')) + '</span>' : '')
        + (item.priority === 'important' ? '<span class="badge warn">' + escapeHtml(tr('notifBadgeImportant')) + '</span>' : '')
        + '</div>'
        + '<h4 class="notif-row-title">' + escapeHtml(item.title || '-') + '</h4>'
        + '<div class="notif-row-meta">'
        + '<span>' + escapeHtml(tr('notifCreatedAt')) + ': ' + escapeHtml(formatTime(item.created_at)) + '</span>'
        + (item.publish_at ? '<span>' + escapeHtml(tr('notifFormPublishAt')) + ': ' + escapeHtml(formatTime(item.publish_at)) + '</span>' : '')
        + '<span>' + escapeHtml(tr('notifDeliveryRate')) + ': ' + escapeHtml(rate) + '</span>'
        + '</div></div>'
        + '<div class="notif-row-actions">'
        + '<button class="notif-action" type="button" onclick="notifShowDetail(' + idArg + ')">' + escapeHtml(tr('notifView')) + '</button>'
        + revokeBtn + deleteBtn
        + '</div></article>';
    }).join('');
    root.innerHTML = cards;
    notifRenderPager();
  }

  function notifRenderPager() {
    const root = document.getElementById('notifList');
    if (!root) return;
    const old = document.getElementById('notifPager');
    if (old) old.remove();
    const total = notifState.total;
    const pageSize = notifState.pageSize;
    if (total <= pageSize || !notifState.items.length) return;
    const totalPages = Math.max(1, Math.ceil(total / pageSize));
    notifState.page = Math.min(Math.max(1, notifState.page), totalPages);
    const start = (notifState.page - 1) * pageSize + 1;
    const end = Math.min(start + notifState.items.length - 1, total);
    const pager = document.createElement('div');
    pager.id = 'notifPager';
    pager.className = 'pager pager-compact';
    pager.innerHTML = '<div class="pager-meta">' + escapeHtml(start + '-' + end + ' / ' + total) + '</div>'
      + '<div class="pager-actions">'
      + '<button class="btn-ghost" type="button" onclick="notifChangePage(-1)" aria-label="' + escapeHtml(tr('notifPagePrevious')) + '" title="' + escapeHtml(tr('notifPagePrevious')) + '" ' + (notifState.page <= 1 ? 'disabled' : '') + '>&larr;</button>'
      + '<button class="btn-ghost" type="button" onclick="notifChangePage(1)" aria-label="' + escapeHtml(tr('notifPageNext')) + '" title="' + escapeHtml(tr('notifPageNext')) + '" ' + (notifState.page >= totalPages ? 'disabled' : '') + '>&rarr;</button>'
      + '</div>';
    root.insertAdjacentElement('afterend', pager);
  }

  global.notifChangePage = function(delta) {
    notifState.page = Math.max(1, notifState.page + (Number(delta) || 0));
    loadNotifications();
  };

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

  function notifSetSubmitLocked(locked) {
    ['notifSubmitDraft', 'notifSubmitPublish'].forEach(function(id) {
      var el = document.getElementById(id);
      if (el) el.disabled = locked;
    });
  }

  global.notifSyncButtonPlaceholder = function() {
    var input = document.getElementById('notifInputButtonText');
    if (!input) return;
    var sel = document.getElementById('notifInputSourceLang');
    var lang = (sel && sel.value) || notifDefaultSourceLang();
    input.placeholder = notifDefaultButtonText(lang);
  };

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
      return '<label class="notif-language-option"><input type="checkbox" class="notif-target-lang" value="' + opt[0] + '" checked> <span>' + escapeHtml(tr(opt[1])) + '</span></label>';
    }).join('');
  }

  function notifParseLocalDate(value) {
    var raw = String(value || '').trim();
    if (!raw) return null;
    var parsed = new Date(raw);
    if (isNaN(parsed.getTime())) return null;
    return parsed;
  }

  function readNotifCreateDraft() {
    if (!document.getElementById('notifInputTitle')) return null;
    function val(id) {
      var el = document.getElementById(id);
      return el ? el.value : '';
    }
    function on(id) {
      var el = document.getElementById(id);
      return !!(el && el.checked);
    }
    var langs = [];
    document.querySelectorAll('.notif-target-lang').forEach(function(el) {
      langs.push({ value: el.value, checked: !!el.checked });
    });
    return {
      title: val('notifInputTitle'),
      content: val('notifInputContent'),
      sourceLang: val('notifInputSourceLang'),
      category: val('notifInputCategory'),
      audience: val('notifInputAudience'),
      audienceIds: val('notifInputAudienceIds'),
      priority: (document.querySelector('input[name="notifPriority"]:checked') || {}).value || 'normal',
      publish: (document.querySelector('input[name="notifPublishMode"]:checked') || {}).value || 'now',
      publishAt: val('notifInputPublishAt'),
      expireAt: val('notifInputExpireAt'),
      imPush: on('notifInputImPush'),
      pinned: on('notifInputPinned'),
      pinnedForever: on('notifInputPinnedForever'),
      repeat: val('notifInputRepeat') || 'once',
      cycle: val('notifInputCycle') || '',
      limit: val('notifInputLimit') || '3',
      link: val('notifInputLinkUrl'),
      customLink: notifRememberedCustomLink(document.getElementById('notifInputLinkUrl')),
      button: val('notifInputButtonText'),
      langs: langs
    };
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
    var parse = global.notifParseCreateTaskLink;
    var format = global.notifFormatCreateTaskLink;
    if (typeof parse === 'function' && typeof format === 'function') {
      var task = parse(original);
      if (task && format(task)) return 'create-task';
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
  global.notifLinkValueHTML = notifLinkValueHTML;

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
  global.notifScheduleSummary = notifScheduleSummary;

  function notifScheduleRepeatChanged() {
    var repeat = document.getElementById('notifInputRepeat');
    var cycle = document.getElementById('notifInputCycle');
    var row = document.getElementById('notifInputLimitRow');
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
  global.notifScheduleRepeatChanged = notifScheduleRepeatChanged;

  // Link and button belong to the pin card. A hidden leftover must not be
  // validated or stored after the pin box is closed.
  function notifBannerFields(pinned, linkUrl, buttonText) {
    if (!pinned) return { link_url: '', button_text: '' };
    return { link_url: linkUrl || '', button_text: buttonText || '' };
  }

  global.notifGuiNavChanged = function() {
    var sel = document.getElementById('notifInputGuiNav');
    var input = document.getElementById('notifInputLinkUrl');
    if (!sel || !input) return;
    if (sel.value === 'create-task' && typeof global.notifHandleGuiNavChange !== 'function') return;
    if (typeof global.notifHandleGuiNavChange === 'function') {
      global.notifHandleGuiNavChange(sel, input, notifGuiNavID);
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
  };

  global.notifGuiNavSyncFromLink = function() {
    var sel = document.getElementById('notifInputGuiNav');
    var input = document.getElementById('notifInputLinkUrl');
    if (!sel || !input) return;
    if (typeof global.notifSyncGuiNavFromLink === 'function') {
      global.notifSyncGuiNavFromLink(sel, input, notifGuiNavID);
      return;
    }
    var id = notifGuiNavID(input.value);
    if (id === 'create-task') return;
    if (sel.value !== id) sel.value = id;
    var lock = !!id;
    if (input.readOnly !== lock) input.readOnly = lock;
    if (!id) return;
    var canonical = notifGuiNavURL(id);
    if (input.value !== canonical) input.value = canonical;
  };

  function applyNotifCreateDraft(draft) {
    if (!draft) return;
    function set(id, value) {
      var el = document.getElementById(id);
      if (el && value != null) el.value = value;
    }
    set('notifInputTitle', draft.title);
    set('notifInputContent', draft.content);
    set('notifInputSourceLang', draft.sourceLang);
    set('notifInputCategory', draft.category);
    set('notifInputAudience', draft.audience);
    set('notifInputAudienceIds', draft.audienceIds);
    set('notifInputPublishAt', draft.publishAt);
    set('notifInputExpireAt', draft.expireAt);
    set('notifInputLinkUrl', draft.link);
    set('notifInputButtonText', draft.button);
    document.querySelectorAll('input[name="notifPriority"]').forEach(function(el) {
      el.checked = el.value === draft.priority;
    });
    document.querySelectorAll('input[name="notifPublishMode"]').forEach(function(el) {
      el.checked = el.value === draft.publish;
    });
    var im = document.getElementById('notifInputImPush');
    if (im) im.checked = !!draft.imPush;
    var pinned = document.getElementById('notifInputPinned');
    if (pinned) pinned.checked = !!draft.pinned;
    var forever = document.getElementById('notifInputPinnedForever');
    if (forever) forever.checked = !!draft.pinnedForever;
    set('notifInputRepeat', draft.repeat || 'once');
    set('notifInputCycle', draft.cycle || '');
    set('notifInputLimit', draft.limit != null && String(draft.limit) !== '' ? String(draft.limit) : '3');
    if (draft.langs) {
      var wanted = {};
      draft.langs.forEach(function(item) { wanted[item.value] = !!item.checked; });
      document.querySelectorAll('.notif-target-lang').forEach(function(el) {
        if (Object.prototype.hasOwnProperty.call(wanted, el.value)) el.checked = wanted[el.value];
      });
    }
    global.notifAudienceChanged();
    global.notifPriorityChanged();
    global.notifPinnedChanged();
    global.notifPublishModeChanged();
    global.notifScheduleRepeatChanged();
    global.notifSyncButtonPlaceholder();
    global.notifUpdatePreview();
    global.notifGuiNavSyncFromLink();
    var linkEl = document.getElementById('notifInputLinkUrl');
    if (linkEl) linkEl.dataset.customLink = draft.customLink || '';
  }

  function notifSelectedTargetLangs() {
    var langs = [];
    document.querySelectorAll('.notif-target-lang:checked').forEach(function(el) {
      langs.push(el.value);
    });
    return langs;
  }

  // --- Create View ---
  function renderCreateView(draft) {
    const panel = getPanel();
    if (!panel) return;
    notifState.paintLang = typeof currentLang === 'string' ? currentLang : 'en';
    notifState.listEpoch += 1;
    notifState.detailEpoch += 1;
    const html = '<div class="notif-editor">'
      + '<div class="notif-editor-header"><div><h3>' + escapeHtml(tr('notifCreateTitle')) + '</h3></div>'
      + '<button class="notif-back-button" type="button" onclick="notifShowList()">' + escapeHtml(tr('notifDetailBack')) + '</button></div>'
      + '<div class="notif-editor-layout">'
      + '<div class="notif-editor-primary">'
      // Content: what the user reads.
      + '<section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifSectionContent')) + '</h4></div>'
      + '<div class="notif-field"><label for="notifInputTitle">' + escapeHtml(tr('notifFormTitle')) + '</label>'
      + '<input id="notifInputTitle" maxlength="100" placeholder="' + escapeHtml(tr('notifFormTitlePlaceholder')) + '"></div>'
      + '<div class="notif-field"><label for="notifInputContent">' + escapeHtml(tr('notifFormContent')) + '</label>'
      + '<div class="notif-compose-grid"><div><textarea id="notifInputContent" class="notif-content-input" maxlength="2000" rows="8" aria-describedby="notifContentCharCount" placeholder="' + escapeHtml(tr('notifFormContentPlaceholder')) + '" oninput="notifUpdatePreview()"></textarea>'
      + '<div id="notifContentCharCount" class="notif-field-meta notif-char-count">' + tr('notifFormContentChars', { count: '0' }) + '</div></div>'
      + '<div id="notifPreviewPane" class="notif-content-preview"><div class="notif-preview-label">' + escapeHtml(tr('notifPreview')) + '</div>'
      + '<div class="notif-preview-empty">' + escapeHtml(tr('notifPreviewEmpty')) + '</div></div></div></div>'
      + '</section>'
      // Language: which translations to store alongside the original.
      + '<section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifSectionLanguage')) + '</h4></div>'
      + '<div class="notif-localization-grid"><div class="notif-field"><label for="notifInputSourceLang">' + escapeHtml(tr('notifFormSourceLang')) + '</label>'
      + '<select id="notifInputSourceLang" onchange="notifSyncButtonPlaceholder()">' + notifSourceLangOptions() + '</select></div>'
      + '<div class="notif-field"><span class="notif-field-label">' + escapeHtml(tr('notifFormTranslateTargets')) + '</span>'
      + '<div class="notif-language-options" role="group" aria-label="' + escapeHtml(tr('notifFormTranslateTargets')) + '">' + notifTargetLangChecks() + '</div></div></div>'
      + '<div class="notif-field-meta">' + escapeHtml(tr('notifFormTranslateHint')) + '</div></section>'
      + '</div>'
      + '<aside class="notif-editor-secondary">'
      // Audience & category: who receives it and how it is filed.
      + '<section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifSectionAudience')) + '</h4></div>'
      + '<div class="notif-field-grid"><div class="notif-field"><label for="notifInputCategory">' + escapeHtml(tr('notifFormCategory')) + '</label>'
      + '<select id="notifInputCategory"><option value="system_announcement">' + escapeHtml(tr('notifCategorySystem')) + '</option>'
      + '<option value="feature_update">' + escapeHtml(tr('notifCategoryFeature')) + '</option><option value="security_alert">' + escapeHtml(tr('notifCategorySecurity')) + '</option>'
      + '<option value="maintenance">' + escapeHtml(tr('notifCategoryMaintenance')) + '</option><option value="custom">' + escapeHtml(tr('notifCategoryCustom')) + '</option></select></div>'
      + '<div class="notif-field"><label for="notifInputAudience">' + escapeHtml(tr('notifFormAudience')) + '</label>'
      + '<select id="notifInputAudience" onchange="notifAudienceChanged()"><option value="all">' + escapeHtml(tr('notifAudienceAll')) + '</option>'
      + '<option value="tenant">' + escapeHtml(tr('notifAudienceTenant')) + '</option><option value="department">' + escapeHtml(tr('notifAudienceDepartment')) + '</option>'
      + '<option value="user">' + escapeHtml(tr('notifAudienceUser')) + '</option></select></div></div>'
      + '<div id="notifAudienceIdsWrap" class="notif-field hidden"><label for="notifInputAudienceIds">' + escapeHtml(tr('notifFormAudienceIds')) + '</label>'
      + '<input id="notifInputAudienceIds" placeholder="id1, id2, ..." oninput="notifAudienceIdsChanged()"></div>'
      + '</section>'
      // Delivery & schedule: urgency and timing.
      + '<section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifSectionDelivery')) + '</h4></div>'
      + '<div class="notif-field"><span class="notif-field-label">' + escapeHtml(tr('notifFormPriority')) + '</span><div class="notif-segmented" role="group" aria-label="' + escapeHtml(tr('notifFormPriority')) + '">'
      + '<label><input type="radio" name="notifPriority" value="normal" checked><span>' + escapeHtml(tr('notifPriorityNormal')) + '</span></label>'
      + '<label><input type="radio" name="notifPriority" value="important"><span>' + escapeHtml(tr('notifPriorityImportant')) + '</span></label>'
      + '<label><input type="radio" name="notifPriority" value="urgent"><span>' + escapeHtml(tr('notifPriorityUrgent')) + '</span></label></div></div>'
      + '<div id="notifImPushWrap" class="notif-im-push hidden"><label class="notif-switch-row"><input type="checkbox" id="notifInputImPush"><span>' + escapeHtml(tr('notifFormImPush')) + '</span></label></div>'
      + '<div class="notif-field"><span class="notif-field-label">' + escapeHtml(tr('notifFormPublishAt')) + '</span><div class="notif-segmented" role="group" aria-label="' + escapeHtml(tr('notifFormPublishAt')) + '">'
      + '<label><input type="radio" name="notifPublishMode" value="now" checked onchange="notifPublishModeChanged()"><span>' + escapeHtml(tr('notifFormPublishNow')) + '</span></label>'
      + '<label><input type="radio" name="notifPublishMode" value="scheduled" onchange="notifPublishModeChanged()"><span>' + escapeHtml(tr('notifFormPublishScheduled')) + '</span></label></div></div>'
      + '<div id="notifPublishAtWrap" class="notif-field hidden"><label for="notifInputPublishAt">' + escapeHtml(tr('notifFormPublishAt')) + '</label><input type="datetime-local" id="notifInputPublishAt"></div>'
      + '<div class="notif-field"><label for="notifInputExpireAt">' + escapeHtml(tr('notifFormExpireAt')) + '</label><input type="datetime-local" id="notifInputExpireAt"></div>'
      + '</section>'
      // Display & push: the optional pinned banner.
      + '<section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifSectionDisplay')) + '</h4></div>'
      + '<label class="notif-switch-row"><input type="checkbox" id="notifInputPinned" onchange="notifPinnedChanged()"><span>' + escapeHtml(tr('notifFormPinned')) + '</span></label>'
      + '<div id="notifPinnedExtras" class="notif-pinned-extras hidden">'
      + '<label class="notif-switch-row"><input type="checkbox" id="notifInputPinnedForever"><span>' + escapeHtml(tr('notifFormPinnedForever')) + '</span></label>'
      + notifScheduleFields('notifInputRepeat', 'notifInputCycle', 'notifInputLimit')
      + '<div class="notif-field"><label for="notifInputGuiNav">' + escapeHtml(tr('notifFormGuiNav')) + '</label><div class="notif-nav-row"><select id="notifInputGuiNav" onchange="notifGuiNavChanged()">' + notifGuiNavOptions() + '</select><button type="button" id="notifTaskWizardEdit" class="notif-back-button" style="display:none;white-space:nowrap" onclick="notifEditCreateTaskLink()">' + escapeHtml(tr('notifTaskWizardEdit')) + '</button></div></div>'
      + '<div class="notif-field"><label for="notifInputLinkUrl">' + escapeHtml(tr('notifFormLink')) + '</label><input id="notifInputLinkUrl" maxlength="500" placeholder="' + escapeHtml(tr('notifFormLinkPlaceholder')) + '" oninput="notifGuiNavSyncFromLink()"></div>'
      + '<div class="notif-field"><label for="notifInputButtonText">' + escapeHtml(tr('notifFormButtonText')) + '</label><input id="notifInputButtonText" maxlength="20" placeholder="' + escapeHtml(notifDefaultButtonText(notifDefaultSourceLang())) + '"></div></div></section>'
      + '</aside></div>'
      + '<div class="notif-form-actions"><span class="notif-form-note">' + escapeHtml(tr('notifFormDraftHint')) + '</span><div>'
      + '<button id="notifSubmitDraft" class="notif-action" type="button" onclick="notifSubmitCreate(\'draft\')">' + escapeHtml(tr('notifFormSaveDraft')) + '</button>'
      + '<button id="notifSubmitPublish" class="notif-action primary" type="button" onclick="notifSubmitCreate(\'publish\')">' + escapeHtml(tr('notifFormPublish')) + '</button>'
      + '</div></div></div>';
    panel.innerHTML = html;
    // Attach priority change listener
    document.querySelectorAll('input[name="notifPriority"]').forEach(function(radio) {
      radio.addEventListener('change', global.notifPriorityChanged);
    });
    applyNotifCreateDraft(draft);
    // A fresh form has no draft: applyNotifCreateDraft returns early, so the
    // preview pane and the button-label placeholder would never get their
    // first paint. Run both explicitly.
    global.notifUpdatePreview();
    global.notifSyncButtonPlaceholder();
    global.notifScheduleRepeatChanged();
    notifSetSubmitLocked(notifState.submitting);
  }

  // --- Detail View ---
  function renderDetailView(data) {
    const panel = getPanel();
    if (!panel || !data) return;
    notifState.paintLang = typeof currentLang === 'string' ? currentLang : 'en';
    notifState.listEpoch += 1;
    notifState.createEpoch += 1;
    notifDetailData = data;
    const stats = data.stats || {};
    const totalPushed = stats.total_push || 0;
    const readCount = stats.read_count || 0;
    const readRate = totalPushed > 0 ? Math.round((readCount / totalPushed) * 100) + '%' : '-';
    const canRevoke = data.status === 'published' && !isExpired(data.expire_at);
    const canDelete = canDeleteNotification(data);
    // Simple Markdown to HTML (basic: bold, italic, code, headings, line breaks)
    const contentHtml = simpleMarkdownRender(data.content || '');
    const scheduleMeta = notifTimeMeta(data);

    const html = '<div class="notif-detail">'
      + '<div class="notif-editor-header"><div><h3>' + escapeHtml(tr('notifDetailTitle')) + '</h3></div>'
      + '<button class="notif-back-button" type="button" onclick="notifShowList()">' + escapeHtml(tr('notifDetailBack')) + '</button></div>'
      + '<section class="notif-section notif-detail-summary"><div class="notif-row-badges">'
      + '<span class="badge ' + statusBadgeClass(data.status) + '">' + escapeHtml(statusLabel(data.status)) + '</span>'
      + '<span class="badge info">' + escapeHtml(categoryLabel(data.category)) + '</span>'
      + (data.pinned ? '<span class="badge warn">' + escapeHtml(tr('notifBadgePinned')) + '</span>' : '')
      + (data.priority === 'urgent' ? '<span class="badge danger">' + escapeHtml(tr('notifBadgeUrgent')) + '</span>' : '')
      + (data.priority === 'important' ? '<span class="badge warn">' + escapeHtml(tr('notifBadgeImportant')) + '</span>' : '')
      + '</div><h2 class="notif-detail-title">' + escapeHtml(data.title || '') + '</h2>'
      + '<div class="notif-detail-meta"><span><b>' + escapeHtml(tr('notifCreatedAt')) + '</b>' + escapeHtml(formatTime(data.created_at)) + '</span>'
      + (scheduleMeta ? '<span><b>' + escapeHtml(tr('notifDetailSchedule')) + '</b>' + escapeHtml(scheduleMeta) + '</span>' : '')
      + '</div></section>'
      + '<div class="notif-detail-layout"><section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifDetailContent')) + '</h4></div>'
      + '<div class="notif-detail-content">' + contentHtml + '</div>'
      + (data.pinned ? '<div class="notif-detail-link"><span>' + escapeHtml(notifScheduleSummary(data)) + '</span></div>' : '')
      + (data.link_url ? '<div class="notif-detail-link"><span>' + escapeHtml(tr('notifFormButtonText')) + ': ' + escapeHtml(data.button_text || '') + '</span>'
      + notifLinkValueHTML(data.link_url) + '</div>' : '')
      + '</section><section class="notif-section"><div class="notif-section-heading"><h4>' + escapeHtml(tr('notifDetailStats')) + '</h4></div>'
      + '<div class="notif-stat-grid"><div class="notif-stat"><span>' + escapeHtml(tr('notifStatTotal')) + '</span><strong>' + totalPushed + '</strong></div>'
      + '<div class="notif-stat"><span>' + escapeHtml(tr('notifStatRead')) + '</span><strong>' + readCount + '</strong></div>'
      + '<div class="notif-stat accent"><span>' + escapeHtml(tr('notifStatRate')) + '</span><strong>' + readRate + '</strong></div></div></section></div>'
      + (canRevoke || canDelete ? '<div class="notif-detail-actions">'
        + (canRevoke ? '<button class="notif-action danger" type="button" onclick="notifRevokeItem(' + notifJsArg(data.id) + ')">' + escapeHtml(tr('notifRevoke')) + '</button>' : '')
        + (canDelete ? '<button class="notif-action danger" type="button" onclick="notifDeleteItem(' + notifJsArg(data.id) + ')">' + escapeHtml(tr('notifDelete')) + '</button>' : '')
        + '</div>' : '') + '</div>';
    panel.innerHTML = html;
  }

  function isExpired(expireAt) {
    if (!expireAt) return false;
    try { return new Date(expireAt) <= new Date(); } catch (_) { return false; }
  }

  function simpleMarkdownRender(md) {
    if (!md) return '';
    const codeSpans = [];
    let tokenPrefix = '\uE000MACLAW_CODE_';
    let source = String(md);
    while (source.indexOf(tokenPrefix) >= 0) tokenPrefix += '_';
    source = source.replace(/`([^`]+)`/g, function(_match, code) {
      const index = codeSpans.length;
      codeSpans.push(escapeHtml(code));
      return tokenPrefix + index + '\uE001';
    });
    let html = escapeHtml(source);
    // Headings
    html = html.replace(/^### (.+)$/gm, '<h4 style="margin:8px 0 4px;font-size:14px">$1</h4>');
    html = html.replace(/^## (.+)$/gm, '<h3 style="margin:10px 0 4px;font-size:15px">$1</h3>');
    html = html.replace(/^# (.+)$/gm, '<h2 style="margin:12px 0 6px;font-size:16px">$1</h2>');
    // Bold
    html = html.replace(/\*\*(.+?)\*\*/g, '<strong>$1</strong>');
    // Italic
    html = html.replace(/\*(.+?)\*/g, '<em>$1</em>');
    // Line breaks
    html = html.replace(/\n/g, '<br>');
    codeSpans.forEach(function(code, index) {
      html = html.split(tokenPrefix + index + '\uE001').join('<code style="background:#f4f0ef;padding:1px 5px;border-radius:4px;font-size:12px">' + code + '</code>');
    });
    return html;
  }

  // --- Global handlers ---
  global.notifShowList = function() {
    notifState.currentView = 'list';
    renderListView();
  };

  global.notifShowCreate = function() {
    notifState.currentView = 'create';
    notifState.createEpoch += 1;
    renderCreateView();
  };

  global.notifShowDetail = async function(id) {
    const epoch = ++notifState.detailEpoch;
    try {
      const data = await api('/api/v1/admin/notifications/' + encodeURIComponent(id));
      if (epoch !== notifState.detailEpoch) return;
      const detail = notificationDetailFromResponse(data);
      if (!detail || !detail.id) throw new Error('Notification not found');
      notifState.currentView = 'detail';
      renderDetailView(detail);
    } catch (err) {
      if (epoch === notifState.detailEpoch) showToast(err.message, 'error');
    }
  };

  global.notifApplyFilters = function() {
    notifState.detailEpoch += 1;
    const statusEl = document.getElementById('notifStatusFilter');
    const categoryEl = document.getElementById('notifCategoryFilter');
    if (statusEl) notifState.statusFilter = statusEl.value;
    if (categoryEl) notifState.categoryFilter = categoryEl.value;
    notifState.page = 1;
    loadNotifications();
  };

  global.notifRevokeItem = async function(id) {
    const mutationKey = 'revoke:' + id;
    if (notifMutations.has(mutationKey) || !confirm(tr('notifRevokeConfirm'))) return;
    notifMutations.add(mutationKey);
    try {
      await api('/api/v1/admin/notifications/' + encodeURIComponent(id) + '/revoke', { method: 'POST' });
      showToast(tr('notifRevokeSuccess'), 'info');
      if (notifState.currentView === 'detail' && notifDetailData && String(notifDetailData.id) === String(id)) {
        await global.notifShowDetail(id);
      } else if (notifState.currentView === 'list') {
        await loadNotifications();
      }
    } catch (err) {
      showToast(tr('notifRevokeFailed', { error: err.message }), 'error');
    } finally {
      notifMutations.delete(mutationKey);
    }
  };

  global.notifDeleteItem = async function(id) {
    const mutationKey = 'delete:' + id;
    if (notifMutations.has(mutationKey) || !confirm(tr('notifDeleteConfirm'))) return;
    notifMutations.add(mutationKey);
    try {
      await api('/api/v1/admin/notifications/' + encodeURIComponent(id), { method: 'DELETE' });
      showToast(tr('notifDeleteSuccess'), 'info');
      if (notifState.currentView === 'detail' && notifDetailData && String(notifDetailData.id) === String(id)) {
        notifState.currentView = 'list';
        renderListView();
      } else if (notifState.currentView === 'list') {
        await loadNotifications();
      }
    } catch (err) {
      showToast(tr('notifDeleteFailed', { error: err.message }), 'error');
    } finally {
      notifMutations.delete(mutationKey);
    }
  };

  global.notifAudienceIdsChanged = function() {
    const idsEl = document.getElementById('notifInputAudienceIds');
    if (idsEl) idsEl.removeAttribute('aria-invalid');
  };

  global.notifAudienceChanged = function() {
    global.notifAudienceIdsChanged();
    const audienceEl = document.getElementById('notifInputAudience');
    const idsWrap = document.getElementById('notifAudienceIdsWrap');
    if (!audienceEl || !idsWrap) return;
    if (audienceEl.value === 'all') {
      idsWrap.classList.add('hidden');
    } else {
      idsWrap.classList.remove('hidden');
    }
  };

  global.notifPriorityChanged = function() {
    const selected = document.querySelector('input[name="notifPriority"]:checked');
    const imWrap = document.getElementById('notifImPushWrap');
    if (!imWrap) return;
    if (selected && selected.value === 'urgent') {
      imWrap.classList.remove('hidden');
    } else {
      imWrap.classList.add('hidden');
    }
  };

  global.notifPinnedChanged = function() {
    const pinned = document.getElementById('notifInputPinned');
    const extras = document.getElementById('notifPinnedExtras');
    if (!pinned || !extras) return;
    if (pinned.checked) {
      extras.classList.remove('hidden');
    } else {
      extras.classList.add('hidden');
    }
  };

  global.notifPublishModeChanged = function() {
    const selected = document.querySelector('input[name="notifPublishMode"]:checked');
    const wrap = document.getElementById('notifPublishAtWrap');
    const scheduled = !!(selected && selected.value === 'scheduled');
    if (wrap) wrap.classList.toggle('hidden', !scheduled);
    const btn = document.getElementById('notifSubmitPublish');
    if (btn) btn.textContent = tr(scheduled ? 'notifFormPublishScheduled' : 'notifFormPublish');
  };

  global.notifUpdatePreview = function() {
    const textarea = document.getElementById('notifInputContent');
    const preview = document.getElementById('notifPreviewPane');
    const charCount = document.getElementById('notifContentCharCount');
    if (!textarea) return;
    const content = textarea.value || '';
    if (preview) {
      preview.innerHTML = '<div class="notif-preview-label">' + escapeHtml(tr('notifPreview')) + '</div>'
        + (content
          ? simpleMarkdownRender(content)
          : '<div class="notif-preview-empty">' + escapeHtml(tr('notifPreviewEmpty')) + '</div>');
    }
    if (charCount) {
      charCount.textContent = tr('notifFormContentChars', { count: String(content.length) });
    }
  };

  global.notifSubmitCreate = async function(mode) {
    const createEpoch = notifState.createEpoch;
    const title = ((document.getElementById('notifInputTitle') || {}).value || '').trim();
    const content = ((document.getElementById('notifInputContent') || {}).value || '').trim();
    const category = (document.getElementById('notifInputCategory') || {}).value || 'system_announcement';
    const audienceType = (document.getElementById('notifInputAudience') || {}).value || 'all';
    const audienceIdsRaw = (document.getElementById('notifInputAudienceIds') || {}).value || '';
    const priority = (document.querySelector('input[name="notifPriority"]:checked') || {}).value || 'normal';
    const imPush = !!(document.getElementById('notifInputImPush') || {}).checked;
    const pinned = !!(document.getElementById('notifInputPinned') || {}).checked;
    const pinnedForever = !!(document.getElementById('notifInputPinnedForever') || {}).checked;
    const linkUrl = ((document.getElementById('notifInputLinkUrl') || {}).value || '').trim();
    const buttonText = ((document.getElementById('notifInputButtonText') || {}).value || '').trim();
    const publishMode = (document.querySelector('input[name="notifPublishMode"]:checked') || {}).value || 'now';
    const publishAtRaw = (document.getElementById('notifInputPublishAt') || {}).value || '';
    const expireAtRaw = (document.getElementById('notifInputExpireAt') || {}).value || '';

    if (!title) { showToast(tr('notifErrTitleRequired'), 'error'); return; }
    if (title.length > 100) { showToast(tr('notifErrTitleTooLong'), 'error'); return; }
    if (!content.trim()) { showToast(tr('notifErrContentRequired'), 'error'); return; }
    if (content.length > 2000) { showToast(tr('notifErrContentTooLong'), 'error'); return; }
    if (pinned && linkUrl && !notifLinkAllowed(linkUrl)) { showToast(tr('notifErrLink'), 'error'); return; }
    var banner = notifBannerFields(pinned, linkUrl, buttonText);
    var publishDate = null;
    if (publishMode === 'scheduled') {
      publishDate = notifParseLocalDate(publishAtRaw);
      if (!publishDate) { showToast(tr('notifErrPublishAt'), 'error'); return; }
      if (publishDate.getTime() <= Date.now()) {
        showToast(tr('notifErrPublishFuture'), 'error');
        return;
      }
    }
    var expireDate = null;
    if (String(expireAtRaw || '').trim()) {
      expireDate = notifParseLocalDate(expireAtRaw);
      if (!expireDate) { showToast(tr('notifErrExpireAt'), 'error'); return; }
      var earliest = publishDate ? publishDate.getTime() : Date.now();
      if (expireDate.getTime() <= earliest) { showToast(tr('notifErrExpireOrder'), 'error'); return; }
    }
    const audienceIds = audienceType === 'all' ? [] :
      audienceIdsRaw.split(',').map(function(s) { return s.trim(); }).filter(Boolean);
    if (audienceType !== 'all' && !audienceIds.length) {
      const audienceIdsEl = document.getElementById('notifInputAudienceIds');
      if (audienceIdsEl) {
        audienceIdsEl.setAttribute('aria-invalid', 'true');
        audienceIdsEl.focus();
      }
      showToast(tr('notifErrAudienceIds'), 'error');
      return;
    }
    var repeatValue = pinned ? (((document.getElementById('notifInputRepeat') || {}).value) || 'once') : '';
    var cycleValue = pinned ? (((document.getElementById('notifInputCycle') || {}).value) || '') : '';
    var limitValue = 0;
    if (pinned && repeatValue === 'many' && cycleValue === 'always') {
      cycleValue = '';
      limitValue = 0;
    } else if (pinned && repeatValue === 'many') {
      limitValue = parseInt((document.getElementById('notifInputLimit') || {}).value, 10);
      if (!(limitValue >= 1 && limitValue <= 999)) {
        showToast(tr('notifErrDisplayLimit'), 'error');
        return;
      }
    } else if (pinned) {
      if (cycleValue === 'always') cycleValue = '';
      limitValue = 1;
    }
    if (notifState.submitting) return;
    notifState.submitting = true;
    notifSetSubmitLocked(true);

    const sourceLang = (document.getElementById('notifInputSourceLang') || {}).value || '';

    const body = {
      title: title,
      content: content,
      category: category,
      priority: priority,
      audience_type: audienceType,
      audience_ids: audienceIds,
      im_push: imPush && priority === 'urgent',
      pinned: pinned,
      pinned_forever: pinned && pinnedForever,
      display_repeat: repeatValue,
      display_cycle: cycleValue,
      display_limit: limitValue,
      link_url: banner.link_url,
      button_text: banner.button_text,
      source_lang: sourceLang,
      target_langs: notifSelectedTargetLangs(),
      status: mode === 'publish' ? 'published' : 'draft'
    };

    if (publishDate) body.publish_at = publishDate.toISOString();
    if (expireDate) body.expire_at = expireDate.toISOString();

    try {
      const data = await api('/api/v1/admin/notifications', {
        method: 'POST',
        body: JSON.stringify(body)
      });
      if (createEpoch !== notifState.createEpoch || notifState.currentView !== 'create') return;
      const saved = data && data.notification;
      const scheduled = !!(saved && saved.status === 'draft' && saved.publish_at);
      showToast(tr(scheduled ? 'notifScheduledSaved' : 'notifCreateSuccess'), 'info');
      notifState.currentView = 'list';
      notifState.statusFilter = '';
      notifState.categoryFilter = '';
      renderListView();
    } catch (err) {
      if (createEpoch === notifState.createEpoch && notifState.currentView === 'create') {
        showToast(tr('notifCreateFailed', { error: err.message }), 'error');
      }
    } finally {
      notifState.submitting = false;
      notifSetSubmitLocked(false);
    }
  };

  // --- Tab Registration ---
  function refreshNotifView() {
    if (notifState.currentView === 'create') {
      renderCreateView(readNotifCreateDraft());
    } else if (notifState.currentView === 'detail' && notifDetailData) {
      renderDetailView(notifDetailData);
    } else {
      notifState.currentView = 'list';
      renderListView();
    }
  }

  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.registerTab === 'function') {
    global.AdminTabRegistry.registerTab({
      id: 'notifications',
      title: function() { return tr('notifTabTitle'); },
      subtitle: function() { return tr('notifTabSubtitle'); },
      onOpen: refreshNotifView
    });
  }

  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(refreshNotifView);
  }
})(window);
