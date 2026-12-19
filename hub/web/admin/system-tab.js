/*
 * System admin module.
 * ASCII only.
 */
const TLS_I18N = {
  en: {
    title: 'TLS / HTTPS',
    desc: 'Configure HTTPS and WebSocket encryption',
    reload: 'Reload',
    enable: 'Enable TLS',
    unknown: 'Unknown',
    certFile: 'Certificate File',
    keyFile: 'Key File',
    save: 'Save TLS',
    saving: 'Saving...',
    savedWaiting: 'Saved, waiting for restart...',
    savedRestart: 'Save and Restart',
    guideTitle: 'TLS Guide',
    guideContent: 'Hub listens on port 9399 for HTTPS/WSS when TLS is enabled.<br>Recommended: ECDSA P-256 certificate.<br>Use https:// and wss:// after enabling.<br>Alternatively, use nginx as a reverse proxy.',
    nginxTitle: 'Nginx Example',
    statusValidUntil: 'Valid until {date}',
    statusExpired: 'Expired',
    statusNotGenerated: 'Not generated',
    certExpiredHint: 'The certificate has expired and will be regenerated automatically after enabling TLS.',
    certGenerateHint: 'A self-signed certificate will be generated automatically the first time TLS is enabled.',
    loadFailed: 'Load TLS config failed: {error}',
    confirmEnable: 'Enable TLS? The process will restart automatically and the page may be unavailable for a short time.',
    confirmDisable: 'Disable TLS? The process will restart automatically and the page may be unavailable for a short time.',
    restartMessage: 'TLS {action}, the process is restarting. Please visit later: {url}',
    restartActionEnable: 'enabled',
    restartActionDisable: 'disabled',
    restartVisit: 'Visit the new address: {url}',
    saveFailed: 'Save TLS config failed: {error}',
    sans: 'SANs: {value}',
    statusOkBadge: '[OK]',
    statusExpiredBadge: '[EXPIRED]',
    statusPendingBadge: '[PENDING]'
  },
  zh: {
    title: 'TLS / HTTPS',
    desc: '\u914d\u7f6e HTTPS \u4e0e WebSocket \u52a0\u5bc6',
    reload: '\u5237\u65b0',
    enable: '\u542f\u7528 TLS',
    unknown: '\u672a\u77e5',
    certFile: '\u8bc1\u4e66\u6587\u4ef6',
    keyFile: '\u79c1\u94a5\u6587\u4ef6',
    save: '\u4fdd\u5b58 TLS',
    saving: '\u4fdd\u5b58\u4e2d...',
    savedWaiting: '\u5df2\u4fdd\u5b58\uff0c\u7b49\u5f85\u91cd\u542f...',
    savedRestart: '\u4fdd\u5b58\u5e76\u91cd\u542f',
    guideTitle: 'TLS \u6307\u5357',
    guideContent: '\u542f\u7528 TLS \u540e\uff0cHub \u4f1a\u5728 9399 \u7aef\u53e3\u76d1\u542c HTTPS/WSS\u3002<br>\u5efa\u8bae\uff1aECDSA P-256 \u8bc1\u4e66\u3002<br>\u542f\u7528\u540e\u8bf7\u4f7f\u7528 https:// \u548c wss://\u3002<br>\u4e5f\u53ef\u4f7f\u7528 nginx \u4f5c\u4e3a\u53cd\u5411\u4ee3\u7406\u3002',
    nginxTitle: 'Nginx \u793a\u4f8b',
    statusValidUntil: '\u6709\u6548\u81f3 {date}',
    statusExpired: '\u5df2\u8fc7\u671f',
    statusNotGenerated: '\u672a\u751f\u6210',
    certExpiredHint: '\u8bc1\u4e66\u5df2\u8fc7\u671f\uff0c\u542f\u7528\u540e\u5c06\u81ea\u52a8\u91cd\u65b0\u751f\u6210\u3002',
    certGenerateHint: '\u9996\u6b21\u542f\u7528\u65f6\u5c06\u81ea\u52a8\u751f\u6210\u81ea\u7b7e\u540d\u8bc1\u4e66\u3002',
    loadFailed: '\u52a0\u8f7d TLS \u914d\u7f6e\u5931\u8d25: {error}',
    confirmEnable: '\u786e\u5b9a\u542f\u7528 TLS\uff1f\u8fdb\u7a0b\u5c06\u81ea\u52a8\u91cd\u542f\uff0c\u9875\u9762\u4f1a\u77ed\u6682\u4e0d\u53ef\u7528\u3002',
    confirmDisable: '\u786e\u5b9a\u5173\u95ed TLS\uff1f\u8fdb\u7a0b\u5c06\u81ea\u52a8\u91cd\u542f\uff0c\u9875\u9762\u4f1a\u77ed\u6682\u4e0d\u53ef\u7528\u3002',
    restartMessage: 'TLS \u5df2{action}\uff0c\u8fdb\u7a0b\u6b63\u5728\u91cd\u542f\u3002\u8bf7\u7a0d\u540e\u8bbf\u95ee\uff1a{url}',
    restartActionEnable: '\u542f\u7528',
    restartActionDisable: '\u5173\u95ed',
    restartVisit: '\u70b9\u51fb\u8bbf\u95ee\u65b0\u5730\u5740: {url}',
    saveFailed: '\u4fdd\u5b58 TLS \u914d\u7f6e\u5931\u8d25: {error}',
    sans: 'SANs: {value}',
    statusOkBadge: '[\u6b63\u5e38]',
    statusExpiredBadge: '[\u5df2\u8fc7\u671f]',
    statusPendingBadge: '[\u5f85\u751f\u6210]'
  }
};
const tlsx = (key, vars = {}) => (window.hubDict ? window.hubDict('TLS', TLS_I18N, key, vars) : ((TLS_I18N[currentLang] || TLS_I18N.en)[key] || TLS_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
function applyTLSI18n() {
  _s('tlsTitle', 'textContent', tlsx('title'));
  _s('tlsDesc', 'textContent', tlsx('desc'));
  _s('tlsReloadBtn', 'textContent', tlsx('reload'));
  _s('tlsEnabledLabel', 'textContent', tlsx('enable'));
  _s('tlsCertFileLabel', 'textContent', tlsx('certFile'));
  _s('tlsKeyFileLabel', 'textContent', tlsx('keyFile'));
  _s('tlsSaveBtn', 'textContent', tlsx('save'));
  _s('tlsGuideTitle', 'textContent', tlsx('guideTitle'));
  _s('tlsGuideContent', 'innerHTML', tlsx('guideContent'));
  _s('tlsNginxTitle', 'textContent', tlsx('nginxTitle'));
}
async function loadTlsConfig() {
  applyTLSI18n();
  try {
    const data = await api('/api/admin/tls_config');
    document.getElementById('tlsEnabled').checked = !!data.enabled;
    document.getElementById('tlsCertFile').textContent = data.cert_file || '-';
    document.getElementById('tlsKeyFile').textContent = data.key_file || '-';
    const badge = document.getElementById('tlsCertBadge');
    const info = document.getElementById('tlsCertInfo');
    if (data.cert_valid) {
      const expiry = new Date(data.cert_expiry).toLocaleDateString();
      badge.textContent = tlsx('statusOkBadge') + ' ' + tlsx('statusValidUntil', { date: expiry });
      badge.className = 'badge ok';
      info.innerHTML = '<div class="item-meta">' + escapeHtml(tlsx('sans', { value: data.cert_sans || '-' })) + '</div>';
    } else if (data.cert_expiry) {
      badge.textContent = tlsx('statusExpiredBadge') + ' ' + tlsx('statusExpired');
      badge.className = 'badge danger';
      info.innerHTML = '<div class="item-meta" style="color:var(--danger)">' + escapeHtml(tlsx('certExpiredHint')) + '</div>';
    } else {
      badge.textContent = tlsx('statusPendingBadge') + ' ' + tlsx('statusNotGenerated');
      badge.className = 'badge info';
      info.innerHTML = '<div class="item-meta">' + escapeHtml(tlsx('certGenerateHint')) + '</div>';
    }
  } catch (err) {
    const msg = tlsx('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}

const ROUTING_I18N = {
  en: {
    title: 'Work Mode',
    desc: 'Choose whether this hub routes enterprise email domains or accepts public signups.',
    reload: 'Reload',
    workMode: 'Work Mode',
    enterpriseMode: 'Enterprise Routing',
    publicMode: 'Public Signup',
    workModeHintEnterprise: 'Enterprise email domains can be configured only in Enterprise Routing mode.',
    workModeHintPublic: 'Public Signup mode accepts users outside enterprise domains; enterprise email domains are disabled.',
    primaryDomain: 'Primary Corporate Email Domain',
    primaryPlaceholder: 'rapidai.tech',
    domains: 'Corporate Email Domains',
    domainsPlaceholder: 'rapidai.tech, subsidiary.example',
    domainsHint: 'Comma or newline separated. The first domain is treated as the primary route when the primary field is empty.',
    save: 'Save Routing',
    saving: 'Saving...',
    savedButton: 'Saved',
    loadFailed: 'Load work mode failed: {error}',
    saveFailed: 'Save work mode failed: {error}',
    saved: 'Work mode saved.'
  },
  zh: {
    title: '\u5de5\u4f5c\u6a21\u5f0f',
    desc: '\u9009\u62e9\u6b64 Hub \u662f\u627f\u63a5\u4f01\u4e1a\u90ae\u7bb1\u8def\u7531\uff0c\u8fd8\u662f\u5141\u8bb8\u6563\u5ba2\u6ce8\u518c\u3002',
    reload: '\u5237\u65b0',
    workMode: '\u5de5\u4f5c\u6a21\u5f0f',
    enterpriseMode: '\u4f01\u4e1a\u8def\u7531',
    publicMode: '\u6563\u5ba2\u6ce8\u518c',
    workModeHintEnterprise: '\u4ec5\u5728\u4f01\u4e1a\u8def\u7531\u6a21\u5f0f\u4e0b\u53ef\u8bbe\u7f6e\u4f01\u4e1a\u90ae\u4ef6\u57df\u540d\u3002',
    workModeHintPublic: '\u6563\u5ba2\u6ce8\u518c\u6a21\u5f0f\u4f1a\u627f\u63a5\u975e\u4f01\u4e1a\u57df\u540d\u7528\u6237\uff0c\u4f01\u4e1a\u90ae\u4ef6\u57df\u540d\u4e0d\u53ef\u7f16\u8f91\u3002',
    primaryDomain: '\u4e3b\u4f01\u4e1a\u90ae\u7bb1\u57df\u540d',
    primaryPlaceholder: 'rapidai.tech',
    domains: '\u4f01\u4e1a\u90ae\u7bb1\u57df\u540d\u5217\u8868',
    domainsPlaceholder: 'rapidai.tech, subsidiary.example',
    domainsHint: '\u652f\u6301\u9017\u53f7\u6216\u6362\u884c\u5206\u9694\uff0c\u5f53\u4e3b\u57df\u540d\u4e3a\u7a7a\u65f6\u53d6\u5217\u8868\u7684\u7b2c\u4e00\u4e2a\u4f5c\u4e3a\u4e3b\u8def\u7531\u57df\u540d\u3002',
    save: '\u4fdd\u5b58\u8def\u7531\u914d\u7f6e',
    saving: '\u4fdd\u5b58\u4e2d...',
    savedButton: '\u5df2\u4fdd\u5b58',
    loadFailed: '\u52a0\u8f7d\u5de5\u4f5c\u6a21\u5f0f\u5931\u8d25: {error}',
    saveFailed: '\u4fdd\u5b58\u5de5\u4f5c\u6a21\u5f0f\u5931\u8d25: {error}',
    saved: '\u5de5\u4f5c\u6a21\u5f0f\u5df2\u4fdd\u5b58\u3002'
  }
};
const srx = (key, vars = {}) => (window.hubDict ? window.hubDict('ROUTING', ROUTING_I18N, key, vars) : ((ROUTING_I18N[currentLang] || ROUTING_I18N.en)[key] || ROUTING_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const REGISTRATION_AUTH_I18N = {
  en: {
    title: 'Registration Verification',
    desc: 'Choose the verification method used when users register.',
    reload: 'Reload',
    method: 'Verification Method',
    email: 'Email Registration',
    phone: 'Phone Registration',
    mixed: 'Email or Phone',
    emailVerification: 'Require email verification (invitation code required when off)',
    emailVerificationHint: 'Turning this off skips the email code only for registrations with a valid invitation code.',
    emailHint: 'Default mode. Registration continues to use email verification.',
    phoneHint: 'Phone registration uses Aliyun Dypnsapi SMS verification.',
    mixedHint: 'Users can register and sign in with either an email code or an SMS code.',
    smsSettingsTitle: 'SMS verification settings',
    smsSettingsDesc: 'Required for Phone Registration and Email or Phone. Email verification continues to use the mail settings below.',
    accessKeyID: 'Aliyun AccessKey ID',
    accessKeySecret: 'Aliyun AccessKey Secret',
    signName: 'Aliyun SMS SignName',
    ttlMinutes: 'Code TTL (minutes)',
    codeLength: 'Code Length',
    dailySMSLimit: 'Daily SMS limit per phone',
    buyPackage: 'Buy SMS Verification Package',
    save: 'Save Verification Settings',
    saving: 'Saving...',
    saved: 'Registration verification settings saved.',
    loadFailed: 'Load registration verification settings failed: {error}',
    saveFailed: 'Save registration verification settings failed: {error}',
    required: 'Aliyun AccessKey ID, AccessKey Secret, SignName, valid TTL, code length, and daily SMS limit are required whenever phone registration is enabled.'
  },
  zh: {
    title: '\u6ce8\u518c\u9a8c\u8bc1\u65b9\u5f0f',
    desc: '\u9009\u62e9\u7528\u6237\u6ce8\u518c\u65f6\u4f7f\u7528\u7684\u9a8c\u8bc1\u65b9\u5f0f\u3002',
    reload: '\u5237\u65b0',
    method: '\u9a8c\u8bc1\u65b9\u5f0f',
    email: '\u90ae\u7bb1\u6ce8\u518c',
    phone: '\u624b\u673a\u53f7\u6ce8\u518c',
    mixed: '\u90ae\u7bb1\u6216\u624b\u673a\u53f7',
    emailVerification: '\u8981\u6c42\u90ae\u7bb1\u9a8c\u8bc1\uff08\u5173\u95ed\u540e\u6ce8\u518c\u5fc5\u987b\u4f7f\u7528\u9080\u8bf7\u7801\uff09',
    emailVerificationHint: '\u5173\u95ed\u540e\uff0c\u4ec5\u6301\u6709\u6709\u6548\u9080\u8bf7\u7801\u7684\u7528\u6237\u53ef\u8df3\u8fc7\u90ae\u7bb1\u9a8c\u8bc1\u7801\u6ce8\u518c\u3002',
    emailHint: '\u9ed8\u8ba4\u6a21\u5f0f\uff0c\u6ce8\u518c\u7ee7\u7eed\u4f7f\u7528\u90ae\u7bb1\u9a8c\u8bc1\u3002',
    phoneHint: '\u624b\u673a\u53f7\u6ce8\u518c\u4f7f\u7528\u963f\u91cc\u4e91 Dypnsapi \u77ed\u4fe1\u9a8c\u8bc1\u3002',
    mixedHint: '\u7528\u6237\u53ef\u4f7f\u7528\u90ae\u7bb1\u9a8c\u8bc1\u7801\u6216\u77ed\u4fe1\u9a8c\u8bc1\u7801\u6ce8\u518c\u3001\u767b\u5f55\u3002',
    smsSettingsTitle: '\u77ed\u4fe1\u9a8c\u8bc1\u8bbe\u7f6e',
    smsSettingsDesc: '\u9009\u62e9\u300c\u624b\u673a\u53f7\u6ce8\u518c\u300d\u6216\u300c\u90ae\u7bb1\u6216\u624b\u673a\u53f7\u300d\u65f6\u5fc5\u987b\u914d\u7f6e\u3002\u90ae\u7bb1\u9a8c\u8bc1\u7ee7\u7eed\u4f7f\u7528\u4e0b\u65b9\u90ae\u4ef6\u8bbe\u7f6e\u3002',
    accessKeyID: '\u963f\u91cc\u4e91 AccessKey ID',
    accessKeySecret: '\u963f\u91cc\u4e91 AccessKey Secret',
    signName: '\u963f\u91cc\u4e91\u77ed\u4fe1\u7b7e\u540d',
    ttlMinutes: '\u9a8c\u8bc1\u7801\u6709\u6548\u671f\uff08\u5206\u949f\uff09',
    codeLength: '\u9a8c\u8bc1\u7801\u4f4d\u6570',
    dailySMSLimit: '\u540c\u4e00\u624b\u673a\u53f7\u6bcf\u65e5\u6700\u591a\u53d1\u9001\u6b21\u6570',
    buyPackage: '\u77ed\u4fe1\u8ba4\u8bc1\u5305\u8d2d\u4e70',
    save: '\u4fdd\u5b58\u9a8c\u8bc1\u8bbe\u7f6e',
    saving: '\u4fdd\u5b58\u4e2d...',
    saved: '\u6ce8\u518c\u9a8c\u8bc1\u8bbe\u7f6e\u5df2\u4fdd\u5b58\u3002',
    loadFailed: '\u52a0\u8f7d\u6ce8\u518c\u9a8c\u8bc1\u8bbe\u7f6e\u5931\u8d25: {error}',
    saveFailed: '\u4fdd\u5b58\u6ce8\u518c\u9a8c\u8bc1\u8bbe\u7f6e\u5931\u8d25: {error}',
    required: '\u53ea\u8981\u542f\u7528\u624b\u673a\u53f7\u6ce8\u518c\uff0c\u5c31\u9700\u8981\u586b\u5199\u963f\u91cc\u4e91 AccessKey ID\u3001AccessKey Secret\u3001\u77ed\u4fe1\u7b7e\u540d\u3001\u6709\u6548\u5206\u949f\u6570\u3001\u9a8c\u8bc1\u7801\u4f4d\u6570\u548c\u6bcf\u65e5\u53d1\u9001\u4e0a\u9650\u3002'
  }
};
const rax = (key, vars = {}) => (window.hubDict ? window.hubDict('REGISTRATION_AUTH', REGISTRATION_AUTH_I18N, key, vars) : ((REGISTRATION_AUTH_I18N[currentLang] || REGISTRATION_AUTH_I18N.en)[key] || REGISTRATION_AUTH_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const USER_REFERRAL_SYSTEM_I18N = {
  en: {
    title: 'User Invitations', desc: 'Control whether tenant users can share referral links and set OEM installer destinations.', reload: 'Reload',
    enabled: 'Enable user invitations', enabledOn: 'Enabled - eligible users can create and share their own invitation link.', enabledOff: 'Disabled - the invitation entry and all new referral registrations are unavailable.', toggleOn: 'Enabled', toggleOff: 'Disabled',
    downloadsTitle: 'Client download links', downloadsDesc: 'Provide HTTPS installer links for OEM distribution. Leave a value unchanged to keep its current destination.',
    windowsAMD64: 'Windows x64', windowsARM64: 'Windows ARM64', macosAMD64: 'macOS Intel', macosARM64: 'macOS Apple Silicon', linuxAMD64: 'Linux x64', linuxARM64: 'Linux ARM64',
    save: 'Save invitation settings', saving: 'Saving...', saved: 'Invitation system settings saved.', defaults: 'Restore official links', restored: 'Official MaClaw installer links restored. Save to apply them.', loadFailed: 'Load invitation system settings failed: {error}', saveFailed: 'Save invitation system settings failed: {error}', conflict: 'Invitation settings changed by another administrator. The latest values have been reloaded.'
  },
  zh: {
    title: '\u7528\u6237\u9080\u8bf7', desc: '\u63a7\u5236\u5f53\u524d\u79df\u6237\u662f\u5426\u53ef\u4ee5\u5206\u4eab\u9080\u8bf7\u94fe\u63a5\uff0c\u5e76\u914d\u7f6e OEM \u5ba2\u6237\u7aef\u4e0b\u8f7d\u5730\u5740\u3002', reload: '\u5237\u65b0',
    enabled: '\u5f00\u542f\u7528\u6237\u9080\u8bf7', enabledOn: '\u5df2\u5f00\u542f \u2014 \u7b26\u5408\u6761\u4ef6\u7684\u7528\u6237\u53ef\u521b\u5efa\u5e76\u5206\u4eab\u4e2a\u4eba\u9080\u8bf7\u94fe\u63a5\u3002', enabledOff: '\u5df2\u5173\u95ed \u2014 \u4e0d\u663e\u793a\u9080\u8bf7\u5165\u53e3\uff0c\u4e5f\u4e0d\u63a5\u53d7\u65b0\u7684\u9080\u8bf7\u6ce8\u518c\u3002', toggleOn: '\u5df2\u5f00\u542f', toggleOff: '\u5df2\u5173\u95ed',
    downloadsTitle: '\u5ba2\u6237\u7aef\u4e0b\u8f7d\u94fe\u63a5', downloadsDesc: '\u4e3a OEM \u5206\u53d1\u914d\u7f6e HTTPS \u5b89\u88c5\u5668\u5730\u5740\u3002\u672a\u4fee\u6539\u7684\u5730\u5740\u4f1a\u4fdd\u7559\u5f53\u524d\u503c\u3002',
    windowsAMD64: 'Windows x64', windowsARM64: 'Windows ARM64', macosAMD64: 'macOS Intel', macosARM64: 'macOS Apple Silicon', linuxAMD64: 'Linux x64', linuxARM64: 'Linux ARM64',
    save: '\u4fdd\u5b58\u9080\u8bf7\u7cfb\u7edf\u8bbe\u7f6e', saving: '\u4fdd\u5b58\u4e2d...', saved: '\u9080\u8bf7\u7cfb\u7edf\u8bbe\u7f6e\u5df2\u4fdd\u5b58\u3002', defaults: '\u6062\u590d\u5b98\u65b9\u94fe\u63a5', restored: '\u5df2\u6062\u590d\u5b98\u65b9 MaClaw \u5b89\u88c5\u5668\u94fe\u63a5\uff0c\u8bf7\u4fdd\u5b58\u4ee5\u751f\u6548\u3002', loadFailed: '\u52a0\u8f7d\u9080\u8bf7\u7cfb\u7edf\u8bbe\u7f6e\u5931\u8d25\uff1a{error}', saveFailed: '\u4fdd\u5b58\u9080\u8bf7\u7cfb\u7edf\u8bbe\u7f6e\u5931\u8d25\uff1a{error}', conflict: '\u5176\u4ed6\u7ba1\u7406\u5458\u5df2\u66f4\u65b0\u9080\u8bf7\u8bbe\u7f6e\uff0c\u5df2\u91cd\u65b0\u52a0\u8f7d\u6700\u65b0\u503c\u3002'
  }
};
const urx = (key, vars = {}) => (window.hubDict ? window.hubDict('USER_REFERRAL_SYSTEM', USER_REFERRAL_SYSTEM_I18N, key, vars) : ((USER_REFERRAL_SYSTEM_I18N[currentLang] || USER_REFERRAL_SYSTEM_I18N.en)[key] || USER_REFERRAL_SYSTEM_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const USER_REFERRAL_OFFICIAL_DOWNLOADS = {
  windows_amd64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-windows-amd64.exe', windows_arm64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-windows-arm64.exe',
  macos_amd64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-darwin-amd64', macos_arm64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-darwin-arm64',
  linux_amd64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-linux-amd64', linux_arm64: 'https://github.com/RapidAI/MaClaw/releases/latest/download/Ins-maclaw-linux-arm64'
};
let userReferralSystemConfig = null;
let userReferralSystemConfigRequest = 0;
let userReferralSystemSaveBusy = false;
function applyUserReferralSystemI18n() {
  _s('userReferralSystemTitle', 'textContent', urx('title')); _s('userReferralSystemDesc', 'textContent', urx('desc')); _s('userReferralSystemReloadBtn', 'textContent', urx('reload'));
  _s('userReferralSystemEnabledLabel', 'textContent', urx('enabled')); _s('userReferralDownloadsTitle', 'textContent', urx('downloadsTitle')); _s('userReferralDownloadsDesc', 'textContent', urx('downloadsDesc'));
  _s('userReferralDownloadWindowsAMD64Label', 'textContent', urx('windowsAMD64')); _s('userReferralDownloadWindowsARM64Label', 'textContent', urx('windowsARM64'));
  _s('userReferralDownloadMacOSAMD64Label', 'textContent', urx('macosAMD64')); _s('userReferralDownloadMacOSARM64Label', 'textContent', urx('macosARM64'));
  _s('userReferralDownloadLinuxAMD64Label', 'textContent', urx('linuxAMD64')); _s('userReferralDownloadLinuxARM64Label', 'textContent', urx('linuxARM64'));
  _s('userReferralSystemSaveBtn', 'textContent', urx('save')); _s('userReferralSystemDefaultsBtn', 'textContent', urx('defaults'));
  updateUserReferralSystemEnabledState();
}
function updateUserReferralSystemEnabledState() {
  const enabled = !!document.getElementById('userReferralSystemEnabled')?.checked;
  _s('userReferralSystemEnabledHint', 'textContent', urx(enabled ? 'enabledOn' : 'enabledOff'));
  _s('userReferralSystemToggleText', 'textContent', urx(enabled ? 'toggleOn' : 'toggleOff'));
}
function userReferralDownloadValue(key) { return (document.getElementById('userReferralDownload' + key) || {}).value || ''; }
function renderUserReferralSystemConfig(cfg = {}) {
  userReferralSystemConfig = cfg || {};
  const downloads = cfg.downloads || {};
  const mapping = { WindowsAMD64: 'windows_amd64', WindowsARM64: 'windows_arm64', MacOSAMD64: 'macos_amd64', MacOSARM64: 'macos_arm64', LinuxAMD64: 'linux_amd64', LinuxARM64: 'linux_arm64' };
  Object.entries(mapping).forEach(([id, key]) => _s('userReferralDownload' + id, 'value', downloads[key] || USER_REFERRAL_OFFICIAL_DOWNLOADS[key]));
  const enabled = document.getElementById('userReferralSystemEnabled'); if (enabled) enabled.checked = !!cfg.enabled;
  updateUserReferralSystemEnabledState();
}
async function loadUserReferralSystemConfig() {
  if (!canManageRegistrationAuth()) return null;
  const request = ++userReferralSystemConfigRequest;
  applyUserReferralSystemI18n();
  try { const data = await api('/api/admin/user-referrals/config'); if (request !== userReferralSystemConfigRequest || userReferralSystemSaveBusy) return null; renderUserReferralSystemConfig(data || {}); return data || {}; }
  catch (err) { if (request !== userReferralSystemConfigRequest) return null; const msg = urx('loadFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); return null; }
}
function toggleUserReferralSystemEnabled() { updateUserReferralSystemEnabledState(); }
function resetUserReferralDownloadDefaults() {
  const mapping = { WindowsAMD64: 'windows_amd64', WindowsARM64: 'windows_arm64', MacOSAMD64: 'macos_amd64', MacOSARM64: 'macos_arm64', LinuxAMD64: 'linux_amd64', LinuxARM64: 'linux_arm64' };
  Object.entries(mapping).forEach(([id, key]) => _s('userReferralDownload' + id, 'value', USER_REFERRAL_OFFICIAL_DOWNLOADS[key]));
  showToast(urx('restored'), 'info');
}
async function saveUserReferralSystemConfig() {
  if (!canManageRegistrationAuth()) return null;
  if (userReferralSystemSaveBusy) return null;
  const btn = document.getElementById('userReferralSystemSaveBtn'); const previousLabel = btn ? btn.textContent : '';
  const mapping = { WindowsAMD64: 'windows_amd64', WindowsARM64: 'windows_arm64', MacOSAMD64: 'macos_amd64', MacOSARM64: 'macos_arm64', LinuxAMD64: 'linux_amd64', LinuxARM64: 'linux_arm64' };
  const downloads = {}; Object.entries(mapping).forEach(([id, key]) => { downloads[key] = userReferralDownloadValue(id).trim(); });
  const payload = Object.assign({}, userReferralSystemConfig || {}, { enabled: !!document.getElementById('userReferralSystemEnabled')?.checked, downloads }); const headers = {}; if (userReferralSystemConfig && userReferralSystemConfig.version) headers['If-Match'] = userReferralSystemConfig.version;
  userReferralSystemSaveBusy = true; ++userReferralSystemConfigRequest;
  if (btn) { btn.disabled = true; btn.setAttribute('aria-busy', 'true'); btn.textContent = urx('saving'); }
  let reloadLatest = false;
  try { const data = await api('/api/admin/user-referrals/config', { method: 'PUT', headers, body: JSON.stringify(payload) }); renderUserReferralSystemConfig(data || payload); const msg = urx('saved'); setOutput(msg); showToast(msg, 'success'); return data || payload; }
  catch (err) { if (/CONFIG_CONFLICT|changed by another administrator/i.test(String(err && err.message || err || ''))) { const msg = urx('conflict'); setOutput(msg); showToast(msg, 'error'); reloadLatest = true; } else { const msg = urx('saveFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); } return null; }
  finally { userReferralSystemSaveBusy = false; if (btn) { btn.disabled = false; btn.removeAttribute('aria-busy'); btn.textContent = previousLabel || urx('save'); } if (reloadLatest) void loadUserReferralSystemConfig(); }
}
const TENANT_MAIL_SENDER_I18N = {
  en: {
    title: 'Mail Sender Name',
    desc: 'Tenant admins can set the sender display name only. SMTP server, sender email, and test mail remain global admin settings.',
    reload: 'Reload',
    label: 'Sender display name',
    hint: 'Used as this tenant display name when tenant-scoped mail is sent.',
    save: 'Save Sender Name',
    saved: 'Sender name saved.',
    loadFailed: 'Load sender name failed: {error}',
    saveFailed: 'Save sender name failed: {error}'
  },
  zh: {
    title: '\u90ae\u4ef6\u53d1\u4ef6\u4eba\u540d\u79f0',
    desc: '\u79df\u6237\u7ba1\u7406\u5458\u53ea\u80fd\u8bbe\u7f6e\u53d1\u4ef6\u4eba\u5c55\u793a\u540d\u79f0\u3002SMTP \u670d\u52a1\u3001\u53d1\u4ef6\u90ae\u7bb1\u548c\u6d4b\u8bd5\u90ae\u4ef6\u4ecd\u7531\u5168\u5c40\u7ba1\u7406\u5458\u914d\u7f6e\u3002',
    reload: '\u5237\u65b0',
    label: '\u53d1\u4ef6\u4eba\u5c55\u793a\u540d\u79f0',
    hint: '\u7528\u4e8e\u79df\u6237\u8303\u56f4\u90ae\u4ef6\u7684\u53d1\u4ef6\u4eba\u5c55\u793a\u540d\u79f0\u3002',
    save: '\u4fdd\u5b58\u53d1\u4ef6\u4eba\u540d\u79f0',
    saved: '\u53d1\u4ef6\u4eba\u540d\u79f0\u5df2\u4fdd\u5b58\u3002',
    loadFailed: '\u52a0\u8f7d\u53d1\u4ef6\u4eba\u540d\u79f0\u5931\u8d25: {error}',
    saveFailed: '\u4fdd\u5b58\u53d1\u4ef6\u4eba\u540d\u79f0\u5931\u8d25: {error}'
  }
};
const tmsx = (key, vars = {}) => (window.hubDict ? window.hubDict('TENANT_MAIL_SENDER', TENANT_MAIL_SENDER_I18N, key, vars) : ((TENANT_MAIL_SENDER_I18N[currentLang] || TENANT_MAIL_SENDER_I18N.en)[key] || TENANT_MAIL_SENDER_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const TENANT_MAIL_SENDER_MAX_RUNES = 80;
const TENANT_MIGRATION_SETTINGS_I18N = {
  en: {
    title: 'Migration Package Limit',
    desc: 'Limit the compressed user migration package stored temporarily on this tenant hub.',
    reload: 'Reload',
    label: 'Max compressed size (MB)',
    hint: 'Allowed range: 100 MB to 1024 MB. New maclaw exports that exceed this tenant limit are rejected.',
    save: 'Save Limit',
    saving: 'Saving...',
    saved: 'Migration package limit saved.',
    loadFailed: 'Load migration package limit failed: {error}',
    saveFailed: 'Save migration package limit failed: {error}',
    invalid: 'Please enter a value from 100 to 1024 MB.'
  },
  zh: {
    title: '\u8fc1\u79fb\u5305\u5927\u5c0f\u4e0a\u9650',
    desc: '\u9650\u5236\u6b64\u79df\u6237 Hub \u4e0a\u4e34\u65f6\u4fdd\u5b58\u7684\u7528\u6237\u8fc1\u79fb\u538b\u7f29\u5305\u5927\u5c0f\u3002',
    reload: '\u5237\u65b0',
    label: '\u538b\u7f29\u540e\u6700\u5927\u5927\u5c0f\uff08MB\uff09',
    hint: '\u53ef\u8bbe\u7f6e\u8303\u56f4\uff1a100 MB \u5230 1024 MB\u3002\u65b0\u7684 maclaw \u8fc1\u51fa\u5305\u8d85\u8fc7\u6b64\u79df\u6237\u4e0a\u9650\u65f6\u4f1a\u88ab\u62d2\u7edd\u3002',
    save: '\u4fdd\u5b58\u4e0a\u9650',
    saving: '\u4fdd\u5b58\u4e2d...',
    saved: '\u8fc1\u79fb\u5305\u5927\u5c0f\u4e0a\u9650\u5df2\u4fdd\u5b58\u3002',
    loadFailed: '\u52a0\u8f7d\u8fc1\u79fb\u5305\u4e0a\u9650\u5931\u8d25\uff1a{error}',
    saveFailed: '\u4fdd\u5b58\u8fc1\u79fb\u5305\u4e0a\u9650\u5931\u8d25\uff1a{error}',
    invalid: '\u8bf7\u8f93\u5165 100 \u5230 1024 MB \u4e4b\u95f4\u7684\u6574\u6570\u3002'
  }
};
const tmgx = (key, vars = {}) => (window.hubDict ? window.hubDict('TENANT_MIGRATION_SETTINGS', TENANT_MIGRATION_SETTINGS_I18N, key, vars) : ((TENANT_MIGRATION_SETTINGS_I18N[currentLang] || TENANT_MIGRATION_SETTINGS_I18N.en)[key] || TENANT_MIGRATION_SETTINGS_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const TENANT_DIGITAL_ASSETS_SETTINGS_I18N = {
  en: {
    title: 'Digital Assets',
    desc: 'Enable enterprise knowledge libraries for this tenant. Default is off; turn on to use the Digital Assets admin tab and client one-way sync.',
    reload: 'Reload',
    enabledLabel: 'Enable Digital Assets',
    enabledHintOn: 'Enabled - manage libraries under Digital Assets.',
    enabledHintOff: 'Disabled - library APIs return feature disabled.',
    syncLabel: 'Client sync',
    syncHintOn: 'Clients may pull libraries they are allowed to access.',
    syncHintOff: 'Sync paused - local caches stay readable; no new pulls.',
    loadFailed: 'Load digital assets settings failed: {error}',
    saveFailed: 'Save digital assets settings failed: {error}',
    enabledSaved: 'Digital Assets enabled.',
    disabledSaved: 'Digital Assets disabled.',
    syncOnSaved: 'Client sync enabled.',
    syncOffSaved: 'Client sync disabled.'
  },
  zh: {
    title: '\u6570\u5b57\u8d44\u4ea7',
    desc: '\u4e3a\u5f53\u524d\u79df\u6237\u5f00\u542f\u4f01\u4e1a\u77e5\u8bc6\u5e93\u3002\u9ed8\u8ba4\u5173\u95ed\uff1b\u5f00\u542f\u540e\u53ef\u5728\u300c\u6570\u5b57\u8d44\u4ea7\u300d\u7ba1\u7406\u5e93\u5e76\u5411\u5ba2\u6237\u7aef\u5355\u5411\u540c\u6b65\u3002',
    reload: '\u5237\u65b0',
    enabledLabel: '\u542f\u7528\u6570\u5b57\u8d44\u4ea7',
    enabledHintOn: '\u5df2\u542f\u7528 \u2014 \u53ef\u5728\u300c\u6570\u5b57\u8d44\u4ea7\u300d\u7ba1\u7406\u5e93\u3002',
    enabledHintOff: '\u5df2\u5173\u95ed \u2014 \u5e93\u76f8\u5173 API \u4f1a\u8fd4\u56de\u529f\u80fd\u672a\u5f00\u542f\u3002',
    syncLabel: '\u5ba2\u6237\u7aef\u540c\u6b65',
    syncHintOn: '\u5ba2\u6237\u7aef\u53ef\u62c9\u53d6\u5176\u6709\u6743\u8bbf\u95ee\u7684\u5e93\u3002',
    syncHintOff: '\u540c\u6b65\u5df2\u6682\u505c \u2014 \u672c\u5730\u7f13\u5b58\u4ecd\u53ef\u53ea\u8bfb\u6d4f\u89c8\uff0c\u4e0d\u518d\u62c9\u53d6\u66f4\u65b0\u3002',
    loadFailed: '\u52a0\u8f7d\u6570\u5b57\u8d44\u4ea7\u8bbe\u7f6e\u5931\u8d25: {error}',
    saveFailed: '\u4fdd\u5b58\u6570\u5b57\u8d44\u4ea7\u8bbe\u7f6e\u5931\u8d25: {error}',
    enabledSaved: '\u5df2\u542f\u7528\u6570\u5b57\u8d44\u4ea7\u3002',
    disabledSaved: '\u5df2\u5173\u95ed\u6570\u5b57\u8d44\u4ea7\u3002',
    syncOnSaved: '\u5df2\u542f\u7528\u5ba2\u6237\u7aef\u540c\u6b65\u3002',
    syncOffSaved: '\u5df2\u5173\u95ed\u5ba2\u6237\u7aef\u540c\u6b65\u3002'
  }
};
const tdax = (key, vars = {}) => (window.hubDict ? window.hubDict('TENANT_DIGITAL_ASSETS_SETTINGS', TENANT_DIGITAL_ASSETS_SETTINGS_I18N, key, vars) : ((TENANT_DIGITAL_ASSETS_SETTINGS_I18N[currentLang] || TENANT_DIGITAL_ASSETS_SETTINGS_I18N.en)[key] || TENANT_DIGITAL_ASSETS_SETTINGS_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const TENANT_CHECKIN_SETTINGS_I18N = {
  en: {
    title: 'Daily Check-in',
    desc: 'Reward users with credits for signing in to the MaClaw desktop app once per day.',
    reload: 'Reload',
    enabledLabel: 'Enable check-in',
    enabledHintOn: 'Enabled - users see the check-in button in the MaClaw sidebar.',
    enabledHintOff: 'Disabled - the check-in button stays hidden.',
    creditsLabel: 'Credits per check-in',
    durationLabel: 'Credit validity (days)',
    hint: 'Each user can check in once per local day. Awarded credits expire after the validity period. Default is 30 days (1 month). Credits: 1 to 1000000. Validity: 1 to 3650 days.',
    save: 'Save',
    saving: 'Saving...',
    saved: 'Check-in settings saved.',
    loadFailed: 'Load check-in settings failed: {error}',
    saveFailed: 'Save check-in settings failed: {error}',
    invalid: 'Credits must be an integer from 1 to 1000000.',
    invalidDuration: 'Validity must be an integer from 1 to 3650 days.',
    viewBtn: 'View check-ins',
    recordsTitle: 'Check-in records',
    periodDay: 'Day',
    periodWeek: 'Week',
    periodMonth: 'Month',
    statsUsers: 'Check-in users: {n}',
    statsCredits: 'Total credits: {n}',
    recordsEmpty: 'No check-in records in this period.',
    prevPage: 'Previous',
    nextPage: 'Next',
    pageInfo: 'Page {page} of {pages} ({total})',
    recordsLoadFailed: 'Load check-in records failed: {error}'
  },
  zh: {
    title: '\u7b7e\u5230',
    desc: '\u7528\u6237\u6bcf\u65e5\u5728 MaClaw \u684c\u9762\u7aef\u7b7e\u5230\u5373\u53ef\u83b7\u5f97\u79ef\u5206\u5956\u52b1\u3002',
    reload: '\u5237\u65b0',
    enabledLabel: '\u542f\u7528\u7b7e\u5230',
    enabledHintOn: '\u5df2\u542f\u7528 \u2014 \u7528\u6237\u53ef\u5728 MaClaw \u4fa7\u8fb9\u680f\u770b\u5230\u7b7e\u5230\u6309\u94ae\u3002',
    enabledHintOff: '\u5df2\u5173\u95ed \u2014 \u4fa7\u8fb9\u680f\u4e0d\u663e\u793a\u7b7e\u5230\u6309\u94ae\u3002',
    creditsLabel: '\u6bcf\u6b21\u7b7e\u5230\u5956\u52b1\u79ef\u5206',
    durationLabel: '\u79ef\u5206\u6709\u6548\u671f\uff08\u5929\uff09',
    hint: '\u6bcf\u4e2a\u7528\u6237\u6bcf\u4e2a\u81ea\u7136\u65e5\u53ef\u7b7e\u5230\u4e00\u6b21\u3002\u7b7e\u5230\u79ef\u5206\u6309\u6709\u6548\u671f\u5931\u6548\uff0c\u9ed8\u8ba4 30 \u5929\uff081 \u4e2a\u6708\uff09\u3002\u79ef\u5206 1 \u5230 1000000\uff0c\u6709\u6548\u671f 1 \u5230 3650 \u5929\u3002',
    save: '\u4fdd\u5b58',
    saving: '\u4fdd\u5b58\u4e2d...',
    saved: '\u7b7e\u5230\u8bbe\u7f6e\u5df2\u4fdd\u5b58\u3002',
    loadFailed: '\u52a0\u8f7d\u7b7e\u5230\u8bbe\u7f6e\u5931\u8d25\uff1a{error}',
    saveFailed: '\u4fdd\u5b58\u7b7e\u5230\u8bbe\u7f6e\u5931\u8d25\uff1a{error}',
    invalid: '\u79ef\u5206\u6570\u91cf\u5fc5\u987b\u662f 1 \u5230 1000000 \u4e4b\u95f4\u7684\u6574\u6570\u3002',
    invalidDuration: '\u6709\u6548\u671f\u5fc5\u987b\u662f 1 \u5230 3650 \u5929\u4e4b\u95f4\u7684\u6574\u6570\u3002',
    viewBtn: '\u67e5\u770b\u7b7e\u5230',
    recordsTitle: '\u7b7e\u5230\u8bb0\u5f55',
    periodDay: '\u65e5',
    periodWeek: '\u5468',
    periodMonth: '\u6708',
    statsUsers: '\u7b7e\u5230\u7528\u6237\u6570\uff1a{n}',
    statsCredits: '\u603b\u79ef\u5206\uff1a{n}',
    recordsEmpty: '\u8be5\u5468\u671f\u5185\u6682\u65e0\u7b7e\u5230\u8bb0\u5f55\u3002',
    prevPage: '\u4e0a\u4e00\u9875',
    nextPage: '\u4e0b\u4e00\u9875',
    pageInfo: '\u7b2c {page} / {pages} \u9875\uff08\u5171 {total} \u6761\uff09',
    recordsLoadFailed: '\u52a0\u8f7d\u7b7e\u5230\u8bb0\u5f55\u5931\u8d25\uff1a{error}'
  }
};
const tcix = (key, vars = {}) => (window.hubDict ? window.hubDict('TENANT_CHECKIN_SETTINGS', TENANT_CHECKIN_SETTINGS_I18N, key, vars) : ((TENANT_CHECKIN_SETTINGS_I18N[currentLang] || TENANT_CHECKIN_SETTINGS_I18N.en)[key] || TENANT_CHECKIN_SETTINGS_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const TENANT_SYSTEM_LLM_DEFAULTS_I18N = {
  en: {
    title: 'System Free LLM (system-free)',
    desc: 'Reserved free service group for all server-side Hub/MaClawSrv agents. Cannot be deleted; no recharge required. Change providers in Model Services.',
    reload: 'Reload',
    noUsableGroups: 'system-free exists but has no usable provider route. Open Model Services to attach MaClaw Official or a local provider.',
    hint: 'Pinned as the system default. Used by workflow draft, IM system LLM, config agents, and MaClawSrv agents.',
    notReadyDetail: 'system-free is not ready: {id}',
    config: 'Configure system-free',
    configFailed: 'Open system-free config failed: {error}',
    loadFailed: 'Load system-free status failed: {error}',
    test: 'Test system-free',
    testing: 'Testing...',
    testOk: 'system-free is available ({ms} ms, provider={provider})',
    testFail: 'system-free test failed: {error}',
    ready: 'Ready',
    notReady: 'Not ready',
    providers: 'Providers: {ids}'
  },
  zh: {
    title: '\u7cfb\u7edf\u514d\u8d39 LLM\uff08system-free\uff09',
    desc: '\u4f9b Hub / MaClawSrv \u6240\u6709\u670d\u52a1\u7aef Agent \u4f7f\u7528\u7684\u4fdd\u7559\u514d\u8d39\u670d\u52a1\u7ec4\u3002\u4e0d\u53ef\u5220\u9664\u3001\u4e0d\u9700\u5145\u503c\uff1b\u53ef\u5728\u300c\u6a21\u578b\u670d\u52a1\u300d\u4e2d\u4fee\u6539\u670d\u52a1\u5546\u3002',
    reload: '\u5237\u65b0',
    noUsableGroups: 'system-free \u5df2\u5b58\u5728\u4f46\u6ca1\u6709\u53ef\u7528\u670d\u52a1\u5546\u8def\u7531\u3002\u8bf7\u5728\u6a21\u578b\u670d\u52a1\u4e2d\u7ed1\u5b9a MaClaw \u5b98\u65b9\u6216\u672c\u5730\u670d\u52a1\u5546\u3002',
    hint: '\u56fa\u5b9a\u4e3a\u7cfb\u7edf\u9ed8\u8ba4\u3002\u7528\u4e8e\u5de5\u4f5c\u6d41\u8349\u7a3f\u3001IM \u7cfb\u7edf LLM\u3001\u914d\u7f6e\u52a9\u624b\u4e0e MaClawSrv Agent\u3002',
    notReadyDetail: 'system-free \u672a\u5c31\u7eea\uff1a{id}',
    config: '\u914d\u7f6e system-free',
    configFailed: '\u6253\u5f00 system-free \u914d\u7f6e\u5931\u8d25: {error}',
    loadFailed: '\u52a0\u8f7d system-free \u72b6\u6001\u5931\u8d25: {error}',
    test: '\u6d4b\u8bd5 system-free',
    testing: '\u6d4b\u8bd5\u4e2d...',
    testOk: 'system-free \u53ef\u7528\uff08{ms} ms\uff0c\u670d\u52a1\u5546={provider}\uff09',
    testFail: 'system-free \u6d4b\u8bd5\u5931\u8d25: {error}',
    ready: '\u5df2\u5c31\u7eea',
    notReady: '\u672a\u5c31\u7eea',
    providers: '\u670d\u52a1\u5546: {ids}'
  }
};
const tslx = (key, vars = {}) => (window.hubDict ? window.hubDict('TENANT_SYSTEM_LLM_DEFAULTS', TENANT_SYSTEM_LLM_DEFAULTS_I18N, key, vars) : ((TENANT_SYSTEM_LLM_DEFAULTS_I18N[currentLang] || TENANT_SYSTEM_LLM_DEFAULTS_I18N.en)[key] || TENANT_SYSTEM_LLM_DEFAULTS_I18N.en[key] || key).replace(/\{(\w+)\}/g, (_, name) => vars[name] ?? ''));
const TENANT_MIGRATION_MIN_MB = 100;
const TENANT_MIGRATION_MAX_MB = 1024;
// Declared early: applyTenantSystemLLMDefaultsI18n() runs at script load and renders status from this cache.
let tenantSystemFreeStatusCache = null;
let tenantSystemFreeStatusInflight = null;
let tenantSystemFreeTestInflight = false;
function normalizeTenantMailSenderName(value) {
  return Array.from(String(value || '').trim()).slice(0, TENANT_MAIL_SENDER_MAX_RUNES).join('');
}
function applyTenantMailSenderI18n() {
  _s('tenantMailSenderTitle', 'textContent', tmsx('title'));
  _s('tenantMailSenderDesc', 'textContent', tmsx('desc'));
  _s('tenantMailSenderReloadBtn', 'textContent', tmsx('reload'));
  _s('tenantMailFromNameLabel', 'textContent', tmsx('label'));
  _s('tenantMailSenderHint', 'textContent', tmsx('hint'));
  _s('tenantMailSenderSaveBtn', 'textContent', tmsx('save'));
}
function applyTenantMigrationSettingsI18n() {
  _s('tenantMigrationSettingsTitle', 'textContent', tmgx('title'));
  _s('tenantMigrationSettingsDesc', 'textContent', tmgx('desc'));
  _s('tenantMigrationSettingsReloadBtn', 'textContent', tmgx('reload'));
  _s('tenantMigrationMaxMBLabel', 'textContent', tmgx('label'));
  _s('tenantMigrationSettingsHint', 'textContent', tmgx('hint'));
  _s('tenantMigrationSettingsSaveBtn', 'textContent', tmgx('save'));
}
function applyTenantDigitalAssetsSettingsI18n() {
  _s('tenantDigitalAssetsSettingsTitle', 'textContent', tdax('title'));
  _s('tenantDigitalAssetsSettingsDesc', 'textContent', tdax('desc'));
  _s('tenantDigitalAssetsSettingsReloadBtn', 'textContent', tdax('reload'));
  _s('tenantDigitalAssetsEnabledLabel', 'textContent', tdax('enabledLabel'));
  _s('tenantDigitalAssetsSyncLabel', 'textContent', tdax('syncLabel'));
  const enabledToggle = document.getElementById('tenantDigitalAssetsEnabledToggle');
  const syncToggle = document.getElementById('tenantDigitalAssetsSyncToggle');
  _s('tenantDigitalAssetsEnabledHint', 'textContent', enabledToggle && enabledToggle.checked ? tdax('enabledHintOn') : tdax('enabledHintOff'));
  _s('tenantDigitalAssetsSyncHint', 'textContent', syncToggle && syncToggle.checked ? tdax('syncHintOn') : tdax('syncHintOff'));
}
function applyTenantSystemLLMDefaultsI18n() {
  _s('tenantSystemLLMDefaultsTitle', 'textContent', tslx('title'));
  _s('tenantSystemLLMDefaultsDesc', 'textContent', tslx('desc'));
  _s('tenantSystemLLMDefaultsReloadBtn', 'textContent', tslx('reload'));
  _s('tenantSystemLLMDefaultsSaveBtn', 'textContent', tslx('config'));
  _s('tenantSystemFreeTestBtn', 'textContent', tslx('test'));
  renderTenantSystemFreeStatus();
}
function tenantMigrationBytesToMB(value) {
  const n = Number(value || 0);
  if (!Number.isFinite(n) || n <= 0) return TENANT_MIGRATION_MIN_MB;
  return Math.round(n / (1024 * 1024));
}
function normalizeTenantMigrationMB(value) {
  const n = Number(value);
  if (!Number.isFinite(n)) return 0;
  return Math.round(n);
}
function normalizeSystemRoutingDomains(value) {
  return String(value || '')
    .split(/[\n,]/)
    .map(item => item.trim())
    .filter(Boolean);
}
function formatSystemRoutingDomains(value) {
  return normalizeSystemRoutingDomains(value).join('\n');
}
function applySystemRoutingI18n() {
  _s('systemRoutingTitle', 'textContent', srx('title'));
  _s('systemRoutingDesc', 'textContent', srx('desc'));
  _s('systemRoutingReloadBtn', 'textContent', srx('reload'));
  _s('systemWorkModeLabel', 'textContent', srx('workMode'));
  _s('systemWorkModeEnterprise', 'textContent', srx('enterpriseMode'));
  _s('systemWorkModePublic', 'textContent', srx('publicMode'));
  _s('systemCorporateEmailDomainLabel', 'textContent', srx('primaryDomain'));
  _s('systemCorporateEmailDomainsLabel', 'textContent', srx('domains'));
  _s('systemCorporateEmailDomainsHint', 'textContent', srx('domainsHint'));
  _s('systemRoutingSaveBtn', 'textContent', srx('save'));
  _s('systemCorporateEmailDomain', 'placeholder', srx('primaryPlaceholder'));
  _s('systemCorporateEmailDomains', 'placeholder', srx('domainsPlaceholder'));
  updateSystemRoutingModeState();
}
function applyRegistrationAuthI18n() {
  _s('registrationAuthTitle', 'textContent', rax('title'));
  _s('registrationAuthDesc', 'textContent', rax('desc'));
  _s('registrationAuthReloadBtn', 'textContent', rax('reload'));
  _s('registrationAuthMethodLabel', 'textContent', rax('method'));
  _s('registrationAuthMethodEmail', 'textContent', rax('email'));
  _s('registrationAuthMethodPhone', 'textContent', rax('phone'));
  _s('registrationAuthMethodMixed', 'textContent', rax('mixed'));
  _s('registrationAuthEmailVerificationLabel', 'textContent', rax('emailVerification'));
  _s('registrationAuthEmailVerificationHint', 'textContent', rax('emailVerificationHint'));
  _s('registrationAuthSMSSettingsTitle', 'textContent', rax('smsSettingsTitle'));
  _s('registrationAuthSMSSettingsDesc', 'textContent', rax('smsSettingsDesc'));
  _s('registrationAuthAliyunAccessKeyIDLabel', 'textContent', rax('accessKeyID'));
  _s('registrationAuthAliyunAccessKeySecretLabel', 'textContent', rax('accessKeySecret'));
  _s('registrationAuthAliyunSignNameLabel', 'textContent', rax('signName'));
  _s('registrationAuthCodeTTLMinutesLabel', 'textContent', rax('ttlMinutes'));
  _s('registrationAuthCodeLengthLabel', 'textContent', rax('codeLength'));
  _s('registrationAuthDailySMSLimitLabel', 'textContent', rax('dailySMSLimit'));
  _s('registrationAuthBuyLink', 'textContent', rax('buyPackage'));
  _s('registrationAuthSaveBtn', 'textContent', rax('save'));
  updateRegistrationAuthModeState();
}
function registrationAuthUsesPhone() {
  const el = document.getElementById('registrationAuthMethod');
  return el && (el.value === 'phone' || el.value === 'mixed');
}
function canManageRegistrationAuth() {
  const profile = typeof window !== 'undefined' && typeof window.adminProfile === 'function' ? window.adminProfile() : null;
  return !!profile && String(profile.scope || '').toLowerCase() === 'tenant';
}
function clearTenantSystemFreeState() {
  tenantSystemFreeStatusCache = null;
  if (typeof window !== 'undefined') delete window.tenantSystemFreeStatusCache;
}
function canManageTenantDigitalAssets() {
  const profile = typeof window !== 'undefined' && typeof window.adminProfile === 'function' ? window.adminProfile() : null;
  return !!profile && String(profile.scope || '').toLowerCase() === 'tenant';
}
function canManageTenantCheckin() {
  const profile = typeof window !== 'undefined' && typeof window.adminProfile === 'function' ? window.adminProfile() : null;
  return !!profile && String(profile.scope || '').toLowerCase() === 'tenant';
}
function applyTenantCheckinSettingsI18n() {
  _s('tenantCheckinSettingsTitle', 'textContent', tcix('title'));
  _s('tenantCheckinSettingsDesc', 'textContent', tcix('desc'));
  _s('tenantCheckinSettingsReloadBtn', 'textContent', tcix('reload'));
  _s('tenantCheckinEnabledLabel', 'textContent', tcix('enabledLabel'));
  _s('tenantCheckinCreditsLabel', 'textContent', tcix('creditsLabel'));
  _s('tenantCheckinDurationDaysLabel', 'textContent', tcix('durationLabel'));
  _s('tenantCheckinSettingsHint', 'textContent', tcix('hint'));
  _s('tenantCheckinSettingsSaveBtn', 'textContent', tcix('save'));
  updateTenantCheckinEnabledHint();
}
function updateTenantCheckinEnabledHint() {
  const enabledToggle = document.getElementById('tenantCheckinEnabledToggle');
  _s('tenantCheckinEnabledHint', 'textContent', enabledToggle && enabledToggle.checked ? tcix('enabledHintOn') : tcix('enabledHintOff'));
}
async function loadTenantCheckinSettings() {
  if (!canManageTenantCheckin()) return null;
  applyTenantCheckinSettingsI18n();
  try {
    const data = await api('/api/admin/settings/checkin');
    const enabledToggle = document.getElementById('tenantCheckinEnabledToggle');
    const creditsInput = document.getElementById('tenantCheckinCredits');
    const durationInput = document.getElementById('tenantCheckinDurationDays');
    if (enabledToggle) enabledToggle.checked = !!(data && data.enabled);
    if (creditsInput) {
      // Render the stored value verbatim: a falsy 0 must not fall back to 10.
      const credits = Number(data && data.credits);
      creditsInput.value = String(Number.isFinite(credits) ? credits : 10);
    }
    if (durationInput) {
      const days = Number(data && data.duration_days);
      durationInput.value = String(Number.isFinite(days) && days > 0 ? Math.trunc(days) : 30);
    }
    updateTenantCheckinEnabledHint();
    return data || {};
  } catch (err) {
    const msg = tcix('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function saveTenantCheckinSettings() {
  if (!canManageTenantCheckin()) return null;
  const enabled = !!(document.getElementById('tenantCheckinEnabledToggle') && document.getElementById('tenantCheckinEnabledToggle').checked);
  const credits = Math.trunc(Number((document.getElementById('tenantCheckinCredits') && document.getElementById('tenantCheckinCredits').value || '0').trim()));
  const durationText = String((document.getElementById('tenantCheckinDurationDays') && document.getElementById('tenantCheckinDurationDays').value) || '').trim();
  const durationDays = /^\d+$/.test(durationText) ? Number(durationText) : NaN;
  if (!Number.isFinite(credits) || credits < 1 || credits > 1000000) {
    const msg = tcix('invalid');
    setOutput(msg);
    showToast(msg, 'error');
    return;
  }
  if (!Number.isInteger(durationDays) || durationDays < 1 || durationDays > 3650) {
    const msg = tcix('invalidDuration');
    setOutput(msg);
    showToast(msg, 'error');
    return;
  }
  const btn = document.getElementById('tenantCheckinSettingsSaveBtn');
  const previousLabel = btn ? btn.textContent : '';
  if (btn) { btn.disabled = true; btn.textContent = tcix('saving'); }
  try {
    const data = await api('/api/admin/settings/checkin', { method: 'PUT', body: JSON.stringify({ enabled: enabled, credits: credits, duration_days: durationDays }) });
    const durationInput = document.getElementById('tenantCheckinDurationDays');
    if (durationInput && data && Number.isFinite(Number(data.duration_days)) && Number(data.duration_days) > 0) {
      durationInput.value = String(Math.trunc(Number(data.duration_days)));
    }
    updateTenantCheckinEnabledHint();
    const msg = tcix('saved');
    setOutput(msg);
    showToast(msg, 'success');
    return data || {};
  } catch (err) {
    const msg = tcix('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = previousLabel || tcix('save'); }
  }
}

// ── Check-in records viewer (查看签到) ──
// 5 cards per row, 50 records per page, day/week/month stats.
const CHECKIN_RECORDS_PAGE_SIZE = 50;
let checkinRecordsState = { period: 'day', page: 1, total: 0, pages: 1, loading: false };
function applyTenantCheckinRecordsI18n() {
  _s('tenantCheckinViewBtn', 'textContent', tcix('viewBtn'));
  _s('checkinRecordsTitle', 'textContent', tcix('recordsTitle'));
  _s('checkinPeriodDay', 'textContent', tcix('periodDay'));
  _s('checkinPeriodWeek', 'textContent', tcix('periodWeek'));
  _s('checkinPeriodMonth', 'textContent', tcix('periodMonth'));
  _s('checkinRecordsPrevBtn', 'textContent', tcix('prevPage'));
  _s('checkinRecordsNextBtn', 'textContent', tcix('nextPage'));
}
function openCheckinRecordsModal() {
  if (!canManageTenantCheckin()) return;
  applyTenantCheckinRecordsI18n();
  const overlay = document.getElementById('checkinRecordsModalOverlay');
  if (overlay) overlay.classList.add('show');
  showCheckinRecords('day');
}
function closeCheckinRecordsModal() {
  const overlay = document.getElementById('checkinRecordsModalOverlay');
  if (overlay) overlay.classList.remove('show');
}
function showCheckinRecords(period) {
  if (period !== 'day' && period !== 'week' && period !== 'month') period = 'day';
  checkinRecordsState = { period: period, page: 1, total: 0, pages: 1, loading: checkinRecordsState.loading };
  ['day', 'week', 'month'].forEach(function(name) {
    const btn = document.getElementById('checkinPeriod' + name.charAt(0).toUpperCase() + name.slice(1));
    if (btn) btn.classList.toggle('active', name === period);
  });
  void loadCheckinRecords();
}
function changeCheckinRecordsPage(delta) {
  const next = checkinRecordsState.page + delta;
  if (next < 1 || next > checkinRecordsState.pages || checkinRecordsState.loading) return;
  checkinRecordsState.page = next;
  void loadCheckinRecords();
}
async function loadCheckinRecords() {
  if (!canManageTenantCheckin()) return;
  const state = checkinRecordsState;
  const grid = document.getElementById('checkinRecordsGrid');
  const meta = document.getElementById('checkinRecordsPagerMeta');
  try {
    state.loading = true;
    const data = await api('/api/admin/checkin/records?period=' + encodeURIComponent(state.period) + '&page=' + state.page);
    if (checkinRecordsState !== state) return;
    state.total = Number(data && data.total) || 0;
    state.pages = Math.max(1, Math.ceil(state.total / (Number(data && data.page_size) || CHECKIN_RECORDS_PAGE_SIZE)));
    state.page = Number(data && data.page) || state.page;
    const stats = (data && data.stats) || {};
    _s('checkinStatsUsers', 'textContent', tcix('statsUsers', { n: Number(stats.users) || 0 }));
    _s('checkinStatsCredits', 'textContent', tcix('statsCredits', { n: stats.credits }));
    if (meta) meta.textContent = tcix('pageInfo', { page: state.page, pages: state.pages, total: state.total });
    const prevBtn = document.getElementById('checkinRecordsPrevBtn');
    const nextBtn = document.getElementById('checkinRecordsNextBtn');
    if (prevBtn) prevBtn.disabled = state.page <= 1;
    if (nextBtn) nextBtn.disabled = state.page >= state.pages;
    if (grid) {
      const records = Array.isArray(data && data.records) ? data.records : [];
      // Cards are built via DOM APIs so record fields are never interpolated
      // into HTML (identity fields come from user-controlled enrollment data).
      grid.textContent = '';
      if (!records.length) {
        const empty = document.createElement('div');
        empty.className = 'checkin-records-empty';
        empty.textContent = tcix('recordsEmpty');
        grid.appendChild(empty);
      } else {
        records.forEach(function(record) {
          const card = document.createElement('div');
          card.className = 'checkin-records-card';
          const name = document.createElement('strong');
          name.textContent = String(record.email || record.user_id || '-');
          name.title = name.textContent;
          const time = document.createElement('time');
          time.textContent = record.at ? new Date(record.at).toLocaleString() : '';
          const credits = document.createElement('span');
          credits.className = 'checkin-credits';
          credits.textContent = '+' + (Math.round((Number(record.credits) || 0) * 100) / 100);
          card.appendChild(name);
          card.appendChild(time);
          card.appendChild(credits);
          grid.appendChild(card);
        });
      }
    }
  } catch (err) {
    const msg = tcix('recordsLoadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  } finally {
    state.loading = false;
  }
}
function updateRegistrationAuthModeState() {
  const phoneEnabled = registrationAuthUsesPhone();
  const method = document.getElementById('registrationAuthMethod')?.value;
  const section = document.getElementById('registrationAuthAliyunSection');
  const buy = document.getElementById('registrationAuthBuyWrap');
  const emailVerification = document.getElementById('registrationAuthEmailVerificationWrap');
  if (section) section.classList.toggle('hidden', !phoneEnabled);
  if (buy) buy.classList.toggle('hidden', !phoneEnabled);
  if (emailVerification) emailVerification.classList.toggle('hidden', method === 'phone');
  _s('registrationAuthHint', 'textContent', rax(method === 'mixed' ? 'mixedHint' : phoneEnabled ? 'phoneHint' : 'emailHint'));
}
function renderRegistrationAuthConfig(cfg = {}) {
  const savedMethod = String(cfg.method || 'email').toLowerCase();
  const method = savedMethod === 'phone' || savedMethod === 'mixed' ? savedMethod : 'email';
  const methodEl = document.getElementById('registrationAuthMethod');
  if (methodEl) methodEl.value = method;
  _s('registrationAuthEmailVerificationDisabled', 'checked', !cfg.email_verification_disabled);
  _s('registrationAuthAliyunAccessKeyID', 'value', cfg.aliyun_access_key_id || '');
  _s('registrationAuthAliyunAccessKeySecret', 'value', cfg.aliyun_access_key_secret || '');
  _s('registrationAuthAliyunSignName', 'value', cfg.aliyun_sign_name || '\u901f\u901a\u4e92\u8054\u9a8c\u8bc1\u5e73\u53f0');
  _s('registrationAuthCodeTTLMinutes', 'value', String(cfg.code_ttl_minutes || 5));
  _s('registrationAuthCodeLength', 'value', String(cfg.code_length || 6));
  _s('registrationAuthDailySMSLimit', 'value', String(cfg.daily_sms_limit || 3));
  const link = document.getElementById('registrationAuthBuyLink');
  if (link) link.href = cfg.aliyun_sms_buy_url || 'https://common-buy.aliyun.com/?commodityCode=dypns_smsverify_public_cn#buy';
  updateRegistrationAuthModeState();
}
async function loadRegistrationAuthConfig() {
  // The card is tenant-only, but keep this guard for inline handlers and
  // console calls made after a scope switch.
  if (!canManageRegistrationAuth()) return null;
  applyRegistrationAuthI18n();
  try {
    const data = await api('/api/admin/settings/registration-auth');
    renderRegistrationAuthConfig(data || {});
    return data || {};
  } catch (err) {
    const msg = rax('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function saveRegistrationAuthConfig() {
  // The server enforces this too; avoid an unnecessary forbidden request from
  // stale UI or a direct console invocation.
  if (!canManageRegistrationAuth()) return null;
  const method = String(document.getElementById('registrationAuthMethod')?.value || 'email').toLowerCase() === 'mixed' ? 'mixed' : registrationAuthUsesPhone() ? 'phone' : 'email';
  const payload = {
    method,
    email_verification_disabled: !document.getElementById('registrationAuthEmailVerificationDisabled')?.checked,
    aliyun_access_key_id: (document.getElementById('registrationAuthAliyunAccessKeyID') && document.getElementById('registrationAuthAliyunAccessKeyID').value || '').trim(),
    aliyun_access_key_secret: (document.getElementById('registrationAuthAliyunAccessKeySecret') && document.getElementById('registrationAuthAliyunAccessKeySecret').value || '').trim(),
    aliyun_sign_name: (document.getElementById('registrationAuthAliyunSignName') && document.getElementById('registrationAuthAliyunSignName').value || '').trim(),
    aliyun_template_code: '100001',
    code_ttl_minutes: Number((document.getElementById('registrationAuthCodeTTLMinutes') && document.getElementById('registrationAuthCodeTTLMinutes').value || '5').trim()),
    code_length: Number((document.getElementById('registrationAuthCodeLength') && document.getElementById('registrationAuthCodeLength').value || '6').trim()),
    daily_sms_limit: Number((document.getElementById('registrationAuthDailySMSLimit') && document.getElementById('registrationAuthDailySMSLimit').value || '3').trim())
  };
  if ((method === 'phone' || method === 'mixed') && (!payload.aliyun_access_key_id || !payload.aliyun_access_key_secret || !payload.aliyun_sign_name || !Number.isFinite(payload.code_ttl_minutes) || payload.code_ttl_minutes < 1 || payload.code_ttl_minutes > 30 || !Number.isFinite(payload.code_length) || payload.code_length < 4 || payload.code_length > 8 || !Number.isFinite(payload.daily_sms_limit) || payload.daily_sms_limit < 1 || payload.daily_sms_limit > 50)) {
    const msg = rax('required');
    setOutput(msg);
    showToast(msg, 'error');
    return;
  }
  const btn = document.getElementById('registrationAuthSaveBtn');
  const previousLabel = btn ? btn.textContent : '';
  if (btn) { btn.disabled = true; btn.textContent = rax('saving'); }
  try {
    const data = await api('/api/admin/settings/registration-auth', { method: 'PUT', body: JSON.stringify(payload) });
    renderRegistrationAuthConfig(data || payload);
    const msg = rax('saved');
    setOutput(msg);
    showToast(msg, 'success');
    return data || payload;
  } catch (err) {
    const msg = rax('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = previousLabel || rax('save'); }
  }
}
function systemRoutingIsEnterpriseMode() {
  const mode = document.getElementById('systemWorkMode');
  return !mode || mode.value !== 'public';
}
function updateSystemRoutingModeState() {
  const enterpriseMode = systemRoutingIsEnterpriseMode();
  const primary = document.getElementById('systemCorporateEmailDomain');
  const domains = document.getElementById('systemCorporateEmailDomains');
  if (primary) primary.disabled = !enterpriseMode;
  if (domains) domains.disabled = !enterpriseMode;
  _s('systemWorkModeHint', 'textContent', srx(enterpriseMode ? 'workModeHintEnterprise' : 'workModeHintPublic'));
}
async function loadSystemRoutingConfig() {
  applySystemRoutingI18n();
  try {
    const data = await api('/api/admin/center/status');
    const domains = Array.isArray(data.corporate_email_domains) ? data.corporate_email_domains.filter(Boolean) : [];
    document.getElementById('systemCorporateEmailDomain').value = data.corporate_email_domain || '';
    document.getElementById('systemCorporateEmailDomains').value = domains.length ? domains.join('\n') : formatSystemRoutingDomains(data.corporate_email_domain || '');
    document.getElementById('systemWorkMode').value = data.accept_public_signup ? 'public' : 'enterprise';
    updateSystemRoutingModeState();
    return data;
  } catch (err) {
    const msg = srx('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  }
}
async function saveSystemRoutingConfig() {
  const btn = document.getElementById('systemRoutingSaveBtn');
  const previousLabel = btn ? btn.textContent : '';
  let savedOk = false;
  if (btn) { btn.disabled = true; btn.textContent = srx('saving'); }
  try {
    const current = await api('/api/admin/center/status');
    const enterpriseMode = systemRoutingIsEnterpriseMode();
    const payload = {
      base_url: current.base_url || '',
      public_base_url: current.public_base_url || '',
      visibility: current.visibility || 'private',
      enrollment_mode: current.enrollment_mode || 'open',
      accept_public_signup: !enterpriseMode
    };
    if (enterpriseMode) {
      let corporateDomains = normalizeSystemRoutingDomains(document.getElementById('systemCorporateEmailDomains').value);
      let primaryDomain = document.getElementById('systemCorporateEmailDomain').value.trim();
      if (!corporateDomains.length && primaryDomain) corporateDomains = [primaryDomain];
      if (!primaryDomain && corporateDomains.length) primaryDomain = corporateDomains[0];
      payload.corporate_email_domain = primaryDomain;
      payload.corporate_email_domains = corporateDomains;
    }
    await api('/api/admin/center/config', {
      method: 'POST',
      body: JSON.stringify(payload)
    });
    await loadSystemRoutingConfig();
    const msg = srx('saved');
    setOutput(msg);
    savedOk = true;
    if (btn) btn.textContent = srx('savedButton');
    showToast(msg, 'success');
  } catch (err) {
    const msg = srx('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  } finally {
    if (btn) {
      const restore = function() {
        btn.disabled = false;
        btn.textContent = previousLabel || srx('save');
      };
      if (savedOk) setTimeout(restore, 900);
      else restore();
    }
  }
}

async function saveTlsConfig() {
  const enabled = document.getElementById('tlsEnabled').checked;
  const btn = document.getElementById('tlsSaveBtn');
  const action = enabled ? tlsx('restartActionEnable') : tlsx('restartActionDisable');
  if (!confirm(enabled ? tlsx('confirmEnable') : tlsx('confirmDisable'))) return;
  if (btn) { btn.disabled = true; btn.textContent = tlsx('saving'); }
  try {
    const data = await api('/api/admin/tls_config', { method: 'POST', body: JSON.stringify({ enabled }) });
    if (data.restarting) {
      const host = location.hostname;
      const port = location.port || (location.protocol === 'https:' ? '443' : '80');
      const newProto = enabled ? 'https:' : 'http:';
      const newUrl = newProto + '//' + host + ':' + port + '/admin/';
      const msg = tlsx('restartMessage', { action: action, url: newUrl });
      setOutput(msg);
      showToast(msg, 'info');
      if (btn) btn.textContent = tlsx('savedWaiting');
      setTimeout(function() {
        showToast(tlsx('restartVisit', { url: newUrl }), 'info');
        if (btn) {
          btn.disabled = false;
          btn.textContent = tlsx('savedRestart');
          btn.onclick = function() { location.href = newUrl; };
        }
      }, 4000);
    }
  } catch (err) {
    const msg = tlsx('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    if (btn) { btn.disabled = false; btn.textContent = tlsx('savedRestart'); }
  }
}

if (window.AdminTabRegistry && typeof window.AdminTabRegistry.onLanguageChange === 'function') {
  window.AdminTabRegistry.onLanguageChange(function() {
    applyTLSI18n();
    applySystemRoutingI18n();
    applyRegistrationAuthI18n();
    applyUserReferralSystemI18n();
    applyTenantMailSenderI18n();
    applyTenantMigrationSettingsI18n();
    applyTenantDigitalAssetsSettingsI18n();
    applyTenantCheckinSettingsI18n();
    applyTenantCheckinRecordsI18n();
    applyTenantSystemLLMDefaultsI18n();
  });
}
applyTLSI18n();
applySystemRoutingI18n();
applyRegistrationAuthI18n();
applyUserReferralSystemI18n();
applyTenantMailSenderI18n();
applyTenantMigrationSettingsI18n();
applyTenantDigitalAssetsSettingsI18n();
applyTenantCheckinSettingsI18n();
applyTenantCheckinRecordsI18n();
applyTenantSystemLLMDefaultsI18n();
function findMailPreset(provider) { return MAIL_PRESETS[provider] || MAIL_PRESETS.custom; }
function detectMailProvider(cfg) { const host = String(cfg?.smtp_host || '').trim().toLowerCase(); const port = Number(cfg?.smtp_port || 0); const encryption = String(cfg?.smtp_encryption || '').trim().toLowerCase(); for (const [provider, preset] of Object.entries(MAIL_PRESETS)) { if (provider === 'custom') continue; if (host === preset.smtp_host && (!port || port === preset.smtp_port) && (!encryption || encryption === preset.smtp_encryption)) return provider; } return String(cfg?.provider || '').trim() || 'custom'; }
function renderMailConfig(cfg = {}) { const provider = detectMailProvider(cfg); document.getElementById('mailProvider').value = MAIL_PRESETS[provider] ? provider : 'custom'; document.getElementById('mailHost').value = cfg.smtp_host || ''; document.getElementById('mailPort').value = cfg.smtp_port ? String(cfg.smtp_port) : ''; document.getElementById('mailEncryption').value = cfg.smtp_encryption || 'auto'; document.getElementById('mailUsername').value = cfg.smtp_username || ''; document.getElementById('mailPassword').value = cfg.smtp_password || ''; document.getElementById('mailFromName').value = cfg.from_name || 'MaClaw Hub'; document.getElementById('mailFromEmail').value = cfg.from_email || cfg.smtp_username || ''; }
function applyMailPreset() { const provider = document.getElementById('mailProvider').value; const preset = findMailPreset(provider); if (provider !== 'custom') { document.getElementById('mailHost').value = preset.smtp_host || ''; document.getElementById('mailPort').value = preset.smtp_port ? String(preset.smtp_port) : ''; document.getElementById('mailEncryption').value = preset.smtp_encryption || 'auto'; if (!document.getElementById('mailFromEmail').value.trim()) document.getElementById('mailFromEmail').value = document.getElementById('mailUsername').value.trim(); } }
function collectMailConfig() { const host = document.getElementById('mailHost').value.trim(); const username = document.getElementById('mailUsername').value.trim(); const password = document.getElementById('mailPassword').value; const fromEmail = document.getElementById('mailFromEmail').value.trim(); const provider = document.getElementById('mailProvider').value || 'custom'; if (!host || !username || !password || !fromEmail) throw new Error(tr('mailRequiredFields')); const parsedPort = Number(document.getElementById('mailPort').value || 0); return { enabled: true, provider, smtp_host: host, smtp_port: parsedPort > 0 ? parsedPort : findMailPreset(provider).smtp_port || 587, smtp_encryption: document.getElementById('mailEncryption').value || 'auto', smtp_username: username, smtp_password: password, from_name: document.getElementById('mailFromName').value.trim() || 'MaClaw Hub', from_email: fromEmail }; }
async function loadMailConfig() { try { const data = await api('/api/admin/mail/config'); renderMailConfig(data || {}); } catch (err) { const msg = tr('mailConfigLoadFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); } }
async function saveMailConfig() { try { const payload = collectMailConfig(); const data = await api('/api/admin/mail/config', { method: 'POST', body: JSON.stringify(payload) }); renderMailConfig(data || payload); const msg = tr('mailConfigSaved'); setOutput(msg); showToast(msg, 'success'); return data || payload; } catch (err) { const msg = tr('mailConfigSaveFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); throw err; } }
async function loadTenantMailSenderName() { applyTenantMailSenderI18n(); try { const data = await api('/api/admin/mail/sender-name'); const input = document.getElementById('tenantMailFromName'); if (input) input.value = (data && data.from_name) || ''; return data || {}; } catch (err) { const msg = tmsx('loadFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); } }
async function saveTenantMailSenderName() { try { const input = document.getElementById('tenantMailFromName'); const fromName = normalizeTenantMailSenderName(input ? input.value : ''); if (input) input.value = fromName; const data = await api('/api/admin/mail/sender-name', { method: 'POST', body: JSON.stringify({ from_name: fromName }) }); if (input) input.value = (data && data.from_name) || fromName; const msg = tmsx('saved'); setOutput(msg); showToast(msg, 'success'); return data || { from_name: fromName }; } catch (err) { const msg = tmsx('saveFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); throw err; } }
function tenantMigrationSettingsFromResponse(data) {
  const minMB = tenantMigrationBytesToMB(data && data.min_bytes) || TENANT_MIGRATION_MIN_MB;
  const maxMB = tenantMigrationBytesToMB(data && data.max_bytes) || TENANT_MIGRATION_MAX_MB;
  const valueMB = Math.min(maxMB, Math.max(minMB, tenantMigrationBytesToMB(data && data.max_package_bytes)));
  return { minMB, maxMB, valueMB };
}
function applyTenantMigrationSettings(data) {
  const input = document.getElementById('tenantMigrationMaxMB');
  if (!input) return;
  const settings = tenantMigrationSettingsFromResponse(data);
  input.min = String(settings.minMB);
  input.max = String(settings.maxMB);
  input.value = String(settings.valueMB);
}
async function loadTenantMigrationSettings() {
  applyTenantMigrationSettingsI18n();
  try {
    const data = await api('/api/admin/migration/settings');
    applyTenantMigrationSettings(data);
    return data || {};
  } catch (err) {
    const msg = tmgx('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function loadTenantDigitalAssetsSettings() {
  if (!canManageTenantDigitalAssets()) return null;
  applyTenantDigitalAssetsSettingsI18n();
  try {
    const data = await api('/api/admin/digital-assets/settings');
    const enabledToggle = document.getElementById('tenantDigitalAssetsEnabledToggle');
    const syncToggle = document.getElementById('tenantDigitalAssetsSyncToggle');
    if (enabledToggle) enabledToggle.checked = !!(data && data.enabled);
    if (syncToggle) {
      syncToggle.checked = data && data.sync_enabled !== false;
      syncToggle.disabled = !(data && data.enabled);
    }
    applyTenantDigitalAssetsSettingsI18n();
    return data || {};
  } catch (err) {
    const msg = tdax('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function toggleTenantDigitalAssetsEnabled(enabled) {
  if (!canManageTenantDigitalAssets()) return null;
  const enabledToggle = document.getElementById('tenantDigitalAssetsEnabledToggle');
  const syncToggle = document.getElementById('tenantDigitalAssetsSyncToggle');
  try {
    const data = await api('/api/admin/digital-assets/settings', {
      method: 'PUT',
      body: JSON.stringify({ enabled: !!enabled })
    });
    if (enabledToggle) enabledToggle.checked = !!(data && data.enabled);
    if (syncToggle) {
      syncToggle.checked = data && data.sync_enabled !== false;
      syncToggle.disabled = !(data && data.enabled);
    }
    applyTenantDigitalAssetsSettingsI18n();
    const msg = data && data.enabled ? tdax('enabledSaved') : tdax('disabledSaved');
    setOutput(msg);
    showToast(msg, 'success');
    return data || {};
  } catch (err) {
    if (enabledToggle) enabledToggle.checked = !enabled;
    const msg = tdax('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function toggleTenantDigitalAssetsSync(syncEnabled) {
  if (!canManageTenantDigitalAssets()) return null;
  const syncToggle = document.getElementById('tenantDigitalAssetsSyncToggle');
  try {
    const data = await api('/api/admin/digital-assets/settings', {
      method: 'PUT',
      body: JSON.stringify({ sync_enabled: !!syncEnabled })
    });
    if (syncToggle) syncToggle.checked = data && data.sync_enabled !== false;
    applyTenantDigitalAssetsSettingsI18n();
    const msg = data && data.sync_enabled !== false ? tdax('syncOnSaved') : tdax('syncOffSaved');
    setOutput(msg);
    showToast(msg, 'success');
    return data || {};
  } catch (err) {
    if (syncToggle) syncToggle.checked = !syncEnabled;
    const msg = tdax('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function saveTenantMigrationSettings() {
  const input = document.getElementById('tenantMigrationMaxMB');
  const valueMB = normalizeTenantMigrationMB(input ? input.value : 0);
  const minMB = normalizeTenantMigrationMB(input ? input.min : TENANT_MIGRATION_MIN_MB) || TENANT_MIGRATION_MIN_MB;
  const maxMB = normalizeTenantMigrationMB(input ? input.max : TENANT_MIGRATION_MAX_MB) || TENANT_MIGRATION_MAX_MB;
  if (valueMB < minMB || valueMB > maxMB) {
    const msg = tmgx('invalid');
    setOutput(msg);
    showToast(msg, 'error');
    return;
  }
  const btn = document.getElementById('tenantMigrationSettingsSaveBtn');
  const previousLabel = btn ? btn.textContent : '';
  if (btn) {
    btn.disabled = true;
    btn.textContent = tmgx('saving');
  }
  try {
    const data = await api('/api/admin/migration/settings', {
      method: 'PUT',
      body: JSON.stringify({ max_package_bytes: valueMB * 1024 * 1024 })
    });
    applyTenantMigrationSettings(data);
    const msg = tmgx('saved');
    setOutput(msg);
    showToast(msg, 'success');
    return data || {};
  } catch (err) {
    const msg = tmgx('saveFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = previousLabel || tmgx('save');
    }
  }
}
function getTenantSystemFreeCache() {
  if (!canManageRegistrationAuth()) {
    clearTenantSystemFreeState();
    return null;
  }
  if (tenantSystemFreeStatusCache) return tenantSystemFreeStatusCache;
  if (typeof window !== 'undefined' && window.tenantSystemFreeStatusCache) {
    tenantSystemFreeStatusCache = window.tenantSystemFreeStatusCache;
    return tenantSystemFreeStatusCache;
  }
  return null;
}
function setTenantSystemFreeCache(st) {
  if (!canManageRegistrationAuth()) {
    clearTenantSystemFreeState();
    return null;
  }
  tenantSystemFreeStatusCache = st || {};
  if (typeof window !== 'undefined') {
    window.tenantSystemFreeStatusCache = tenantSystemFreeStatusCache;
  }
  return tenantSystemFreeStatusCache;
}
// Dedupe parallel GETs (bootstrap runs overview + system tab refresh together).
async function fetchTenantSystemFreeStatus() {
  if (!canManageRegistrationAuth()) return null;
  if (tenantSystemFreeStatusInflight) return tenantSystemFreeStatusInflight;
  tenantSystemFreeStatusInflight = Promise.resolve()
    .then(function() { return api('/api/admin/llm/system-free'); })
    .then(function(st) { return canManageRegistrationAuth() ? setTenantSystemFreeCache(st) : null; })
    .finally(function() { tenantSystemFreeStatusInflight = null; });
  return tenantSystemFreeStatusInflight;
}
function formatTenantSystemFreeDetail(st) {
  const status = st || {};
  const providers = (status.provider_ids || []).join(', ') || '-';
  const reasons = (status.reasons || []).join(', ');
  const parts = [tslx('hint'), tslx('providers', { ids: providers })];
  if (!status.ready) {
    parts.push(reasons ? tslx('notReadyDetail', { id: reasons }) : tslx('noUsableGroups'));
  }
  return parts.join(' | ');
}
function renderTenantSystemFreeStatus() {
  const card = document.getElementById('tenantSystemLLMDefaultsCard');
  const statusEl = document.getElementById('tenantSystemFreeStatusBadge');
  const st = getTenantSystemFreeCache();
  if (!st) {
    if (card) {
      card.style.borderColor = '';
      card.style.background = '';
    }
    _s('tenantSystemLLMDefaultsHint', 'textContent', tslx('hint'));
    if (statusEl) {
      statusEl.textContent = '';
      statusEl.style.color = '';
    }
    return;
  }
  const ready = !!st.ready;
  if (card) {
    card.style.borderColor = ready ? '' : 'rgba(180,35,24,.35)';
    card.style.background = ready ? '' : 'rgba(180,35,24,.04)';
  }
  _s('tenantSystemLLMDefaultsHint', 'textContent', formatTenantSystemFreeDetail(st));
  if (statusEl) {
    statusEl.textContent = ready ? tslx('ready') : tslx('notReady');
    statusEl.style.color = ready ? '#1f7a3f' : '#b42318';
  }
}
function tenantSystemFreeTestButtons() {
  if (!canManageRegistrationAuth()) return [];
  return [
    document.getElementById('tenantSystemFreeTestBtn'),
    document.getElementById('overviewSystemFreeTestBtn'),
    document.getElementById('systemFreeGateTestBtn')
  ].filter(Boolean);
}
function applyTenantSystemFreeStatusUI(st) {
  if (!canManageRegistrationAuth()) return;
  if (st) setTenantSystemFreeCache(st);
  renderTenantSystemFreeStatus();
  // Paint overview from cache; skipPeer avoids re-entering this path.
  if (typeof window !== 'undefined' && typeof window.applyOverviewSystemFreeStatus === 'function') {
    try { window.applyOverviewSystemFreeStatus(getTenantSystemFreeCache(), { skipPeer: true }); } catch (_) { /* non-fatal */ }
  }
}
async function loadTenantSystemLLMDefaults() {
  if (!canManageRegistrationAuth()) return null;
  applyTenantSystemLLMDefaultsI18n();
  try {
    const st = await fetchTenantSystemFreeStatus();
    if (!canManageRegistrationAuth()) return null;
    applyTenantSystemFreeStatusUI(st);
    return getTenantSystemFreeCache() || {};
  } catch (err) {
    if (!canManageRegistrationAuth()) return null;
    const msg = tslx('loadFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  }
}
async function saveTenantSystemLLMDefaults() {
  if (!canManageRegistrationAuth()) return null;
  // system-free is fixed; open Model Services focused on that group.
  try {
    if (typeof window !== 'undefined' && typeof window.openSystemFreeServiceGroup === 'function') {
      await window.openSystemFreeServiceGroup();
      return;
    }
    // The welfare panel moved to the Tenants tab, so the System tab no longer
    // loads llm-service-tabs.js eagerly. Pull it in on demand so the deep
    // link (Model Services focused on system-free) still works from here.
    if (typeof window !== 'undefined' && typeof window.loadAdminLazyModule === 'function') {
      await window.loadAdminLazyModule('llm-service-tabs.js');
      if (typeof window.openSystemFreeServiceGroup === 'function') {
        await window.openSystemFreeServiceGroup();
        return;
      }
    }
    if (typeof openTab === 'function') openTab('modelservices');
    else if (typeof window !== 'undefined' && typeof window.openTab === 'function') window.openTab('modelservices');
    else throw new Error('openTab unavailable');
  } catch (err) {
    // openSystemFreeServiceGroup already toasts; only toast for bare openTab fallback.
    if (err && err.systemFreeConfigToasted) return;
    const msg = tslx('configFailed', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
  }
}
async function testTenantSystemFreeLLM() {
  if (!canManageRegistrationAuth()) return null;
  if (tenantSystemFreeTestInflight) return null;
  const buttons = tenantSystemFreeTestButtons();
  if (!buttons.length) return null;
  tenantSystemFreeTestInflight = true;
  const previousLabels = buttons.map(function(btn) { return btn.textContent; });
  buttons.forEach(function(btn) {
    btn.disabled = true;
    btn.textContent = tslx('testing');
  });
  try {
    const data = await api('/api/admin/llm/system-free/test', { method: 'POST', body: '{}' });
    if (!canManageRegistrationAuth()) return null;
    if (data && data.status) {
      applyTenantSystemFreeStatusUI(data.status);
    } else if (data && (data.ok || data.success)) {
      // Quiet refresh: avoid loadTenantSystemLLMDefaults toasts stacking on test result.
      try {
        const st = await fetchTenantSystemFreeStatus();
        applyTenantSystemFreeStatusUI(st);
      } catch (_) { /* keep prior status */ }
    }
    if (data && (data.ok || data.success)) {
      const msg = tslx('testOk', {
        ms: String(data.latency_ms || 0),
        provider: String(data.provider_id || '-')
      });
      setOutput(msg);
      showToast(msg, 'success');
      return data;
    }
    const errMsg = tslx('testFail', { error: (data && data.error) || 'unknown' });
    setOutput(errMsg);
    showToast(errMsg, 'error');
    return data;
  } catch (err) {
    if (!canManageRegistrationAuth()) return null;
    const msg = tslx('testFail', { error: err.message });
    setOutput(msg);
    showToast(msg, 'error');
    throw err;
  } finally {
    tenantSystemFreeTestInflight = false;
    if (!canManageRegistrationAuth()) return;
    buttons.forEach(function(btn, i) {
      btn.disabled = false;
      btn.textContent = previousLabels[i] || tslx('test');
    });
  }
}
if (typeof window !== 'undefined') {
  window.getTenantSystemFreeCache = getTenantSystemFreeCache;
  window.clearTenantSystemFreeState = clearTenantSystemFreeState;
  window.setTenantSystemFreeCache = setTenantSystemFreeCache;
  window.fetchTenantSystemFreeStatus = fetchTenantSystemFreeStatus;
  window.testTenantSystemFreeLLM = testTenantSystemFreeLLM;
  window.loadTenantSystemLLMDefaults = loadTenantSystemLLMDefaults;
  window.saveTenantSystemLLMDefaults = saveTenantSystemLLMDefaults;
  window.renderTenantSystemFreeStatus = renderTenantSystemFreeStatus;
  window.applyTenantSystemFreeStatusUI = applyTenantSystemFreeStatusUI;
  window.loadTenantDigitalAssetsSettings = loadTenantDigitalAssetsSettings;
  window.toggleTenantDigitalAssetsEnabled = toggleTenantDigitalAssetsEnabled;
  window.toggleTenantDigitalAssetsSync = toggleTenantDigitalAssetsSync;
  window.loadTenantCheckinSettings = loadTenantCheckinSettings;
  window.saveTenantCheckinSettings = saveTenantCheckinSettings;
  window.updateTenantCheckinEnabledHint = updateTenantCheckinEnabledHint;
  window.openCheckinRecordsModal = openCheckinRecordsModal;
  window.closeCheckinRecordsModal = closeCheckinRecordsModal;
  window.showCheckinRecords = showCheckinRecords;
  window.changeCheckinRecordsPage = changeCheckinRecordsPage;
}
// Machines runtime moved to machines-tab.js
async function sendTestMail() { try { const email = document.getElementById('testMailEmail').value.trim(); if (!email) { const msg = tr('testRecipientRequired'); setOutput(msg); showToast(msg, 'error'); return; } await saveMailConfig(); const data = await api('/api/admin/mail/test', { method: 'POST', body: JSON.stringify({ email }) }); const msg = data.message || tr('mailSent'); setOutput(msg); showToast(msg, 'success'); } catch (err) { const msg = tr('mailFailed', { error: err.message }); setOutput(msg); showToast(msg, 'error'); } }
async function changeAdminPassword() { const currentPassword = document.getElementById('currentPasswordInput').value; const newPassword = document.getElementById('newPasswordInput').value; const confirmPassword = document.getElementById('confirmPasswordInput').value; if (!currentPassword || !newPassword) { const msg = tr('requestFailed'); setOutput(msg); showToast(msg, 'error'); return; } if (newPassword !== confirmPassword) { const msg = ptr('mismatch'); setOutput(msg); showToast(msg, 'error'); return; } try { const data = await api('/api/admin/password', { method: 'POST', body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }) }); if (data.access_token) localStorage.setItem(adminTokenKey, data.access_token); if (data.admin) setAdminProfile(data.admin); document.getElementById('currentPasswordInput').value = ''; document.getElementById('newPasswordInput').value = ''; document.getElementById('confirmPasswordInput').value = ''; refreshAdminHeader(); const msg = ptr('changed'); setOutput(msg); showToast(msg, 'success'); } catch (err) { setOutput(err.message); showToast(err.message, 'error'); } }
async function updateAdminProfile() { const email = document.getElementById('adminEmailInput').value.trim(); if (!email) { const msg = prf('required'); setOutput(msg); showToast(msg, 'error'); return; } try { const data = await api('/api/admin/profile', { method: 'POST', body: JSON.stringify({ email }) }); if (data.access_token) localStorage.setItem(adminTokenKey, data.access_token); if (data.admin) setAdminProfile(data.admin); refreshAdminHeader(); const msg = prf('saved'); setOutput(msg); showToast(msg, 'success'); } catch (err) { const msg = prf('failed').replace('{error}', err.message); setOutput(msg); showToast(msg, 'error'); } }

const MACLAWSRV_I18N = {
  en: {
    title: 'maclawsrv connection',
    hint: 'MBots and cloud tasks share this maclawsrv. Cloud tasks have no host unless the address is loopback (127.0.0.1 or ::1) and the admin secret is set.',
    url: 'maclawsrv URL',
    admin: 'Admin secret',
    adminHint: 'Paste the MaClawSrv Root Admin API Secret. Saving it provisions the connection account automatically. Leave blank to keep the saved secret.',
    save: 'Save',
    test: 'Test connection',
    reload: 'Reload',
    testing: 'Testing...',
    connected: 'Connected. {count} instances.',
    saveBeforeTest: 'Save the address or secret before testing',
    rejected: 'MaClawSrv rejected this request',
    tokenRejected: 'MaClawSrv rejected the credential (HTTP 401). Save the admin secret, then test again to renew it',
    tokenForbidden: 'The credential cannot perform this operation (HTTP 403). Check the admin secret',
    notFound: 'Instance or API not found (HTTP 404). Check that the address forwards /api',
    redirected: 'MaClawSrv redirected the request (HTTP {code}). Save the final address (usually https://) and test again',
    needUrl: 'Enter the maclawsrv URL',
    needConfig: 'Save the maclawsrv URL and admin secret first',
    badUrl: 'The URL must start with http:// or https:// and must not include a username',
    saved: 'Saved',
    adminSet: 'Admin secret saved',
    adminMissing: 'No admin secret saved',
    loadFailed: 'Load maclawsrv connection failed: {error}',
    linksTitle: 'Extra maclawsrv',
    linksHint: 'Registered servers can be assigned on the Cloud agents page as the default or to a department or user. With exactly one usable maclawsrv it is automatically the default; otherwise the connection above is.',
    linksEmpty: 'No extra maclawsrv registered yet.',
    linksName: 'Name',
    linksUrl: 'maclawsrv URL',
    linksSecret: 'Admin secret',
    linksSecretHint: 'Paste the MaClawSrv Root Admin API Secret for this server. Leave blank to keep the saved secret.',
    linksAdd: 'Register',
    linksUpdate: 'Save changes',
    linksEdit: 'Edit',
    linksCancel: 'Cancel',
    linksDelete: 'Delete',
    linksSecretSet: 'Secret saved',
    linksSecretMissing: 'No secret saved',
    linksSaved: 'Saved',
    linksDeleted: 'Deleted',
    linksConfirmDelete: 'Delete {name}? Running cloud agents on it lose their connection immediately, and assignments that still point at it fail on the next creation.',
    linksDeleteFailed: 'Delete maclawsrv failed: {error}',
    saveFailed: 'Save maclawsrv connection failed: {error}',
    identityTitle: 'maclawsrv pairing status',
    identityHint: 'Each maclawsrv needs the Hub address and a desktop token before bots can serve desktops. Nodes get both automatically when they enroll. A srv stuck on "Waiting to be sent" or "Refused" is usually misaddressed or unreachable; fix it here and send again.',
    identityEmpty: 'No maclawsrv registered yet.',
    identityHubUrlLabel: 'Hub address',
    identityTokenLabel: 'Desktop token',
    identityTokenHint: 'Leave blank to keep the saved token. The token is written to the srv and is never shown again.',
    identityNodeTokenLabel: 'Take the token of a node',
    identityNodeTokenNone: 'Do not copy a token',
    identityNodeTokenHint: 'The Hub copies the token of a node that already registered. The token does not travel through the browser.',
    identityRestartLabel: 'Restart the service after saving',
    identitySave: 'Save and send',
    identityCancel: 'Cancel',
    identityEdit: 'Edit',
    identityPush: 'Send',
    identityReload: 'Reload',
    identityStatePending: 'Waiting to be sent',
    identityStateDelivered: 'Sent',
    identityStateFailed: 'Refused',
    identityStateUnset: 'Not configured',
    identityTokenSet: 'Token saved',
    identityTokenMissing: 'No token',
    identityEditing: 'Editing {name}',
    identityHubLine: 'Hub address: {url}',
    identityHubUnset: 'not set',
    identityMismatch: 'This srv reports {reported}, which differs from the address handed out',
    identityKindPublic: 'Public connection',
    identityKindNode: 'Node srv',
    identityKindLink: 'srv link',
    identitySaved: 'Saved and sent',
    identitySavePending: 'Saved. This srv has not taken it yet; it is sent again while the srv stays unreachable.',
    identitySaveFailed: 'Saved, but this srv did not take it: {error}',
    identityPickFirst: 'Pick a maclawsrv first',
    identityNeedUrl: 'Enter the Hub address',
    identityBadUrl: 'The Hub address must start with http:// or https://',
    identityConfirmPush: 'Send the Hub address and the token to {name} now?',
    identityPushFailed: 'Sending the Hub identity failed: {error}',
    identityLoadFailed: 'Reading the maclawsrv Hub identity failed: {error}'
  },
  zh: {
    title: 'maclawsrv \u63a5\u5165',
    hint: 'MBot \u548c\u4e91\u7aef\u4efb\u52a1\u5171\u7528\u8fd9\u4e00\u4efd\u914d\u7f6e\u3002\u4e91\u7aef\u4efb\u52a1\u53ea\u6709\u5728\u5730\u5740\u662f\u672c\u673a\u56de\u73af\uff08127.0.0.1 \u6216 ::1\uff09\u5e76\u4e14\u4fdd\u5b58\u4e86\u7ba1\u7406\u5bc6\u94a5\u65f6\u624d\u6709\u4efb\u52a1\u5bbf\u4e3b\u3002',
    url: 'maclawsrv \u5730\u5740',
    admin: '\u7ba1\u7406\u5bc6\u94a5',
    adminHint: '\u7c98\u8d34 MaClawSrv \u7684 Root Admin API Secret\uff0c\u4fdd\u5b58\u540e\u81ea\u52a8\u521b\u5efa\u8fde\u63a5\u8d26\u53f7\u3002\u7559\u7a7a\u5219\u4e0d\u4fee\u6539\u3002',
    save: '\u4fdd\u5b58',
    test: '\u6d4b\u8bd5\u8fde\u63a5',
    reload: '\u91cd\u65b0\u52a0\u8f7d',
    testing: '\u6b63\u5728\u6d4b\u8bd5...',
    connected: '\u8fde\u63a5\u6210\u529f\uff0c\u5f53\u524d\u5b9e\u4f8b {count} \u4e2a',
    saveBeforeTest: '\u5730\u5740\u6216\u7ba1\u7406\u5bc6\u94a5\u8fd8\u6ca1\u4fdd\u5b58\uff0c\u8bf7\u5148\u4fdd\u5b58\u518d\u6d4b\u8bd5',
    rejected: 'MaClawSrv \u62d2\u7edd\u4e86\u672c\u6b21\u8bf7\u6c42',
    tokenRejected: '\u51ed\u8bc1\u88ab MaClawSrv \u62d2\u7edd\uff08HTTP 401\uff09\u3002\u4fdd\u5b58\u7ba1\u7406\u5bc6\u94a5\u540e\u6d4b\u8bd5\u8fde\u63a5\u53ef\u81ea\u52a8\u7eed\u671f',
    tokenForbidden: '\u51ed\u8bc1\u65e0\u6743\u6267\u884c\u8be5\u64cd\u4f5c\uff08HTTP 403\uff09\uff0c\u8bf7\u68c0\u67e5\u7ba1\u7406\u5bc6\u94a5\u662f\u5426\u6b63\u786e',
    notFound: '\u627e\u4e0d\u5230\u5b9e\u4f8b\u6216\u63a5\u53e3\uff08HTTP 404\uff09\uff0c\u8bf7\u68c0\u67e5\u5730\u5740\u662f\u5426\u6b63\u786e\u8f6c\u53d1 /api',
    redirected: 'MaClawSrv \u5c06\u8bf7\u6c42\u91cd\u5b9a\u5411\u5230\u4e86\u5176\u5b83\u5730\u5740\uff08HTTP {code}\uff09\uff0c\u8bf7\u628a\u5730\u5740\u6539\u4e3a\u6700\u7ec8\u5730\u5740\uff08\u901a\u5e38\u662f https://\uff09\u540e\u4fdd\u5b58\u5e76\u91cd\u65b0\u6d4b\u8bd5',
    needUrl: '\u8bf7\u586b\u5199 maclawsrv \u5730\u5740',
    needConfig: '\u8bf7\u5148\u4fdd\u5b58 maclawsrv \u5730\u5740\u548c\u7ba1\u7406\u5bc6\u94a5',
    badUrl: '\u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934\uff0c\u4e14\u4e0d\u80fd\u5e26\u8d26\u53f7',
    saved: '\u5df2\u4fdd\u5b58',
    adminSet: '\u7ba1\u7406\u5bc6\u94a5\u5df2\u4fdd\u5b58',
    adminMissing: '\u5c1a\u672a\u4fdd\u5b58\u7ba1\u7406\u5bc6\u94a5',
    loadFailed: '\u8bfb\u53d6 maclawsrv \u63a5\u5165\u5931\u8d25\uff1a{error}',
    linksTitle: '\u989d\u5916\u7684 maclawsrv',
    linksHint: '\u6ce8\u518c\u7684 maclawsrv \u53ef\u4ee5\u5728\u300c\u4e91\u7aef Agent\u300d\u9875\u6307\u5b9a\u4e3a\u9ed8\u8ba4\uff0c\u6216\u6307\u5b9a\u7ed9\u67d0\u4e2a\u90e8\u95e8\u3001\u67d0\u4e2a\u7528\u6237\u3002\u53ea\u6709\u4e00\u4e2a\u53ef\u7528\u7684 maclawsrv \u65f6\u81ea\u52a8\u4f5c\u4e3a\u9ed8\u8ba4\uff0c\u5426\u5219\u9ed8\u8ba4\u662f\u4e0a\u65b9\u7684\u8fde\u63a5\u3002',
    linksEmpty: '\u8fd8\u6ca1\u6709\u6ce8\u518c\u7684\u989d\u5916 maclawsrv\u3002',
    linksName: '\u540d\u79f0',
    linksUrl: 'maclawsrv \u5730\u5740',
    linksSecret: '\u7ba1\u7406\u5bc6\u94a5',
    linksSecretHint: '\u7c98\u8d34\u8be5 MaClawSrv \u7684 Root Admin API Secret\uff0c\u7559\u7a7a\u5219\u4e0d\u4fee\u6539\u5df2\u4fdd\u5b58\u7684\u5bc6\u94a5\u3002',
    linksAdd: '\u6ce8\u518c',
    linksUpdate: '\u4fdd\u5b58\u4fee\u6539',
    linksEdit: '\u7f16\u8f91',
    linksCancel: '\u53d6\u6d88',
    linksDelete: '\u5220\u9664',
    linksSecretSet: '\u5bc6\u94a5\u5df2\u4fdd\u5b58',
    linksSecretMissing: '\u672a\u4fdd\u5b58\u5bc6\u94a5',
    linksSaved: '\u5df2\u4fdd\u5b58',
    linksDeleted: '\u5df2\u5220\u9664',
    linksConfirmDelete: '\u786e\u5b9a\u5220\u9664 {name}\uff1f\u5176\u4e0a\u6b63\u5728\u8fd0\u884c\u7684\u4e91\u7aef\u5b9e\u4f8b\u4f1a\u7acb\u5373\u5931\u8054\uff0c\u4ecd\u6307\u5411\u5b83\u7684\u5f00\u901a\u6307\u5b9a\u4e5f\u4f1a\u5728\u4e0b\u6b21\u521b\u5efa\u65f6\u62a5\u9519\u3002',
    linksDeleteFailed: '\u5220\u9664 maclawsrv \u5931\u8d25\uff1a{error}',
    saveFailed: '\u4fdd\u5b58 maclawsrv \u63a5\u5165\u5931\u8d25\uff1a{error}',
    identityTitle: 'maclawsrv \u914d\u5bf9\u72b6\u6001',
    identityHint: '\u6bcf\u53f0 maclawsrv \u8981\u62ff\u5230 Hub \u5730\u5740\u548c\u684c\u9762\u4ee4\u724c\uff0c\u673a\u5668\u4eba\u7684\u684c\u9762\u80fd\u529b\u624d\u53ef\u7528\u3002\u8282\u70b9\u6ce8\u518c\u65f6\u4f1a\u81ea\u52a8\u4e0b\u53d1\uff1b\u4e00\u76f4\u505c\u5728\u300c\u5f85\u4e0b\u53d1\u300d\u6216\u300c\u4e0b\u53d1\u5931\u8d25\u300d\u7684\uff0c\u591a\u534a\u662f\u5730\u5740\u4e0d\u5bf9\u6216\u8fde\u4e0d\u4e0a\uff0c\u53ef\u4ee5\u5728\u8fd9\u91cc\u4fee\u6539\u5e76\u91cd\u65b0\u4e0b\u53d1\u3002',
    identityEmpty: '\u8fd8\u6ca1\u6709\u767b\u8bb0\u7684 maclawsrv\u3002',
    identityHubUrlLabel: 'Hub \u5730\u5740',
    identityTokenLabel: '\u684c\u9762\u4ee4\u724c',
    identityTokenHint: '\u7559\u7a7a\u8868\u793a\u4fdd\u6301\u5df2\u4fdd\u5b58\u7684\u4ee4\u724c\u3002\u4ee4\u724c\u53ea\u5199\u5165 srv\uff0c\u4e0d\u4f1a\u518d\u663e\u793a\u51fa\u6765\u3002',
    identityNodeTokenLabel: '\u53d6\u7528\u8282\u70b9\u7684\u4ee4\u724c',
    identityNodeTokenNone: '\u4e0d\u590d\u5236\u4ee4\u724c',
    identityNodeTokenHint: 'Hub \u76f4\u63a5\u590d\u5236\u5df2\u6ce8\u518c\u8282\u70b9\u7684\u4ee4\u724c\uff0c\u4ee4\u724c\u4e0d\u7ecf\u8fc7\u6d4f\u89c8\u5668\u3002',
    identityRestartLabel: '\u4fdd\u5b58\u540e\u91cd\u542f\u670d\u52a1',
    identitySave: '\u4fdd\u5b58\u5e76\u4e0b\u53d1',
    identityCancel: '\u53d6\u6d88',
    identityEdit: '\u7f16\u8f91',
    identityPush: '\u4e0b\u53d1',
    identityReload: '\u91cd\u65b0\u52a0\u8f7d',
    identityStatePending: '\u5f85\u4e0b\u53d1',
    identityStateDelivered: '\u5df2\u4e0b\u53d1',
    identityStateFailed: '\u4e0b\u53d1\u5931\u8d25',
    identityStateUnset: '\u672a\u914d\u7f6e',
    identityTokenSet: '\u4ee4\u724c\u5df2\u8bbe\u7f6e',
    identityTokenMissing: '\u672a\u8bbe\u7f6e\u4ee4\u724c',
    identityEditing: '\u6b63\u5728\u7f16\u8f91\uff1a{name}',
    identityHubLine: 'Hub \u5730\u5740\uff1a{url}',
    identityHubUnset: '\u672a\u8bbe\u7f6e',
    identityMismatch: '\u8fd9\u53f0 srv \u56de\u62a5\u7684\u5730\u5740\u662f {reported}\uff0c\u4e0e\u4e0b\u53d1\u7684\u5730\u5740\u4e0d\u4e00\u81f4',
    identityKindPublic: '\u516c\u5171\u8fde\u63a5',
    identityKindNode: '\u8282\u70b9 srv',
    identityKindLink: 'srv \u94fe\u63a5',
    identitySaved: '\u5df2\u4fdd\u5b58\u5e76\u4e0b\u53d1',
    identitySavePending: '\u5df2\u4fdd\u5b58\uff0c\u8fd9\u53f0 srv \u8fd8\u6ca1\u63a5\u6536\uff0c\u8fde\u4e0d\u4e0a\u65f6\u4f1a\u7ee7\u7eed\u91cd\u8bd5\u3002',
    identitySaveFailed: '\u5df2\u4fdd\u5b58\uff0c\u4f46\u8fd9\u53f0 srv \u6ca1\u63a5\u6536\uff1a{error}',
    identityPickFirst: '\u8bf7\u5148\u9009\u62e9\u4e00\u53f0 maclawsrv',
    identityNeedUrl: '\u8bf7\u586b\u5199 Hub \u5730\u5740',
    identityBadUrl: 'Hub \u5730\u5740\u9700\u8981\u4ee5 http:// \u6216 https:// \u5f00\u5934',
    identityConfirmPush: '\u73b0\u5728\u628a Hub \u5730\u5740\u548c\u4ee4\u724c\u4e0b\u53d1\u7ed9 {name} \u5417\uff1f',
    identityPushFailed: '\u4e0b\u53d1 Hub \u8eab\u4efd\u5931\u8d25\uff1a{error}',
    identityLoadFailed: '\u8bfb\u53d6 maclawsrv Hub \u8eab\u4efd\u5931\u8d25\uff1a{error}'
  }
};

function maclawsrvText() {
  const lang = (typeof getCurrentLanguage === 'function' && getCurrentLanguage() === 'en') ? 'en' : 'zh';
  return MACLAWSRV_I18N[lang] || MACLAWSRV_I18N.zh;
}

// bot settings are tenant-admin routes. A missing profile helper means this
// file is running outside the admin page, so keep the call working.
function canManageMaclawsrv() {
  if (typeof adminProfile !== 'function') return true;
  const profile = adminProfile();
  return !!profile && String(profile.scope || '').toLowerCase() === 'tenant';
}

function applyMaclawsrvI18n() {
  const t = maclawsrvText();
  const set = function(id, value) {
    const el = document.getElementById(id);
    if (el) el.textContent = value;
  };
  set('maclawsrvConnectionTitle', t.title);
  set('maclawsrvConnectionHint', t.hint);
  set('maclawsrvBaseUrlLabel', t.url);
  set('maclawsrvAdminSecretLabel', t.admin);
  set('maclawsrvAdminSecretHint', t.adminHint);
  set('maclawsrvConnectionSaveBtn', t.save);
  set('maclawsrvConnectionTestBtn', t.test);
  set('maclawsrvConnectionReloadBtn', t.reload);
  applyMaclawsrvLinksI18n();
  applyMaclawsrvIdentityI18n();
}

function maclawsrvUrlOk(value) {
  var raw = String(value || '').trim();
  var parsed;
  try { parsed = new URL(raw); } catch (err) { return false; }
  return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && !!parsed.host && !parsed.username && !parsed.password;
}

async function loadMaclawsrvConnection() {
  if (!canManageMaclawsrv()) return null;
  applyMaclawsrvI18n();
  const status = document.getElementById('maclawsrvConnectionStatus');
  try {
    const data = await api('/api/admin/bots/settings');
    const url = document.getElementById('maclawsrvBaseUrl');
    if (url) {
      url.value = data && data.base_url || '';
      url._loaded = url.value;
    }
    const admin = document.getElementById('maclawsrvAdminSecret');
    if (admin) admin.value = '';
    const t = maclawsrvText();
    if (status) status.textContent = data && data.admin_secret_set ? t.adminSet : t.adminMissing;
    renderMaclawsrvLinks(data && data.srv_links);
    await loadMaclawsrvIdentities();
    return data;
  } catch (err) {
    const msg = maclawsrvText().loadFailed.replace('{error}', err.message);
    if (status) status.textContent = msg;
    if (typeof showToast === 'function') showToast(msg, 'error');
    return null;
  }
}

async function saveMaclawsrvConnection() {
  if (!canManageMaclawsrv()) return;
  const t = maclawsrvText();
  const base = (document.getElementById('maclawsrvBaseUrl').value || '').trim();
  if (!base) {
    showToast(t.needUrl, 'error');
    return;
  }
  if (!maclawsrvUrlOk(base)) {
    showToast(t.badUrl, 'error');
    return;
  }
  const body = { base_url: base };
  const adminEl = document.getElementById('maclawsrvAdminSecret');
  const admin = String(adminEl && adminEl.value || '').trim();
  if (admin !== '') body.admin_secret = admin;
  const button = document.getElementById('maclawsrvConnectionSaveBtn');
  if (button) button.disabled = true;
  try {
    await api('/api/admin/bots/settings', { method: 'PUT', body: JSON.stringify(body) });
    await loadMaclawsrvConnection();
    if (typeof showToast === 'function') showToast(t.saved, 'success');
  } catch (err) {
    const msg = t.saveFailed.replace('{error}', err.message);
    if (typeof showToast === 'function') showToast(msg, 'error');
  } finally {
    if (button) button.disabled = false;
  }
}

function maclawsrvStoredUrl() {
  const url = document.getElementById('maclawsrvBaseUrl');
  return String(url && url._loaded || '').trim().replace(/\/+$/, '');
}

function maclawsrvUnsaved() {
  const url = document.getElementById('maclawsrvBaseUrl');
  const typed = String(url && url.value || '').trim().replace(/\/+$/, '');
  const admin = document.getElementById('maclawsrvAdminSecret');
  return typed !== maclawsrvStoredUrl() || String(admin && admin.value || '').trim() !== '';
}

function maclawsrvReason(raw) {
  const text = String(raw || '');
  const idx = text.lastIndexOf('): ');
  return idx < 0 ? '' : ' [' + text.slice(idx + 3) + ']';
}

function maclawsrvTestMessage(raw) {
  const text = String(raw || '');
  const t = maclawsrvText();
  // The same not-configured errors are also shown on the bot page, where they
  // name this page. Here the admin is already on it, so say what to save.
  if (text.indexOf('save the MaClawSrv URL') !== -1 || text.indexOf('\u8bf7\u5148\u5728\u7cfb\u7edf\u8bbe\u7f6e\u91cc\u4fdd\u5b58') !== -1) return t.needConfig;
  if (text.indexOf('HTTP 401') !== -1) return t.tokenRejected + maclawsrvReason(text);
  if (text.indexOf('HTTP 403') !== -1) return t.tokenForbidden + maclawsrvReason(text);
  if (text.indexOf('HTTP 404') !== -1 || text.indexOf('check the MaClawSrv URL') !== -1) return t.notFound + maclawsrvReason(text);
  // A 3xx on a write means the saved address is stale (net/http will not
  // resend a POST across a 301/302/303), so name that instead of the body.
  var redirected = text.match(/HTTP (301|302|303|307|308)\b/);
  if (redirected) return t.redirected.replace('{code}', redirected[1]);
  if (text.indexOf('MaClawSrv rejected the instance request') !== -1) return t.rejected + maclawsrvReason(text);
  return text || t.saveFailed.replace('{error}', '');
}

async function testMaclawsrvConnection() {
  if (!canManageMaclawsrv()) return;
  applyMaclawsrvI18n();
  const t = maclawsrvText();
  if (maclawsrvUnsaved()) {
    if (typeof showToast === 'function') showToast(t.saveBeforeTest, 'error');
    return;
  }
  const button = document.getElementById('maclawsrvConnectionTestBtn');
  const status = document.getElementById('maclawsrvConnectionStatus');
  if (button) button.disabled = true;
  if (status) status.textContent = t.testing;
  try {
    const result = await api('/api/admin/bots/connection/test', { method: 'POST', body: '{}' });
    const count = result && result.instance_count != null ? result.instance_count : 0;
    const msg = t.connected.replace('{count}', String(count));
    if (status) status.textContent = msg;
    if (typeof showToast === 'function') showToast(msg, 'success');
  } catch (err) {
    const msg = maclawsrvTestMessage(err && err.message);
    if (status) status.textContent = msg;
    if (typeof showToast === 'function') showToast(msg, 'error');
  } finally {
    if (button) button.disabled = false;
  }
}

// ---- Extra maclawsrv links ---------------------------------------------------
// Registered srvs become assignable on the cloud-agents page; the public
// connection above stays the system default. Same settings record and the
// same write-only admin-secret rule as the public connection.

let maclawsrvLinkEditID = '';
let maclawsrvLinkList = [];

function applyMaclawsrvLinksI18n() {
  if (!document.getElementById('maclawsrvLinksCard')) return;
  const t = maclawsrvText();
  const set = function(id, value) {
    const el = document.getElementById(id);
    if (el) el.textContent = value;
  };
  set('maclawsrvLinksTitle', t.linksTitle);
  set('maclawsrvLinksHint', t.linksHint);
  set('maclawsrvLinkNameLabel', t.linksName);
  set('maclawsrvLinkUrlLabel', t.linksUrl);
  set('maclawsrvLinkSecretLabel', t.linksSecret);
  set('maclawsrvLinkSecretHint', t.linksSecretHint);
  set('maclawsrvLinksReloadBtn', t.reload);
  set('maclawsrvLinkSaveBtn', maclawsrvLinkEditID ? t.linksUpdate : t.linksAdd);
  set('maclawsrvLinkCancelBtn', t.linksCancel);
  const cancel = document.getElementById('maclawsrvLinkCancelBtn');
  if (cancel) cancel.classList.toggle('hidden', !maclawsrvLinkEditID);
}

function maclawsrvLinkNameOf(link) {
  const name = String(link && link.name || '').trim();
  return name || String(link && link.base_url || '').trim() || String(link && link.id || '');
}

function renderMaclawsrvLinks(links) {
  const list = document.getElementById('maclawsrvLinksList');
  if (!list) return;
  const t = maclawsrvText();
  const items = Array.isArray(links) ? links : [];
  maclawsrvLinkList = items;
  if (maclawsrvLinkEditID && !items.some(function(item) { return item && item.id === maclawsrvLinkEditID; })) {
    maclawsrvLinkEditID = '';
    applyMaclawsrvLinksI18n();
  }
  if (!items.length) {
    list.innerHTML = '<div class="item-meta">' + escapeHtml(t.linksEmpty) + '</div>';
    return;
  }
  list.innerHTML = items.map(function(link) {
    const id = String(link && link.id || '');
    const secret = link && link.admin_secret_set ? t.linksSecretSet : t.linksSecretMissing;
    const secretCls = link && link.admin_secret_set ? 'ok' : 'warn';
    return '<div class="item" style="display:flex;flex-direction:row;flex-wrap:wrap;align-items:center;gap:10px;padding:10px 12px">'
      + '<div style="min-width:0;flex:1">'
      + '<div style="font-weight:700;font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + escapeHtml(maclawsrvLinkNameOf(link)) + '</div>'
      + '<div class="item-meta" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' + escapeHtml(String(link && link.base_url || '')) + '</div>'
      + '</div>'
      + '<span class="badge ' + secretCls + '">' + escapeHtml(secret) + '</span>'
      + '<button type="button" class="btn-ghost" style="min-height:30px;height:30px;padding:0 10px;font-size:11px" onclick="editMaclawsrvLink(&quot;' + escapeHtml(id) + '&quot;)">' + escapeHtml(t.linksEdit) + '</button>'
      + '<button type="button" class="btn-danger" style="min-height:30px;height:30px;padding:0 10px;font-size:11px" onclick="deleteMaclawsrvLink(&quot;' + escapeHtml(id) + '&quot;)">' + escapeHtml(t.linksDelete) + '</button>'
      + '</div>';
  }).join('');
}

function editMaclawsrvLink(id) {
  const link = (maclawsrvLinkList || []).filter(function(item) { return item && item.id === id; })[0];
  if (!link) return;
  maclawsrvLinkEditID = link.id;
  const name = document.getElementById('maclawsrvLinkName');
  const url = document.getElementById('maclawsrvLinkUrl');
  const secret = document.getElementById('maclawsrvLinkSecret');
  if (name) name.value = link.name || '';
  if (url) url.value = link.base_url || '';
  if (secret) secret.value = '';
  applyMaclawsrvLinksI18n();
  if (name) name.focus();
}

function cancelMaclawsrvLinkEdit() {
  maclawsrvLinkEditID = '';
  ['maclawsrvLinkName', 'maclawsrvLinkUrl', 'maclawsrvLinkSecret'].forEach(function(id) {
    const el = document.getElementById(id);
    if (el) el.value = '';
  });
  applyMaclawsrvLinksI18n();
}

async function saveMaclawsrvLink() {
  if (!canManageMaclawsrv()) return;
  const t = maclawsrvText();
  const urlEl = document.getElementById('maclawsrvLinkUrl');
  const base = String(urlEl && urlEl.value || '').trim();
  if (!base) {
    if (typeof showToast === 'function') showToast(t.needUrl, 'error');
    return;
  }
  if (!maclawsrvUrlOk(base)) {
    if (typeof showToast === 'function') showToast(t.badUrl, 'error');
    return;
  }
  const nameEl = document.getElementById('maclawsrvLinkName');
  const body = {
    id: maclawsrvLinkEditID,
    name: String(nameEl && nameEl.value || '').trim(),
    base_url: base
  };
  const secretEl = document.getElementById('maclawsrvLinkSecret');
  const secret = String(secretEl && secretEl.value || '').trim();
  if (secret !== '') body.admin_secret = secret;
  const button = document.getElementById('maclawsrvLinkSaveBtn');
  if (button) button.disabled = true;
  try {
    await api('/api/admin/bots/srv-links', { method: 'PUT', body: JSON.stringify(body) });
    cancelMaclawsrvLinkEdit();
    await loadMaclawsrvConnection();
    if (typeof showToast === 'function') showToast(t.linksSaved, 'success');
  } catch (err) {
    const msg = t.saveFailed.replace('{error}', err.message);
    if (typeof showToast === 'function') showToast(msg, 'error');
  } finally {
    if (button) button.disabled = false;
  }
}

async function deleteMaclawsrvLink(id) {
  if (!canManageMaclawsrv()) return;
  const t = maclawsrvText();
  const link = (maclawsrvLinkList || []).filter(function(item) { return item && item.id === id; })[0];
  if (!confirm(t.linksConfirmDelete.replace('{name}', maclawsrvLinkNameOf(link || { id: id })))) return;
  try {
    await api('/api/admin/bots/srv-links/' + encodeURIComponent(id), { method: 'DELETE' });
    if (maclawsrvLinkEditID === id) cancelMaclawsrvLinkEdit();
    await loadMaclawsrvConnection();
    if (typeof showToast === 'function') showToast(t.linksDeleted, 'success');
  } catch (err) {
    const msg = t.linksDeleteFailed.replace('{error}', err.message);
    if (typeof showToast === 'function') showToast(msg, 'error');
  }
}

// ---- maclawsrv Hub identity -------------------------------------------------
// A maclawsrv that registers with this Hub is told the Hub address and the
// desktop token automatically. The list shows what each one has, and the
// address and the token can be changed here.
//
// The rows lead with the state; the srv's own report only renders when it
// differs from the address the Hub handed out, since an agreeing report is
// the normal case. The editor below the list stays hidden until a row's
// edit button picks a srv.
//
// The desktop token is write-only: it is written to the srv and never shown
// again. A token of a node that already registered is copied by the Hub, so
// it does not travel through the browser.

let maclawsrvIdentityEditKey = '';
let maclawsrvIdentityItems = [];

function applyMaclawsrvIdentityI18n() {
  if (!document.getElementById('maclawsrvIdentityCard')) return;
  const t = maclawsrvText();
  const set = function(id, value) {
    const el = document.getElementById(id);
    if (el) el.textContent = value;
  };
  set('maclawsrvIdentityTitle', t.identityTitle);
  set('maclawsrvIdentityHint', t.identityHint);
  set('maclawsrvIdentityHubUrlLabel', t.identityHubUrlLabel);
  set('maclawsrvIdentityTokenLabel', t.identityTokenLabel);
  set('maclawsrvIdentityTokenHint', t.identityTokenHint);
  set('maclawsrvIdentityNodeTokenLabel', t.identityNodeTokenLabel);
  set('maclawsrvIdentityNodeTokenHint', t.identityNodeTokenHint);
  set('maclawsrvIdentityRestartLabel', t.identityRestartLabel);
  set('maclawsrvIdentitySaveBtn', t.identitySave);
  set('maclawsrvIdentityCancelBtn', t.identityCancel);
  set('maclawsrvIdentityReloadBtn', t.identityReload);
  const cancel = document.getElementById('maclawsrvIdentityCancelBtn');
  if (cancel) cancel.classList.toggle('hidden', !maclawsrvIdentityEditKey);
  // The editor only exists while a row is being edited: an always-visible
  // empty form reads as "fill this in first", and its save button then
  // answers "pick a maclawsrv first".
  const form = document.getElementById('maclawsrvIdentityForm');
  if (form) form.classList.toggle('hidden', !maclawsrvIdentityEditKey);
  const editing = document.getElementById('maclawsrvIdentityEditing');
  if (editing) {
    const row = (maclawsrvIdentityItems || []).filter(function (item) { return item && item.key === maclawsrvIdentityEditKey; })[0];
    editing.textContent = maclawsrvIdentityEditKey && row ? t.identityEditing.replace('{name}', maclawsrvIdentityName(row)) : '';
  }
}

// maclawsrvIdentityToast tells the operator what the save really did.
// The Hub answers with the delivery state: the change is stored even when
// the srv could not be reached, so a blanket "saved" would hide a delivery
// that did not happen.
function maclawsrvIdentityToast(data, t) {
  if (typeof showToast !== 'function') return;
  const state = String(data && data.state || '');
  if (state === 'delivered') {
    showToast(t.identitySaved, 'success');
    return;
  }
  if (state === 'pending') {
    showToast(t.identitySavePending, 'warn');
    return;
  }
  if (state === 'failed') {
    const reason = String(data && data.last_error || '') || t.identityStateFailed;
    showToast(t.identitySaveFailed.replace('{error}', reason), 'error');
    return;
  }
  // An older Hub answers without a state: the save itself is what matters.
  showToast(t.identitySaved, 'success');
}

function maclawsrvIdentityName(item) {
  const name = String(item && item.name || '').trim();
  if (name) return name;
  const kind = String(item && item.kind || '').trim();
  const t = maclawsrvText();
  if (kind === 'public') return t.identityKindPublic;
  if (kind === 'node') return t.identityKindNode;
  if (kind === 'link') return t.identityKindLink;
  const base = String(item && item.base_url || '').trim();
  const id = String(item && item.id || '').trim();
  const key = String(item && item.key || '').trim();
  return name || base || id || key;
}

function maclawsrvIdentityStateText(item) {
  const t = maclawsrvText();
  const state = String(item && item.state || '');
  if (state === 'delivered') return t.identityStateDelivered;
  if (state === 'failed') return t.identityStateFailed;
  if (state === 'pending') return t.identityStatePending;
  return t.identityStateUnset;
}

// maclawsrvIdentityKind is the short tag naming what kind of srv the row
// is; an unknown kind renders no tag at all.
function maclawsrvIdentityKind(item) {
  const t = maclawsrvText();
  const kind = String(item && item.kind || '');
  if (kind === 'public') return t.identityKindPublic;
  if (kind === 'node') return t.identityKindNode;
  if (kind === 'link') return t.identityKindLink;
  return '';
}

function maclawsrvIdentityStateClass(item) {
  const state = String(item && item.state || '');
  if (state === 'delivered') return 'ok';
  if (state === 'failed') return 'danger';
  return 'warn';
}

function renderMaclawsrvIdentities(items) {
  const list = document.getElementById('maclawsrvIdentityList');
  if (!list) return;
  const t = maclawsrvText();
  const rows = Array.isArray(items) ? items : [];
  maclawsrvIdentityItems = rows;
  if (maclawsrvIdentityEditKey && !rows.some(function (row) { return row && row.key === maclawsrvIdentityEditKey; })) {
    cancelMaclawsrvIdentityEdit();
  }
  if (!rows.length) {
    list.innerHTML = '<div class="item-meta">' + escapeHtml(t.identityEmpty) + '</div>';
    return;
  }
  list.innerHTML = rows.map(function (row) {
    const key = String(row && row.key || '');
    const hub = String(row && row.hub_url || '');
    const token = row && row.desktop_api_token_set ? t.identityTokenSet : t.identityTokenMissing;
    const error = String(row && row.last_error || '');
    // The srv's own report only matters when it differs from the address the
    // Hub handed out: that mismatch is the wrong pairing this panel exposes.
    // An agreeing report is the normal case and renders no line.
    const reported = String(row && row.reported_hub_url || '').trim().replace(/\/+$/, '');
    const stored = hub.trim().replace(/\/+$/, '');
    const kind = maclawsrvIdentityKind(row);
    const name = maclawsrvIdentityName(row);
    // An unnamed row's name already falls back to the kind label, so the
    // tag would only repeat it.
    const kindTag = kind && name !== kind
      ? '<span class="msrv-id-kind">' + escapeHtml(kind) + '</span>'
      : '';
    return '<div class="msrv-id-row" data-state="' + escapeHtml(String(row && row.state || '')) + '">'
      + '<div class="msrv-id-main">'
      + '<div class="msrv-id-name"><span class="msrv-id-title">' + escapeHtml(name) + '</span>'
      + kindTag
      + '</div>'
      + '<div class="msrv-id-meta msrv-id-url">' + escapeHtml(String(row && row.base_url || '')) + '</div>'
      + '<div class="msrv-id-meta">' + (hub
        ? escapeHtml(t.identityHubLine.replace('{url}', hub))
        : '<span class="msrv-id-unset">' + escapeHtml(t.identityHubLine.replace('{url}', t.identityHubUnset)) + '</span>')
      + '</div>'
      + (error ? '<div class="msrv-id-meta msrv-id-error">' + escapeHtml(error) + '</div>' : '')
      + (reported && stored && reported !== stored ? '<div class="msrv-id-meta msrv-id-mismatch">' + escapeHtml(t.identityMismatch.replace('{reported}', reported)) + '</div>' : '')
      + '</div>'
      + '<div class="msrv-id-side">'
      + '<div class="msrv-id-chips">'
      + '<span class="badge ' + maclawsrvIdentityStateClass(row) + ' msrv-id-pill">' + escapeHtml(maclawsrvIdentityStateText(row)) + '</span>'
      + '<span class="badge ' + (row && row.desktop_api_token_set ? 'ok' : 'warn') + ' msrv-id-pill">' + escapeHtml(token) + '</span>'
      + '</div>'
      + '<div class="msrv-id-actions">'
      + '<button type="button" class="btn-ghost" onclick="pushMaclawsrvIdentity(&quot;' + escapeHtml(key) + '&quot;)">' + escapeHtml(t.identityPush) + '</button>'
      + '<button type="button" class="btn-ghost" onclick="editMaclawsrvIdentity(&quot;' + escapeHtml(key) + '&quot;)">' + escapeHtml(t.identityEdit) + '</button>'
      + '</div>'
      + '</div>'
      + '</div>';
  }).join('');
}

function fillMaclawsrvIdentityNodeOptions() {
  const select = document.getElementById('maclawsrvIdentityNodeToken');
  if (!select) return;
  const t = maclawsrvText();
  const rows = (maclawsrvIdentityItems || []).filter(function (item) {
    return item && item.kind === 'node' && item.desktop_api_token_set;
  });
  let html = '<option value="">' + escapeHtml(t.identityNodeTokenNone) + '</option>';
  rows.forEach(function (row) {
    html += '<option value="' + escapeHtml(String(row.id || '')) + '">' + escapeHtml(maclawsrvIdentityName(row)) + '</option>';
  });
  select.innerHTML = html;
}

async function loadMaclawsrvIdentities() {
  if (!canManageMaclawsrv()) return null;
  applyMaclawsrvIdentityI18n();
  const status = document.getElementById('maclawsrvIdentityStatus');
  try {
    const data = await api('/api/admin/bots/srv-identity');
    const items = data && data.items ? data.items : [];
    renderMaclawsrvIdentities(items);
    if (status) status.textContent = '';
    return items;
  } catch (err) {
    const msg = maclawsrvText().identityLoadFailed.replace('{error}', err.message);
    if (status) status.textContent = msg;
    if (typeof showToast === 'function') showToast(msg, 'error');
    return null;
  }
}

function editMaclawsrvIdentity(key) {
  const row = (maclawsrvIdentityItems || []).filter(function (item) { return item && item.key === key; })[0];
  if (!row) return;
  maclawsrvIdentityEditKey = key;
  const hub = document.getElementById('maclawsrvIdentityHubUrl');
  const token = document.getElementById('maclawsrvIdentityToken');
  const restart = document.getElementById('maclawsrvIdentityRestart');
  if (hub) hub.value = row.hub_url || '';
  if (token) token.value = '';
  if (restart) restart.checked = false;
  applyMaclawsrvIdentityI18n();
  fillMaclawsrvIdentityNodeOptions();
  if (hub) hub.focus();
}

function cancelMaclawsrvIdentityEdit() {
  maclawsrvIdentityEditKey = '';
  ['maclawsrvIdentityHubUrl', 'maclawsrvIdentityToken', 'maclawsrvIdentityNodeToken'].forEach(function (id) {
    const el = document.getElementById(id);
    if (el) el.value = '';
  });
  const restart = document.getElementById('maclawsrvIdentityRestart');
  if (restart) restart.checked = false;
  applyMaclawsrvIdentityI18n();
}

async function saveMaclawsrvIdentity() {
  if (!canManageMaclawsrv()) return;
  const t = maclawsrvText();
  const key = maclawsrvIdentityEditKey;
  if (!key) {
    if (typeof showToast === 'function') showToast(t.identityPickFirst, 'error');
    return;
  }
  const hubEl = document.getElementById('maclawsrvIdentityHubUrl');
  const hub = String(hubEl && hubEl.value || '').trim().replace(/\/+$/, '');
  if (!hub) {
    if (typeof showToast === 'function') showToast(t.identityNeedUrl, 'error');
    return;
  }
  if (!maclawsrvUrlOk(hub)) {
    if (typeof showToast === 'function') showToast(t.identityBadUrl, 'error');
    return;
  }
  const body = { key: key, hub_url: hub };
  const tokenEl = document.getElementById('maclawsrvIdentityToken');
  const token = String(tokenEl && tokenEl.value || '').trim();
  if (token !== '') body.desktop_api_token = token;
  const nodeEl = document.getElementById('maclawsrvIdentityNodeToken');
  const node = String(nodeEl && nodeEl.value || '').trim();
  if (node !== '') body.copy_token_from_node = node;
  const restartEl = document.getElementById('maclawsrvIdentityRestart');
  body.restart = !!(restartEl && restartEl.checked);
  const button = document.getElementById('maclawsrvIdentitySaveBtn');
  if (button) button.disabled = true;
  try {
    const data = await api('/api/admin/bots/srv-identity', { method: 'PUT', body: JSON.stringify(body) });
    cancelMaclawsrvIdentityEdit();
    await loadMaclawsrvIdentities();
    maclawsrvIdentityToast(data, t);
  } catch (err) {
    const msg = t.identityPushFailed.replace('{error}', err.message);
    if (typeof showToast === 'function') showToast(msg, 'error');
    await loadMaclawsrvIdentities();
  } finally {
    if (button) button.disabled = false;
  }
}

async function pushMaclawsrvIdentity(key) {
  if (!canManageMaclawsrv()) return;
  const t = maclawsrvText();
  const row = (maclawsrvIdentityItems || []).filter(function (item) { return item && item.key === key; })[0];
  if (!row) return;
  if (!confirm(t.identityConfirmPush.replace('{name}', maclawsrvIdentityName(row)))) return;
  try {
    const data = await api('/api/admin/bots/srv-identity', { method: 'PUT', body: JSON.stringify({ key: key }) });
    await loadMaclawsrvIdentities();
    maclawsrvIdentityToast(data, t);
  } catch (err) {
    const msg = t.identityPushFailed.replace('{error}', err.message);
    if (typeof showToast === 'function') showToast(msg, 'error');
    await loadMaclawsrvIdentities();
  }
}
