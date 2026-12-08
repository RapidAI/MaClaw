import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(scriptDir, '..');
const frontendRoot = path.join(repoRoot, 'guiapp', 'frontend');
const srcRoot = path.join(frontendRoot, 'src');

const require = createRequire(path.join(frontendRoot, 'package.json'));
const ts = require('typescript');

// Any hook call has to appear as useXxx( or .useXxx( in the source text, so a
// file without that token cannot contain a hook-order violation. Skipping it
// before the parse saves a third of the work on the real tree.
const HOOK_TOKEN = /\buse[A-Z]/;
const HOOK_RE = /^use[A-Z0-9]/;

function walkFiles(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === 'node_modules' || entry.name === 'dist') continue;
      walkFiles(p, out);
    } else if (/\.tsx?$/.test(entry.name) && !/\.d\.ts$/.test(entry.name)) {
      out.push(p);
    }
  }
  return out;
}

// A component (upper-case name) or a custom hook (useXxx) may only call hooks
// unconditionally and always in the same order. The two rules below are the
// two ways React reports a violation:
//   * #310 "Rendered more hooks than during the previous render"
//   * #300 "Rendered fewer hooks than expected"
//
// The kind is decided here, at discovery time. Deciding it later from the
// name alone silently dropped every memo()/forwardRef() component, because
// the synthetic name does not start with an upper-case letter.
function classify(name) {
  if (/^[A-Z]/.test(name)) return 'component';
  if (/^use[A-Z0-9]/.test(name)) return 'hook';
  return null;
}

function candidateFunctions(sf) {
  const found = new Map();
  const add = (fn, name, kind) => {
    if (!fn || !fn.body || !ts.isBlock(fn.body)) return;
    // One function can be reached twice (a variable holding a memo() call):
    // keep the first entry so a single violation is not reported twice.
    if (!found.has(fn)) found.set(fn, { name, kind });
  };
  const visit = (node) => {
    if (ts.isFunctionDeclaration(node)) {
      if (node.name) {
        const kind = classify(node.name.text);
        if (kind) add(node, node.name.text, kind);
      } else {
        // A nameless function declaration is only legal as an anonymous
        // default export: export default function () { ... }
        add(node, '(default export)', 'component');
      }
    }
    if (ts.isVariableDeclaration(node) && node.initializer) {
      const init = node.initializer;
      const name = ts.isIdentifier(node.name) ? node.name.text : '(anonymous)';
      if (ts.isArrowFunction(init) || ts.isFunctionExpression(init)) {
        const kind = classify(name);
        if (kind) add(init, name, kind);
      }
    }
    if (ts.isCallExpression(node)) {
      const callee = node.expression;
      const cn = ts.isIdentifier(callee) ? callee.text
        : (ts.isPropertyAccessExpression(callee) ? callee.name.text : '');
      if (cn === 'memo' || cn === 'forwardRef') {
        const arg = node.arguments[0];
        if (arg && (ts.isArrowFunction(arg) || ts.isFunctionExpression(arg))) {
          add(arg, cn + ' component', 'component');
        }
      }
    }
    // export default function () {} / export default () => {}
    if (ts.isExportAssignment(node) && !node.isExportEquals) {
      const e = node.expression;
      if (ts.isArrowFunction(e) || ts.isFunctionExpression(e)) {
        add(e, '(default export)', 'component');
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return found;
}

function scanFile(file, findings) {
  const text = fs.readFileSync(file, 'utf8');
  if (!HOOK_TOKEN.test(text)) return;
  const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, false,
    file.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
  const lineOf = (n) => sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1;

  for (const [fn, meta] of candidateFunctions(sf)) {
    const hooks = [];
    const returns = [];

    const walk = (node, ctx) => {
      ts.forEachChild(node, (child) => {
        if (ts.isFunctionDeclaration(child) || ts.isFunctionExpression(child) || ts.isArrowFunction(child) ||
            ts.isMethodDeclaration(child) || ts.isGetAccessor(child) || ts.isSetAccessor(child) ||
            ts.isClassDeclaration(child)) {
          return;
        }
        let inReturn = ctx.inReturn;
        let condDepth = ctx.condDepth;
        if (ts.isReturnStatement(child)) {
          returns.push({ pos: child.getStart(sf), line: lineOf(child) });
          inReturn = true;
        }
        if (ts.isCallExpression(child)) {
          const callee = child.expression;
          const hookName = ts.isIdentifier(callee) ? callee.text
            : (ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.name) ? callee.name.text : null);
          if (hookName && HOOK_RE.test(hookName)) {
            hooks.push({ name: hookName, pos: child.getStart(sf), line: lineOf(child), inReturn, condDepth });
          }
        }
        if (ts.isIfStatement(child) || ts.isSwitchStatement(child) || ts.isForStatement(child) ||
            ts.isForInStatement(child) || ts.isForOfStatement(child) || ts.isWhileStatement(child) ||
            ts.isDoStatement(child) || ts.isConditionalExpression(child)) {
          condDepth += 1;
        }
        if (ts.isBinaryExpression(child) &&
            (child.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken ||
             child.operatorToken.kind === ts.SyntaxKind.BarBarToken)) {
          condDepth += 1;
        }
        walk(child, { inReturn, condDepth });
      });
    };
    walk(fn.body, { inReturn: false, condDepth: 0 });

    for (const r of returns) {
      for (const h of hooks) {
        if (h.inReturn) continue;
        if (h.pos <= r.pos) continue;
        findings.push({
          file, line: h.line, rule: 'hook-after-early-return', fn: meta.name,
          detail: 'hook "' + h.name + '" is called after the early return at line ' + r.line,
        });
      }
    }
    for (const h of hooks) {
      if (h.condDepth > 0) {
        findings.push({
          file, line: h.line, rule: 'conditional-hook', fn: meta.name,
          detail: 'hook "' + h.name + '" is called conditionally',
        });
      }
    }
  }
}

export function collectHookOrderFindings(root = srcRoot) {
  const findings = [];
  for (const file of walkFiles(root)) scanFile(file, findings);
  return findings;
}

function rel(p) {
  return path.relative(repoRoot, p).replace(/\\/g, '/');
}

if (process.argv[1] && path.resolve(process.argv[1]) === path.resolve(fileURLToPath(import.meta.url))) {
  // An explicit root makes the checker testable against a fixture tree.
  const root = process.argv[2] ? path.resolve(process.argv[2]) : srcRoot;
  const findings = collectHookOrderFindings(root);
  if (findings.length === 0) {
    console.log('[react-hook-order] OK — no hook-order violations under ' + rel(root));
    process.exit(0);
  }
  for (const f of findings) {
    console.log('[react-hook-order] ' + rel(f.file) + ':' + f.line + '  ' + f.rule + '  in ' + f.fn + '()  — ' + f.detail);
  }
  console.error('[react-hook-order] FAILED — ' + findings.length + ' hook-order violation(s).');
  process.exit(1);
}
