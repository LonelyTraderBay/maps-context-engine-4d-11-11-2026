import { execFileSync } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import path from 'node:path';

const revision = 'd08c83c17c32dbb7beda1b1fa506ad4e03aaed39';

export function extractGrader(repo, temp) {
  const root = path.join(temp, 'src');
  mkdirSync(root);
  const archive = path.join(temp, 'grader.tar');
  execFileSync('git', ['--no-replace-objects', '-c', 'core.autocrlf=false', '-c', 'core.eol=lf', '-C', repo,
    'archive', '--format=tar', '-o', archive, revision], { env: watchEnvironment(process.env) });
  execFileSync('tar', ['-xf', archive, '-C', root]);
  return root;
}

export function watchEnvironment(inherited) {
  const allowed = ['MCE4D_WIN_TS_FIXTURE', 'MCE4D_WIN_EXPLORER_NODE', 'MCE4D_WIN_EXPLORER_BROWSER'];
  const env = Object.fromEntries(Object.entries(inherited).filter(([key]) =>
    !/^(?:MCE4D_|WATCH_PILOT_|GIT_|GOFLAGS$|GOWORK$|GOENV$|NODE_OPTIONS$|NODE_PATH$)/i.test(key) ||
    allowed.includes(key.toUpperCase())));
  return { ...env, GOFLAGS: '', GOWORK: 'off', GOENV: 'off' };
}

export function watchCheckpoints(output) {
  const pattern = /Windows Explorer (initial|add|edit|delete): automatic SQLite graph\/source at (\S+) \((cleared-source|retained-source)\)\s*$/gm;
  const matches = [...output.matchAll(pattern)];
  const phases = ['initial', 'add', 'edit', 'delete'];
  if (matches.length !== phases.length || !matches.every((match, i) =>
    match[1] === phases[i] && match[3] === (i === 0 || i === 3 ? 'cleared-source' : 'retained-source'))) return null;
  const generations = matches.map(match => match[2]);
  return new Set(generations).size === phases.length ? generations : null;
}
