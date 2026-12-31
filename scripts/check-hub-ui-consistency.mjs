#!/usr/bin/env node
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, '..');
let failed = false;

function fail(msg) {
  console.error('[UI CONSISTENCY FAIL]', msg);
  failed = true;
}

function read(rel) {
  return fs.readFileSync(path.join(repoRoot, rel), 'utf8');
}

// 1. Byte-identical shared pro-ui.css across hub and hubcenter
const hubPro = read('hub/web/pro-ui.css');
const hcPro = read('hubcenter/web/pro-ui.css');
if (hubPro !== hcPro) {
  fail('hub/web/pro-ui.css and hubcenter/web/pro-ui.css are not byte-identical.');
}

// 2. Strict ASCII-only on shared pro-ui.css and Hub admin CSS
for (const rel of ['hub/web/pro-ui.css', 'hubcenter/web/pro-ui.css', 'hub/web/admin/professional.css']) {
  const txt = read(rel);
  for (let i = 0; i < txt.length; i++) {
    if (txt.charCodeAt(i) > 127) {
      fail(`${rel} contains non-ASCII char at offset ${i} (code ${txt.charCodeAt(i)}).`);
      break;
    }
  }
}

// 3. No background shorthand on icon/heading pseudo selectors in pro-ui.css & admin-responsive.css
const bgShorthand = /(^|[^-\w])background\s*:/;
const ruleRe = /([^{}]+)\{([^{}]+)\}/g;
function checkNoBgShorthand(rel, protectedSelectors) {
  const txt = read(rel);
  ruleRe.lastIndex = 0;
  let m;
  while ((m = ruleRe.exec(txt)) !== null) {
    const sel = m[1];
    const body = m[2];
    if (protectedSelectors.some((needle) => sel.includes(needle)) && bgShorthand.test(body)) {
      fail(`${rel} selector "${sel.trim()}" uses background shorthand (must use background-color).`);
    }
  }
}
checkNoBgShorthand('hubcenter/web/pro-ui.css', ['.item-title', 'h3::after', 'h3::before', '.head h3']);
checkNoBgShorthand('hubcenter/web/admin/assets/css/admin-responsive.css', ['.item-title[data-icon]', '.head h3::after', 'button[data-icon]::before']);

// 4. Disallow legacy pink palette hexes and pink rgba in shared pro-ui.css & Hub admin index.html
const bannedPink = ['#ef6a7c', '#e8566a', '#e95f73', '#fff0f2', '#fff8f7', '#f26476'];
const pinkRgbaRe = /rgba\(\s*(236\s*,\s*96\s*,\s*120|239\s*,\s*106\s*,\s*124|255\s*,\s*214\s*,\s*222|255\s*,\s*212\s*,\s*220|224\s*,\s*88\s*,\s*112)/i;
for (const rel of ['hubcenter/web/pro-ui.css', 'hub/web/admin/index.html']) {
  const txt = read(rel);
  for (const hex of bannedPink) {
    if (txt.toLowerCase().includes(hex)) {
      fail(`${rel} contains banned legacy pink color ${hex}.`);
    }
  }
  if (pinkRgbaRe.test(txt)) {
    fail(`${rel} contains banned legacy pink rgba().`);
  }
}

// 5. Verify every non-admin, non-mbot subpage links pro-ui.css and loads it after inline <style> when standalone
function walkHtml(dir, out = []) {
  for (const entry of fs.readdirSync(path.join(repoRoot, dir), { withFileTypes: true })) {
    const rel = path.posix.join(dir, entry.name);
    if (entry.isDirectory()) walkHtml(rel, out);
    else if (entry.name.endsWith('.html')) out.push(rel);
  }
  return out;
}
for (const rel of [...walkHtml('hub/web'), ...walkHtml('hubcenter/web')]) {
  if (rel.includes('/admin/') || rel.includes('/mbot/')) continue;
  const txt = read(rel);
  const proIdx = txt.indexOf('/pro-ui.css?v=minimal-console-20261231-1');
  if (proIdx === -1) {
    fail(`${rel} is missing /pro-ui.css?v=minimal-console-20261231-1.`);
    continue;
  }
  if (!txt.includes('professional.css')) {
    const headEnd = txt.toLowerCase().indexOf('</head>');
    const head = headEnd === -1 ? txt : txt.slice(0, headEnd);
    const lastStyleClose = head.toLowerCase().lastIndexOf('</style>');
    const noscriptStart = head.toLowerCase().indexOf('<noscript>');
    const effectiveStyleEnd = (noscriptStart !== -1 && lastStyleClose > noscriptStart)
      ? head.slice(0, noscriptStart).toLowerCase().lastIndexOf('</style>')
      : lastStyleClose;
    if (effectiveStyleEnd !== -1 && proIdx < effectiveStyleEnd) {
      fail(`${rel} loads /pro-ui.css before </style>.`);
    }
  }
}

if (failed) {
  process.exit(1);
}
console.log('UI consistency checks passed (pro-ui.css byte-identical, ASCII-only, no pink, no background shorthand, subpage cascade verified).');