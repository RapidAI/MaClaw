(function (global) {
  'use strict';

  // Keep in step with corelib/desktop (DefaultImage, DefaultMemory, DefaultCPUs, DefaultShmSize).
  var defaults = { image: 'maclaw-gui:2', memory: '3g', cpus: '1.5', shm: '1g' };
  var editingId = '';
  // The service being edited, and the real address it answers on. A node
  // owns the address of a bound service, so the edit dialog keeps the last
  // real one to hand back when the admin takes the service off the node.
  var editingServer = null;
  var nodeFreeBaseURL = '';
  // Probe answers, keyed by service id, so the result stays under the
  // service it belongs to.
  var probeResults = {};
  // Capability answers, keyed by service id the same way: the report of
  // one service stays under that service.
  var capabilityResults = {};
  // Bumped when the noVNC frame is closed, so a request still in flight does
  // not reopen a frame the admin just dismissed.
  var vncRequestSeq = 0;
  // The live frame, so a second click hands the keyboard back to it instead of
  // tearing the VNC session down and reconnecting. vncUser keeps that reuse
  // from showing the previous user after the dropdown moved on.
  var vncFrame = null;
  var vncUser = '';

  var copy = {
    zh: {
      servers: 'Docker \u670d\u52a1',
      hint: 'MBot \u9700\u8981\u4e91\u684c\u9762\u65f6\uff0cHub \u6309\u7528\u6237\u3001\u90e8\u95e8\u6216\u5168\u5c40\u9009\u62e9\u8fd9\u91cc\u7684 Docker \u670d\u52a1\u3002',
      name: '\u540d\u79f0',
      url: '\u670d\u52a1\u5730\u5740',
      token: '\u8bbf\u95ee\u4ee4\u724c',
      tokenHint: '\u6dfb\u52a0\u670d\u52a1\u65f6\u5fc5\u586b\u3002',
      tokenKeep: '\u4fee\u6539\u65f6\u7559\u7a7a\u5219\u4e0d\u6539\u5df2\u4fdd\u5b58\u7684\u4ee4\u724c\u3002',
      tokenSet: '\u4ee4\u724c\u5df2\u4fdd\u5b58',
      tokenMissing: '\u5c1a\u672a\u4fdd\u5b58\u4ee4\u724c',
      image: '\u955c\u50cf',
      memory: '\u5185\u5b58',
      cpus: 'CPU',
      shm: '\u5171\u4eab\u5185\u5b58',
      add: '\u6dfb\u52a0\u670d\u52a1',
      saveEdit: '\u4fdd\u5b58\u4fee\u6539',
      cancel: '\u53d6\u6d88',
      edit: '\u4fee\u6539',
      assignments: '\u5206\u914d',
      assignHint: '\u7528\u6237\u4f18\u5148\uff0c\u5176\u6b21\u662f\u6240\u5728\u90e8\u95e8\uff08\u542b\u4e0a\u7ea7\uff09\uff0c\u6700\u540e\u662f\u5168\u5c40\u3002',
      scope: '\u8303\u56f4',
      global: '\u5168\u5c40\u7528\u6237',
      department: '\u90e8\u95e8',
      user: '\u7528\u6237',
      target: '\u90e8\u95e8\u6216\u7528\u6237',
      targetPick: '\u8bf7\u9009\u62e9',
      targetEmpty: '\u7ec4\u7ec7\u673a\u6784\u52a0\u8f7d\u540e\u53ef\u9009',
      userEmpty: '\u8fd8\u6ca1\u6709\u53ef\u68c0\u67e5\u7684\u7528\u6237\u3002\u5148\u5728\u5f00\u901a\u8303\u56f4\u91cc\u6388\u6743\uff0c\u5e76\u5728\u4e0a\u65b9\u5206\u914d Docker \u670d\u52a1',
      server: 'Docker \u670d\u52a1',
      assign: '\u4fdd\u5b58\u5206\u914d',
      relayDelay: '\u8fd9\u4e2a\u7ec4\u5408\u5ef6\u8fdf\u8f83\u9ad8',
      desktop: '\u68c0\u67e5\u684c\u9762',
      desktopHint: '\u6309\u7528\u6237\u5217\u51fa\u53ef\u68c0\u67e5\u7684\u684c\u9762\uff1aLinux \u7535\u8111\u3001Android \u5e73\u677f/\u624b\u673a Bot\uff0c\u4ee5\u53ca\u7528\u6237\u6ce8\u518c\u7684\u684c\u9762\u73af\u5883\u7535\u8111\uff08Windows/Linux/macOS\uff09\u548c iOS \u6a21\u62df\u5668\u3002\u53ea\u5217\u51fa\u5f00\u901a\u8303\u56f4\u91cc\u5df2\u6388\u6743\u3001\u4e14\u80fd\u89e3\u6790\u5230\u684c\u9762\u7684\u7528\u6237\u3002',
      desktopLinux: 'Linux \u7535\u8111',
      desktopWindows: 'Windows \u7535\u8111',
      desktopHost: '\u7535\u8111',
      desktopAndroidTablet: 'Android \u5e73\u677f',
      desktopAndroidPhone: 'Android \u624b\u673a',
      desktopMacos: 'macOS \u7535\u8111',
      desktopIosSim: 'iOS \u6a21\u62df\u5668',
      desktopStopSelf: '\u6b64\u684c\u9762\u7531\u5b83\u81ea\u5df1\u7ba1\u7406\uff0c\u4e0d\u5728\u8fd9\u91cc\u505c\u6b62',
      userId: '\u684c\u9762',
      start: '\u521b\u5efa\u684c\u9762',
      stop: '\u505c\u6b62\u684c\u9762',
      view: 'VNC \u67e5\u770b',
      viewOpened: 'VNC \u5df2\u6253\u5f00',
      viewMissing: 'Docker \u670d\u52a1\u6ca1\u6709\u8fd4\u56de VNC \u5730\u5740',
      close: '\u5173\u95ed',
      viewNewTab: '\u65b0\u7a97\u53e3\u6253\u5f00',
      viewHold: '\u5173\u95ed\u6b64\u7a97\u53e3\u4e0d\u4f1a\u505c\u6b62\u684c\u9762\uff1a\u684c\u9762\u4f1a\u4fdd\u6301\u8fd0\u884c 30 \u5206\u949f\uff0c\u4e5f\u53ef\u4ee5\u76f4\u63a5\u70b9\u300c\u505c\u6b62\u684c\u9762\u300d\u3002',
      remove: '\u5220\u9664',
      nodeRotate: '\u8f6e\u6362\u5bc6\u94a5',
      empty: '\u8fd8\u6ca1\u6709 Docker \u670d\u52a1\u3002',
      saved: '\u5df2\u4fdd\u5b58',
      started: '\u5df2\u8bf7\u6c42\u521b\u5efa\u684c\u9762',
      stopped: '\u5df2\u8bf7\u6c42\u505c\u6b62\u684c\u9762',
      working: '\u6b63\u5728\u8bf7\u6c42...',
      statusRunning: '\u8fd0\u884c\u4e2d',
      statusStopped: '\u5df2\u505c\u6b62',
      confirmDelete: '\u5220\u9664\u8fd9\u4e2a Docker \u670d\u52a1\uff1f',
      confirmUnassign: '\u53d6\u6d88\u8fd9\u4e2a\u5206\u914d\uff1f',
      needServer: '\u8bf7\u5148\u6dfb\u52a0 Docker \u670d\u52a1',
      needFields: '\u8bf7\u586b\u5199\u540d\u79f0\u548c\u670d\u52a1\u5730\u5740',
      badUrl: '\u670d\u52a1\u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934',
      badDirectUrl: '\u76f4\u8fde\u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934',
      badResources: '\u8bf7\u68c0\u67e5\u955c\u50cf\u3001\u5185\u5b58\u3001CPU \u548c\u5171\u4eab\u5185\u5b58',
      assignedDelete: '\u5148\u53d6\u6d88\u5206\u914d\uff0c\u518d\u5220\u9664\u8fd9\u4e2a\u670d\u52a1',
      alreadyAssigned: '\u8fd9\u4e2a\u8303\u56f4\u5df2\u7ecf\u5206\u914d\u8fc7\u4e86',
      notAssigned: '\u8fd9\u4e2a\u7528\u6237\u8fd8\u6ca1\u6709\u5206\u914d\u5230 Docker \u670d\u52a1',
      failed: '\u64cd\u4f5c\u5931\u8d25',
      nodeDoc: '\u5185\u7f51\u8282\u70b9\u4e0d\u8981\u586b\u4e0a\u9762\u7684\u5730\u5740\u3002\u628a\u8fd9\u4efd\u8bf4\u660e\u4ea4\u7ed9\u5185\u7f51\u673a\u5668\u4e0a\u7684 agent\uff1a',
      nodeName: '\u5185\u7f51\u8282\u70b9\u540d\u79f0',
      needNodeName: '\u8bf7\u586b\u5199\u8282\u70b9\u540d\u79f0',
      nodeCode: '\u751f\u6210\u5185\u7f51\u6ce8\u518c\u7801',
      nodeCodeReady: '\u628a\u6ce8\u518c\u7801\u4ea4\u7ed9\u5185\u7f51 agent\uff0c3 \u5c0f\u65f6\u5185\u6709\u6548\uff0c\u53ea\u80fd\u7528\u4e00\u6b21\uff1a',
      nodeCodeCopy: '\u590d\u5236',
      nodeCodeCopied: '\u5df2\u590d\u5236',
      nodeCodeCopyDone: '\u6ce8\u518c\u7801\u5df2\u590d\u5236',
      nodeCodeCopyFailed: '\u590d\u5236\u5931\u8d25\uff0c\u8bf7\u624b\u52a8\u590d\u5236',
      nodesTitle: 'MBot \u8282\u70b9',
      nodesHint: '\u516c\u7f51\u8282\u70b9\u7528\u4e0b\u9762\u7684\u670d\u52a1\u5730\u5740\u6dfb\u52a0\u3002\u5185\u7f51\u8282\u70b9\u53ea\u53d1\u6ce8\u518c\u7801\u3002',
      nodeEmpty: '\u8fd8\u6ca1\u6709\u5185\u7f51\u8282\u70b9\u3002',
      nodeOnline: '\u5728\u7ebf',
      nodeOffline: '\u79bb\u7ebf',
      nodeDesktop: 'desktopd',
      nodeSrv: 'srv',
      nodeVersion: '\u7248\u672c',
      nodePersonal: '\u4e2a\u4eba',
      nodeOwner: '\u6ce8\u518c\u8d26\u53f7',
      nodeIssuer: '\u53d1\u7801\u7ba1\u7406\u5458',
      nodeRegisteredAt: '\u6ce8\u518c\u65f6\u95f4',
      nodeLastSeen: '\u6700\u8fd1\u5728\u7ebf',
      nodeDirect: '\u76f4\u8fde',
      nodeDirectBase: '\u5185\u7f51\u76f4\u8fde\u5730\u5740',
      confirmDeleteNode: '\u5220\u9664\u8fd9\u4e2a MBot \u8282\u70b9\uff1f',
      nodeSettings: '\u8bbe\u7f6e',
      nodeOwnerScope: '\u4f7f\u7528\u8303\u56f4',
      nodeOwnerShared: '\u5171\u4eab\uff08\u5206\u914d\u7ed9\u4efb\u4f55\u5e10\u6237\uff09',
      nodeOwnerExclusive: '\u72ec\u4eab',
      nodeWithoutDesktop: '\u8fd9\u4e2a\u8282\u70b9\u6ca1\u6709\u684c\u9762\u670d\u52a1\u8bb0\u5f55\uff1a\u4f7f\u7528\u8303\u56f4\u53ea\u5f71\u54cd\u79c1\u6709\u4e91\u7aef\u670d\u52a1\uff08\u4e91\u7aef agent\uff09\uff0c\u4e0d\u4f1a\u51fa\u73b0\u5728\u7528\u6237\u7684\u7535\u8111\u5217\u8868\u91cc\uff1b\u88c5\u4e0a desktopd \u4e4b\u540e\u624d\u4f1a\u6709\u7535\u8111\u3002',
      serverShared: '\u5171\u7528',
      serverPersonal: '\u72ec\u4eab',
      exclusiveAssign: '\u8be5\u670d\u52a1\u662f\u72ec\u4eab\u684c\u9762\uff0c\u53ea\u80fd\u5206\u914d\u7ed9\u5b83\u7684\u5e10\u53f7\uff0c\u6216\u5728\u8282\u70b9\u8bbe\u7f6e\u91cc\u6539\u4e3a\u5171\u4eab',
      originNode: '\u8282\u70b9\u96a7\u9053',
      originDirect: '\u76f4\u8fde\u5730\u5740',
      pictureReady: '\u753b\u9762\u53ef\u7528',
      pictureNodeOffline: '\u8282\u70b9\u96a7\u9053\u79bb\u7ebf',
      pictureNoNode: '\u672a\u7ed1\u5b9a\u8282\u70b9\uff0c\u9700\u68c0\u67e5',
      pictureBaseUndiallable: '\u670d\u52a1\u5730\u5740\u4e0d\u53ef\u8fbe',
      picturePublishedUndiallable: '\u53d1\u5e03\u5730\u5740\u4e0d\u53ef\u8fbe',
      pictureOldDesktopd: '\u684c\u9762\u670d\u52a1\u7248\u672c\u8fc7\u65e7',
      probeReachable: '\u53ef\u8fbe',
      probeUnreachable: '\u4e0d\u53ef\u8fbe',
      probePublished: '\u53d1\u5e03\u5730\u5740',
      probeEffective: '\u5b9e\u9645\u5730\u5740',
      probeReason: '\u539f\u56e0',
      probeDetail: '\u8be6\u60c5',
      probeWorking: '\u68c0\u67e5\u4e2d...',
      check: '\u68c0\u67e5',
      bindNode: '\u7ed1\u5b9a\u8282\u70b9',
      bindNodeNone: '\u4e0d\u7ed1\u5b9a\u8282\u70b9',
      nodeAddressLocked: '\u5730\u5740\u7531\u8282\u70b9\u751f\u6210\uff0c\u4e0d\u80fd\u624b\u5de5\u4fee\u6539',
      unbindNeedsRealUrl: '\u89e3\u9664\u7ed1\u5b9a\u9700\u8981\u586b\u5199\u771f\u5b9e\u4e14\u53ef\u8fbe\u7684\u670d\u52a1\u5730\u5740',
      capTitle: '\u673a\u5668\u80fd\u529b',
      capCheck: '\u67e5\u770b\u80fd\u529b',
      capRefresh: '\u5237\u65b0\u80fd\u529b',
      capLive: '\u5b9e\u65f6',
      capStale: '\u4e0a\u6b21\u4e0a\u62a5',
      capReading: '\u8bfb\u53d6\u4e2d\u2026',
      capFailed: '\u8bfb\u53d6\u5931\u8d25',
      capLinux: 'Linux \u7535\u8111',
      capWindows: 'Windows \u7535\u8111',
      capMacos: 'macOS \u7535\u8111',
      capAndroidTablet: 'Android \u5e73\u677f',
      capAndroidPhone: 'Android \u624b\u673a',
      capTypes: '\u684c\u9762\u7c7b\u578b',
      capEnv: '\u8fd0\u884c\u73af\u5883',
      capDocker: 'Docker',
      capImages: '\u955c\u50cf',
      capADB: 'adb',
      capBinder: 'binderfs',
      capIsolation: '\u7528\u6237\u9694\u79bb',
      capOn: '\u5df2\u5f00\u542f',
      capOff: '\u672a\u5f00\u542f',
      capOk: '\u53ef\u7528',
      capNo: '\u4e0d\u53ef\u7528',
      capReady: '\u5df2\u5c31\u7eea',
      capPulling: '\u62c9\u53d6\u4e2d',
      capPullFailed: '\u62c9\u53d6\u5931\u8d25',
      capRetryImage: '\u91cd\u8bd5',
      capMissingImage: '\u7f3a\u955c\u50cf',
      capRepairImage: '\u8865\u9f50\u955c\u50cf',
      capRepairBinder: '\u6302\u8f7d binderfs',
      capRepairing: '\u4fee\u590d\u4e2d\u2026',
      capRepairSent: '\u5df2\u4ea4\u7ed9\u8be5\u670d\u52a1\u5904\u7406',
      capDetail: '\u8be6\u60c5',
      capAt: '\u91c7\u96c6\u65f6\u95f4',
      nodeIdLabel: '\u8282\u70b9 ID',
      nodeIsolationUnknown: '\u672a\u62a5\u544a',
      nodeSrvService: '\u670d\u52a1\u8282\u70b9',
      nodeSrvServiceText: '\u628a\u8fd9\u53f0\u673a\u5668\u7684 maclawsrv \u7528\u4f5c\u670d\u52a1\u8282\u70b9',
      nodeSrvServiceHint: '\u5f00\u542f\u540e\uff0c\u8fd9\u53f0\u673a\u5668\u7684 maclawsrv \u4f5c\u670d\u52a1\u8282\u70b9\uff1a\u65b0\u5efa\u7684 Bot \u76f4\u63a5\u8dd1\u5728\u5b83\u4e0a\u9762\uff0c\u80fd\u8fde\u5185\u7f51\u6a21\u578b\uff1b\u5df2\u7ecf\u5efa\u597d\u7684 Bot \u4e0d\u53d7\u5f71\u54cd\u3002',
      nodeSrvServiceOff: '\u5173\u95ed\u540e\uff0c\u8fd9\u53f0\u673a\u5668\u7684 maclawsrv \u4e0d\u518d\u63a5\u65b0 Bot\uff1b\u5df2\u7ecf\u5efa\u597d\u7684 Bot \u4ecd\u5728\u8fd9\u91cc\u8dd1\u3002',
      nodeSrvServiceTag: '\u670d\u52a1\u8282\u70b9',
      nodeSrvSecret: 'srv \u7ba1\u7406\u5bc6\u94a5',
      nodeSrvSecretHint: '\u8282\u70b9\u4e0a /etc/maclaw/maclawsrv.env \u91cc\u7684 MACLAW_ADMIN_SECRET\uff1bHub \u5df2\u7ecf\u6709\u8bb0\u5f55\u65f6\u53ef\u4ee5\u7559\u7a7a\u3002',
      nodeSrvSecretNeeded: 'Hub \u8fd8\u6ca1\u6709\u8fd9\u4e2a\u8282\u70b9\u7684 srv \u5bc6\u94a5\uff0c\u8bf7\u5148\u586b\u4e0a\u3002',
      nodeSrvNoSrv: '\u8fd9\u4e2a\u8282\u70b9\u6ca1\u6709 maclawsrv\uff0c\u4e0d\u80fd\u4f5c\u670d\u52a1\u8282\u70b9\u3002',
      nodeSrvNeedOwner: '\u5148\u9009\u4f7f\u7528\u8303\u56f4\uff08\u8d26\u53f7\uff09\uff0c\u518d\u5f00\u542f\u3002',
      nodeSrvBound: '\u5df2\u7ed1\u5b9a\u8d26\u53f7',
      nodeSrvStopped: '\u8fd9\u4e2a\u8282\u70b9\u7684 maclawsrv \u4e0d\u518d\u4f5c\u4e3a\u670d\u52a1\u8282\u70b9\uff1a\u4e4b\u540e\u65b0\u5efa\u7684 Bot \u4f1a\u8dd1\u5728\u4e91\u7aef srv\uff1b\u5df2\u7ecf\u5efa\u5728\u8fd9\u53f0\u673a\u5668\u4e0a\u7684 Bot \u4ecd\u5728\u8282\u70b9 srv \u4e0a\u8fd0\u884c\u3002'
    },
    en: {
      servers: 'Docker services',
      hint: 'When an MBot needs a cloud desktop, Hub picks a Docker service here by user, department, or everyone.',
      name: 'Name',
      url: 'Service URL',
      token: 'Access token',
      tokenHint: 'Required when adding a service.',
      tokenKeep: 'Leave blank while editing to keep the saved token.',
      tokenSet: 'Token saved',
      tokenMissing: 'No token saved',
      image: 'Image',
      memory: 'Memory',
      cpus: 'CPU',
      shm: 'Shared memory',
      add: 'Add service',
      saveEdit: 'Save changes',
      cancel: 'Cancel',
      edit: 'Edit',
      assignments: 'Assignments',
      assignHint: 'A user match wins, then that user\'s department chain, then everyone.',
      scope: 'Scope',
      global: 'Everyone',
      department: 'Department',
      user: 'User',
      target: 'Department or user',
      targetPick: 'Choose',
      targetEmpty: 'Available after the organization loads',
      userEmpty: 'No one to check yet. Enable a user or department under Who can use MBots, and assign a Docker service above',
      server: 'Docker service',
      assign: 'Save assignment',
      relayDelay: 'This pairing goes through the Hub, so it is slower',
      desktop: 'Check a desktop',
      desktopHint: 'Lists the desktops an admin can check: Linux computers, Android tablet/phone bots, and the desktop-environment computers users registered (Windows/Linux/macOS and the iOS Simulator). Only users enabled under Who can use MBots whose desktop resolves are listed.',
      desktopLinux: 'Linux computer',
      desktopWindows: 'Windows computer',
      desktopHost: 'Computer',
      desktopAndroidTablet: 'Android tablet',
      desktopAndroidPhone: 'Android phone',
      desktopMacos: 'macOS computer',
      desktopIosSim: 'iOS Simulator',
      desktopStopSelf: 'This desktop is managed by its own machine and is not stopped here',
      userId: 'Desktop',
      start: 'Create desktop',
      stop: 'Stop desktop',
      view: 'View VNC',
      viewOpened: 'VNC opened',
      viewMissing: 'The Docker service returned no VNC address',
      close: 'Close',
      viewNewTab: 'Open in new tab',
      viewHold: 'Closing this window does not stop the desktop. It stays up for 30 minutes, or until you press Stop desktop.',
      remove: 'Delete',
      nodeRotate: 'New secret',
      empty: 'No Docker services yet.',
      saved: 'Saved',
      started: 'Create request sent',
      stopped: 'Stop request sent',
      working: 'Requesting...',
      statusRunning: 'Running',
      statusStopped: 'Stopped',
      confirmDelete: 'Delete this Docker service?',
      confirmUnassign: 'Remove this assignment?',
      needServer: 'Add a Docker service first',
      needFields: 'Enter a name and service URL',
      badUrl: 'The service URL must start with http:// or https://',
      badDirectUrl: 'The direct URL must start with http:// or https://',
      badResources: 'Check the image, memory, CPU, and shared memory',
      assignedDelete: 'Remove its assignments before deleting this service',
      alreadyAssigned: 'This scope already has an assignment',
      notAssigned: 'No Docker service is assigned to this user',
      failed: 'Request failed',
      nodeDoc: 'An intranet node does not use the address above. Give this page to the agent on that machine:',
      nodeName: 'Intranet node name',
      needNodeName: 'Enter a node name',
      nodeCode: 'Issue an intranet code',
      nodeCodeReady: 'Give this code to the intranet agent. It works once, for 3 hours:',
      nodeCodeCopy: 'Copy',
      nodeCodeCopied: 'Copied',
      nodeCodeCopyDone: 'Registration code copied',
      nodeCodeCopyFailed: 'Copy failed, please copy manually',
      nodesTitle: 'MBot nodes',
      nodesHint: 'Add a public node with the service address below. An intranet node only gets a code. Give that code to the agent; do not type it into a service URL.',
      nodeEmpty: 'No intranet nodes yet.',
      nodeOnline: 'Online',
      nodeOffline: 'Offline',
      nodeDesktop: 'desktopd',
      nodeSrv: 'srv',
      nodeVersion: 'Version',
      nodePersonal: 'Personal',
      nodeOwner: 'Registered by',
      nodeIssuer: 'Code issued by',
      nodeRegisteredAt: 'Registered',
      nodeLastSeen: 'Last seen',
      nodeDirect: 'Direct',
      nodeDirectBase: 'Intranet direct URL',
      confirmDeleteNode: 'Delete this MBot node? Cancel its assignment first.',
      nodeSettings: 'Settings',
      nodeOwnerScope: 'Who can use it',
      nodeOwnerShared: 'Shared \u2014 assigned accounts',
      nodeOwnerExclusive: 'Personal',
      nodeWithoutDesktop: 'This node has no desktop service record: the scope only moves the private cloud service (cloud agent). It stays out of the user\'s computer list until desktopd is installed.',
      serverShared: 'Shared',
      serverPersonal: 'Personal',
      exclusiveAssign: 'This service is exclusive to one account - assign it to that account, or share the node first.',
      originNode: 'Node tunnel',
      originDirect: 'Direct address',
      pictureReady: 'Picture ready',
      pictureNodeOffline: 'Node tunnel offline',
      pictureNoNode: 'Not bound to a node - run a check',
      pictureBaseUndiallable: 'Service address unreachable',
      picturePublishedUndiallable: 'Published address unreachable',
      pictureOldDesktopd: 'Desktop service too old',
      probeReachable: 'Reachable',
      probeUnreachable: 'Unreachable',
      probePublished: 'Published address',
      probeEffective: 'Effective address',
      probeReason: 'Reason',
      probeDetail: 'Detail',
      probeWorking: 'Checking...',
      check: 'Check',
      bindNode: 'Bind node',
      bindNodeNone: 'Not bound',
      nodeAddressLocked: 'The address comes from the node and cannot be edited by hand',
      unbindNeedsRealUrl: 'Unbinding a node needs a real service address the hub can reach',
      capTitle: 'Machine capability',
      capCheck: 'Check capability',
      capRefresh: 'Refresh capability',
      capLive: 'Live',
      capStale: 'Last report',
      capReading: 'Reading...',
      capFailed: 'Could not read it',
      capLinux: 'Linux computer',
      capWindows: 'Windows computer',
      capMacos: 'macOS computer',
      capAndroidTablet: 'Android tablet',
      capAndroidPhone: 'Android phone',
      capTypes: 'Desktop types',
      capEnv: 'Runtime',
      capDocker: 'Docker',
      capImages: 'Images',
      capADB: 'adb',
      capBinder: 'binderfs',
      capIsolation: 'User isolation',
      capOn: 'On',
      capOff: 'Off',
      capOk: 'Available',
      capNo: 'Not available',
      capReady: 'Ready',
      capPulling: 'Pulling',
      capPullFailed: 'Pull failed',
      capRetryImage: 'Retry',
      capMissingImage: 'image missing',
      capRepairImage: 'Fetch the image',
      capRepairBinder: 'Mount binderfs',
      capRepairing: 'Repairing...',
      capRepairSent: 'The service is on it',
      capDetail: 'Detail',
      capAt: 'Taken at',
      nodeIdLabel: 'Node ID',
      nodeIsolationUnknown: 'Not reported',
      nodeSrvService: 'Service node',
      nodeSrvServiceText: 'Use this node\'s MacLawSrv as the service node',
      nodeSrvServiceHint: 'When on, this machine\'s MacLawSrv takes the new bots: they run on it and reach the intranet models directly. Bots that already exist keep their server.',
      nodeSrvServiceOff: 'When off, this machine\'s MacLawSrv takes no new bot. The bots that already run there keep running there.',
      nodeSrvServiceTag: 'service node',
      nodeSrvSecret: 'srv admin secret',
      nodeSrvSecretHint: 'The MACLAW_ADMIN_SECRET in /etc/maclaw/maclawsrv.env on the node. Leave it empty when the Hub already has one.',
      nodeSrvSecretNeeded: 'The Hub has no srv secret for this node yet. Fill it in first.',
      nodeSrvNoSrv: 'This node has no MacLawSrv, so it cannot be a service node.',
      nodeSrvNeedOwner: 'Pick the account that may use it first.',
      nodeSrvBound: 'Bound accounts',
      nodeSrvStopped: 'This node\'s MacLawSrv is no longer the service node: new bots run on the cloud srv, while the bots that already run on that machine stay there.'
    }
  };

  function text() {
    var lang = global.hubAdminLang ? global.hubAdminLang() : (global.currentLang === 'zh' ? 'zh' : 'en');
    if (lang === 'mn') {
      var mn = global.HUB_ADMIN_DICT_MN && global.HUB_ADMIN_DICT_MN.DESKTOP;
      return Object.assign({}, copy.en, mn || {});
    }
    return copy[lang] || copy.en;
  }
  function byID(id) { return document.getElementById(id); }
  function host() { return byID('botDesktopHost'); }
  function api(path, opts) {
    if (typeof global.api === 'function') return global.api(path, opts);
    return Promise.reject(new Error('api unavailable'));
  }
  function showToast(msg, kind) {
    if (typeof global.showToast === 'function') global.showToast(msg, kind);
  }
  function escapeHtml(value) {
    return String(value == null ? '' : value).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  }
  function messageOf(err) {
    var raw = err && err.message ? err.message : '';
    if (raw.indexOf('server is still assigned') !== -1 || raw.indexOf('cancel the assignment') !== -1) return text().assignedDelete;
    if (raw.indexOf('assignment already exists') !== -1) return text().alreadyAssigned;
    if (raw.indexOf('no docker service is assigned') !== -1) return text().notAssigned;
    if (raw.indexOf('exclusive to') !== -1) return text().exclusiveAssign;
    if (raw.indexOf('memory is invalid') !== -1 || raw.indexOf('image is invalid') !== -1 || raw.indexOf('cpus is invalid') !== -1 || raw.indexOf('shm_size is invalid') !== -1) return text().badResources;
    if (raw.indexOf('base_url is invalid') !== -1) return text().badUrl;
    if (raw.indexOf('unbinding a node needs a real service address') !== -1) return text().unbindNeedsRealUrl;
    if (raw.indexOf('direct base must be an http url') !== -1) return text().badDirectUrl;
    if (raw.indexOf('vnc') !== -1) return text().viewMissing;
    return raw || text().failed;
  }
  function setLabel(id, value) { var el = byID(id); if (el) el.textContent = value; }
  function orgChoices() {
    if (typeof global.botOrgChoices === 'function') return global.botOrgChoices();
    return { ready: false, departments: [], users: [] };
  }

  function applyDesktopI18n() {
    var panel = host();
    if (!panel || panel.dataset.ready !== '1') return;
    var t = text();
    setLabel('desktopServersTitle', t.servers);
    setLabel('desktopHint', t.hint);
    setLabel('desktopNodesTitle', t.nodesTitle);
    setLabel('desktopNodesHint', t.nodesHint);
    setLabel('desktopNodeDocLabel', t.nodeDoc);
    setLabel('desktopNodeNameLabel', t.nodeName);
    setLabel('desktopNodeCode', t.nodeCode);
    setLabel('desktopNodeCodeHint', t.nodeCodeReady);
    var copyBtn = byID('desktopNodeCodeCopy');
    if (copyBtn) {
      copyBtn.textContent = copyBtn.dataset && copyBtn.dataset.copied === '1' ? t.nodeCodeCopied : t.nodeCodeCopy;
    }
    applyNodeSettingsI18n();
    var nodeDoc = byID('desktopNodeDoc');
    if (nodeDoc && global.location) {
      nodeDoc.href = global.location.origin + '/docs/botnode';
      nodeDoc.textContent = nodeDoc.href;
    }
    setLabel('desktopAdd', t.add);
    applyServiceEditI18n();
    setLabel('desktopAssignTitle', t.assignments);
    setLabel('desktopAssignHint', t.assignHint);
    setLabel('desktopScopeLabel', t.scope);
    setLabel('desktopTargetLabel', t.target);
    setLabel('desktopServerLabel', t.server);
    setLabel('desktopAssign', t.assign);
    setLabel('desktopRunTitle', t.desktop);
    setLabel('desktopRunHint', t.desktopHint);
    setLabel('desktopUserLabel', t.userId);
    setLabel('desktopStart', t.start);
    setLabel('desktopStop', t.stop);
    setLabel('desktopView', t.view);
    var scope = byID('desktopScope');
    if (scope && scope.options && scope.options.length === 3) {
      scope.options[0].textContent = t.global;
      scope.options[1].textContent = t.department;
      scope.options[2].textContent = t.user;
    }
    fillTargets();
    render(panel._view || { servers: [], assignments: [] });
    if (panel._nodes) renderNodes(panel._nodes);
    fillNodeSelect(selectedNodeID());
    applyVncI18n();
  }

  function mount() {
    var panel = host();
    if (!panel || panel.dataset.ready === '1') return;
    panel.dataset.ready = '1';
    panel.innerHTML = ''
      + '<section id="desktopNodeBox" class="item bot-section" hidden>'
      + '<div class="item-head">' + (global.botSecIcon ? global.botSecIcon('nodes') : '') + '<div><h3 class="item-title" id="desktopNodesTitle"></h3><p class="item-meta" id="desktopNodesHint"></p></div></div>'
      + '<p class="bot-hint"><span id="desktopNodeDocLabel"></span> <a id="desktopNodeDoc" href="/docs/botnode" target="_blank" rel="noopener">/docs/botnode</a></p>'
      + '<div class="bot-field"><label id="desktopNodeNameLabel" for="desktopNodeName"></label>'
      + '<div class="bot-node-enroll"><input id="desktopNodeName" maxlength="80" autocomplete="off">'
      + '<button type="button" class="btn-secondary" id="desktopNodeCode"></button></div></div>'
      + '<div class="bot-hint bot-node-code-out" id="desktopNodeCodeOut" hidden>'
      + '<span class="bot-node-code-hint" id="desktopNodeCodeHint"></span>'
      + '<div class="bot-node-code-row">'
      + '<input type="text" id="desktopNodeCodeValue" class="bot-node-code-input" readonly spellcheck="false" autocomplete="off" aria-labelledby="desktopNodeCodeHint">'
      + '<button type="button" class="btn-secondary bot-node-code-copy" id="desktopNodeCodeCopy"></button>'
      + '</div></div>'
      + '<div id="desktopNodeList"></div></section>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + (global.botSecIcon ? global.botSecIcon('services') : '') + '<div><h3 class="item-title" id="desktopServersTitle"></h3><p class="item-meta" id="desktopHint"></p></div></div>'
      // The section stays a list with one button: adding a service opens the
      // dialog below (add mode), so the page does not carry a tall
      // always-visible form.
      + '<div class="bot-actions"><button type="button" class="btn-primary" id="desktopAdd"></button></div>'
      + '<div id="desktopServerList"></div></section>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + (global.botSecIcon ? global.botSecIcon('assign') : '') + '<div><h3 class="item-title" id="desktopAssignTitle"></h3><p class="item-meta" id="desktopAssignHint"></p></div></div>'
      + '<div class="bot-form bot-form-3">'
      + '<div class="bot-field"><label id="desktopScopeLabel" for="desktopScope"></label><select id="desktopScope"><option value="global"></option><option value="department"></option><option value="user"></option></select></div>'
      + '<div class="bot-field"><label id="desktopTargetLabel" for="desktopTarget"></label><select id="desktopTarget"></select></div>'
      + '<div class="bot-field"><label id="desktopServerLabel" for="desktopServer"></label><select id="desktopServer"></select></div>'
      + '</div>'
      + '<p class="bot-hint" id="desktopRelayHint"></p>'
      + '<div class="bot-actions"><button type="button" class="btn-primary" id="desktopAssign"></button></div><div id="desktopAssignList"></div></section>'
      + '<section class="item bot-section">'
      + '<div class="item-head">' + (global.botSecIcon ? global.botSecIcon('run') : '') + '<div><h3 class="item-title" id="desktopRunTitle"></h3><p class="item-meta" id="desktopRunHint"></p></div></div>'
      + '<div class="bot-form"><div class="bot-field"><label id="desktopUserLabel" for="desktopUser"></label><select id="desktopUser"></select></div></div>'
      + '<div class="bot-actions"><button type="button" class="btn-secondary" id="desktopStart"></button><button type="button" class="btn-secondary" id="desktopStop"></button><button type="button" class="btn-secondary" id="desktopView"></button></div><p id="desktopRunStatus"></p></section>';
    byID('desktopAdd').addEventListener('click', openServiceAdd);
    byID('desktopNodeCode').addEventListener('click', issueNodeCode);
    byID('desktopNodeCodeCopy').addEventListener('click', copyNodeCode);
    byID('desktopNodeCodeValue').addEventListener('focus', selectNodeCodeInput);
    byID('desktopNodeCodeValue').addEventListener('click', selectNodeCodeInput);
    byID('desktopNodeList').addEventListener('click', onNodeListClick);
    byID('desktopAssign').addEventListener('click', addAssignment);
    byID('desktopServer').addEventListener('change', relayHint);
    byID('desktopScope').addEventListener('change', function () {
      fillTargets();
      relayHint();
    });
    byID('desktopStart').addEventListener('click', function () { runDesktop(true); });
    byID('desktopStop').addEventListener('click', function () { runDesktop(false); });
    byID('desktopView').addEventListener('click', viewDesktop);
    byID('desktopUser').addEventListener('change', syncDesktopActions);
    closeVncOnTabSwitch();
    applyDesktopI18n();
  }

  // The frame, the node-settings dialog, and the service-edit dialog are
  // appended to body, so any of them would float over the next tab.
  function closeVncOnTabSwitch() {
    var original = global.openTab;
    if (typeof original !== 'function' || original._desktopVncWrapped) return;
    var wrapped = function () {
      closeVncModal();
      closeNodeSettings();
      closeServiceEdit();
      return original.apply(global, arguments);
    };
    wrapped._desktopVncWrapped = true;
    global.openTab = wrapped;
  }

  function fillTargets() {
    var scope = byID('desktopScope');
    var target = byID('desktopTarget');
    var targetLabel = byID('desktopTargetLabel');
    if (!scope || !target) return;
    var everyone = scope.value === 'global';
    target.disabled = everyone;
    if (targetLabel) targetLabel.hidden = everyone;
    target.hidden = everyone;
    if (everyone) target.innerHTML = '';
    else {
      var previous = target.value;
      var list = scope.value === 'user' ? orgChoices().users : orgChoices().departments;
      var placeholder = list.length ? text().targetPick : text().targetEmpty;
      target.innerHTML = '<option value="">' + escapeHtml(placeholder) + '</option>' + list.map(function (item) {
        return '<option value="' + escapeHtml(item.id) + '">' + escapeHtml(item.label) + '</option>';
      }).join('');
      if (previous) target.value = previous;
    }
    var panel = host();
    if (panel && panel._view) renderAssignments(panel._view);
  }

  function sameStoredUrl(raw, stored) {
    return String(raw || '').trim().replace(/\/+$/, '') === String(stored || '').trim().replace(/\/+$/, '');
  }

  // A node's own address is filled in when that service is edited. A new
  // service, or a different virtual host typed over it, is still rejected.
  function keepsNodeUrl(raw) {
    if (!editingId) return false;
    var panel = host();
    var servers = (panel && panel._view && panel._view.servers) || [];
    for (var i = 0; i < servers.length; i++) {
      var server = servers[i];
      if (!server || server.id !== editingId || !server.node_id) continue;
      return sameStoredUrl(raw, server.base_url);
    }
    return false;
  }

  function validServiceUrl(value) {
    var raw = String(value || '').trim();
    var parsed;
    try { parsed = new URL(raw); } catch (err) { return false; }
    var host = String(parsed.hostname || '').toLowerCase().replace(/\.+$/, '');
    if ((host === 'node.invalid' || host.endsWith('.node.invalid')) && !keepsNodeUrl(raw)) return false;
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.host && !parsed.username && !parsed.password;
  }

  // Mirrors edgenode.ParseDirectBase: an empty value clears the override,
  // anything else must be a plain http(s) URL on a real (non-virtual) host.
  // The server stays the authority; this only catches typos before the trip.
  function validDirectUrl(value) {
    var raw = String(value || '').trim();
    if (!raw) return true;
    var parsed;
    try { parsed = new URL(raw); } catch (err) { return false; }
    var host = String(parsed.hostname || '').toLowerCase().replace(/\.+$/, '');
    if (host === 'node.invalid' || host.endsWith('.node.invalid')) return false;
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.host
      && !parsed.username && !parsed.password
      && String(parsed.pathname || '').indexOf('..') === -1;
  }

  // The check-desktop entry is a desktop, not just a person. The backend
  // already joined the three sources: the desktop a user's assignment
  // resolves to, every desktop-environment computer the user registered,
  // and every Android tablet/phone bot the user created. An older hub sends
  // only users; those stay one Linux entry each, the way the page always
  // read them.
  function desktopOptions() {
    var panel = host();
    var view = (panel && panel._view) || {};
    if (Array.isArray(view.desktops) && view.desktops.length) return view.desktops;
    return (Array.isArray(view.users) ? view.users : []).map(function (item) {
      return {
        id: 'user:' + String(item.id || ''),
        user_id: item.id,
        label: item.label || item.id,
        kind: 'linux',
        server_id: item.server_id,
        node_id: item.node_id,
        node_name: '',
        online: item.node_id ? !!item.node_online : true,
        start: true,
        stop: true,
        view: true
      };
    });
  }

  function desktopKindLabel(item) {
    var kind = String(item.kind || '');
    // A PC's own screen has no device kind (both Windows and Linux report
    // the empty one); the host OS is what names it.
    if (kind === 'host' || kind === '') {
      switch (String(item.platform || '')) {
        case 'windows':
          return text().desktopWindows;
        case 'linux':
          return text().desktopLinux;
        case 'macos':
          return text().desktopMacos;
      }
    }
    switch (kind) {
      case 'linux':
        return text().desktopLinux;
      case 'android_tablet':
        return text().desktopAndroidTablet;
      case 'android_phone':
        return text().desktopAndroidPhone;
      case 'macos':
        return text().desktopMacos;
      case 'ios_simulator':
        return text().desktopIosSim;
      default:
        return text().desktopHost;
    }
  }

  function desktopOptionLabel(item) {
    var parts = [String(item.label || item.user_id || '')];
    parts.push(desktopKindLabel(item));
    if (item.bot_id) {
      parts.push(String(item.bot_name || item.bot_id));
      if (item.node_name) parts.push(String(item.node_name));
      if (item.online === false) parts.push(text().nodeOffline);
    } else if (item.node_id && item.node_name) {
      parts.push(String(item.node_name));
      parts.push(item.online === false ? text().nodeOffline : text().nodeOnline);
    } else if (item.node_id) {
      parts.push(text().nodeDesktop + ' ' + (item.online === false ? text().nodeOffline : text().nodeOnline));
    } else if (item.online === false) {
      parts.push(text().nodeOffline);
    }
    return parts.filter(function (part) { return !!part; }).join(' \u00b7 ');
  }

  function selectedDesktop() {
    var select = byID('desktopUser');
    var panel = host();
    var options = (panel && panel._desktops) || [];
    if (!select) return null;
    for (var i = 0; i < options.length; i += 1) {
      if (String(options[i].id || '') === String(select.value || '')) return options[i];
    }
    return null;
  }

  // The actions a desktop supports depend on what it is: a Linux container
  // is created and stopped here, an Android display only wakes, and a
  // registered computer is already on.
  function syncDesktopActions() {
    var item = selectedDesktop();
    var start = byID('desktopStart');
    var stop = byID('desktopStop');
    var view = byID('desktopView');
    if (start) start.disabled = !item || item.start === false;
    if (stop) {
      stop.disabled = !item || item.stop === false;
      stop.title = item && item.stop === false ? text().desktopStopSelf : '';
    }
    if (view) view.disabled = !item || item.view === false;
  }

  function fillUserSelect() {
    var select = byID('desktopUser');
    if (!select) return;
    var previous = select.value;
    var options = desktopOptions();
    var panel = host();
    if (panel) panel._desktops = options;
    var placeholder = options.length ? text().targetPick : text().userEmpty;
    select.innerHTML = '<option value="">' + escapeHtml(placeholder) + '</option>' + options.map(function (item) {
      return '<option value="' + escapeHtml(item.id) + '">' + escapeHtml(desktopOptionLabel(item)) + '</option>';
    }).join('');
    var keep = false;
    for (var i = 0; i < options.length; i += 1) {
      if (String(options[i].id || '') === String(previous || '')) {
        keep = true;
        break;
      }
    }
    if (keep) select.value = previous;
    syncDesktopActions();
  }

  // There is no page-level add form anymore: adding a service opens the
  // dialog (openServiceAdd), which owns fresh fields of its own.

  // The edit dialog's own bookkeeping: page scroll saved while it is open
  // (null = not locked), and the element to hand focus back to on close.
  var serviceEditScrollPrev = null;
  var serviceEditFocusReturn = null;

  // The edit form lives in a small modal appended to body, mirroring the
  // node settings dialog above: the service list can re-render underneath
  // while the dialog stays open.
  function ensureServiceEditModal() {
    var overlay = byID('desktopServiceEditOverlay');
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.id = 'desktopServiceEditOverlay';
    overlay.className = 'session-modal-overlay';
    overlay.innerHTML = '<div class="session-modal" role="dialog" aria-modal="true" aria-labelledby="desktopServiceEditTitle" style="' + nodeSettingsPanelStyle() + '">'
      + '<div class="item-title" id="desktopServiceEditTitle" style="margin-bottom:12px"></div>'
      // The .bot-form/.bot-actions spacing rules live under #tab-bots, which a
      // body-level dialog never matches, so the field grid and button row carry
      // their layout inline (the node settings dialog does the same).
      + '<div style="display:grid;gap:12px">'
      + '<div class="bot-field"><label id="desktopServiceEditNameLabel" for="desktopServiceEditName"></label><input id="desktopServiceEditName" maxlength="80" autocomplete="off"></div>'
      + '<div class="bot-field"><label id="desktopServiceEditUrlLabel" for="desktopServiceEditUrl"></label><input id="desktopServiceEditUrl" placeholder="http://docker-host:18081" autocomplete="off" spellcheck="false">'
      // Both node hints speak about the address: a bound one is locked, an
      // unbinding one needs a real address again. The hint styling is inline:
      // .bot-field-note has no rule inside a body-level dialog.
      + '<p id="desktopServiceEditNodeHint" style="margin:6px 0 0;font-size:13px;line-height:1.5;color:#64748b"></p></div>'
      + '<div class="bot-field" id="desktopServiceEditNodeField" hidden><label id="desktopServiceEditNodeLabel" for="desktopServiceEditNodeSelect"></label><select id="desktopServiceEditNodeSelect"></select></div>'
      + '<div class="bot-field"><label id="desktopServiceEditTokenLabel" for="desktopServiceEditToken"></label><input id="desktopServiceEditToken" type="password" autocomplete="new-password">'
      + '<p id="desktopServiceEditTokenHint" style="margin:6px 0 0;font-size:13px;line-height:1.5;color:#64748b"></p></div>'
      + '<div style="display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px">'
      + '<div><label id="desktopServiceEditImageLabel" for="desktopServiceEditImage"></label><input id="desktopServiceEditImage" autocomplete="off"></div>'
      + '<div><label id="desktopServiceEditMemoryLabel" for="desktopServiceEditMemory"></label><input id="desktopServiceEditMemory" autocomplete="off"></div>'
      + '<div><label id="desktopServiceEditCpusLabel" for="desktopServiceEditCpus"></label><input id="desktopServiceEditCpus" autocomplete="off"></div>'
      + '<div><label id="desktopServiceEditShmLabel" for="desktopServiceEditShm"></label><input id="desktopServiceEditShm" autocomplete="off"></div>'
      + '</div>'
      + '</div>'
      + '<div class="bot-actions" style="display:flex;gap:8px;align-items:center;justify-content:flex-end;flex-wrap:wrap;margin-top:14px">'
      + '<button type="button" class="btn-primary" id="desktopServiceEditSave"></button>'
      + '<button type="button" class="btn-secondary" id="desktopServiceEditCancel"></button></div>'
      + '</div>';
    document.body.appendChild(overlay);
    bindDialogShell(overlay, closeServiceEdit);
    byID('desktopServiceEditSave').addEventListener('click', saveServiceEdit);
    byID('desktopServiceEditCancel').addEventListener('click', closeServiceEdit);
    byID('desktopServiceEditNodeSelect').addEventListener('change', onNodeSelectChange);
    [byID('desktopServiceEditName'), byID('desktopServiceEditUrl')].forEach(function (input) {
      if (!input) return;
      input.addEventListener('keydown', function (event) {
        // An Enter that confirms a CJK composition must not save the form.
        if (!event || event.key !== 'Enter' || nodeSettingsImeComposing(event)) return;
        if (event.preventDefault) event.preventDefault();
        saveServiceEdit();
      });
    });
    applyServiceEditI18n();
    return overlay;
  }

  function applyServiceEditI18n() {
    var overlay = byID('desktopServiceEditOverlay');
    if (!overlay) return;
    var t = text();
    // Add mode has no editingId: the dialog then speaks as adding. The
    // token is required (a POST cannot keep a saved one) and the save
    // button offers the add instead of an edit save.
    var adding = !editingId;
    // The add title has no per-service suffix, so it is recomputed on every
    // render and follows a language switch; the edit title keeps the stored
    // "edit + service name".
    setLabel('desktopServiceEditTitle', adding ? t.add : (overlay.dataset.title || t.edit));
    setLabel('desktopServiceEditNameLabel', t.name);
    setLabel('desktopServiceEditUrlLabel', t.url);
    setLabel('desktopServiceEditNodeLabel', t.bindNode);
    setLabel('desktopServiceEditTokenLabel', t.token);
    setLabel('desktopServiceEditTokenHint', adding ? t.tokenHint : t.tokenKeep);
    setLabel('desktopServiceEditImageLabel', t.image);
    setLabel('desktopServiceEditMemoryLabel', t.memory);
    setLabel('desktopServiceEditCpusLabel', t.cpus);
    setLabel('desktopServiceEditShmLabel', t.shm);
    setLabel('desktopServiceEditSave', adding ? t.add : t.saveEdit);
    setLabel('desktopServiceEditCancel', t.cancel);
  }

  function serviceEditKeyHandler(event) {
    dialogKeyHandler(event, 'desktopServiceEditOverlay', closeServiceEdit);
  }

  function openServiceEdit(id) {
    var servers = ((host() && host()._view) || {}).servers || [];
    var server = null;
    servers.forEach(function (item) { if (item && item.id === id) server = item; });
    if (!server) return;
    var overlay = ensureServiceEditModal();
    var name = byID('desktopServiceEditName');
    if (!name) return;
    editingId = id;
    editingServer = server;
    serviceEditFocusReturn = document.activeElement || null;
    var nodeField = byID('desktopServiceEditNodeField');
    if (nodeField) nodeField.hidden = false;
    name.value = server.name || '';
    byID('desktopServiceEditUrl').value = server.base_url || '';
    byID('desktopServiceEditToken').value = '';
    byID('desktopServiceEditImage').value = server.image || defaults.image;
    byID('desktopServiceEditMemory').value = server.memory || defaults.memory;
    byID('desktopServiceEditCpus').value = server.cpus || defaults.cpus;
    byID('desktopServiceEditShm').value = server.shm_size || defaults.shm;
    fillNodeSelect(String(server.node_id || ''));
    // The real address of this service, kept aside so unbinding it can
    // hand the address back instead of a virtual host.
    nodeFreeBaseURL = (!server.node_id || !isVirtualHost(server.base_url)) ? String(server.base_url || '') : '';
    if (server.node_id) {
      byID('desktopServiceEditUrl').value = nodeVirtualBase(server.node_id);
      setUrlReadonly(true);
      setLabel('desktopServiceEditNodeHint', text().nodeAddressLocked);
    } else {
      setUrlReadonly(false);
      setLabel('desktopServiceEditNodeHint', '');
    }
    var t = text();
    overlay.dataset.title = t.edit + ' \u00b7 ' + String(server.name || server.id || '');
    showServiceDialog(overlay, name);
  }

  // The open tail the add and edit paths share: localize, show, lock the
  // page scroll, hand focus to the name field, and wire Esc/Enter.
  function showServiceDialog(overlay, name) {
    applyServiceEditI18n();
    overlay.classList.add('show');
    if (document.body && document.body.style && serviceEditScrollPrev === null) {
      serviceEditScrollPrev = document.body.style.overflow || '';
      document.body.style.overflow = 'hidden';
    }
    if (name.focus) {
      name.focus();
      if (name.select && name.value) name.select();
    }
    document.removeEventListener('keydown', serviceEditKeyHandler);
    document.addEventListener('keydown', serviceEditKeyHandler);
  }

  // openServiceAdd puts the same dialog in add mode: blank identity fields
  // with the resource defaults, no node pick (a new service binds from its
  // row afterwards), and a token the POST cannot omit.
  function openServiceAdd() {
    var overlay = ensureServiceEditModal();
    var name = byID('desktopServiceEditName');
    if (!name) return;
    editingId = '';
    editingServer = null;
    nodeFreeBaseURL = '';
    serviceEditFocusReturn = document.activeElement || null;
    var nodeField = byID('desktopServiceEditNodeField');
    if (nodeField) nodeField.hidden = true;
    name.value = '';
    byID('desktopServiceEditUrl').value = '';
    byID('desktopServiceEditToken').value = '';
    byID('desktopServiceEditImage').value = defaults.image;
    byID('desktopServiceEditMemory').value = defaults.memory;
    byID('desktopServiceEditCpus').value = defaults.cpus;
    byID('desktopServiceEditShm').value = defaults.shm;
    setUrlReadonly(false);
    setLabel('desktopServiceEditNodeHint', '');
    showServiceDialog(overlay, name);
  }

  function closeServiceEdit() {
    editingId = '';
    editingServer = null;
    document.removeEventListener('keydown', serviceEditKeyHandler);
    if (serviceEditScrollPrev !== null) {
      if (document.body && document.body.style) document.body.style.overflow = serviceEditScrollPrev;
      serviceEditScrollPrev = null;
    }
    var overlay = byID('desktopServiceEditOverlay');
    if (overlay) overlay.classList.remove('show');
    // Hand focus back to the trigger so keyboard admins keep their place. The
    // save path re-renders the list afterwards, which may detach the trigger;
    // a browser then moves focus to body on its own.
    var returnTo = serviceEditFocusReturn;
    serviceEditFocusReturn = null;
    if (returnTo && returnTo.focus && returnTo.isConnected !== false) {
      try { returnTo.focus(); } catch (err) { /* focus is best effort */ }
    }
  }

  function load() {
    mount();
    var services = api('/api/admin/desktop-services').then(function (view) {
      render(view || { servers: [], assignments: [] });
      // What every service can do is read right away: an admin should see
      // which device kinds it serves without asking for it first.
      ensureCapabilities(view || { servers: [] });
    }).catch(function (err) { showToast(messageOf(err), 'error'); });
    return Promise.all([services, loadNodes()]);
  }

  // ensureCapabilities asks every service what it can do, once. The reads
  // run together, so the list is redrawn twice: once with the services
  // marked as reading, once with the answers.
  function ensureCapabilities(view) {
    var servers = (view && view.servers) || [];
    var pending = [];
    servers.forEach(function (server) {
      if (!server || !server.id) return;
      if (capabilityResults[server.id]) return;
      capabilityResults[server.id] = { state: 'working' };
      pending.push(server.id);
    });
    if (!pending.length) return;
    renderCapabilityView();
    Promise.all(pending.map(fetchCapability)).then(function () {
      renderCapabilityView();
    });
  }

  function showNodeBox(on) {
    var box = byID('desktopNodeBox');
    if (box) box.hidden = !on;
  }

  function loadNodes() {
    return api('/api/admin/bots/nodes').then(function (view) {
      showNodeBox(true);
      renderNodes(view || {});
      relayHint();
    }, function () {
      showNodeBox(false);
    });
  }

  function nodeTime(value) {
    var t = new Date(value);
    if (isNaN(t.getTime()) || t.getFullYear() < 2000) return '';
    var pad = function (n) { return (n < 10 ? '0' : '') + n; };
    return t.getFullYear() + '-' + pad(t.getMonth() + 1) + '-' + pad(t.getDate()) + ' ' + pad(t.getHours()) + ':' + pad(t.getMinutes());
  }

  // A personally registered node names its owner by user id. The org list
  // turns that into the account (email or phone) the admin recognizes.
  function nodeOwnerLabel(node, users) {
    var id = String(node && node.owner_user_id || '').trim();
    if (!id) return '';
    for (var i = 0; i < users.length; i += 1) {
      if (users[i] && users[i].id === id) return String(users[i].label || id);
    }
    return id;
  }

  // nodeSrvPinnedLabel names the accounts whose bots run on a node's srv.
  // The list holds user ids, so they are resolved to the org label the
  // admin knows.
  function nodeSrvPinnedLabel(node, users) {
    var ids = (node && Array.isArray(node.srv_pinned_users)) ? node.srv_pinned_users : [];
    if (!ids.length) return '';
    return ids.map(function (id) {
      for (var i = 0; i < users.length; i += 1) {
        if (users[i] && users[i].id === id) return String(users[i].label || id);
      }
      return String(id);
    }).join(' / ');
  }

  function renderNodes(view) {
    var panel = host();
    if (panel) panel._nodes = view || { nodes: [] };
    var list = byID('desktopNodeList');
    if (!list) return;
    var nodes = Array.isArray(view && view.nodes) ? view.nodes : [];
    var t = text();
    if (!nodes.length) {
      list.innerHTML = '<p class="bot-empty">' + escapeHtml(t.nodeEmpty) + '</p>';
      return;
    }
    var users = orgChoices().users || [];
    list.innerHTML = '<div class="bot-node-list">' + nodes.map(function (node) {
      node = node || {};
      var online = !!node.online;
      var tags = [];
      if (node.owner_user_id) tags.push('<span class="bot-node-tag bot-node-tag-own">' + escapeHtml(t.nodePersonal) + '</span>');
      if (node.has_desktopd) tags.push('<span class="bot-node-tag">' + escapeHtml(t.nodeDesktop) + '</span>');
      if (node.has_srv) tags.push('<span class="bot-node-tag">' + escapeHtml(t.nodeSrv) + '</span>');
      if (node.srv_active) tags.push('<span class="bot-node-tag bot-node-tag-own">' + escapeHtml(t.nodeSrvServiceTag) + '</span>');
      if (node.version) tags.push('<span class="bot-node-tag bot-node-tag-dim">' + escapeHtml(t.nodeVersion + ' ' + node.version) + '</span>');
      var owner = nodeOwnerLabel(node, users);
      var sub = [];
      if (node.id) sub.push('<span>' + escapeHtml(t.nodeIdLabel + ' ' + node.id) + '</span>');
      if (owner) sub.push('<span>' + escapeHtml(t.nodeOwner) + ' <strong>' + escapeHtml(owner) + '</strong></span>');
      else if (node.issued_by) sub.push('<span>' + escapeHtml(t.nodeIssuer) + ' <strong>' + escapeHtml(node.issued_by) + '</strong></span>');
      var created = nodeTime(node.created_at);
      if (created) sub.push('<span>' + escapeHtml(t.nodeRegisteredAt) + ' ' + escapeHtml(created) + '</span>');
      var seen = nodeTime(node.last_seen);
      if (seen) sub.push('<span>' + escapeHtml(t.nodeLastSeen) + ' ' + escapeHtml(seen) + '</span>');
      if (node.direct_base) sub.push('<span>' + escapeHtml(t.nodeDirect) + ' ' + escapeHtml(node.direct_base) + '</span>');
      var srvUsers = nodeSrvPinnedLabel(node, users);
      if (srvUsers) sub.push('<span>' + escapeHtml(t.nodeSrvBound + ' ' + srvUsers) + '</span>');
      // Which desktop service runs on this node is a question about the
      // desktop service view too, so the bot module answers it.
      if (typeof global.mbotNodeDesktopServiceHTML === 'function') {
        var serviceLine = global.mbotNodeDesktopServiceHTML(node);
        if (serviceLine) sub.push(serviceLine);
      }
      var letter = String(node.name || node.id || '?').trim().charAt(0).toUpperCase() || '?';
      return '<div class="bot-node-row"' + (online ? ' data-online="1"' : '') + '>'
        + '<span class="bot-node-avatar" aria-hidden="true">' + escapeHtml(letter) + '</span>'
        + '<div class="bot-node-main"><div class="bot-node-title">'
        + '<span class="bot-node-name" title="' + escapeHtml(node.id || '') + '">' + escapeHtml(node.name || node.id) + '</span>'
        + '<span class="bot-node-state' + (online ? ' bot-node-state-on' : '') + '">' + escapeHtml(online ? t.nodeOnline : t.nodeOffline) + '</span>'
        + tags.join('')
        + '</div>'
        + (sub.length ? '<div class="bot-node-sub">' + sub.join('<span class="bot-node-sep">\u00b7</span>') + '</div>' : '')
        + '</div>'
        + '<div class="bot-actions">'
        + '<button type="button" class="btn-ghost" data-node-settings="' + escapeHtml(node.id) + '">' + escapeHtml(t.nodeSettings) + '</button>'
        + '<button type="button" class="btn-ghost" data-node-rotate="' + escapeHtml(node.id) + '">' + escapeHtml(t.nodeRotate) + '</button>'
        + '<button type="button" class="btn-danger" data-node-delete="' + escapeHtml(node.id) + '">' + escapeHtml(t.remove) + '</button></div></div>';
    }).join('') + '</div>';
  }

  var editingNodeID = null;
  // The srv state of the node the settings dialog is open for: whether its
  // maclawsrv is the service node now, and what the Hub knows about it.
  var editingNodeSrv = null;
  // Body overflow saved while the dialog is open, so wheel/touch over the
  // panel cannot scroll the page behind (null = not locked).
  var nodeSettingsScrollPrev = null;
  // Element to hand focus back to on close, mirroring the AdminUI dialogs.
  var nodeSettingsFocusReturn = null;

  // The node settings form lives in a small modal appended to body, mirroring
  // the VNC frame modal below: the node list can re-render underneath while
  // the dialog stays open.
  function nodeSettingsPanelStyle() {
    return 'width:min(420px,100%);max-height:min(90vh,720px);overflow:auto;border:1px solid var(--border,#d8dee9);border-radius:12px;padding:16px;box-shadow:0 18px 60px rgba(15,23,42,.22);background:var(--panel-strong,var(--panel,#fff));box-sizing:border-box';
  }

  function ensureNodeSettingsModal() {
    var overlay = byID('desktopNodeSettingsOverlay');
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.id = 'desktopNodeSettingsOverlay';
    overlay.className = 'session-modal-overlay';
    overlay.innerHTML = '<div class="session-modal" role="dialog" aria-modal="true" aria-labelledby="desktopNodeSettingsTitle" style="' + nodeSettingsPanelStyle() + '">'
      + '<div class="item-title" id="desktopNodeSettingsTitle" style="margin-bottom:12px"></div>'
      // The .bot-form/.bot-actions spacing rules live under #tab-bots, which a
      // body-level dialog never matches, so the field grid and button row carry
      // their layout inline.
      + '<div style="display:grid;gap:12px">'
      + '<div class="bot-field"><label id="desktopNodeEditNameLabel" for="desktopNodeEditName"></label><input id="desktopNodeEditName" maxlength="80" autocomplete="off"></div>'
      + '<div class="bot-field"><label id="desktopNodeEditOwnerLabel" for="desktopNodeEditOwner"></label><select id="desktopNodeEditOwner"></select></div>'
      // Whether this node's maclawsrv is the service node: the accounts
      // bound to it run their new bots on that srv instead of the cloud
      // one, so they reach the intranet models directly.
      + '<div class="bot-field"><label id="desktopNodeEditSrvLabel"></label>'
      + '<label style="display:flex;gap:8px;align-items:center"><input type="checkbox" id="desktopNodeEditSrv"><span id="desktopNodeEditSrvText"></span></label>'
      + '<div id="desktopNodeEditSrvHint" style="padding-top:4px;font-size:13px;line-height:1.5"></div></div>'
      // The admin secret of that srv. It is needed only when the Hub has
      // none on file for it.
      + '<div class="bot-field" id="desktopNodeEditSrvSecretField" hidden><label id="desktopNodeEditSrvSecretLabel" for="desktopNodeEditSrvSecret"></label><input id="desktopNodeEditSrvSecret" type="password" autocomplete="off"><div id="desktopNodeEditSrvSecretHint" style="padding-top:4px;font-size:13px;line-height:1.5"></div></div>'
      + '<div class="bot-field"><label id="desktopNodeEditDirectLabel" for="desktopNodeEditDirect"></label><input id="desktopNodeEditDirect" maxlength="300" autocomplete="off" placeholder="http://192.168.1.20:18081"></div>'
      // Read-only: the hub reports the node's own per-user isolation state but
      // cannot switch it (a fixed flag on the desktopd host), so the row shows
      // the state words (on / off / not reported) instead of a control.
      + '<div class="bot-field"><label id="desktopNodeEditIsolationLabel"></label><span id="desktopNodeEditIsolation" class="bot-node-iso" style="display:block;padding-top:4px;font-size:13px;line-height:1.5"></span></div>'
      + '</div>'
      + '<div class="bot-actions" style="display:flex;gap:8px;align-items:center;justify-content:flex-end;flex-wrap:wrap;margin-top:14px">'
      + '<button type="button" class="btn-primary" id="desktopNodeEditSave"></button>'
      + '<button type="button" class="btn-secondary" id="desktopNodeEditCancel"></button></div>'
      + '</div>';
    document.body.appendChild(overlay);
    bindDialogShell(overlay, closeNodeSettings);
    byID('desktopNodeEditSave').addEventListener('click', saveNodeSettings);
    var srvBox = byID('desktopNodeEditSrv');
    if (srvBox) srvBox.addEventListener('change', renderNodeSrvRow);
    byID('desktopNodeEditCancel').addEventListener('click', closeNodeSettings);
    [byID('desktopNodeEditName'), byID('desktopNodeEditDirect')].forEach(function (input) {
      if (!input) return;
      input.addEventListener('keydown', function (event) {
        // An Enter that confirms a CJK composition must not save the form.
        if (!event || event.key !== 'Enter' || nodeSettingsImeComposing(event)) return;
        if (event.preventDefault) event.preventDefault();
        saveNodeSettings();
      });
    });
    applyNodeSettingsI18n();
    return overlay;
  }

  function applyNodeSettingsI18n() {
    var overlay = byID('desktopNodeSettingsOverlay');
    if (!overlay) return;
    var t = text();
    setLabel('desktopNodeSettingsTitle', overlay.dataset.title || t.nodeSettings);
    setLabel('desktopNodeEditNameLabel', t.nodeName);
    setLabel('desktopNodeEditOwnerLabel', t.nodeOwnerScope);
    setLabel('desktopNodeEditDirectLabel', t.nodeDirectBase);
    setLabel('desktopNodeEditIsolationLabel', t.capIsolation);
    setLabel('desktopNodeEditSrvLabel', t.nodeSrvService);
    setLabel('desktopNodeEditSrvText', t.nodeSrvServiceText);
    setLabel('desktopNodeEditSrvSecretLabel', t.nodeSrvSecret);
    setLabel('desktopNodeEditSrvSecretHint', t.nodeSrvSecretHint);
    setLabel('desktopNodeEditSave', t.saveEdit);
    setLabel('desktopNodeEditCancel', t.cancel);
    renderNodeIsolationRow();
    renderNodeSrvRow();
  }

  function nodeSettingsImeComposing(event) {
    // Same guard as the AdminUI dialogs: while a CJK composition is in
    // flight the keydown is part of typing, not a command.
    return !!(event && (event.isComposing || event.keyCode === 229 || event.which === 229));
  }

  // The body-level dialogs (VNC frame, node settings, service edit) share
  // their shell behavior: a backdrop click closes, wheel/touch over the
  // backdrop must not scroll the page behind, Esc closes while the dialog is
  // on top, and Tab keeps focus cycling inside the panel.
  function bindDialogShell(overlay, close) {
    overlay.addEventListener('click', function (event) { if (event.target === overlay) close(); });
    var blockBackdropScroll = function (event) {
      if (event.target === overlay) event.preventDefault();
    };
    overlay.addEventListener('wheel', blockBackdropScroll, { passive: false });
    overlay.addEventListener('touchmove', blockBackdropScroll, { passive: false });
  }

  function dialogFocusables(overlay) {
    if (!overlay || !overlay.querySelectorAll) return [];
    return Array.prototype.slice.call(overlay.querySelectorAll('button:not([disabled]), input:not([disabled]), select:not([disabled])'));
  }

  function dialogKeyHandler(event, overlayID, close) {
    if (!event || event.defaultPrevented || nodeSettingsImeComposing(event)) return;
    if (event.key === 'Escape' || event.key === 'Esc') {
      // The dialog is on top: keep the key from also reaching the page
      // behind it (the VNC frame listens on the same document).
      if (event.stopImmediatePropagation) event.stopImmediatePropagation();
      else if (event.stopPropagation) event.stopPropagation();
      if (event.preventDefault) event.preventDefault();
      close();
      return;
    }
    if (event.key === 'Tab') {
      var overlay = byID(overlayID);
      var list = dialogFocusables(overlay);
      if (!list.length) return;
      // Keep focus cycling inside the dialog while it is open.
      var active = document.activeElement;
      var first = list[0];
      var last = list[list.length - 1];
      var outside = !active || !overlay.contains(active);
      if (event.shiftKey && (active === first || outside)) {
        if (event.preventDefault) event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (active === last || outside)) {
        if (event.preventDefault) event.preventDefault();
        first.focus();
      }
    }
  }

  function nodeSettingsKeyHandler(event) {
    dialogKeyHandler(event, 'desktopNodeSettingsOverlay', closeNodeSettings);
  }

  // nodeIsolationState reports the per-user network isolation state of the
  // node's own desktop service, as the node said it last. 'on'/'off' when
  // that capability is on file; 'unknown' when the node has no bound service
  // or its report has not arrived. The dialog shows it read-only: the hub
  // cannot switch it (a fixed flag on the desktopd host), it can only read
  // back what the node reports.
  function nodeIsolationState(nodeId) {
    var servers = ((host() && host()._view) || {}).servers || [];
    var svc = null;
    for (var i = 0; i < servers.length; i += 1) {
      if (servers[i] && String(servers[i].node_id || '') === String(nodeId)) svc = servers[i];
    }
    if (!svc) return 'unknown';
    var cap = capabilityResults[svc.id];
    if (!cap || cap.state !== 'done') return 'unknown';
    var isolation = (cap.data && cap.data.capabilities && cap.data.capabilities.isolation) || {};
    return isolation.enabled ? 'on' : 'off';
  }

  // renderNodeIsolationRow refreshes the read-only isolation line inside the
  // node-settings dialog from the node's own report.
  function renderNodeIsolationRow() {
    var overlay = byID('desktopNodeSettingsOverlay');
    var el = byID('desktopNodeEditIsolation');
    if (!overlay || !el || !overlay.dataset.isoNodeId) return;
    var t = text();
    var state = nodeIsolationState(overlay.dataset.isoNodeId);
    el.textContent = state === 'on' ? t.capOn : state === 'off' ? t.capOff : t.nodeIsolationUnknown;
    el.className = 'bot-node-iso';
  }

  // renderNodeSrvRow refreshes the srv row of the node settings dialog: the
  // hint under the switch, and the admin secret field, which only matters
  // while the switch is on.
  function renderNodeSrvRow() {
    if (!editingNodeSrv) return;
    var t = text();
    var box = byID('desktopNodeEditSrv');
    var on = !!(box && box.checked);
    var secretField = byID('desktopNodeEditSrvSecretField');
    if (secretField) secretField.hidden = !on;
    var hint = byID('desktopNodeEditSrvHint');
    if (!hint) return;
    var lines = [];
    if (!editingNodeSrv.hasSrv) {
      lines.push(t.nodeSrvNoSrv);
    } else if (on) {
      lines.push(t.nodeSrvServiceHint);
      if (!editingNodeSrv.adminReady) lines.push(t.nodeSrvSecretNeeded);
    } else {
      lines.push(t.nodeSrvServiceOff);
    }
    if (editingNodeSrv.pinnedLabel) {
      lines.push(t.nodeSrvBound + ' ' + editingNodeSrv.pinnedLabel);
    }
    hint.textContent = lines.join(' ');
  }

  function openNodeSettings(id) {
    var nodes = (host() && host()._nodes && host()._nodes.nodes) || [];
    var node = null;
    for (var i = 0; i < nodes.length; i += 1) {
      if (nodes[i] && nodes[i].id === id) node = nodes[i];
    }
    if (!node) return;
    var overlay = ensureNodeSettingsModal();
    var name = byID('desktopNodeEditName');
    var owner = byID('desktopNodeEditOwner');
    if (!name || !owner) return;
    editingNodeID = id;
    nodeSettingsFocusReturn = document.activeElement || null;
    var t = text();
    overlay.dataset.title = t.nodeSettings + ' \u00b7 ' + String(node.name || node.id || '');
    var users = orgChoices().users || [];
    owner.innerHTML = '<option value="">' + escapeHtml(t.nodeOwnerShared) + '</option>'
      + users.map(function (u) {
        return '<option value="' + escapeHtml(u.id) + '">' + escapeHtml(t.nodeOwnerExclusive + ' ' + (u.label || u.id)) + '</option>';
      }).join('');
    owner.value = String(node.owner_user_id || '');
    if (node.owner_user_id && owner.value !== node.owner_user_id) {
      owner.innerHTML += '<option value="' + escapeHtml(node.owner_user_id) + '">' + escapeHtml(t.nodeOwnerExclusive + ' ' + node.owner_user_id) + '</option>';
      owner.value = node.owner_user_id;
    }
    name.value = node.name || '';
    var direct = byID('desktopNodeEditDirect');
    if (direct) direct.value = node.direct_base || '';
    // The switch starts on the state the Hub reports, so a save that does
    // not touch it leaves the decision alone.
    editingNodeSrv = {
      active: !!node.srv_active,
      linked: !!node.srv_linked,
      adminReady: !!node.srv_admin_ready,
      hasSrv: !!node.has_srv,
      pinnedLabel: nodeSrvPinnedLabel(node, users)
    };
    var srvBox = byID('desktopNodeEditSrv');
    if (srvBox) {
      srvBox.checked = editingNodeSrv.active;
      srvBox.disabled = !editingNodeSrv.hasSrv;
    }
    var srvSecret = byID('desktopNodeEditSrvSecret');
    if (srvSecret) srvSecret.value = '';
    // The isolation row reads the node's own capability. Remember which node
    // this dialog is for, and fetch that capability if it is not on file yet
    // so the row can report the real state instead of "not reported".
    overlay.dataset.isoNodeId = id;
    var isoServers = ((host() && host()._view) || {}).servers || [];
    var isoSvc = null;
    isoServers.forEach(function (s) { if (s && String(s.node_id || '') === String(id)) isoSvc = s; });
    if (isoSvc && !capabilityResults[isoSvc.id]) {
      loadCapability(isoSvc.id).then(function () { renderNodeIsolationRow(); });
    }
    applyNodeSettingsI18n();
    overlay.classList.add('show');
    if (document.body && document.body.style && nodeSettingsScrollPrev === null) {
      nodeSettingsScrollPrev = document.body.style.overflow || '';
      document.body.style.overflow = 'hidden';
    }
    if (name.focus) {
      name.focus();
      if (name.select && name.value) name.select();
    }
    document.removeEventListener('keydown', nodeSettingsKeyHandler);
    document.addEventListener('keydown', nodeSettingsKeyHandler);
  }

  function closeNodeSettings() {
    editingNodeID = null;
    editingNodeSrv = null;
    document.removeEventListener('keydown', nodeSettingsKeyHandler);
    if (nodeSettingsScrollPrev !== null) {
      if (document.body && document.body.style) document.body.style.overflow = nodeSettingsScrollPrev;
      nodeSettingsScrollPrev = null;
    }
    var overlay = byID('desktopNodeSettingsOverlay');
    if (overlay) {
      overlay.classList.remove('show');
      delete overlay.dataset.isoNodeId;
    }
    // Hand focus back to the trigger so keyboard admins keep their place. The
    // save path re-renders the list afterwards, which may detach the trigger;
    // a browser then moves focus to body on its own.
    var returnTo = nodeSettingsFocusReturn;
    nodeSettingsFocusReturn = null;
    if (returnTo && returnTo.focus && returnTo.isConnected !== false) {
      try { returnTo.focus(); } catch (err) { /* focus is best effort */ }
    }
  }

  // nodeSettingsWarnings reads the warnings the Hub sent with a node save.
  // The client knows the code, so it can speak the admin's language; the
  // server text is the fallback for a code this build does not know.
  function nodeSettingsWarnings(out) {
    var t = text();
    var list = [];
    if (out && out.warning_code) {
      list.push(out.warning_code === 'NODE_WITHOUT_DESKTOP' ? t.nodeWithoutDesktop : String(out.warning || ''));
    }
    if (out && out.srv_warning_code) {
      list.push(out.srv_warning_code === 'NODE_SRV_STOPPED' ? t.nodeSrvStopped : String(out.srv_warning || ''));
    }
    return list.filter(function (item) { return !!item; });
  }

  function saveNodeSettings() {
    var id = editingNodeID;
    if (!id) return;
    var panel = host();
    if (panel && panel._savingNodeSettings) return;
    var name = String(byID('desktopNodeEditName').value || '').trim();
    if (!name) {
      showToast(text().needNodeName, 'error');
      return;
    }
    var owner = byID('desktopNodeEditOwner').value;
    var directInput = byID('desktopNodeEditDirect');
    var direct = directInput ? String(directInput.value || '').trim() : '';
    if (!validDirectUrl(direct)) {
      showToast(text().badDirectUrl, 'error');
      if (directInput && directInput.focus) directInput.focus();
      return;
    }
    var payload = { name: name, owner_user_id: owner, direct_base: direct };
    // The srv switch rides along only when the admin changed it: a rename
    // must not decide where this account's bots run.
    var srvBox = byID('desktopNodeEditSrv');
    if (srvBox && editingNodeSrv) {
      var wantSrv = !!srvBox.checked;
      if (wantSrv !== editingNodeSrv.active) {
        if (wantSrv && !String(owner || '').trim()) {
          showToast(text().nodeSrvNeedOwner, 'error');
          return;
        }
        payload.use_srv = wantSrv;
        if (wantSrv) {
          var secretInput = byID('desktopNodeEditSrvSecret');
          var typed = secretInput ? String(secretInput.value || '').trim() : '';
          if (typed) payload.srv_admin_secret = typed;
        }
      }
    }
    var button = byID('desktopNodeEditSave');
    if (panel) panel._savingNodeSettings = true;
    if (button) button.disabled = true;
    api('/api/admin/bots/nodes/' + encodeURIComponent(id) + '/settings', {
      method: 'POST',
      body: JSON.stringify(payload)
    }).then(function (out) {
      closeNodeSettings();
      // The Hub answers a warning when the scope change cannot reach the
      // user's computer list (a node without a desktop service). The admin
      // must see it, or the user waits for a computer that never shows up.
      nodeSettingsWarnings(out).forEach(function (message) { showToast(message, 'warn'); });
      return load();
    }).catch(function (err) { showToast(messageOf(err), 'error'); }).then(function () {
      if (panel) panel._savingNodeSettings = false;
      if (button) button.disabled = false;
    });
  }

  function onNodeListClick(event) {
    var button = event && event.target;
    var settings = button && button.getAttribute && button.getAttribute('data-node-settings');
    if (settings) {
      openNodeSettings(settings);
      return;
    }
    var rotate = button && button.getAttribute && button.getAttribute('data-node-rotate');
    if (rotate) {
      api('/api/admin/bots/nodes/' + encodeURIComponent(rotate) + '/code', { method: 'POST', body: '{}' }).then(function (out) {
        showNodeCode(out && out.code ? out.code : '');
      }).catch(function (err) { showToast(messageOf(err), 'error'); });
      return;
    }
    var id = button && button.getAttribute && button.getAttribute('data-node-delete');
    if (!id) return;
    var ask = global.confirm;
    if (typeof ask === 'function' && !ask(text().confirmDeleteNode)) return;
    api('/api/admin/bots/nodes/' + encodeURIComponent(id), { method: 'DELETE' }).then(function () {
      return loadNodes();
    }).catch(function (err) { showToast(messageOf(err), 'error'); });
  }

  function scopeLabel(scope) {
    if (scope === 'department') return text().department;
    if (scope === 'user') return text().user;
    return text().global;
  }

  function targetLabel(scope, id) {
    if (!id) return '';
    var list = scope === 'user' ? orgChoices().users : orgChoices().departments;
    for (var i = 0; i < list.length; i += 1) {
      if (list[i].id === id) return list[i].label;
    }
    return id;
  }

  // The picture reasons the backend reports. They are codes, not sentences:
  // the panel turns them into text the admin reads.
  function pictureReasonText(reason) {
    var t = text();
    var code = String(reason || '');
    if (code === 'ok') return t.pictureReady;
    if (code === 'node_offline') return t.pictureNodeOffline;
    if (code === 'no_node') return t.pictureNoNode;
    if (code === 'base_undialable') return t.pictureBaseUndiallable;
    if (code === 'unreachable') return t.probeUnreachable;
    if (code === 'published_undialable') return t.picturePublishedUndiallable;
    if (code === 'old_desktopd') return t.pictureOldDesktopd;
    return code;
  }

  // The probe answer, rendered under the service it belongs to.
  function probeResultHTML(entry) {
    var t = text();
    if (!entry) return '';
    if (entry.state === 'working') {
      return '<div class="bot-desktop-probe"><span class="bot-node-tag bot-node-tag-dim">'
        + escapeHtml(t.probeWorking) + '</span></div>';
    }
    if (entry.state === 'error') {
      return '<div class="bot-desktop-probe"><span class="bot-node-tag bot-node-tag-own">'
        + escapeHtml(t.probeUnreachable) + '</span> ' + escapeHtml(entry.message || t.failed) + '</div>';
    }
    var data = entry.data || {};
    var parts = [];
    parts.push('<span class="bot-node-tag' + (data.reachable ? '' : ' bot-node-tag-own') + '">'
      + escapeHtml(data.reachable ? t.probeReachable : t.probeUnreachable) + '</span>');
    if (data.version) parts.push('<span>' + escapeHtml(t.nodeVersion + ' ' + data.version) + '</span>');
    if (data.published_base) parts.push('<span>' + escapeHtml(t.probePublished + ': ' + data.published_base) + '</span>');
    if (data.effective_origin) parts.push('<span>' + escapeHtml(t.probeEffective + ': ' + data.effective_origin) + '</span>');
    if (data.reason) parts.push('<span>' + escapeHtml(t.probeReason + ': ' + pictureReasonText(data.reason)) + '</span>');
    if (data.detail) parts.push('<span>' + escapeHtml(t.probeDetail + ': ' + data.detail) + '</span>');
    return '<div class="bot-desktop-probe">' + parts.join(' ') + '</div>';
  }

  // probeServer asks one service how it is doing. The answer says whether
  // the picture can be fetched and, when it cannot, which address stands
  // in the way.
  function probeServer(id) {
    if (!id) return;
    var panel = host();
    if (panel && panel._probing === id) return;
    if (panel) panel._probing = id;
    probeResults[id] = { state: 'working' };
    render(host() && host()._view ? host()._view : { servers: [], assignments: [] });
    api('/api/admin/desktop-services/' + encodeURIComponent(id) + '/probe', { method: 'POST', body: '{}' })
      .then(function (out) {
        probeResults[id] = { state: 'done', data: out || {} };
      })
      .catch(function (err) {
        probeResults[id] = { state: 'error', message: messageOf(err) };
      })
      .then(function () {
        if (panel) panel._probing = '';
        render(host() && host()._view ? host()._view : { servers: [], assignments: [] });
      });
  }

  // capabilityKindLabel names a device kind the way the admin reads it.
  function capabilityKindLabel(kind) {
    var t = text();
    switch (String(kind || '')) {
      case 'linux':
        return t.capLinux;
      case 'windows':
        return t.capWindows;
      case 'macos':
        return t.capMacos;
      case 'android_tablet':
        return t.capAndroidTablet;
      case 'android_phone':
        return t.capAndroidPhone;
      default:
        return String(kind || '');
    }
  }

  function formatCapTime(raw) {
    if (!raw) return '';
    var d = new Date(raw);
    if (isNaN(d.getTime())) return String(raw);
    var pad = function (n) { return n < 10 ? '0' + n : String(n); };
    return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate())
      + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
  }

  function repairKeyOf(id, target, image) {
    return String(id || '') + ':' + String(target || '') + (image ? ':' + String(image) : '');
  }

  // capabilityResultHTML renders a structured capability summary for one
  // service: desktop types, per-image pull/readiness state with targeted
  // repair buttons, and host runtime prerequisites.
  function capabilityResultHTML(entry, id) {
    var t = text();
    if (!entry) return '';
    if (entry.state === 'working') {
      return '<div class="bot-cap-panel bot-cap-panel-dim"><span class="bot-node-tag bot-node-tag-dim">'
        + escapeHtml(t.capReading) + '</span></div>';
    }
    if (entry.state === 'error') {
      return '<div class="bot-cap-panel bot-cap-panel-err"><span class="bot-node-tag bot-node-tag-own">'
        + escapeHtml(t.capFailed) + '</span> <span class="bot-cap-err-text">'
        + escapeHtml(entry.message || t.failed) + '</span></div>';
    }
    var data = entry.data || {};
    var caps = data.capabilities || {};
    var panel = host();
    var repairingMap = panel && panel._repairingMap ? panel._repairingMap : {};
    var repairButton = function (target, label, image, disabled) {
      var busy = !!repairingMap[repairKeyOf(id, target, image)];
      return '<button type="button" class="btn-secondary bot-cap-btn" data-desktop-repair="' + escapeHtml(id)
        + '" data-desktop-repair-target="' + escapeHtml(target) + '"'
        + (image ? ' data-desktop-repair-image="' + escapeHtml(image) + '"' : '')
        + (busy || disabled ? ' disabled' : '') + '>' + escapeHtml(busy ? t.capRepairing : label) + '</button>';
    };

    var docker = caps.docker || {};
    var dockerText = docker.ok
      ? (docker.version || t.capOk) + (docker.arch ? ' / ' + docker.arch : '')
      : (docker.detail || t.capNo);
    var isolation = caps.isolation || {};
    var metaBits = [];
    metaBits.push('<span>' + escapeHtml(t.capDocker + ' ' + dockerText) + '</span>');
    metaBits.push('<span>' + escapeHtml(t.capIsolation + ': ' + (isolation.enabled ? t.capOn : t.capOff)) + '</span>');
    if (caps.at) {
      metaBits.push('<span title="' + escapeHtml(caps.at) + '">' + escapeHtml(t.capAt + ' ' + formatCapTime(caps.at)) + '</span>');
    }

    var head = '<div class="bot-cap-head">'
      + '<div class="bot-cap-head-left">'
      + '<span class="bot-cap-title">' + escapeHtml(t.capTitle) + '</span>'
      + '<span class="bot-node-tag' + (data.live === false ? ' bot-node-tag-dim' : ' bot-cap-tag-ok') + '">'
      + escapeHtml(data.live === false ? t.capStale : t.capLive) + '</span>'
      + '</div>'
      + '<div class="bot-cap-head-meta">' + metaBits.join('<span class="bot-node-sep">\u00b7</span>') + '</div>'
      + '</div>';

    var rows = [];

    // Row 1: Desktop types.
    var types = caps.desktop_types || [];
    if (types.length) {
      var typeChips = types.map(function (item) {
        var ok = item && item.supported === true;
        var label = capabilityKindLabel(item && item.type);
        var reason = !ok && item && item.reason ? String(item.reason) : '';
        return '<span class="bot-cap-chip ' + (ok ? 'bot-cap-chip-ok' : 'bot-cap-chip-warn') + '"'
          + (reason ? ' title="' + escapeHtml(reason) + '"' : '') + '>'
          + '<span class="bot-cap-dot"></span>'
          + escapeHtml(label) + '</span>';
      }).join('');
      rows.push('<div class="bot-cap-label">' + escapeHtml(t.capTypes) + '</div>'
        + '<div class="bot-cap-chips">' + typeChips + '</div>');
    }

    // Row 2: Images with per-image status and targeted repair button.
    var images = caps.images || [];
    if (images.length) {
      var imgRows = images.map(function (image) {
        var name = String((image && image.name) || '');
        var ok = image && image.present === true;
        var state = ok ? 'present' : String((image && image.state) || 'missing');
        var detail = image && image.detail ? String(image.detail) : '';
        var badgeClass = 'bot-cap-chip-warn';
        var badgeText = t.capMissingImage;
        var action = '';
        if (ok) {
          badgeClass = 'bot-cap-chip-ok';
          badgeText = t.capReady;
        } else if (state === 'pulling') {
          badgeClass = 'bot-cap-chip-info';
          badgeText = t.capPulling;
          action = repairButton('image', t.capPulling + '\u2026', name, true);
        } else if (state === 'failed') {
          badgeClass = 'bot-cap-chip-err';
          badgeText = t.capPullFailed;
          action = repairButton('image', t.capRetryImage, name, false);
        } else {
          action = repairButton('image', t.capRepairImage, name, false);
        }
        return '<div class="bot-cap-img">'
          + '<div class="bot-cap-img-main">'
          + '<code class="bot-cap-img-name">' + escapeHtml(name) + '</code>'
          + '<span class="bot-cap-chip ' + badgeClass + '"><span class="bot-cap-dot"></span>'
          + escapeHtml(badgeText) + '</span>'
          + (action ? '<span class="bot-cap-img-act">' + action + '</span>' : '')
          + '</div>'
          + (!ok && detail ? '<div class="bot-cap-detail" title="' + escapeHtml(detail) + '">' + escapeHtml(detail) + '</div>' : '')
          + '</div>';
      }).join('');
      rows.push('<div class="bot-cap-label">' + escapeHtml(t.capImages) + '</div>'
        + '<div class="bot-cap-images">' + imgRows + '</div>');
    }

    // Row 3: Runtime prerequisites (adb, binderfs).
    var envItems = [];
    var adb = caps.adb || {};
    envItems.push('<div class="bot-cap-env-item">'
      + '<div class="bot-cap-env-main">'
      + '<span class="bot-cap-chip ' + (adb.available ? 'bot-cap-chip-ok' : 'bot-cap-chip-warn') + '">'
      + '<span class="bot-cap-dot"></span>' + escapeHtml(t.capADB) + '</span>'
      + '</div>'
      + (!adb.available && adb.detail ? '<div class="bot-cap-detail" title="' + escapeHtml(adb.detail) + '">' + escapeHtml(adb.detail) + '</div>' : '')
      + '</div>');

    var binder = caps.binder || {};
    var binderLabel = t.capBinder + (binder.available && binder.path ? ' ' + binder.path : '');
    envItems.push('<div class="bot-cap-env-item">'
      + '<div class="bot-cap-env-main">'
      + '<span class="bot-cap-chip ' + (binder.available ? 'bot-cap-chip-ok' : 'bot-cap-chip-warn') + '">'
      + '<span class="bot-cap-dot"></span>' + escapeHtml(binderLabel) + '</span>'
      + (binder.available !== true ? repairButton('binder', t.capRepairBinder, '', false) : '')
      + '</div>'
      + (!binder.available && binder.detail ? '<div class="bot-cap-detail" title="' + escapeHtml(binder.detail) + '">' + escapeHtml(binder.detail) + '</div>' : '')
      + '</div>');

    rows.push('<div class="bot-cap-label">' + escapeHtml(t.capEnv) + '</div>'
      + '<div class="bot-cap-env">' + envItems.join('') + '</div>');

    var extraDetail = data.detail
      ? '<div class="bot-cap-note">' + escapeHtml(t.capDetail + ': ' + data.detail) + '</div>'
      : '';

    return '<div class="bot-cap-panel">' + head + '<div class="bot-cap-grid">' + rows.join('') + '</div>' + extraDetail + '</div>';
  }

  // renderCapabilityView redraws the service list with the answers the
  // services gave.
  function renderCapabilityView() {
    var panel = host();
    render(panel && panel._view ? panel._view : { servers: [], assignments: [] });
  }

  // fetchCapability asks one service what it can do and keeps the answer
  // under that service. It never rejects: a service that cannot answer
  // gets an error entry the panel shows.
  function fetchCapability(id) {
    return api('/api/admin/desktop-services/' + encodeURIComponent(id) + '/capabilities')
      .then(function (out) {
        capabilityResults[id] = { state: 'done', data: out || {} };
      })
      .catch(function (err) {
        capabilityResults[id] = { state: 'error', message: messageOf(err) };
      });
  }

  // loadCapability reads one service again, at the admin's request.
  function loadCapability(id) {
    if (!id) return;
    capabilityResults[id] = { state: 'working' };
    renderCapabilityView();
    fetchCapability(id).then(function () {
      renderCapabilityView();
    });
  }

  // repairService asks one service to fix what it is missing: a desktop
  // image, or the host binderfs the Android containers need. The service
  // works in the background, so its report is read again afterwards.
  function repairService(id, target, image) {
    if (!id || !target) return;
    var panel = host();
    var key = repairKeyOf(id, target, image);
    if (panel) {
      if (!panel._repairingMap) panel._repairingMap = {};
      if (panel._repairingMap[key]) return;
      panel._repairingMap[key] = true;
    }
    renderCapabilityView();
    var body = { target: target };
    if (image) body.image = image;
    api('/api/admin/desktop-services/' + encodeURIComponent(id) + '/repair', {
      method: 'POST',
      body: JSON.stringify(body)
    }).then(function (out) {
      if (out && out.state === 'failed') {
        showToast(out.message || text().capPullFailed, 'error');
      } else if (out && out.state === 'present') {
        showToast(text().capReady, 'success');
      } else {
        showToast(text().capRepairSent, 'success');
      }
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () {
      if (panel && panel._repairingMap) delete panel._repairingMap[key];
      loadCapability(id);
    });
  }

  // nodeVirtualBase is the address a node-backed service answers on. It
  // never resolves on its own: the node tunnel carries it.
  function nodeVirtualBase(nodeID) {
    return 'http://desktopd.' + String(nodeID || '').trim() + '.node.invalid';
  }

  // isVirtualHost reports whether an address is one of those node hosts.
  function isVirtualHost(value) {
    var raw = String(value || '').trim();
    var parsed;
    try { parsed = new URL(raw); } catch (err) { return false; }
    var host = String(parsed.hostname || '').toLowerCase().replace(/\.+$/, '');
    return host === 'node.invalid' || host.endsWith('.node.invalid');
  }

  function setUrlReadonly(on) {
    var url = byID('desktopServiceEditUrl');
    if (!url) return;
    url.readOnly = !!on;
    if (url.setAttribute) url.setAttribute('readonly', on ? 'readonly' : '');
    if (on === false && url.removeAttribute) url.removeAttribute('readonly');
  }

  // selectedNodeID is the node the admin picked in the dialog, '' for not bound.
  function selectedNodeID() {
    var select = byID('desktopServiceEditNodeSelect');
    return select ? String(select.value || '') : '';
  }

  // fillNodeSelect lists the nodes an admin can bind a service to. The node
  // a service is bound to stays in the list even when the node list does
  // not carry it, so saving never unbinds it by accident.
  function fillNodeSelect(selected) {
    var select = byID('desktopServiceEditNodeSelect');
    if (!select) return;
    var panel = host();
    var nodes = (panel && panel._nodes && panel._nodes.nodes) || [];
    var t = text();
    var html = '<option value="">' + escapeHtml(t.bindNodeNone) + '</option>';
    var seen = {};
    nodes.forEach(function (node) {
      if (!node || !node.id) return;
      seen[node.id] = true;
      var label = String(node.name || node.id) + ' \u00b7 ' + (node.online ? t.nodeOnline : t.nodeOffline);
      html += '<option value="' + escapeHtml(node.id) + '">' + escapeHtml(label) + '</option>';
    });
    var current = String(selected || '');
    if (current && !seen[current]) {
      html += '<option value="' + escapeHtml(current) + '">' + escapeHtml(current) + '</option>';
    }
    select.innerHTML = html;
    select.value = current;
  }

  // onNodeSelectChange follows the admin's pick in the dialog: a bound
  // service answers on the node address and the field is locked, an unbound
  // one names a real address again.
  function onNodeSelectChange() {
    var select = byID('desktopServiceEditNodeSelect');
    var url = byID('desktopServiceEditUrl');
    if (!select || !url) return;
    var nodeID = String(select.value || '');
    var t = text();
    if (nodeID) {
      var current = String(url.value || '').trim();
      if (current && !isVirtualHost(current)) nodeFreeBaseURL = current;
      url.value = nodeVirtualBase(nodeID);
      setUrlReadonly(true);
      setLabel('desktopServiceEditNodeHint', t.nodeAddressLocked);
      return;
    }
    setUrlReadonly(false);
    // A service that was on a node needs a real address again, so the last
    // one it answered on is handed back to the field.
    if (nodeFreeBaseURL) url.value = nodeFreeBaseURL;
    if (editingServer && editingServer.node_id) setLabel('desktopServiceEditNodeHint', t.unbindNeedsRealUrl);
    else setLabel('desktopServiceEditNodeHint', '');
  }

  // nodeIDToSend is the binding the request carries. An empty value takes
  // the service off its node; no value at all leaves the binding as it is.
  function nodeIDToSend() {
    if (!editingId) return undefined;
    return selectedNodeID();
  }

  // postedBaseURL is the address the request carries. The node owns the
  // address of a bound service and the backend rewrites it anyway, so a
  // service that was not on a node yet keeps its own address instead of a
  // virtual host the update would reject.
  function postedBaseURL(fields, nodeID) {
    var raw = fields.url.value.trim();
    if (!nodeID) return raw;
    if (editingServer && !editingServer.node_id) return nodeFreeBaseURL || raw;
    return raw;
  }

  // validFormBaseURL checks the address the admin sees. A bound service
  // carries the address of its node, an unbound one a real address.
  function validFormBaseURL(fields, body) {
    var nodeID = String(body.node_id || '');
    var shown = fields.url.value.trim();
    if (nodeID) return sameStoredUrl(shown, nodeVirtualBase(nodeID));
    if (isVirtualHost(shown)) return false;
    return validServiceUrl(shown);
  }

  function render(view) {
    var panel = host();
    if (panel) panel._view = view;
    fillUserSelect();
    var servers = view.servers || [];
    var list = byID('desktopServerList');
    if (list) {
      var assignedIds = {};
      (view.assignments || []).forEach(function (item) { if (item && item.server_id) assignedIds[item.server_id] = true; });
      var orgUsers = orgChoices().users || [];
      list.innerHTML = servers.length ? servers.map(function (server) {
        var t = text();
        var token = server.token_set ? t.tokenSet : t.tokenMissing;
        var inUse = !!assignedIds[server.id];
        var ownTag = server.owner_user_id
          ? t.serverPersonal + ' ' + nodeOwnerLabel(server, orgUsers)
          : t.serverShared;
        var nodeState = server.node_id
          ? ' <span class="bot-node-tag' + (server.node_online ? '' : ' bot-node-tag-own') + '">' + escapeHtml(t.nodeDesktop + ' ' + (server.node_online ? t.nodeOnline : t.nodeOffline)) + '</span>'
          : '';
        // Where the picture address comes from: a node tunnel carries it, a
        // plain address is dialed as it is.
        var kind = server.origin_kind || (server.node_id ? 'node' : 'direct');
        var originChip = '<span class="bot-node-tag bot-node-tag-dim">'
          + escapeHtml(kind === 'node' ? t.originNode : t.originDirect) + '</span>';
        var pictureChip = '';
        if (server.picture_reason) {
          var ready = server.picture_ready === true || server.picture_reason === 'ok';
          // A direct service nobody has checked yet is not a fault: it is
          // a question the admin answers with the check button.
          var unchecked = server.picture_reason === 'no_node';
          var chipClass = ready ? 'bot-node-tag'
            : (unchecked ? 'bot-node-tag bot-node-tag-dim' : 'bot-node-tag bot-node-tag-own');
          pictureChip = '<span class="' + chipClass + '">'
            + escapeHtml(pictureReasonText(server.picture_reason)) + '</span>';
        }
        var probe = probeResults[server.id] ? probeResultHTML(probeResults[server.id]) : '';
        var capability = capabilityResultHTML(capabilityResults[server.id], server.id);
        return '<div class="bot-svc-card">'
          + '<div class="bot-svc-head">'
          + '<div class="bot-svc-title">'
          + '<strong class="bot-svc-name">' + escapeHtml(server.name) + '</strong>'
          + ' <span class="bot-node-tag' + (server.owner_user_id ? ' bot-node-tag-own' : '') + '">' + escapeHtml(ownTag) + '</span>'
          + nodeState
          + ' ' + originChip
          + (pictureChip ? ' ' + pictureChip : '')
          + '</div>'
          + '<div class="bot-actions bot-svc-actions">'
          + '<button type="button" class="btn-secondary" data-desktop-capability="' + escapeHtml(server.id) + '">'
          + escapeHtml(capabilityResults[server.id] ? t.capRefresh : t.capCheck) + '</button>'
          + '<button type="button" class="btn-secondary" data-desktop-probe="' + escapeHtml(server.id) + '">' + escapeHtml(t.check) + '</button>'
          + '<button type="button" class="btn-secondary" data-desktop-edit="' + escapeHtml(server.id) + '">' + escapeHtml(t.edit) + '</button>'
          + '<button type="button" class="btn-danger" data-desktop-delete="' + escapeHtml(server.id) + '"'
          + (inUse ? ' disabled title="' + escapeHtml(text().assignedDelete) + '"' : '') + '>' + escapeHtml(text().remove) + '</button>'
          + '</div>'
          + '</div>'
          + '<div class="bot-svc-meta">'
          + '<span class="bot-svc-url">' + escapeHtml(server.base_url) + '</span>'
          + '<span class="bot-node-sep">\u00b7</span>'
          + '<span>' + escapeHtml(server.image + ' / ' + server.memory + ' / ' + server.cpus + ' CPU / shm ' + server.shm_size + ' / ' + token) + '</span>'
          + '</div>'
          + probe
          + capability
          + '</div>';
      }).join('') : '<p>' + escapeHtml(text().empty) + '</p>';
      list.querySelectorAll('[data-desktop-edit]').forEach(function (button) {
        button.addEventListener('click', function () { openServiceEdit(button.getAttribute('data-desktop-edit')); });
      });
      list.querySelectorAll('[data-desktop-delete]').forEach(function (button) {
        button.addEventListener('click', function () { removeServer(button.getAttribute('data-desktop-delete')); });
      });
      list.querySelectorAll('[data-desktop-probe]').forEach(function (button) {
        button.addEventListener('click', function () { probeServer(button.getAttribute('data-desktop-probe')); });
      });
      list.querySelectorAll('[data-desktop-capability]').forEach(function (button) {
        button.addEventListener('click', function () { loadCapability(button.getAttribute('data-desktop-capability')); });
      });
      list.querySelectorAll('[data-desktop-repair]').forEach(function (button) {
        button.addEventListener('click', function () {
          repairService(button.getAttribute('data-desktop-repair'), button.getAttribute('data-desktop-repair-target'),
            button.getAttribute('data-desktop-repair-image'));
        });
      });
    }
    var select = byID('desktopServer');
    if (select) {
      var selected = select.value;
      select.innerHTML = servers.map(function (server) {
        return '<option value="' + escapeHtml(server.id) + '">' + escapeHtml(server.name) + '</option>';
      }).join('');
      if (selected) select.value = selected;
      if (!select.value && servers[0]) select.value = servers[0].id;
    }
    renderAssignments(view);
    relayHint();
    // The node rows name the desktop service on each node, so they follow
    // the service view.
    if (panel && panel._nodes) renderNodes(panel._nodes);
  }

  function relayHint() {
    var hint = byID('desktopRelayHint');
    if (!hint) return;
    var panel = host();
    var view = (panel && panel._view) || {};
    var nodes = (panel && panel._nodes && panel._nodes.nodes) || [];
    var selected = byID('desktopServer') && byID('desktopServer').value;
    var server = null;
    (view.servers || []).forEach(function (item) {
      if (item && item.id === selected) server = item;
    });
    if (!server || !server.node_id) {
      hint.textContent = '';
      return;
    }
    // Only a user assignment moves that user's bots onto the node's srv.
    // Everyone and department assignments keep the public connection, so
    // the desktop and the bots stay on different networks.
    var scope = byID('desktopScope') && byID('desktopScope').value;
    var local = false;
    if (scope === 'user') {
      nodes.forEach(function (node) {
        if (node && node.id === server.node_id && node.has_srv) local = true;
      });
    }
    hint.textContent = local ? '' : text().relayDelay;
  }

  function renderAssignments(view) {
    var assignments = byID('desktopAssignList');
    if (!assignments || !view) return;
    var names = {};
    (view.servers || []).forEach(function (server) { names[server.id] = server.name; });
    assignments.innerHTML = (view.assignments || []).map(function (item) {
      var who = scopeLabel(item.scope);
      var named = targetLabel(item.scope, item.target_id);
      if (named) who += ' ' + named;
      return '<div class="bot-row"><span>' + escapeHtml(who) + ' \u2192 ' + escapeHtml(names[item.server_id] || item.server_id) + '</span>'
        + '<button type="button" class="btn-danger" data-assign-delete="' + escapeHtml(item.id) + '">' + escapeHtml(text().remove) + '</button></div>';
    }).join('');
    assignments.querySelectorAll('[data-assign-delete]').forEach(function (button) {
      button.addEventListener('click', function () { removeAssignment(button.getAttribute('data-assign-delete')); });
    });
  }

  // The fields the dialog reads from: both add and edit mode. The save
  // helper takes the fields so the validation stays shared.
  function editFields() {
    return {
      name: byID('desktopServiceEditName'),
      url: byID('desktopServiceEditUrl'),
      token: byID('desktopServiceEditToken'),
      image: byID('desktopServiceEditImage'),
      memory: byID('desktopServiceEditMemory'),
      cpus: byID('desktopServiceEditCpus'),
      shm: byID('desktopServiceEditShm')
    };
  }

  function formBody(fields) {
    var nodeID = nodeIDToSend();
    var body = {
      name: fields.name.value.trim(),
      base_url: postedBaseURL(fields, nodeID),
      image: fields.image.value.trim(),
      memory: fields.memory.value.trim(),
      cpus: fields.cpus.value.trim(),
      shm_size: fields.shm.value.trim()
    };
    // The node binding rides along with the edit: absent leaves it as it is,
    // an empty value takes the service off the node.
    if (typeof nodeID === 'string') body.node_id = nodeID;
    return body;
  }

  var nodeCodeCopyTimer = null;

  function showNodeCode(code) {
    var el = byID('desktopNodeCodeOut');
    if (!el) return;
    var textCode = String(code || '').trim();
    setLabel('desktopNodeCodeHint', text().nodeCodeReady);
    var input = byID('desktopNodeCodeValue');
    if (input) input.value = textCode;
    var copyBtn = byID('desktopNodeCodeCopy');
    if (nodeCodeCopyTimer) {
      clearTimeout(nodeCodeCopyTimer);
      nodeCodeCopyTimer = null;
    }
    if (copyBtn) {
      if (copyBtn.dataset) copyBtn.dataset.copied = '';
      copyBtn.textContent = text().nodeCodeCopy;
      copyBtn.disabled = !textCode;
    }
    el.hidden = false;
  }

  function selectNodeCodeInput() {
    var input = byID('desktopNodeCodeValue');
    if (!input) return;
    if (typeof input.select === 'function') input.select();
    if (typeof input.setSelectionRange === 'function') {
      input.setSelectionRange(0, String(input.value || '').length);
    }
  }

  function copyNodeCode() {
    var input = byID('desktopNodeCodeValue');
    var value = input ? String(input.value || '').trim() : '';
    if (!value) return;
    var done = function () {
      showToast(text().nodeCodeCopyDone, 'success');
      var cur = byID('desktopNodeCodeValue');
      if (cur && String(cur.value || '').trim() !== value) return;
      var copyBtn = byID('desktopNodeCodeCopy');
      if (copyBtn) {
        if (copyBtn.dataset) copyBtn.dataset.copied = '1';
        copyBtn.textContent = text().nodeCodeCopied;
        if (nodeCodeCopyTimer) clearTimeout(nodeCodeCopyTimer);
        nodeCodeCopyTimer = setTimeout(function () {
          nodeCodeCopyTimer = null;
          var btn = byID('desktopNodeCodeCopy');
          if (!btn) return;
          if (btn.dataset) btn.dataset.copied = '';
          btn.textContent = text().nodeCodeCopy;
        }, 1800);
      }
    };
    var fail = function () {
      showToast(text().nodeCodeCopyFailed, 'error');
    };
    var fallback = function () {
      try {
        if (input && typeof input.focus === 'function') input.focus();
        selectNodeCodeInput();
        if (typeof document.execCommand === 'function' && document.execCommand('copy')) {
          done();
          return;
        }
      } catch (err) {
        // Fall through to temporary textarea fallback.
      }
      var area = document.createElement('textarea');
      area.value = value;
      area.setAttribute('readonly', '');
      area.style.position = 'fixed';
      area.style.opacity = '0';
      document.body.appendChild(area);
      if (typeof area.select === 'function') area.select();
      try {
        if (typeof document.execCommand === 'function' && document.execCommand('copy')) done();
        else fail();
      } catch (err) {
        fail();
      }
      document.body.removeChild(area);
    };
    if (global.navigator && global.navigator.clipboard && typeof global.navigator.clipboard.writeText === 'function') {
      global.navigator.clipboard.writeText(value).then(done, fallback);
      return;
    }
    fallback();
  }

  function issueNodeCode() {
    var name = byID('desktopNodeName').value.trim();
    if (!name) {
      showToast(text().needNodeName, 'error');
      byID('desktopNodeName').focus();
      return;
    }
    var button = byID('desktopNodeCode');
    if (button) button.disabled = true;
    api('/api/admin/bots/nodes/codes', { method: 'POST', body: JSON.stringify({ name: name }) }).then(function (out) {
      showNodeCode(out && out.code ? out.code : '');
    }).catch(function (err) {
      showToast(messageOf(err), 'error');
    }).then(function () {
      if (button) button.disabled = false;
    });
  }

  // saveServiceEdit saves the dialog. Edit mode patches the service the
  // dialog was opened for, and the token only rides along when the admin
  // typed one (blank keeps the saved one). Add mode POSTs a fresh service,
  // so the token is required.
  function saveServiceEdit() {
    var adding = !editingId;
    var id = editingId;
    var panel = host();
    if (panel && panel._savingEdit) return;
    var fields = editFields();
    var body = formBody(fields);
    if (!body.name || !body.base_url) {
      showToast(text().needFields, 'error');
      return;
    }
    if (!validFormBaseURL(fields, body)) {
      showToast(text().badUrl, 'error');
      return;
    }
    if (!validResources(body)) {
      showToast(text().badResources, 'error');
      return;
    }
    var token = fields.token.value;
    if (adding) {
      if (!String(token).trim()) {
        showToast(text().tokenHint, 'error');
        return;
      }
      body.access_token = token;
    } else if (token !== '') {
      body.access_token = token;
    }
    if (panel) panel._savingEdit = true;
    var button = byID('desktopServiceEditSave');
    if (button) button.disabled = true;
    var request = adding
      ? api('/api/admin/desktop-services', { method: 'POST', body: JSON.stringify(body) })
      : api('/api/admin/desktop-services/' + encodeURIComponent(id), { method: 'PATCH', body: JSON.stringify(body) });
    return request.then(function () {
      closeServiceEdit();
      showToast(text().saved, 'success');
      return load().catch(function (err) { showToast(messageOf(err), 'error'); });
    }).catch(function (err) { showToast(messageOf(err), 'error'); }).then(function () {
      if (panel) panel._savingEdit = false;
      if (button) button.disabled = false;
    });
  }

  function removeServer(id) {
    if (!global.confirm(text().confirmDelete)) return;
    if (editingId === id) closeServiceEdit();
    return api('/api/admin/desktop-services/' + encodeURIComponent(id), { method: 'DELETE' }).then(load).catch(function (err) { showToast(messageOf(err), 'error'); });
  }

  function assignmentExists(scope, target) {
    var view = (host() && host()._view) || {};
    var want = String(target || '');
    return (view.assignments || []).some(function (item) {
      return item && item.scope === scope && String(item.target_id || '') === want;
    });
  }

  function validResources(body) {
    if (body.image && !/^[A-Za-z0-9][A-Za-z0-9._:/-]{0,200}$/.test(body.image)) return false;
    if (!/^[1-9][0-9]{0,6}[kmg]i?b?$/i.test(body.memory || '')) return false;
    if (!/^[1-9][0-9]{0,6}[kmg]i?b?$/i.test(body.shm_size || '')) return false;
    var cpus = Number(body.cpus);
    if (!body.cpus || !isFinite(cpus) || cpus <= 0 || cpus > 64) return false;
    return true;
  }

  function addAssignment() {
    var panel = host();
    if (panel && panel._assigning) return;
    var serverID = byID('desktopServer').value;
    if (!serverID) {
      showToast(text().needServer, 'error');
      return;
    }
    var scope = byID('desktopScope').value;
    var target = scope === 'global' ? '' : byID('desktopTarget').value;
    if (scope !== 'global' && !target) {
      showToast(text().targetPick, 'error');
      return;
    }
    if (assignmentExists(scope, target)) {
      showToast(text().alreadyAssigned, 'error');
      return;
    }
    var body = { scope: scope, server_id: serverID, target_id: target };
    if (panel) panel._assigning = true;
    var button = byID('desktopAssign');
    if (button) button.disabled = true;
    return api('/api/admin/desktop-services/assignments', { method: 'POST', body: JSON.stringify(body) }).then(function () {
      fillTargets();
      showToast(text().saved, 'success');
      return load().catch(function (err) { showToast(messageOf(err), 'error'); });
    }).catch(function (err) { showToast(messageOf(err), 'error'); }).then(function () {
      if (panel) panel._assigning = false;
      if (button) button.disabled = false;
    });
  }

  function removeAssignment(id) {
    if (!global.confirm(text().confirmUnassign)) return;
    return api('/api/admin/desktop-services/assignments/' + encodeURIComponent(id), { method: 'DELETE' }).then(load).catch(function (err) { showToast(messageOf(err), 'error'); });
  }

  function setRunStatus(msg) {
    var status = byID('desktopRunStatus');
    if (status) status.textContent = msg || '';
  }

  // The noVNC page is served by Hub and is framed here, so the Docker host's
  // VNC port and its token never reach the browser address bar.
  function ensureVncModal() {
    var overlay = byID('desktopVncOverlay');
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.id = 'desktopVncOverlay';
    overlay.className = 'session-modal-overlay';
    overlay.innerHTML = '<div class="session-modal" role="dialog" aria-modal="true" aria-labelledby="desktopVncTitle"'
      + ' style="width:min(1180px,calc(100% - 40px));height:min(780px,90vh);max-height:90vh;padding:0;display:flex;flex-direction:column;overflow:hidden">'
      + '<button type="button" class="close-btn" id="desktopVncClose" aria-label="' + escapeHtml(text().close) + '">&times;</button>'
      + '<div style="display:flex;align-items:center;gap:12px;padding:12px 44px 12px 16px;border-bottom:1px solid rgba(31,34,48,.08)">'
      + '<strong id="desktopVncTitle" style="flex:1;font-size:14px"></strong>'
      + '<a id="desktopVncNewTab" href="#" target="_blank" rel="noopener" style="font-size:12px"></a></div>'
      + '<div id="desktopVncBody" style="flex:1;min-height:0;background:#0b1220;display:flex;align-items:center;justify-content:center;color:#e2e8f0;font-size:13px"></div>'
      + '<div id="desktopVncNote" style="padding:8px 16px;border-top:1px solid rgba(31,34,48,.08);font-size:12px;color:#64748b"></div>'
      + '</div>';
    document.body.appendChild(overlay);
    bindDialogShell(overlay, closeVncModal);
    byID('desktopVncClose').addEventListener('click', closeVncModal);
    return overlay;
  }

  function applyVncI18n() {
    var overlay = byID('desktopVncOverlay');
    if (!overlay || !overlay.classList.contains('show')) return;
    setLabel('desktopVncTitle', overlay.dataset.title || text().view);
    setLabel('desktopVncNewTab', text().viewNewTab);
    setLabel('desktopVncNote', text().viewHold);
    var close = byID('desktopVncClose');
    if (close) close.setAttribute('aria-label', text().close);
  }

  // Handoff paths come from Hub, but the address behind them is whatever the
  // Docker service reported. Anything that is not an http(s) page or a
  // same-origin path could turn the frame into a javascript: URL.
  function safeFrameUrl(url) {
    var raw = String(url || '').trim();
    if (!raw) return '';
    if (raw.charAt(0) === '/') return raw.charAt(1) === '/' ? '' : raw;
    var parsed;
    try { parsed = new URL(raw); } catch (err) { return ''; }
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') return raw;
    return '';
  }

  function showVncMessage(msg) {
    var body = byID('desktopVncBody');
    if (body) body.textContent = msg || '';
  }

  // url empty opens the frame with the message area still showing, so the
  // request in flight has somewhere to say it is working.
  function openVncModal(url, title, userID) {
    var overlay = ensureVncModal();
    var body = byID('desktopVncBody');
    var link = byID('desktopVncNewTab');
    if (typeof title !== 'undefined') overlay.dataset.title = title;
    if (typeof userID !== 'undefined') vncUser = userID;
    body.innerHTML = '';
    vncFrame = null;
    if (url) {
      if (link) link.href = url;
      var frame = document.createElement('iframe');
      frame.src = url;
      frame.setAttribute('allowfullscreen', 'true');
      frame.style.cssText = 'width:100%;height:100%;border:0;display:block;background:#0b1220';
      vncFrame = frame;
      // The frame is served by Hub, so Esc works inside it too and the
      // keyboard goes to the desktop instead of the page behind it.
      frame.addEventListener('load', function () {
        try {
          frame.contentWindow.document.addEventListener('keydown', vncEscKey);
          frame.contentWindow.focus();
        } catch (err) { /* a frame Hub cannot touch stays as it is */ }
      });
      body.appendChild(frame);
    } else if (link) {
      link.removeAttribute('href');
    }
    overlay.classList.add('show');
    applyVncI18n();
    document.addEventListener('keydown', vncEscKey);
  }

  function vncEscKey(event) {
    if (event && (event.key === 'Escape' || event.key === 'Esc')) closeVncModal();
  }

  // Closing drops the iframe, which ends the noVNC websocket. The desktop
  // itself keeps running, so a check-and-stop is still the admin's call.
  function closeVncModal() {
    var overlay = byID('desktopVncOverlay');
    vncRequestSeq += 1;
    vncFrame = null;
    vncUser = '';
    document.removeEventListener('keydown', vncEscKey);
    if (!overlay) return;
    overlay.classList.remove('show');
    var body = byID('desktopVncBody');
    if (body) body.innerHTML = '';
    var link = byID('desktopVncNewTab');
    if (link) link.removeAttribute('href');
  }

  function statusLabel(status) {
    if (status === 'running') return text().statusRunning;
    if (status === 'stopped') return text().statusStopped;
    return status || '';
  }

  function setRunning(busy) {
    var start = byID('desktopStart');
    var stop = byID('desktopStop');
    var view = byID('desktopView');
    if (busy) {
      if (start) start.disabled = true;
      if (stop) stop.disabled = true;
      if (view) view.disabled = true;
      return;
    }
    syncDesktopActions();
  }

  // desktopBody is the action body for the selected entry: the owner, plus
  // the bot or computer the entry names. A Linux entry names no extra
  // target; its assignment resolves the computer.
  function desktopBody(item) {
    var body = { user_id: String(item.user_id || '') };
    if (item.bot_id) {
      body.bot_id = String(item.bot_id);
      if (item.kind) body.desktop_type = String(item.kind);
    } else if (item.node_id && String(item.kind || '') !== 'linux') {
      body.node_id = String(item.node_id);
    }
    return body;
  }

  function runDesktop(create) {
    var panel = host();
    if (panel && panel._running) return;
    var item = selectedDesktop();
    if (!item) {
      showToast(text().targetPick, 'error');
      return;
    }
    if (create ? item.start === false : item.stop === false) return;
    if (panel) panel._running = true;
    setRunning(true);
    setRunStatus(text().working);
    var path = create ? '/api/admin/desktop-services/desktops' : '/api/admin/desktop-services/desktops/stop';
    return api(path, { method: 'POST', body: JSON.stringify(desktopBody(item)) }).then(function (result) {
      var service = result && (result.server_name || result.server_id) || '';
      var detail = [service, statusLabel(result && result.status)].filter(Boolean).join(' ');
      var msg = (create ? text().started : text().stopped) + (detail ? ' ' + detail : '');
      setRunStatus(msg);
      showToast(msg, 'success');
    }).catch(function (err) {
      var msg = messageOf(err);
      setRunStatus(msg);
      showToast(msg, 'error');
    }).then(function () {
      if (panel) panel._running = false;
      setRunning(false);
    });
  }

  function viewDesktop() {
    var panel = host();
    if (panel && panel._running) return;
    var item = selectedDesktop();
    if (!item) {
      showToast(text().targetPick, 'error');
      return;
    }
    if (item.view === false) return;
    // The frame belongs to one desktop, not one person: the same user may
    // switch from their Linux desktop to an Android bot, and reusing the
    // old frame would show the wrong screen.
    var key = String(item.id || item.user_id || '');
    // Already watching this desktop: reconnecting would only drop the session.
    if (vncFrame && vncUser === key) {
      if (vncFrame.contentWindow) {
        try { vncFrame.contentWindow.focus(); } catch (err) { /* focus is best effort */ }
      }
      return;
    }
    if (panel) panel._running = true;
    setRunning(true);
    setRunStatus(text().working);
    var label = desktopOptionLabel(item);
    openVncModal('', text().view + (label ? ' \u00b7 ' + label : ''), key);
    showVncMessage(text().working);
    var seq = vncRequestSeq;
    return api('/api/admin/desktop-services/desktops/view', { method: 'POST', body: JSON.stringify(desktopBody(item)) }).then(function (result) {
      if (seq !== vncRequestSeq) return;
      var url = safeFrameUrl(result && result.novnc_url);
      if (!url) throw new Error(text().viewMissing);
      openVncModal(url);
      setRunStatus(text().viewOpened);
    }).catch(function (err) {
      if (seq !== vncRequestSeq) return;
      closeVncModal();
      var msg = messageOf(err);
      setRunStatus(msg);
      showToast(msg, 'error');
    }).then(function () {
      if (panel) panel._running = false;
      setRunning(false);
    });
  }

  global.mountBotDesktop = mount;
  global.loadBotDesktop = load;
  global.refreshBotDesktopTargets = fillTargets;
  if (global.AdminTabRegistry && typeof global.AdminTabRegistry.onLanguageChange === 'function') {
    global.AdminTabRegistry.onLanguageChange(applyDesktopI18n);
  }
})(window);
