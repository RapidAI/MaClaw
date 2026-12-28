#!/usr/bin/env node

import { readdirSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { TextDecoder } from 'node:util';

const targetArgs = process.argv.slice(2).filter((arg) => !arg.startsWith('-'));
const targets = (targetArgs.length > 0 ? targetArgs : ['.']).map((arg) => path.resolve(arg));
const displayRoot = process.cwd();
const strictMojibake = process.argv.includes('--strict-mojibake');
const decoder = new TextDecoder('utf-8', { fatal: true });

const sourceExtensions = new Set([
  '.bat', '.cmd', '.css', '.dart', '.go', '.html', '.js', '.json', '.jsx',
  '.md', '.mjs', '.ps1', '.sh', '.toml', '.ts', '.tsx', '.txt', '.yaml', '.yml',
]);

const ignoredDirectories = new Set([
  '.claude', '.diag', '.git', '.gocache', '.gomodcache', '.testhome', '.workbuddy',
  '.devin-tmp', '.tmp_diag',
  'build', 'dist', 'node_modules', 'official-sensevoice', 'vendor', '.vite', '.npm_cache',
  '__pycache__', 'tmp',
]);

const ignoredPathFragments = [
  `${path.sep}corelib${path.sep}opus${path.sep}libopus${path.sep}`,
  `${path.sep}docs${path.sep}`,
  `${path.sep}MaClawSrv${path.sep}API_MANUAL.zh-CN.md`,
  `${path.sep}RapidSpeech.cpp${path.sep}models${path.sep}`,
  `${path.sep}RapidSpeech.cpp${path.sep}scripts${path.sep}py_output.txt`,
  `${path.sep}mobile${path.sep}terminal${path.sep}android${path.sep}app${path.sep}build${path.sep}`,
  `${path.sep}RapidSpeech.cpp${path.sep}build${path.sep}`,
];

// Strict mode catches common mojibake signatures without embedding corrupted text
// samples in this file. U+FFFD is handled as a hard failure above.
const mojibakePatterns = [
  /\?\?\?\?+/,
  /[\u00C0-\u00FF]{2,}/,
  /(?:\u95B3\u30EF\u62F7|\u95F3\u54F4|\u60E7\u95C2|\u7F01\u5815)/,
  // UTF-8 bytes decoded as GBK: 3-byte CJK sequences collapse into runs of
  // obscure characters. This class is generated from the repo's own zh
  // corpus (encode UTF-8, decode GBK); no class char appears in legitimate
  // repo text, and 2+ consecutive matches keep false positives near zero.
  // 2026-12-19: \u554A (啊) dropped from the class: the legitimate "啊啊"
  // voice filler in skydivePartialClock.ts broke the invariant, and a
  // mojibake-decoded 啊 is indistinguishable from the filler anyway.
  // 2026-12-27: \u3059 (す) and \u3088 (よ) dropped: the legitimate Japanese
  // casual-chat fixture in bubaoWorkbench.test.tsx ("元気ですよ") broke the
  // invariant the same way; a mojibake run still needs 2+ class chars and
  // the fixture's only class chars are these two.
  /[\u00A4\u00B0\u00EA\u00FC\u0101\u014D\u016B\u01D4\u0251\u02C9\u0395\u0412\u0415\u041D\u041E\u0429\u042B\u0441\u0442\u0443\u0444\u0445\u0446\u0447\u044D\u2016\u2018\u2032\u2033\u2103\u2177\u2469\u248A\u2491\u2493\u2502\u250D\u250E\u250F\u2512\u2516\u253F\u2540\u2541\u2542\u2543\u2544\u2545\u254B\u2588\u2593\u2595\u25BC\u25E2\u2605\u2640\u3003\u3009\u300E\u3047\u3049\u3051\u305A\u305E\u3082\u3083\u3084\u3086\u3087\u3089\u308F\u30A8\u30AD\u30B3\u30BD\u30E3\u30E4\u30E5\u30E6\u30E7\u30E8\u30E9\u30EF\u3123\u3124\u3126\u3127\u3128\u3129\u3220\u3221\u3222\u3223\u3224\u4E4F\u4E95\u4EA3\u4EB0\u4EB4\u4EB7\u4EB8\u4EBE\u4EC8\u4EDB\u4EE0\u4EE9\u4EEE\u4EFC\u4F00\u4F04\u4F05\u4F06\u4F08\u4F0C\u4F14\u4F15\u4F19\u4F23\u4F29\u4F43\u4F72\u4F77\u4F78\u4F79\u4F7A\u4F7D\u4F80\u4F8A\u4FCA\u4FEF\u4FF1\u5013\u501D\u501E\u5037\u504D\u5056\u505B\u505D\u505E\u5063\u5064\u5067\u5098\u509A\u509B\u509C\u509D\u509E\u50A6\u510F\u5117\u511A\u512B\u5134\u5139\u5142\u5158\u5162\u51A3\u51A6\u51A7\u51A8\u51A9\u51AA\u51AD\u51AE\u51BF\u51E1\u51E4\u51FD\u5241\u5270\u527C\u5285\u5287\u528D\u5292\u529A\u529C\u52A7\u52E9\u52EA\u52EB\u52EC\u52ED\u52EE\u52EF\u52F6\u5321\u534E\u535C\u535E\u5391\u5393\u5396\u539B\u53A0\u53A1\u53A4\u53AC\u53B5\u53C6\u53C9\u53CE\u53CF\u53D3\u53D5\u53DA\u53E1\u53E7\u53EE\u53FE\u53FF\u5400\u5407\u5409\u540B\u546B\u546C\u546F\u5470\u5474\u5483\u54C4\u54E5\u552C\u5532\u5534\u5540\u554B\u5553\u557F\u5585\u558C\u558D\u558E\u5595\u5598\u55D0\u55D5\u55D7\u55D8\u55D9\u55DA\u55DB\u55ED\u566F\u5670\u5674\u5677\u5678\u567A\u567E\u568E\u5691\u569C\u569F\u56A6\u56A7\u56AD\u56E5\u56E6\u56E7\u56E8\u56E9\u56EA\u56EC\u56F7\u572D\u574A\u5782\u578E\u578F\u579A\u579C\u579D\u57A8\u57AA\u57AB\u57AE\u57AF\u57B0\u57B1\u57B9\u57BD\u57BE\u57C4\u57C5\u57C6\u57CC\u57D3\u57D7\u57DB\u57E6\u5815\u581A\u581B\u581C\u581D\u581F\u5821\u5822\u5823\u5825\u582A\u582C\u588D\u5896\u5897\u589D\u58A0\u58A6\u58AD\u58B8\u58BD\u58BF\u58C0\u58C2\u58C7\u58C8\u58CA\u58D2\u58D8\u5906\u5908\u5909\u590A\u590B\u590C\u5910\u591B\u5978\u5997\u59A4\u59A7\u59AB\u59AD\u59AF\u59B0\u59B2\u59B8\u59BE\u59C4\u59C7\u59CA\u59CF\u59D0\u59D2\u59D7\u59D8\u59D9\u59DB\u59DE\u59DF\u59E2\u59E3\u59E4\u59EA\u59F1\u59F8\u59F9\u59FA\u5A06\u5A07\u5A08\u5A0C\u5A0D\u5A11\u5A23\u5A32\u5A34\u5A3C\u5A3F\u5A40\u5A41\u5A42\u5A43\u5A44\u5A45\u5A47\u5A4A\u5A4F\u5A55\u5A5A\u5A67\u5A75\u5AAD\u5AB6\u5ABA\u5AC0\u5AC6\u5ACB\u5ACF\u5AE2\u5AE8\u5AED\u5B00\u5B01\u5B28\u5B29\u5B2A\u5B2B\u5B2C\u5B2D\u5B2E\u5B36\u5B93\u5BB3\u5BB8\u5BCC\u5BD2\u5BD6\u5BD7\u5BD8\u5BDA\u5BDC\u5BE4\u5BEE\u5BF0\u5BF2\u5BF3\u5C1E\u5C1F\u5C2E\u5C2F\u5C33\u5C7B\u5C7C\u5C7D\u5C80\u5C84\u5C8B\u5D01\u5D07\u5D0C\u5D0D\u5D0F\u5D17\u5D18\u5D1F\u5D21\u5D30\u5D31\u5D32\u5D39\u5D41\u5D43\u5D44\u5D45\u5D46\u5D4E\u5D52\u5D83\u5D84\u5D86\u5D87\u5D88\u5D89\u5D8F\u5DDD\u5DF6\u5DF8\u5DFB\u5DFC\u5DFF\u5E07\u5E13\u5E20\u5E2B\u5E30\u5E34\u5E39\u5E43\u5E46\u5E47\u5E4F\u5E53\u5E7F\u5E9B\u5E9C\u5E9D\u5EA2\u5EA3\u5EA4\u5EA8\u5EAF\u5F27\u5F2C\u5F2E\u5F3D\u5F3F\u5F41\u5F42\u5F47\u5F49\u5F4C\u5F5B\u5F5F\u5F67\u5F68\u5F6B\u5F72\u5F76\u5F78\u5F7F\u5F93\u5FCA\u5FCB\u5FCE\u5FD3\u5FD4\u5FD5\u5FDA\u5FDB\u5FE5\u6052\u606B\u6087\u608A\u608D\u608E\u6093\u6095\u6097\u609C\u60A7\u60B3\u60C0\u60C1\u60C8\u60C9\u60CC\u60CE\u60E4\u60E7\u60F0\u6129\u612A\u612C\u612D\u612E\u612F\u6130\u6136\u6168\u618B\u61A1\u61B2\u61B3\u61C6\u61CE\u61D3\u61E1\u6212\u6219\u621C\u621D\u621E\u6220\u6223\u6226\u622F\u626E\u6273\u6297\u62CC\u62F0\u62F7\u630E\u6313\u6319\u631C\u6324\u6331\u6333\u6335\u6336\u6340\u6350\u6363\u638B\u6391\u6393\u6394\u6395\u6397\u639E\u63E3\u63E9\u63EA\u6401\u641E\u6427\u6429\u642E\u6430\u6434\u6437\u6438\u6451\u6471\u6472\u647C\u6485\u64AE\u64B2\u64B3\u64B4\u64B6\u64BB\u64BC\u64C4\u6522\u654A\u654B\u6553\u6556\u6558\u655E\u6564\u656D\u656E\u6571\u6575\u6579\u657A\u657C\u657E\u6581\u65A4\u65BA\u65BB\u65BE\u65BF\u65C0\u65C2\u65C7\u65C8\u65D3\u6602\u660F\u6660\u6662\u6665\u666B\u6671\u6676\u6680\u6689\u6690\u6699\u669F\u66A3\u66A9\u66B1\u66D7\u66D8\u66DA\u66DE\u66DF\u66E0\u66E1\u66E2\u66EA\u6748\u674C\u6751\u6753\u675E\u6778\u6783\u6786\u678A\u6794\u67A1\u67AB\u67BD\u67C6\u67C7\u67C8\u67CA\u67CB\u67D7\u67DF\u67E4\u67E6\u6824\u6825\u6826\u6827\u6828\u682B\u682C\u682D\u6835\u68BA\u68C8\u68CA\u68CC\u68DD\u68DE\u68E3\u68E4\u68E9\u68EB\u68EC\u68F0\u68F6\u68FF\u6901\u6908\u690B\u6924\u6939\u693C\u693E\u693F\u6940\u6941\u6942\u6943\u6944\u6945\u694B\u6957\u695D\u6960\u6971\u6979\u69AB\u69BB\u69C4\u69C7\u69D1\u69DC\u69E6\u69E7\u69F8\u69FB\u6A00\u6A01\u6A06\u6A09\u6A0A\u6A38\u6A3A\u6A3B\u6A3C\u6A40\u6A48\u6AAA\u6AAE\u6AAF\u6AB2\u6AB7\u6ABA\u6ABF\u6AC9\u6ACC\u6ACE\u6AD2\u6AD3\u6AD4\u6AD8\u6ADA\u6AE1\u6AE4\u6AE5\u6AE6\u6AE7\u6AE8\u6B0C\u6B0D\u6B0E\u6B0F\u6B10\u6B11\u6B12\u6B13\u6B19\u6B4C\u6B8F\u6B91\u6B9C\u6BA0\u6BA2\u6BA7\u6BAB\u6BB0\u6BC3\u6BC6\u6BC7\u6C25\u6C26\u6C28\u6C2B\u6C2D\u6C31\u6C33\u6C36\u6C3E\u6C49\u6CE6\u6CE7\u6D03\u6D0A\u6D0F\u6D13\u6D16\u6D1C\u6D1F\u6D21\u6D26\u6D2A\u6D30\u6D34\u6D38\u6D3A\u6D3F\u6D42\u6D46\u6D47\u6D49\u6D50\u6D57\u6D58\u6D5B\u6D5C\u6D60\u6D63\u6D7C\u6D93\u6D94\u6D97\u6D98\u6D99\u6D9A\u6D9C\u6DA2\u6DB3\u6DC7\u6DEC\u6DEE\u6E1A\u6E36\u6E3B\u6E3E\u6E40\u6E41\u6E45\u6E47\u6E55\u6E5C\u6E61\u6E6D\u6E70\u6E73\u6E74\u6E79\u6E80\u6E85\u6EBE\u6EBF\u6EC0\u6EC3\u6EC4\u6EC6\u6EC8\u6ED0\u6F43\u6F48\u6F4E\u6F56\u6F57\u6F5A\u6F60\u6F61\u6F67\u6F6A\u6F6B\u6F6C\u6F6F\u6F70\u6F75\u6F7B\u6F8A\u6F97\u6F98\u6FA7\u6FB9\u6FC2\u6FC4\u6FC5\u6FC6\u6FC7\u6FC8\u6FC9\u6FCA\u6FCB\u6FD3\u6FDE\u6FE1\u6FEE\u701A\u701B\u702C\u702F\u7035\u7037\u703D\u7049\u704F\u7051\u705E\u7066\u70AA\u70AC\u70B0\u70B2\u70B5\u70B6\u70C7\u70D8\u70E6\u70FD\u714B\u714D\u714E\u7161\u716D\u7176\u717C\u7180\u7186\u71AC\u71B4\u71B6\u71B8\u71BA\u71BB\u71BC\u71C2\u721C\u7221\u7223\u7224\u722E\u722F\u7232\u7236\u723A\u7241\u724E\u726C\u7271\u7273\u7274\u7278\u72AE\u72B1\u72B2\u72B3\u72BA\u72BB\u72C5\u7334\u734A\u7359\u735A\u7362\u7365\u736E\u73E8\u73EB\u73EE\u73EF\u73F5\u73F7\u741A\u741B\u7441\u7452\u7455\u7459\u745C\u745D\u7460\u746A\u746D\u747E\u7480\u748B\u7490\u749C\u749E\u74A7\u74A8\u74A9\u74BA\u74D1\u74D9\u74DF\u74E5\u74E7\u74E8\u74EB\u752B\u752F\u7538\u755D\u7560\u7568\u7569\u756C\u757B\u757C\u7584\u75AF\u75C5\u75EA\u7608\u7609\u760E\u7611\u7614\u7616\u761D\u7621\u7627\u762E\u762F\u763D\u7642\u7678\u769D\u769F\u76A0\u76A2\u76A3\u76A5\u76A8\u76AA\u76AB\u76AC\u76AF\u76BB\u76BE\u772C\u7746\u774D\u7759\u77C1\u77C7\u77CA\u77D1\u77D6\u77D7\u77D8\u77D9\u77FE\u7845\u7863\u7876\u7877\u7878\u7889\u78CB\u78E9\u78F5\u78FE\u7902\u7906\u790C\u7966\u7969\u796B\u7974\u7975\u797B\u797C\u7983\u7986\u798C\u7992\u79EE\u79F4\u79F7\u79FA\u7A09\u7A6C\u7A87\u7A89\u7A90\u7A94\u7AA1\u7ADF\u7AF4\u7AF5\u7AF7\u7AFB\u7AFC\u7B00\u7B01\u7B02\u7B05\u7B0C\u7B13\u7B16\u7B1F\u7B3A\u7B79\u7B93\u7B99\u7B9F\u7BA3\u7BB7\u7BC3\u7C28\u7C29\u7C2B\u7C2C\u7C2D\u7C2E\u7C2F\u7C30\u7C31\u7C33\u7C34\u7C35\u7C3F\u7C42\u7C88\u7C8C\u7C8D\u7C8E\u7C8F\u7C93\u7C96\u7C99\u7C9B\u7CA0\u7CA1\u7CA6\u7CA8\u7CAB\u7CAC\u7CAF\u7CB0\u7CB4\u7CB6\u7CB7\u7CB8\u7CBA\u7CBB\u7D11\u7D12\u7D13\u7D19\u7D1D\u7D21\u7D26\u7D28\u7D29\u7D2A\u7D2C\u7D2D\u7D31\u7D35\u7D36\u7D7D\u7D7E\u7D7F\u7D85\u7D86\u7D87\u7D88\u7D89\u7D8A\u7D8B\u7D8C\u7D8D\u7D91\u7D94\u7D98\u7DDE\u7DDF\u7DE0\u7DE5\u7DE6\u7DEB\u7DED\u7DF1\u7DF5\u7DF7\u7DF8\u7E3C\u7E3E\u7E40\u7E42\u7E43\u7E4D\u7E4F\u7E51\u7E54\u7E55\u7E56\u7E58\u7E59\u7E5A\u7E5B\u7E5C\u7EAD\u7EB0\u7EBE\u7EC0\u7EC2\u7EC9\u7ECC\u7ED0\u7ED4\u7ED7\u7ED8\u7EDB\u7EE0\u7EE1\u7EE8\u7EEB\u7EEE\u7EEF\u7EF1\u7EF2\u7EF6\u7EFA\u7EFB\u7F01\u7F02\u7F03\u7F07\u7F08\u7F09\u7F0D\u7FE0\u7FF0\u80A9\u80EF\u810A\u812F\u8151\u8230\u8235\u8270\u82A5\u82DF\u832C\u8336\u8346\u8364\u8463\u848B\u85C9\u866B\u8679\u86CB\u88B1\u88E4\u8930\u8BB3\u8BB9\u8BE7\u8D30\u8DFA\u8E6D\u8EB2\u8F70\u8F9C\u8FA9\u901B\u90F4\u91DC\u9225\u922B\u9286\u934A\u934B\u934C\u934D\u934E\u9350\u9351\u9352\u9353\u9354\u9355\u9356\u9357\u9358\u9359\u935B\u935C\u935E\u9360\u9361\u9362\u9363\u9364\u9366\u9367\u9368\u9369\u936B\u93AC\u93AD\u93AF\u93B0\u93B1\u93B3\u93B4\u93B5\u93B6\u93B7\u93B8\u93B9\u93BB\u93BC\u93BE\u93BF\u93C1\u93C2\u93C3\u93C4\u93C5\u93C6\u93C7\u93C9\u93CB\u93CC\u93CD\u940E\u940F\u9411\u9412\u9413\u9414\u9417\u9419\u941A\u941B\u941C\u941D\u941E\u9420\u9421\u9422\u9423\u9424\u9425\u9427\u9428\u9429\u942A\u942D\u942E\u9471\u9474\u9475\u9477\u9478\u9479\u947A\u947B\u947C\u947D\u947E\u9480\u9483\u9498\u94CF\u94DA\u94FB\u9550\u95AB\u95AD\u95AE\u95B0\u95B2\u95B3\u95B4\u95B7\u95B9\u95BA\u95BC\u95BD\u95BF\u95C0\u95C2\u95C3\u95C4\u95C5\u95C7\u95C8\u95CA\u95CB\u9600\u9769\u97E9\u9881\u9A87\u9A9E\u9E3F\u9E43\u9F0E\uFE3A\uFE3C\uFE3D\uFE3E\uFE3F\uFE40\uFE41\uFE42\uFF04\uFF10\uFF1D\uFF42\uFF43\uFF44\uFF46\uFF47\uFF48\uFF49\uFF4F\uFF5E\uFFE0]{2,}/u,
];

// Mongolian (mn) and Russian locales are written in Cyrillic, and the
// GBK-mojibake class above happens to contain a handful of Cyrillic
// letters. A run made only of Cyrillic letters is real text, so strict mode
// must not report it as damage.
function isCyrillicRun(value) {
  if (!/[Ѐ-ӿ]/u.test(value)) return false;
  return /^[Ѐ-ӿ\s'’-]*$/u.test(value);
}
const findings = [];
const warnings = [];

function shouldSkipDir(name) {
  return ignoredDirectories.has(name);
}

function shouldScanFile(filePath) {
  const normalized = filePath.split(path.sep).join(path.sep);
  if (ignoredPathFragments.some((fragment) => normalized.includes(fragment))) return false;
  return sourceExtensions.has(path.extname(filePath).toLowerCase());
}

function lineAndColumn(text, offset) {
  const prefix = text.slice(0, offset);
  const lines = prefix.split(/\r\n|\n|\r/);
  return { line: lines.length, column: lines[lines.length - 1].length + 1 };
}

function pushFinding(filePath, kind, detail) {
  findings.push({ filePath, kind, detail });
}

function scanFile(filePath) {
  const bytes = readFileSync(filePath);
  if (bytes.includes(0)) {
    pushFinding(filePath, 'NUL byte', 'source files must not contain binary NUL bytes');
    return;
  }

  let text;
  try {
    text = decoder.decode(bytes);
  } catch (error) {
    pushFinding(filePath, 'invalid UTF-8', error.message || 'file is not valid UTF-8');
    return;
  }

  const replacementOffset = text.indexOf('\uFFFD');
  if (replacementOffset !== -1) {
    const pos = lineAndColumn(text, replacementOffset);
    pushFinding(filePath, 'replacement character', `U+FFFD at ${pos.line}:${pos.column}`);
  }

  if (strictMojibake) {
    for (const pattern of mojibakePatterns) {
      const flags = pattern.flags.includes('g') ? pattern.flags : `${pattern.flags}g`;
      const scan = new RegExp(pattern.source, flags);
      let hit = null;
      for (const match of text.matchAll(scan)) {
        if (!isCyrillicRun(match[0])) {
          hit = match;
          break;
        }
      }
      if (hit?.index !== undefined) {
        const pos = lineAndColumn(text, hit.index);
        warnings.push({ filePath, kind: 'possible mojibake', detail: `${JSON.stringify(hit[0])} at ${pos.line}:${pos.column}` });
        break;
      }
    }
  }
}

function scanPath(target) {
  const info = statSync(target);
  if (info.isFile()) {
    if (shouldScanFile(target)) scanFile(target);
    return;
  }
  if (info.isDirectory()) walk(target);
}

function walk(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!shouldSkipDir(entry.name)) walk(path.join(dir, entry.name));
      continue;
    }
    if (!entry.isFile()) continue;
    const filePath = path.join(dir, entry.name);
    if (shouldScanFile(filePath)) scanFile(filePath);
  }
}

for (const target of targets) scanPath(target);

const allFailures = strictMojibake ? findings.concat(warnings) : findings;
if (allFailures.length > 0) {
  console.error('Encoding check failed. Source files must be valid UTF-8.');
  for (const item of allFailures.slice(0, 80)) {
    console.error(`- ${path.relative(displayRoot, item.filePath)}: ${item.kind}: ${item.detail}`);
  }
  if (allFailures.length > 80) {
    console.error(`...and ${allFailures.length - 80} more.`);
  }
  if (!strictMojibake && warnings.length > 0) {
    console.error('Tip: run with --strict-mojibake to also fail on suspicious mojibake text.');
  }
  process.exit(1);
}

console.log(`Encoding check passed (${strictMojibake ? 'strict mojibake mode' : 'UTF-8 mode'}).`);
