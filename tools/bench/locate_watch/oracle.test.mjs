import assert from 'node:assert/strict';
import test from 'node:test';
import { gradeSource } from './watch_oracle.browser.mjs';

const member = { worktree_id: 'tree', profile_id: 'profile', generation_id: 'new' };
const ref = { ...member, path: 'file.ts', content_hash: 'a'.repeat(64), range: { start_byte: 1, end_byte: 9 } };
const expected = { id: 'selected-id', member, ref, label: 'Selected', content: 'Selected' };
const fresh = { resolvedID: 'selected-id', request: ref, response: ref, content: 'Selected', displayed: 'Selected', selected: 'Selected',
  path: 'file.ts', hash: ref.content_hash };
test('accepts a matching new-generation read and its displayed selection', () => gradeSource(expected, fresh));
test('rejects old source even with the same symbol, file, hash and displayed bytes', () => {
  const stale = { ...ref, generation_id: 'old' };
  assert.throws(() => gradeSource(expected, { ...fresh, request: stale, response: stale }), /generation_id/);
});


test('rejects a same-name selection resolved to a different symbol', () => {
  assert.throws(() => gradeSource(expected, { ...fresh, resolvedID: 'sibling-id' }), /symbol_id/);
});
