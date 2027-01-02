(function (global) {
  'use strict';

  var copy = {
    zh: {
      title: 'MBot\u7ba1\u7406',
      subtitle: '\u8bbe\u7f6e MBot \u4f7f\u7528\u7684 Docker \u670d\u52a1\u4e0e LLM\uff0c\u5e76\u6309\u90e8\u95e8\u6216\u7528\u6237\u5f00\u901a\u3002MaClawSrv \u63a5\u5165\u5728\u7cfb\u7edf\u8bbe\u7f6e\u3002MBot \u7531\u7528\u6237\u5728 MaClaw \u5ba2\u6237\u7aef\u521b\u5efa\u3002',
      nav: 'MBot\u7ba1\u7406',
      navDesc: 'Docker \u670d\u52a1\u3001LLM \u4e0e\u5f00\u901a\u8303\u56f4',
      connection: '\u5bf9\u63a5 MaClawSrv',
      url: 'MaClawSrv \u5730\u5740',
      adminSecret: '\u7ba1\u7406\u5bc6\u94a5',
      adminHint: '\u7c98\u8d34 MaClawSrv \u7684 Root Admin API Secret\uff0c\u4fdd\u5b58\u540e\u81ea\u52a8\u521b\u5efa\u8fde\u63a5\u8d26\u53f7\u3002\u7559\u7a7a\u5219\u4e0d\u4fee\u6539\u3002',
      adminSet: '\u7ba1\u7406\u5bc6\u94a5\u5df2\u4fdd\u5b58',
      adminMissing: '\u5c1a\u672a\u4fdd\u5b58\u7ba1\u7406\u5bc6\u94a5',
      save: '\u4fdd\u5b58\u5bf9\u63a5\u8bbe\u7f6e',
      test: '\u6d4b\u8bd5\u8fde\u63a5',
      saved: '\u5df2\u4fdd\u5b58',
      connected: '\u8fde\u63a5\u6210\u529f\uff0c\u5f53\u524d\u5b9e\u4f8b {count} \u4e2a',
      testing: '\u6b63\u5728\u6d4b\u8bd5...',
      needConfig: '\u8bf7\u5148\u5728\u7cfb\u7edf\u8bbe\u7f6e\u91cc\u4fdd\u5b58 MaClawSrv \u5730\u5740\u548c\u7ba1\u7406\u5bc6\u94a5',
      saveBeforeTest: '\u5730\u5740\u6216\u7ba1\u7406\u5bc6\u94a5\u8fd8\u6ca1\u4fdd\u5b58\uff0c\u8bf7\u5148\u4fdd\u5b58\u518d\u6d4b\u8bd5',
      srvRejected: 'MaClawSrv \u62d2\u7edd\u4e86\u672c\u6b21\u8bf7\u6c42',
      srvTokenRejected: '\u51ed\u8bc1\u88ab MaClawSrv \u62d2\u7edd\uff08HTTP 401\uff09\u3002\u4fdd\u5b58\u7ba1\u7406\u5bc6\u94a5\u540e\u6d4b\u8bd5\u8fde\u63a5\u53ef\u81ea\u52a8\u7eed\u671f',
      srvTokenForbidden: '\u51ed\u8bc1\u65e0\u6743\u6267\u884c\u8be5\u64cd\u4f5c\uff08HTTP 403\uff09\uff0c\u8bf7\u68c0\u67e5\u7ba1\u7406\u5bc6\u94a5\u662f\u5426\u6b63\u786e',
      srvNotFound: '\u627e\u4e0d\u5230\u5b9e\u4f8b\u6216\u63a5\u53e3\uff08HTTP 404\uff09\uff0c\u8bf7\u68c0\u67e5\u5730\u5740\u662f\u5426\u6b63\u786e\u8f6c\u53d1 /api',
      bots: '\u7528\u6237\u521b\u5efa\u7684 MBot',
      botsHint: '\u5728 MaClaw \u5ba2\u6237\u7aef\u7684 MBot\u7ba1\u7406\u91cc\u521b\u5efa\u3002\u5f3a\u5236\u5220\u9664\u4f1a\u540c\u65f6\u6e05\u6389\u8fd9\u4e2a MBot \u7684\u5b9e\u4f8b\u548c\u5173\u8054\u6570\u636e\u3002',
      empty: '\u8fd8\u6ca1\u6709 MBot\u3002\u7528\u6237\u5728 MaClaw \u5ba2\u6237\u7aef\u7684 MBot\u7ba1\u7406\u91cc\u521b\u5efa\u3002',
      needUrl: '\u8bf7\u586b\u5199 MaClawSrv \u5730\u5740',
      badUrl: 'MaClawSrv \u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934',
      owner: '\u7528\u6237',
      access: '\u5f00\u901a\u8303\u56f4',
      accessHint: '\u9ed8\u8ba4\u5bf9\u5168\u4f53\u6210\u5458\u5f00\u901a\u3002\u5173\u95ed\u5168\u5c40\u5f00\u5173\u5e76\u6dfb\u52a0\u90e8\u95e8\u6216\u7528\u6237\u540e\uff0c\u53ea\u6709\u6388\u6743\u8303\u56f4\u5185\u7684\u4eba\u53ef\u4ee5\u4f7f\u7528\u3002',
      groupRuntime: '\u670d\u52a1\u63a5\u5165',
      groupAccess: '\u6388\u6743\u4e0e\u914d\u989d',
      groupDesktop: '\u684c\u9762\u8d44\u6e90',
      groupBots: '\u5b9e\u4f8b',
      statConn: 'MaClawSrv',
      statLLM: 'LLM \u670d\u52a1\u5546',
      statAccess: '\u5f00\u901a\u8303\u56f4',
      statBots: 'MBot \u5b9e\u4f8b',
      statLLMEmpty: '\u672a\u8bbe\u7f6e',
      statWithDesktop: '{n} \u53f0\u6709\u7535\u8111',
      global: '\u5168\u5c40\u5f00\u901a',
      department: '\u90e8\u95e8',
      user: '\u7528\u6237',
      orgTitle: '\u7ec4\u7ec7\u673a\u6784',
      orgHint: '\u5c55\u5f00\u90e8\u95e8\u540e\uff0c\u53ef\u4ee5\u5f00\u901a\u8fd9\u4e2a\u90e8\u95e8\uff08\u542b\u4e0b\u7ea7\u90e8\u95e8\uff09\uff0c\u6216\u53ea\u5f00\u901a\u5176\u4e2d\u67d0\u4e2a\u7528\u6237\u3002',
      orgSearch: '\u641c\u7d22\u90e8\u95e8\u6216\u7528\u6237',
      orgLoading: '\u6b63\u5728\u52a0\u8f7d\u7ec4\u7ec7\u673a\u6784...',
      orgEmpty: '\u8fd8\u6ca1\u6709\u7ec4\u7ec7\u673a\u6784\u3002',
      orgFailed: '\u7ec4\u7ec7\u673a\u6784\u52a0\u8f7d\u5931\u8d25',
      orgUsersFailed: '\u7528\u6237\u76ee\u5f55\u52a0\u8f7d\u5931\u8d25\uff0c\u6682\u65f6\u4e0d\u80fd\u6309\u7528\u6237\u5f00\u901a\u3002',
      orgReload: '\u91cd\u65b0\u52a0\u8f7d',
      orgAddDepartment: '\u5f00\u901a\u90e8\u95e8',
      orgAddUser: '\u5f00\u901a\u7528\u6237',
      orgAdded: '\u5df2\u5f00\u901a',
      orgNoAccount: '\u672a\u7ed1\u5b9a\u8d26\u53f7',
      orgMembersLoading: '\u6b63\u5728\u52a0\u8f7d\u6210\u5458...',
      orgMembersFailed: '\u6210\u5458\u52a0\u8f7d\u5931\u8d25\uff0c\u518d\u5c55\u5f00\u4e00\u6b21\u53ef\u4ee5\u91cd\u8bd5\u3002',
      orgNoMembers: '\u6ca1\u6709\u6210\u5458',
      orgSearchEmpty: '\u6ca1\u6709\u5339\u914d\u7684\u90e8\u95e8\u6216\u7528\u6237',
      orgSearchLimited: '\u53ea\u641c\u7d22\u4e86\u524d\u9762\u4e00\u90e8\u5206\u90e8\u95e8\u3002\u6362\u4e2a\u66f4\u5177\u4f53\u7684\u5173\u952e\u8bcd\u3002',
      orgSearching: '\u6b63\u5728\u641c\u7d22...',
      orgMatchUsers: '\u5339\u914d\u7684\u8d26\u53f7',
      orgMatchLimited: '\u53ea\u663e\u793a\u4e86\u524d 50 \u4e2a\u8d26\u53f7\u3002\u518d\u591a\u8f93\u5165\u51e0\u4e2a\u5b57\u3002',
      grantEmpty: '\u5f53\u524d\u6ca1\u6709\u4efb\u4f55\u9650\u5236\uff1a\u5168\u5458\u9ed8\u8ba4\u53ef\u7528\u3002',
      instance: '\u5b9e\u4f8b',
      configured: '\u5df2\u914d\u7f6e',
      unconfigured: '\u672a\u914d\u7f6e',
      online: '\u5df2\u8fde\u901a',
      connectionHint: 'MaClawSrv \u63a5\u5165\u5728\u7cfb\u7edf\u8bbe\u7f6e\u91cc\u4fee\u6539\u3002\u8fd9\u91cc\u53ea\u663e\u793a\u662f\u5426\u5df2\u914d\u7f6e\u3002',
      globalHint: '\u5168\u4f53\u6210\u5458\u90fd\u80fd\u4f7f\u7528 MBot',
      enableList: '\u5f00\u901a\u6e05\u5355',
      everyoneNote: '\u5df2\u5bf9\u5168\u4f53\u6210\u5458\u5f00\u653e\u3002\u5173\u95ed\u4e0a\u65b9\u5f00\u5173\uff0c\u5373\u53ef\u6309\u90e8\u95e8\u6216\u7528\u6237\u5f00\u901a\u3002',
      countUnit: '\u9879',
      created: '\u521b\u5efa\u65f6\u95f4',
      desktopBots: '\u53ef\u7528\u7535\u8111\u7684 MBot \u6570',
      desktopBotsShort: '\u7535\u8111\u6570',
      desktopUnlimited: '\u4e0d\u9650',
      desktopShared: '\u5171\u7528',
      desktopIsolated: '\u72ec\u7acb',
      desktopNone: '\u65e0',
      desktopOver: '\u8d85\u989d',
      desktopLimitBad: '\u8bf7\u586b\u5199\u4e0d\u5c0f\u4e8e 0 \u7684\u6574\u6570\uff0c\u6216\u7559\u7a7a\u8868\u793a\u8ddf\u968f\u4e0a\u4e00\u7ea7',
      desktopCascade: '\u9650\u989d\u6309 \u7528\u6237 \u2192 \u90e8\u95e8 \u2192 \u5168\u5c40 \u2192 \u9ed8\u8ba4 \u9010\u7ea7\u751f\u6548\uff0c\u7559\u7a7a\u8868\u793a\u8ddf\u968f\u4e0a\u4e00\u7ea7',
      desktopInherit: '\u8ddf\u968f\u4e0a\u7ea7',
      desktopDefault: '\u9ed8\u8ba4\u7535\u8111\u6570',
      desktopDefaultHint: '\u5f00\u901a\u8303\u56f4\u5404\u5c42\u90fd\u6ca1\u586b\u9650\u989d\u65f6\u7528\u5b83\u515c\u5e95\uff1b\u7559\u7a7a\u8868\u793a\u4e0d\u9650',
      desktopDefaultOf: '\u9ed8\u8ba4 {n}',
      keepaliveMinutes: '\u4ea4\u8fd8\u7b49\u5f85\u4fdd\u6d3b\uff08\u5206\u949f\uff09',
      keepaliveHint: '\u63a5\u7ba1\u3001\u652f\u4ed8\u7b49\u4eba\u64cd\u4f5c\u7684\u7b49\u5f85\u671f\u95f4\u4fdd\u6301\u684c\u9762\u4e0d\u4f11\u7720\uff1b\u0030\u0020\u8868\u793a\u4e0d\u4fdd\u6d3b\uff0c\u7559\u7a7a\u7528\u9ed8\u8ba4\u0020\u0031\u0032\u0030\u0020\u5206\u949f',
      keepaliveBad: '\u4fdd\u6d3b\u65f6\u957f\u5fc5\u987b\u662f\u0030\uff0c\u6216\u0020\u0031\u0030\u2013\u0031\u0030\u0030\u0038\u0030\u0020\u7684\u6574\u6570',
      forceDelete: '\u5f3a\u5236\u5220\u9664',
      forceDeleteConfirm: '\u5c06\u5f3a\u5236\u5220\u9664\u300c{name}\u300d\u53ca\u5176\u5173\u8054\u6570\u636e\uff0c\u5305\u62ec MaClawSrv \u5b9e\u4f8b\u3001\u5bf9\u8bdd\u8bb0\u5f55\u3001\u89d2\u8272\u8bbe\u5b9a\u3001\u7fa4\u804a\u6210\u5458\u3001\u5b9a\u65f6\u4efb\u52a1\u548c\u684c\u9762\u6570\u636e\u3002\u6b64\u64cd\u4f5c\u4e0d\u80fd\u6062\u590d\u3002',
      forceDeleteDone: '\u5df2\u5f3a\u5236\u5220\u9664\u8fd9\u4e2a MBot \u53ca\u5176\u5173\u8054\u6570\u636e\u3002',
      forceDeleteInstanceLeft: 'MBot \u5df2\u4ece Hub \u5220\u9664\u3002\u8fdc\u7aef\u5b9e\u4f8b\u6ca1\u80fd\u5220\u6389\uff0c\u8bf7\u5230 MaClawSrv \u6838\u5bf9\u662f\u5426\u8fd8\u5728\u3002',
      copyTip: '\u590d\u5236\u5b9e\u4f8b ID',
      copyDone: '\u5b9e\u4f8b ID \u5df2\u590d\u5236',
      usageDesktop: '\u7535\u8111\u4f7f\u7528',
      usageBot: 'bot \u4f7f\u7528',
      usageLessMinute: '\u4e0d\u8db3 1 \u5206\u949f',
      usageMinutes: '{n} \u5206\u949f',
      usageHours: '{n} \u5c0f\u65f6',
      usageDays: '{n} \u5929',
      runLocation: '\u8fd0\u884c\u4f4d\u7f6e',
      srvPublic: '\u79df\u6237\u516c\u7f51 srv',
      srvNodeTag: '\u8282\u70b9 srv',
      srvNotReady: '\u4e0d\u53ef\u7528',
      moveAction: '\u8fc1\u79fb',
      moveConfirm: '\u628a\u300c{name}\u300d\u8fc1\u79fb\u5230 {target}\uff1f\u76ee\u6807 srv \u4e0a\u4f1a\u91cd\u5efa\u8fd9\u4e2a bot \u7684\u5b9e\u4f8b\uff0c\u5386\u53f2\u5bf9\u8bdd\u7559\u5728\u539f srv\u3002',
      moveDone: '\u5df2\u8fc1\u79fb\u5230 {target}\u3002',
      moveDoneHistory: '\u5df2\u8fc1\u79fb\u5230 {target}\uff0c\u5386\u53f2\u5bf9\u8bdd\u4ecd\u5728\u539f srv\u3002',
      listFilter: '\u6309\u7528\u6237\u7b5b\u9009\uff08\u90ae\u7bb1\u6216\u624b\u673a\u53f7\uff09',
      listFilterNone: '\u6ca1\u6709\u5339\u914d\u8fd9\u4e2a\u7528\u6237\u7684 MBot\u3002',
      listCount: '\u5171 {n} \u4e2a',
      pagePrev: '\u4e0a\u4e00\u9875',
      pageNext: '\u4e0b\u4e00\u9875',
      pageInfo: '\u7b2c {page} / {pages} \u9875',
      remove: '\u5220\u9664',
      failed: '\u64cd\u4f5c\u5931\u8d25',
      llmTitle: 'LLM \u8bbe\u7f6e',
      llmHint: '\u5148\u6dfb\u52a0 OpenAI \u6216 Anthropic \u534f\u8bae\u7684\u670d\u52a1\u5546\uff0c\u518d\u4e3a\u524d\u53f0\u4ea4\u4e92\u3001\u540e\u53f0\u6267\u884c\u3001\u7535\u8111\u64cd\u4f5c\u548c\u5b9a\u4f4d\u6a21\u578b\u5206\u522b\u6307\u5b9a\u670d\u52a1\u5546\u4e0e\u6a21\u578b\u3002\u524d\u53f0\u4ea4\u4e92\u9ed8\u8ba4\u4f7f\u7528 MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4\uff0c\u6309\u5173\u8054\u7528\u6237\u5728\u670d\u52a1\u5151\u6362\u4e2d\u7684\u989d\u5ea6\u6263\u8d39\uff1b\u5176\u4f59\u89d2\u8272\u9ed8\u8ba4\u8ddf\u968f\u524d\u53f0\uff0c\u6a21\u578b\u7559\u7a7a\u5219\u4f7f\u7528\u670d\u52a1\u5546\u9ed8\u8ba4\u6a21\u578b\u3002\u4fdd\u5b58\u540e\uff0c\u4e0b\u4e00\u6b21 MBot \u64cd\u4f5c\u4f1a\u5199\u5165 MaClawSrv\u3002',
      llmDefaultNote: '\u524d\u53f0\u4ea4\u4e92\u672a\u9009\u5176\u5b83\u670d\u52a1\u5546\u65f6\uff0c\u4f7f\u7528 MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4\uff08\u6309\u5173\u8054\u7528\u6237\u5728\u670d\u52a1\u5151\u6362\u4e2d\u7684\u989d\u5ea6\u6263\u8d39\uff09\u3002',
      llmOfficialName: 'MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4',
      llmAdd: '\u6dfb\u52a0\u670d\u52a1\u5546',
      llmEdit: '\u7f16\u8f91',
      llmEditProvider: '\u7f16\u8f91\u670d\u52a1\u5546',
      llmCancel: '\u53d6\u6d88',
      llmDialogSave: '\u4fdd\u5b58',
      llmName: '\u540d\u79f0',
      llmProtocol: '\u534f\u8bae',
      llmURL: '\u63a5\u53e3\u5730\u5740',
      llmKey: 'API Key',
      llmModel: '\u6a21\u578b',
      llmSave: '\u4fdd\u5b58 LLM \u8bbe\u7f6e',
      llmRemove: '\u79fb\u9664',
      llmSaved: '\u5df2\u4fdd\u5b58 LLM \u8bbe\u7f6e',
      llmSavedStale: '\u5df2\u4fdd\u5b58\u3002\u4e4b\u540e\u7684\u4fee\u6539\u5c1a\u672a\u5199\u5165\uff0c\u8bf7\u518d\u4fdd\u5b58\u4e00\u6b21\u3002',
      llmNeedName: '\u8bf7\u586b\u5199\u670d\u52a1\u5546\u540d\u79f0',
      llmDuplicateName: '\u670d\u52a1\u5546\u540d\u79f0\u4e0d\u80fd\u91cd\u590d',
      llmLimit: '\u6700\u591a\u6dfb\u52a0 8 \u4e2a\u670d\u52a1\u5546',
      llmBadProtocol: '\u534f\u8bae\u53ea\u80fd\u662f OpenAI \u6216 Anthropic',
      llmBadURL: '\u63a5\u53e3\u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934',
      llmNeedModel: '\u8bf7\u586b\u5199\u6a21\u578b',
      llmNeedKey: '\u8bf7\u586b\u5199\u65b0\u670d\u52a1\u5546\u7684 API Key',
      llmBadKey: 'API Key \u65e0\u6548',
      llmReservedName: '\u8fd9\u4e2a\u540d\u79f0\u5df2\u4fdd\u7559',
      llmKeyKeep: '\u7559\u7a7a\u5219\u4e0d\u4fee\u6539\u5df2\u4fdd\u5b58\u7684\u5bc6\u94a5',
      llmBadCurrent: '\u8bf7\u9009\u62e9 MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4\u6216\u4e00\u4e2a\u5df2\u6dfb\u52a0\u7684\u670d\u52a1\u5546',
      llmKeySet: '\u5bc6\u94a5\u5df2\u4fdd\u5b58',
      llmRolesTitle: '\u6a21\u578b\u914d\u7f6e',
      llmRolesHint: '\u4e3a\u56db\u79cd\u64cd\u4f5c\u5206\u522b\u6307\u5b9a\u670d\u52a1\u5546\u4e0e\u6a21\u578b\u3002\u540e\u53f0\u6267\u884c\u3001\u7535\u8111\u64cd\u4f5c\u548c\u5b9a\u4f4d\u6a21\u578b\u9ed8\u8ba4\u8ddf\u968f\u524d\u53f0\u4ea4\u4e92\uff1b\u6a21\u578b\u7559\u7a7a\u4f7f\u7528\u670d\u52a1\u5546\u9ed8\u8ba4\u6a21\u578b\u3002',
      llmRoleForeground: '\u524d\u53f0\u4ea4\u4e92',
      llmRoleBackground: '\u540e\u53f0\u6267\u884c',
      llmRoleComputerUse: '\u7535\u8111\u64cd\u4f5c',
      llmRoleGrounder: '\u5b9a\u4f4d\u6a21\u578b',
      llmRoleInherit: '\u8ddf\u968f\u524d\u53f0\u4ea4\u4e92',
      llmRoleUnused: '\u4e0d\u4f7f\u7528',
      llmRoleModelOfficial: '\u5b98\u65b9\u9ed8\u8ba4\uff08auto\uff09',
      llmRoleModelDefault: '\u9ed8\u8ba4 {m}\uff0c\u53ef\u8986\u76d6',
      llmRoleModelEmpty: '\u670d\u52a1\u5546\u9ed8\u8ba4\u6a21\u578b',
      llmRoleModelBad: '\u89d2\u8272\u6a21\u578b\u540d\u65e0\u6548',
      llmVision: '\u56fe\u50cf\u8f93\u5165',
      llmVisionAuto: '\u81ea\u52a8',
      llmVisionOn: '\u5f00',
      llmVisionOff: '\u5173',
      llmVisionYes: '\u652f\u6301\u56fe\u50cf',
      llmVisionNo: '\u4e0d\u652f\u6301\u56fe\u50cf',
      llmVisionUnknown: '\u5c1a\u672a\u68c0\u6d4b',
      llmVisionDetect: '\u68c0\u6d4b',
      llmVisionProbing: '\u6b63\u5728\u68c0\u6d4b\u2026',
      llmVisionInconclusive: '\u672a\u80fd\u786e\u8ba4\u8be5\u6a21\u578b\u662f\u5426\u652f\u6301\u56fe\u50cf\uff0c\u8bf7\u68c0\u67e5\u63a5\u53e3\u6216\u7a0d\u540e\u91cd\u8bd5',
      llmFetchModels: '\u83b7\u53d6\u6a21\u578b\u5217\u8868',
      llmFetching: '\u6b63\u5728\u83b7\u53d6...',
      llmModelsLoaded: '\u5df2\u83b7\u53d6 {n} \u4e2a\u6a21\u578b\uff0c\u70b9\u51fb\u8f93\u5165\u6846\u53ef\u76f4\u63a5\u9009\u62e9',
      llmModelsEmpty: '\u670d\u52a1\u5546\u672a\u8fd4\u56de\u6a21\u578b\u5217\u8868',
      llmFetchNeedURL: '\u8bf7\u5148\u586b\u5199\u63a5\u53e3\u5730\u5740\u548c API Key',
      llmProviderGone: '\u670d\u52a1\u5546\u5df2\u4e0d\u5b58\u5728\uff0c\u5237\u65b0\u9875\u9762\u540e\u91cd\u8bd5',
      llmTagInUse: '\u524d\u53f0\u4f7f\u7528\u4e2d',
      llmRolesColRole: '\u89d2\u8272',
      llmRolesColProvider: '\u670d\u52a1\u5546',
      nodeIdLabel: '\u8282\u70b9 ID',
      nodeDesktopService: '\u684c\u9762\u670d\u52a1',
      nodeServiceAssigned: '\u5df2\u5206\u914d',
      nodeServiceUnassigned: '\u672a\u5206\u914d',
      nodeNoDesktopService: '\u5c1a\u672a\u7ed1\u5b9a\u684c\u9762\u670d\u52a1',
      viewTasks: '\u67e5\u770b\u4efb\u52a1',
      tasksModalTitle: '\u300c{name}\u300d\u7684\u4efb\u52a1\u8bb0\u5f55',
      tasksModalSub: '\u5171 {n} \u6761\u4efb\u52a1',
      tasksLoading: '\u6b63\u5728\u52a0\u8f7d\u4efb\u52a1...',
      tasksEmpty: '\u6682\u65e0\u4efb\u52a1\u8bb0\u5f55\u3002',
      tasksFailed: '\u4efb\u52a1\u52a0\u8f7d\u5931\u8d25',
      tasksDegraded: '\u90e8\u5206\u8fdc\u7aef\u4efb\u52a1\u6682\u65f6\u65e0\u6cd5\u8bfb\u53d6\uff0c\u4ee5\u4e0b\u4e3a\u5f53\u524d\u53ef\u7528\u8bb0\u5f55\u3002',
      tasksFilterAll: '\u5168\u90e8',
      tasksFilterActive: '\u8fdb\u884c\u4e2d',
      tasksFilterCompleted: '\u5df2\u5b8c\u6210',
      tasksFilterIncomplete: '\u672a\u5b8c\u6210',
      tasksFilterFailed: '\u5df2\u5931\u8d25',
      tasksFilterCancelled: '\u5df2\u53d6\u6d88',
      tasksStatusRunning: '\u8fdb\u884c\u4e2d',
      tasksStatusQueued: '\u6392\u961f\u4e2d',
      tasksStatusWaiting: '\u7b49\u5f85\u56de\u590d',
      tasksStatusPaused: '\u5df2\u6682\u505c',
      tasksStatusIncomplete: '\u672a\u5b8c\u6210',
      tasksOutcomeUnverified: '\u7ed3\u679c\u672a\u901a\u8fc7\u76f4\u63a5\u6838\u9a8c\uff0c\u8bf7\u4ee5\u5b9e\u9645\u8f93\u51fa\u4e3a\u51c6',
      tasksOutcomeBlocked: '\u6267\u884c\u53d7\u963b\uff0c\u9700\u8981\u4ecb\u5165\u5904\u7406',
      tasksOutcomeBlockedRetry: '\u6267\u884c\u53d7\u963b\uff0c\u5df2\u89e6\u53d1\u81ea\u52a8\u7eed\u8dd1',
      tasksOutcomeAwaitingUser: '\u8be5\u8f6e\u5df2\u7ed3\u675f\uff0c\u66fe\u7b49\u5f85\u7528\u6237\u56de\u590d\u6216\u63a5\u624b',
      tasksOutcomePartial: '\u4ec5\u90e8\u5206\u5b8c\u6210\uff0c\u672a\u5b8c\u5168\u8fbe\u6210\u76ee\u6807',
      tasksOutcomeUnconfirmed: '\u672a\u6700\u7ec8\u63d0\u4ea4\u6216\u5f85\u786e\u8ba4',
      tasksOutcomeIncomplete: '\u8be5\u8f6e\u5df2\u7ed3\u675f\uff0c\u672a\u6807\u8bb0\u4e3a\u5df2\u5b8c\u6210',
      tasksStatusCompleted: '\u5df2\u5b8c\u6210',
      tasksStatusFailed: '\u5df2\u5931\u8d25',
      tasksStatusCancelled: '\u5df2\u53d6\u6d88',
      tasksRefresh: '\u5237\u65b0',
      tasksClose: '\u5173\u95ed',
      tasksUntitled: '\u672a\u547d\u540d\u4efb\u52a1',
      tasksStarted: '\u5f00\u59cb',
      tasksFinished: '\u7ed3\u675f',
      tasksDuration: '\u8017\u65f6'
    },
    en: {
      title: 'MBot management',
      subtitle: 'Set the Docker service and LLM MBots use, and who can use them. The MaClawSrv connection is in System settings. Users create MBots in the MaClaw app.',
      nav: 'MBot management',
      navDesc: 'Docker service, LLM, and access',
      connection: 'MaClawSrv connection',
      url: 'MaClawSrv URL',
      adminSecret: 'Admin secret',
      adminHint: 'Paste the MaClawSrv Root Admin API Secret. Saving it provisions the connection account automatically. Leave blank to keep the saved secret.',
      adminSet: 'Admin secret saved',
      adminMissing: 'No admin secret saved',
      save: 'Save connection',
      test: 'Test connection',
      saved: 'Saved',
      connected: 'Connected, {count} instances',
      testing: 'Testing...',
      needConfig: 'Save the MaClawSrv URL and admin secret in System settings first',
      saveBeforeTest: 'Save the URL and admin secret before testing',
      srvRejected: 'MaClawSrv rejected the request',
      srvTokenRejected: 'MaClawSrv rejected the credential (HTTP 401). Keep the admin secret saved and test again to renew automatically',
      srvTokenForbidden: 'The credential lacks permission (HTTP 403); check the admin secret',
      srvNotFound: 'Instance or endpoint not found (HTTP 404); check that the URL forwards /api',
      bots: 'MBots created by users',
      botsHint: 'Created in the MaClaw app. Force delete also removes this MBot\'s instance and associated data.',
      empty: 'No MBots yet. Users create them in the MaClaw app.',
      needUrl: 'Enter the MaClawSrv URL',
      badUrl: 'The MaClawSrv URL must start with http:// or https://',
      owner: 'User',
      access: 'Who can use MBots',
      accessHint: 'On for everyone by default. Turn the switch off and add departments or users to restrict access.',
      groupRuntime: 'Service',
      groupAccess: 'Access & quotas',
      groupDesktop: 'Desktop resources',
      groupBots: 'Instances',
      statConn: 'MaClawSrv',
      statLLM: 'LLM providers',
      statAccess: 'Access',
      statBots: 'MBot instances',
      statLLMEmpty: 'Not set',
      statWithDesktop: '{n} with a computer',
      global: 'Everyone',
      department: 'Department',
      user: 'User',
      orgTitle: 'Organization',
      orgHint: 'Open a department to enable it, including child departments, or enable one person.',
      orgSearch: 'Search departments or users',
      orgLoading: 'Loading organization...',
      orgEmpty: 'No organization yet.',
      orgFailed: 'Could not load the organization',
      orgUsersFailed: 'The user directory failed to load, so people cannot be enabled yet.',
      orgReload: 'Reload',
      orgAddDepartment: 'Enable department',
      orgAddUser: 'Enable user',
      orgAdded: 'Enabled',
      orgNoAccount: 'No account',
      orgMembersLoading: 'Loading people...',
      orgMembersFailed: 'Could not load people. Collapse and open this department to retry.',
      orgNoMembers: 'No people',
      orgSearchEmpty: 'No matching department or user',
      orgSearchLimited: 'Only part of the organization was searched. Try a more specific word.',
      orgSearching: 'Searching...',
      orgMatchUsers: 'Matching accounts',
      orgMatchLimited: 'Showing the first 50 accounts. Type a few more letters.',
      grantEmpty: 'No restrictions: everyone can use MBots by default.',
      instance: 'Instance',
      configured: 'Configured',
      unconfigured: 'Not configured',
      online: 'Connected',
      connectionHint: 'Edit the MaClawSrv connection in System settings. This page only shows whether it is configured.',
      globalHint: 'Everyone in this tenant can use MBots',
      enableList: 'Enabled',
      everyoneNote: 'Everyone already has access. Turn the switch off to enable specific departments or users.',
      countUnit: 'entries',
      created: 'Created',
      desktopBots: 'Desktop MBots allowed',
      desktopBotsShort: 'Desktops',
      desktopUnlimited: 'Unlimited',
      desktopShared: 'Shared',
      desktopIsolated: 'Own',
      desktopNone: 'None',
      desktopOver: 'Over limit',
      desktopLimitBad: 'Enter a whole number, or leave it blank to inherit',
      desktopCascade: 'Caps resolve user \u2192 department \u2192 global \u2192 default. Blank inherits the next level.',
      desktopInherit: 'Inherit',
      desktopDefault: 'Default desktops',
      desktopDefaultHint: 'The fallback when every grant level is blank; leave empty for no limit',
      desktopDefaultOf: 'Default {n}',
      keepaliveMinutes: 'Handoff keepalive (minutes)',
      keepaliveHint: 'While a takeover or payment waits for a person, the desktop stays awake; 0 disables, blank uses the 120-minute default',
      keepaliveBad: 'Keepalive must be 0, or a whole number in 10..10080',
      forceDelete: 'Force delete',
      forceDeleteConfirm: 'Force delete "{name}" and its associated data, including the MaClawSrv instance, chat history, style, room membership, schedules, and desktop data. This cannot be undone.',
      forceDeleteDone: 'This MBot and its associated data were force-deleted.',
      forceDeleteInstanceLeft: 'The MBot was removed from Hub. The remote instance could not be deleted. Check MaClawSrv to see whether it is still there.',
      copyTip: 'Copy instance ID',
      copyDone: 'Instance ID copied',
      usageDesktop: 'Desktop use',
      usageBot: 'Bot use',
      usageLessMinute: '<1 min',
      usageMinutes: '{n} min',
      usageHours: '{n} h',
      usageDays: '{n} d',
      runLocation: 'Run location',
      srvPublic: 'Tenant public srv',
      srvNodeTag: 'Node srv',
      srvNotReady: 'Unavailable',
      moveAction: 'Move',
      moveConfirm: 'Move "{name}" to {target}? The bot instance is created again on the target srv; the chat history stays on the old srv.',
      moveDone: 'Moved to {target}.',
      moveDoneHistory: 'Moved to {target}. The chat history stays on the old srv.',
      listFilter: 'Filter by user (email or phone)',
      listFilterNone: 'No MBots match this user.',
      listCount: '{n} MBots',
      pagePrev: 'Previous',
      pageNext: 'Next',
      pageInfo: 'Page {page} of {pages}',
      remove: 'Delete',
      failed: 'Request failed',
      llmTitle: 'LLM settings',
      llmHint: 'Add an OpenAI or Anthropic provider, then set the provider and model for each of the four roles: chat, background jobs, computer use, and the grounding model. The foreground role defaults to the MaClaw official service group, which deducts the associated user redeemed allowance; the other roles follow the foreground by default, and an empty model keeps the provider default. The next MBot action writes the saved settings.',
      llmOfficialName: 'MaClaw official service group',
      llmAdd: 'Add provider',
      llmEdit: 'Edit',
      llmEditProvider: 'Edit provider',
      llmCancel: 'Cancel',
      llmDialogSave: 'Save',
      llmName: 'Name',
      llmProtocol: 'Protocol',
      llmURL: 'API URL',
      llmKey: 'API key',
      llmModel: 'Model',
      llmSave: 'Save LLM settings',
      llmRemove: 'Remove',
      llmSaved: 'LLM settings saved',
      llmSavedStale: 'Saved. Later edits are not stored yet. Save again.',
      llmNeedName: 'Enter a provider name',
      llmDuplicateName: 'Provider names must be unique',
      llmLimit: 'At most 8 providers can be added',
      llmBadProtocol: 'Protocol must be OpenAI or Anthropic',
      llmBadURL: 'The API URL must start with http:// or https://',
      llmNeedModel: 'Enter a model',
      llmNeedKey: 'Enter an API key for the new provider',
      llmBadKey: 'The API key is invalid',
      llmReservedName: 'This name is reserved',
      llmKeyKeep: 'Leave blank to keep the saved key',
      llmBadCurrent: 'Choose the MaClaw official service group or a provider you added',
      llmKeySet: 'Key saved',
      llmRolesTitle: 'Model settings',
      llmRolesHint: 'Set the provider and model for each of the four roles. Background jobs, computer use, and the grounding model follow the foreground by default; an empty model keeps the provider default.',
      llmRoleForeground: 'Chat',
      llmRoleBackground: 'Background jobs',
      llmRoleComputerUse: 'Computer use',
      llmRoleGrounder: 'Grounding model',
      llmRoleInherit: 'Follow foreground',
      llmRoleUnused: 'Do not use',
      llmRoleModelOfficial: 'Official default (auto)',
      llmRoleModelDefault: 'Default {m}; override here',
      llmRoleModelEmpty: 'Provider default model',
      llmRoleModelBad: 'The role model is invalid',
      llmVision: 'Image input',
      llmVisionAuto: 'Auto',
      llmVisionOn: 'On',
      llmVisionOff: 'Off',
      llmVisionYes: 'Accepts images',
      llmVisionNo: 'No image input',
      llmVisionUnknown: 'Not detected yet',
      llmVisionDetect: 'Detect',
      llmVisionProbing: 'Probing...',
      llmVisionInconclusive: 'Could not tell whether this model accepts images; check the endpoint or retry later',
      llmDefaultNote: 'When no other provider is pinned for the foreground role, MBots use the MaClaw official service group and deduct the associated user official allowance.',
      llmFetchModels: 'Fetch models',
      llmFetching: 'Fetching...',
      llmModelsLoaded: '{n} models fetched; click the input to pick one',
      llmModelsEmpty: 'The provider returned no models',
      llmFetchNeedURL: 'Enter the API URL and API key first',
      llmProviderGone: 'The provider no longer exists; reload the page and retry',
      llmTagInUse: 'Used by chat',
      llmRolesColRole: 'Role',
      llmRolesColProvider: 'Provider',
      nodeIdLabel: 'Node ID',
      nodeDesktopService: 'Desktop service',
      nodeServiceAssigned: 'Assigned',
      nodeServiceUnassigned: 'Not assigned',
      nodeNoDesktopService: 'No desktop service yet',
      viewTasks: 'View tasks',
      tasksModalTitle: 'Tasks for "{name}"',
      tasksModalSub: '{n} tasks',
      tasksLoading: 'Loading tasks...',
      tasksEmpty: 'No tasks yet.',
      tasksFailed: 'Could not load tasks',
      tasksDegraded: 'Some remote task records are temporarily unavailable. Showing available items.',
      tasksFilterAll: 'All',
      tasksFilterActive: 'In progress',
      tasksFilterCompleted: 'Completed',
      tasksFilterIncomplete: 'Incomplete',
      tasksFilterFailed: 'Failed',
      tasksFilterCancelled: 'Cancelled',
      tasksStatusRunning: 'Running',
      tasksStatusQueued: 'Queued',
      tasksStatusWaiting: 'Waiting',
      tasksStatusPaused: 'Paused',
      tasksStatusIncomplete: 'Incomplete',
      tasksOutcomeUnverified: 'Output was not directly verified; check actual result.',
      tasksOutcomeBlocked: 'Blocked and needs attention.',
      tasksOutcomeBlockedRetry: 'Blocked; automatic continuation triggered.',
      tasksOutcomeAwaitingUser: 'Turn ended while waiting for user reply or handoff.',
      tasksOutcomePartial: 'Partially completed.',
      tasksOutcomeUnconfirmed: 'Not finally submitted or pending confirmation.',
      tasksOutcomeIncomplete: 'Turn ended without verified completion.',
      tasksStatusCompleted: 'Completed',
      tasksStatusFailed: 'Failed',
      tasksStatusCancelled: 'Cancelled',
      tasksRefresh: 'Refresh',
      tasksClose: 'Close',
      tasksUntitled: 'Untitled task',
      tasksStarted: 'Started',
      tasksFinished: 'Finished',
      tasksDuration: 'Duration'
    }
  };

  function text() {
    var lang = global.hubAdminLang ? global.hubAdminLang() : (global.currentLang === 'zh' ? 'zh' : 'en');
    if (lang === 'mn') {
      var mn = global.HUB_ADMIN_DICT_MN && global.HUB_ADMIN_DICT_MN.BOT;
      return Object.assign({}, copy.en, mn || {});
    }
    return copy[lang] || copy.en;
  }

  function byID(id) {
    return document.getElementById(id);
  }

  function api(path, opts) {
    if (typeof global.api === 'function') return global.api(path, opts);
    return Promise.reject(new Error('api unavailable'));
  }

  function showToast(msg, kind) {
    if (typeof global.showToast === 'function') global.showToast(msg, kind);
  }

  function escapeHtml(value) {
    return String(value == null ? '' : value)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  // srvReason keeps what MaClawSrv actually said, so the localized line
  // explains the fix without hiding the upstream detail.
  function srvReason(raw) {
    var idx = raw.lastIndexOf('): ');
    return idx < 0 ? '' : ' [' + raw.slice(idx + 3) + ']';
  }

  function messageOf(err) {
    var raw = err && err.message ? err.message : '';
    if (raw.indexOf('save the MaClawSrv URL') !== -1) return text().needConfig;
    if (raw.indexOf('base_url') !== -1) return text().badUrl;
    var t = text();
    if (raw.indexOf('HTTP 401') !== -1) return t.srvTokenRejected + srvReason(raw);
    if (raw.indexOf('HTTP 403') !== -1) return t.srvTokenForbidden + srvReason(raw);
    if (raw.indexOf('HTTP 404') !== -1 || raw.indexOf('check the MaClawSrv URL') !== -1) return t.srvNotFound + srvReason(raw);
    if (raw.indexOf('MaClawSrv rejected the instance request') !== -1) return t.srvRejected + srvReason(raw);
    if (raw.indexOf('llm provider url') !== -1) return t.llmBadURL;
    if (raw.indexOf('llm provider protocol') !== -1) return t.llmBadProtocol;
    if (raw.indexOf('llm provider name is reserved') !== -1) return t.llmReservedName;
    if (raw.indexOf('llm provider name is duplicated') !== -1) return t.llmDuplicateName;
    if (raw.indexOf('llm provider name is required') !== -1) return t.llmNeedName;
    if (raw.indexOf('llm provider limit') !== -1) return t.llmLimit;
    if (raw.indexOf('llm provider key is invalid') !== -1) return t.llmBadKey;
    if (raw.indexOf('llm provider key') !== -1) return t.llmNeedKey;
    if (raw.indexOf('llm provider model') !== -1) return t.llmNeedModel;
    if (raw.indexOf('llm models provider') !== -1) return t.llmProviderGone;
    if (raw.indexOf('llm current') !== -1) return t.llmBadCurrent;
    return raw || t.failed;
  }

  /* Small stroke icons lead each card head; desktop-tab reuses them via global.botSecIcon. */
  var secIcons = {
    conn: '<path d="M9 7V3.5M15 7V3.5M7 7h10v3.5a5 5 0 01-10 0V7zm5 9.5v4.5"/>',
    llm: '<path d="M12 3l1.7 4.6L18.5 9l-4.8 1.4L12 15l-1.7-4.6L5.5 9l4.8-1.4z"/><path d="M18 15l.9 2.1L21 18l-2.1.9L18 21l-.9-2.1L15 18l2.1-.9z"/>',
    access: '<path d="M12 3l7 2.6v5.1c0 4.6-3 8.6-7 10.3-4-1.7-7-5.7-7-10.3V5.6z"/><path d="M9.5 11.5l1.8 1.8 3.4-3.4"/>',
    bots: '<rect x="4" y="8" width="16" height="11" rx="3"/><path d="M12 8V4.5"/><circle cx="9" cy="12.5" r=".9" fill="currentColor" stroke="none"/><circle cx="15" cy="12.5" r=".9" fill="currentColor" stroke="none"/><path d="M9.5 16h5"/>',
    nodes: '<circle cx="12" cy="5" r="2.4"/><circle cx="5" cy="18" r="2.4"/><circle cx="19" cy="18" r="2.4"/><path d="M12 7.4L5.6 15.9M12 7.4l6.4 8.5M7.4 18h9.2"/>',
    services: '<rect x="4" y="4" width="16" height="6" rx="2"/><rect x="4" y="14" width="16" height="6" rx="2"/><path d="M8 7h.01M8 17h.01"/>',
    assign: '<circle cx="9" cy="8" r="3"/><path d="M4 19c0-3 2.2-5 5-5s5 2 5 5"/><path d="M16 8.5a3 3 0 010 5.5M17.5 14.5c2 .7 3.2 2.4 3.2 4.5"/>',
    run: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M10 8.5l4.5 3.5-4.5 3.5z"/><path d="M9 20h6"/>'
  };
  function secIcon(name) {
    return '<span class="bot-sec-icon"><svg viewBox="0 0 24 24" aria-hidden="true">' + (secIcons[name] || '') + '</svg></span>';
  }
  global.botSecIcon = secIcon;

  function applyBotI18n() {
    var t = text();
    var nav = byID('navBots');
    var desc = byID('navBotsDesc');
    if (nav) nav.textContent = t.nav;
    if (desc) desc.textContent = t.navDesc;
    var panel = byID('tab-bots');
    if (!panel || panel.dataset.ready !== '1') return;
    setLabel('botLLMTitle', t.llmTitle);
    setLabel('botLLMHint', t.llmHint);
    setLabel('botLLMAdd', t.llmAdd);
    setLabel('botLLMSave', t.llmSave);
    llmDialogLabels();
    if (panel._botView) renderLLM(panel._botView);
    setLabel('botGroupRuntime', t.groupRuntime);
    setLabel('botGroupAccess', t.groupAccess);
    setLabel('botGroupDesktop', t.groupDesktop);
    setLabel('botGroupBots', t.groupBots);
    setLabel('botStatConnLabel', t.statConn);
    setLabel('botStatLLMLabel', t.statLLM);
    setLabel('botStatAccessLabel', t.statAccess);
    setLabel('botStatBotsLabel', t.statBots);
    setLabel('botAccessTitle', t.access);
    setLabel('botAccessHint', t.accessHint);
    setLabel('botGlobalLabel', t.global);
    setLabel('botGlobalHint', t.globalHint);
    setLabel('botGlobalLimitLabel', t.desktopBots);
    setLabel('botGlobalOn', t.everyoneNote);
    setLabel('botDefaultLimitLabel', t.desktopDefault);
    setLabel('botDefaultLimitHint', t.desktopDefaultHint);
    setLabel('botKeepaliveLabel', t.keepaliveMinutes);
    setLabel('botKeepaliveHint', t.keepaliveHint);
    setLabel('botGrantsHint', t.desktopCascade);
    setLabel('botGrantsTitle', t.enableList);
    setLabel('botOrgTitle', t.orgTitle);
    setLabel('botOrgHint', t.orgHint);
    var orgFilter = byID('botOrgFilter');
    if (orgFilter) {
      orgFilter.placeholder = t.orgSearch;
      if (orgFilter.setAttribute) orgFilter.setAttribute('aria-label', t.orgSearch);
    }
    setLabel('botListTitle', t.bots);
    setLabel('botListHint', t.botsHint);
    var listFilter = byID('botListFilter');
    if (listFilter) {
      listFilter.placeholder = t.listFilter;
      if (listFilter.setAttribute) listFilter.setAttribute('aria-label', t.listFilter);
    }
    var listBadge = byID('botListBadge');
    if (listBadge) listBadge.hidden = true;
    var tasksModal = byID('botTasksModal');
    if (tasksModal && !tasksModal.hidden && panel._botTasksState && panel._botTasksState.lastData) {
      renderBotTasksModal(panel._botTasksState.lastData);
    }
    if (panel._botView) render(panel._botView);
  }

  function setLabel(id, value) {
    var el = byID(id);
    if (el) el.textContent = value;
  }

  function mount() {
    var panel = byID('tab-bots');
    if (!panel || panel.dataset.ready === '1') return;
    panel.dataset.ready = '1';
    panel.innerHTML = ''
      + '<style>'
      + '#tab-bots [hidden]{display:none !important}'
      + '#tab-bots .bot-page{display:grid;gap:14px}'
      /* One card per task, each with a title, a hint, and a live status badge. */
      + '#tab-bots .bot-section{display:grid;gap:12px;align-content:start;padding:15px 17px;border:1px solid #e4e9f2;border-radius:10px;background:#fff;box-shadow:0 6px 18px rgba(23,34,54,.035)}'
      + '#tab-bots .bot-section > .item-head{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;margin:0;padding:0 0 11px;border-bottom:1px solid #eef2f7}'
      + '#tab-bots .bot-section .item-title{margin:0;font-size:14px;font-weight:600;color:#172033}'
      + '#tab-bots .bot-section .item-meta{margin:3px 0 0;font-size:11px;line-height:1.5;color:#64748b;max-width:720px}'
      + '#tab-bots .bot-section > .item-head > .badge{flex:0 0 auto;margin-top:1px}'
      + '#tab-bots .badge:empty,#tab-bots .bot-status:empty{display:none}'
      /* Form layout: full-width row, then a two-up row. */
      + '#tab-bots .bot-form{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}'
      + '#tab-bots .bot-field,.bot-modal .bot-field{min-width:0}'
      + '#tab-bots .bot-field-wide,.bot-modal .bot-field-wide{grid-column:1 / -1}'
      + '#tab-bots .bot-field-head,.bot-modal .bot-field-head{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:5px}'
      + '#tab-bots .bot-field-head label,.bot-modal .bot-field-head label{margin-bottom:0}'
      + '#tab-bots label,.bot-modal label{display:block;margin:0 0 5px;font-size:11px;font-weight:600;letter-spacing:.04em;text-transform:uppercase;color:#64748b}'
      + '#tab-bots input:not([type=checkbox]):not([type=radio]),#tab-bots select,.bot-modal input:not([type=checkbox]):not([type=radio]),.bot-modal select{display:block;width:100%;height:36px;margin:0}'
      + '#tab-bots input[type=radio]{width:16px;height:16px;min-height:16px;margin:2px 0 0;flex:0 0 auto;accent-color:#2563eb}'
      + '#tab-bots .bot-llm-list{display:grid;gap:8px}'
      /* Provider cards: identity block, state pills, then the row actions. */
      + '#tab-bots .bot-llm-row{display:grid;grid-template-columns:auto minmax(0,1fr) auto auto;gap:6px 14px;align-items:center;padding:10px 12px;border:1px solid #e4e9f2;border-radius:10px;background:#fff;transition:border-color .15s ease,box-shadow .15s ease}'
      + '#tab-bots .bot-llm-row:hover{border-color:#c9d5e8;box-shadow:0 3px 10px rgba(23,34,54,.06)}'
      + '#tab-bots .bot-llm-row-active{border-color:#c7dbfb;background:linear-gradient(180deg,#fdfeff,#f8fbff)}'
      + '#tab-bots .bot-llm-avatar{display:inline-flex;align-items:center;justify-content:center;width:32px;height:32px;flex:0 0 32px;border-radius:9px;font-size:12px;font-weight:700;letter-spacing:.02em;background:#eef5ff;border:1px solid #dbe7ff;color:#1d4ed8}'
      + '#tab-bots .bot-llm-avatar[data-protocol="anthropic"]{background:#fff4e0;border-color:#f3ddba;color:#9a5b00}'
      + '#tab-bots .bot-llm-row-main{display:grid;gap:2px;min-width:0}'
      + '#tab-bots .bot-llm-row-name{min-width:0;font-size:13px;font-weight:600;color:#172033;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-llm-row-url{min-width:0;font-size:11px;color:#64748b;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-llm-row-actions{display:flex;gap:6px;flex:0 0 auto}'
      + '#tab-bots .bot-llm-row-actions .btn-secondary,#tab-bots .bot-llm-row-actions .btn-danger{height:28px;min-height:28px;padding:0 10px;font-size:12px;box-shadow:none}'
      + '#tab-bots .bot-llm-tags{display:flex;gap:6px;flex:0 0 auto;margin-left:auto}'
      + '#tab-bots .bot-llm-tag{padding:2px 9px;border-radius:999px;background:#f1f5f9;color:#475569;font-size:10px;font-weight:700;letter-spacing:.02em;white-space:nowrap}'
      + '#tab-bots .bot-llm-tag-ok{background:#e8f7ef;color:#15803d}'
      + '#tab-bots .bot-llm-tag-use{background:#2563eb;color:#fff}'
      /* Role table: one shared grid for the header and the four role rows. */
      + '#tab-bots .bot-llm-roles{display:grid;margin-top:2px;padding:0;border:1px solid #e4e9f2;border-radius:10px;background:#fff;overflow:hidden}'
      + '#tab-bots .bot-llm-roles-title{margin:0;padding:11px 13px 3px;font-size:13px;font-weight:600;color:#172033}'
      + '#tab-bots .bot-llm-roles-hint{margin:0;padding:0 13px 10px;font-size:11px;line-height:1.5;color:#64748b;border-bottom:1px solid #eef2f7}'
      + '#tab-bots .bot-llm-roles-head,#tab-bots .bot-llm-role{display:grid;grid-template-columns:minmax(6.5em,.6fr) minmax(0,.9fr) minmax(0,1.2fr) minmax(0,1.15fr);gap:6px 12px;align-items:center}'
      + '#tab-bots .bot-llm-roles-head{padding:6px 13px;background:#f8fafc;border-bottom:1px solid #eef2f7;font-size:10px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:#64748b}'
      + '#tab-bots .bot-llm-roles-head span:last-child{text-align:right}'
      + '#tab-bots .bot-llm-role{padding:8px 13px;border-bottom:1px solid #f1f5f9;transition:background .12s ease}'
      + '#tab-bots .bot-llm-role:last-child{border-bottom:0}'
      + '#tab-bots .bot-llm-role:hover{background:#fafcff}'
      + '#tab-bots .bot-llm-role-name{display:flex;align-items:center;gap:7px;margin:0;min-width:0;text-transform:none;letter-spacing:0;font-size:13px;font-weight:600;color:#172033}'
      + '#tab-bots .bot-llm-role-label{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-llm-role-dot{width:7px;height:7px;border-radius:999px;flex:0 0 auto;background:#94a3b8}'
      + '#tab-bots .bot-llm-role-dot[data-role="foreground"]{background:#2563eb}'
      + '#tab-bots .bot-llm-role-dot[data-role="background"]{background:#0f9f8f}'
      + '#tab-bots .bot-llm-role-dot[data-role="computer_use"]{background:#475569}'
      + '#tab-bots .bot-llm-role-dot[data-role="grounder"]{background:#d99012}'
      + '#tab-bots .bot-llm-role select,#tab-bots .bot-llm-role-model input{height:34px;min-height:34px}'
      + '#tab-bots .bot-llm-role-model{display:flex;gap:6px;align-items:center;min-width:0}'
      + '#tab-bots .bot-llm-role-model input{min-width:0;flex:1 1 auto}'
      + '#tab-bots .bot-llm-role-model input:disabled{background:#f4f6fa;color:#94a3b8;cursor:default}'
      + '#tab-bots .bot-llm-role-blank{color:#cbd5e1;font-size:12px;user-select:none}'
      + '#tab-bots .bot-llm-role-vision{display:flex;gap:6px;align-items:center;justify-content:flex-end;min-width:0;flex-wrap:nowrap}'
      + '#tab-bots .bot-llm-role-vision select{width:auto;min-width:78px;height:30px;min-height:30px;font-size:12px;flex:0 0 auto}'
      + '#tab-bots .bot-llm-vision-chip{display:inline-flex;align-items:center;gap:5px;max-width:100%;min-width:0;height:24px;padding:0 9px;border-radius:999px;font-size:11px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}'
      + '#tab-bots .bot-llm-vision-chip::before{content:"";width:6px;height:6px;border-radius:999px;background:currentColor;opacity:.75;flex:0 0 auto}'
      + '#tab-bots .bot-llm-vision-unknown{background:#f1f5f9;color:#64748b}'
      + '#tab-bots .bot-llm-vision-yes{background:#e8f7ef;color:#15803d}'
      + '#tab-bots .bot-llm-vision-no{background:#fff7e6;color:#9a6700}'
      + '#tab-bots .bot-llm-vision-detect{height:30px;min-height:30px;padding:0 10px;font-size:12px;box-shadow:none;flex:0 0 auto}'
      + '#tab-bots .bot-llm-default-note{margin:0;padding:9px 12px;border:1px dashed #d7e3f8;border-radius:10px;background:#f8fbff;color:#475569;font-size:11px;line-height:1.5}'
      + '#tab-bots .bot-llm-fetch,.bot-modal .bot-llm-fetch{height:26px;min-height:26px;padding:0 10px;font-size:11px;border-radius:8px;background:#fff;color:#3b414d;border:1px solid #d9e1ec;box-shadow:none;white-space:nowrap}'
      + '#tab-bots .bot-llm-fetch:disabled,#tab-bots .bot-llm-fetch:disabled:hover,.bot-modal .bot-llm-fetch:disabled,.bot-modal .bot-llm-fetch:disabled:hover{opacity:.55;cursor:default;transform:none}'
      /* Modal chrome is unscoped: the overlay is reparented to <body> at mount
         (it must escape #tab-bots' stacking context, see mount()). */
      + '.bot-modal-overlay{position:fixed;inset:0;z-index:60;display:flex;align-items:flex-start;justify-content:center;padding:8vh 16px 16px;background:rgba(15,23,42,.42)}'
      + '.bot-modal-overlay[hidden]{display:none}'
      /* Safety net: the overlay lives on <body> now, so #appView hiding it on
         logout no longer applies. :has() is already a dependency (bot-toggle). */
      + 'body:has(#appView.hidden) .bot-modal-overlay{display:none !important}'
      + '.bot-modal{display:grid;gap:12px;width:min(680px,100%);max-height:82vh;overflow:auto;padding:16px 18px;border-radius:14px;background:#fff;box-shadow:0 24px 60px rgba(15,23,42,.25)}'
      + '.bot-modal-head{display:flex;align-items:center;justify-content:space-between;gap:10px;padding-bottom:10px;border-bottom:1px solid #eef2f7}'
      + '.bot-modal-head h4{margin:0;font-size:14px;font-weight:700;color:#172033}'
      + '.bot-modal-close{width:30px;height:30px;min-height:30px;padding:0;border:0;border-radius:8px;background:transparent;color:#64748b;font-size:16px;cursor:pointer}'
      + '.bot-modal-close:hover{background:#eef2f7;color:#172033}'
      + '.bot-modal-body{display:grid;gap:10px}'
      + '.bot-modal-foot{display:flex;justify-content:flex-end;gap:8px;padding-top:10px;border-top:1px solid #eef2f7}'
      + '.bot-modal .bot-llm-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px 12px;align-items:end}'
      + '.bot-modal .bot-field-note{margin:6px 0 0;font-size:11px;line-height:1.5;color:#64748b}'
      + '#tab-bots .bot-status{margin:0;font-size:12px;line-height:1.45;color:#64748b}'
      + '#tab-bots .bot-foot{display:flex;align-items:center;gap:12px;flex-wrap:wrap}'
      + '#tab-bots .bot-actions{display:flex;gap:8px;align-items:center;flex-wrap:wrap}'
      + '#tab-bots .bot-actions button{height:34px;min-height:34px;padding:0 12px;font-size:12px}'
      + '#tab-bots button:disabled,#tab-bots button:disabled:hover{opacity:.55;cursor:default;transform:none}'
      /* Everyone switch. */
      + '#tab-bots label.bot-toggle{display:flex;align-items:center;justify-content:space-between;gap:14px;margin:0;padding:11px 13px;border:1px solid #dbe7ff;border-radius:10px;background:#f8fbff;cursor:pointer;text-transform:none;letter-spacing:0;font-size:13px;font-weight:400;color:inherit}'
      + '#tab-bots .bot-toggle-copy{display:grid;gap:3px;min-width:0}'
      + '#tab-bots .bot-toggle-title{font-size:13px;font-weight:600;color:#172033}'
      + '#tab-bots .bot-toggle-desc{font-size:11px;line-height:1.5;color:#64748b}'
      + '#tab-bots input[type=checkbox]{width:38px;height:22px;min-height:22px;flex:0 0 auto;margin:0;padding:0;border:0;border-radius:999px;appearance:none;background:#d7dee9;position:relative;cursor:pointer;transition:background .16s ease}'
      + '#tab-bots input[type=checkbox]::after{content:"";position:absolute;left:2px;top:2px;width:18px;height:18px;border-radius:999px;background:#fff;box-shadow:0 1px 3px rgba(15,23,42,.2);transition:transform .16s ease}'
      + '#tab-bots input[type=checkbox]:checked{background:#2563eb}'
      + '#tab-bots input[type=checkbox]:checked::after{transform:translateX(16px)}'
      + '#tab-bots input[type=checkbox]:disabled{cursor:default;opacity:.55}'
      + '#tab-bots label.bot-toggle:has(input:disabled){cursor:default}'
      /* Access: pick on the left, review what is enabled on the right. */
      + '#tab-bots .bot-split{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:12px;align-items:start}'
      + '#tab-bots .bot-pane{display:grid;gap:8px;align-content:start;min-width:0}'
      + '#tab-bots .bot-pane-title{font-size:10px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:#64748b}'
      + '#tab-bots .bot-pane-desc{margin:0;font-size:11px;line-height:1.5;color:#64748b}'
      + '#tab-bots .bot-hint{margin:0;padding:10px 12px;border:1px solid #e4e9f2;border-radius:10px;background:#fbfcfe;color:#64748b;font-size:11px;line-height:1.5}'
      + '#tab-bots .bot-empty{margin:0;padding:14px;border:1px dashed #dbe3ee;border-radius:10px;background:#fbfcfe;color:#64748b;font-size:11px;line-height:1.5;text-align:center}'
      + '#tab-bots .bot-grant-list{display:grid;gap:6px}'
      + '#tab-bots .bot-grant{display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;padding:8px 8px 8px 11px;border:1px solid #e4e9f2;border-radius:9px;background:#fff}'
      + '#tab-bots .bot-grant-kind{flex:0 0 auto;padding:2px 7px;border-radius:999px;background:#eef5ff;color:#1d4ed8;font-size:10px;font-weight:700;letter-spacing:.03em}'
      + '#tab-bots .bot-grant-name{min-width:0;flex:1;font-size:12px;color:#243244;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-grant-limit{display:flex;align-items:center;gap:6px;flex:0 0 auto;font-size:11px;color:#64748b}'
      + '#tab-bots .bot-limit-hint{font-size:10px;color:#94a3b8}'
      + '#tab-bots .bot-grant-limit input,#tab-bots .bot-global-limit input{width:88px;height:28px;min-height:28px;margin:0;padding:0 8px}'
      + '#tab-bots .bot-global-limit{display:flex;align-items:center;justify-content:space-between;gap:12px;margin:8px 0 0;padding:8px 13px;border:1px solid #e4e9f2;border-radius:9px;background:#fff;font-size:12px;color:#475569}'
      + '#tab-bots .bot-global-limit[hidden]{display:none}'
      /* Organization tree. */
      + '#tab-bots .bot-org-tree{max-height:340px;overflow:auto;border:1px solid #e4e9f2;border-radius:10px;padding:6px;background:#fbfcfe}'
      + '#tab-bots .bot-org-row{display:flex;align-items:center;gap:8px;min-height:32px;padding:3px 8px;border-radius:8px;cursor:pointer}'
      + '#tab-bots .bot-org-row:hover{background:#eef5ff}'
      + '#tab-bots .bot-org-toggle{width:22px;min-width:22px;height:22px;min-height:22px;padding:0;border:0;background:transparent;box-shadow:none;color:#64748b;font-size:10px}'
      + '#tab-bots .bot-org-toggle:hover{transform:none;background:#e2e8f0}'
      + '#tab-bots .bot-org-name{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:13px}'
      /* Member rows sit under a department: recede them so the hierarchy reads at a glance. */
      + '#tab-bots .bot-org-user .bot-org-name{color:#64748b;font-size:12px}'
      + '#tab-bots .bot-org-meta,#tab-bots .bot-org-status{color:#64748b;font-size:12px}'
      /* Status lines sit both alone and between rows, so keep the spacing symmetric and small. */
      + '#tab-bots .bot-org-status{margin:4px 2px}'
      + '#tab-bots .bot-org-add{height:28px;min-height:28px;padding:0 10px;font-size:12px;box-shadow:none}'
      /* bot list cards: two per row, a user filter, and a pager. The card
         reads top-down: identity head, then a labelled fact list. The
         destructive action stays a quiet ghost until hovered so a page of
         cards does not paint a wall of red. */
      + '#tab-bots .bot-list-toolbar{display:flex;align-items:center;gap:10px;flex-wrap:wrap;margin:0 0 8px}'
      /* Same :not() chain as the global input rule: equal specificity, later
         in the cascade, or width:100%/height:36px would win. */
      + '#tab-bots .bot-list-toolbar input:not([type=checkbox]):not([type=radio]){width:min(320px,100%);height:30px;min-height:30px;font-size:12px}'
      + '#tab-bots .bot-list-count{font-size:11px;color:#64748b;white-space:nowrap}'
      + '#tab-bots .bot-cards{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}'
      + '#tab-bots .bot-cards .bot-empty{grid-column:1 / -1}'
      + '#tab-bots .bot-card{display:grid;gap:10px;padding:12px 14px;border:1px solid #e2e8f0;border-radius:12px;background:#fff;transition:border-color .15s ease,box-shadow .15s ease}'
      + '#tab-bots .bot-card:hover{border-color:#c9d5e8;box-shadow:0 4px 14px rgba(23,34,54,.07)}'
      + '#tab-bots .bot-card:focus-within{border-color:#2563eb;box-shadow:0 0 0 3px rgba(37,99,235,.12)}'
      + '#tab-bots .bot-card-head{display:flex;align-items:flex-start;gap:10px;min-width:0}'
      + '#tab-bots .bot-card-avatar{display:inline-flex;align-items:center;justify-content:center;width:32px;height:32px;flex:0 0 32px;border-radius:9px;border:1px solid transparent;font-size:12px;font-weight:700;text-transform:uppercase}'
      + '#tab-bots .bot-card-avatar-t0{background:#eef5ff;border-color:#dbe7ff;color:#1d4ed8}'
      + '#tab-bots .bot-card-avatar-t1{background:#e9f6f3;border-color:#cfe9e3;color:#0f766e}'
      + '#tab-bots .bot-card-avatar-t2{background:#e9f7ee;border-color:#cdecda;color:#15803d}'
      + '#tab-bots .bot-card-avatar-t3{background:#f1f5f9;border-color:#e2e8f0;color:#475569}'
      + '#tab-bots .bot-card-title{min-width:0;flex:1 1 auto;display:grid;gap:2px;padding-top:1px}'
      + '#tab-bots .bot-card-title-row{display:flex;align-items:center;gap:7px;min-width:0}'
      + '#tab-bots .bot-card-title-row strong{flex:0 1 auto;min-width:0;font-size:13px;font-weight:600;color:#172033;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;line-height:1.3}'
      + '#tab-bots .bot-card-title small{display:block;color:#64748b;font-size:11px;line-height:1.45;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-card-actions{display:flex;align-items:center;gap:6px;flex:0 0 auto;padding-top:2px}'
      + '#tab-bots .bot-card-chip{flex:0 0 auto;padding:2px 8px;border-radius:999px;font-size:10px;font-weight:600;letter-spacing:.02em;white-space:nowrap;background:#f1f5f9;color:#64748b}'
      + '#tab-bots .bot-card-chip-isolated{background:#eef5ff;color:#1d4ed8}'
      + '#tab-bots .bot-card-chip-none{background:#f1f5f9;color:#64748b}'
      + '#tab-bots .bot-card-chip-over{background:#fff7e6;color:#9a6700}'
      + '#tab-bots .bot-card-delete{flex:0 0 auto;height:26px;min-height:26px;padding:0 10px;border:1px solid transparent;border-radius:8px;background:transparent;color:#64748b;font-size:11px;font-weight:600;white-space:nowrap;cursor:pointer;transition:color .15s ease,border-color .15s ease,background .15s ease}'
      + '#tab-bots .bot-card-delete:hover{color:#b42318;border-color:#f0c4c0;background:#fff5f5}'
      + '#tab-bots .bot-card-tasks{flex:0 0 auto;height:26px;min-height:26px;padding:0 10px;border:1px solid #d9e1ec;border-radius:8px;background:#fff;color:#2563eb;font-size:11px;font-weight:600;white-space:nowrap;cursor:pointer;transition:color .15s ease,border-color .15s ease,background .15s ease}'
      + '#tab-bots .bot-card-tasks:hover{color:#1d4ed8;border-color:#bfdbfe;background:#eff6ff}'
      + '.bot-tasks-modal{width:min(1160px,96vw);max-height:86vh;display:flex;flex-direction:column;gap:12px}'
      + '.bot-tasks-head-copy{min-width:0;display:flex;align-items:baseline;gap:10px;flex-wrap:wrap}'
      + '.bot-tasks-sub{font-size:12px;color:#64748b;font-weight:500}'
      + '.bot-tasks-toolbar{display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap}'
      + '.bot-tasks-filters{display:flex;align-items:center;gap:6px;flex-wrap:wrap}'
      + '.bot-tasks-filter{height:28px;min-height:28px;padding:0 11px;border:1px solid #d9e1ec;border-radius:999px;background:#fff;color:#475569;font-size:12px;font-weight:600;cursor:pointer;transition:border-color .15s ease,color .15s ease,background-color .15s ease}'
      + '.bot-tasks-filter:hover{border-color:#93c5fd;color:#1d4ed8;background:#f8fbff}'
      + '.bot-tasks-filter.is-active{border-color:#2563eb;background:#2563eb;color:#fff}'
      + '.bot-tasks-body{flex:1 1 auto;min-height:180px;overflow:auto;padding-right:2px}'
      + '.bot-tasks-warn{margin:0 0 10px;padding:8px 12px;border:1px solid #fde68a;border-radius:9px;background:#fffbeb;color:#92400e;font-size:12px;line-height:1.45}'
      + '.bot-tasks-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px}'
      + '.bot-task-card{display:flex;flex-direction:column;gap:8px;min-width:0;padding:12px;border:1px solid #e2e8f0;border-radius:11px;background:#fff;transition:border-color .15s ease,box-shadow .15s ease}'
      + '.bot-task-card:hover{border-color:#cbd5e1;box-shadow:0 4px 12px rgba(15,23,42,.06)}'
      + '.bot-task-card-top{display:flex;align-items:center;justify-content:space-between;gap:8px;min-width:0}'
      + '.bot-task-status{flex:0 0 auto;display:inline-flex;align-items:center;gap:5px;padding:2px 8px;border-radius:999px;font-size:11px;font-weight:600;white-space:nowrap;background:#f1f5f9;color:#475569}'
      + '.bot-task-status::before{content:"";width:6px;height:6px;border-radius:999px;background:currentColor}'
      + '.bot-task-status-running{background:#eff6ff;color:#1d4ed8}'
      + '.bot-task-status-queued{background:#f1f5f9;color:#334155}'
      + '.bot-task-status-waiting{background:#fffbeb;color:#b45309}'
      + '.bot-task-status-paused{background:#fefce8;color:#a16207}'
      + '.bot-task-status-incomplete{background:#fff7ed;color:#c2410c}'
      + '.bot-task-status-completed{background:#ecfdf5;color:#15803d}'
      + '.bot-task-status-failed{background:#fef2f2;color:#dc2626}'
      + '.bot-task-status-cancelled{background:#f1f5f9;color:#64748b}'
      + '.bot-task-id{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-family:ui-monospace,SFMono-Regular,Consolas,"Courier New",monospace;font-size:10px;color:#94a3b8}'
      + '.bot-task-title{margin:0;font-size:13px;font-weight:600;line-height:1.4;color:#172033;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;word-break:break-word}'
      + '.bot-task-title.is-untitled{color:#64748b;font-weight:500}'
      + '.bot-task-summary{margin:0;font-size:12px;line-height:1.45;color:#475569;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;word-break:break-word}'
      + '.bot-task-error{margin:0;font-size:11.5px;line-height:1.4;color:#b91c1c;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;word-break:break-word}'
      + '.bot-task-foot{margin-top:auto;padding-top:8px;border-top:1px solid #f1f5f9;display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:11px;color:#64748b}'
      + '.bot-task-foot span{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '.bot-tasks-empty{padding:40px 16px;text-align:center;font-size:13px;color:#64748b}'
      + '.bot-tasks-empty.is-error{color:#b91c1c}'
      + '.bot-tasks-foot{display:flex;align-items:center;justify-content:space-between;gap:12px;padding-top:10px;border-top:1px solid #eef2f7;flex-wrap:wrap}'
      + '.bot-tasks-pager{display:flex;align-items:center;gap:8px}'
      + '.bot-tasks-pager button{height:28px;min-height:28px;padding:0 12px;font-size:12px}'
      + '@media (max-width:1024px){.bot-tasks-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}'
      + '@media (max-width:640px){.bot-tasks-grid{grid-template-columns:1fr}}'
      + '#tab-bots .bot-card-meta{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:3px 14px;padding-top:10px;border-top:1px solid #eef2f7}'
      + '#tab-bots .bot-card-meta-item{display:flex;align-items:baseline;gap:8px;min-width:0}'
      + '#tab-bots .bot-card-instance{grid-column:1 / -1;align-items:center}'
      + '#tab-bots .bot-card-meta-label{flex:0 0 auto;min-width:4.5em;font-size:10px;font-weight:700;letter-spacing:.05em;text-transform:uppercase;color:#64748b}'
      + '#tab-bots .bot-card-meta-value{min-width:0;flex:0 1 auto;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:12px;color:#334155}'
      + '#tab-bots .bot-card-instance .bot-card-meta-value{font-family:ui-monospace,SFMono-Regular,Consolas,"Courier New",monospace;font-size:11px;color:#475569}'
      + '#tab-bots .bot-card-copy{flex:0 0 auto;display:inline-flex;align-items:center;justify-content:center;width:22px;height:22px;min-height:22px;padding:0;border:1px solid transparent;border-radius:6px;background:transparent;color:#64748b;cursor:pointer;transition:background .15s ease,color .15s ease}'
      + '#tab-bots .bot-card-copy:hover{background:#f1f5f9;color:#172033}'
      + '#tab-bots .bot-card-copy svg{width:12px;height:12px;stroke:currentColor;fill:none;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}'
      + '#tab-bots .bot-card-srv-item{grid-column:1 / -1;align-items:center}'
      + '#tab-bots .bot-card-srv{height:28px;min-height:28px;max-width:100%;padding:0 8px;font-size:12px;border-radius:8px;background:#fff;color:#243244}'
      + '#tab-bots .bot-card-srv:disabled{opacity:.55;cursor:not-allowed}'
      + '@media (max-width:1000px){#tab-bots .bot-cards{grid-template-columns:1fr}}'
      + '@media (prefers-reduced-motion:reduce){#tab-bots .bot-card,#tab-bots .bot-card-delete,#tab-bots .bot-card-copy{transition:none}}'
      + '#tab-bots .bot-pager{display:flex;align-items:center;justify-content:flex-end;gap:10px;margin-top:6px;grid-column:1 / -1}'
      + '#tab-bots .bot-pager .btn-ghost{height:26px;min-height:26px;padding:0 10px;font-size:11px;box-shadow:none}'
      + '#tab-bots .bot-page-info{font-size:11px;color:#64748b;white-space:nowrap}'
      /* Shared legacy hooks still used by the Docker service module. */
      + '#tab-bots .bot-row{display:flex;justify-content:space-between;align-items:center;gap:12px;padding:10px 0;border-top:1px solid #eef2f7}'
      + '#tab-bots .bot-row:first-child{border-top:0}'
      + '#tab-bots .bot-row > div{min-width:0}'
      + '#tab-bots .bot-row small{display:block;color:#64748b;font-size:11px}'
      + '#tab-bots .bot-fields{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:10px;margin:0 0 12px}'
      + '#tab-bots .bot-fields input{width:100%;margin:0}'
      /* Intranet bot nodes: one card row per node. */
      + '#tab-bots .bot-node-list{display:grid;gap:8px}'
      + '#tab-bots .bot-node-row{display:grid;grid-template-columns:auto minmax(0,1fr) auto;gap:6px 12px;align-items:center;padding:10px 12px;border:1px solid #e4e9f2;border-radius:10px;background:#fff;transition:border-color .15s ease,box-shadow .15s ease}'
      + '#tab-bots .bot-node-row:hover{border-color:#c9d5e8;box-shadow:0 3px 10px rgba(23,34,54,.06)}'
      + '#tab-bots .bot-node-row[data-online="1"]{border-color:#d8ecdf;background:linear-gradient(180deg,#fdfffe,#f6fbf9)}'
      + '#tab-bots .bot-node-avatar{position:relative;display:inline-flex;align-items:center;justify-content:center;width:34px;height:34px;flex:0 0 34px;border-radius:10px;background:#f1f5f9;border:1px solid #e2e8f0;color:#64748b;font-size:13px;font-weight:700;letter-spacing:.02em;text-transform:uppercase}'
      + '#tab-bots .bot-node-avatar::after{content:"";position:absolute;right:-2px;bottom:-2px;width:9px;height:9px;border-radius:999px;background:#94a3b8;border:2px solid #fff}'
      + '#tab-bots .bot-node-row[data-online="1"] .bot-node-avatar{background:#e8f7ef;border-color:#c9eadb;color:#15803d}'
      + '#tab-bots .bot-node-row[data-online="1"] .bot-node-avatar::after{background:#22b573}'
      + '#tab-bots .bot-node-main{display:grid;gap:3px;min-width:0}'
      + '#tab-bots .bot-node-title{display:flex;align-items:center;gap:7px;min-width:0;flex-wrap:wrap}'
      + '#tab-bots .bot-node-name{min-width:0;font-size:13px;font-weight:600;color:#172033;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-node-state{display:inline-flex;align-items:center;gap:5px;padding:1px 9px;border-radius:999px;background:#f1f5f9;color:#64748b;font-size:10px;font-weight:700;letter-spacing:.03em;white-space:nowrap}'
      + '#tab-bots .bot-node-state::before{content:"";width:6px;height:6px;border-radius:999px;background:currentColor}'
      + '#tab-bots .bot-node-state-on{background:#e8f7ef;color:#15803d}'
      + '#tab-bots .bot-node-tag{padding:1px 8px;border-radius:6px;background:#eef5ff;color:#1d4ed8;font-size:10px;font-weight:700;letter-spacing:.02em;white-space:nowrap}'
      + '#tab-bots .bot-node-tag-own{background:#fff2e4;color:#9a5b00}'
      + '#tab-bots .bot-node-tag-dim{background:#f1f5f9;color:#475569}'
      + '#tab-bots .bot-node-sub{display:flex;align-items:center;gap:6px;min-width:0;flex-wrap:wrap;font-size:11px;line-height:1.5;color:#64748b}'
      + '#tab-bots .bot-node-sub strong{font-weight:600;color:#243244}'
      + '#tab-bots .bot-node-sep{color:#cbd5e1}'
      + '#tab-bots .bot-node-service{color:#243244;font-weight:600}'
      + '#tab-bots .bot-desktop-probe{display:flex;flex-wrap:wrap;align-items:center;gap:6px 10px;margin-top:8px;padding:7px 10px;border:1px solid #e2e8f0;border-radius:8px;background:#f8fafc;font-size:11px;line-height:1.5;color:#475569}'
      /* Docker service cards: header actions fixed right, structured capability panel below. */
      + '#tab-bots #desktopServerList{display:grid;gap:10px}'
      + '#tab-bots .bot-svc-card{display:grid;gap:6px;padding:13px 15px;border:1px solid #e4e9f2;border-radius:10px;background:#fff;transition:border-color .15s ease,box-shadow .15s ease}'
      + '#tab-bots .bot-svc-card:hover{border-color:#cbd5e1;box-shadow:0 3px 10px rgba(23,34,54,.05)}'
      + '#tab-bots .bot-svc-head{display:flex;align-items:flex-start;justify-content:space-between;gap:12px}'
      + '#tab-bots .bot-svc-title{display:flex;align-items:center;flex-wrap:wrap;gap:6px;min-width:0;flex:1}'
      + '#tab-bots .bot-svc-name{font-size:14px;font-weight:700;color:#172033;margin-right:2px}'
      + '#tab-bots .bot-svc-actions{flex:0 0 auto;flex-wrap:nowrap;justify-content:flex-end}'
      + '#tab-bots .bot-svc-actions button{height:30px;min-height:30px;padding:0 11px;font-size:12px;white-space:nowrap}'
      + '#tab-bots .bot-svc-meta{display:flex;align-items:center;flex-wrap:wrap;gap:4px 8px;font-size:11px;line-height:1.5;color:#64748b}'
      + '#tab-bots .bot-svc-url{font-family:ui-monospace,SFMono-Regular,Consolas,monospace;color:#475569;word-break:break-all}'
      + '#tab-bots .bot-cap-panel{display:grid;gap:9px;margin-top:4px;padding:10px 12px;border:1px solid #e6ecf5;border-radius:8px;background:#f8fafc}'
      + '#tab-bots .bot-cap-panel-dim{display:flex;align-items:center;gap:8px}'
      + '#tab-bots .bot-cap-panel-err{display:flex;align-items:center;flex-wrap:wrap;gap:6px 8px;border-color:#fde6c4;background:#fffaf2}'
      + '#tab-bots .bot-cap-err-text{font-size:12px;color:#7c4a03;word-break:break-word}'
      + '#tab-bots .bot-cap-head{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:6px 12px;padding-bottom:7px;border-bottom:1px solid #e6ecf5}'
      + '#tab-bots .bot-cap-head-left{display:flex;align-items:center;gap:7px}'
      + '#tab-bots .bot-cap-title{font-size:11px;font-weight:700;color:#334155}'
      + '#tab-bots .bot-cap-tag-ok{background:#e8f7ef;color:#15803d}'
      + '#tab-bots .bot-cap-head-meta{display:flex;align-items:center;flex-wrap:wrap;gap:4px 7px;font-size:11px;color:#64748b}'
      + '#tab-bots .bot-cap-grid{display:grid;grid-template-columns:64px minmax(0,1fr);gap:8px 12px;align-items:start}'
      + '#tab-bots .bot-cap-label{font-size:11px;font-weight:600;color:#64748b;line-height:22px;white-space:nowrap}'
      + '#tab-bots .bot-cap-chips{display:flex;flex-wrap:wrap;gap:6px}'
      + '#tab-bots .bot-cap-chip{display:inline-flex;align-items:center;gap:5px;padding:2px 8px;border-radius:999px;font-size:11px;font-weight:600;line-height:1.5;white-space:nowrap;border:1px solid transparent}'
      + '#tab-bots .bot-cap-dot{width:6px;height:6px;border-radius:999px;background:currentColor;flex:0 0 6px}'
      + '#tab-bots .bot-cap-chip-ok{background:#ecfdf5;border-color:#d1fae5;color:#15803d}'
      + '#tab-bots .bot-cap-chip-warn{background:#fff7ed;border-color:#fed7aa;color:#9a5b00}'
      + '#tab-bots .bot-cap-chip-err{background:#fef2f2;border-color:#fecaca;color:#b91c1c}'
      + '#tab-bots .bot-cap-chip-info{background:#eff6ff;border-color:#bfdbfe;color:#1d4ed8}'
      + '#tab-bots .bot-cap-images{display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:6px;min-width:0}'
      + '#tab-bots .bot-cap-img{display:grid;gap:3px;min-width:0;padding:6px 9px;border:1px solid #e2e8f0;border-radius:7px;background:#fff}'
      + '#tab-bots .bot-cap-img-main{display:flex;align-items:center;gap:6px;flex-wrap:wrap;min-width:0}'
      + '#tab-bots .bot-cap-img-name{font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:11px;font-weight:600;color:#1e293b;margin-right:auto;min-width:0;overflow-wrap:anywhere}'
      + '#tab-bots .bot-cap-img-act{flex:0 0 auto}'
      + '#tab-bots .bot-cap-btn{height:24px;min-height:24px;padding:0 9px;font-size:11px;border-radius:6px;white-space:nowrap}'
      + '#tab-bots .bot-cap-btn:disabled{opacity:.6;cursor:not-allowed}'
      + '#tab-bots .bot-cap-env{display:flex;flex-wrap:wrap;gap:6px 14px;align-items:flex-start;min-width:0}'
      + '#tab-bots .bot-cap-env-item{display:grid;gap:3px;min-width:0;max-width:100%}'
      + '#tab-bots .bot-cap-env-main{display:flex;align-items:center;gap:6px;flex-wrap:wrap}'
      + '#tab-bots .bot-cap-detail{font-size:11px;line-height:1.4;color:#9a5b00;max-width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-cap-note{font-size:11px;color:#64748b;padding-top:4px;border-top:1px dashed #e2e8f0}'
      + '@media (max-width:760px){#tab-bots .bot-svc-head{flex-direction:column}#tab-bots .bot-svc-actions{flex-wrap:wrap;justify-content:flex-start}#tab-bots .bot-cap-grid{grid-template-columns:1fr;gap:4px}#tab-bots .bot-cap-images{grid-template-columns:1fr}}'
      + '#tab-bots .bot-node-enroll{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:8px;align-items:center}'
      + '#tab-bots .bot-node-enroll button{height:36px;min-height:36px;padding:0 14px;font-size:12px;white-space:nowrap}'
      + '#tab-bots .bot-node-code-out{display:flex;align-items:center;gap:8px;flex-wrap:wrap}'
      + '#tab-bots .bot-node-code-out[hidden]{display:none}'
      + '#tab-bots .bot-node-code-row{display:inline-flex;align-items:center;gap:8px;flex:1 1 240px;min-width:0;max-width:420px}'
      + '#tab-bots .bot-node-code-row input:not([type=checkbox]):not([type=radio]){flex:1 1 180px;width:auto;min-width:0;height:32px;min-height:32px;margin:0;padding:0 10px;border:1px solid #cbd5e1;border-radius:7px;background:#eef5ff;color:#1d4ed8;font:700 13px/1.4 Consolas,monospace;letter-spacing:.08em}'
      + '#tab-bots .bot-node-code-copy{height:32px;min-height:32px;padding:0 12px;font-size:12px;white-space:nowrap;flex:0 0 auto}'
      /* Docker service sections mount here as cards that match the rest of the page. */
      + '#tab-bots #botDesktopHost{display:grid;gap:14px}'
      + '#tab-bots #botDesktopHost > section{display:grid;gap:12px;align-content:start;padding:15px 17px;border:1px solid #e4e9f2;border-radius:10px;background:#fff;box-shadow:0 6px 18px rgba(23,34,54,.035)}'
      + '#tab-bots #botDesktopHost > section > h3{margin:0;padding:0;font-size:14px;font-weight:600;color:#172033;line-height:1.3}'
      + '#tab-bots #botDesktopHost > section > h3::before{content:"";display:inline-block;width:6px;height:6px;margin-right:7px;border-radius:999px;background:#2563eb;vertical-align:middle}'
      + '#tab-bots #botDesktopHost > section > h3 + p{padding-bottom:11px;border-bottom:1px solid #eef2f7}'
      + '#tab-bots #desktopHint,#tab-bots #desktopAssignHint,#tab-bots #desktopRunHint{margin:0;font-size:11px;line-height:1.5;color:#64748b}'
      /* Status strip: the four numbers an admin checks first. */
      + '#tab-bots .bot-stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:10px}'
      + '#tab-bots .bot-stat{display:grid;gap:2px;align-content:start;min-width:0;padding:11px 13px;border:1px solid #e4e9f2;border-radius:10px;background:linear-gradient(180deg,#fff,#fbfcfe)}'
      + '#tab-bots .bot-stat-label{font-size:10px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:#64748b}'
      + '#tab-bots .bot-stat-value{min-height:1.3em;font-size:15px;font-weight:700;color:#172033;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'
      + '#tab-bots .bot-stat-value.bot-stat-ok{color:#15803d}'
      + '#tab-bots .bot-stat-value.bot-stat-warn{color:#9a6700}'
      + '#tab-bots .bot-stat-value.bot-stat-info{color:#1d4ed8}'
      + '#tab-bots .bot-stat-sub{font-size:10px;color:#94a3b8;min-height:1.2em}'
      /* Section groups and the icon that leads each card head. */
      + '#tab-bots .bot-group{margin:4px 2px -4px;font-size:10px;font-weight:700;letter-spacing:.1em;text-transform:uppercase;color:#94a3b8}'
      + '#tab-bots .bot-sec-icon{display:inline-flex;align-items:center;justify-content:center;width:30px;height:30px;flex:0 0 30px;border-radius:9px;background:#eef5ff;border:1px solid #dbe7ff;color:#1d4ed8}'
      + '#tab-bots .bot-sec-icon svg{width:16px;height:16px;stroke:currentColor;fill:none;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}'
      + '#tab-bots .bot-section > .item-head{align-items:center}'
      + '#tab-bots .bot-section > .item-head > div{min-width:0;flex:1}'
      + '#tab-bots .bot-form-3{grid-template-columns:repeat(3,minmax(0,1fr))}'
      + '@media (max-width:1080px){#tab-bots .bot-llm-roles-head,#tab-bots .bot-llm-role{grid-template-columns:minmax(6em,.7fr) minmax(0,1fr) minmax(0,1.3fr)}#tab-bots .bot-llm-roles-head span:last-child{display:none}#tab-bots .bot-llm-role .bot-llm-role-blank{display:none}#tab-bots .bot-llm-role .bot-llm-role-vision{grid-column:1/-1;grid-row:2;justify-content:flex-start}}'
      + '@media (max-width:860px){#tab-bots .bot-stats{grid-template-columns:repeat(2,minmax(0,1fr))}#tab-bots .bot-form-3{grid-template-columns:1fr}#tab-bots .bot-form,#tab-bots .bot-split,#tab-bots .bot-llm-grid,.bot-modal .bot-llm-grid,#tab-bots .bot-llm-role{grid-template-columns:1fr}#tab-bots .bot-fields{grid-template-columns:1fr 1fr}#tab-bots .bot-llm-roles-head{display:none}#tab-bots .bot-llm-role .bot-llm-role-name{grid-column:1/-1}#tab-bots .bot-llm-role .bot-llm-role-vision{grid-column:1/-1;grid-row:auto;justify-content:flex-start}#tab-bots .bot-llm-row{grid-template-columns:auto minmax(0,1fr) auto}#tab-bots .bot-llm-tags{grid-column:2;grid-row:2;margin-left:0;flex-wrap:wrap}}'
      + '@media (max-width:760px){#tab-bots .bot-card-meta{grid-template-columns:minmax(0,1fr)}#tab-bots .bot-card-instance{grid-column:auto}#tab-bots .bot-fields{grid-template-columns:1fr}#tab-bots .bot-node-row{grid-template-columns:auto minmax(0,1fr)}#tab-bots .bot-node-row>.bot-actions{grid-column:2;justify-content:flex-start}#tab-bots .bot-node-enroll{grid-template-columns:1fr}#tab-bots .bot-node-enroll button{justify-self:start}}'
      + '</style>'
      + '<div class="bot-page">'
      + '<div class="bot-stats">'
      + '<div class="bot-stat"><span class="bot-stat-label" id="botStatConnLabel"></span><span class="bot-stat-value" id="botStatConn"></span></div>'
      + '<div class="bot-stat"><span class="bot-stat-label" id="botStatLLMLabel"></span><span class="bot-stat-value" id="botStatLLM"></span></div>'
      + '<div class="bot-stat"><span class="bot-stat-label" id="botStatAccessLabel"></span><span class="bot-stat-value" id="botStatAccess"></span></div>'
      + '<div class="bot-stat"><span class="bot-stat-label" id="botStatBotsLabel"></span><span class="bot-stat-value" id="botStatBots"></span><span class="bot-stat-sub" id="botStatBotsSub"></span></div>'
      + '</div>'
      + '<p class="bot-group" id="botGroupRuntime"></p>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + secIcon('llm') + '<div><h3 class="item-title" id="botLLMTitle"></h3>'
      + '<p class="item-meta" id="botLLMHint"></p></div><span class="badge" id="botLLMBadge"></span></div>'
      + '<div id="botLLMList" class="bot-llm-list"></div>'
      + '<div id="botLLMRoles" class="bot-llm-roles"></div>'
      + '<div id="botLLMPModal" class="bot-modal-overlay" hidden>'
      + '<div class="bot-modal" role="dialog" aria-modal="true" aria-labelledby="botLLMPModalTitle">'
      + '<div class="bot-modal-head"><h4 id="botLLMPModalTitle"></h4>'
      + '<button type="button" class="bot-modal-close" id="botLLMPClose" aria-label="close">\u00d7</button></div>'
      + '<div class="bot-modal-body"><div class="bot-llm-grid">'
      + '<div class="bot-field bot-field-wide"><label id="botLLMPAuthLabel" for="botLLMPAuth">服务商类型 / 认证方式</label>'
      + '<select id="botLLMPAuth"></select></div>'
      + '<div class="bot-field"><label id="botLLMPNameLabel" for="botLLMPName"></label><input id="botLLMPName" autocomplete="off"></div>'
      + '<div class="bot-field"><label id="botLLMPProtocolLabel" for="botLLMPProtocol"></label><select id="botLLMPProtocol">'
      + '<option value="openai">OpenAI</option><option value="anthropic">Anthropic</option><option value="google_interactions">Google Interactions</option></select></div>'
      + '<div class="bot-field bot-field-wide"><label id="botLLMPUrlLabel" for="botLLMPUrl"></label><input id="botLLMPUrl" autocomplete="off" spellcheck="false"></div>'
      + '<div class="bot-field"><div class="bot-field-head"><label id="botLLMPModelLabel" for="botLLMPModel"></label>'
      + '<button type="button" class="bot-llm-fetch" id="botLLMPFetch"></button></div>'
      + '<input id="botLLMPModel" list="botLLMPModelList" autocomplete="off" spellcheck="false">'
      + '<datalist id="botLLMPModelList"></datalist>'
      + '<p class="bot-field-note" id="botLLMPModelsStatus"></p></div>'
      + '<div class="bot-field" id="botLLMPKeyField"><label id="botLLMPKeyLabel" for="botLLMPKey"></label><input id="botLLMPKey" type="password" autocomplete="new-password">'
      + '<p class="bot-field-note" id="botLLMPKeyHint"></p></div>'
      + '<div class="bot-field bot-field-wide" id="botLLMPOAuthPanel" hidden>'
      + '<div role="radiogroup" aria-label="凭据获取方式" style="display:flex;gap:16px;align-items:center;margin-bottom:10px;font-size:13px;">'
      + '<label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer;margin:0;font-weight:500;text-transform:none;letter-spacing:0;">'
      + '<input type="radio" name="botLLMPOAuthMode" id="botLLMPOAuthModeLogin" value="login" checked style="width:auto;min-height:0;margin:0;"> OAuth 登录</label>'
      + '<label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer;margin:0;font-weight:500;text-transform:none;letter-spacing:0;">'
      + '<input type="radio" name="botLLMPOAuthMode" id="botLLMPOAuthModeManual" value="manual" style="width:auto;min-height:0;margin:0;"> 手工输入 Token</label>'
      + '</div>'
      + '<div id="botLLMPOAuthLoginBox">'
      + '<div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap;">'
      + '<button type="button" class="btn-primary" id="botLLMPOAuthStart">发起 OAuth 登录</button>'
      + '<span class="bot-field-note" id="botLLMPOAuthStatus" style="margin:0;"></span>'
      + '</div>'
      + '<div id="botLLMPOAuthCodeRow" style="display:none;gap:8px;margin-top:8px;">'
      + '<input id="botLLMPOAuthCode" placeholder="粘贴浏览器跳转后的完整回调 URL 或授权码" autocomplete="off" style="flex:1;">'
      + '<button type="button" class="btn-secondary" id="botLLMPOAuthSubmit">提交授权码</button>'
      + '</div>'
      + '<div id="botLLMPOAuthModels" style="display:flex;gap:6px;flex-wrap:wrap;margin-top:8px;"></div>'
      + '</div>'
      + '<div id="botLLMPOAuthManualBox" hidden>'
      + '<div class="bot-llm-grid">'
      + '<div class="bot-field"><label for="botLLMPManualAccess">Access Token</label><input id="botLLMPManualAccess" type="password" autocomplete="new-password" placeholder="留空则保持已保存的 Token"></div>'
      + '<div class="bot-field"><label for="botLLMPManualRefresh">Refresh Token（用于自动刷新）</label><input id="botLLMPManualRefresh" type="password" autocomplete="new-password" placeholder="可选，填写后自动刷新到期 Token"></div>'
      + '<div class="bot-field"><label for="botLLMPManualExpires">到期时间戳（Unix 秒，可选）</label><input id="botLLMPManualExpires" type="number" min="0" step="1" placeholder="例如 1800000000"></div>'
      + '<div class="bot-field"><label for="botLLMPManualEmail">账号标识（可选）</label><input id="botLLMPManualEmail" autocomplete="off" placeholder="邮箱或备注"></div>'
      + '</div></div>'
      + '</div>'
      + '</div></div>'
      + '<div class="bot-modal-foot">'
      + '<button type="button" class="btn-secondary" id="botLLMPCancel"></button>'
      + '<button type="button" class="btn-primary" id="botLLMPSave"></button></div>'
      + '</div></div>'
      + '<div class="bot-foot"><div class="bot-actions">'
      + '<button type="button" class="btn-secondary" id="botLLMAdd"></button>'
      + '<button type="button" class="btn-primary" id="botLLMSave"></button></div>'
      + '<p class="bot-status" id="botLLMStatus"></p></div>'
      + '</section>'
      + '<p class="bot-group" id="botGroupAccess"></p>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + secIcon('access') + '<div><h3 class="item-title" id="botAccessTitle"></h3>'
      + '<p class="item-meta" id="botAccessHint"></p></div><span class="badge" id="botAccessBadge"></span></div>'
      + '<label class="bot-toggle" for="botGlobal"><span class="bot-toggle-copy">'
      + '<span class="bot-toggle-title" id="botGlobalLabel"></span>'
      + '<span class="bot-toggle-desc" id="botGlobalHint"></span></span>'
      + '<input id="botGlobal" type="checkbox"></label>'
      + '<div class="bot-global-limit" id="botGlobalLimitRow" hidden>'
      + '<label id="botGlobalLimitLabel" for="botGlobalLimit"></label>'
      + '<input id="botGlobalLimit" type="number" min="0" step="1" inputmode="numeric"></div>'
      + '<div class="bot-global-limit" id="botDefaultLimitRow">'
      + '<label id="botDefaultLimitLabel" for="botDefaultLimit"></label>'
      + '<input id="botDefaultLimit" type="number" min="0" step="1" inputmode="numeric">'
      + '<span class="bot-limit-hint" id="botDefaultLimitHint"></span></div>'
      + '<div class="bot-global-limit" id="botKeepaliveRow">'
      + '<label id="botKeepaliveLabel" for="botKeepaliveMinutes"></label>'
      + '<input id="botKeepaliveMinutes" type="number" min="0" step="1" inputmode="numeric">'
      + '<span class="bot-limit-hint" id="botKeepaliveHint"></span></div>'
      + '<p class="bot-hint" id="botGlobalOn" hidden></p>'
      + '<div class="bot-split" id="botAccessBody">'
      + '<div class="bot-pane" id="botOrgPane"><span class="bot-pane-title" id="botOrgTitle"></span>'
      + '<p class="bot-pane-desc" id="botOrgHint"></p>'
      + '<input id="botOrgFilter" type="search" autocomplete="off">'
      + '<div id="botOrgTree" class="bot-org-tree" role="tree"></div></div>'
      + '<div class="bot-pane"><span class="bot-pane-title" id="botGrantsTitle"></span>'
      + '<p class="bot-pane-desc" id="botGrantsHint"></p>'
      + '<div id="botGrants" class="bot-grant-list"></div></div>'
      + '</div></section>'
      + '<p class="bot-group" id="botGroupDesktop"></p>'
      + '<div id="botDesktopHost"></div>'
      + '<p class="bot-group" id="botGroupBots"></p>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + secIcon('bots') + '<div><h3 class="item-title" id="botListTitle"></h3>'
      + '<p class="item-meta" id="botListHint"></p></div><span class="badge" id="botListBadge"></span></div>'
      + '<div class="bot-list-toolbar"><input id="botListFilter" type="search" autocomplete="off" spellcheck="false">'
      + '<span class="bot-list-count" id="botListCount"></span></div>'
      + '<div id="botList" class="bot-cards"></div></section>'
      + '<div id="botTasksModal" class="bot-modal-overlay" hidden>'
      + '<div class="bot-modal bot-tasks-modal" role="dialog" aria-modal="true" aria-labelledby="botTasksModalTitle">'
      + '<div class="bot-modal-head"><div class="bot-tasks-head-copy"><h4 id="botTasksModalTitle"></h4><span id="botTasksModalSub" class="bot-tasks-sub"></span></div>'
      + '<button type="button" class="bot-modal-close" id="botTasksClose" aria-label="close">\u00d7</button></div>'
      + '<div class="bot-tasks-toolbar">'
      + '<div id="botTasksFilters" class="bot-tasks-filters"></div>'
      + '<button type="button" class="btn-ghost" id="botTasksRefresh"></button></div>'
      + '<div id="botTasksBody" class="bot-tasks-body"></div>'
      + '<div class="bot-tasks-foot">'
      + '<div id="botTasksPager" class="bot-tasks-pager"></div>'
      + '<button type="button" class="btn-secondary" id="botTasksCloseBtn"></button></div>'
      + '</div></div>'
      + '</div>';
    var llmModal = byID('botLLMPModal');
    if (llmModal && document.body && llmModal.parentElement !== document.body) {
      document.querySelectorAll('body > #botLLMPModal').forEach(function (stale) { stale.remove(); });
      document.body.appendChild(llmModal);
    }
    var tasksModal = byID('botTasksModal');
    if (tasksModal && document.body && tasksModal.parentElement !== document.body) {
      document.querySelectorAll('body > #botTasksModal').forEach(function (stale) { stale.remove(); });
      document.body.appendChild(tasksModal);
    }
    byID('botLLMAdd').addEventListener('click', addLLMProvider);
    byID('botLLMSave').addEventListener('click', saveLLM);
    byID('botLLMList').addEventListener('click', onLLMListClick);
    byID('botLLMRoles').addEventListener('change', onLLMRoleChange);
    byID('botLLMRoles').addEventListener('input', onLLMRoleModelEdit);
    byID('botLLMRoles').addEventListener('click', onLLMRoleClick);
    byID('botLLMPClose').addEventListener('click', closeLLMProviderDialog);
    byID('botLLMPCancel').addEventListener('click', closeLLMProviderDialog);
    byID('botLLMPSave').addEventListener('click', saveLLMProviderDialog);
    byID('botLLMPFetch').addEventListener('click', fetchLLMDialogModels);
    byID('botLLMPAuth').addEventListener('change', onBotLLMPAuthChange);
    byID('botLLMPOAuthModeLogin').addEventListener('change', function () { setBotLLMPOAuthMode('login'); });
    byID('botLLMPOAuthModeManual').addEventListener('change', function () { setBotLLMPOAuthMode('manual'); });
    byID('botLLMPOAuthStart').addEventListener('click', startBotLLMPOAuthLogin);
    byID('botLLMPOAuthSubmit').addEventListener('click', submitBotLLMPOAuthCode);
    byID('botLLMPModal').addEventListener('input', onLLMPDialogEdit);
    byID('botLLMPModal').addEventListener('change', onLLMPDialogEdit);
    byID('botLLMPModal').addEventListener('click', onBotLLMPModalOverlayClick);
    document.addEventListener('keydown', onBotLLMPModalKeydown);
    byID('botTasksClose').addEventListener('click', closeBotTasksDialog);
    byID('botTasksCloseBtn').addEventListener('click', closeBotTasksDialog);
    byID('botTasksRefresh').addEventListener('click', function () { loadBotTasks(); });
    byID('botTasksFilters').addEventListener('click', onBotTasksFilterClick);
    byID('botTasksPager').addEventListener('click', onBotTasksPagerClick);
    byID('botTasksModal').addEventListener('click', onBotTasksOverlayClick);
    document.addEventListener('keydown', onBotTasksKeydown);
    byID('botGlobal').addEventListener('change', toggleGlobal);
    byID('botGlobalLimit').addEventListener('change', function () { saveGrantLimit(byID('botGlobalLimit')); });
    byID('botDefaultLimit').addEventListener('change', function () { saveDefaultLimit(byID('botDefaultLimit')); });
    byID('botKeepaliveMinutes').addEventListener('change', function () { saveKeepaliveMinutes(byID('botKeepaliveMinutes')); });
    byID('botGrants').addEventListener('change', function (event) { saveGrantLimit(event && event.target); });
    byID('botOrgFilter').addEventListener('compositionstart', function () { orgState().composing = true; });
    byID('botOrgFilter').addEventListener('compositionend', function () {
      orgState().composing = false;
      onOrgFilter();
    });
    byID('botOrgFilter').addEventListener('input', function (event) {
      if (orgState().composing || (event && event.isComposing)) return;
      onOrgFilter();
    });
    byID('botOrgTree').addEventListener('click', onOrgClick);
    byID('botList').addEventListener('click', onBotListClick);
    byID('botList').addEventListener('change', onBotListChange);
    byID('botListFilter').addEventListener('input', onBotListFilterInput);
    byID('botOrgTree').addEventListener('change', function (event) { saveGrantLimit(event && event.target); });
    if (typeof global.mountBotDesktop === 'function') global.mountBotDesktop();
    applyBotI18n();
  }

  function load() {
    mount();
    if (typeof global.loadBotDesktop === 'function') global.loadBotDesktop();
    var directory = orgState().loaded ? Promise.resolve() : loadDirectory('');
    var settings = api('/api/admin/bots/settings').then(function (view) {
      render(view || {});
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    });
    return Promise.all([settings, directory, loadBotServers()]);
  }

  /* The srv a bot can run on. The list comes from the server, so a card
     never offers a srv the Hub cannot reach. A failure here only hides the
     picker: the rest of the bot list still works. */
  function loadBotServers() {
    return api('/api/admin/bots/servers').then(function (res) {
      var panel = byID('tab-bots');
      if (panel) panel._botServers = res && Array.isArray(res.servers) ? res.servers : [];
      if (panel && panel._botView) renderBots(panel._botView);
    }).catch(function () {
      var panel = byID('tab-bots');
      if (panel) panel._botServers = [];
    });
  }

  function openBotTab() {
    var refresh = orgState().loaded;
    var pending = load();
    if (refresh) return Promise.all([pending, loadDirectory('refresh')]);
    return pending;
  }

  function render(view) {
    var panel = byID('tab-bots');
    if (panel) panel._botView = view;
    setCredState(byID('botAdminState'), !!view.admin_secret_set, text().adminSet, text().adminMissing);
    var access = grantSummary(view);
    renderConnBadge(view);
    renderLLM(view);
    renderAccess(view);
    renderBots(view);
    renderGrants(view, access);
    renderSummary(view);
    renderOrgTree();
  }

  function setCredState(el, set, okLabel, missingLabel) {
    if (!el) return;
    el.className = 'badge ' + (set ? 'ok' : 'warn');
    el.textContent = set ? okLabel : missingLabel;
  }

  /* One pass over the grants: the switch and the list both read it. */
  function grantSummary(view) {
    var grants = view && Array.isArray(view.grants) ? view.grants : [];
    var specific = grants.filter(function (item) { return item.scope !== 'global'; });
    return { grants: grants, specific: specific, everyone: specific.length !== grants.length };
  }

  /* Effective "everyone": a stored global grant, or the default-open state
     when nothing is granted. _botEveryoneOff keeps the admin's local intent
     to restrict while the store still holds no grant. */
  function effectiveEveryone(view) {
    var summary = grantSummary(view || {});
    if (summary.everyone) return true;
    var panel = byID('tab-bots');
    if (panel && panel._botEveryoneOff) return false;
    return summary.grants.length === 0;
  }

  function connState(view) {
    var v = view || {};
    var base = String(v.base_url || '').trim();
    if (!base || !(v.token_set || v.admin_secret_set)) return { level: 'warn', label: text().unconfigured };
    var panel = byID('tab-bots');
    if (panel && panel._botConnOk) return { level: 'ok', label: text().online };
    return { level: 'info', label: text().configured };
  }

  /* Each card head carries its own state, so there is one status surface per fact. */
  function renderConnBadge(view) {
    var conn = connState(view);
    setBadge('botConnBadge', conn.label, conn.level);
  }

  function setBadge(id, value, level) {
    var el = byID(id);
    if (!el) return;
    el.textContent = value;
    el.className = 'badge ' + (level || 'info');
  }

  /* Everyone switch wins: hide the picker rather than offering redundant choices. */
  function renderAccess(view) {
    var everyone = effectiveEveryone(view);
    var specific = grantSummary(view).specific;
    var body = byID('botAccessBody');
    var note = byID('botGlobalOn');
    var orgPane = byID('botOrgPane');
    if (orgPane) orgPane.hidden = everyone;
    else if (body) body.hidden = everyone;
    if (note) note.hidden = !everyone;
    var t = text();
    setBadge('botAccessBadge', everyone ? t.global : specific.length + ' ' + t.countUnit,
      everyone ? 'ok' : 'info');
  }

  /* The strip up top: connection, providers, access scope, bot count. */
  function renderSummary(view) {
    var conn = connState(view);
    var connEl = byID('botStatConn');
    if (connEl) { connEl.textContent = conn.label; connEl.className = 'bot-stat-value bot-stat-' + conn.level; }
    var providers = view && view.llm && Array.isArray(view.llm.providers) ? view.llm.providers.length : 0;
    setLabel('botStatLLM', providers ? String(providers) : text().statLLMEmpty);
    var specific = grantSummary(view).specific;
    setLabel('botStatAccess', effectiveEveryone(view) ? text().global : specific.length + ' ' + text().countUnit);
    var bots = view && Array.isArray(view.bots) ? view.bots : [];
    setLabel('botStatBots', String(bots.length));
    var withDesktop = 0;
    bots.forEach(function (bot) { if (String(bot.desktop_mode || '') !== 'none') withDesktop += 1; });
    setLabel('botStatBotsSub', text().statWithDesktop.replace('{n}', String(withDesktop)));
  }

  function isWholeLimit(n) {
    return typeof n === 'number' && isFinite(n) && Math.floor(n) === n && n <= 9007199254740991;
  }

  function grantLimitInput(item) {
    var value = item.desktop_bot_limit == null || item.desktop_bot_limit === '' ? '' : String(item.desktop_bot_limit);
    return '<label class="bot-grant-limit" title="' + escapeHtml(text().desktopCascade) + '"><span>' + escapeHtml(text().desktopBotsShort) + '</span>'
      + '<input type="number" min="0" step="1" inputmode="numeric" data-grant-limit="' + escapeHtml(item.id) + '"'
      + ' placeholder="' + escapeHtml(text().desktopInherit) + '"'
      + (value !== '' ? ' value="' + escapeHtml(value) + '"' : '')
      + (grantLocked() ? ' disabled' : '')
      + '></label>';
  }

  function renderGlobalLimit(view) {
    var row = byID('botGlobalLimitRow');
    var input = byID('botGlobalLimit');
    if (!row || !input) return;
    var grants = view && Array.isArray(view.grants) ? view.grants : [];
    var current = null;
    grants.forEach(function (item) { if (item.scope === 'global') current = item; });
    row.hidden = !current;
    if (!current) return;
    input.setAttribute('data-grant-limit', current.id);
    var def = view && view.default_desktop_bot_limit;
    input.placeholder = def == null ? text().desktopUnlimited : text().desktopDefaultOf.replace('{n}', String(def));
    input.disabled = grantLocked();
    if (document.activeElement !== input) {
      input.value = current.desktop_bot_limit == null || current.desktop_bot_limit === '' ? '' : String(current.desktop_bot_limit);
    }
  }

  function saveGrantLimit(input) {
    if (!input || !input.getAttribute || grantLocked()) return;
    var id = String(input.getAttribute('data-grant-limit') || '').trim();
    if (!id) return;
    var raw = String(input.value || '').trim();
    var panel = byID('tab-bots');
    var view = panel && panel._botView;
    var current = null;
    (view && Array.isArray(view.grants) ? view.grants : []).forEach(function (item) {
      if (item.id === id) current = item;
    });
    var prev = current && current.desktop_bot_limit != null && current.desktop_bot_limit !== '' ? String(current.desktop_bot_limit) : '';
    var body;
    if (raw === '') body = { desktop_bot_limit: null };
    else if (!/^\d+$/.test(raw) || !isWholeLimit(Number(raw))) {
      input.value = prev;
      showToast(text().desktopLimitBad, 'error');
      return;
    } else body = { desktop_bot_limit: Number(raw) };
    if (raw === '' && prev === '') return;
    if (raw !== '' && String(body.desktop_bot_limit) === prev) {
      if (raw !== prev) input.value = prev;
      return;
    }
    // Show the typed cap immediately. The busy redraw reads this view, and
    // putting the old number back makes a saved cap look discarded.
    var previousLimit = current ? current.desktop_bot_limit : null;
    if (current) current.desktop_bot_limit = body.desktop_bot_limit;
    setGrantBusy(true);
    return api('/api/admin/bots/grants/' + encodeURIComponent(id), {
      method: 'PATCH',
      body: JSON.stringify(body)
    }).then(function () {
      return load();
    }, function (err) {
      if (current) current.desktop_bot_limit = previousLimit;
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  function renderDefaultLimit(view) {
    var input = byID('botDefaultLimit');
    if (!input) return;
    input.placeholder = text().desktopUnlimited;
    input.disabled = grantLocked();
    if (document.activeElement !== input) {
      var value = view && view.default_desktop_bot_limit;
      input.value = value == null || value === '' ? '' : String(value);
    }
  }

  function renderKeepaliveMinutes(view) {
    var input = byID('botKeepaliveMinutes');
    if (!input) return;
    input.placeholder = '120';
    input.disabled = grantLocked();
    if (document.activeElement !== input) {
      var value = view && view.desktop_keepalive_minutes;
      input.value = value == null || value === '' ? '' : String(value);
    }
  }

  /* Blank inherits MaClawSrv's compiled-in 120 minutes; 0 disables. */
  function saveKeepaliveMinutes(input) {
    if (!input || grantLocked()) return;
    var raw = String(input.value || '').trim();
    var panel = byID('tab-bots');
    var view = panel && panel._botView;
    var prev = view && view.desktop_keepalive_minutes != null && view.desktop_keepalive_minutes !== '' ? String(view.desktop_keepalive_minutes) : '';
    var body;
    if (raw === '') body = { desktop_keepalive_minutes: null };
    else if (!/^\d+$/.test(raw) || (Number(raw) !== 0 && (Number(raw) < 10 || Number(raw) > 10080))) {
      input.value = prev;
      showToast(text().keepaliveBad, 'error');
      return;
    } else body = { desktop_keepalive_minutes: Number(raw) };
    if (raw === '' && prev === '') return;
    if (raw !== '' && String(body.desktop_keepalive_minutes) === prev) {
      if (raw !== prev) input.value = prev;
      return;
    }
    var previousMinutes = view ? view.desktop_keepalive_minutes : null;
    if (view) view.desktop_keepalive_minutes = body.desktop_keepalive_minutes;
    setGrantBusy(true);
    return api('/api/admin/bots/settings', {
      method: 'PATCH',
      body: JSON.stringify(body)
    }).then(function () {
      return load();
    }, function (err) {
      if (view) view.desktop_keepalive_minutes = previousMinutes;
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  /* Blank means inherit: the cascade ends at this default, then unlimited. */
  function saveDefaultLimit(input) {
    if (!input || grantLocked()) return;
    var raw = String(input.value || '').trim();
    var panel = byID('tab-bots');
    var view = panel && panel._botView;
    var prev = view && view.default_desktop_bot_limit != null && view.default_desktop_bot_limit !== '' ? String(view.default_desktop_bot_limit) : '';
    var body;
    if (raw === '') body = { default_desktop_bot_limit: null };
    else if (!/^\d+$/.test(raw) || !isWholeLimit(Number(raw))) {
      input.value = prev;
      showToast(text().desktopLimitBad, 'error');
      return;
    } else body = { default_desktop_bot_limit: Number(raw) };
    if (raw === '' && prev === '') return;
    if (raw !== '' && String(body.default_desktop_bot_limit) === prev) {
      if (raw !== prev) input.value = prev;
      return;
    }
    var previousLimit = view ? view.default_desktop_bot_limit : null;
    if (view) view.default_desktop_bot_limit = body.default_desktop_bot_limit;
    setGrantBusy(true);
    return api('/api/admin/bots/settings', {
      method: 'PATCH',
      body: JSON.stringify(body)
    }).then(function () {
      return load();
    }, function (err) {
      if (view) view.default_desktop_bot_limit = previousLimit;
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  function renderGrants(view, access) {
    var summary = access || grantSummary(view);
    var list = byID('botGrants');
    var globalBox = byID('botGlobal');
    renderGlobalLimit(view);
    renderDefaultLimit(view);
    renderKeepaliveMinutes(view);
    /* While a grant request is in flight the switch shows the admin's intent,
       not the server's last known state, so leave it alone until the response lands. */
    if (globalBox && !grantLocked()) globalBox.checked = effectiveEveryone(view);
    if (!list) return;
    if (!summary.specific.length) {
      list.innerHTML = summary.grants.length ? '' : '<p class="bot-empty">' + escapeHtml(text().grantEmpty) + '</p>';
      return;
    }
    list.innerHTML = summary.specific.map(function (item) {
      return '<div class="bot-grant">'
        + '<span class="bot-grant-kind">' + escapeHtml(item.scope === 'user' ? text().user : text().department) + '</span>'
        + '<span class="bot-grant-name">' + escapeHtml(grantTargetLabel(item)) + '</span>'
        + grantLimitInput(item)
        + '<button type="button" class="btn-danger" data-grant-delete="' + escapeHtml(item.id) + '"' + (grantLocked() ? ' disabled' : '') + '>'
        + escapeHtml(text().remove) + '</button></div>';
    }).join('');
    list.querySelectorAll('[data-grant-delete]').forEach(function (button) {
      button.addEventListener('click', function () { deleteGrant(button.getAttribute('data-grant-delete')); });
    });
  }

  function grantTargetLabel(item) {
    if (!item) return '';
    if (item.scope === 'department') return deptPath(item.target_id) || item.target_id || '';
    if (item.scope === 'user') return userLabel(item.target_id) || item.target_id || '';
    return item.target_id || '';
  }

  function setGrantBusy(busy) {
    var panel = byID('tab-bots');
    if (panel) panel._botGrantBusy = !!busy;
    var globalBox = byID('botGlobal');
    if (globalBox) globalBox.disabled = !!busy;
    renderOrgTree();
    var panelView = panel && panel._botView;
    if (panelView) renderGrants(panelView);
  }

  function grantLocked() {
    var panel = byID('tab-bots');
    return !!(panel && panel._botGrantBusy);
  }

  function toggleGlobal() {
    var box = byID('botGlobal');
    if (!box || grantLocked()) return;
    var panel = byID('tab-bots');
    var view = panel && panel._botView;
    var grants = view && Array.isArray(view.grants) ? view.grants : [];
    var current = null;
    grants.forEach(function (item) { if (item.scope === 'global') current = item; });
    if (box.checked) {
      if (panel) panel._botEveryoneOff = false;
      if (current || !grants.length) {
        /* Already stored, or the default-open state needs no grant at all. */
        if (view) render(view);
        return;
      }
      setGrantBusy(true);
      return api('/api/admin/bots/grants', { method: 'POST', body: JSON.stringify({ scope: 'global' }) }).then(load).catch(function (err) {
        box.checked = false;
        showToast(messageOf(err), 'error');
      }).then(function () { setGrantBusy(false); });
    }
    /* Restricting: the picker opens over the default-open state even when
       nothing is stored yet, so a first grant can be added. */
    if (panel) panel._botEveryoneOff = true;
    if (!current) {
      if (view) render(view);
      return;
    }
    setGrantBusy(true);
    return api('/api/admin/bots/grants/' + encodeURIComponent(current.id), { method: 'DELETE' }).then(load).catch(function (err) {
      if (panel) panel._botEveryoneOff = false;
      box.checked = true;
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  function orgState() {
    var panel = byID('tab-bots');
    if (!panel._org) {
      panel._org = {
        seq: 0,
        tree: null,
        usersByEmail: {},
        usersById: {},
        members: {},
        memberLoads: {},
        loadingMembers: {},
        expanded: {},
        filter: '',
        error: '',
        loading: false,
        loaded: false,
        searching: false,
        searchLimited: false,
        searchToken: 0,
        searchTimer: 0,
        renderQueued: false,
        promise: null,
        memberFailed: {},
        collapsed: {}
      };
    }
    return panel._org;
  }

  function normalizeOrgTree(nodes, ancestry, depth) {
    var path = ancestry || {};
    var current = depth || 0;
    if (current > 24) return [];
    return (Array.isArray(nodes) ? nodes : []).reduce(function (out, node) {
      if (!node || typeof node !== 'object') return out;
      var id = String(node.id || '').trim();
      if (!id || path[id]) return out;
      var next = {};
      Object.keys(path).forEach(function (key) { next[key] = true; });
      next[id] = true;
      out.push({
        id: id,
        name: String(node.name || id).trim() || id,
        children: normalizeOrgTree(node.children, next, current + 1)
      });
      return out;
    }, []);
  }

  function indexOrgUsers(users) {
    var org = orgState();
      org.usersByEmail = {};
      org.usersById = {};
      org.hitQuery = '';
      org.hitCache = null;
    (users || []).forEach(function (user) {
      if (!user) return;
      var id = String(user.id || '').trim();
      if (!id) return;
      org.usersById[id] = user;
      [user.email].concat(user.emails || [], user.phone ? [user.phone] : [], user.phones || []).forEach(function (email) {
        var key = String(email || '').trim().toLowerCase();
        if (key && !org.usersByEmail[key]) org.usersByEmail[key] = user;
      });
    });
  }

  function userLabel(userId) {
    var user = orgState().usersById[String(userId || '')];
    if (!user) return '';
    return String(user.email || user.phone || user.id || '').trim();
  }

  function findDept(nodes, id, prefix) {
    var want = String(id || '');
    for (var i = 0; i < (nodes || []).length; i += 1) {
      var name = nodes[i].name || nodes[i].id;
      var path = prefix ? prefix + ' / ' + name : name;
      if (nodes[i].id === want) return path;
      var child = findDept(nodes[i].children, want, path);
      if (child) return child;
    }
    return '';
  }

  function deptPath(id) {
    return findDept(orgState().tree || [], id, '');
  }

  function flattenDepts(nodes, prefix, out) {
    (nodes || []).forEach(function (node) {
      var name = node.name || node.id;
      var path = prefix ? prefix + ' / ' + name : name;
      out.push({ id: node.id, label: path });
      flattenDepts(node.children, path, out);
    });
  }

  global.botOrgChoices = function () {
    var org = orgState();
    var departments = [];
    flattenDepts(org.tree || [], '', departments);
    var users = Object.keys(org.usersById || {}).map(function (id) {
      var user = org.usersById[id];
      return { id: id, label: String((user && (user.email || user.phone)) || id) };
    });
    users.sort(function (a, b) { return a.label.localeCompare(b.label); });
    return { ready: !!org.loaded, departments: departments, users: users };
  };

  function grantFor(scope, targetId) {
    var panel = byID('tab-bots');
    var grants = panel && panel._botView && Array.isArray(panel._botView.grants) ? panel._botView.grants : [];
    var want = String(targetId || '');
    for (var i = 0; i < grants.length; i += 1) {
      if (grants[i].scope === scope && String(grants[i].target_id || '') === want) return grants[i];
    }
    return null;
  }

  function loadDirectory(mode) {
    var org = orgState();
    var refresh = mode === 'refresh';
    var reload = mode === 'reload';
    if (!refresh && !reload && org.promise) return org.promise;
    org.seq += 1;
    var seq = org.seq;
    org.loading = true;
    if (reload || refresh) {
      org.members = {};
      org.memberLoads = {};
      org.loadingMembers = {};
      org.memberFailed = {};
    }
    if (reload) {
      org.loaded = false;
      org.tree = null;
      org.error = '';
    }
    if (!org.loaded) renderOrgTree();
    var usersFailed = false;
    org.promise = Promise.all([
      api('/api/admin/security/groups'),
      api('/api/admin/users').then(function (data) { return data || { users: [] }; }, function () {
        usersFailed = true;
        return { users: [] };
      })
    ]).then(function (results) {
      if (org.seq !== seq) return;
      var treeData = results[0] || {};
      var userData = results[1] || {};
      var tree = treeData.tree;
      org.tree = normalizeOrgTree(Array.isArray(tree) ? tree : (tree ? [tree] : []));
      indexOrgUsers(userData.users || []);
      org.loaded = true;
      org.error = '';
      if (usersFailed) showToast(text().orgUsersFailed, 'error');
      var open = Object.keys(org.expanded).filter(function (id) {
        return org.expanded[id] && findDept(org.tree, id, '');
      });
      if (!open.length && org.tree[0]) {
        org.expanded[org.tree[0].id] = true;
        open = [org.tree[0].id];
      }
      return Promise.all(open.slice(0, 30).map(function (id) { return loadMembers(id); }));
    }).catch(function (err) {
      if (org.seq !== seq) return;
      if (org.tree && org.tree.length) showToast(messageOf(err), 'error');
      else {
        org.tree = [];
        org.loaded = true;
        org.error = messageOf(err);
      }
    }).then(function () {
      if (org.seq !== seq) return;
      org.loading = false;
      renderOrgTree();
      notifyDirectory();
      var panel = byID('tab-bots');
      if (panel && panel._botView) {
        renderGrants(panel._botView);
        renderBots(panel._botView);
      }
      var query = String(org.filter || '').trim().toLowerCase();
      if (query) return searchMembers(query);
    });
    return org.promise;
  }

  function resolveMember(email) {
    var raw = String(email || '').trim();
    var key = raw.toLowerCase();
    if (!key) return null;
    var user = orgState().usersByEmail[key];
    return {
      email: raw,
      userId: user ? String(user.id || '').trim() : '',
      label: user ? (userLabel(user.id) || raw) : raw
    };
  }

  function loadMembers(groupId) {
    var org = orgState();
    var id = String(groupId || '').trim();
    if (!id) return Promise.resolve();
    if (org.members[id]) return Promise.resolve(org.members[id]);
    if (org.memberLoads[id]) return org.memberLoads[id];
    var seq = org.seq;
    org.loadingMembers[id] = true;
    delete org.memberFailed[id];
    var pending = api('/api/admin/security/groups/' + encodeURIComponent(id) + '/members').then(function (data) {
      if (org.seq !== seq) return;
      var seen = {};
      org.members[id] = (data && data.members || []).map(resolveMember).filter(function (member) {
        if (!member) return false;
        var key = member.email.toLowerCase();
        if (seen[key]) return false;
        seen[key] = true;
        return true;
      });
    }).catch(function () {
      if (org.seq !== seq) return;
      org.memberFailed[id] = true;
    }).then(function () {
      if (org.seq !== seq) return;
      delete org.loadingMembers[id];
      delete org.memberLoads[id];
      scheduleOrgRender();
    });
    org.memberLoads[id] = pending;
    return pending;
  }

  function namePrefix(node, query) {
    return String(node && (node.name || node.id) || '').toLowerCase().indexOf(query) === 0;
  }

  function shouldScanMembers(query) {
    if (!query) return false;
    if (query.length >= 2) return true;
    return /[\u3400-\u9fff]/.test(query);
  }

  function scanPlan(query) {
    if (!shouldScanMembers(query)) return [];
    var prefixHit = false;
    function mark(nodes) {
      (nodes || []).forEach(function (node) {
        if (!node || prefixHit) return;
        if (namePrefix(node, query)) prefixHit = true;
        else mark(node.children);
      });
    }
    mark(orgState().tree);
    var first = [];
    var rest = [];
    function walk(nodes, underPrefix, underName, depth) {
      (nodes || []).forEach(function (node) {
        if (!node || !node.id) return;
        var label = String(node.name || node.id || '').toLowerCase();
        var named = label.indexOf(query) === 0;
        var contains = label.indexOf(query) >= 0;
        if (prefixHit && (underPrefix || named)) (contains || underName ? first : rest).push(node.id);
        walk(node.children, underPrefix || (named && depth > 0), underName || contains, depth + 1);
      });
    }
    walk(orgState().tree, false, false, 0);
    return first.concat(rest);
  }

  function idsToScan(query) {
    var org = orgState();
    var windowIds = org.scanWindow;
    return scanPlan(query).filter(function (id) {
      if (org.members[id]) return false;
      return !windowIds || !!windowIds[id];
    });
  }

  function rememberScan(query) {
    var org = orgState();
    var plan = scanPlan(query);
    var windowIds = {};
    plan.slice(0, 80).forEach(function (id) { windowIds[id] = true; });
    org.scanWindow = windowIds;
    org.searchLimited = plan.length > 80;
  }

  function onOrgFilter() {
    var org = orgState();
    var input = byID('botOrgFilter');
    var next = input && input.value || '';
    var query = String(next).trim().toLowerCase();
    var previous = String(org.filter || '').trim().toLowerCase();
    org.filter = next;
    org.searchToken += 1;
    if (!query) {
      if (previous && org.expandedBeforeSearch) org.expanded = org.expandedBeforeSearch;
      org.expandedBeforeSearch = null;
      org.collapsed = {};
      org.scanWindow = null;
      org.searchLimited = false;
    } else if (!previous) {
      org.expandedBeforeSearch = Object.assign({}, org.expanded);
      org.collapsed = {};
    }
    if (query) rememberScan(query);
    org.searching = !!(query && idsToScan(query).length);
    renderOrgTree();
    if (!query) {
      if (org.searchTimer) clearTimeout(org.searchTimer);
      org.searchTimer = 0;
      return;
    }
    scheduleMemberSearch();
  }

  function scheduleMemberSearch() {
    var org = orgState();
    if (org.searchTimer) clearTimeout(org.searchTimer);
    org.searchTimer = setTimeout(function () {
      org.searchTimer = 0;
      searchMembers(String(org.filter || '').trim().toLowerCase());
    }, 200);
  }

  function searchMembers(query) {
    var org = orgState();
    org.searchToken += 1;
    var token = org.searchToken;
    if (!query) {
      org.searching = false;
      renderOrgTree();
      return Promise.resolve();
    }
    if (!org.scanWindow) rememberScan(query);
    org.searchLimited = scanPlan(query).length > 80;
    var queue = idsToScan(query);
    if (!queue.length) {
      org.searching = false;
      renderOrgTree();
      return Promise.resolve();
    }
    org.searching = true;
    var cursor = 0;
    var limit = 80;
    function pump() {
      if (token !== org.searchToken) return Promise.resolve();
      if (cursor >= queue.length) return Promise.resolve();
      if (cursor >= limit) {
        org.searchLimited = true;
        return Promise.resolve();
      }
      var id = queue[cursor];
      cursor += 1;
      return loadMembers(id).then(pump);
    }
    var jobs = [];
    for (var n = 0; n < 4; n += 1) jobs.push(pump());
    return Promise.all(jobs).then(function () {
      if (token !== org.searchToken) return;
      org.searching = false;
      renderOrgTree();
    });
  }

  function scheduleOrgRender() {
    var org = orgState();
    if (org.renderQueued) return;
    org.renderQueued = true;
    Promise.resolve().then(function () {
      org.renderQueued = false;
      renderOrgTree();
    });
  }

  function accountMatches(user, member, query) {
    if (!query) return true;
    var emails = [];
    var phones = [];
    var id = '';
    if (user) {
      if (user.email) emails.push(user.email);
      if (user.emails) emails = emails.concat(user.emails);
      if (user.phone) phones.push(user.phone);
      if (user.phones) phones = phones.concat(user.phones);
      id = String(user.id || '');
    }
    if (member) {
      if (member.email) emails.push(member.email);
      if (!id && member.userId) id = String(member.userId);
    }
    if (id && id.toLowerCase() === query) return true;
    var phoneQuery = query.replace(/[\s+\-().]/g, '');
    var queryDigits = /^\d{4,}$/.test(phoneQuery) ? phoneQuery : '';
    var i;
    for (i = 0; i < phones.length; i += 1) {
      var phone = String(phones[i] || '').trim().toLowerCase();
      if (!phone || !queryDigits) continue;
      if (phone.replace(/\D/g, '').indexOf(queryDigits) >= 0) return true;
    }
    for (i = 0; i < emails.length; i += 1) {
      var email = String(emails[i] || '').trim().toLowerCase();
      if (!email) continue;
      if (email.indexOf(query) === 0) return true;
      var at = email.indexOf('@');
      var local = at >= 0 ? email.slice(0, at) : email;
      if (local && local.indexOf(query) === 0) return true;
    }
    return false;
  }

  function memberMatches(member, query) {
    if (!query) return true;
    var user = member && member.userId ? orgState().usersById[member.userId] : null;
    return accountMatches(user, member, query);
  }

  function matchedContact(user, query) {
    var emails = [user && user.email].concat(user && user.emails || []);
    var phones = [user && user.phone].concat(user && user.phones || []);
    var i;
    for (i = 0; i < emails.length; i += 1) {
      var email = String(emails[i] || '').trim();
      if (email && accountMatches({ email: email }, null, query)) return email;
    }
    for (i = 0; i < phones.length; i += 1) {
      var phone = String(phones[i] || '').trim();
      if (phone && accountMatches({ phone: phone }, null, query)) return phone;
    }
    return '';
  }

  function directoryHits(query) {
    var org = orgState();
    if (!shouldScanMembers(query)) return [];
    if (org.hitQuery === query && org.hitCache) return org.hitCache;
    var hits = Object.keys(org.usersById).filter(function (id) {
      return accountMatches(org.usersById[id], null, query);
    }).map(function (id) {
      var user = org.usersById[id];
      var primary = userLabel(id) || id;
      var matched = matchedContact(user, query);
      var label = matched && matched.toLowerCase() !== primary.toLowerCase() ? primary + ' / ' + matched : primary;
      return {
        email: String((user && (user.email || user.phone)) || ''),
        userId: id,
        label: label
      };
    }).sort(function (a, b) { return a.label.localeCompare(b.label); });
    org.hitQuery = query;
    org.hitCache = hits;
    return hits;
  }

  function renderDirectoryHits(query, treeHtml) {
    var hits = directoryHits(query).filter(function (member) {
      return treeHtml.indexOf('data-org-add-user="' + member.userId + '"') === -1;
    });
    if (!hits.length) return '';
    var more = hits.length > 50;
    return '<div class="bot-org-status">' + escapeHtml(text().orgMatchUsers) + '</div>'
      + hits.slice(0, 50).map(function (member) { return renderUserRow(member, 0); }).join('')
      + (more ? '<div class="bot-org-status">' + escapeHtml(text().orgMatchLimited) + '</div>' : '');
  }

  function nodeMatches(node, query) {
    if (!query) return true;
    if (String(node.name || node.id || '').toLowerCase().indexOf(query) >= 0) return true;
    var members = orgState().members[node.id] || [];
    if (members.some(function (member) { return memberMatches(member, query); })) return true;
    return (node.children || []).some(function (child) { return nodeMatches(child, query); });
  }

  function orgAddButton(attr, id, label, granted, title) {
    var caption = granted ? text().orgAdded : label;
    var aria = title ? caption + ' ' + title : caption;
    return '<button type="button" class="btn-secondary bot-org-add" ' + attr + '="' + escapeHtml(id) + '" aria-label="' + escapeHtml(aria) + '"'
      + ((granted || grantLocked()) ? ' disabled' : '') + '>' + escapeHtml(caption) + '</button>';
  }

  function renderUserRow(member, pad) {
    var grant = member.userId ? grantFor('user', member.userId) : null;
    var action = member.userId
      ? orgAddButton('data-org-add-user', member.userId, text().orgAddUser, !!grant, member.label)
      : '<span class="bot-org-meta">' + escapeHtml(text().orgNoAccount) + '</span>';
    return '<div class="bot-org-row bot-org-user" role="treeitem" style="padding-left:' + String(30 + pad) + 'px">'
      + '<span class="bot-org-name">' + escapeHtml(member.label) + '</span>' + (grant ? grantLimitInput(grant) : '') + action + '</div>';
  }

  function revealForFilter() {
    var org = orgState();
    var query = String(org.filter || '').trim().toLowerCase();
    if (!query) return;
    var scan = shouldScanMembers(query);
    var queued = org.scanWindow || {};
    function walk(nodes, underName, depth) {
      (nodes || []).forEach(function (node) {
        if (!node || !node.id) return;
        var named = namePrefix(node, query);
        var show = named || underName || (scan && nodeMatches(node, query));
        var known = !!org.members[node.id] || !!queued[node.id] || !!org.loadingMembers[node.id];
        if (!org.collapsed[node.id] && show && (known || named)) org.expanded[node.id] = true;
        walk(node.children, underName || (named && depth > 0), depth + 1);
      });
    }
    walk(org.tree, false, 0);
  }

  function renderOrgNodes(nodes, depth, query, ancestorNamed) {
    return (nodes || []).map(function (node) {
      return renderOrgNode(node, depth, query, ancestorNamed);
    }).join('');
  }

  function renderOrgNode(node, depth, query, ancestorNamed) {
    if (!node) return '';
    var selfNamed = !query || String(node.name || node.id || '').toLowerCase().indexOf(query) >= 0;
    var named = !!ancestorNamed || selfNamed;
    if (query && !named && !nodeMatches(node, query)) return '';
    var org = orgState();
    var expanded = !!org.expanded[node.id];
    var pad = depth * 16;
    var nameMatches = named;
    var deptGrant = grantFor('department', node.id);
    var html = '<div class="bot-org-row" role="treeitem" data-org-toggle="' + escapeHtml(node.id) + '" aria-expanded="' + (expanded ? 'true' : 'false') + '" style="padding-left:' + String(8 + pad) + 'px">'
      + '<button type="button" class="bot-org-toggle" data-org-toggle="' + escapeHtml(node.id) + '" aria-label="' + escapeHtml(node.name || node.id) + '">'
      + (expanded ? '\u25bc' : '\u25b6') + '</button>'
      + '<span class="bot-org-name">' + escapeHtml(node.name || node.id) + '</span>'
      + (deptGrant ? grantLimitInput(deptGrant) : '')
      + orgAddButton('data-org-add-dept', node.id, text().orgAddDepartment, !!deptGrant, node.name || node.id)
      + '</div>';
    if (!expanded) return html;
    if (org.loadingMembers[node.id] && !org.members[node.id]) {
      html += '<div class="bot-org-status" style="padding-left:' + String(36 + pad) + 'px">' + escapeHtml(text().orgMembersLoading) + '</div>';
    } else if (org.memberFailed[node.id] && !org.members[node.id]) {
      html += '<div class="bot-org-status" style="padding-left:' + String(36 + pad) + 'px">' + escapeHtml(text().orgMembersFailed) + '</div>';
    } else if (org.searching && !org.members[node.id]) {
      html += '<div class="bot-org-status" style="padding-left:' + String(36 + pad) + 'px">' + escapeHtml(text().orgMembersLoading) + '</div>';
    } else {
      var members = (org.members[node.id] || []).filter(function (member) {
        return nameMatches || memberMatches(member, query);
      });
      html += members.map(function (member) { return renderUserRow(member, pad + 16); }).join('');
      if (org.members[node.id] && !members.length && !(node.children && node.children.length) && !query) {
        html += '<div class="bot-org-status" style="padding-left:' + String(36 + pad) + 'px">' + escapeHtml(text().orgNoMembers) + '</div>';
      }
    }
    html += renderOrgNodes(node.children || [], depth + 1, nameMatches ? '' : query, nameMatches);
    return html;
  }

  function notifyDirectory() {
    if (typeof global.refreshBotDesktopTargets === 'function') global.refreshBotDesktopTargets();
  }

  function drawOrg(host, html) {
    if (!host || host._drawn === html) return;
    var top = host.scrollTop || 0;
    host.innerHTML = html;
    host._drawn = html;
    if (top) host.scrollTop = top;
  }

  function renderOrgTree() {
    var host = byID('botOrgTree');
    if (!host) return;
    /* Everyone is enabled: the picker is hidden, so do not build its DOM at all. */
    var body = byID('botAccessBody');
    if (body && body.hidden) return;
    var org = orgState();
    var t = text();
    if (!org.loaded && org.loading) {
      drawOrg(host, '<p class="bot-org-status">' + escapeHtml(t.orgLoading) + '</p>');
      return;
    }
    if (org.error && !(org.tree && org.tree.length)) {
      drawOrg(host, '<p class="bot-org-status">' + escapeHtml(org.error || t.orgFailed) + '</p>'
        + '<button type="button" class="btn-secondary bot-org-add" id="botOrgReload">' + escapeHtml(t.orgReload) + '</button>');
      return;
    }
    if (!org.tree || !org.tree.length) {
      drawOrg(host, '<p class="bot-org-status">' + escapeHtml(t.orgEmpty) + '</p>'
        + '<button type="button" class="btn-secondary bot-org-add" id="botOrgReload">' + escapeHtml(t.orgReload) + '</button>');
      return;
    }
    revealForFilter();
    var query = String(org.filter || '').trim().toLowerCase();
    var html = renderOrgNodes(org.tree, 0, query, false);
    html = renderDirectoryHits(query, html) + html;
    if (!html) {
      var empty = org.searching ? t.orgSearching : (org.searchLimited ? t.orgSearchLimited : t.orgSearchEmpty);
      html = '<p class="bot-org-status">' + escapeHtml(empty) + '</p>';
    } else if (org.searchLimited) {
      html += '<p class="bot-org-status">' + escapeHtml(t.orgSearchLimited) + '</p>';
    }
    drawOrg(host, html);
  }

  function onOrgClick(event) {
    var node = event.target;
    var tree = byID('botOrgTree');
    var action = null;
    var kind = '';
    while (node && node !== tree) {
      /* The per-grant cap input lives inside the toggle row; typing in it
         must not collapse the department. */
      if (node.tagName === 'INPUT' || (node.classList && node.classList.contains('bot-grant-limit'))) return;
      if (node.getAttribute) {
        if (node.getAttribute('data-org-add-dept')) { action = node; kind = 'dept'; break; }
        if (node.getAttribute('data-org-add-user')) { action = node; kind = 'user'; break; }
        if (node.getAttribute('data-org-toggle')) { action = node; kind = 'toggle'; break; }
      }
      if (node.id === 'botOrgReload') { action = node; kind = 'reload'; break; }
      node = node.parentElement;
    }
    if (!action) return;
    if (kind === 'toggle') toggleOrg(action.getAttribute('data-org-toggle'));
    else if (kind === 'dept') addOrgGrant('department', action.getAttribute('data-org-add-dept'));
    else if (kind === 'user') addOrgGrant('user', action.getAttribute('data-org-add-user'));
    else if (kind === 'reload') loadDirectory('reload');
  }

  function toggleOrg(id) {
    var org = orgState();
    var query = String(org.filter || '').trim();
    if (org.expanded[id]) {
      delete org.expanded[id];
      if (query) org.collapsed[id] = true;
    } else {
      org.expanded[id] = true;
      if (query) delete org.collapsed[id];
      loadMembers(id);
    }
    renderOrgTree();
  }

  function addOrgGrant(scope, targetId) {
    if (grantLocked()) return;
    var target = String(targetId || '').trim();
    if (!target || grantFor(scope, target)) return;
    setGrantBusy(true);
    return api('/api/admin/bots/grants', { method: 'POST', body: JSON.stringify({ scope: scope, target_id: target }) }).then(function () {
      return load();
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  function deleteGrant(id) {
    if (grantLocked()) return;
    setGrantBusy(true);
    return api('/api/admin/bots/grants/' + encodeURIComponent(id), { method: 'DELETE' }).then(load).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () { setGrantBusy(false); });
  }

  var botListPageSize = 20;

  /* Filter + page survive re-renders on the panel, so a force-delete refresh
     or a language switch does not jump the admin back to page one. */
  function botListState() {
    var panel = byID('tab-bots');
    if (!panel) return { query: '', page: 1 };
    if (!panel._botListState) panel._botListState = { query: '', page: 1 };
    return panel._botListState;
  }

  /* A user filter matches the raw owner id (an email, or phone:... for phone
     registrations) plus the directory email that may replace it on screen. */
  function botMatchesUser(bot, query) {
    if (!query) return true;
    var owner = String(bot && bot.owner_user_id || '').toLowerCase();
    if (owner.indexOf(query) !== -1) return true;
    var label = String(userLabel(bot && bot.owner_user_id) || '').toLowerCase();
    return label.indexOf(query) !== -1;
  }

  function botPagerHTML(t, page, pages) {
    return '<div class="bot-pager">'
      + '<button type="button" class="btn-ghost" data-bot-page="prev"' + (page <= 1 ? ' disabled' : '') + '>'
      + escapeHtml(t.pagePrev) + '</button>'
      + '<span class="bot-page-info">' + escapeHtml(String(t.pageInfo || '')
        .replace('{page}', page).replace('{pages}', pages)) + '</span>'
      + '<button type="button" class="btn-ghost" data-bot-page="next"' + (page >= pages ? ' disabled' : '') + '>'
      + escapeHtml(t.pageNext) + '</button>'
      + '</div>';
  }

  function botViewTasksButton(bot) {
    var id = String(bot && bot.id || '').trim();
    if (!id) return '';
    return '<button type="button" class="bot-card-tasks" data-bot-tasks="'
      + escapeHtml(id) + '">' + escapeHtml(text().viewTasks) + '</button>';
  }

  function botForceDeleteButton(bot) {
    var id = String(bot && bot.id || '').trim();
    if (!id) return '';
    var panel = byID('tab-bots');
    // One delete at a time. Every button shows that, so a click on another
    // card is not a silent no-op while the first confirm or request is open.
    var busy = !!(panel && panel._botForceDelete);
    return '<button type="button" class="bot-card-delete" data-bot-force-delete="'
      + escapeHtml(id) + '"' + (busy ? ' disabled' : '') + '>' + escapeHtml(text().forceDelete) + '</button>';
  }

  /* Desktop mode rides next to the bot name as a colored chip; the over-quota
     mark turns it amber so an exceeded bot reads at a glance. */
  function botDesktopChip(bot) {
    var mode = String(bot && bot.desktop_mode || 'shared');
    var kind = mode === 'isolated' ? 'isolated' : mode === 'none' ? 'none' : 'shared';
    var over = !!(bot && bot.desktop_over) && mode !== 'none';
    return '<span class="bot-card-chip bot-card-chip-' + kind + (over ? ' bot-card-chip-over' : '') + '">'
      + escapeHtml(desktopModeLabel(bot)) + '</span>';
  }

  /* One labelled meta line inside a card; the value keeps a hover title so a
     truncated email or instance id is still readable in full. */
  function botCardMeta(label, value, extraClass) {
    var safe = escapeHtml(value);
    return '<div class="bot-card-meta-item' + (extraClass ? ' ' + extraClass : '') + '">'
      + '<span class="bot-card-meta-label">' + escapeHtml(label) + '</span>'
      + '<span class="bot-card-meta-value"' + (value ? ' title="' + safe + '"' : '') + '>' + safe + '</span></div>';
  }

  /* The instance row gains a copy affordance: the id is what an admin pastes
     into MaClawSrv queries, so it is one click away instead of a selection. */
  function botInstanceMeta(label, bot) {
    var id = String(bot && bot.instance_id || '').trim();
    var safe = escapeHtml(id);
    var copy = id
      ? '<button type="button" class="bot-card-copy" data-bot-copy="' + safe + '" title="'
        + escapeHtml(text().copyTip) + '" aria-label="' + escapeHtml(text().copyTip) + '">'
        + '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="9" y="9" width="11" height="11" rx="2"/>'
        + '<path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button>'
      : '';
    return '<div class="bot-card-meta-item bot-card-instance">'
      + '<span class="bot-card-meta-label">' + escapeHtml(label) + '</span>'
      + '<span class="bot-card-meta-value"' + (id ? ' title="' + safe + '"' : '') + '>' + safe + '</span>'
      + copy + '</div>';
  }

  /* A deterministic tint per bot name: a page of "Bot 1 / Bot 2" cards stays
     scannable without adding a new accent color. Four muted hues, all above
     4.5:1 on their tinted background. */
  function botAvatarTintClass(name) {
    var value = String(name || '');
    var hash = 0;
    for (var i = 0; i < value.length; i += 1) hash = (hash * 31 + value.charCodeAt(i)) >>> 0;
    return 'bot-card-avatar-t' + (hash % 4);
  }

  /* A cumulative seconds figure reads as coarse human units. Missing or zero
     is a real state (the desktop never opened / the agent never ran), shown
     as a dash rather than 0 so an absent source does not read as measured. */
  function botUsageText(seconds) {
    var n = Number(seconds || 0);
    if (!(n > 0)) return '\u2014';
    var t = text();
    if (n < 60) return t.usageLessMinute;
    if (n < 3600) return String(t.usageMinutes).replace('{n}', Math.round(n / 60));
    if (n < 48 * 3600) return String(t.usageHours).replace('{n}', Math.round(n / 360) / 10);
    return String(t.usageDays).replace('{n}', Math.round(n / 8640) / 10);
  }

  function renderBots(view) {
    var list = byID('botList');
    if (!list) return;
    var bots = view && Array.isArray(view.bots) ? view.bots : [];
    var state = botListState();
    var count = byID('botListCount');
    if (count) count.textContent = '';
    if (!bots.length) {
      list.innerHTML = '<p class="bot-empty">' + escapeHtml(text().empty) + '</p>';
      return;
    }
    var t = text();
    var shown = bots.filter(function (bot) { return botMatchesUser(bot, state.query); });
    if (!shown.length) {
      list.innerHTML = '<p class="bot-empty">' + escapeHtml(t.listFilterNone) + '</p>';
      return;
    }
    var pages = Math.max(1, Math.ceil(shown.length / botListPageSize));
    state.page = Math.min(Math.max(1, state.page), pages);
    var start = (state.page - 1) * botListPageSize;
    var rows = shown.slice(start, start + botListPageSize);
    if (count) count.textContent = String(t.listCount || '').replace('{n}', shown.length);
    list.innerHTML = rows.map(function (bot) {
      var name = String(bot.name || '');
      /* Array.from keeps a full code point: charAt(0) would split an emoji
         name into a lone surrogate and paint tofu in the avatar. */
      var initial = Array.from(name.trim())[0] || 'B';
      return '<div class="bot-card">'
        + '<div class="bot-card-head">'
        + '<span class="bot-card-avatar ' + botAvatarTintClass(name) + '" aria-hidden="true">' + escapeHtml(initial) + '</span>'
        + '<div class="bot-card-title">'
        + '<span class="bot-card-title-row"><strong>' + escapeHtml(name) + '</strong>' + botDesktopChip(bot) + '</span>'
        + (bot.description ? '<small>' + escapeHtml(bot.description) + '</small>' : '')
        + '</div>'
        + '<span class="bot-card-actions">' + botViewTasksButton(bot) + botForceDeleteButton(bot) + '</span>'
        + '</div>'
        + '<div class="bot-card-meta">'
        + botCardMeta(t.owner, userLabel(bot.owner_user_id) || bot.owner_user_id || '', 'bot-card-owner')
        + botCardMeta(t.created, shortTime(bot.created_at), 'bot-card-created')
        + botCardMeta(t.usageDesktop, botUsageText(bot.desktop_active_seconds), 'bot-card-usage-desktop')
        + botCardMeta(t.usageBot, botUsageText(bot.bot_active_seconds), 'bot-card-usage-bot')
        + botInstanceMeta(t.instance, bot)
        + botRunLocationHTML(bot)
        + '</div>'
        + '</div>';
    }).join('')
    + (pages > 1 ? botPagerHTML(t, state.page, pages) : '');
  }

  function onBotListFilterInput() {
    var input = byID('botListFilter');
    var state = botListState();
    state.query = String(input && input.value || '').trim().toLowerCase();
    state.page = 1;
    var panel = byID('tab-bots');
    if (panel && panel._botView) renderBots(panel._botView);
  }

  function turnBotPage(direction) {
    var state = botListState();
    state.page += direction === 'prev' ? -1 : 1;
    var panel = byID('tab-bots');
    if (panel && panel._botView) renderBots(panel._botView);
  }

  /* The instance id is what an admin pastes into queries and support replies,
     so the copy affordance writes it straight to the clipboard. The fallback
     covers WebView/origins without the async clipboard API. */
  function copyBotInstance(id) {
    var value = String(id || '').trim();
    if (!value) return;
    var done = function () { showToast(text().copyDone, 'success'); };
    var fail = function () { showToast(text().failed, 'error'); };
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      navigator.clipboard.writeText(value).then(done, fail);
      return;
    }
    var input = document.createElement('textarea');
    input.value = value;
    input.setAttribute('readonly', '');
    input.style.position = 'fixed';
    input.style.opacity = '0';
    document.body.appendChild(input);
    input.select();
    try {
      if (document.execCommand('copy')) done();
      else fail();
    } catch (err) { fail(); }
    document.body.removeChild(input);
  }

  function onBotListClick(event) {
    var node = event && event.target;
    var tasks = '';
    var id = '';
    var page = '';
    var copy = '';
    while (node && node.getAttribute) {
      page = node.getAttribute('data-bot-page') || '';
      tasks = node.getAttribute('data-bot-tasks') || '';
      id = node.getAttribute('data-bot-force-delete') || '';
      copy = node.getAttribute('data-bot-copy') || '';
      if (tasks || id || page || copy) break;
      node = node.parentElement;
    }
    if (tasks) openBotTasksDialog(tasks, node);
    else if (id) forceDeleteBot(id);
    else if (copy) copyBotInstance(copy);
    else if (page) turnBotPage(page);
  }

  var botTasksPageSize = 20;

  function botTasksState() {
    var panel = byID('tab-bots');
    if (!panel) return { botId: '', botName: '', page: 1, status: 'all', seq: 0, lastData: null, returnFocus: null };
    if (!panel._botTasksState) panel._botTasksState = { botId: '', botName: '', page: 1, status: 'all', seq: 0, lastData: null, returnFocus: null };
    return panel._botTasksState;
  }

  function botTaskStatusLabel(status) {
    var t = text();
    switch (String(status || '').toLowerCase()) {
      case 'running': return t.tasksStatusRunning;
      case 'queued': return t.tasksStatusQueued;
      case 'waiting': return t.tasksStatusWaiting;
      case 'paused': return t.tasksStatusPaused;
      case 'incomplete': return t.tasksStatusIncomplete;
      case 'completed': return t.tasksStatusCompleted;
      case 'failed': return t.tasksStatusFailed;
      case 'cancelled': return t.tasksStatusCancelled;
      default: return String(status || '').trim() || t.tasksStatusQueued;
    }
  }

  function botTaskOutcomeFallback(outcome, status) {
    var t = text();
    switch (String(outcome || '').toLowerCase()) {
      case 'unverified': return t.tasksOutcomeUnverified;
      case 'blocked': return t.tasksOutcomeBlocked;
      case 'blocked_retry': return t.tasksOutcomeBlockedRetry;
      case 'awaiting_user': return t.tasksOutcomeAwaitingUser;
      case 'partial': return t.tasksOutcomePartial;
      case 'not_submitted':
      case 'unconfirmed': return t.tasksOutcomeUnconfirmed;
      default: return status === 'incomplete' ? t.tasksOutcomeIncomplete : '';
    }
  }

  function botTaskDurationText(ms) {
    var n = Number(ms || 0);
    if (!(n > 0)) return '';
    if (n < 1000) return '<1s';
    var sec = Math.round(n / 1000);
    if (sec < 60) return sec + 's';
    var min = Math.floor(sec / 60);
    var remSec = sec % 60;
    if (min < 60) return remSec ? (min + 'm ' + remSec + 's') : (min + 'm');
    var hr = Math.floor(min / 60);
    var remMin = min % 60;
    return remMin ? (hr + 'h ' + remMin + 'm') : (hr + 'h');
  }

  function botTaskFilterOptions() {
    var t = text();
    return [
      { id: 'all', label: t.tasksFilterAll },
      { id: 'active', label: t.tasksFilterActive },
      { id: 'completed', label: t.tasksFilterCompleted },
      { id: 'incomplete', label: t.tasksFilterIncomplete },
      { id: 'failed', label: t.tasksFilterFailed },
      { id: 'cancelled', label: t.tasksFilterCancelled }
    ];
  }

  function renderBotTasksFilters() {
    var box = byID('botTasksFilters');
    if (!box) return;
    var state = botTasksState();
    box.innerHTML = botTaskFilterOptions().map(function (opt) {
      var active = state.status === opt.id ? ' is-active' : '';
      return '<button type="button" class="bot-tasks-filter' + active + '" data-task-filter="'
        + escapeHtml(opt.id) + '">' + escapeHtml(opt.label) + '</button>';
    }).join('');
  }

  function renderBotTasksModal(data) {
    var t = text();
    var state = botTasksState();
    var titleEl = byID('botTasksModalTitle');
    var subEl = byID('botTasksModalSub');
    var refreshBtn = byID('botTasksRefresh');
    var closeBtn = byID('botTasksCloseBtn');
    var body = byID('botTasksBody');
    var pager = byID('botTasksPager');
    if (titleEl) titleEl.textContent = String(t.tasksModalTitle || '').replace('{name}', data && data.bot_name || state.botName || state.botId);
    if (refreshBtn) refreshBtn.textContent = t.tasksRefresh;
    if (closeBtn) closeBtn.textContent = t.tasksClose;
    renderBotTasksFilters();

    var items = data && Array.isArray(data.items) ? data.items : [];
    var total = Number(data && data.total || 0);
    var page = Number(data && data.page || state.page || 1);
    var totalPages = Number(data && data.total_pages || Math.max(1, Math.ceil(total / botTasksPageSize)));
    if (subEl) subEl.textContent = String(t.tasksModalSub || '').replace('{n}', total);

    var warnHTML = data && data.degraded
      ? '<p class="bot-tasks-warn">' + escapeHtml(t.tasksDegraded) + '</p>'
      : '';
    if (!items.length) {
      if (body) body.innerHTML = warnHTML + '<div class="bot-tasks-empty">' + escapeHtml(t.tasksEmpty) + '</div>';
      if (pager) pager.innerHTML = '';
      return;
    }

    var cards = items.map(function (item) {
      var st = String(item && item.status || 'queued').toLowerCase();
      var idText = String(item && (item.run_id || item.commitment_id || item.id) || '').trim();
      var itemId = String(item && item.id || '').trim();
      var rawTitle = String(item && item.title || '').trim();
      var isUntitled = !rawTitle || rawTitle === idText || (itemId && rawTitle === itemId);
      var titleText = isUntitled ? t.tasksUntitled : rawTitle;
      var summaryText = String(item && item.summary || '').trim() || botTaskOutcomeFallback(item && item.outcome, st);
      var errText = String(item && item.error || '').trim();
      var timeRaw = (item && (item.finished_at || item.updated_at || item.started_at)) || '';
      var timeLabel = timeRaw ? shortTime(timeRaw) : '';
      var durText = botTaskDurationText(item && item.duration_ms);
      return '<div class="bot-task-card">'
        + '<div class="bot-task-card-top">'
        + '<span class="bot-task-status bot-task-status-' + escapeHtml(st) + '">' + escapeHtml(botTaskStatusLabel(st)) + '</span>'
        + (idText ? '<span class="bot-task-id" title="' + escapeHtml(idText) + '">' + escapeHtml(idText) + '</span>' : '')
        + '</div>'
        + '<p class="bot-task-title' + (isUntitled ? ' is-untitled' : '') + '" title="' + escapeHtml(titleText) + '">' + escapeHtml(titleText) + '</p>'
        + (summaryText ? '<p class="bot-task-summary" title="' + escapeHtml(summaryText) + '">' + escapeHtml(summaryText) + '</p>' : '')
        + (errText ? '<p class="bot-task-error" title="' + escapeHtml(errText) + '">' + escapeHtml(errText) + '</p>' : '')
        + '<div class="bot-task-foot">'
        + '<span title="' + escapeHtml(timeLabel) + '">' + escapeHtml(timeLabel || '\u2014') + '</span>'
        + (durText ? '<span>' + escapeHtml(durText) + '</span>' : '')
        + '</div>'
        + '</div>';
    }).join('');
    if (body) body.innerHTML = warnHTML + '<div class="bot-tasks-grid">' + cards + '</div>';
    if (pager) {
      pager.innerHTML = totalPages > 1
        ? '<button type="button" class="btn-ghost" data-task-page="prev"' + (page <= 1 ? ' disabled' : '') + '>' + escapeHtml(t.pagePrev) + '</button>'
          + '<span class="bot-page-info">' + escapeHtml(String(t.pageInfo || '').replace('{page}', page).replace('{pages}', totalPages)) + '</span>'
          + '<button type="button" class="btn-ghost" data-task-page="next"' + (page >= totalPages ? ' disabled' : '') + '>' + escapeHtml(t.pageNext) + '</button>'
        : '';
    }
  }

  function loadBotTasks() {
    var state = botTasksState();
    if (!state.botId) return Promise.resolve();
    var seq = state.seq = (state.seq || 0) + 1;
    var t = text();
    var titleEl = byID('botTasksModalTitle');
    var subEl = byID('botTasksModalSub');
    var refreshBtn = byID('botTasksRefresh');
    var closeBtn = byID('botTasksCloseBtn');
    var body = byID('botTasksBody');
    var pager = byID('botTasksPager');
    if (titleEl) titleEl.textContent = String(t.tasksModalTitle || '').replace('{name}', state.botName || state.botId);
    if (subEl) subEl.textContent = '';
    if (refreshBtn) refreshBtn.textContent = t.tasksRefresh;
    if (closeBtn) closeBtn.textContent = t.tasksClose;
    renderBotTasksFilters();
    if (body) body.innerHTML = '<div class="bot-tasks-empty">' + escapeHtml(t.tasksLoading) + '</div>';
    if (pager) pager.innerHTML = '';
    var query = '?page=' + encodeURIComponent(state.page)
      + '&page_size=' + encodeURIComponent(botTasksPageSize)
      + (state.status && state.status !== 'all' ? '&status=' + encodeURIComponent(state.status) : '');
    return api('/api/admin/bots/' + encodeURIComponent(state.botId) + '/tasks' + query).then(function (data) {
      if (state.seq !== seq) return;
      state.lastData = data || {};
      if (data && data.page) state.page = Number(data.page) || 1;
      renderBotTasksModal(state.lastData);
    }).catch(function (err) {
      if (state.seq !== seq) return;
      state.lastData = null;
      var msg = messageOf(err) || t.tasksFailed;
      if (body) body.innerHTML = '<div class="bot-tasks-empty is-error">' + escapeHtml(msg) + '</div>';
    });
  }

  function openBotTasksDialog(id, triggerEl) {
    id = String(id || '').trim();
    var modal = byID('botTasksModal');
    if (!id || !modal) return Promise.resolve();
    var panel = byID('tab-bots');
    var view = panel && panel._botView;
    var bots = view && Array.isArray(view.bots) ? view.bots : [];
    var name = id;
    for (var i = 0; i < bots.length; i += 1) {
      if (bots[i] && bots[i].id === id && bots[i].name) {
        name = bots[i].name;
        break;
      }
    }
    var state = botTasksState();
    state.botId = id;
    state.botName = name;
    state.page = 1;
    state.status = 'all';
    state.lastData = null;
    state.returnFocus = triggerEl && typeof triggerEl.focus === 'function' ? triggerEl : null;
    modal.hidden = false;
    var closeIcon = byID('botTasksClose');
    if (closeIcon && typeof closeIcon.focus === 'function') closeIcon.focus();
    return loadBotTasks();
  }

  function closeBotTasksDialog() {
    var modal = byID('botTasksModal');
    if (modal) modal.hidden = true;
    var state = botTasksState();
    state.seq = (state.seq || 0) + 1;
    var back = state.returnFocus;
    state.returnFocus = null;
    if (back && typeof back.focus === 'function') back.focus();
  }

  function onBotTasksOverlayClick(event) {
    if (event && event.target && event.target.id === 'botTasksModal') closeBotTasksDialog();
  }

  function onBotTasksKeydown(event) {
    if (!event || event.key !== 'Escape') return;
    var modal = byID('botTasksModal');
    if (modal && !modal.hidden) closeBotTasksDialog();
  }

  function onBotTasksFilterClick(event) {
    var node = event && event.target;
    var filter = '';
    while (node && node.getAttribute) {
      filter = node.getAttribute('data-task-filter') || '';
      if (filter) break;
      node = node.parentElement;
    }
    if (!filter) return;
    var state = botTasksState();
    if (state.status === filter) return;
    state.status = filter;
    state.page = 1;
    loadBotTasks();
  }

  function onBotTasksPagerClick(event) {
    var node = event && event.target;
    var dir = '';
    while (node && node.getAttribute) {
      dir = node.getAttribute('data-task-page') || '';
      if (dir) break;
      node = node.parentElement;
    }
    if (!dir) return;
    var state = botTasksState();
    state.page = Math.max(1, (state.page || 1) + (dir === 'prev' ? -1 : 1));
    loadBotTasks();
  }

  function forceDeleteBot(id) {
    id = String(id || '').trim();
    var panel = byID('tab-bots');
    if (!id || (panel && panel._botForceDelete)) return Promise.resolve();
    var view = panel && panel._botView;
    var bots = view && Array.isArray(view.bots) ? view.bots : [];
    var name = id;
    for (var i = 0; i < bots.length; i += 1) {
      if (bots[i] && bots[i].id === id && bots[i].name) {
        name = bots[i].name;
        break;
      }
    }
    var t = text();
    var ui = global.AdminUI;
    var ask = ui && typeof ui.confirmDialog === 'function'
      ? ui.confirmDialog
      : function () { return Promise.resolve(false); };
    if (panel) panel._botForceDelete = id;
    renderBots(view);
    return Promise.resolve(ask(String(t.forceDeleteConfirm || '').replace('{name}', name), {
      title: t.forceDelete,
      confirmText: t.forceDelete,
      cancelText: t.llmCancel,
      danger: true
    })).then(function (ok) {
      if (!ok) return;
      return api('/api/admin/bots/' + encodeURIComponent(id) + '/force-delete', { method: 'POST', body: '{}' }).then(function (res) {
        var left = res && res.instance_removed === false;
        return load().then(function () {
          showToast(left ? t.forceDeleteInstanceLeft : t.forceDeleteDone, left ? 'info' : 'success');
        });
      }).catch(function (err) {
        showToast(messageOf(err), 'error');
      });
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () {
      if (panel && panel._botForceDelete === id) panel._botForceDelete = '';
      if (panel && panel._botView) renderBots(panel._botView);
    });
  }

  /* The srv list the admin can move a bot onto. It comes from the server,
     so the card only offers what the Hub can actually reach. */
  function botServers() {
    var panel = byID('tab-bots');
    var list = panel && panel._botServers;
    return Array.isArray(list) ? list : [];
  }

  function botServerKey(server) {
    return String(server && server.id || '');
  }

  function botServerLabel(server) {
    var t = text();
    var kind = String(server && server.kind || 'public');
    var name = String(server && server.name || '').trim();
    if (kind === 'public') return t.srvPublic;
    return name || botServerKey(server) || t.srvNodeTag;
  }

  /* The run-location picker on a bot card. It names every srv the Hub can
     put a bot on and marks the one the bot runs on now. A srv the Hub has
     no admin secret for cannot be used, so it is not offered. */
  function botRunLocationHTML(bot) {
    var servers = botServers();
    if (!servers.length) return '';
    var botID = String(bot && bot.id || '');
    // A row without an id cannot be addressed, so it gets no picker.
    if (!botID) return '';
    var t = text();
    var panel = byID('tab-bots');
    var current = String(bot && bot.node_id || '');
    var known = servers.filter(function (server) { return botServerKey(server) === current; }).length;
    if (!known) {
      // The bot runs where the Hub has no srv record any more: keep that
      // location visible instead of showing another one as if it were it.
      servers = [{ id: current, kind: current ? 'node' : 'public', name: current, ready: true }].concat(servers);
    }
    var busy = String(panel && panel._botMove || '');
    var options = servers.map(function (server) {
      var key = botServerKey(server);
      var label = botServerLabel(server);
      var ready = server && server.ready !== false;
      if (!ready) label += ' \u00b7 ' + t.srvNotReady;
      var selected = key === current ? ' selected' : '';
      var disabled = ready ? '' : ' disabled';
      return '<option value="' + escapeHtml(key) + '"' + selected + disabled + '>' + escapeHtml(label) + '</option>';
    }).join('');
    return '<div class="bot-card-meta-item bot-card-srv-item">'
      + '<span class="bot-card-meta-label">' + escapeHtml(t.runLocation) + '</span>'
      + '<select class="bot-card-srv" data-bot-move="' + escapeHtml(botID) + '"'
      + (busy ? ' disabled' : '') + '>' + options + '</select></div>';
  }

  function onBotListChange(event) {
    var node = event && event.target;
    if (!node || !node.getAttribute) return;
    var id = node.getAttribute('data-bot-move');
    if (!id) return;
    moveBot(id, node.value);
  }

  /* Moving a bot means the agent instance is created again on the target
     srv: the srv cannot carry the instance over. The chat history stays on
     the old srv, so the admin is told about it. */
  function moveBot(id, nodeID) {
    id = String(id || '').trim();
    nodeID = String(nodeID || '').trim();
    var panel = byID('tab-bots');
    if (!id || (panel && panel._botMove)) return Promise.resolve();
    var view = panel && panel._botView;
    var bots = view && Array.isArray(view.bots) ? view.bots : [];
    var name = id;
    var current = '';
    for (var i = 0; i < bots.length; i += 1) {
      if (bots[i] && bots[i].id === id) {
        name = bots[i].name || id;
        current = String(bots[i].node_id || '');
        break;
      }
    }
    if (nodeID === current) return Promise.resolve();
    var t = text();
    var target = '';
    var servers = botServers();
    for (var j = 0; j < servers.length; j += 1) {
      if (botServerKey(servers[j]) === nodeID) { target = botServerLabel(servers[j]); break; }
    }
    if (!target) target = nodeID || t.srvPublic;
    var ui = global.AdminUI;
    var ask = ui && typeof ui.confirmDialog === 'function'
      ? ui.confirmDialog
      : function () { return Promise.resolve(false); };
    if (panel) panel._botMove = id;
    renderBots(view);
    return Promise.resolve(ask(String(t.moveConfirm || '').replace('{name}', name).replace('{target}', target), {
      title: t.runLocation,
      confirmText: t.moveAction,
      cancelText: t.llmCancel
    })).then(function (ok) {
      if (!ok) return;
      return api('/api/admin/bots/' + encodeURIComponent(id) + '/move', {
        method: 'POST',
        body: JSON.stringify({ node_id: nodeID })
      }).then(function (res) {
        var history = !!(res && res.history_stays);
        return load().then(function () {
          showToast(String(history ? t.moveDoneHistory : t.moveDone).replace('{target}', target), 'success');
        });
      }).catch(function (err) {
        showToast(messageOf(err), 'error');
      });
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () {
      if (panel && panel._botMove === id) panel._botMove = '';
      if (panel && panel._botView) renderBots(panel._botView);
    });
  }

  function desktopModeLabel(bot) {
    var mode = String(bot && bot.desktop_mode || 'shared');
    var t = text();
    var label = mode === 'isolated' ? t.desktopIsolated : mode === 'none' ? t.desktopNone : t.desktopShared;
    if (bot && bot.desktop_over && mode !== 'none') label += ' \u00b7 ' + t.desktopOver;
    return label;
  }

  function shortTime(value) {
    var raw = String(value || '').trim();
    if (!raw) return '';
    var match = raw.match(/^(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2})/);
    return match ? match[1] + ' ' + match[2] : raw;
  }

  var botOfficialGroup = 'maclaw_official_group';

  function isBotDefaultGroup(id) {
    var value = String(id || '').trim().toLowerCase();
    return !value || value === 'system-free' || value === botOfficialGroup;
  }

  function llmDraft() {
    var panel = byID('tab-bots');
    if (!panel._llmDraft) panel._llmDraft = { current: botOfficialGroup, providers: [], roles: defaultLLMRoles() };
    return panel._llmDraft;
  }

  function defaultLLMRoles() {
    return {
      foreground: { mode: 'pin', provider: MBotOfficialGroup, model: '' },
      background: { mode: 'inherit' },
      computer_use: { mode: 'inherit' },
      grounder: { mode: 'unused' }
    };
  }

  function knownLLMProviderID(draft, id) {
    if (isBotDefaultGroup(id)) return botOfficialGroup;
    return (draft.providers || []).some(function (item) { return item.id === id; }) ? id : '';
  }

  // The foreground role is the default route: the select shows the stored pin
  // when one exists, otherwise the settings' current provider (legacy rows
  // that predate the role table).
  function llmForegroundProvider(draft) {
    var role = draft && draft.roles && draft.roles.foreground;
    if (role && role.mode === 'pin' && knownLLMProviderID(draft, role.provider)) {
      return isBotDefaultGroup(role.provider) ? botOfficialGroup : role.provider;
    }
    var current = String(draft && draft.current || '');
    return isBotDefaultGroup(current) ? botOfficialGroup : current;
  }

  function normalizeDraftRole(raw, draft, grounder) {
    var mode = String((raw && raw.mode) || '').trim().toLowerCase();
    var provider = knownLLMProviderID(draft, raw && raw.provider);
    var model = String((raw && raw.model) || '').trim();
    if (mode === 'pin' && provider) {
      // The official route schedules its own model; a stored model on it is
      // stale and is dropped, the same rule the server applies.
      if (isBotDefaultGroup(provider)) return { mode: 'pin', provider: botOfficialGroup, model: '' };
      return { mode: 'pin', provider: provider, model: model };
    }
    // A pin whose provider is gone falls through to the inherit/unused
    // default below, the same coercion the server applies.
    if (mode === 'inherit') return { mode: 'inherit' };
    if (mode === 'unused' && grounder) return { mode: 'unused' };
    return { mode: grounder ? 'unused' : 'inherit' };
  }

  function normalizeDraftRoles(raw, draft) {
    raw = raw || {};
    return {
      foreground: normalizeDraftRole(raw.foreground, draft, false),
      background: normalizeDraftRole(raw.background, draft, false),
      computer_use: normalizeDraftRole(raw.computer_use, draft, false),
      grounder: normalizeDraftRole(raw.grounder, draft, true)
    };
  }

  // The select value for one role row. Foreground has no "follow" option: a
  // legacy row stored as inherit displays the settings' current provider.
  function roleSelectValue(draft, key, grounder) {
    var role = draft.roles && draft.roles[key];
    if (role && role.mode === 'unused' && grounder) return '__unused__';
    if (key === 'foreground') return llmForegroundProvider(draft);
    if (role && role.mode === 'pin') {
      return isBotDefaultGroup(role.provider) ? botOfficialGroup : String(role.provider || '');
    }
    return '__inherit__';
  }

  function roleFromSelect(value, key, grounder) {
    var id = String(value || '');
    if (id === '__unused__' && grounder) return { mode: 'unused' };
    // Empty, __inherit__, or an unknown id resolves to the safe default for
    // the row: the foreground pins the official group, every other row (the
    // grounder included) follows the foreground.
    if (!id || id === '__inherit__' || (!isBotDefaultGroup(id) && !knownLLMProviderID(llmDraft(), id))) {
      if (key === 'foreground') return { mode: 'pin', provider: botOfficialGroup, model: '' };
      return { mode: 'inherit' };
    }
    return { mode: 'pin', provider: isBotDefaultGroup(id) ? botOfficialGroup : id, model: '' };
  }

  function coerceDraftRoles(draft) {
    draft.roles = normalizeDraftRoles(draft.roles, draft);
  }

  function draftFromLLM(view) {
    var llm = view && view.llm || {};
    var providers = Array.isArray(llm.providers) ? llm.providers : [];
    var current = String(llm.current || '');
    var draft = {
      current: isBotDefaultGroup(current) ? botOfficialGroup : current,
      providers: providers.map(function (item) {
        var proto = String(item.protocol || '').toLowerCase();
        if (proto !== 'anthropic' && proto !== 'google_interactions') proto = 'openai';
        return {
          id: String(item.id || ''),
          name: String(item.name || ''),
          protocol: proto,
          wire_api: String(item.wire_api || ''),
          url: String(item.url || ''),
          model: String(item.model || ''),
          key: '',
          key_set: !!item.key_set,
          auth_kind: String(item.auth_kind || 'api_key'),
          edition: String(item.edition || ''),
          token_expires_at: Number(item.token_expires_at || 0),
          has_refresh_token: !!item.has_refresh_token,
          account_label: String(item.account_label || ''),
          supports_refresh: !!item.supports_refresh,
          vision: (Array.isArray(item.vision) ? item.vision : []).map(function (row) {
            return {
              model: String(row.model || ''),
              override: row.override === 'on' || row.override === 'off' ? row.override : 'auto',
              known: !!row.known,
              supported: !!row.supported,
              detected_at: String(row.detected_at || '')
            };
          })
        };
      })
    };
    draft.roles = normalizeDraftRoles(llm.roles, draft);
    return draft;
  }

  function newLLMProviderID() {
    var alphabet = 'abcdef0123456789';
    var out = 'lp_';
    for (var i = 0; i < 16; i += 1) out += alphabet.charAt(Math.floor(Math.random() * alphabet.length));
    return out;
  }

  // syncLLMRowChips re-derives each provider row's "in use" marker from the
  // current foreground route. The role select can move the route while the
  // provider rows stay mounted (a rebuild would drop focus), so the chips
  // travel without repainting the list.
  function llmRowTagsHTML(item, inUse) {
    var t = text();
    var protocol = item.protocol === 'anthropic' ? 'anthropic' : (item.protocol === 'google_interactions' ? 'google_interactions' : 'openai');
    var protoLabel = protocol === 'anthropic' ? 'Anthropic' : (protocol === 'google_interactions' ? 'Gemini' : 'OpenAI');
    var isOAuth = item.auth_kind && item.auth_kind !== 'api_key';
    var oauthTag = '';
    if (isOAuth) {
      var expLabel = '';
      if (item.token_expires_at > 0) {
        var remainMin = Math.floor((item.token_expires_at * 1000 - Date.now()) / 60000);
        expLabel = remainMin <= 0 ? ' · 已过期' : (' · ' + (remainMin >= 60 ? Math.floor(remainMin / 60) + 'h' : remainMin + 'm'));
      } else if (item.login_session_id && !item.key_set) {
        expLabel = ' · 已授权(待保存)';
      } else if (item.manual_access_token && !item.key_set) {
        expLabel = ' · 已录入(待保存)';
      }
      var autoTag = (item.supports_refresh && item.has_refresh_token) ? ' · 自动保活' : '';
      oauthTag = '<span class="bot-llm-tag bot-llm-tag-ok">OAuth · ' + escapeHtml(item.auth_kind) + escapeHtml(autoTag) + escapeHtml(expLabel) + '</span>';
    }
    return (inUse ? '<span class="bot-llm-tag bot-llm-tag-use">' + escapeHtml(t.llmTagInUse) + '</span>' : '')
      + '<span class="bot-llm-tag">' + protoLabel + '</span>'
      + (isOAuth ? oauthTag : (item.key_set ? '<span class="bot-llm-tag bot-llm-tag-ok">' + escapeHtml(t.llmKeySet) + '</span>' : ''));
  }

  function syncLLMRowChips() {
    var draft = llmDraft();
    var foreground = llmForegroundProvider(draft);
    (draft.providers || []).forEach(function (item) {
      var tags = byID('botLLMTags_' + item.id);
      var row = byID('botLLMRow_' + item.id);
      if (!tags && !row) return;
      var inUse = foreground === item.id;
      if (tags) tags.innerHTML = llmRowTagsHTML(item, inUse);
      if (row) row.className = 'bot-llm-row' + (inUse ? ' bot-llm-row-active' : '');
    });
  }

  function syncLLMBadge() {
    var badge = byID('botLLMBadge');
    if (!badge) return;
    syncLLMRowChips();
    var draft = llmDraft();
    var foreground = llmForegroundProvider(draft);
    var name = text().llmOfficialName;
    if (!isBotDefaultGroup(foreground)) {
      var match = (draft.providers || []).filter(function (item) { return item.id === foreground; })[0];
      name = match ? (String(match.name || '').trim() || text().llmName) : foreground;
    }
    badge.className = 'badge ' + (isBotDefaultGroup(foreground) ? 'info' : 'ok');
    badge.textContent = name;
  }

  function renderLLM(view) {
    var panel = byID('tab-bots');
    if (!panel || !byID('botLLMList')) return;
    // The live inputs already hold a newer edit. Rebuilding the list would
    // drop focus and replace those fields, even though the draft kept the values.
    if (panel._llmDirty) return;
    panel._llmDraft = draftFromLLM(view);
    paintLLM();
  }

  function paintLLM() {
    var list = byID('botLLMList');
    if (!list) return;
    var t = text();
    var draft = llmDraft();
    draft.current = llmForegroundProvider(draft);
    var rows = (draft.providers || []).map(function (item) {
      var id = escapeHtml(item.id);
      var protocol = item.protocol === 'anthropic' ? 'anthropic' : (item.protocol === 'google_interactions' ? 'google_interactions' : 'openai');
      var isOAuth = item.auth_kind && item.auth_kind !== 'api_key';
      // The foreground route is the one chat actually uses; surface it so the
      // administrator can tell a parked provider from the active one.
      var inUse = draft.current === item.id;
      var refreshBtn = (isOAuth && item.supports_refresh && item.has_refresh_token)
        ? '<button type="button" class="btn-secondary" id="botLLMRefresh_' + id + '">刷新Token</button>'
        : '';
      return '<div class="bot-llm-row' + (inUse ? ' bot-llm-row-active' : '') + '" id="botLLMRow_' + id + '">'
        + '<span class="bot-llm-avatar" data-protocol="' + protocol + '" aria-hidden="true">' + (protocol === 'anthropic' ? 'A' : (protocol === 'google_interactions' ? 'G' : 'O')) + '</span>'
        + '<span class="bot-llm-row-main">'
        + '<strong class="bot-llm-row-name" id="botLLMUse_' + id + '">' + escapeHtml(item.name || t.llmName) + '</strong>'
        + '<span class="bot-llm-row-url">' + escapeHtml(item.url) + (item.account_label ? ' · ' + escapeHtml(item.account_label) : '') + '</span>'
        + '</span>'
        + '<span class="bot-llm-tags" id="botLLMTags_' + id + '">' + llmRowTagsHTML(item, inUse) + '</span>'
        + '<span class="bot-llm-row-actions">'
        + refreshBtn
        + '<button type="button" class="btn-secondary" id="botLLMEdit_' + id + '">' + escapeHtml(t.llmEdit) + '</button>'
        + '<button type="button" class="btn-danger" id="botLLMRemove_' + id + '">' + escapeHtml(t.llmRemove) + '</button>'
        + '</span></div>';
    }).join('');
    list.innerHTML = '<p class="bot-empty bot-llm-default-note">' + escapeHtml(t.llmDefaultNote) + '</p>' + rows;
    paintLLMRoles();
    syncLLMBadge();
  }

  function llmModelOptionsHTML(models) {
    return (Array.isArray(models) ? models : []).map(function (item) {
      var id = String(item && item.id || '').trim();
      if (!id) return '';
      return '<option value="' + escapeHtml(id) + '"></option>';
    }).join('');
  }

  function llmModelsStatusText(cache) {
    if (!cache) return '';
    if (cache.error) return cache.error;
    var count = Array.isArray(cache.models) ? cache.models.length : 0;
    if (!count) return '';
    return text().llmModelsLoaded.replace('{n}', String(count));
  }

  function llmModelCacheStore(id, cache) {
    var panel = byID('tab-bots');
    if (!panel) return;
    panel._llmModels = panel._llmModels || {};
    panel._llmModels[id] = cache;
  }

  function llmModelCacheOf(id) {
    var panel = byID('tab-bots');
    if (!panel || !panel._llmModels) return null;
    return panel._llmModels[id] || null;
  }

  // clearLLMModelsFor drops a provider's catalog once its coordinates changed
  // or the row went away. The seq bump also retires an in-flight fetch whose
  // answer would describe the old endpoint; role pickers referencing the
  // provider lose their catalog with it.
  function clearLLMModelsFor(id) {
    var panel = byID('tab-bots');
    if (!panel) return;
    if (panel._llmModels) delete panel._llmModels[id];
    if (panel._llmFetchSeq) panel._llmFetchSeq[id] = (panel._llmFetchSeq[id] || 0) + 1;
    if (panel._llmFetchBusy) panel._llmFetchBusy[id] = false;
    refreshRoleModelPickers(id);
  }

  // llmModelsMessage names provider-fetch failures before messageOf can
  // misroute them: a provider's "(HTTP 401)" also matches the MaClawSrv
  // token-rejection line, which would tell the administrator to fix the
  // wrong credential.
  function llmModelsMessage(err) {
    var raw = err && err.message ? err.message : '';
    if (raw.indexOf('llm provider key is invalid') !== -1) return text().llmBadKey;
    if (raw.indexOf('llm provider key') !== -1) return text().llmNeedKey;
    if (raw.indexOf('llm models provider') !== -1) return text().llmProviderGone;
    if (raw.indexOf('llm provider protocol') !== -1) return text().llmBadProtocol;
    if (raw.indexOf('llm provider url') !== -1) return text().llmBadURL;
    return messageOf(err);
  }

  // setLLMFetchBusy toggles every role-row fetch button that targets the
  // given provider; the dialog fetch button manages itself.
  function setLLMFetchBusy(id, busy) {
    var t = text();
    ['foreground', 'background', 'computer_use', 'grounder'].forEach(function (key) {
      var role = (llmDraft().roles || {})[key] || {};
      if (role.mode !== 'pin' || role.provider !== id) return;
      var button = byID('botLLMRoleFetch_' + key);
      if (!button) return;
      button.disabled = !!busy;
      button.textContent = busy ? t.llmFetching : t.llmFetchModels;
    });
  }

  // fetchLLMModelsFor asks the hub to list one saved provider's models for
  // the role rows. A stored provider without a typed key omits it so the hub
  // reuses the saved credential. Never paints the cache from a response
  // older than the latest click (the seq guard).
  function fetchLLMModelsFor(id) {
    var panel = byID('tab-bots');
    var item = llmProviderFromID(id);
    if (!panel || !item) return;
    if (panel._llmFetchBusy && panel._llmFetchBusy[id]) return;
    var url = String(item.url || '').trim();
    var isOAuth = item.auth_kind && item.auth_kind !== 'api_key';
    var key = isOAuth ? String(item.manual_access_token || item.key || '').trim() : String(item.key || '').trim();
    var sessionId = isOAuth ? String(item.login_session_id || '').trim() : '';
    var proto = item.protocol === 'anthropic' ? 'anthropic' : (item.protocol === 'google_interactions' ? 'google_interactions' : 'openai');
    if (!validServiceUrl(url)) {
      showToast(text().llmBadURL, 'error');
      return;
    }
    if (!key && !item.key_set && !sessionId && proto !== 'google_interactions') {
      showToast(isOAuth ? '请先完成 OAuth 授权登录或手工输入 Token' : text().llmFetchNeedURL, 'error');
      return;
    }
    var body = {
      protocol: proto,
      url: url
    };
    if (isOAuth) body.auth_kind = String(item.auth_kind);
    if (sessionId) body.login_session_id = sessionId;
    if (item.key_set) body.provider_id = id;
    if (key) body.key = key;
    panel._llmFetchBusy = panel._llmFetchBusy || {};
    panel._llmFetchSeq = panel._llmFetchSeq || {};
    var seq = (panel._llmFetchSeq[id] || 0) + 1;
    panel._llmFetchSeq[id] = seq;
    panel._llmFetchBusy[id] = true;
    setLLMFetchBusy(id, true);
    return api('/api/admin/bots/llm/models', { method: 'POST', body: JSON.stringify(body) }).then(function (result) {
      if (panel._llmFetchSeq[id] !== seq) return;
      var models = result && Array.isArray(result.models) ? result.models : [];
      var cache = models.length ? { models: models, error: '' } : { models: null, error: text().llmModelsEmpty };
      llmModelCacheStore(id, cache);
      refreshRoleModelPickers(id);
      if (!models.length) showToast(cache.error, 'info');
    }).catch(function (err) {
      if (panel._llmFetchSeq[id] !== seq) return;
      var cache = { models: null, error: llmModelsMessage(err) };
      llmModelCacheStore(id, cache);
      refreshRoleModelPickers(id);
      showToast(cache.error, 'error');
    }).then(function () {
      panel._llmFetchBusy[id] = false;
      setLLMFetchBusy(id, false);
    });
  }

  // llmRoleOptions lists the provider choices for one role row. Foreground
  // has no follow mode; the other rows offer "follow foreground" first and
  // the grounder keeps its "do not use" entry.
  function llmRoleOptions(draft, key, grounder, selected) {
    var t = text();
    var options = [];
    if (grounder) options.push({ value: '__unused__', label: t.llmRoleUnused });
    if (key !== 'foreground') options.push({ value: '__inherit__', label: t.llmRoleInherit });
    options.push({ value: botOfficialGroup, label: t.llmOfficialName });
    (draft.providers || []).forEach(function (item) {
      var name = String(item.name || '').trim() || t.llmName;
      options.push({ value: item.id, label: name });
    });
    return options.map(function (item) {
      return '<option value="' + escapeHtml(item.value) + '"' + (item.value === selected ? ' selected' : '') + '>' + escapeHtml(item.label) + '</option>';
    }).join('');
  }

  // roleModelState decides what the model field on a role row shows: hidden
  // while the row follows the foreground (or the grounder is unused), locked
  // on the official route, and editable with the provider's catalog behind
  // it for a real provider pin.
  function roleModelState(draft, key, grounder) {
    var role = (draft.roles || {})[key] || {};
    var mode = String(role.mode || '');
    if (key !== 'foreground' && (mode === 'inherit' || (grounder && mode === 'unused'))) {
      return { hidden: true };
    }
    if (mode !== 'pin') {
      return key === 'foreground' ? { official: true } : { hidden: true };
    }
    if (isBotDefaultGroup(role.provider)) {
      return { official: true };
    }
    var provider = llmProviderFromID(role.provider);
    var fallback = provider && String(provider.model || '').trim();
    return {
      value: String(role.model || ''),
      placeholder: fallback ? text().llmRoleModelDefault.replace('{m}', fallback) : text().llmRoleModelEmpty
    };
  }

  function roleModelFieldHTML(draft, key, grounder) {
    var state = roleModelState(draft, key, grounder);
    if (state.hidden) return '';
    var disabled = state.official ? ' disabled' : '';
    var value = state.official ? '' : escapeHtml(state.value || '');
    var placeholder = state.official ? text().llmRoleModelOfficial : (state.placeholder || text().llmRoleModelEmpty);
    var provider = llmProviderFromID((draft.roles[key] || {}).provider);
    var options = llmModelOptionsHTML(provider && (llmModelCacheOf(provider.id) || {}).models);
    var fetch = '';
    if (!state.official && provider) {
      fetch = '<button type="button" class="bot-llm-fetch" id="botLLMRoleFetch_' + key + '">' + escapeHtml(text().llmFetchModels) + '</button>';
    }
    return '<div class="bot-llm-role-model">'
      + '<input id="botLLMRoleModel_' + key + '" list="botLLMRoleModelList_' + key + '" value="' + value + '" placeholder="' + escapeHtml(placeholder) + '" autocomplete="off" spellcheck="false"' + disabled + '>'
      + '<datalist id="botLLMRoleModelList_' + key + '">' + options + '</datalist>'
      + fetch
      + '</div>';
  }

  // roleEffectiveModel is the model a pin actually runs: the typed override,
  // or the provider default when the override is empty.
  function roleEffectiveModel(draft, key) {
    var role = (draft.roles || {})[key] || {};
    var typed = String(role.model || '').trim();
    if (typed) return typed;
    var provider = llmProviderFromID(role.provider);
    return provider ? String(provider.model || '').trim() : '';
  }

  function visionRecord(provider, model) {
    var list = provider && provider.vision || [];
    var want = String(model || '').toLowerCase();
    for (var i = 0; i < list.length; i += 1) {
      if (String(list[i].model || '').toLowerCase() === want) return list[i];
    }
    return null;
  }

  // llmVisionStatus is the chip line. The detection timestamp stays out of
  // the chip (it would wrap the cell) and lives only in llmVisionTitle.
  function llmVisionStatus(record) {
    var t = text();
    if (!record || !record.known) return t.llmVisionUnknown;
    return record.supported ? t.llmVisionYes : t.llmVisionNo;
  }

  function llmVisionTitle(record) {
    var line = llmVisionStatus(record);
    if (record && record.known && record.detected_at) line += ' ' + record.detected_at;
    return line;
  }

  // llmVisionState colors the status chip: neutral until probed, green for a
  // confirmed vision model, amber for a confirmed text-only one.
  function llmVisionState(record) {
    if (!record || !record.known) return 'unknown';
    return record.supported ? 'yes' : 'no';
  }

  // roleVisionHTML is the last grid cell of a pinned role row: the override
  // select, a state chip, and the detect action. The column header names the
  // control, so the select carries the label via aria-label instead.
  function roleVisionHTML(draft, key, official) {
    if (official) return '';
    var role = (draft.roles || {})[key] || {};
    if (role.mode !== 'pin' || isBotDefaultGroup(role.provider)) return '';
    var provider = llmProviderFromID(role.provider);
    if (!provider) return '';
    var model = roleEffectiveModel(draft, key);
    var record = visionRecord(provider, model);
    var override = record && (record.override === 'on' || record.override === 'off') ? record.override : 'auto';
    var t = text();
    var status = llmVisionStatus(record);
    return '<div class="bot-llm-role-vision">'
      + '<select id="botLLMRoleVision_' + key + '" aria-label="' + escapeHtml(t.llmVision) + '">'
      + '<option value="auto"' + (override === 'auto' ? ' selected' : '') + '>' + escapeHtml(t.llmVisionAuto) + '</option>'
      + '<option value="on"' + (override === 'on' ? ' selected' : '') + '>' + escapeHtml(t.llmVisionOn) + '</option>'
      + '<option value="off"' + (override === 'off' ? ' selected' : '') + '>' + escapeHtml(t.llmVisionOff) + '</option>'
      + '</select>'
      + '<span class="bot-llm-vision-chip bot-llm-vision-' + llmVisionState(record) + '" id="botLLMRoleVisionStatus_' + key + '" role="status" title="' + escapeHtml(llmVisionTitle(record)) + '">' + escapeHtml(status) + '</span>'
      + '<button type="button" class="btn-secondary bot-llm-vision-detect" id="botLLMRoleVisionDetect_' + key + '">' + escapeHtml(t.llmVisionDetect) + '</button>'
      + '</div>';
  }

  function ensureVisionRecord(provider, model, override) {
    if (!provider.vision) provider.vision = [];
    var found = visionRecord(provider, model);
    if (!found) {
      found = { model: model, override: override || 'auto', known: false, supported: false, detected_at: '' };
      provider.vision.push(found);
    }
    if (override) found.override = override;
    return found;
  }

  // paintLLMRoles lays the four roles out as a compact table: a shared
  // header row names the columns, and every row keeps the same grid so the
  // selects, model fields, and vision controls line up down the page. Cells
  // that do not apply (a role that follows the foreground, or the disabled
  // grounder) show a quiet dash instead of leaving the grid ragged.
  function paintLLMRoles() {
    var root = byID('botLLMRoles');
    if (!root) return;
    var t = text();
    var draft = llmDraft();
    coerceDraftRoles(draft);
    var head = '<div class="bot-llm-roles-head" id="botLLMRolesHead">'
      + '<span>' + escapeHtml(t.llmRolesColRole) + '</span>'
      + '<span>' + escapeHtml(t.llmRolesColProvider) + '</span>'
      + '<span>' + escapeHtml(t.llmModel) + '</span>'
      + '<span>' + escapeHtml(t.llmVision) + '</span>'
      + '</div>';
    var rows = [
      { key: 'foreground', label: t.llmRoleForeground, grounder: false },
      { key: 'background', label: t.llmRoleBackground, grounder: false },
      { key: 'computer_use', label: t.llmRoleComputerUse, grounder: false },
      { key: 'grounder', label: t.llmRoleGrounder, grounder: true }
    ].map(function (row) {
      var selected = roleSelectValue(draft, row.key, row.grounder);
      var modelCell = roleModelFieldHTML(draft, row.key, row.grounder);
      var visionCell = roleVisionHTML(draft, row.key, false);
      return '<div class="bot-llm-role">'
        + '<label class="bot-llm-role-name" for="botLLMRole_' + row.key + '"><span class="bot-llm-role-dot" data-role="' + row.key + '" aria-hidden="true"></span><span class="bot-llm-role-label">' + escapeHtml(row.label) + '</span></label>'
        + '<select id="botLLMRole_' + row.key + '">' + llmRoleOptions(draft, row.key, row.grounder, selected) + '</select>'
        + (modelCell || '<span class="bot-llm-role-blank" aria-hidden="true">\u2014</span>')
        + (visionCell || '<span class="bot-llm-role-blank" aria-hidden="true">\u2014</span>')
        + '</div>';
    }).join('');
    root.innerHTML = '<div class="bot-llm-roles-title" id="botLLMRolesTitle">' + escapeHtml(t.llmRolesTitle) + '</div>'
      + '<p class="bot-llm-roles-hint" id="botLLMRolesHint">' + escapeHtml(t.llmRolesHint) + '</p>'
      + head + rows;
  }

  function onLLMRoleChange(event) {
    var target = event && event.target;
    if (!target || !target.id) return;
    if (target.id.indexOf('botLLMRoleVision_') === 0) {
      onLLMRoleVisionEdit(target);
      return;
    }
    if (target.id.indexOf('botLLMRole_') !== 0) return;
    var key = target.id.slice('botLLMRole_'.length);
    if (key.indexOf('Model') === 0 || key.indexOf('Vision') === 0) return;
    var grounder = key === 'grounder';
    var draft = llmDraft();
    if (!draft.roles) draft.roles = defaultLLMRoles();
    draft.roles[key] = roleFromSelect(target.value, key, grounder);
    var panel = byID('tab-bots');
    if (panel) panel._llmDirty = true;
    // The model field belongs to the previous provider: repaint the role
    // block so the input resets and the datalist follows the new provider.
    paintLLMRoles();
    syncLLMBadge();
  }

  function onLLMRoleModelEdit(event) {
    var target = event && event.target;
    if (!target || !target.id || target.id.indexOf('botLLMRoleModel_') !== 0) return;
    var key = target.id.slice('botLLMRoleModel_'.length);
    var draft = llmDraft();
    if (!draft.roles || !draft.roles[key]) return;
    draft.roles[key].model = String(target.value || '').trim();
    var panel = byID('tab-bots');
    if (panel) panel._llmDirty = true;
    refreshRoleVision(key);
  }

  function onLLMRoleVisionEdit(target) {
    var key = target.id.slice('botLLMRoleVision_'.length);
    var draft = llmDraft();
    var role = (draft.roles || {})[key];
    if (!role || role.mode !== 'pin') return;
    var provider = llmProviderFromID(role.provider);
    var model = roleEffectiveModel(draft, key);
    if (!provider || !model) return;
    ensureVisionRecord(provider, model, target.value === 'on' || target.value === 'off' ? target.value : 'auto');
    var panel = byID('tab-bots');
    if (panel) panel._llmDirty = true;
  }

  function refreshRoleVision(key) {
    var status = byID('botLLMRoleVisionStatus_' + key);
    var select = byID('botLLMRoleVision_' + key);
    if (!status && !select) return;
    var draft = llmDraft();
    var role = (draft.roles || {})[key] || {};
    var provider = llmProviderFromID(role.provider);
    var model = roleEffectiveModel(draft, key);
    var record = visionRecord(provider, model);
    if (status) {
      status.textContent = llmVisionStatus(record);
      status.className = 'bot-llm-vision-chip bot-llm-vision-' + llmVisionState(record);
      status.title = llmVisionTitle(record);
    }
    if (select && document.activeElement !== select) {
      var override = record && (record.override === 'on' || record.override === 'off') ? record.override : 'auto';
      select.value = override;
    }
  }

  // onLLMRoleClick routes the per-role "fetch models" button: the row's
  // pinned provider is fetched once and every picker that references it
  // refreshes from the shared cache.
  function onLLMRoleClick(event) {
    var target = event && event.target;
    if (!target || !target.id) return;
    if (target.id.indexOf('botLLMRoleVisionDetect_') === 0) {
      detectRoleVision(target.id.slice('botLLMRoleVisionDetect_'.length));
      return;
    }
    if (target.id.indexOf('botLLMRoleFetch_') !== 0) return;
    var key = target.id.slice('botLLMRoleFetch_'.length);
    var role = (llmDraft().roles || {})[key] || {};
    if (role.mode !== 'pin' || isBotDefaultGroup(role.provider)) return;
    fetchLLMModelsFor(role.provider);
  }

  // refreshRoleModelPickers re-fills the datalists of role rows pinned to the
  // given provider, so a catalog fetched on a provider card (or here) shows
  // up in every role row that references it.
  function refreshRoleModelPickers(providerID) {
    ['foreground', 'background', 'computer_use', 'grounder'].forEach(function (key) {
      var role = (llmDraft().roles || {})[key] || {};
      if (role.mode !== 'pin' || isBotDefaultGroup(role.provider) || role.provider !== providerID) return;
      var list = byID('botLLMRoleModelList_' + key);
      if (list) list.innerHTML = llmModelOptionsHTML((llmModelCacheOf(providerID) || {}).models);
    });
  }

  function llmProviderFromID(id) {
    return llmDraft().providers.filter(function (item) { return item.id === id; })[0] || null;
  }

  function onLLMListClick(event) {
    var target = event && event.target;
    if (!target || !target.id) return;
    if (target.id.indexOf('botLLMRefresh_') === 0) {
      var refreshId = target.id.slice('botLLMRefresh_'.length);
      refreshBotLLMProviderToken(refreshId, target);
      return;
    }
    if (target.id.indexOf('botLLMEdit_') === 0) {
      openLLMProviderDialog('edit', target.id.slice('botLLMEdit_'.length));
      return;
    }
    if (target.id.indexOf('botLLMRemove_') !== 0) return;
    var id = target.id.slice('botLLMRemove_'.length);
    var draft = llmDraft();
    draft.providers = draft.providers.filter(function (item) { return item.id !== id; });
    if (draft.current === id) draft.current = botOfficialGroup;
    coerceDraftRoles(draft);
    var panel = byID('tab-bots');
    if (panel) panel._llmDirty = true;
    // Roles pinned to the removed provider were coerced above; the catalog
    // cache and any role picker still pointing at it go with the row.
    clearLLMModelsFor(id);
    paintLLM();
  }

  // ---- Provider dialog -------------------------------------------------------
  // Providers are added and edited in one modal. The list stays a compact
  // summary; the dialog carries the fields and the catalog fetch.

  function llmDialogLabels() {
    var t = text();
    setLabel('botLLMPNameLabel', t.llmName);
    setLabel('botLLMPProtocolLabel', t.llmProtocol);
    setLabel('botLLMPUrlLabel', t.llmURL);
    setLabel('botLLMPModelLabel', t.llmModel);
    setLabel('botLLMPKeyLabel', t.llmKey);
    var fetch = byID('botLLMPFetch');
    if (fetch) fetch.textContent = t.llmFetchModels;
    var cancel = byID('botLLMPCancel');
    if (cancel) cancel.textContent = t.llmCancel;
    var save = byID('botLLMPSave');
    if (save) save.textContent = t.llmDialogSave;
    var hint = byID('botLLMPKeyHint');
    if (hint) hint.textContent = t.llmKeyKeep;
  }

  var botLLMFallbackPresets = [
    { id: 'custom_api_key', name: '自定义 API Key', category: 'api_key', auth_kind: 'api_key', protocol: 'openai', default_url: '', default_model: '' },
    { id: 'deepseek', name: 'DeepSeek', category: 'api_key', auth_kind: 'api_key', protocol: 'openai', default_url: 'https://api.deepseek.com/v1', default_model: 'deepseek-v4-flash' },
    { id: 'qwen', name: 'Qwen (通义千问)', category: 'api_key', auth_kind: 'api_key', protocol: 'openai', default_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', default_model: 'qwen3.8-flash' },
    { id: 'openai_oauth', name: 'OpenAI (OAuth / Codex)', category: 'oauth', auth_kind: 'openai_oauth', protocol: 'openai', wire_api: 'responses', default_url: 'https://chatgpt.com/backend-api/codex', default_model: 'gpt-5.6-luna', needs_callback_paste: true },
    { id: 'anthropic_oauth', name: 'Anthropic (Claude OAuth)', category: 'oauth', auth_kind: 'anthropic_oauth', protocol: 'anthropic', default_url: 'https://api.anthropic.com', default_model: 'claude-sonnet-4-5-20250514', needs_callback_paste: true },
    { id: 'github_copilot', name: 'GitHub Copilot', category: 'oauth', auth_kind: 'github_copilot', protocol: 'openai', default_url: 'https://api.githubcopilot.com', default_model: 'claude-sonnet-4' },
    { id: 'xai_grok', name: 'xAI-Grok', category: 'oauth', auth_kind: 'xai_grok', protocol: 'openai', wire_api: 'responses', default_url: 'https://api.x.ai/v1', default_model: 'grok-4.7' },
    { id: 'kimi_code', name: 'Kimi Code', category: 'oauth', auth_kind: 'kimi_code', protocol: 'openai', default_url: 'https://api.kimi.com/coding/v1', default_model: 'kimi-for-coding' },
    { id: 'minimax_code_cn', name: 'MiniMax Code (国内版)', category: 'oauth', auth_kind: 'minimax_code', edition: 'cn', protocol: 'anthropic', default_url: 'https://agent.minimax.cn/mavis/api/v1/llm', default_model: 'MiniMax-M4' },
    { id: 'minimax_code_global', name: 'MiniMax Code (国际版)', category: 'oauth', auth_kind: 'minimax_code', edition: 'global', protocol: 'anthropic', default_url: 'https://agent.minimax.io/mavis/api/v1/llm', default_model: 'MiniMax-M4' },
    { id: 'workbuddy_china', name: 'WorkBuddy (国内版)', category: 'oauth', auth_kind: 'workbuddy', edition: 'china', protocol: 'openai', default_url: 'https://copilot.tencent.com/v2', default_model: 'auto' },
    { id: 'workbuddy_global', name: 'WorkBuddy (国际版)', category: 'oauth', auth_kind: 'workbuddy', edition: 'global', protocol: 'openai', default_url: 'https://www.workbuddy.ai/v2', default_model: 'auto' },
    { id: 'qoder_china', name: 'Qoder (国内版)', category: 'oauth', auth_kind: 'qoder', edition: 'china', protocol: 'openai', default_url: 'https://api2-v2.qoder.sh/model/v1', default_model: 'qwen3.8-max' },
    { id: 'qoder_global', name: 'Qoder (国际版)', category: 'oauth', auth_kind: 'qoder', edition: 'global', protocol: 'openai', default_url: 'https://api2-v2.qoder.sh/model/v1', default_model: 'qwen3.8-max' },
    { id: 'trae_china', name: 'Trae (国内版)', category: 'oauth', auth_kind: 'trae', edition: 'china', protocol: 'openai', default_url: 'https://trae-api-cn.mchost.guru', default_model: 'doubao-seed-2.0-code', needs_callback_paste: true },
    { id: 'trae_global', name: 'Trae (国际版)', category: 'oauth', auth_kind: 'trae', edition: 'global', protocol: 'openai', default_url: 'https://coresg-normal.trae.ai', default_model: 'claude-sonnet-4', needs_callback_paste: true },
    { id: 'lobsterai', name: 'LobsterAI (有道龙虾)', category: 'oauth', auth_kind: 'lobsterai', protocol: 'openai', default_url: 'https://lobsterai-server.youdao.com', default_model: 'glm-5.3', needs_callback_paste: true },
    { id: 'deveco_code', name: 'DevEco Code', category: 'oauth', auth_kind: 'deveco_code', protocol: 'openai', default_url: 'https://devecocode.huawei.com', default_model: 'glm-5', needs_callback_paste: true },
    { id: 'gemini_ultra', name: 'Gemini Ultra', category: 'oauth', auth_kind: 'gemini_ultra', protocol: 'google_interactions', default_url: 'https://generativelanguage.googleapis.com/v1beta', default_model: 'gemini-4-hydrogen', needs_callback_paste: true },
    { id: 'devin', name: 'Devin (Windsurf)', category: 'oauth', auth_kind: 'devin', protocol: 'openai', default_url: 'https://server.codeium.com', default_model: '', needs_callback_paste: true },
    { id: 'zhipu', name: '智谱编程', category: 'oauth', auth_kind: 'zhipu', protocol: 'anthropic', default_url: 'https://open.bigmodel.cn/api/anthropic', default_model: 'glm-5' }
  ];
  var botLLMCatalogCache = null;

  function botLLMCatalog() {
    return Array.isArray(botLLMCatalogCache) && botLLMCatalogCache.length ? botLLMCatalogCache : botLLMFallbackPresets;
  }

  function loadBotLLMCatalog() {
    if (botLLMCatalogCache) return Promise.resolve(botLLMCatalogCache);
    return api('/api/admin/bots/llm/catalog').then(function (data) {
      if (data && Array.isArray(data.presets) && data.presets.length) {
        botLLMCatalogCache = data.presets;
      }
      return botLLMCatalog();
    }).catch(function () { return botLLMCatalog(); });
  }

  function populateBotLLMPAuthSelect(selectedPresetId) {
    var sel = byID('botLLMPAuth');
    if (!sel) return;
    var list = botLLMCatalog();
    var apiGroup = list.filter(function (p) { return p.category !== 'oauth'; });
    var oauthGroup = list.filter(function (p) { return p.category === 'oauth'; });
    var html = '<optgroup label="API Key 服务商">'
      + apiGroup.map(function (p) { return '<option value="' + escapeHtml(p.id) + '">' + escapeHtml(p.name) + '</option>'; }).join('')
      + '</optgroup><optgroup label="OAuth / 账号登录服务商（支持自动刷新与手工输入）">'
      + oauthGroup.map(function (p) { return '<option value="' + escapeHtml(p.id) + '">' + escapeHtml(p.name) + '</option>'; }).join('')
      + '</optgroup>';
    sel.innerHTML = html;
    sel.value = selectedPresetId || 'custom_api_key';
  }

  function findBotLLMPresetById(id) {
    return botLLMCatalog().find(function (p) { return p.id === id; }) || botLLMCatalog()[0];
  }

  function findBotLLMPresetForItem(item) {
    if (!item) return findBotLLMPresetById('custom_api_key');
    var kind = String(item.auth_kind || 'api_key');
    if (!kind || kind === 'api_key') return findBotLLMPresetById('custom_api_key');
    var ed = String(item.edition || '').toLowerCase();
    return botLLMCatalog().find(function (p) {
      return p.auth_kind === kind && (!ed || String(p.edition || '').toLowerCase() === ed);
    }) || botLLMCatalog().find(function (p) { return p.auth_kind === kind; }) || findBotLLMPresetById('custom_api_key');
  }

  function stopBotLLMPOAuthPoll() {
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    if (d && d.oauthTimer) {
      clearTimeout(d.oauthTimer);
      d.oauthTimer = 0;
    }
    if (d) d.oauthPollGen = (d.oauthPollGen || 0) + 1;
  }

  function setBotLLMPOAuthCodeRowVisible(visible) {
    var codeRow = byID('botLLMPOAuthCodeRow');
    if (!codeRow) return;
    codeRow.hidden = !visible;
    codeRow.style.display = visible ? 'flex' : 'none';
  }

  function setBotLLMPOAuthMode(mode) {
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    var isManual = mode === 'manual';
    if (d) d.oauthMode = isManual ? 'manual' : 'login';
    var loginBox = byID('botLLMPOAuthLoginBox');
    var manualBox = byID('botLLMPOAuthManualBox');
    if (loginBox) loginBox.hidden = isManual;
    if (manualBox) manualBox.hidden = !isManual;
    var loginRadio = byID('botLLMPOAuthModeLogin');
    var manualRadio = byID('botLLMPOAuthModeManual');
    if (loginRadio) loginRadio.checked = !isManual;
    if (manualRadio) manualRadio.checked = isManual;
  }

  function onBotLLMPAuthChange() {
    var sel = byID('botLLMPAuth');
    if (!sel) return;
    var preset = findBotLLMPresetById(sel.value);
    var isOAuth = preset && preset.category === 'oauth';
    var keyField = byID('botLLMPKeyField');
    var oauthPanel = byID('botLLMPOAuthPanel');
    if (keyField) keyField.hidden = !!isOAuth;
    if (oauthPanel) oauthPanel.hidden = !isOAuth;
    stopBotLLMPOAuthPoll();
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    if (d) {
      d.authKind = isOAuth ? preset.auth_kind : 'api_key';
      d.edition = isOAuth ? (preset.edition || '') : '';
      d.wireAPI = (preset && preset.wire_api) || '';
      d.oauthSessionId = '';
    }
    if (preset && preset.id !== 'custom_api_key') {
      if (byID('botLLMPName') && (!byID('botLLMPName').value.trim() || (d && d.mode === 'create'))) {
        byID('botLLMPName').value = preset.name;
      }
      if (byID('botLLMPProtocol') && preset.protocol) byID('botLLMPProtocol').value = preset.protocol;
      if (byID('botLLMPUrl') && preset.default_url) byID('botLLMPUrl').value = preset.default_url;
      if (byID('botLLMPModel') && preset.default_model) byID('botLLMPModel').value = preset.default_model;
    }
    var urlEl = byID('botLLMPUrl');
    if (urlEl) urlEl.readOnly = !!(preset && preset.url_locked);
    var status = byID('botLLMPOAuthStatus');
    if (status) status.textContent = '';
    setBotLLMPOAuthMode('login');
    setBotLLMPOAuthCodeRowVisible(false);
    var modelsBox = byID('botLLMPOAuthModels');
    if (modelsBox) modelsBox.innerHTML = '';
  }

  function renderBotLLMPOAuthModels(models) {
    var box = byID('botLLMPOAuthModels');
    if (!box) return;
    var list = Array.isArray(models) ? models : [];
    box.innerHTML = list.map(function (m) {
      return '<button type="button" class="btn-secondary" data-oauth-model="' + escapeHtml(m) + '">' + escapeHtml(m) + '</button>';
    }).join('');
    box.querySelectorAll('[data-oauth-model]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        if (byID('botLLMPModel')) byID('botLLMPModel').value = btn.getAttribute('data-oauth-model') || '';
      });
    });
  }

  function startBotLLMPOAuthLogin() {
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    if (!d) return;
    var preset = findBotLLMPresetById(byID('botLLMPAuth') ? byID('botLLMPAuth').value : '');
    if (!preset || preset.category !== 'oauth') return;
    stopBotLLMPOAuthPoll();
    var gen = d.oauthPollGen;
    var status = byID('botLLMPOAuthStatus');
    var startBtn = byID('botLLMPOAuthStart');
    if (status) status.textContent = '正在发起 OAuth 登录...';
    if (startBtn) startBtn.disabled = true;
    api('/api/admin/bots/llm/oauth/start', {
      method: 'POST',
      body: JSON.stringify({
        auth_kind: preset.auth_kind,
        edition: preset.edition || '',
        base_url: (byID('botLLMPUrl') && byID('botLLMPUrl').value || '').trim()
      })
    }).then(function (started) {
      if (!panel._llmDialog || panel._llmDialog.oauthPollGen !== gen) return;
      d.oauthSessionId = started.session_id || '';
      var msg = started.hint || '请在浏览器中完成授权登录...';
      if (started.user_code) msg = '设备码：' + started.user_code + ' — ' + msg;
      if (started.auth_url) {
        var popup = window.open(started.auth_url, '_blank', 'noopener');
        if (status) {
          status.innerHTML = escapeHtml(msg) + ' <a href="' + escapeHtml(started.auth_url) + '" target="_blank" rel="noopener">打开授权页</a>';
        }
        if (!popup && status) status.innerHTML += '（浏览器拦截了弹窗，请点击链接打开）';
      } else if (status) {
        status.textContent = msg;
      }
      setBotLLMPOAuthCodeRowVisible(!!started.needs_callback_paste);
      if (startBtn) startBtn.disabled = false;
      pollBotLLMPOAuthLogin(gen, d.oauthSessionId);
    }).catch(function (err) {
      if (status) status.textContent = '发起登录失败：' + messageOf(err);
      if (startBtn) startBtn.disabled = false;
    });
  }

  function pollBotLLMPOAuthLogin(gen, sessionId) {
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    if (!d || d.oauthPollGen !== gen || !sessionId) return;
    d.oauthTimer = setTimeout(function () {
      if (!panel._llmDialog || panel._llmDialog.oauthPollGen !== gen) return;
      api('/api/admin/bots/llm/oauth/status/' + encodeURIComponent(sessionId)).then(function (data) {
        if (!panel._llmDialog || panel._llmDialog.oauthPollGen !== gen) return;
        var status = byID('botLLMPOAuthStatus');
        if (data.status === 'ready') {
          d.oauthReady = true;
          if (data.base_url && byID('botLLMPUrl')) byID('botLLMPUrl').value = data.base_url;
          if (data.default_model && byID('botLLMPModel') && !byID('botLLMPModel').value.trim()) {
            byID('botLLMPModel').value = data.default_model;
          }
          if (Array.isArray(data.models) && data.models.length) {
            renderBotLLMPOAuthModels(data.models);
            byID('botLLMPModelList').innerHTML = data.models.map(function (m) { return '<option value="' + escapeHtml(m) + '"></option>'; }).join('');
          }
          if (status) status.textContent = '授权成功' + (data.account_label ? '（' + data.account_label + '）' : '') + '，点击保存即可生效。';
          setBotLLMPOAuthCodeRowVisible(false);
          return;
        }
        if (data.status === 'error') {
          if (status) status.textContent = '授权失败：' + (data.error || '未知错误');
          return;
        }
        pollBotLLMPOAuthLogin(gen, sessionId);
      }).catch(function () {
        pollBotLLMPOAuthLogin(gen, sessionId);
      });
    }, 1500);
  }

  function submitBotLLMPOAuthCode() {
    var panel = byID('tab-bots');
    var d = panel && panel._llmDialog;
    if (!d || !d.oauthSessionId) return;
    var raw = (byID('botLLMPOAuthCode') && byID('botLLMPOAuthCode').value || '').trim();
    if (!raw) {
      showToast('请先粘贴回调 URL 或授权码', 'error');
      return;
    }
    var btn = byID('botLLMPOAuthSubmit');
    var status = byID('botLLMPOAuthStatus');
    if (btn) btn.disabled = true;
    api('/api/admin/bots/llm/oauth/submit/' + encodeURIComponent(d.oauthSessionId), {
      method: 'POST',
      body: JSON.stringify({ callback_url: raw, code: raw })
    }).then(function (data) {
      if (btn) btn.disabled = false;
      d.oauthReady = true;
      stopBotLLMPOAuthPoll();
      if (data.base_url && byID('botLLMPUrl')) byID('botLLMPUrl').value = data.base_url;
      if (data.default_model && byID('botLLMPModel') && !byID('botLLMPModel').value.trim()) {
        byID('botLLMPModel').value = data.default_model;
      }
      if (Array.isArray(data.models) && data.models.length) renderBotLLMPOAuthModels(data.models);
      if (status) status.textContent = '授权成功，点击保存即可生效。';
      setBotLLMPOAuthCodeRowVisible(false);
    }).catch(function (err) {
      if (btn) btn.disabled = false;
      if (status) status.textContent = '提交授权码失败：' + messageOf(err);
    });
  }

  function refreshBotLLMProviderToken(providerId, btn) {
    if (!providerId) return;
    if (btn) btn.disabled = true;
    api('/api/admin/bots/llm/providers/' + encodeURIComponent(providerId) + '/refresh', { method: 'POST' }).then(function (view) {
      if (btn) btn.disabled = false;
      render(view || {});
      showToast('Token 已刷新', 'success');
    }).catch(function (err) {
      if (btn) btn.disabled = false;
      showToast('刷新 Token 失败：' + messageOf(err), 'error');
    });
  }

  function openLLMProviderDialog(mode, providerId) {
    var panel = byID('tab-bots');
    var modal = byID('botLLMPModal');
    if (!panel || !modal) return;
    if (mode === 'edit' && !providerId) return;
    var item = mode === 'edit' ? llmProviderFromID(providerId) : null;
    if (mode === 'edit' && !item) return;
    var t = text();
    llmDialogLabels();
    var preset = findBotLLMPresetForItem(item);
    var isOAuth = preset && preset.category === 'oauth';
    panel._llmDialog = {
      mode: mode === 'edit' ? 'edit' : 'create',
      id: item ? item.id : '',
      seq: 0,
      authKind: isOAuth ? preset.auth_kind : 'api_key',
      edition: (item && item.edition) || (preset && preset.edition) || '',
      wireAPI: (item && item.wire_api) || (preset && preset.wire_api) || '',
      oauthMode: 'login',
      oauthSessionId: '',
      oauthReady: false,
      oauthPollGen: 0,
      oauthTimer: 0
    };
    populateBotLLMPAuthSelect(preset ? preset.id : 'custom_api_key');
    loadBotLLMCatalog().then(function () {
      if (panel._llmDialog) populateBotLLMPAuthSelect(byID('botLLMPAuth') ? byID('botLLMPAuth').value : (preset ? preset.id : 'custom_api_key'));
    });
    setLabel('botLLMPModalTitle', item ? t.llmEditProvider : t.llmAdd);
    byID('botLLMPName').value = item ? item.name : '';
    var proto = item ? String(item.protocol || 'openai').toLowerCase() : 'openai';
    if (proto !== 'anthropic' && proto !== 'google_interactions') proto = 'openai';
    byID('botLLMPProtocol').value = proto;
    byID('botLLMPUrl').value = item ? item.url : '';
    byID('botLLMPUrl').readOnly = !!(preset && preset.url_locked);
    byID('botLLMPModel').value = item ? item.model : '';
    // A stored key never rounds-trips to the browser. A typed-but-unsaved key
    // (key_set false) lives only in this draft, so prefill it; a saved key
    // starts blank and the placeholder explains keep-on-blank.
    byID('botLLMPKey').value = item && !item.key_set ? (item.key || '') : '';
    byID('botLLMPKey').placeholder = item && item.key_set ? t.llmKeyKeep : '';
    var keyField = byID('botLLMPKeyField');
    var oauthPanel = byID('botLLMPOAuthPanel');
    if (keyField) keyField.hidden = !!isOAuth;
    if (oauthPanel) oauthPanel.hidden = !isOAuth;
    setBotLLMPOAuthMode('login');
    if (byID('botLLMPManualAccess')) byID('botLLMPManualAccess').value = (item && item.manual_access_token) || '';
    if (byID('botLLMPManualRefresh')) byID('botLLMPManualRefresh').value = (item && item.manual_refresh_token) || '';
    if (byID('botLLMPManualExpires')) byID('botLLMPManualExpires').value = (item && item.manual_expires_at) ? String(item.manual_expires_at) : '';
    if (byID('botLLMPManualEmail')) byID('botLLMPManualEmail').value = (item && (item.manual_email || item.account_label)) || '';
    if (byID('botLLMPOAuthStatus')) byID('botLLMPOAuthStatus').textContent = (isOAuth && item && item.key_set) ? '已保存 OAuth 凭据（留空保持不变，或重新登录/手工更新）' : '';
    setBotLLMPOAuthCodeRowVisible(false);
    if (byID('botLLMPOAuthCode')) byID('botLLMPOAuthCode').value = '';
    if (byID('botLLMPOAuthModels')) byID('botLLMPOAuthModels').innerHTML = '';
    var cache = item ? llmModelCacheOf(item.id) : null;
    byID('botLLMPModelList').innerHTML = llmModelOptionsHTML(cache && cache.models);
    byID('botLLMPModelsStatus').textContent = llmModelsStatusText(cache);
    var fetch = byID('botLLMPFetch');
    if (fetch) fetch.disabled = false;
    modal.hidden = false;
    var name = byID('botLLMPName');
    if (name && name.focus) name.focus();
  }

  function closeLLMProviderDialog() {
    stopBotLLMPOAuthPoll();
    var modal = byID('botLLMPModal');
    if (modal) modal.hidden = true;
    var panel = byID('tab-bots');
    if (panel) panel._llmDialog = null;
  }

  // Clicking the dimmed backdrop (not the panel) dismisses the dialog.
  function onBotLLMPModalOverlayClick(event) {
    if (event && event.target === byID('botLLMPModal')) closeLLMProviderDialog();
  }

  function onBotLLMPModalKeydown(event) {
    if (!event || event.key !== 'Escape') return;
    var modal = byID('botLLMPModal');
    if (modal && !modal.hidden) closeLLMProviderDialog();
  }

  // onLLMPDialogEdit retires an in-flight dialog fetch once its coordinates
  // change: the answer would describe an endpoint the form no longer holds.
  function onLLMPDialogEdit(event) {
    var target = event && event.target;
    if (!target || !target.id) return;
    if (target.id !== 'botLLMPUrl' && target.id !== 'botLLMPProtocol' && target.id !== 'botLLMPKey') return;
    var panel = byID('tab-bots');
    var dialog = panel && panel._llmDialog;
    if (!dialog) return;
    dialog.seq = (dialog.seq || 0) + 1;
    var list = byID('botLLMPModelList');
    if (list) list.innerHTML = '';
    var status = byID('botLLMPModelsStatus');
    if (status) status.textContent = '';
    var fetch = byID('botLLMPFetch');
    if (fetch && fetch.disabled) {
      fetch.disabled = false;
      fetch.textContent = text().llmFetchModels;
    }
  }

  // validateLLMProviderDraft enforces the same shape rules the server applies
  // to one provider row, plus the per-draft name rules.
  function validateLLMProviderDraft(item, draft) {
    var t = text();
    var name = String(item.name || '').trim();
    if (!name) return t.llmNeedName;
    var keyName = name.toLowerCase();
    if (keyName === 'hub-llm' || keyName === 'system-free' || keyName === botOfficialGroup) return t.llmReservedName;
    var duplicated = (draft.providers || []).some(function (other) {
      return other.id !== item.id && llmNamesConflict(String(other.name || '').trim().toLowerCase(), keyName);
    });
    if (duplicated) return t.llmDuplicateName;
    if (item.protocol !== 'openai' && item.protocol !== 'anthropic' && item.protocol !== 'google_interactions') return t.llmBadProtocol;
    if (!validServiceUrl(item.url)) return t.llmBadURL;
    if (!String(item.model || '').trim()) return t.llmNeedModel;
    var isOAuth = item.auth_kind && item.auth_kind !== 'api_key';
    if (isOAuth) {
      var hasOAuthCred = !!(item.login_session_id || String(item.manual_access_token || '').trim() || String(item.manual_refresh_token || '').trim() || item.key_set);
      if (!hasOAuthCred) return '请先完成 OAuth 授权登录，或切换到「手工输入 Token」填写凭据';
      return '';
    }
    if (!String(item.key || '').trim() && !item.key_set) return t.llmNeedKey;
    return '';
  }

  function saveLLMProviderDialog() {
    var panel = byID('tab-bots');
    var modal = byID('botLLMPModal');
    if (!panel || !modal || modal.hidden) return;
    var dialog = panel._llmDialog || { mode: 'create' };
    var existing = dialog.mode === 'edit' ? llmProviderFromID(dialog.id) : null;
    if (dialog.mode === 'edit' && !existing) return;
    var draft = llmDraft();
    var protoVal = (byID('botLLMPProtocol').value || 'openai').toLowerCase();
    if (protoVal !== 'anthropic' && protoVal !== 'google_interactions') protoVal = 'openai';
    var selPreset = byID('botLLMPAuth') ? findBotLLMPresetById(byID('botLLMPAuth').value) : null;
    var authKind = (selPreset && selPreset.category === 'oauth')
      ? selPreset.auth_kind
      : ((dialog.authKind && dialog.authKind !== 'api_key') ? dialog.authKind : 'api_key');
    var isOAuth = authKind !== 'api_key';
    var manualAccess = isOAuth && byID('botLLMPManualAccess') ? (byID('botLLMPManualAccess').value || '').trim() : '';
    var manualRefresh = isOAuth && byID('botLLMPManualRefresh') ? (byID('botLLMPManualRefresh').value || '').trim() : '';
    var manualExpiresRaw = isOAuth && byID('botLLMPManualExpires') ? Number(byID('botLLMPManualExpires').value || 0) : 0;
    var manualEmail = isOAuth && byID('botLLMPManualEmail') ? (byID('botLLMPManualEmail').value || '').trim() : '';
    var sameAuthKind = existing && String(existing.auth_kind || 'api_key') === authKind;
    var item = {
      id: existing ? existing.id : newLLMProviderID(),
      name: (byID('botLLMPName').value || '').trim(),
      protocol: protoVal,
      wire_api: dialog.wireAPI || (existing && existing.wire_api) || '',
      url: (byID('botLLMPUrl').value || '').trim(),
      model: (byID('botLLMPModel').value || '').trim(),
      key: isOAuth ? '' : (byID('botLLMPKey').value || '').trim(),
      key_set: sameAuthKind ? !!existing.key_set : false,
      auth_kind: authKind,
      edition: isOAuth ? (dialog.edition || '') : '',
      login_session_id: isOAuth && dialog.oauthReady ? (dialog.oauthSessionId || '') : '',
      manual_access_token: manualAccess,
      manual_refresh_token: manualRefresh,
      manual_expires_at: manualExpiresRaw > 0 ? Math.floor(manualExpiresRaw) : 0,
      manual_email: manualEmail,
      has_refresh_token: existing ? !!existing.has_refresh_token : !!manualRefresh,
      supports_refresh: existing ? !!existing.supports_refresh : isOAuth,
      token_expires_at: existing ? Number(existing.token_expires_at || 0) : (manualExpiresRaw > 0 ? Math.floor(manualExpiresRaw) : 0),
      account_label: manualEmail || (existing ? (existing.account_label || '') : '')
    };
    var error = validateLLMProviderDraft(item, draft);
    if (error) {
      showToast(error, 'error');
      return;
    }
    if (!existing) {
      if ((draft.providers || []).length >= 8) {
        showToast(text().llmLimit, 'error');
        return;
      }
      draft.providers.push(item);
    } else {
      var coordinatesChanged = existing.protocol !== item.protocol ||
        existing.url !== item.url ||
        String(existing.key || '') !== item.key;
      draft.providers = draft.providers.map(function (other) { return other.id === item.id ? item : other; });
      if (coordinatesChanged) clearLLMModelsFor(item.id);
    }
    panel._llmDirty = true;
    closeLLMProviderDialog();
    paintLLM();
  }

  // fetchLLMDialogModels fetches the catalog for the coordinates typed in the
  // dialog, which may differ from the saved provider yet. An edit reuses the
  // provider id so the hub can fall back to the stored key; the answer fills
  // the dialog datalist and, for an edit, every role picker on that provider.
  function fetchLLMDialogModels() {
    var panel = byID('tab-bots');
    var modal = byID('botLLMPModal');
    if (!panel || !modal || modal.hidden) return;
    var dialog = panel._llmDialog || { mode: 'create' };
    var url = (byID('botLLMPUrl').value || '').trim();
    var selPreset = byID('botLLMPAuth') ? findBotLLMPresetById(byID('botLLMPAuth').value) : null;
    var authKind = (selPreset && selPreset.category === 'oauth')
      ? selPreset.auth_kind
      : ((dialog.authKind && dialog.authKind !== 'api_key') ? dialog.authKind : 'api_key');
    var isOAuth = authKind !== 'api_key';
    var key = isOAuth
      ? (byID('botLLMPManualAccess') ? (byID('botLLMPManualAccess').value || '').trim() : '')
      : (byID('botLLMPKey').value || '').trim();
    var protoVal = (byID('botLLMPProtocol').value || 'openai').toLowerCase();
    var protocol = protoVal === 'anthropic' ? 'anthropic' : (protoVal === 'google_interactions' ? 'google_interactions' : 'openai');
    if (!validServiceUrl(url)) {
      showToast(text().llmBadURL, 'error');
      return;
    }
    var stored = dialog.mode === 'edit' ? llmProviderFromID(dialog.id) : null;
    var keySet = !!stored && !!stored.key_set && String(stored.auth_kind || 'api_key') === authKind;
    var sessionId = isOAuth && dialog.oauthReady ? (dialog.oauthSessionId || '') : '';
    if (!key && !keySet && !sessionId && protocol !== 'google_interactions') {
      showToast(isOAuth ? '请先完成 OAuth 授权登录（等待提示「授权成功」），或切换到「手工输入 Token」' : text().llmFetchNeedURL, 'error');
      return;
    }
    var body = { protocol: protocol, url: url };
    if (isOAuth) body.auth_kind = authKind;
    if (sessionId) body.login_session_id = sessionId;
    if (stored && keySet) body.provider_id = stored.id;
    if (key) body.key = key;
    dialog.seq = (dialog.seq || 0) + 1;
    var seq = dialog.seq;
    var fetch = byID('botLLMPFetch');
    if (fetch) {
      fetch.disabled = true;
      fetch.textContent = text().llmFetching;
    }
    api('/api/admin/bots/llm/models', { method: 'POST', body: JSON.stringify(body) }).then(function (result) {
      if (!panel._llmDialog || panel._llmDialog.seq !== seq) return;
      var models = result && Array.isArray(result.models) ? result.models : [];
      var cache = models.length ? { models: models, error: '' } : { models: null, error: text().llmModelsEmpty };
      var list = byID('botLLMPModelList');
      if (list) list.innerHTML = llmModelOptionsHTML(models);
      var status = byID('botLLMPModelsStatus');
      if (status) status.textContent = llmModelsStatusText(cache);
      if (stored) {
        llmModelCacheStore(stored.id, cache);
        refreshRoleModelPickers(stored.id);
      }
      if (!models.length) showToast(cache.error, 'info');
    }).catch(function (err) {
      if (!panel._llmDialog || panel._llmDialog.seq !== seq) return;
      var message = llmModelsMessage(err);
      var status = byID('botLLMPModelsStatus');
      if (status) status.textContent = message;
      showToast(message, 'error');
    }).then(function () {
      if (!panel._llmDialog || panel._llmDialog.seq !== seq) return;
      if (fetch) {
        fetch.disabled = false;
        fetch.textContent = text().llmFetchModels;
      }
    });
  }

  function addLLMProvider() {
    var draft = llmDraft();
    if ((draft.providers || []).length >= 8) {
      showToast(text().llmLimit, 'error');
      return;
    }
    openLLMProviderDialog('create');
  }

  // MaClaw treats these display names as one provider. The same set is
  // MaclawLLMProviderNameEqual on the server.
  var llmSameProviderNames = {
    '\u667a\u8c31\u7f16\u7a0b': true,
    '\u667a\u8c31 glm (coding)': true,
    'zhipu glm coding': true
  };

  function llmNamesConflict(left, right) {
    if (left === right) return true;
    return !!llmSameProviderNames[left] && !!llmSameProviderNames[right];
  }

  function llmDraftError(draft) {
    var t = text();
    var providers = draft.providers || [];
    for (var i = 0; i < providers.length; i += 1) {
      var error = validateLLMProviderDraft(providers[i], draft);
      if (error) return error;
    }
    // A role model override only exists on a real provider pin, and the same
    // shape rules the server enforces.
    var pinnedRoles = ['foreground', 'background', 'computer_use'];
    for (var r = 0; r < pinnedRoles.length; r += 1) {
      var role = (draft.roles || {})[pinnedRoles[r]];
      var roleModel = String((role && role.model) || '').trim();
      if (role && role.mode === 'pin' && roleModel && (roleModel.length > 128 || /[\r\n]/.test(roleModel))) {
        return t.llmRoleModelBad;
      }
    }
    var current = llmForegroundProvider(draft);
    if (!isBotDefaultGroup(current) && !providers.some(function (item) { return item.id === current; })) return t.llmBadCurrent;
    return '';
  }

  function llmRoleRequest(role, key) {
    // Foreground is the default route: a legacy row stored as inherit pins
    // the settings' current provider instead of the official group.
    if (key === 'foreground') {
      var pinned = llmForegroundProvider(llmDraft());
      var out = { mode: 'pin', provider: isBotDefaultGroup(pinned) ? botOfficialGroup : pinned };
      var pinnedModel = role && role.mode === 'pin' ? String(role.model || '').trim() : '';
      if (!isBotDefaultGroup(out.provider) && pinnedModel) out.model = pinnedModel;
      return out;
    }
    var mode = role && role.mode ? role.mode : 'inherit';
    var request = { mode: mode };
    if (mode === 'pin') {
      var provider = isBotDefaultGroup(role.provider) ? botOfficialGroup : String(role.provider || '');
      request.provider = provider;
      // An empty model keeps the provider's default; only a real provider
      // pin carries an override.
      if (!isBotDefaultGroup(provider) && String(role.model || '').trim()) {
        request.model = String(role.model).trim();
      }
    }
    return request;
  }

  function providerVisionRequest(item, draft) {
    var models = {};
    function add(model) {
      model = String(model || '').trim();
      if (!model) return;
      var key = model.toLowerCase();
      if (models[key]) return;
      var record = visionRecord(item, model);
      var override = record && (record.override === 'on' || record.override === 'off') ? record.override : 'auto';
      models[key] = { model: model, override: override };
    }
    add(item.model);
    ['foreground', 'background', 'computer_use', 'grounder'].forEach(function (key) {
      var role = (draft.roles || {})[key] || {};
      if (role.mode !== 'pin' || role.provider !== item.id || isBotDefaultGroup(role.provider)) return;
      add(String(role.model || '').trim() || item.model);
    });
    return Object.keys(models).map(function (key) { return models[key]; });
  }

  // detectRoleVision probes one pinned role's provider+model. The probe can
  // take up to the server's 25s timeout and come back inconclusive (the
  // provider neither described nor refused the image), so the affected
  // buttons show a busy label while it runs and an inconclusive answer gets
  // its own toast instead of a silent no-op. Every role row showing the same
  // provider+model shares the answer; probes of different pairs may run
  // concurrently, keyed by provider|model.
  function detectRoleVision(key) {
    var draft = llmDraft();
    var role = (draft.roles || {})[key] || {};
    if (role.mode !== 'pin' || isBotDefaultGroup(role.provider)) return;
    var provider = llmProviderFromID(role.provider);
    var model = roleEffectiveModel(draft, key);
    if (!provider || !model) {
      showToast(text().llmNeedModel, 'error');
      return;
    }
    var isOAuth = provider.auth_kind && provider.auth_kind !== 'api_key';
    var hasDraftCred = !!(
      provider.key_set ||
      String(provider.key || '').trim() ||
      (isOAuth && (provider.login_session_id || String(provider.manual_access_token || '').trim() || String(provider.manual_refresh_token || '').trim()))
    );
    if (!hasDraftCred) {
      showToast(isOAuth ? '请先完成 OAuth 授权登录或手工输入 Token' : text().llmNeedKey, 'error');
      return;
    }
    if (!provider.key_set) {
      var savePromise = saveLLM();
      if (!savePromise || typeof savePromise.then !== 'function') return;
      return savePromise.then(function () {
        var fresh = llmProviderFromID(provider.id);
        if (!fresh || !fresh.key_set) return;
        var rec = visionRecord(fresh, model);
        if (rec && rec.known) return;
        return detectRoleVision(key);
      });
    }
    var panel = byID('tab-bots');
    var wanted = String(model).trim();
    var busyKey = provider.id + '|' + wanted;
    if (panel) {
      panel._llmVisionBusy = panel._llmVisionBusy || {};
      if (panel._llmVisionBusy[busyKey]) return;
      panel._llmVisionBusy[busyKey] = true;
    }
    // Buttons on every role row pinned to the same provider+model go busy:
    // the answer lands on all of them.
    var rows = ['foreground', 'background', 'computer_use', 'grounder'].filter(function (row) {
      var item = (draft.roles || {})[row] || {};
      return item.mode === 'pin' && item.provider === provider.id
        && String(roleEffectiveModel(draft, row) || '').trim() === wanted;
    });
    var t = text();
    var busyButtons = [];
    rows.forEach(function (row) {
      var button = byID('botLLMRoleVisionDetect_' + row);
      if (button) {
        button.disabled = true;
        button.textContent = t.llmVisionProbing;
        busyButtons.push(button);
      }
    });
    var done = function () {
      if (panel && panel._llmVisionBusy) delete panel._llmVisionBusy[busyKey];
      busyButtons.forEach(function (button) {
        button.disabled = false;
        button.textContent = t.llmVisionDetect;
      });
    };
    return api('/api/admin/bots/llm/vision', { method: 'POST', body: JSON.stringify({ id: provider.id, model: model }) }).then(function (view) {
      var providers = view && view.llm && view.llm.providers || [];
      var fresh = null;
      for (var i = 0; i < providers.length; i += 1) {
        if (providers[i].id === provider.id) fresh = providers[i];
      }
      // The provider (or its row) may have gone away during the probe; the
      // draft no longer holds it, so neither its vision rows nor an
      // inconclusive toast belong here.
      if (!fresh || !llmProviderFromID(provider.id)) return;
      provider.vision = (fresh.vision || []).map(function (row) {
        return {
          model: String(row.model || ''),
          override: row.override === 'on' || row.override === 'off' ? row.override : 'auto',
          known: !!row.known,
          supported: !!row.supported,
          detected_at: String(row.detected_at || '')
        };
      });
      rows.forEach(refreshRoleVision);
      // An inconclusive probe leaves the chip unchanged; say so instead of
      // letting the button look dead.
      var record = visionRecord(provider, model);
      if (!record || !record.known) showToast(text().llmVisionInconclusive, 'info');
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(done);
  }

  function llmRequestBody(draft) {
    var roles = normalizeDraftRoles(draft && draft.roles, draft || {});
    var current = llmForegroundProvider(draft);
    return {
      current: isBotDefaultGroup(current) ? botOfficialGroup : current,
      providers: (draft.providers || []).map(function (item) {
        var out = {
          id: item.id,
          name: String(item.name || '').trim(),
          protocol: String(item.protocol || '').toLowerCase(),
          url: String(item.url || '').trim(),
          model: String(item.model || '').trim(),
          vision: providerVisionRequest(item, draft)
        };
        if (item.wire_api) out.wire_api = String(item.wire_api);
        if (item.auth_kind && item.auth_kind !== 'api_key') {
          out.auth_kind = String(item.auth_kind);
          if (item.edition) out.edition = String(item.edition);
          if (item.login_session_id) out.login_session_id = String(item.login_session_id);
          if (item.manual_access_token) out.manual_access_token = String(item.manual_access_token);
          if (item.manual_refresh_token) out.manual_refresh_token = String(item.manual_refresh_token);
          if (item.manual_expires_at > 0) out.manual_expires_at = Number(item.manual_expires_at);
          if (item.manual_email) out.manual_email = String(item.manual_email);
        }
        var key = String(item.key || '').trim();
        if (key) out.key = key;
        return out;
      }),
      roles: {
        foreground: llmRoleRequest(roles.foreground, 'foreground'),
        background: llmRoleRequest(roles.background, 'background'),
        computer_use: llmRoleRequest(roles.computer_use, 'computer_use'),
        grounder: llmRoleRequest(roles.grounder, 'grounder')
      }
    };
  }

  function saveLLM() {
    var panel = byID('tab-bots');
    if (panel && panel._llmSaving) return;
    var draft = llmDraft();
    var error = llmDraftError(draft);
    if (error) {
      showToast(error, 'error');
      return;
    }
    var sent = JSON.stringify(llmRequestBody(draft));
    if (panel) panel._llmSaving = true;
    var button = byID('botLLMSave');
    if (button) button.disabled = true;
    return api('/api/admin/bots/llm', { method: 'PUT', body: sent }).then(function (view) {
      // The request stored one draft. A keystroke after it left is another
      // draft, so the success line must not say the form now on screen is saved.
      var same = !!(panel && JSON.stringify(llmRequestBody(llmDraft())) === sent);
      if (same) panel._llmDirty = false;
      render(view || {});
      showToast(same ? text().llmSaved : text().llmSavedStale, same ? 'success' : 'info');
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () {
      if (panel) panel._llmSaving = false;
      if (button) button.disabled = false;
    });
  }

  function validServiceUrl(value) {
    var raw = String(value || '').trim();
    var parsed;
    try { parsed = new URL(raw); } catch (err) { return false; }
    var host = String(parsed.hostname || '').toLowerCase().replace(/\.+$/, '');
    if (host === 'node.invalid' || host.endsWith('.node.invalid')) return false;
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.host && !parsed.username && !parsed.password;
  }

  // Which desktop service runs on a node, and whether anybody uses it. The
  // node list and the desktop service list are two views of one panel, so
  // the join lives here, next to the words that explain it.
  function desktopServiceOnNode(nodeID) {
    var id = String(nodeID || '').trim();
    if (!id) return null;
    var panel = byID('botDesktopHost');
    var view = (panel && panel._view) || {};
    var server = null;
    (view.servers || []).forEach(function (item) {
      if (item && String(item.node_id || '').trim() === id) server = item;
    });
    if (!server) return null;
    var assigned = (view.assignments || []).some(function (item) {
      return item && String(item.server_id || '').trim() === String(server.id || '').trim();
    });
    return { id: server.id, name: server.name || server.id, assigned: assigned };
  }

  // nodeDesktopServiceHTML is the line under a node row: the desktop
  // service that runs on it, or a short note that it has none yet.
  function nodeDesktopServiceHTML(node) {
    var t = text();
    var info = desktopServiceOnNode(node && node.id);
    if (!info) {
      if (node && node.has_desktopd) {
        return '<span class="bot-node-service">' + escapeHtml(t.nodeNoDesktopService) + '</span>';
      }
      return '';
    }
    var state = info.assigned ? t.nodeServiceAssigned : t.nodeServiceUnassigned;
    return '<span class="bot-node-service">' + escapeHtml(t.nodeDesktopService + ': ' + info.name)
      + ' (' + escapeHtml(state) + ')</span>';
  }
  global.mbotNodeDesktopServiceHTML = nodeDesktopServiceHTML;

  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.registerTab === 'function') {
    global.AdminTabRegistry.registerTab({
      id: 'bots',
      title: function () { return text().title; },
      subtitle: function () { return text().subtitle; },
      onOpen: openBotTab
    });
  }
  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(applyBotI18n);
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', applyBotI18n);
  } else {
    applyBotI18n();
  }
})(window);
