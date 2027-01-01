import { strict as assert } from 'node:assert';
import { execFileSync } from 'node:child_process';

const github = { platform: 'github' };
const gitlab = { platform: 'gitlab', seeds: [{ id: '42' }] };
const codeberg = { platform: 'codeberg', seeds: [{ id: 'demo/tools' }] };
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

async function checkConcurrentSettings(browser, width, restartApi) {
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

    await restartApi();
    // Both tabs start with three explicit choices and GitLab preferred.
    const preference = tab => tab.getByRole('combobox', { name: 'Preferred platform' });
    for (const name of ['GitHub', 'GitLab', 'Codeberg']) {
      await change(first, () => first.getByRole('button', { name, exact: true }).click());
    }
    await change(first, () => preference(first).selectOption('gitlab'));
    for (const tab of [first, second]) {
      await tab.reload();
      await settings(tab);
      assert.equal(await preference(tab).inputValue(), 'gitlab');
    }
    await change(second, () => preference(second).selectOption('github'));
    const [selection] = await Promise.all([
      change(first, () => lab.click()), first.waitForResponse('**/api/stats')
    ]);
    assert.equal(await preference(first).inputValue(), 'github');
    await first.reload();
    await settings(first);
    assert.equal(await preference(first).inputValue(), 'github');
    assert.deepEqual(selection, { platforms: ['github', 'codeberg'] });

    // The second tab can still try to prefer GitLab. Once Settings reopens,
    // the now-invalid edit must not leave an empty form to retry.
    async function reopenAfterFailure(tab) {
      await tab.getByRole('alert').waitFor();
      await tab.locator('.logo').click();
      await tab.getByRole('alert').getByRole('button', { name: 'Settings' }).click();
      await tab.getByText('App Language', { exact: true }).waitFor();
    }
    await preference(second).selectOption('gitlab');
    await reopenAfterFailure(second);
    assert.equal(await preference(second).inputValue(), 'github');
    assert.equal(await second.getByRole('button', { name: 'Retry' }).count(), 0);
    assert.equal(await stars(second).inputValue(), '1');

    // A failed deselection must only reset the original preference, even
    // when a newer one is outside the failed subset on reopening Settings.
    await change(first, () => all.click());
    await first.route('**/api/preferences', route => route.fulfill({ status: 503 }), { times: 1 });
    await lab.click();
    await first.getByRole('alert').waitFor();
    await change(second, () => preference(second).selectOption('codeberg'));
    await reopenAfterFailure(first);
    const restored = await change(first, () => all.click());
    assert.deepEqual(restored, { platforms: null, clear_preferred_if: 'github' });
    await first.reload();
    await settings(first);
    assert.equal(await preference(first).inputValue(), 'codeberg');
    console.log(`Concurrent settings and platform-only updates passed at ${width}px`);
  } finally {
    await context.close();
  }
}

export async function checkPlatforms(browser, db, startApi) {
  for (const width of [390, 1280]) {
    const restart = () => startApi(db, [github, gitlab, codeberg]);
    await restart();
    await checkConcurrentSettings(browser, width, restart);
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

export async function checkPreference(browser, db, startApi) {
  const sources = [github, gitlab, codeberg];
  await startApi(db, sources);
  execFileSync('sqlite3', [db, `
    WITH RECURSIVE nums(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n<300)
    INSERT INTO issues (github_id,repo,title,description,url,repo_stars,created_at,beginner_score)
    SELECT n,'demo/repo'||n,'Update examples','Refresh the introductory examples',
      'https://github.com/demo/repo'||n||'/issues/1',20,CURRENT_TIMESTAMP,3 FROM nums;
    INSERT INTO issues (platform,host,external_id,project_id,repo,title,description,url,created_at,beginner_score)
    VALUES ('gitlab','gitlab.com','1','42','demo/tools','Add a tutorial','Add a tutorial for beginners',
      'https://gitlab.com/demo/tools/-/issues/1',CURRENT_TIMESTAMP,0);`]);
  for (const width of [390, 1280]) {
    await startApi(db, sources);
    const page = await browser.newPage({ locale: 'en-GB', serviceWorkers: 'block', viewport: { width, height: 844 } });
    page.setDefaultTimeout(8000);
    await page.route('**/*', route => new URL(route.request().url()).origin === origin
      ? route.continue() : route.abort());
    await page.addInitScript(() => localStorage.setItem('gitafix_onboarding_complete', 'true'));
    const select = page.getByRole('combobox', { name: 'Preferred platform' });
    const card = page.locator('.card .source-host');
    const prefer = id => change(page, () => select.selectOption(id));
    const logo = page.locator('.logo');
    const lab = page.getByRole('button', { name: 'GitLab', exact: true });
    try {
      await page.goto(origin);
      assert.equal(await card.innerText(), 'github.com');
      await settings(page);
      assert.equal(await select.inputValue(), '');
      assert.deepEqual(await select.locator('option').allTextContents(),
        ['No preference', 'GitHub', 'GitLab', 'Codeberg']);
      // Rapid switches and retries must not overwrite unrelated settings.
      const writes = [];
      const resume = Promise.withResolvers();
      await page.route('**/api/preferences', async route => {
        writes.push(route.request().postDataJSON());
        if (writes.length === 1) await resume.promise;
        if (writes.length === 2) return route.fulfill({ status: 503 });
        return route.continue();
      }, { times: 3 });
      await select.selectOption('codeberg');
      await select.selectOption('github');
      resume.resolve();
      await page.getByRole('alert').waitFor();
      await change(page, () => page.getByRole('button', { name: 'Retry' }).click());
      assert.deepEqual(writes, ['codeberg', 'github', 'github'].map(preferred_platform => ({ preferred_platform })));
      await logo.click();
      assert.equal(await card.innerText(), 'github.com');

      // Hold a GitHub-first response while changing only the ordering.
      const release = Promise.withResolvers();
      const delayed = Promise.withResolvers();
      await page.route('**/api/issues?*', async route => {
        const response = await route.fetch();
        delayed.resolve();
        await release.promise;
        await route.fulfill({ response });
      }, { times: 1 });
      await page.reload();
      await delayed.promise;
      await settings(page);
      assert.equal(await select.inputValue(), 'github');
      await change(page, () => select.press('ArrowDown'));
      assert.equal(await select.inputValue(), 'gitlab');
      assert.ok(await select.evaluate(el => el.getBoundingClientRect().right <= innerWidth));
      if (process.env.SCREENSHOT_DIR) {
        await page.screenshot({ path: `${process.env.SCREENSHOT_DIR}/preference-${width}.png` });
      }
      await Promise.all([page.waitForResponse('**/api/issues?*'), Promise.resolve().then(release.resolve)]);
      await logo.click();
      assert.equal(await card.innerText(), 'gitlab.com');
      await page.reload();
      assert.equal(await card.innerText(), 'gitlab.com');
      await settings(page);
      assert.equal(await select.inputValue(), 'gitlab');
      // Deselecting the preferred source resets the bias even if that
      // write fails and the reader immediately switches back to All.
      await page.route('**/api/preferences', route => route.fulfill({ status: 503 }), { times: 1 });
      await page.getByRole('button', { name: 'GitHub', exact: true }).click();
      await page.getByRole('alert').waitFor();
      assert.equal(await select.count(), 0);
      await change(page, () => page.getByRole('button', { name: 'All enabled platforms' }).click());
      await page.reload();
      await card.waitFor();
      await settings(page);
      assert.equal(await select.inputValue(), '');
      // Finish the stats refresh before restarting the disposable API.
      await Promise.all([page.waitForResponse('**/api/stats'), prefer('gitlab')]);
      await startApi(db);
      await page.reload();
      assert.equal(await card.innerText(), 'github.com');
      await settings(page);
      assert.equal(await select.count(), 0);
      await startApi(db, sources);
      await page.reload();
      assert.equal(await card.innerText(), 'github.com');
      await settings(page);
      assert.equal(await select.inputValue(), '');
      await prefer('gitlab');
      await logo.click();
      assert.equal(await card.innerText(), 'gitlab.com');
      await Promise.all([page.waitForResponse('**/api/swipe'), page.keyboard.press('ArrowLeft')]);
      await page.reload();
      assert.equal(await card.innerText(), 'github.com');
      await settings(page);
      await change(page, () => lab.click());
      await logo.click();
      await page.locator('.card-stack .empty').waitFor();
      console.log(`Platform preference, switching, persistence and exhaustion passed at ${width}px`);
    } catch (error) {
      console.error(await page.locator('body').innerText());
      throw error;
    } finally {
      await page.close();
    }
  }
}
