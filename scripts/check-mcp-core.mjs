#!/usr/bin/env node
// WP1.8 anti-regression gate for MCP protocol code.
//
// The goal is one shared MCP core (corelib/mcp) with thin host adapters.
// New code must not re-implement JSON-RPC/SSE parsing, tool protocol
// literals, process spawning, or bare HTTP clients for MCP endpoints outside
// the shared core. Files that predate the migration live in LEGACY_ALLOWLIST
// and must shrink as Phase 1 lands; adding new entries is not allowed unless
// the shared core is genuinely not usable yet and the entry is documented.
//
// Usage:
//   node scripts/check-mcp-core.mjs            # check the repo (default)
//   node scripts/check-mcp-core.mjs --root DIR # check another checkout
//   node scripts/check-mcp-core.mjs --self-test
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const defaultRoot = path.resolve(scriptDir, '..');

// Permanent non-MCP protocol users (ACP editor transport and CUA runtime).
const NON_MCP_WHITELIST = new Set([
  'corelib/acpagent/jsonrpc.go',
  'corelib/acpagent/client.go',
  'corelib/acpagent/transport.go',
  'guiapp/acp_local_targets.go',
  'guiapp/local_relay_acp_permission.go',
  'corelib/acpagent/bridge.go',
  'guiapp/acp_host.go',
  'corelib/cua/runtime.go',
  'corelib/cua/dispatch.go',
]);

// Hosts that still implement MCP protocol/transport code inline. Phase 1
// (WP1.4-WP1.7) migrates them onto corelib/mcp; remove entries as they land.
const LEGACY_ALLOWLIST = new Set([
  'corelib/mcp_sse.go',
  'corelib/agentservice/mcp.go',
  'corelib/agentservice/mcp_integration.go',
  'corelib/plugin/adapter_local_mcp.go',
  'corelib/desktop/desktopmcp/server.go',
  'guiapp/app_nl_mcp.go',
  'guiapp/local_mcp_client.go',
  'guiapp/mcp_protocol.go',
  'guiapp/mcp_stdio.go',
  'guiapp/codegraph_mcp.go',
  'guiapp/mcp_runtime_sync_state.go',
  'tui/commands/mcp.go',
  'MaClawSrv/desktop_capability_stdio.go',
  'MaClawSrv/mcp_follow.go',
  'hub/internal/httpapi/marketplace_handlers.go',
]);

// Legacy files still carry protocol/spawn code, but they must not GROW. The
// baseline is the per-file hit count at the time the gate landed; a migration
// that removes code lowers the count and still passes (<= baseline). Update a
// value downward only — never upward to make a new violation pass.
const LEGACY_BASELINE = new Map([
  ['corelib/mcp_sse.go', 1],
  ['corelib/agentservice/mcp.go', 10],
  ['corelib/agentservice/mcp_integration.go', 3],
  ['corelib/plugin/adapter_local_mcp.go', 6],
  ['corelib/desktop/desktopmcp/server.go', 5],
  ['guiapp/app_nl_mcp.go', 11],
  ['guiapp/local_mcp_client.go', 7],
  ['guiapp/mcp_protocol.go', 5],
  ['guiapp/mcp_stdio.go', 3],
  ['guiapp/codegraph_mcp.go', 6],
  ['guiapp/mcp_runtime_sync_state.go', 1],
  ['tui/commands/mcp.go', 14],
  ['MaClawSrv/desktop_capability_stdio.go', 12],
  ['MaClawSrv/mcp_follow.go', 1],
  ['hub/internal/httpapi/marketplace_handlers.go', 3],
]);

const SKIP_DIRS = new Set(['node_modules', 'vendor', 'third_party', 'dist', 'build', 'resource']);

function walkGoFiles(root, rel = '', out = []) {
  const abs = path.join(root, rel);
  let entries;
  try {
    entries = fs.readdirSync(abs, { withFileTypes: true });
  } catch {
    return out;
  }
  for (const entry of entries) {
    const childRel = rel ? `${rel}/${entry.name}` : entry.name;
    if (entry.isDirectory()) {
      if (entry.name.startsWith('.')) continue; // tooling state (.worktrees, .tmp, ...)
      if (SKIP_DIRS.has(entry.name)) continue;
      walkGoFiles(root, childRel, out);
      continue;
    }
    if (!entry.name.endsWith('.go') || entry.name.endsWith('_test.go')) continue;
    out.push(childRel);
  }
  return out;
}

function findAll(re, text) {
  const hits = [];
  const lines = text.split(/\r?\n/);
  for (let i = 0; i < lines.length; i += 1) {
    re.lastIndex = 0;
    if (re.test(lines[i])) hits.push({ line: i + 1, text: lines[i].trim().slice(0, 160) });
  }
  return hits;
}

// A migrated adaptation keeps protocol literals/SSE/JSON-RPC only in
// corelib/mcp/**. The ACP/CUA whitelist is exempt from the protocol-literal
// rules because it is not MCP code at all.
function collectViolations(rel, text) {
  const mcpNamed = /(^|\/)[^/]*mcp[^/]*\.go$/i.test(rel);
  const violations = [];
  const rules = [
    { re: /"jsonrpc"/, message: 'raw JSON-RPC envelope literal outside corelib/mcp; use the shared MCP codec instead' },
    { re: /"tools\/list"|"tools\/call"|"notifications\/initialized"/, message: 'MCP protocol method literal outside corelib/mcp; call corelib/mcp helpers instead' },
    { re: /text\/event\/stream/, message: 'hand-written SSE parsing outside corelib/mcp; use the shared HTTP transport' },
  ];
  for (const rule of rules) {
    for (const hit of findAll(rule.re, text)) {
      violations.push({ file: rel, line: hit.line, message: rule.message, text: hit.text });
    }
  }
  const hasProtocolEvidence = /"jsonrpc"|"tools\/list"|"tools\/call"|"notifications\/initialized"/.test(text);
  if (mcpNamed && hasProtocolEvidence) {
    const spawnRules = [
      { re: /exec\.Command(Context)?\(/, message: 'user-config MCP command spawned outside the shared stdio transport; route through corelib/mcp/policy + transport_stdio' },
      { re: /&http\.Client\{|http\.DefaultClient/, message: 'bare HTTP client for an MCP endpoint; use corelib/mcp.NewPrivateHTTPClient / shared transport' },
    ];
    for (const rule of spawnRules) {
      for (const hit of findAll(rule.re, text)) {
        violations.push({ file: rel, line: hit.line, message: rule.message, text: hit.text });
      }
    }
  }
  return violations;
}

function checkFile(rel, text) {
  if (rel.startsWith('corelib/mcp/')) return [];
  if (NON_MCP_WHITELIST.has(rel)) return [];
  const violations = collectViolations(rel, text);
  if (LEGACY_ALLOWLIST.has(rel)) {
    // Still allowlisted, but detect drift: a legacy file must not gain a
    // brand new spawn/HTTP/SSE/protocol surface beyond its recorded baseline.
    const budget = LEGACY_BASELINE.get(rel) ?? 0;
    if (violations.length <= budget) return [];
    const message = `legacy MCP file grew beyond its baseline (${violations.length} > ${budget}); migrate to corelib/mcp instead of adding protocol/spawn code`;
    return violations.map((v) => ({ ...v, message }));
  }
  return violations;
}

export function checkTree(root) {
  const violations = [];
  for (const rel of walkGoFiles(root)) {
    const normalized = rel.replace(/\\/g, '/');
    const text = fs.readFileSync(path.join(root, rel), 'utf8');
    violations.push(...checkFile(normalized, text));
  }
  return violations;
}

function runSelfTest() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'check-mcp-core-'));
  const write = (rel, content) => {
    const abs = path.join(root, rel);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    fs.writeFileSync(abs, content);
  };
  try {
    // Allowed: shared core, ACP whitelist, legacy allowlist, dot dirs, tests.
    write('corelib/mcp/client.go', 'package mcp\nconst m = "tools/list"\n');
    write('corelib/acpagent/jsonrpc.go', 'package acpagent\nconst m = "{\\"jsonrpc\\":\\"2.0\\"}"\n');
    write('guiapp/app_nl_mcp.go', 'package guiapp\nconst m = "jsonrpc"\n');
    write('.tmp/violation.go', 'package tmp\nconst m = "tools/call"\n');
    write('guiapp/mcp_import_test.go', 'package guiapp\nconst m = "tools/call"\n');
    const clean = checkTree(root);
    if (clean.length !== 0) {
      throw new Error(`self-test expected clean tree, got ${JSON.stringify(clean)}`);
    }
    // Violations: new host file with protocol literals, spawn, bare client,
    // plus an allowlisted legacy file that grows beyond its baseline.
    write('guiapp/new_mcp_gateway.go', 'package guiapp\nconst a = "tools/call"\nconst b = `{"jsonrpc":"2.0"}`\nexec.Command("node", "x")\nvar c = &http.Client{}\n');
    write('corelib/mcp_sse.go', 'package mcp\nconst a = "tools/list"\nconst b = "tools/list"\nconst c = "tools/list"\n');
    const got = checkTree(root);
    const messages = got.map((v) => v.message).join('|');
    if (got.length < 5 || !messages.includes('MCP protocol method literal') || !messages.includes('JSON-RPC envelope literal') || !messages.includes('spawned outside') || !messages.includes('bare HTTP client') || !messages.includes('grew beyond its baseline')) {
      throw new Error(`self-test expected planted violations including legacy drift, got ${JSON.stringify(got)}`);
    }
    console.log(`check-mcp-core self-test passed (${got.length} planted violations detected)`);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}

if (process.argv.includes('--self-test')) {
  runSelfTest();
  process.exit(0);
}

let root = defaultRoot;
const rootFlag = process.argv.indexOf('--root');
if (rootFlag !== -1 && process.argv[rootFlag + 1]) {
  root = path.resolve(process.argv[rootFlag + 1]);
}
const violations = checkTree(root);
if (violations.length === 0) {
  console.log('check-mcp-core: ok (no new MCP protocol/spawn/SSE violations outside corelib/mcp)');
  process.exit(0);
}
for (const v of violations) {
  console.error(`${v.file}:${v.line}: ${v.message}`);
  if (v.text) console.error(`    ${v.text}`);
}
console.error(`check-mcp-core: ${violations.length} violation(s). Fix: move the code into corelib/mcp (transport/stdio/client) or call the shared helpers.`);
process.exit(1);
