// Create-task banner links. Hub and HubCenter each load this file.
// The two copies must stay identical:
//   hub/web/admin/create-task-nav.js
//   hubcenter/web/admin/assets/js/create-task-nav.js
// A create-task link is maclaw://nav/create-task plus a canonical query.
// The bare id is not a page. Query escaping matches Go net/url.Values.Encode.

var notifTaskWizardEsc = null;

function notifQueryEscape(value) {
  return encodeURIComponent(String(value))
    .replace(/[!'()*]/g, function(ch) {
      return '%' + ch.charCodeAt(0).toString(16).toUpperCase();
    })
    .replace(/%20/g, '+');
}

function notifQueryUnescape(value) {
  try {
    return decodeURIComponent(String(value).replace(/\+/g, '%20'));
  } catch (err) {
    return null;
  }
}

function notifRuneCount(value) {
  return Array.from(String(value)).length;
}

function notifHasControl(value) {
  var text = String(value);
  for (var i = 0; i < text.length; i++) {
    var code = text.charCodeAt(i);
    if (code < 32 || code === 127) return true;
  }
  return false;
}

function notifHostOK(host) {
  if (!host || notifHasControl(host) || /\s/.test(host) || host.indexOf('://') >= 0) return false;
  return !/[\/@?#\\]/.test(host);
}

function notifTaskPort(raw) {
  var text = String(raw || '');
  if (!/^[0-9]+$/.test(text)) return 0;
  var port = parseInt(text, 10);
  if (!isFinite(port) || port < 1 || port > 65535) return 0;
  return port;
}

function notifTaskSpec(fields) {
  var place = String(fields.place || '').trim().toLowerCase();
  var type = String(fields.type || '').trim().toLowerCase();
  var command = String(fields.command == null ? fields.cmd || '' : fields.command).trim();
  if (place !== 'local' && place !== 'cloud' && place !== 'remote') return null;
  if (type !== 'chat' && type !== 'coding') return null;
  if (!command || notifHasControl(command)) return null;
  var spec = {
    place: place,
    type: type,
    command: command,
    host: '',
    port: 0,
    user: '',
    password: '',
    workDir: ''
  };
  if (place !== 'remote') return spec;
  if (type !== 'coding') return null;
  spec.host = String(fields.host || '').trim();
  spec.user = String(fields.user || '').trim();
  spec.password = String(fields.password == null ? fields.pass || '' : fields.password).trim();
  spec.workDir = String(fields.workDir == null ? fields.dir || '' : fields.workDir).trim();
  spec.port = notifTaskPort(String(fields.port || '').trim());
  if (!spec.port || !spec.host || !spec.user || !spec.password || !spec.workDir) return null;
  if (!notifHostOK(spec.host) || notifHasControl(spec.user) || notifHasControl(spec.password) || notifHasControl(spec.workDir)) return null;
  return spec;
}

function notifParseCreateTaskLink(raw) {
  var text = String(raw || '').trim();
  if (!text || text.indexOf(';') >= 0) return null;
  var match = text.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):\/\/([^/?#]*)([^?#]*)(\?[^#]*)?(#.*)?$/);
  if (!match) return null;
  if (match[1].toLowerCase() !== 'maclaw') return null;
  var authority = match[2];
  if (!authority || authority.indexOf('@') >= 0 || authority.toLowerCase() !== 'nav') return null;
  var path = match[3].replace(/^\/+|\/+$/g, '').toLowerCase();
  if (path !== 'create-task') return null;
  if (match[5]) return null;
  var query = match[4] ? match[4].slice(1) : '';
  if (!query) return null;
  var parts = query.split('&');
  var fields = {};
  var seen = {};
  for (var i = 0; i < parts.length; i++) {
    var part = parts[i];
    var eq = part.indexOf('=');
    if (!part || eq <= 0) return null;
    var key = notifQueryUnescape(part.slice(0, eq));
    var value = notifQueryUnescape(part.slice(eq + 1));
    if (key == null || value == null || value === '') return null;
    key = String(key).trim().toLowerCase();
    if (!key || seen[key]) return null;
    seen[key] = true;
    fields[key] = value;
  }
  var allowed = { place: 1, type: 1, cmd: 1 };
  if (String(fields.place || '').trim().toLowerCase() === 'remote') {
    allowed.host = 1;
    allowed.port = 1;
    allowed.user = 1;
    allowed.pass = 1;
    allowed.dir = 1;
  }
  for (var name in seen) {
    if (!allowed[name]) return null;
  }
  return notifTaskSpec({
    place: fields.place,
    type: fields.type,
    command: fields.cmd,
    host: fields.host,
    port: fields.port,
    user: fields.user,
    password: fields.pass,
    workDir: fields.dir
  });
}

function notifFormatCreateTaskLink(spec) {
  var task = notifTaskSpec(spec || {});
  if (!task) return '';
  var pairs = [
    ['cmd', task.command],
    ['place', task.place],
    ['type', task.type]
  ];
  if (task.place === 'remote') {
    pairs.push(['dir', task.workDir]);
    pairs.push(['host', task.host]);
    pairs.push(['pass', task.password]);
    pairs.push(['port', String(task.port)]);
    pairs.push(['user', task.user]);
  }
  pairs.sort(function(a, b) {
    if (a[0] < b[0]) return -1;
    if (a[0] > b[0]) return 1;
    return 0;
  });
  var query = pairs.map(function(pair) {
    return notifQueryEscape(pair[0]) + '=' + notifQueryEscape(pair[1]);
  }).join('&');
  var url = 'maclaw://nav/create-task?' + query;
  if (notifRuneCount(url) > 500) return '';
  return url;
}

function notifTaskText(key) {
  if (typeof tr === 'function') return tr(key);
  return key;
}

function notifTaskHTML(value) {
  if (typeof escapeHtml === 'function') return escapeHtml(value);
  return String(value == null ? '' : value)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function notifSetCreateTaskEditVisible(on) {
  var button = document.getElementById('notifTaskWizardEdit');
  if (!button) return;
  button.style.display = on ? '' : 'none';
}

function notifCloseCreateTaskWizard() {
  if (notifTaskWizardEsc) {
    document.removeEventListener('keydown', notifTaskWizardEsc);
    notifTaskWizardEsc = null;
  }
  var existing = document.getElementById('notifTaskWizard');
  if (existing && existing.parentNode) existing.parentNode.removeChild(existing);
}

function notifTaskSteps(place) {
  if (place === 'remote') return ['place', 'server', 'command'];
  return ['place', 'type', 'command'];
}

function notifReadTaskPlace() {
  var picked = document.querySelector('input[name="notifTaskPlace"]:checked');
  return picked ? picked.value : '';
}

function notifReadTaskType() {
  var picked = document.querySelector('input[name="notifTaskType"]:checked');
  return picked ? picked.value : '';
}

function notifReadTaskSpec() {
  var place = notifReadTaskPlace();
  var type = place === 'remote' ? 'coding' : notifReadTaskType();
  return {
    place: place,
    type: type,
    command: (document.getElementById('notifTaskCommand') || {}).value || '',
    host: (document.getElementById('notifTaskHost') || {}).value || '',
    port: (document.getElementById('notifTaskPort') || {}).value || '',
    user: (document.getElementById('notifTaskUser') || {}).value || '',
    password: (document.getElementById('notifTaskPass') || {}).value || '',
    workDir: (document.getElementById('notifTaskDir') || {}).value || ''
  };
}

function notifTaskStepProblem(step, spec) {
  if (step === 'place') {
    if (spec.place !== 'local' && spec.place !== 'cloud' && spec.place !== 'remote') return 'notifTaskRequired';
    return '';
  }
  if (step === 'type') {
    if (spec.type !== 'chat' && spec.type !== 'coding') return 'notifTaskRequired';
    return '';
  }
  if (step === 'server') {
    var host = String(spec.host || '').trim();
    var user = String(spec.user || '').trim();
    var pass = String(spec.password || '').trim();
    var dir = String(spec.workDir || '').trim();
    var portText = String(spec.port || '').trim();
    if (!host || !user || !pass || !dir || !portText) return 'notifTaskRequired';
    if (!notifHostOK(host) || notifHasControl(user) || notifHasControl(pass) || notifHasControl(dir)) return 'notifTaskRequired';
    if (!notifTaskPort(portText)) return 'notifTaskBadPort';
    return '';
  }
  var command = String(spec.command || '').trim();
  if (!command) return 'notifTaskRequired';
  if (notifHasControl(command)) return 'notifTaskOneLine';
  if (!notifFormatCreateTaskLink(spec)) return 'notifTaskTooLong';
  return '';
}

function notifOpenCreateTaskWizard(options) {
  options = options || {};
  notifCloseCreateTaskWizard();
  var initial = options.spec || {};
  var place = initial.place || 'local';
  if (place !== 'local' && place !== 'cloud' && place !== 'remote') place = 'local';
  var type = place === 'remote' ? 'coding' : (initial.type || 'chat');
  if (type !== 'chat' && type !== 'coding') type = 'chat';
  var root = document.createElement('div');
  root.id = 'notifTaskWizard';
  root.setAttribute('role', 'dialog');
  root.setAttribute('aria-modal', 'true');
  root.style.cssText = 'position:fixed;inset:0;z-index:100000;background:rgba(15,23,42,.45);display:flex;align-items:center;justify-content:center;padding:16px;';
  var card = document.createElement('div');
  card.style.cssText = 'background:#fff;color:#0f172a;width:440px;max-width:100%;border-radius:12px;padding:20px;box-shadow:0 16px 40px rgba(0,0,0,.2);font:14px/1.45 sans-serif;';
  card.addEventListener('click', function(event) { event.stopPropagation(); });
  root.addEventListener('click', function() { finish(false); });
  card.innerHTML = ''
    + '<h2 id="notifTaskWizardTitle" style="margin:0 0 12px;font-size:18px;">' + notifTaskHTML(notifTaskText('notifNavCreateTask')) + '</h2>'
    + '<div id="notifTaskStepPlace">'
    + '<p style="margin:0 0 8px;">' + notifTaskHTML(notifTaskText('notifTaskWhere')) + '</p>'
    + '<label style="display:block;margin:4px 0;"><input id="notifTaskPlaceLocal" type="radio" name="notifTaskPlace" value="local"' + (place === 'local' ? ' checked' : '') + '> ' + notifTaskHTML(notifTaskText('notifTaskPlaceLocal')) + '</label>'
    + '<label style="display:block;margin:4px 0;"><input id="notifTaskPlaceCloud" type="radio" name="notifTaskPlace" value="cloud"' + (place === 'cloud' ? ' checked' : '') + '> ' + notifTaskHTML(notifTaskText('notifTaskPlaceCloud')) + '</label>'
    + '<label style="display:block;margin:4px 0;"><input id="notifTaskPlaceRemote" type="radio" name="notifTaskPlace" value="remote"' + (place === 'remote' ? ' checked' : '') + '> ' + notifTaskHTML(notifTaskText('notifTaskPlaceRemote')) + '</label>'
    + '</div>'
    + '<div id="notifTaskStepType" style="display:none">'
    + '<p style="margin:0 0 8px;">' + notifTaskHTML(notifTaskText('notifTaskStepType')) + '</p>'
    + '<label style="display:block;margin:4px 0;"><input id="notifTaskTypeChat" type="radio" name="notifTaskType" value="chat"' + (type === 'chat' ? ' checked' : '') + '> ' + notifTaskHTML(notifTaskText('notifTaskTypeChat')) + '</label>'
    + '<label style="display:block;margin:4px 0;"><input id="notifTaskTypeCoding" type="radio" name="notifTaskType" value="coding"' + (type === 'coding' ? ' checked' : '') + '> ' + notifTaskHTML(notifTaskText('notifTaskTypeCoding')) + '</label>'
    + '</div>'
    + '<div id="notifTaskStepServer" style="display:none">'
    + '<p style="margin:0 0 8px;">' + notifTaskHTML(notifTaskText('notifTaskRemoteNote')) + '</p>'
    + '<label style="display:block;margin:8px 0 4px;">' + notifTaskHTML(notifTaskText('notifTaskHost')) + '</label>'
    + '<input id="notifTaskHost" style="width:100%;box-sizing:border-box;" value="' + notifTaskHTML(initial.host || '') + '">'
    + '<label style="display:block;margin:8px 0 4px;">' + notifTaskHTML(notifTaskText('notifTaskPort')) + '</label>'
    + '<input id="notifTaskPort" inputmode="numeric" style="width:100%;box-sizing:border-box;" value="' + notifTaskHTML(initial.port ? String(initial.port) : '22') + '">'
    + '<label style="display:block;margin:8px 0 4px;">' + notifTaskHTML(notifTaskText('notifTaskUser')) + '</label>'
    + '<input id="notifTaskUser" style="width:100%;box-sizing:border-box;" value="' + notifTaskHTML(initial.user || '') + '">'
    + '<label style="display:block;margin:8px 0 4px;">' + notifTaskHTML(notifTaskText('notifTaskPass')) + '</label>'
    + '<input id="notifTaskPass" type="password" name="notif-task-pass" autocomplete="new-password" style="width:100%;box-sizing:border-box;" value="' + notifTaskHTML(initial.password || '') + '">'
    + '<p style="margin:6px 0 0;color:#475569;">' + notifTaskHTML(notifTaskText('notifTaskPassHint')) + '</p>'
    + '<label style="display:block;margin:8px 0 4px;">' + notifTaskHTML(notifTaskText('notifTaskDir')) + '</label>'
    + '<input id="notifTaskDir" style="width:100%;box-sizing:border-box;" value="' + notifTaskHTML(initial.workDir || '') + '">'
    + '</div>'
    + '<div id="notifTaskStepCommand" style="display:none">'
    + '<p style="margin:0 0 8px;">' + notifTaskHTML(notifTaskText('notifTaskStepCommand')) + '</p>'
    + '<textarea id="notifTaskCommand" rows="4" style="width:100%;box-sizing:border-box;">' + notifTaskHTML(initial.command || '') + '</textarea>'
    + '<p style="margin:6px 0 0;color:#475569;">' + notifTaskHTML(notifTaskText('notifTaskCommandHint')) + '</p>'
    + '<p id="notifTaskLocalCodingHint" style="display:none;margin:6px 0 0;color:#475569;">' + notifTaskHTML(notifTaskText('notifTaskLocalCodingHint')) + '</p>'
    + '</div>'
    + '<p id="notifTaskWizardError" style="min-height:1.2em;margin:10px 0;color:#b91c1c;"></p>'
    + '<div style="display:flex;justify-content:flex-end;gap:8px;">'
    + '<button type="button" id="notifTaskWizardCancel">' + notifTaskHTML(notifTaskText('notifTaskCancel')) + '</button>'
    + '<button type="button" id="notifTaskWizardBack">' + notifTaskHTML(notifTaskText('notifTaskBack')) + '</button>'
    + '<button type="button" id="notifTaskWizardNext">' + notifTaskHTML(notifTaskText('notifTaskNext')) + '</button>'
    + '</div>';
  root.appendChild(card);
  document.body.appendChild(root);
  var step = 'place';

  function show(next) {
    step = next;
    ['place', 'type', 'server', 'command'].forEach(function(name) {
      var panel = document.getElementById('notifTaskStep' + name.charAt(0).toUpperCase() + name.slice(1));
      if (panel) panel.style.display = name === step ? '' : 'none';
    });
    var back = document.getElementById('notifTaskWizardBack');
    if (back) back.style.visibility = step === 'place' ? 'hidden' : 'visible';
    var nextButton = document.getElementById('notifTaskWizardNext');
    if (nextButton) nextButton.textContent = step === 'command' ? notifTaskText('notifTaskDone') : notifTaskText('notifTaskNext');
    var hint = document.getElementById('notifTaskLocalCodingHint');
    if (hint) {
      var spec = notifReadTaskSpec();
      hint.style.display = step === 'command' && spec.place === 'local' && spec.type === 'coding' ? '' : 'none';
    }
    var error = document.getElementById('notifTaskWizardError');
    if (error) error.textContent = '';
  }

  function finish(ok) {
    var url = '';
    if (ok) {
      var spec = notifReadTaskSpec();
      var problem = notifTaskStepProblem('command', spec);
      if (problem) {
        var error = document.getElementById('notifTaskWizardError');
        if (error) error.textContent = notifTaskText(problem);
        return;
      }
      url = notifFormatCreateTaskLink(spec);
      if (!url) {
        var tooLong = document.getElementById('notifTaskWizardError');
        if (tooLong) tooLong.textContent = notifTaskText('notifTaskTooLong');
        return;
      }
    }
    notifCloseCreateTaskWizard();
    if (ok && typeof options.onDone === 'function') options.onDone(url);
    else if (!ok && typeof options.onCancel === 'function') options.onCancel();
  }

  function forward() {
    var spec = notifReadTaskSpec();
    var problem = notifTaskStepProblem(step, spec);
    if (problem) {
      var error = document.getElementById('notifTaskWizardError');
      if (error) error.textContent = notifTaskText(problem);
      return;
    }
    if (step === 'command') {
      finish(true);
      return;
    }
    var steps = notifTaskSteps(spec.place);
    var index = steps.indexOf(step);
    show(steps[index + 1] || 'command');
  }

  function back() {
    var steps = notifTaskSteps(notifReadTaskPlace());
    var index = steps.indexOf(step);
    if (index <= 0) return;
    show(steps[index - 1]);
  }

  document.getElementById('notifTaskWizardNext').addEventListener('click', forward);
  document.getElementById('notifTaskWizardBack').addEventListener('click', back);
  document.getElementById('notifTaskWizardCancel').addEventListener('click', function() { finish(false); });
  notifTaskWizardEsc = function(event) {
    if (event.key === 'Escape') {
      event.preventDefault();
      finish(false);
    }
  };
  document.addEventListener('keydown', notifTaskWizardEsc);
  show('place');
}

function notifTaskFormEls() {
  return {
    sel: document.getElementById('notifInputGuiNav') || document.getElementById('notifGuiNavSelect'),
    input: document.getElementById('notifInputLinkUrl') || document.getElementById('notifLinkUrlInput')
  };
}

function notifHandleGuiNavChange(sel, input, featureID) {
  if (!sel || !input || typeof featureID !== 'function') return;
  var id = sel.value;
  if (id === 'create-task') {
    if (typeof notifOpenCreateTaskWizard !== 'function' || typeof notifParseCreateTaskLink !== 'function') return;
    if (!featureID(input.value)) input.dataset.customLink = input.value;
    var prev = sel.dataset.prev || '';
    notifOpenCreateTaskWizard({
      spec: notifParseCreateTaskLink(input.value),
      onCancel: function() {
        sel.value = prev;
        notifSetCreateTaskEditVisible(prev === 'create-task');
      },
      onDone: function(url) {
        input.value = url;
        input.readOnly = true;
        sel.value = 'create-task';
        sel.dataset.prev = 'create-task';
        notifSetCreateTaskEditVisible(true);
      }
    });
    return;
  }
  if (id) {
    if (!featureID(input.value)) input.dataset.customLink = input.value;
    input.value = 'maclaw://nav/' + id;
    input.readOnly = true;
    sel.dataset.prev = id;
    notifSetCreateTaskEditVisible(false);
    return;
  }
  input.readOnly = false;
  sel.dataset.prev = '';
  notifSetCreateTaskEditVisible(false);
  if (featureID(input.value)) {
    var saved = input.dataset.customLink || '';
    input.value = featureID(saved) ? '' : saved;
  }
}

function notifSyncGuiNavFromLink(sel, input, featureID) {
  if (!sel || !input || typeof featureID !== 'function') return;
  var original = String(input.value || '');
  var parsed = typeof notifParseCreateTaskLink === 'function' ? notifParseCreateTaskLink(original) : null;
  var formatted = parsed ? notifFormatCreateTaskLink(parsed) : '';
  if (parsed && formatted) {
    if (input.value !== formatted) input.value = formatted;
    if (sel.value !== 'create-task') sel.value = 'create-task';
    if (!input.readOnly) input.readOnly = true;
    sel.dataset.prev = 'create-task';
    notifSetCreateTaskEditVisible(true);
    return;
  }
  if (original.trim().toLowerCase().indexOf('maclaw://nav/create-task') === 0) {
    if (sel.value !== '') sel.value = '';
    if (input.readOnly) input.readOnly = false;
    notifSetCreateTaskEditVisible(false);
    return;
  }
  var id = featureID(original);
  if (id === 'create-task') id = '';
  if (sel.value !== id) sel.value = id;
  var lock = !!id;
  if (input.readOnly !== lock) input.readOnly = lock;
  notifSetCreateTaskEditVisible(false);
  if (!id) return;
  var canonical = 'maclaw://nav/' + id;
  if (input.value !== canonical) input.value = canonical;
  sel.dataset.prev = id;
}

function notifEditCreateTaskLink() {
  var els = notifTaskFormEls();
  if (!els.sel || !els.input || typeof notifParseCreateTaskLink !== 'function') return;
  var current = els.sel.value;
  notifOpenCreateTaskWizard({
    spec: notifParseCreateTaskLink(els.input.value),
    onCancel: function() {},
    onDone: function(url) {
      els.input.value = url;
      els.input.readOnly = true;
      els.sel.value = 'create-task';
      els.sel.dataset.prev = current || 'create-task';
      notifSetCreateTaskEditVisible(true);
    }
  });
}
