import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { extractGrader, watchEnvironment, watchCheckpoints } from './runtime.mjs';

const repo = fileURLToPath(new URL('../../../', import.meta.url));
const revision = 'd08c83c17c32dbb7beda1b1fa506ad4e03aaed39';

test('Go fixture and old driver come from the frozen tree, never the editable worktree', t => {
  const temp = mkdtempSync(path.join(os.tmpdir(), 'watch-grader-test-'));
  t.after(() => rmSync(temp, { recursive: true, force: true }));
  const clone = path.join(temp, 'editable');
  execFileSync('git', ['clone', '--local', '--quiet', '--no-checkout', repo, clone]);
  const inputs = ['tests/integration/platform_language_windows_test.go', 'tests/acceptance/explorer_windows_watch.mjs'];
  execFileSync('git', ['-C', clone, 'checkout', revision, '--', ...inputs]);
  for (const input of inputs) writeFileSync(path.join(clone, input), 'changed');
  const root = extractGrader(clone, temp);
  for (const input of inputs) {
    assert.deepEqual(readFileSync(path.join(root, input)), execFileSync('git', ['-C', repo, 'show', revision + ':' + input]));
  }
});

test('alternate profile and Go runtime inputs are excluded', () => {
  const env = watchEnvironment({ Path: 'bin', MCE4D_WIN_TS_FIXTURE: 'ts', mce4d_win_s18_bundle: 'alternate',
    MCE4D_WIN_RENAME_PUBLIC: 'only', GOFLAGS: '-overlay=foreign', GOWORK: 'foreign', NODE_OPTIONS: '--import=foreign' });
  assert.equal(env.Path, 'bin');
  assert.equal(env.MCE4D_WIN_TS_FIXTURE, 'ts');
  assert.equal(env.mce4d_win_s18_bundle, undefined);
  assert.equal(env.MCE4D_WIN_RENAME_PUBLIC, undefined);
  assert.equal(env.GOFLAGS, '');
  assert.equal(env.GOWORK, 'off');
  assert.equal(env.NODE_OPTIONS, undefined);
});

test('legacy success requires four ordered Watch checkpoints', () => {
  const lines = ['initial', 'add', 'edit', 'delete'].map((phase, i) =>
    '    fixture.go:10: Windows Explorer ' + phase + ': automatic SQLite graph/source at gen-' + i +
    (i === 0 || i === 3 ? ' (cleared-source)' : ' (retained-source)'));
  assert.deepEqual(watchCheckpoints(lines.join('\n')), ['gen-0', 'gen-1', 'gen-2', 'gen-3']);
  for (const output of ['--- PASS: TestWindowsPackagedProfileRoleVerification', lines.slice(1).join('\n'),
    lines.toReversed().join('\n'), lines.join('\n').replace('gen-1', 'gen-0'),
    lines.join('\n').replace('(retained-source)', '(cleared-source)')]) {
    assert.equal(watchCheckpoints(output), null);
  }
});
