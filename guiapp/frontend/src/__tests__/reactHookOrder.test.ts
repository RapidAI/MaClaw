import { describe, expect, it } from 'vitest';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, '..', '..', '..', '..');
const script = path.join(repoRoot, 'scripts', 'check-react-hook-order.mjs');

function runChecker(root?: string) {
  let output = '';
  let status = 0;
  try {
    output = execFileSync(process.execPath, root ? [script, root] : [script], {
      cwd: repoRoot,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch (err: any) {
    status = typeof err.status === 'number' ? err.status : 1;
    output = `${err.stdout ?? ''}${err.stderr ?? ''}`;
  }
  return { status, output };
}

describe('react hook order guard', () => {
  it('finds no hook-order violation in the frontend sources', () => {
    const { status, output } = runChecker();
    expect(status, output).toBe(0);
    // The scan parses every frontend source file, so it needs far more than
    // the 5s default when the whole suite runs in parallel.
  }, 120000);

  it('detects the violation shapes it is meant to catch', () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'hook-order-'));
    try {
      fs.writeFileSync(path.join(dir, 'memo.tsx'), [
        "import React, { memo, useMemo, useState } from 'react';",
        'const X = memo(function Inner() {',
        '  const [a] = useState(0);',
        '  if (a) return null;',
        '  const b = useMemo(() => 1, []);',
        '  return <div>{b}</div>;',
        '});',
        'export default X;',
      ].join('\n'));
      fs.writeFileSync(path.join(dir, 'defaultExport.tsx'), [
        "import React, { useMemo, useState } from 'react';",
        'export default function () {',
        '  const [a] = useState(0);',
        '  if (a) return null;',
        '  const b = useMemo(() => 1, []);',
        '  return <div>{b}</div>;',
        '}',
      ].join('\n'));
      fs.writeFileSync(path.join(dir, 'conditional.tsx'), [
        "import React, { useMemo, useState } from 'react';",
        'export function Conditional() {',
        '  const [a] = useState(0);',
        '  const b = a ? useMemo(() => 1, []) : 0;',
        '  return <div>{b}</div>;',
        '}',
      ].join('\n'));
      fs.writeFileSync(path.join(dir, 'clean.tsx'), [
        "import React, { useState } from 'react';",
        'export function Clean() {',
        '  const [a] = useState(0);',
        '  return <div>{a}</div>;',
        '}',
      ].join('\n'));
      fs.writeFileSync(path.join(dir, 'nohooks.ts'), 'export const plain = 1;\n');

      const { status, output } = runChecker(dir);
      expect(status, output).toBe(1);
      expect(output).toContain('memo.tsx');
      expect(output).toContain('defaultExport.tsx');
      expect(output).toContain('conditional.tsx');
      expect(output).toContain('hook-after-early-return');
      expect(output).toContain('conditional-hook');
      expect(output).not.toContain('clean.tsx');
      expect(output).not.toContain('nohooks.ts');
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  }, 120000);
});
