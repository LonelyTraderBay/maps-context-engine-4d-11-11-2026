import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const directory = path.dirname(fileURLToPath(import.meta.url));
const [subject, output, ...cases] = process.argv.slice(2);
assert.ok(subject && output && cases.length, 'run.mjs SUBJECT OUTPUT CASE...');
for (const key of ['MCE4D_WIN_PACKAGE_FIXTURE', 'MCE4D_WIN_TS_FIXTURE', 'MCE4D_WIN_EXPLORER_NODE', 'MCE4D_WIN_EXPLORER_BROWSER']) {
  assert.ok(path.isAbsolute(process.env[key] ?? ''), key + ' must name the Windows fixture');
}
const root = path.resolve(subject);
const results = path.resolve(output);
mkdirSync(results, { recursive: true });
const original = path.join(root, 'tests/integration/platform_language_windows_test.go');
const source = readFileSync(original, 'utf8');
function insertOnce(input, needle, addition) {
  assert.equal(input.split(needle).length, 2, 'fixture integration point changed: ' + needle);
  return input.replace(needle, () => addition + needle);
}
const names = Array.from({ length: 8 }, (_, i) => 'TwinPilot' + i);
const twins = value => names.map(name => "export function " + name + "() { return '" + value + "'; }\n").join('');
const all = [];
for (const scenario of cases) {
  assert.ok(['inside', 'outside', 'deleted', 'restricted', 'race', 'legacy'].includes(scenario));
  const destination = path.join(results, scenario);
  mkdirSync(destination, { recursive: true });
  const options = ['test', '-count=1', '-v', '-run', '^TestWindowsPackagedProfileRoleVerification$', './tests/integration'];
  if (scenario !== 'legacy') {
    const files = { 'decoy.ts': twins('decoy') };
    if (['outside', 'restricted'].includes(scenario)) {
      for (let group = 0; group < 12; group++) {
        files['fill' + group + '.ts'] = Array.from({ length: 20 }, (_, i) =>
          'export function F' + group + '_' + i + '() { return 1; }\n').join('');
      }
    }
    const additions = Object.entries(files).map(([name, body]) => 'initial[' + JSON.stringify(name) + '] = ' + JSON.stringify(body)).join('\n\t');
    const anchor = 'version := func(letter string) []windowsLanguageSource {';
    const first = source.indexOf(anchor);
    assert.ok(first >= 0 && source.indexOf('func testPackagedWindowsPython') > first);
    let modified = source.slice(0, first) + additions + '\n\t' + source.slice(first);
    modified = insertOnce(modified, 'return []windowsLanguageSource{{"watch.ts", ts,',
      'pilot := strings.ReplaceAll(' + JSON.stringify(twins('MARK')) + ', "MARK", letter)\n\t\t');
    modified = modified.replace('{"watch.ts", ts, "//', '{"watch.ts", ts, pilot + "//');
    const replacement = path.join(destination, 'language.fixture.go');
    writeFileSync(replacement, modified);
    const overlay = path.join(destination, 'overlay.json');
    writeFileSync(overlay, JSON.stringify({ Replace: { [original]: replacement } }));
    options.splice(1, 0, '-overlay', overlay);
  }
  const driver = scenario === 'legacy' ? path.join(root, 'tests/acceptance/explorer_windows_watch.mjs') : path.join(directory, 'watch_oracle.browser.mjs');
  const evidenceFile = path.join(destination, 'watch-cases.json');
  const invalidFixtures = [];
  for (let attempt = 1; attempt <= 4; attempt++) {
    if (scenario !== 'legacy') writeFileSync(evidenceFile, JSON.stringify({ passed: false, error: 'driver did not finish' }));
    const run = spawnSync('go', options, { cwd: root, stdio: 'inherit', env: {
      ...process.env, MCE4D_WIN_EXPLORER_DRIVER: driver, WATCH_PILOT_CASE: scenario,
      WATCH_PILOT_EVIDENCE: evidenceFile, WATCH_PILOT_TWINS: twins('decoy'),
    } });
    if (run.error) throw run.error;
    const evidence = scenario === 'legacy' ? {} : JSON.parse(readFileSync(evidenceFile, 'utf8'));
    if (evidence.fixtureInvalid) {
      const snapshot = 'invalid-fixture-' + attempt + '.json';
      writeFileSync(path.join(destination, snapshot), JSON.stringify(evidence, null, 2));
      invalidFixtures.push({ snapshot, reason: evidence.fixtureInvalid });
      if (attempt < 4) continue;
    }
    all.push({ scenario, ...evidence, invalidFixtures, harnessExit: run.status,
      passed: run.status === 0 && (scenario === 'legacy' || evidence.passed === true) });
    break;
  }
  writeFileSync(path.join(results, 'watch-cases.json'), JSON.stringify(all, null, 2));
}
process.exitCode = all.every(item => item.passed) ? 0 : 1;
