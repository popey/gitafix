import assert from 'node:assert/strict';
import { readdir, readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { render } from 'svelte/server';
import { compile } from 'svelte/compiler';

test('project metrics hide missing counts and keep known zeroes', async () => {
  const file = new URL('../src/lib/components/ProjectMetrics.svelte', import.meta.url);
  const { js } = compile(await readFile(file, 'utf8'), { generate: 'server' });
  // A data URL needs an absolute import for the Svelte server runtime.
  const code = js.code.replaceAll('svelte/internal/server', import.meta.resolve('svelte/internal/server'));
  const { default: Metrics } = await import(`data:text/javascript,${encodeURIComponent(code)}`);
  const html = issue => render(Metrics, { props: { issue } }).body;

  assert.doesNotMatch(html({ repo_stars: null, repo_contributors: null }), /stats-inline|fa-/);
  const partial = html({ repo_stars: 0, repo_forks: null, repo_contributors: 1200 });
  assert.match(partial, /fa-star[^>]*><\/i> 0/);
  assert.doesNotMatch(partial, /fa-code-fork/);
  assert.match(partial, /fa-users[^>]*><\/i> 1\.2k/);
  const forks = html({ repo_forks: 0 });
  assert.match(forks, /fa-code-fork[^>]*><\/i> 0/);
  assert.doesNotMatch(forks, /fa-star|fa-users/);
});

test('all locales explain the programming language and star filters', async () => {
  const locales = new URL('../src/lib/i18n/locales/', import.meta.url);
  for (const file of await readdir(locales)) {
    if (!file.endsWith('.json')) continue;
    const { profile } = JSON.parse(await readFile(new URL(file, locales), 'utf8'));
    for (const key of ['programmingLanguagesHint', 'projectStars', 'starHint']) {
      assert.ok(profile[key]?.trim(), `${file} missing ${key}`);
    }
  }
});
