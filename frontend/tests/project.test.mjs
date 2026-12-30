import assert from 'node:assert/strict';
import { readdir, readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { projectInfo } from '../src/lib/project.js';

const issue = {
  platform: 'gitlab', host: 'gitlab.com', namespace: 'team/subgroup', repo: 'team/subgroup/demo',
  project_id: '1', url: 'https://gitlab.com/team/subgroup/demo/-/issues/42'
};

test('use exact namespaces and independent project identities across sources', () => {
  const project = projectInfo(issue);
  assert.equal(project.label, 'gitlab.com · team/subgroup/demo');
  assert.equal(project.name, 'demo');
  assert.equal(project.namespace, 'team/subgroup');
  assert.equal(project.url, issue.url);
  assert.equal(project.markdown, true);
  assert.equal(project.key, projectInfo({ ...issue, repo: 'renamed' }).key);
  assert.notEqual(project.key, projectInfo({ ...issue, platform: 'github', host: 'github.com' }).key);
  assert.notEqual(project.key, projectInfo({ ...issue, host: 'other.test' }).key);
  assert.notEqual(project.key, projectInfo({ ...issue, project_id: '2' }).key);
});

test('do not invent a namespace or rebuild canonical ticket paths from display names', () => {
  for (const [platform, host, source, repo, url, markdown] of [
    ['launchpad', 'launchpad.net', 'Launchpad', 'ubuntu/+source/pkg', 'https://bugs.launchpad.net/ubuntu/+source/pkg/+bug/42', false],
    ['sourcehut', 'todo.sr.ht', 'SourceHut', '~team/tracker', 'https://todo.sr.ht/~team/tracker/1', false],
    ['codeberg', 'codeberg.org', 'Codeberg', 'team/demo', 'https://codeberg.org/team/demo/issues/1', true]
  ]) {
    const project = projectInfo({ platform, host, repo, url });
    assert.equal(project.namespace, '');
    assert.equal(project.name, repo);
    assert.equal(project.url, url);
    assert.equal(project.source, source);
    assert.equal(project.markdown, markdown);
  }
});

test('fail closed for untrusted web origins, ambiguous paths and API links', () => {
  for (const url of [
    null, '//gitlab.com/project', 'http://gitlab.com/project', 'javascript:alert(1)',
    'https://gitlab.com.evil.test/project', 'https://gitlab.com@evil.test/project',
    'https://user@gitlab.com/project', 'https://gitlab.com:8443/project',
    'https://bugs.launchpad.net/+bug/42', 'https://gitlab.com/api/v4/issues',
    'https://gitlab.com/api/v4', 'https://gitlab.com/%61pi/v4/projects/1',
    'https://gitlab.com/project/', 'https://gitlab.com/p/%64emo', 'https://gitlab.com/p/%C2%80',
    'https://gitlab.com/p/../issues', 'https://gitlab.com/%2Fapi', 'https://gitlab.com/%0a',
    'https://gitlab.com/issues?token=example', 'https://gitlab.com/issues#fragment'
  ]) assert.equal(projectInfo({ ...issue, url }).url, null, String(url));

  const canonical = 'https://gitlab.com/caf%C3%A9/demo/-/issues/1';
  assert.equal(projectInfo({ ...issue, url: canonical }).url, canonical);
  assert.equal(projectInfo({ ...issue, host: 'other.test' }).url, null);
  assert.equal(projectInfo({ ...issue, platform: 'unknown' }).url, null);
});

test('each locale names the source, explains optional profile lookup and labels saved issue states', async () => {
  const locales = new URL('../src/lib/i18n/locales/', import.meta.url);
  for (const file of await readdir(locales)) {
    if (!file.endsWith('.json')) continue;
    const { detail, about, onboarding, savedList } = JSON.parse(await readFile(new URL(file, locales), 'utf8'));
    assert.match(detail.viewOnSource, /\{source\}/, file);
    assert.match(onboarding.github.optional, /GitHub/, file);
    assert.ok(about.creditsSource.trim(), file);
    for (const status of ['open', 'closed', 'unavailable']) {
      assert.ok(savedList[status]?.trim(), `${file} missing ${status} badge`);
      assert.ok(savedList[`${status}Issues`]?.trim(), `${file} missing ${status} group`);
    }
  }
});
