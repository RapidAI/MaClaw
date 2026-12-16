/* Localized display names for the built-in LLM service groups seeded by
   hub/internal/llmservice. The Name/Description are DB strings served
   verbatim by /api/admin/llm/services, so every admin language currently
   renders the seed spelling (e.g. the Chinese "MaClaw 官方服务组" on an
   English or Mongolian console). Translate them at render time by GROUP ID,
   but only while the stored value still equals one of the seed spellings —
   an operator rename always wins and is shown as stored.
   ASCII only: CJK lives here as \uXXXX escapes.
   Keep seedNames/seedDescs in sync with the Go constants:
   MaClawOfficialServiceGroupName + the EnsureBuiltinProvider description
   (hub/internal/llmservice/maclaw_builtin.go), SystemFreeServiceGroupName/Desc
   (system_free.go), DefaultModelServiceGroupName/Desc (registry.go). */
(function (global) {
  'use strict';

  var BUILTIN_GROUPS = {
    'maclaw_official_group': {
      nameKey: 'builtinOfficialGroupName',
      descKey: 'builtinOfficialGroupDesc',
      seedNames: ['MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4', 'MaClaw Official Service Group'],
      seedDescs: ['MaClaw \u5b98\u65b9 LLM \u670d\u52a1\uff0c\u901a\u8fc7 HubCenter \u63d0\u4f9b\u7b97\u529b']
    },
    'system-free': {
      nameKey: 'builtinSystemFreeGroupName',
      descKey: 'builtinSystemFreeGroupDesc',
      seedNames: ['System Free'],
      seedDescs: ['System free LLM service group for Hub/MaClawSrv server-side agents. Binding is enough; no recharge required.']
    },
    'default': {
      nameKey: 'builtinDefaultGroupName',
      descKey: 'builtinDefaultGroupDesc',
      seedNames: ['Default (No Model Access)'],
      seedDescs: ['Built-in fallback group with no model permissions.']
    }
  };

  var I18N = {
    en: {
      builtinOfficialGroupName: 'MaClaw Official Service Group',
      builtinOfficialGroupDesc: 'Official MaClaw LLM service. Compute is served through HubCenter.',
      builtinSystemFreeGroupName: 'System Free',
      builtinSystemFreeGroupDesc: 'System free LLM service group for Hub/MaClawSrv server-side agents. Binding is enough; no recharge required.',
      builtinDefaultGroupName: 'Default (No Model Access)',
      builtinDefaultGroupDesc: 'Built-in fallback group with no model permissions.',
      builtinOfficialProviderName: 'MaClaw Official'
    },
    zh: {
      builtinOfficialGroupName: 'MaClaw \u5b98\u65b9\u670d\u52a1\u7ec4',
      builtinOfficialGroupDesc: 'MaClaw \u5b98\u65b9 LLM \u670d\u52a1\uff0c\u901a\u8fc7 HubCenter \u63d0\u4f9b\u7b97\u529b',
      builtinSystemFreeGroupName: '\u7cfb\u7edf\u514d\u8d39\u670d\u52a1\u7ec4',
      builtinSystemFreeGroupDesc: '\u4f9b Hub/MaClawSrv \u670d\u52a1\u7aef\u667a\u80fd\u4f53\u4f7f\u7528\u7684\u7cfb\u7edf\u514d\u8d39 LLM \u670d\u52a1\u7ec4\u3002\u7ed1\u5b9a\u5373\u53ef\u7528\uff0c\u65e0\u9700\u5145\u503c\u3002',
      builtinDefaultGroupName: '\u9ed8\u8ba4\uff08\u65e0\u6a21\u578b\u6743\u9650\uff09',
      builtinDefaultGroupDesc: '\u5185\u7f6e\u515c\u5e95\u670d\u52a1\u7ec4\uff0c\u6ca1\u6709\u4efb\u4f55\u6a21\u578b\u6743\u9650\u3002',
      builtinOfficialProviderName: 'MaClaw \u5b98\u65b9'
    }
  };

  function text(key) {
    if (typeof global.hubDict === 'function') return global.hubDict('BUILTIN_GROUPS', I18N, key);
    var lang = global.currentLang === 'zh' ? 'zh' : 'en';
    return (I18N[lang] && I18N[lang][key]) || I18N.en[key] || key;
  }

  function meta(id) {
    return BUILTIN_GROUPS[String(id || '').trim().toLowerCase()] || null;
  }

  function seedMatches(value, seeds) {
    var clean = String(value || '').trim();
    if (!clean) return true; // empty falls back to the localized seed
    for (var i = 0; i < seeds.length; i++) {
      if (clean === seeds[i]) return true;
    }
    return false;
  }

  function displayName(group) {
    var m = meta(group && group.id);
    if (m && seedMatches(group && group.name, m.seedNames)) return text(m.nameKey);
    return String(group && group.name || '').trim() || String(group && group.id || '').trim();
  }

  function displayDescription(group) {
    var m = meta(group && group.id);
    if (m && seedMatches(group && group.description, m.seedDescs)) return text(m.descKey);
    return String(group && group.description || '').trim();
  }

  /* "id - name" composite used by the bindings/quick-pick option lists. */
  function optionLabel(group) {
    var id = String(group && group.id || '').trim();
    var name = displayName(group);
    return name && name !== id ? (id + ' - ' + name) : id;
  }

  function officialProviderName() {
    return text('builtinOfficialProviderName');
  }

  global.llmServiceGroupDisplayName = displayName;
  global.llmServiceGroupDisplayDescription = displayDescription;
  global.llmServiceGroupOptionLabel = optionLabel;
  global.llmServiceBuiltinOfficialProviderName = officialProviderName;
  global.llmServiceBuiltinGroupMeta = meta;
})(window);
