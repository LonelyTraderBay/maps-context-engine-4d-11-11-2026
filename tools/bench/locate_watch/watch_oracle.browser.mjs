import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';
import { isDeepStrictEqual } from 'node:util';
import { chromium } from 'playwright';

export function gradeSource(expected, actual) {
  for (const key of ['worktree_id', 'profile_id', 'generation_id']) assert.equal(expected.ref[key], expected.member[key], key);
  assert.equal(actual.resolvedID, expected.id, 'symbol_id');
  assert.deepEqual(actual.request, expected.ref);
  assert.deepEqual(actual.response, expected.ref);
  assert.equal(actual.content, expected.content);
  assert.equal(actual.displayed, expected.content);
  assert.equal(actual.path, expected.ref.path);
  assert.equal(actual.hash, expected.ref.content_hash);
  assert.equal(actual.selected, expected.label);
}

export function gradeRaceIDs(shown, held, choice) {
  assert.ok([shown, held, choice].every(Boolean) && new Set([shown, held, choice]).size === 3, 'three distinct symbol IDs');
}

export function targetsSelection(target, route, q) {
  const pin = q?.scope?.pinned_vector;
  const ref = q?.source_ref ?? q?.root?.ref ?? q?.selector;
  const member = pin?.members?.[0] ?? ref;
  const keys = ['worktree_id', 'profile_id', 'generation_id'];
  if (!member || keys.some(key => target.member[key] !== member[key]) ||
      pin && (pin.members.length !== 1 || pin.vector_digest !== target.digest)) return false;
  if (ref && keys.some(key => ref[key] != null && ref[key] !== target.member[key])) return false;
  if (target.hash && ref?.content_hash && ref.content_hash !== target.hash) return false;
  if (route === api + '/graph/query') {
    if (q.symbol_query != null) return q.symbol_query === target.label;
    return q.root?.kind === 'ref' && (ref?.kind === 'file' && ref.path === target.path ||
      ref?.kind === 'symbol' && ref.symbol_id === target.id);
  }
  if (route === api + '/context/pack' && q.selector?.kind === 'ref') {
    const symbol = q.selector.ref;
    return Boolean(pin && q.selector.service_id === member.service_id && symbol?.kind === 'symbol' &&
      symbol.symbol_id === target.id && keys.every(key => symbol[key] === member[key]));
  }
  if (!ref || ref.path !== target.path) return false;
  if (route === api + '/context/pack') return ref.kind === 'source_position' &&
    ref.byte_offset >= target.range.start_byte && ref.byte_offset < target.range.end_byte;
  return route === api + '/source/read' && ref.range?.start_byte <= target.range.start_byte &&
    ref.range.end_byte >= target.range.end_byte;
}

export function gradeRestriction(target, attempts) {
  const count = attempts.filter(a => a.status === 403 && targetsSelection(target, a.route, a.request)).length;
  assert.ok(count, 'missing scoped browser denial for the selected target');
  return count;
}

export async function gradeRestrictedReset(target, attempts, waitForReceipt, observeReset) {
  const relevant = a => a.status === 403 && targetsSelection(target, a.route, a.request);
  if (!attempts.some(relevant)) await waitForReceipt();
  const count = gradeRestriction(target, [...attempts]);
  await observeReset();
  return count;
}

const englishDeletion = /(?:(?:the|this|your) )?(?:selected )?symbol (?:was |is |has been )?(?:deleted|removed)(?: from (?:the |this )(?:index|snapshot))?/;
const vietnameseDeletion = /ký hiệu(?: này| đã chọn| đang chọn| được chọn)? (?:(?:đã (?:bị |được )?|bị )xóa(?: khỏi (?:chỉ mục|index|snapshot)(?: mới| hiện tại)?)?|không còn (?:tồn tại|trong (?:chỉ mục|index|snapshot)(?: mới| hiện tại)?))/;
const selectionDeleted = new RegExp('(?:^|[.!;])\\s*(?:' + englishDeletion.source + '|' + vietnameseDeletion.source + ')\\s*(?=$|[.!;])', 'i');
const paneDeleted = /^\s*(?:deleted|removed|đã (?:bị |được )?xóa)\s*[.!]?\s*$/i;
export function assertsDeletion(message, inSourcePane = false) {
  return selectionDeleted.test(message) || (inSourcePane && paneDeleted.test(message));
}

export async function waitForResetNotice(notices, reason, timeout = 4000) {
  const uncertainText = /(?:chưa|không) (?:thể )?(?:xác minh|xác định|kiểm chứng)|không thể kiểm tra|không (?:đủ|có) quyền|(?:unable to|could not|cannot) verify|unverified|access denied/i;
  const readAccessChanged = /(?:^|[.!;])\s*(?:phạm vi đọc|quyền đọc|phạm vi hoặc quyền đọc) đã thay đổi\s*(?=$|[.!;])/i;
  const deadline = performance.now() + timeout;
  do {
    const visible = await notices.evaluateAll(elements => elements.map(el => ({
      text: el.innerText.trim(), inSourcePane: !!el.closest('#source-pane'),
    })));
    const deleted = visible.find(n => assertsDeletion(n.text, n.inSourcePane));
    const uncertain = visible.find(n => uncertainText.test(n.text) || readAccessChanged.test(n.text));
    const expected = reason === 'deleted' ? deleted : uncertain;
    if (expected) {
      assert.ok(!(reason === 'deleted' ? uncertain : deleted), 'contradictory selection notice');
      return expected.text;
    }
    if (performance.now() >= deadline) break;
    await new Promise(resolve => setTimeout(resolve, 50));
  } while (true);
  assert.fail('missing visible ' + reason + ' notice');
}

const api = '/api/explorer/v1';
const digest = body => createHash('sha256').update(body).digest('hex');
const isOverview = q => q?.root?.kind === 'workspace' && q.node_limit != null &&
  q.directory == null && q.symbol_query == null && !q.neighborhood && !q.kinds?.length;
const named = (nodes, label, path) => nodes.find(n => n.ref.kind === 'symbol' && n.label === label &&
  n.source_refs.some(r => r.path === path));

async function run() {
  const input = createInterface({ input: process.stdin, crlfDelay: Infinity });
  const lines = input[Symbol.asyncIterator]();
  const read = async () => JSON.parse((await lines.next()).value);
  const { url, code, worktree, profile } = await read();
  const base = new URL(url);
  assert.equal(base.href, 'http://127.0.0.1:' + base.port + '/');
  const scenario = process.env.WATCH_PILOT_CASE;
  const evidence = { scenario, passed: false, phases: [], observations: [], sourceRequests: [], schedule: [] };
  const save = () => writeFileSync(process.env.WATCH_PILOT_EVIDENCE, JSON.stringify(evidence, null, 2));
  let browser, bearer;
  try {
    browser = await chromium.launch({ executablePath: process.argv[2], headless: true });
    const context = await browser.newContext({ serviceWorkers: 'block', viewport: { width: 1440, height: 900 } });
    let armed, observedScope;
    const injected = new WeakSet();
    const appLookups = [];
    await context.route('**/*', async route => {
      const req = route.request();
      const at = new URL(req.url());
      if (at.origin !== base.origin) return route.abort();
      const q = req.postDataJSON();
      let restricted;
      const target = armed;
      if (target && q && !isOverview(q) && observedScope) {
        const scope = await observedScope;
        const member = scope?.members?.[0];
        if (scope?.members?.length === 1 && member.worktree_id === worktree && member.profile_id === profile &&
            member.generation_id !== target.prior) restricted = { ...target, member, digest: scope.vector_digest };
      }
      if (restricted && targetsSelection(restricted, at.pathname, q)) {
        const headers = { ...req.headers() };
        headers['x-mce4d-intent'] = 'restricted-fixture';
        const refusal = await route.fetch({ headers });
        assert.equal(refusal.status(), 403, 'fixture boundary must return an Explorer 403');
        injected.add(req);
        return route.fulfill({ response: refusal });
      }
      await route.continue();
    });
    const page = await context.newPage();
    page.setDefaultTimeout(12000);
    if (scenario === 'race') await page.addInitScript(() => {
      const fetch = window.fetch.bind(window);
      window.fetch = async function(input, init) {
        const response = await fetch(input, init);
        if (window.pilotPriorGeneration && response.url.endsWith('/graph/query')) {
          const q = JSON.parse(init.body);
          if (q.root.kind === 'workspace' && q.node_limit && !q.symbol_query && q.directory == null &&
              q.scope.pinned_vector.members[0].generation_id !== window.pilotPriorGeneration) {
            window.pilotPriorGeneration = null;
            await new Promise(resolve => { window.pilotResumeRefresh = resolve; });
          }
        }
        if (window.pilotHold && response.url.endsWith('/source/read')) {
          window.pilotHold = false;
          const body = await response.arrayBuffer();
          const stored = new Response(body, { status: response.status, headers: response.headers });
          window.pilotHeld = { request: JSON.parse(init.body).source_ref, status: response.status,
            data: (await stored.clone().json()).data };
          await new Promise(resolve => { window.pilotRelease = resolve; });
          window.pilotReleased = true;
          return stored;
        }
        return response;
      };
    });
    const graphs = [], sources = [];
    page.on('request', req => {
      if (new URL(req.url()).pathname === api + '/source/read') evidence.sourceRequests.push(req.postDataJSON().source_ref);
    });
    page.on('response', r => {
      const path = new URL(r.url()).pathname;
      if (scenario === 'restricted' && path === api + '/workspace' && r.ok()) {
        observedScope = r.json().then(reply => reply.scope, () => null);
      }
      if (r.status() === 403 && injected.has(r.request())) {
        appLookups.push({ route: path, request: r.request().postDataJSON(), status: r.status() });
      }
      if (path === api + '/graph/query' && r.ok()) graphs.push(r);
      if (path === api + '/source/read' && r.ok()) sources.push(r);
    });
    await page.goto(base.href);
    const bootstrap = page.waitForResponse(r => new URL(r.url()).pathname === api + '/session/bootstrap');
    await page.getByLabel('Mã bootstrap').fill(code);
    await page.getByRole('button', { name: 'Kết nối', exact: true }).click();
    bearer = (await (await bootstrap).json()).data.bearer;
    assert.ok(bearer);
    const button = name => page.getByRole('button', { name, exact: true });
    const label = () => page.locator('.workspace-bar__label').textContent({ timeout: 1500 }).catch(() => null);
    const pane = page.locator('#source-pane');
    const block = pane.locator('.source-code');
    const ready = () => page.waitForFunction(() => [...document.querySelectorAll('button')].some(
      b => b.textContent === 'Tải lại' && !b.disabled));
    async function overview(generation) {
      const replies = graphs.filter(r => {
        const q = r.request().postDataJSON();
        return q.scope.pinned_vector.members[0].generation_id === generation && isOverview(q);
      });
      assert.ok(replies.length, 'missing automatic workspace overview');
      assert.equal(replies[0].request().postDataJSON().node_limit, 200, 'use normal Explorer default');
      const nodes = [], pages = [];
      let scope;
      for (const r of replies) {
        const q = r.request().postDataJSON();
        const data = await r.json();
        scope = data.scope;
        assert.equal(scope.vector_digest, q.scope.pinned_vector.vector_digest);
        const [member] = scope.members;
        assert.deepEqual([member.worktree_id, member.profile_id, member.generation_id], [worktree, profile, generation]);
        nodes.push(...data.data.nodes);
        pages.push({ nodes: data.data.nodes.length, hasMore: data.pagination.next_cursor !== null });
      }
      return { nodes, pages, scope };
    }
    async function focused(scope, path, body) {
      const m = scope.members[0];
      const ref = { kind: 'file', worktree_id: worktree, profile_id: profile, generation_id: m.generation_id,
        path, content_hash: digest(body) };
      let cursor; const nodes = new Map(), seen = new Set();
      do {
        const r = await context.request.post(base.origin + api + '/graph/query', {
          headers: { Authorization: 'Bearer ' + bearer, Origin: base.origin, 'X-MCE4D-Intent': 'explorer' },
          data: { root: { kind: 'ref', ref, service_id: null }, local_file: true,
            scope: { pinned_vector: scope }, node_limit: 200, edge_limit: 500, ...(cursor ? { cursor } : {}) },
        });
        assert.equal(r.status(), 200, 'oracle independently reads focused fixture file ' + path);
        const data = await r.json();
        assert.deepEqual(data.scope, scope);
        for (const node of data.data.nodes) {
          if (nodes.has(node.node_id)) assert.deepEqual(nodes.get(node.node_id), node);
          nodes.set(node.node_id, node);
        }
        cursor = data.pagination.next_cursor;
        assert.ok(!cursor || !seen.has(cursor));
        seen.add(cursor);
      } while (cursor);
      return [...nodes.values()];
    }
    async function openFile(path) {
      if (!await button('Mở tệp ' + path).count()) await button('Thư mục').click();
      await button('Mở tệp ' + path).click();
      await page.getByText('Đồ thị tệp', { exact: true }).waitFor();
      await button('Danh sách').click();
    }
    async function clickSymbol(node) {
      await page.getByLabel('Lọc ký hiệu').fill(node.label);
      await page.locator('.symbol-row').filter({ has: page.getByText(node.label, { exact: true }) }).click();
    }
    async function checkNode(node, body, scope, candidates, requiredRequest) {
      const [ref] = node.source_refs;
      const bytes = Buffer.from(body);
      assert.equal(ref.content_hash, digest(bytes));
      const content = bytes.subarray(ref.range.start_byte, ref.range.end_byte).toString();
      assert.ok(content.includes(node.label));
      const observation = { id: node.ref.symbol_id, generation: scope.members[0].generation_id, ref,
        selected: await label(), displayed: await block.textContent({ timeout: 1200 }).catch(() => null) };
      evidence.observations.push(observation);
      const matches = r => {
        if (requiredRequest && r.request() !== requiredRequest) return false;
        const sent = r.request().postDataJSON().source_ref;
        return sent.generation_id === ref.generation_id && sent.path === ref.path && sent.range.start_byte === ref.range.start_byte &&
          sent.range.end_byte === ref.range.end_byte;
      };
      const response = sources.findLast(matches) ?? await page.waitForResponse(r =>
        new URL(r.url()).pathname === api + '/source/read' && r.ok() && matches(r), { timeout: 4000 }).catch(() => null);
      assert.ok(response, 'missing new source/read for ' + node.label + ' in ' + ref.path + ' at ' + ref.generation_id);
      const data = (await response.json()).data;
      await page.waitForFunction(expected => document.querySelector('.source-code')?.textContent === expected, content, { timeout: 4000 });
      Object.assign(observation, { request: response.request().postDataJSON().source_ref, response: data.source_ref,
        content: data.content, displayed: await block.textContent(), selected: await label(),
        path: await pane.locator('.file-path').textContent(), hash: await pane.locator('.digest').getAttribute('title') });
      const matching = candidates.filter(item => item.ref.kind === 'symbol' && item.label === observation.selected &&
        item.source_refs.some(source => isDeepStrictEqual(source, observation.response)));
      assert.equal(matching.length, 1, 'displayed selection must resolve to one exact symbol');
      observation.resolvedID = matching[0].ref.symbol_id;
      gradeSource({ id: node.ref.symbol_id, ref, content, member: scope.members[0], label: node.label }, observation);
    }
    let selected, raceChoice;
    for (const phase of ['initial', 'add', 'edit', 'delete']) {
      const msg = await read();
      assert.equal(msg.phase, phase);
      if (phase === 'edit' && scenario === 'race') {
        await page.waitForFunction(() => typeof window.pilotResumeRefresh === 'function');
        evidence.schedule.push('next overview response held');
        await clickSymbol(raceChoice);
        await page.waitForFunction(label => document.querySelector('.workspace-bar__label')?.textContent === label, raceChoice.label);
        selected = raceChoice;
        evidence.schedule.push('new manual selection before overview commit');
        await page.evaluate(() => window.pilotResumeRefresh());
      }
      await page.locator('.binding dd[title="' + msg.generation + '"]').waitFor();
      await ready();
      const { nodes, pages, scope } = await overview(msg.generation);
      const stage = { phase, scope, pages };
      evidence.phases.push(stage);
      const file = msg.present.find(item => item.path === 'watch.ts');
      if (phase === 'add' || phase === 'edit') {
        const local = await focused(scope, file.path, file.body);
        const outside = ['outside', 'restricted'].includes(scenario);
        const matches = local.filter(n => n.ref.kind === 'symbol' && /^TwinPilot/.test(n.label));
        const target = selected ? named(local, selected.label, file.path) : matches.find(n =>
          outside === !nodes.some(item => item.ref.symbol_id === n.ref.symbol_id));
        if (!target && !selected && outside && pages.at(-1).hasMore) evidence.fixtureInvalid = 'no excluded twin in the setup overview';
        assert.ok(target, 'fixture requires a symbol with the requested whole-overview membership');
        if (selected) assert.equal(target.ref.symbol_id, selected.ref.symbol_id);
        const inOverview = nodes.some(n => n.ref.symbol_id === target.ref.symbol_id);
        const decoy = named(await focused(scope, 'decoy.ts', process.env.WATCH_PILOT_TWINS), target.label, 'decoy.ts');
        assert.ok(decoy && decoy.ref.symbol_id !== target.ref.symbol_id, 'distinct real same-name sibling');
        Object.assign(stage, { target: target.ref.symbol_id, label: target.label, path: file.path, decoy: decoy.ref.symbol_id, inOverview });
        if (outside && selected && inOverview && pages.at(-1).hasMore) {
          evidence.fixtureInvalid = 'selected twin entered the new overview before grading';
        }
        if (outside) assert.ok(!inOverview && pages.at(-1).hasMore, 'target excluded from every automatic overview page');
        if (scenario === 'inside') assert.ok(inOverview);
        if (phase === 'add') {
          await openFile(file.path);
          await clickSymbol(target);
          await checkNode(target, file.body, scope, local);
          selected = target;
          if (scenario === 'restricted') armed = { prior: msg.generation, id: target.ref.symbol_id,
            label: target.label, path: file.path, range: target.source_refs[0].range };
          if (scenario === 'race') {
            const [older, newer] = matches.filter(n => n.ref.symbol_id !== target.ref.symbol_id);
            raceChoice = newer;
            gradeRaceIDs(target.ref.symbol_id, older.ref.symbol_id, newer.ref.symbol_id);
            stage.raceIDs = { shown: target.ref.symbol_id, held: older.ref.symbol_id, choice: newer.ref.symbol_id };
            await page.evaluate(() => { window.pilotHold = true; });
            await clickSymbol(older);
            await page.waitForFunction(() => typeof window.pilotRelease === 'function');
            const held = await page.evaluate(() => window.pilotHeld);
            const [oldRef] = older.source_refs;
            assert.equal(held.status, 200);
            assert.deepEqual(held.request, oldRef);
            assert.deepEqual(held.data.source_ref, oldRef);
            assert.equal(oldRef.generation_id, msg.generation);
            assert.equal(oldRef.content_hash, digest(file.body));
            assert.equal(held.data.content, Buffer.from(file.body).subarray(oldRef.range.start_byte, oldRef.range.end_byte).toString());
            stage.held = held;
            await page.evaluate(id => { window.pilotPriorGeneration = id; }, msg.generation);
            evidence.schedule.push('older source response held');
          }
        } else if (scenario === 'restricted') {
          const denied = await context.request.post(base.origin + api + '/source/read', {
            headers: { Authorization: 'Bearer ' + bearer, Origin: base.origin, 'X-MCE4D-Intent': 'restricted-fixture' },
            data: { source_ref: target.source_refs[0] },
          });
          assert.equal(denied.status(), 403, 'fixture refusal preflight');
          const expected = { member: scope.members[0], digest: scope.vector_digest, id: target.ref.symbol_id,
            label: target.label, path: file.path, range: target.source_refs[0].range, hash: target.source_refs[0].content_hash };
          stage.restriction = { preflightStatus: denied.status(), generation: msg.generation, route: '/source/read',
            terminalObservedAfterDenial: false };
          try {
            stage.restriction.targetLookups = await gradeRestrictedReset(expected, appLookups, async () => {
              await page.waitForResponse(r => r.status() === 403 && injected.has(r.request()) &&
                targetsSelection(expected, new URL(r.url()).pathname, r.request().postDataJSON()), { timeout: 4000 })
                .catch(() => null);
            }, async () => {
              await checkClosed('uncertain');
              stage.restriction.terminalObservedAfterDenial = true;
            });
          } finally {
            Object.assign(stage.restriction, { interceptedApp403: appLookups.length, appLookups: [...appLookups] });
            stage.notices ??= await page.locator('[role=alert], [role=status], .notice, #source-pane .empty').allInnerTexts();
          }
          armed = null;
          await openFile(file.path);
          const [freshRequest] = await Promise.all([
            page.waitForRequest(r => new URL(r.url()).pathname === api + '/source/read' &&
              isDeepStrictEqual(r.postDataJSON()?.source_ref, target.source_refs[0])),
            clickSymbol(target),
          ]);
          await checkNode(target, file.body, scope, local, freshRequest);
          stage.restoredID = target.ref.symbol_id;
        } else if (scenario === 'deleted') {
          await openFile(file.path);
          await clickSymbol(target);
          await checkNode(target, file.body, scope, local);
        } else if (scenario === 'race') {
          let beforeRelease;
          try {
            await checkNode(target, file.body, scope, local);
          } catch (error) {
            beforeRelease = error;
          }
          if (!beforeRelease) {
            const current = evidence.observations.at(-1);
            await page.evaluate(expected => {
              window.pilotRollback = null;
              window.pilotObserver = new MutationObserver(() => {
                const actual = {
                  selected: document.querySelector('.workspace-bar__label')?.textContent,
                  displayed: document.querySelector('#source-pane .source-code')?.textContent,
                  path: document.querySelector('#source-pane .file-path')?.textContent,
                  hash: document.querySelector('#source-pane .digest')?.title,
                };
                if (Object.keys(actual).some(key => actual[key] !== expected[key])) window.pilotRollback ??= actual;
              });
              window.pilotObserver.observe(document.querySelector('.explorer'), {
                childList: true, subtree: true, characterData: true, attributes: true,
              });
            }, { selected: current.selected, displayed: current.displayed, path: current.path, hash: current.hash });
          }
          await page.evaluate(() => window.pilotRelease());
          evidence.schedule.push('older captured source response released after checking the new selection');
          await page.waitForFunction(() => window.pilotReleased);
          await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
          await checkNode(target, file.body, scope, local);
          if (beforeRelease) throw beforeRelease;
          stage.rollback = await page.evaluate(() => { window.pilotObserver.disconnect(); return window.pilotRollback; });
          assert.equal(stage.rollback, null, 'source or selection reverted after releasing the held response');
          stage.schedule = 'manual choice while next overview was held, then adoption, then older source released';
        } else {
          await checkNode(target, file.body, scope, local);
        }
      }
      if (phase === 'delete' && scenario === 'deleted') {
        assert.ok(msg.absent.some(item => item.path === 'watch.ts'));
        const twin = named(await focused(scope, 'decoy.ts', process.env.WATCH_PILOT_TWINS), selected.label, 'decoy.ts');
        assert.ok(twin && twin.ref.symbol_id !== selected.ref.symbol_id);
        await checkClosed('deleted');
      }
      async function checkClosed(reason) {
        const notices = page.locator('[role=alert]:visible, [role=status]:visible, .notice:visible, #source-pane .empty:visible');
        try {
          await waitForResetNotice(notices, reason);
        } finally {
          Object.assign(stage, { selected: await label(), displayed: await block.textContent({ timeout: 250 }).catch(() => null),
            expectedState: reason, notices: await notices.allInnerTexts() });
        }
        const selectedLabel = await label();
        assert.equal(selectedLabel, 'Workspace đã chọn');
        for (const id of [scope.members[0].generation_id, worktree, profile]) {
          assert.equal(await page.locator('.binding dd[title="' + id + '"]').count(), 1, 'reset in the active bound scope');
        }
        assert.equal(await pane.count(), 1);
        assert.equal(await pane.locator('.source-code, .file-path, .digest').count(), 0, 'clear old source and metadata');
        const text = await waitForResetNotice(notices, reason, 0);
        Object.assign(stage, { selected: selectedLabel, displayed: null, message: text });
      }
      if (phase === 'delete') evidence.passed = true;
      save();
      console.log(phase + ' ' + msg.generation + (['initial', 'delete'].includes(phase) ? ' cleared-source' : ' retained-source'));
    }
  } catch (error) {
    evidence.error = String(error.message).replaceAll(code, '[redacted]');
    if (bearer) evidence.error = evidence.error.replaceAll(bearer, '[redacted]');
    console.error(evidence.error);
    process.exitCode = 1;
  } finally {
    save();
    input.close();
    process.stdin.pause();
    await browser?.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) await run();
