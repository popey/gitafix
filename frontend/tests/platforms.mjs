import { strict as assert } from 'node:assert';

const github = { platform: 'github' };
const gitlab = { platform: 'gitlab', seeds: [{ id: '42' }] };
const origin = 'http://127.0.0.1:18088';

async function settings(page) {
  await page.locator('nav [aria-label="Profile"]').click();
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByText('App Language', { exact: true }).waitFor();
}

async function change(page, action) {
  const [response] = await Promise.all([
    page.waitForResponse(r => r.url().endsWith('/api/preferences') && r.request().method() === 'POST'),
    action()
  ]);
  assert.equal(response.status(), 200);
  return response.request().postDataJSON();
}

async function checkConcurrentSettings(browser, width) {
  const context = await browser.newContext({ locale: 'en-GB', serviceWorkers: 'block',
    viewport: { width, height: 844 } });
  context.setDefaultTimeout(8000);
  await context.route('**/*', route => new URL(route.request().url()).origin === origin
    ? route.continue() : route.abort());
  await context.addInitScript(() => localStorage.setItem('gitafix_onboarding_complete', 'true'));
  try {
    // Open sequentially so the second tab inherits the first tab's session.
    const first = await context.newPage();
    const second = await context.newPage();
    for (const tab of [first, second]) {
      await tab.goto(origin);
      await settings(tab);
    }
    const stars = tab => tab.locator('#vibrancy');
    const lab = first.getByRole('button', { name: 'GitLab', exact: true });
    const all = first.getByRole('button', { name: 'All enabled platforms' });
    await change(second, () => stars(second).selectOption('10'));
    assert.equal(await stars(first).inputValue(), '0');
    await change(first, () => lab.click());
    await first.reload();
    await settings(first);
    assert.equal(await stars(first).inputValue(), '10');
    assert.equal(await lab.getAttribute('aria-pressed'), 'true');

    // Keep a failed filter edit and a subsequent platform change together.
    await first.route('**/api/preferences', route => route.fulfill({ status: 503 }), { times: 1 });
    await stars(first).selectOption('1');
    await first.getByRole('alert').waitFor();
    const [combined] = await Promise.all([
      change(first, () => all.click()), first.waitForResponse('**/api/stats')
    ]);
    assert.equal(combined.min_repo_stars, 1);
    assert.equal(combined.platforms, null);
    const alone = await change(first, () => lab.click());
    assert.deepEqual(alone, { platforms: ['gitlab'] });
    const reset = await change(first, () => all.click());
    assert.deepEqual(reset, { platforms: null });
    await second.reload();
    await settings(second);
    assert.equal(await stars(second).inputValue(), '1');
    console.log(`Concurrent settings and platform-only updates passed at ${width}px`);
  } finally {
    await context.close();
  }
}

export async function checkPlatforms(browser, db, startApi) {
  for (const width of [390, 1280]) {
    await startApi(db, [github, gitlab]);
    await checkConcurrentSettings(browser, width);
    await startApi(db, [github, gitlab]);
    const page = await browser.newPage({ locale: 'en-GB', serviceWorkers: 'block', viewport: { width, height: 844 } });
    page.setDefaultTimeout(8000);
    await page.route('**/*', route => new URL(route.request().url()).origin === origin
      ? route.continue() : route.abort());
    await page.addInitScript(() => localStorage.setItem('gitafix_onboarding_complete', 'true'));
    const platforms = page.getByRole('region', { name: 'Issue platforms' });
    const button = name => platforms.getByRole('button', { name, exact: true });
    const all = button('All enabled platforms');
    const lab = button('GitLab');
    const card = page.locator('.card .source-host');
    try {
      await page.goto(origin);
      await card.waitFor();
      await settings(page);
      assert.equal(await all.getAttribute('aria-pressed'), 'true');
      // Close a slow library request, then reopen the same list under
      // different filters before the old response is delivered.
      const pending = Promise.withResolvers();
      await page.route('**/api/library/filtered?*', async route => {
        const response = await route.fetch();
        pending.resolve({ route, response });
      }, { times: 1 });
      const stats = page.locator('.tabs .tab').first();
      const filtered = page.getByRole('button', { name: /Match your filters/ });
      await stats.click();
      await filtered.click();
      const old = await pending.promise;
      await page.keyboard.press('Escape');
      await page.locator('.tabs .tab').last().click();
      await change(page, () => button('GitHub').press('Space'));
      await stats.click();
      await filtered.click();
      await page.locator('.issues-table .issue-link').first().waitFor();
      await old.route.fulfill({ response: old.response });
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      assert.deepEqual(await page.locator('.issues-table .source-host').allInnerTexts(), ['github.com', 'github.com']);
      await page.keyboard.press('Escape');
      await page.locator('.logo').click();
      assert.equal(await card.innerText(), 'github.com');
      await Promise.all([page.waitForResponse('**/api/swipe'), page.keyboard.press('ArrowRight')]);
      await settings(page);
      await change(page, () => lab.click());
      // Leave Profile before a failed write finishes, then retry the same
      // selection. No count or card from the previous filters can be used.
      const release = Promise.withResolvers();
      await page.route('**/api/preferences', async route => {
        await release.promise;
        await route.fulfill({ status: 503 });
      }, { times: 1 });
      await Promise.all([page.waitForRequest('**/api/preferences'), button('GitHub').click()]);
      await page.locator('.tabs .tab').first().click();
      assert.ok(await page.getByRole('button', { name: /Match your filters/ }).isDisabled());
      await page.locator('.logo').click();
      release.resolve();
      await page.getByRole('alert').getByRole('button', { name: 'Settings' }).click();
      assert.equal(await lab.getAttribute('aria-pressed'), 'true');
      const retry = await change(page, () => page.getByRole('button', { name: 'Retry' }).click());
      assert.deepEqual(retry, { platforms: ['gitlab'] });
      assert.equal(await lab.isDisabled(), true);
      assert.ok(await platforms.evaluate(el => el.scrollWidth <= el.clientWidth));
      if (process.env.SCREENSHOT_DIR) {
        await page.screenshot({ path: `${process.env.SCREENSHOT_DIR}/selection-${width}.png` });
      }
      const [response] = await Promise.all([page.waitForResponse('**/api/issues?*'), page.reload()]);
      assert.deepEqual((await response.json()).issues.map(i => i.platform), ['gitlab', 'gitlab', 'gitlab']);
      await settings(page);
      assert.equal(await lab.getAttribute('aria-pressed'), 'true');
      await startApi(db);
      await page.reload();
      await page.locator('.empty').getByRole('button', { name: 'Settings' }).click();
      await page.getByText(/Some selected platforms are unavailable/).waitFor();
      assert.equal(await lab.count(), 0);
      await change(page, () => all.press('Enter'));
      await page.reload();
      assert.equal(await card.innerText(), 'github.com');
      await settings(page);
      assert.equal(await platforms.count(), 0);
      await page.locator('nav [aria-label="Saved issues"]').click();
      await page.locator('.saved-item').click();
      assert.equal(await page.locator('.modal .issue-link').getAttribute('href'),
        'https://github.com/example/api/issues/1');
      console.log(`Platform selection, reload, disabled source and saved link passed at ${width}px`);
    } catch (error) {
      console.error(await page.locator('body').innerText());
      throw error;
    } finally {
      await page.close();
    }
  }
}
