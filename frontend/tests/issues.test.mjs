import assert from 'node:assert/strict';
import { test } from 'node:test';
import { get } from 'svelte/store';
import { blocks, favorites, hasTarget, issueTarget, targetLabel } from '../src/lib/stores/favorites.js';
import {
  currentIssue, error, fetchIssues, failedFilters, saveFilters, issues, lastSwipe, loading, remainingCount,
  resetIssues, swipe, undoLastSwipe
} from '../src/lib/stores/issues.js';

const feed = '/api/issues?limit=16';
const cards = (...ids) => ids.map(id => ({ id, github_id: id + 100 }));

// Keep the real API client and control the order in which fetch calls finish.
function mockApi(t) {
  resetIssues();
  const pending = [];
  t.mock.method(globalThis, 'fetch', (url, options) => {
    const { promise, resolve } = Promise.withResolvers();
    pending.push({ url, method: options.method, body: options.body && JSON.parse(options.body), resolve });
    return promise;
  });
  t.after(() => assert.deepEqual(pending.map(r => r.url), [], 'unexpected requests'));

  return function next(url) {
    const request = pending.shift();
    assert.equal(request?.url, url);
    return {
      method: request.method,
      body: request.body,
      reply(data, status = 200) {
        request.resolve(Response.json(data, { status }));
      }
    };
  };
}

async function record(next, id) {
  const result = swipe('left');
  const request = next('/api/swipe');
  assert.equal(request.body.issue_id, id);
  request.reply({ swipe_id: id + 200 });
  await result;
}

// Preloads run in the background. Drain the mock response's promise chain.
async function finishFeed(request, items, status = 200) {
  request.reply({ issues: items }, status);
  await new Promise(setImmediate);
}

test('preload once at four remaining cards and merge by local ID in order', async t => {
  const next = mockApi(t);
  issues.set(cards(1, 2, 3, 4, 5, 6));
  await record(next, 1);
  assert.equal(get(remainingCount), 5);
  assert.equal(get(loading), false);

  await record(next, 2);
  assert.equal(get(remainingCount), 4);
  assert.equal(get(loading), true);
  const preload = next(feed);
  await record(next, 3);
  assert.equal(get(currentIssue).id, 4);

  await finishFeed(preload, [{ id: 1, github_id: 999 }, ...cards(6, 7, 7, 8)]);
  assert.deepEqual(get(issues), cards(1, 2, 3, 4, 5, 6, 7, 8));
  assert.equal(get(currentIssue).id, 4);
  assert.equal(get(remainingCount), 5);
  assert.equal(get(loading), false);
});

for (const status of [200, 503]) {
  test(`a pre-block preload returning ${status} cannot affect the replacement feed`, async t => {
    const next = mockApi(t);
    issues.set(cards(1, 2, 3, 4, 5));
    await record(next, 1);
    const old = next(feed);

    const target = { platform: 'github', host: 'github.com', item_type: 'repo',
      target_id: '77', item_name: 'example/blocked' };
    const blocking = blocks.add(target);
    const block = next('/api/blocks');
    assert.deepEqual(block.body, target);
    block.reply({ success: true });
    assert.equal(await blocking, true);
    const replacement = next(feed);
    assert.equal(get(lastSwipe), null);

    await finishFeed(old, cards(6), status);
    assert.deepEqual(get(issues), []);
    assert.equal(get(currentIssue), null);
    assert.equal(get(loading), true);
    assert.equal(get(error), null);

    await finishFeed(replacement, cards(11, 12));
    assert.deepEqual(get(issues), cards(11, 12));
    assert.equal(get(currentIssue).id, 11);
    assert.equal(get(loading), false);
    assert.equal(get(error), null);
  });

  test(`a swipe returning ${status} after a filter reset cannot restore undo or preload`, async t => {
    const next = mockApi(t);
    issues.set(cards(1, 2));
    const result = swipe('right');
    const old = next('/api/swipe');

    resetIssues();
    issues.set(cards(11, 12));
    old.reply({ swipe_id: 201 }, status);
    assert.equal(await result, null);
    assert.equal(get(loading), false);
    assert.equal(get(currentIssue).id, 11);
    assert.equal(get(lastSwipe), null);
  });
}

test('a failed swipe offers no success toast or undo for the previous card', async t => {
  const next = mockApi(t);
  const log = t.mock.method(console, 'error', () => {});
  issues.set(cards(1, 2, 3, 4, 5, 6, 7));
  await record(next, 1);
  const failed = swipe('right');
  next('/api/swipe').reply({}, 503);
  assert.equal(await failed, null);
  assert.equal(log.mock.callCount(), 1);
  assert.equal(get(currentIssue).id, 3);
  assert.equal(get(lastSwipe), null);
  assert.equal(await undoLastSwipe(), false);
});

for (const order of ['before', 'after']) {
  test(`an undo finishing ${order} the newer swipe response cannot rewind the feed`, async t => {
    const next = mockApi(t);
    issues.set(cards(1, 2, 3, 4, 5, 6, 7));
    await record(next, 1);
    const undo = undoLastSwipe();
    const old = next('/api/swipe/undo');
    assert.equal(old.body.swipe_id, 201);

    const newer = swipe('right');
    const request = next('/api/swipe');
    async function confirmSwipe() {
      request.reply({ swipe_id: 202 });
      await newer;
    }
    if (order === 'after') await confirmSwipe();
    old.reply({ success: true });
    assert.equal(await undo, false);
    assert.equal(get(currentIssue).id, 3);
    if (order === 'before') await confirmSwipe();

    assert.equal(get(lastSwipe).issue.id, 2);
    const retry = undoLastSwipe();
    const latest = next('/api/swipe/undo');
    assert.equal(latest.body.swipe_id, 202);
    latest.reply({ success: true });
    assert.equal(await retry, true);
    assert.equal(get(currentIssue).id, 2);
    assert.equal(get(lastSwipe), null);
  });
}

test('out-of-order swipe responses preserve the most recent swipe', async t => {
  const next = mockApi(t);
  issues.set(cards(1, 2, 3, 4, 5, 6, 7));
  const first = swipe('right');
  const delayed = next('/api/swipe');
  await record(next, 2);
  delayed.reply({ swipe_id: 201 });
  assert.equal(await first, null);
  assert.equal(get(currentIssue).id, 3);
  assert.equal(get(lastSwipe).issue.id, 2);
  assert.equal(get(lastSwipe).swipeId, 202);
});

test('targets distinguish hosts, projects and parent groups across renames', () => {
  const issue = { platform: 'gitlab', host: 'gitlab.com', project_id: '47', repo: 'org/sub/demo',
    namespace_id: '47', namespace: 'org/sub' };
  const project = issueTarget(issue, 'repo');
  const group = issueTarget(issue, 'org');
  assert.equal(group.item_name, 'org/sub');
  assert.equal(targetLabel(group), 'gitlab.com · org/sub');
  assert.equal(hasTarget([project], group), false);
  assert.equal(hasTarget([project], issueTarget({ ...issue, repo: 'renamed/project' }, 'repo')), true);
  for (const change of [{ host: 'other.test' }, { platform: 'other' }, { project_id: '48' }]) {
    assert.equal(hasTarget([project], issueTarget({ ...issue, ...change }, 'repo')), false);
  }
  assert.equal(issueTarget({ ...issue, namespace: '', namespace_id: '' }, 'org'), null);
  assert.equal(issueTarget({ ...issue, namespace_id: '' }, 'org'), null);
});

test('favourites and profile removals carry identity without submitting row metadata', async t => {
  const next = mockApi(t);
  const target = { platform: 'gitlab', host: 'gitlab.com', item_type: 'org',
    item_name: 'team/sub', target_id: '77' };
  const row = { ...target, id: 1, created_at: '2026-01-01' };
  const adding = favorites.add(target);
  const create = next('/api/favorites');
  assert.equal(create.method, 'POST');
  assert.deepEqual(create.body, target);
  create.reply({ success: true });
  await new Promise(setImmediate);
  next('/api/favorites').reply({ favorites: [row] });
  assert.equal(await adding, true);
  assert.ok(hasTarget(get(favorites), target));

  for (const [name, list] of [['favorites', favorites], ['blocks', blocks]]) {
    const removing = list.remove(row);
    const request = next(`/api/${name}`);
    assert.equal(request.method, 'DELETE');
    assert.deepEqual(request.body, target);
    request.reply({ success: true });
    await new Promise(setImmediate);
    next(`/api/${name}`).reply({ [name]: [] });
    await removing;
    assert.deepEqual(get(list), []);
  }
});

test('only provisional GitHub targets follow a newly learned ID by path', () => {
  const current = { platform: 'github', host: 'github.com', item_type: 'repo',
    target_id: '77', item_name: 'Team/Demo' };
  const pending = { ...current, target_id: 'path:team/demo' };
  assert.equal(hasTarget([current], pending), true);
  assert.equal(hasTarget([pending], current), true);
  assert.equal(hasTarget([current], { ...current, target_id: '78' }), false);
  assert.equal(hasTarget([{ ...current, host: 'other.test' }], { ...pending, host: 'other.test' }), false);
});

test('a delayed initial list cannot undo a block or favourite', async t => {
  const next = mockApi(t);
  const target = { platform: 'gitlab', host: 'gitlab.com', item_type: 'repo',
    target_id: '77', item_name: 'org/demo' };
  const existing = { ...target, platform: 'github', host: 'github.com' };
  for (const [name, list] of [['blocks', blocks], ['favorites', favorites]]) {
    const path = `/api/${name}`;
    const initial = list.load();
    const stale = next(path);
    const adding = list.add(target);
    next(path).reply({ success: true });
    await new Promise(setImmediate);
    if (list === blocks) {
      assert.ok(hasTarget(get(blocks), target));
      await finishFeed(next(feed), cards(8));
    }
    next(path).reply({ [name]: [existing, target] });
    await adding;
    await new Promise(setImmediate);
    stale.reply({ [name]: [existing] });
    await initial;
    assert.deepEqual(get(list), [existing, target]);
  }
});

test('filter writes serialize, invalidate preloads and gate a remounted feed', async t => {
  const next = mockApi(t);
  const stale = fetchIssues();
  const previous = next(feed);
  const first = saveFilters({ platforms: ['github'] });
  const saving = next('/api/preferences');
  const second = saveFilters({ platforms: ['gitlab'] });
  const replacement = fetchIssues();
  await finishFeed(previous, cards(1));
  await stale;
  assert.equal(get(currentIssue), null);
  assert.equal(get(loading), true);
  saving.reply({});
  await first;
  const last = next('/api/preferences');
  assert.deepEqual(last.body.platforms, ['gitlab']);
  last.reply({});
  await second;
  await finishFeed(next(feed), cards(2));
  await replacement;
  assert.equal(get(currentIssue).id, 2);
});

test('failed filter change keeps cards hidden until a successful retry', async t => {
  const next = mockApi(t);
  const selection = { platforms: ['gitlab'] };
  issues.set(cards(1));
  const saving = saveFilters(selection, 'github');
  const request = next('/api/preferences');
  assert.deepEqual(request.body, selection);
  request.reply({}, 503);
  assert.equal(await saving, null);
  await fetchIssues();
  assert.deepEqual(get(failedFilters), { preferences: selection, pendingReset: 'github' });
  assert.equal(get(currentIssue), null);
  const retry = saveFilters(selection);
  next('/api/preferences').reply({ success: true, preferred_platform: '' });
  assert.equal((await retry).preferred_platform, '');
  assert.equal(get(failedFilters), null);
});
