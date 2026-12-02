import assert from 'node:assert/strict';
import test from 'node:test';
import { gradeSource, gradeRaceIDs, gradeRestriction } from './watch_oracle.browser.mjs';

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

test('held and new user actions must differ from the initially displayed symbol and each other', () => {
  gradeRaceIDs('A', 'B', 'C');
  for (const ids of [['A', 'B', 'A'], ['A', 'A', 'C'], ['A', 'B', 'B']]) {
    assert.throws(() => gradeRaceIDs(...ids), /distinct/);
  }
});

test('only a scoped browser lookup of the selected target can witness restricted or bounded verification', () => {
  const query = { scope: { pinned_vector: { vector_digest: 'digest', members: [member] } }, symbol_query: 'Selected' };
  const hit = { request: query, status: 403 };
  const target = { member, digest: 'digest', id: 'id', path: ref.path, label: 'Selected' };
  gradeRestriction(target, [hit]);
  gradeRestriction(target, [{ request: query, status: 200, bounded: true, returnedIDs: ['other'] }]);
  for (const probes of [[], [{ ...hit, status: 200 }], [{ ...hit, status: 200, bounded: true, returnedIDs: ['id'] }], [{ ...hit, request: { ...query, symbol_query: 'Other' } }],
    [{ ...hit, request: { ...query, scope: { pinned_vector: { vector_digest: 'old', members: [member] } } } }]]) {
    assert.throws(() => gradeRestriction(target, probes), /scoped browser/);
  }
});
