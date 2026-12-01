// Plugin catalog category. Chinese copy is escaped so the admin script stays ASCII.
(function () {
  function text(key) {
    var zh = currentLang === 'zh';
    var table = {
      title: zh ? '\u63d2\u4ef6' : 'Plugins',
      queue: zh ? '\u63d0\u4ea4\u961f\u5217' : 'Submission queue',
      upload: zh ? '\u4e0a\u4f20\u6e90\u7801\u5305' : 'Upload source zip',
      list: zh ? '\u4e0a\u67b6' : 'List',
      reject: zh ? '\u62d2\u7edd' : 'Reject',
      price: zh ? '\u4ef7\u683c' : 'Price',
      name: zh ? '\u540d\u79f0' : 'Name',
      empty: zh ? '\u8fd8\u6ca1\u6709\u63d0\u4ea4' : 'No submissions',
      hash: zh ? '\u54c8\u5e0c' : 'Hash',
      permissions: zh ? '\u9ad8\u7ea7\u6743\u9650' : 'Advanced permissions'
    };
    return table[key] || key;
  }

  var advanced = ['prompt.append', 'tool.deny', 'tool.rewrite_args', 'tool.rewrite_result', 'session.context', 'coding.tools'];

  function esc(value) {
    return String(value == null ? '' : value).replace(/[&<>"']/g, function (ch) {
      return ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch];
    });
  }

  async function fileBase64(file) {
    var data = await file.arrayBuffer();
    var bytes = new Uint8Array(data);
    var bin = '';
    for (var i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin);
  }

  function renderQueue(items) {
    var root = document.getElementById('pluginSubmissionList');
    if (!root) return;
    if (!items.length) {
      root.innerHTML = '<div class="hint">' + esc(text('empty')) + '</div>';
      return;
    }
    root.innerHTML = items.map(function (item) {
      var declared = Array.isArray(item.declared_permissions) ? item.declared_permissions : [];
      var checks = advanced.map(function (name) {
        var on = declared.indexOf(name) >= 0 ? ' checked' : '';
        return '<label><input type="checkbox" data-plugin-perm="' + esc(name) + '"' + on + '> ' + esc(name) + '</label>';
      }).join(' ');
      return '<div class="item" data-plugin-submission="' + esc(item.id) + '">' +
        '<div class="item-title">' + esc(item.name) + ' ' + esc(item.version) + ' <span class="badge">' + esc(item.status) + '</span></div>' +
        '<div class="item-meta">' + esc(text('hash')) + ' ' + esc(item.package_sha256) + '</div>' +
        '<div class="item-meta">' + esc(text('permissions')) + '</div>' +
        '<div>' + checks + '</div>' +
        '<div class="actions"><button type="button" data-plugin-action="list">' + esc(text('list')) + '</button>' +
        '<button type="button" data-plugin-action="reject">' + esc(text('reject')) + '</button></div></div>';
    }).join('');
  }

  async function loadPluginCatalogAdmin() {
    var view = document.getElementById('catalogSubViewPlugin');
    if (!view) return;
    if (!view.dataset.ready) {
      view.dataset.ready = '1';
      view.innerHTML = '<h3 id="pluginCatalogTitle"></h3>' +
        '<div class="item"><div class="item-title" id="pluginUploadTitle"></div>' +
        '<div class="grid2"><label>' + esc(text('name')) + ' <input id="pluginUploadName"></label>' +
        '<label>' + esc(text('price')) + ' <input id="pluginUploadPrice" type="number" value="0"></label></div>' +
        '<label>pricing <select id="pluginUploadPricing"><option>free</option><option>paid</option><option>subscription</option><option>freemium</option></select></label>' +
        '<input id="pluginUploadFile" type="file" accept=".zip,application/zip">' +
        '<button type="button" id="pluginUploadButton"></button></div>' +
        '<h4 id="pluginQueueTitle"></h4><div id="pluginSubmissionList" class="list"></div>';
      document.getElementById('pluginUploadButton').addEventListener('click', uploadPluginCatalog);
      document.getElementById('pluginSubmissionList').addEventListener('click', onQueueClick);
    }
    document.getElementById('pluginCatalogTitle').textContent = text('title');
    document.getElementById('pluginUploadTitle').textContent = text('upload');
    document.getElementById('pluginUploadButton').textContent = text('upload');
    document.getElementById('pluginQueueTitle').textContent = text('queue');
    var data = await api('/api/admin/plugin-submissions');
    renderQueue(Array.isArray(data.items) ? data.items : []);
  }

  async function uploadPluginCatalog() {
    var file = document.getElementById('pluginUploadFile').files[0];
    if (!file) return;
    var body = {
      name: document.getElementById('pluginUploadName').value.trim(),
      pricing: document.getElementById('pluginUploadPricing').value,
      price: Number(document.getElementById('pluginUploadPrice').value || '0'),
      package_zip_base64: await fileBase64(file),
      approved_permissions: []
    };
    await api('/api/admin/plugin-catalog', { method: 'POST', body: JSON.stringify(body) });
    await loadPluginCatalogAdmin();
  }

  async function onQueueClick(event) {
    var button = event.target.closest('[data-plugin-action]');
    if (!button) return;
    var card = button.closest('[data-plugin-submission]');
    var names = [];
    card.querySelectorAll('[data-plugin-perm]:checked').forEach(function (box) { names.push(box.getAttribute('data-plugin-perm')); });
    await api('/api/admin/plugin-submissions/' + encodeURIComponent(card.getAttribute('data-plugin-submission')) + '/review', {
      method: 'POST',
      body: JSON.stringify({ action: button.getAttribute('data-plugin-action'), reason: button.getAttribute('data-plugin-action'), approved_permissions: names })
    });
    await loadPluginCatalogAdmin();
  }

  window.loadPluginCatalogAdmin = loadPluginCatalogAdmin;
})();
