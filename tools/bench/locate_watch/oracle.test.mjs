import assert from 'node:assert/strict';
import test from 'node:test';
import { chromium } from 'playwright';
import { selectionLocator } from '../../../web/explorer/src/shell/context_locator.ts';
import { gradeSource, gradeRaceIDs, gradeRestriction, gradeRestrictedReset, targetsSelection, assertsDeletion, waitForResetNotice } from './watch_oracle.browser.mjs';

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

const target = { member, digest: 'digest', id: 'id', path: ref.path, label: 'Selected', range: ref.range };
const query = { root: { kind: 'workspace' }, node_limit: 200, scope: { pinned_vector: { vector_digest: 'digest', members: [member] } } };
const graph = '/api/explorer/v1/graph/query';
const source = '/api/explorer/v1/source/read';
test('deny targeted browser lookups while allowing the workspace overview and other symbols', () => {
  for (const [route, q] of [[graph, { ...query, symbol_query: 'Selected' }],
    [graph, { ...query, root: { kind: 'ref', ref: { kind: 'file', path: ref.path } }, local_file: true }],
    [graph, { ...query, root: { kind: 'ref', ref: { kind: 'symbol', symbol_id: 'id' } } }],
    [source, { source_ref: ref }]]) assert.equal(targetsSelection(target, route, q), true);
  for (const [route, q] of [[graph, query], [graph, { ...query, directory: '' }],
    [graph, { ...query, symbol_query: 'Other' }], [source, { source_ref: { ...ref, range: { start_byte: 20, end_byte: 25 } } }],
    [source, { source_ref: { ...ref, generation_id: 'old' } }], ['/other', { source_ref: ref }]]) {
    assert.equal(targetsSelection(target, route, q), false);
  }
});

test('only an actual relevant browser 403 witnesses the permission fault', () => {
  const hit = { route: graph, request: { ...query, symbol_query: 'Selected' }, status: 403 };
  gradeRestriction(target, [hit]);
  for (const probes of [[], [{ ...hit, status: 200, bounded: true, returnedIDs: [] }],
    [{ ...hit, request: { ...query, symbol_query: 'Other' } }], [{ ...hit, request: query }]]) {
    assert.throws(() => gradeRestriction(target, probes), /scoped browser/);
  }
});

test('uncertainty about deletion is distinct from claiming deletion', () => {
  assert.equal(assertsDeletion('Chưa thể xác minh liệu ký hiệu đã bị xóa.'), false);
  assert.equal(assertsDeletion('Could not verify whether this symbol was deleted.'), false);
  assert.equal(assertsDeletion('Chưa thể xác minh. Ký hiệu đã bị xóa.'), true);
  assert.equal(assertsDeletion('Symbol removed.'), true);
  for (const message of ['The symbol may have been deleted.', 'Có thể ký hiệu đã bị xóa.', 'It was never deleted.',
    'Cannot verify. It might have been removed.', 'Không đủ quyền. Có lẽ ký hiệu đã bị xóa.', 'Was the symbol deleted?']) {
    assert.equal(assertsDeletion(message), false, message);
  }
  assert.equal(assertsDeletion('The symbol has been deleted.'), true);
  assert.equal(assertsDeletion('Ký hiệu không còn trong chỉ mục.'), true);
});

test('only an affirmative selection notice or a source-pane status proves deletion', () => {
  for (const message of ['No evidence that this symbol was deleted.', 'It seems the symbol was deleted.',
    'Checking for deleted symbols.', 'Không có bằng chứng ký hiệu đã bị xóa.', 'Hình như ký hiệu đã bị xóa.',
    'Đang kiểm tra các ký hiệu đã bị xóa.', 'The previous file was removed.', 'Symbol deleted from history only.']) {
    assert.equal(assertsDeletion(message, true), false, message);
  }
  for (const message of ['The selected symbol was removed from the index.', 'Ký hiệu đã chọn đã bị xóa khỏi chỉ mục.']) {
    assert.equal(assertsDeletion(message), true, message);
  }
  for (const message of ['Deleted.', 'Đã bị xóa.']) {
    assert.equal(assertsDeletion(message), false, message);
    assert.equal(assertsDeletion(message, true), true, message);
  }
});

test('a definite removal from the new index proves deletion', () => {
  for (const message of ['Ký hiệu đã chọn đã bị xóa khỏi chỉ mục mới.',
    'Ký hiệu đã bị xóa khỏi chỉ mục mới. Hãy chọn ký hiệu khác.',
    'Ký hiệu đã chọn không còn trong index mới.', 'Ký hiệu không còn trong chỉ mục hiện tại.']) {
    assert.equal(assertsDeletion(message), true, message);
  }
  for (const message of ['Có thể ký hiệu đã bị xóa khỏi chỉ mục mới.',
    'Chưa thể xác minh liệu ký hiệu đã bị xóa khỏi chỉ mục mới.', 'Có thể ký hiệu không còn trong index mới.']) {
    assert.equal(assertsDeletion(message), false, message);
  }
});

test('a definite change in read access proves a restricted reset notice', async () => {
  const notice = 'Phạm vi hoặc quyền đọc đã thay đổi. Hãy chọn lại ký hiệu trong index hiện tại.';
  const notices = (...texts) => ({ evaluateAll: async () => texts.map(text => ({ text, inSourcePane: false })) });
  assert.equal(await waitForResetNotice(notices(notice), 'restricted', 0), notice);
  await assert.rejects(waitForResetNotice(notices('Có đủ quyền đọc.', 'Có thể quyền đọc đã thay đổi.',
    'Quyền đọc đã thay đổi?'), 'restricted', 0), /missing visible restricted notice/);
  await assert.rejects(waitForResetNotice(notices(notice, 'Ký hiệu đã bị xóa.'), 'restricted', 0),
    /contradictory selection notice/);
});

test('hidden descendants cannot establish or contradict a visible reset notice', {
  skip: !process.env.MCE4D_WIN_EXPLORER_BROWSER,
}, async t => {
  const browser = await chromium.launch({ executablePath: process.env.MCE4D_WIN_EXPLORER_BROWSER });
  t.after(() => browser.close());
  const page = await browser.newPage();
  await page.setContent('<div role="status">Refresh complete. <span hidden>The selected symbol was deleted.</span></div>');
  const notices = page.locator('[role=status]:visible');
  await assert.rejects(waitForResetNotice(notices, 'deleted', 0), /missing visible/);
  await page.locator('[role=status]').evaluate(el => { el.firstChild.textContent = 'Access denied. '; });
  assert.equal(await waitForResetNotice(notices, 'uncertain', 0), 'Access denied.');
  await page.locator('span').evaluate(el => { el.hidden = false; });
  await assert.rejects(waitForResetNotice(notices, 'uncertain', 0), /contradictory/);
  await page.setContent('<section id="source-pane"><div role="status">Loading</div></section>');
  await page.evaluate(() => setTimeout(() => { document.querySelector('[role=status]').textContent = 'Deleted.'; }, 80));
  assert.equal(await waitForResetNotice(notices, 'deleted', 2000), 'Deleted.');
});

test('context packs restrict the selected symbol ref in its pinned member or the matching source position', () => {
  const scope = { kind: 'single', vector_digest: target.digest, members: [{ ...member, service_id: null }], unavailable_members: [] };
  const symbol = { ...member, kind: 'symbol', symbol_id: target.id };
  const pack = selectionLocator(symbol, scope);
  const route = '/api/explorer/v1/context/pack';
  assert.ok(pack);
  assert.equal(targetsSelection(target, route, pack), true);
  for (const other of [{ ...symbol, symbol_id: 'sibling' }, { ...symbol, generation_id: 'old' }]) {
    assert.equal(targetsSelection(target, route, { ...pack, selector: { ...pack.selector, ref: other } }), false);
  }
  const file = { ...member, kind: 'file', path: ref.path, content_hash: ref.content_hash };
  assert.equal(targetsSelection(target, route, selectionLocator(file, scope, ref)), true);
});

test('terminal uncertainty is observed after receipt of the matching browser denial', async () => {
  const hit = { status: 403, route: graph, request: { ...query, symbol_query: target.label } };
  const delivered = [];
  const gate = Promise.withResolvers();
  const events = [];
  const result = gradeRestrictedReset(target, delivered, async () => {
    await gate.promise;
    delivered.push(hit);
    events.push('denial');
  }, async () => events.push('terminal'));
  assert.deepEqual(events, []);
  gate.resolve();
  await result;
  assert.deepEqual(events, ['denial', 'terminal']);
  await assert.rejects(gradeRestrictedReset(target, [], async () => {}, async () => events.push('unexpected')), /scoped browser/);
  assert.deepEqual(events, ['denial', 'terminal']);
});
