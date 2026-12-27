import assert from 'node:assert/strict';
import { test } from 'node:test';
import { get } from 'svelte/store';
import { blocks } from '../src/lib/stores/favorites.js';
import {
  currentIssue, error, issues, lastSwipe, loading, remainingCount,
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
    pending.push({ url, body: options.body && JSON.parse(options.body), resolve });
    return promise;
  });
  t.after(() => assert.deepEqual(pending.map(r => r.url), [], 'unexpected requests'));

  return function next(url) {
    const request = pending.shift();
    assert.equal(request?.url, url);
    return {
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

    const blocking = blocks.add('repo', 'example/blocked');
    next('/api/blocks').reply({ success: true });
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
