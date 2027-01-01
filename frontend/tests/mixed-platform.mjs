import { strict as assert } from 'node:assert';
import { execFileSync } from 'node:child_process';

const origin = 'http://127.0.0.1:18088';
const hub = 'https://github.com/example/api/issues/';
const lab = 'https://gitlab.com/example/api/-/issues/';
const nested = 'https://gitlab.com/org/sub/api/-/issues/3';
const tracker = 'https://todo.sr.ht/~team/bugs/1';

// index.html references two icon stylesheets. Block them offline and treat
// every other attempt to leave the local app as a test failure.
const stylesheets = new Set([
  'https://cdnjs.cloudflare.com/ajax/libs/font-awesome/6.5.1/css/all.min.css',
  'https://cdn.jsdelivr.net/gh/devicons/devicon@v2.15.1/devicon.min.css'
]);

async function checkDiscovery(page, mobile) {
  const card = page.locator('.card');
  async function details(url) {
    const host = new URL(url).host;
    assert.equal(await card.locator('.project').getAttribute('aria-label'), host + ' · example/api');
    if (mobile) await card.tap();
    else await page.keyboard.press('ArrowUp');
    assert.equal(await page.locator('.modal .issue-link').getAttribute('href'), url);
  }

  await page.addInitScript(() => localStorage.setItem('gitafix_onboarding_complete', 'true'));
  await page.goto(origin);
  // Both projects have identical paths, native IDs, issue numbers and titles.
  for (const url of [lab + '1', hub + '1']) {
    await details(url);
    await page.keyboard.press('Escape');
    await Promise.all([page.waitForResponse('**/api/swipe'), page.keyboard.press('ArrowRight')]);
  }
  await page.reload();
  await details(lab + '2');
  await page.locator('.menu-container > button').click();
  await page.getByRole('button', { name: 'Block this repo' }).click();
  await card.locator('.source-host').filter({ hasText: 'github.com' }).waitFor();

  await page.locator('nav [aria-label="Saved issues"]').click();
  await page.locator('#sort-select').selectOption('repo');
  assert.deepEqual((await page.locator('.group-label').allInnerTexts()).sort(),
    ['github.com · example/api', 'gitlab.com · example/api']);
  assert.equal(await page.locator('.saved-item').count(), 2);

  await page.locator('nav [aria-label="Profile"]').click();
  const count = name => page.getByRole('button', { name, exact: true });
  await count('6 Total in backend database').waitFor();
  await count('4 Match your filters').waitFor();
  async function library(name, urls) {
    await count(name).click();
    const links = page.locator('.issues-table .issue-link');
    await links.first().waitFor();
    assert.deepEqual((await links.evaluateAll(items => items.map(link => link.href))).sort(), urls.sort());
    await page.keyboard.press('Escape');
  }
  await library('2 Saved', [lab + '1', hub + '1']);
  await library('3 Available for you to swipe', [hub + '2', nested, tracker]);

  await page.locator('.logo').click();
  await details(hub + '2');
  await page.keyboard.press('Escape');
  await page.keyboard.press('ArrowRight');
  // The two remaining cards can appear in either order. Verify that undo
  // restores the original card in memory before checking persistence.
  const source = card.locator('.source-host');
  await source.filter({ hasText: /^(gitlab\.com|todo\.sr\.ht)$/ }).waitFor();
  await Promise.all([page.waitForResponse('**/api/swipe/undo'), page.locator('.toast-undo').click()]);
  await source.filter({ hasText: 'github.com' }).waitFor();
  await details(hub + '2');
  await page.keyboard.press('Escape');
  await page.reload();
  await details(hub + '2');
  await page.keyboard.press('Escape');
  await page.locator('nav [aria-label="Profile"]').click();
  await count('3 Available for you to swipe').waitFor();
  await library('2 Saved', [lab + '1', hub + '1']);
}

export async function checkMixedPlatforms(browser, db, startApi) {
  execFileSync('go', ['test', '-C', '../backend', '-run', '^TestMixedPlatformDiscovery$', '-count=1',
    '.', '-args', '-mixed-db', db], { stdio: 'inherit' });
  await startApi(db, [{ platform: 'github' }, { platform: 'gitlab', seeds: [{ id: '42' }] },
    { platform: 'sourcehut', seeds: [{ id: 'bugs' }] }]);
  for (const width of [1280, 390]) {
    const mobile = width === 390;
    const page = await browser.newPage({ locale: 'en-GB', serviceWorkers: 'block',
      hasTouch: mobile, viewport: { width, height: mobile ? 844 : 800 } });
    page.setDefaultTimeout(8000);
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    page.on('response', response => {
      if (response.url().includes('/api/') && !response.ok()) errors.push(response.url() + ' ' + response.status());
    });
    await page.context().routeWebSocket('**/*', socket => {
      errors.push(socket.url());
      return socket.close();
    });
    await page.context().route('**/*', route => {
      const request = route.request();
      if (new URL(request.url()).origin === origin) return route.continue();
      if (request.resourceType() !== 'stylesheet' || !stylesheets.has(request.url())) errors.push(request.url());
      return route.abort();
    });
    try {
      await checkDiscovery(page, mobile);
      assert.deepEqual(errors, []);
      console.log(`Mixed-platform discovery, saves, block and undo passed at ${width}px`);
    } catch (error) {
      console.error(errors, await page.locator('body').innerText());
      throw error;
    } finally {
      await page.close();
    }
  }
}
