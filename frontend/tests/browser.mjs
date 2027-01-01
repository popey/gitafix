import { chromium } from 'playwright';
import { strict as assert } from 'node:assert';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';
import { preview } from 'vite';
import { checkMixedPlatforms } from './mixed-platform.mjs';
import { checkPlatforms, checkPreference } from './platforms.mjs';

const dir = mkdtempSync(join(tmpdir(), 'gitafix-test-'));
const binary = join(dir, 'gitafix');
const db = join(dir, 'test.db');
const env = { ...process.env, PORT: '15010', CONFIG_PATH: '../config.json',
  ISSUE_SOURCES: '', GITHUB_TOKEN: '', GITLAB_TOKEN: '', CODEBERG_TOKEN: '', SOURCEHUT_TOKEN: '',
  DATABASE_PATH: db, LEGACY_MIGRATION_UNTIL: new Date(Date.now() + 600000).toISOString() };
const sql = query => execFileSync('sqlite3', [db, query], { encoding: 'utf8' }).trim();
const legacy = '58f49bf8-ad09-4f31-a0b3-752477fedfb9';

async function selectLanguage(page, language) {
  const next = page.locator('.btn-next');
  await next.click();
  await next.click();
  await page.locator('.skills-grid button').first().click();
  await next.click();
  await page.locator('.language-btn').filter({ hasText: language }).click();
  await next.click();
}

async function checkProjectLink(page, source, url) {
  const link = page.locator('.modal .issue-link');
  assert.equal(await link.innerText(), `View on ${source}`);
  assert.equal(await link.getAttribute('href'), url);
  assert.equal(await link.getAttribute('rel'), 'noopener noreferrer');
  assert.ok(await page.locator('.modal').evaluate(el => el.scrollWidth <= el.clientWidth));
  await page.locator('.modal .skip').press('Tab');
  assert.ok(await link.evaluate(el => el === document.activeElement));
}

async function checkCodeberg() {
  await startApi(db, [{ platform: 'codeberg', seeds: [{ id: 'demo/tools' }] }]);
  const url = 'https://codeberg.org/demo/tools/issues/8';
  sql(`INSERT INTO issues (platform,host,external_id,project_id,namespace_id,namespace,repo,
    project_url,lookup_key,title,language,description,repo_stars,tags,url,created_at)
    VALUES ('codeberg','codeberg.org','301','12','3','demo','demo/tools',
      'https://codeberg.org/demo/tools','8','Add a command line example','Go',
      'Show how to run **tools** on a sample file.',0,'["starter"]','${url}',CURRENT_TIMESTAMP)`);
  for (const width of [390, 1280]) {
    const page = await browser.newPage({ locale: 'en-GB', serviceWorkers: 'block', viewport: { width, height: 844 } });
    page.setDefaultTimeout(8000);
    await page.route('**/*', route => new URL(route.request().url()).origin === 'http://127.0.0.1:18088'
      ? route.continue() : route.abort());
    await page.addInitScript(() => localStorage.setItem('gitafix_onboarding_complete', 'true'));
    try {
      await page.goto('http://127.0.0.1:18088/');
      await page.locator('.card').filter({ hasText: 'Add a command line example' }).press('Enter');
      await checkProjectLink(page, 'Codeberg', url);
      assert.equal(await page.locator('.modal .source-host').innerText(), 'codeberg.org');
      if (process.env.SCREENSHOT_DIR) {
        await page.screenshot({ path: `${process.env.SCREENSHOT_DIR}/codeberg-${width}.png` });
      }
      await page.keyboard.press('Escape');
      await Promise.all([page.waitForResponse('**/api/swipe'), page.keyboard.press('ArrowRight')]);
      await page.reload();
      await page.locator('nav [aria-label="Saved issues"]').click();
      await page.locator('.saved-item .item-content').click();
      assert.equal(await page.locator('.modal .issue-link').getAttribute('href'), url);
      console.log(`Codeberg link, save and reload passed at ${width}px`);
    } finally {
      await page.close();
    }
  }
}

async function checkNativeDismissal(page, opener) {
  const dialog = page.locator('dialog');
  await dialog.evaluate(el => el.requestClose());
  await dialog.waitFor({ state: 'detached' });
  assert.ok(await opener.evaluate(el => el === document.activeElement));
  await page.keyboard.press('Enter');
  await page.locator('dialog:modal').waitFor();
}

async function checkSourceActions(page) {
  const path = 'ubuntu/+source/' + 'long-package-name-'.repeat(6) + 'demo';
  const url = `https://bugs.launchpad.net/${path}/+bug/1`;
  const description = '**Plain** <img src="https://example.org/unsafe">';
  await page.locator('.card-stack .empty').waitFor();
  sql(`INSERT INTO issues (platform,host,external_id,project_id,namespace_id,namespace,repo,
        title,language,description,repo_stars,tags,url,created_at) VALUES
    ('gitlab','gitlab.com','2','48','7','sample','sample/docs','First card','Go',
     'Skip this issue in detail view',20,'["good first issue"]','https://gitlab.com/sample/docs/-/issues/2',CURRENT_TIMESTAMP),
    ('gitlab','gitlab.com','1','47','6','org/sub','org/sub/api','Nested project','Go',
     'This issue can be blocked by namespace',20,'["beginner"]','https://gitlab.com/org/sub/api/-/issues/1',CURRENT_TIMESTAMP),
    ('launchpad','launchpad.net','1','47','','','${path}','Independent tracker','Go',
     '${description}',NULL,'[]','${url}',CURRENT_TIMESTAMP);`);
  sql("UPDATE issues SET project_url='https://gitlab.com/org/sub/api' WHERE platform='gitlab' AND project_id='47'");
  await page.getByRole('button', { name: 'Retry' }).click();

  // The labels rank First card ahead of Nested project. Skipping in detail
  // view replaces the original opener while the dialog stays open.
  await page.locator('.card').filter({ hasText: 'First card' }).press('Enter');
  await page.locator('.modal .skip').press('Enter');
  const nextTitle = page.locator('.modal .title').filter({ hasText: 'Nested project' });
  await nextTitle.waitFor();
  await page.keyboard.press('Escape');
  await page.locator('.card:focus').filter({ hasText: 'Nested project' }).waitFor();
  await page.keyboard.press('Enter');
  await nextTitle.waitFor();
  assert.equal(await page.locator('.modal .org-name').innerText(), 'org/sub');
  assert.equal(await page.locator('.modal .source-host').innerText(), 'gitlab.com');
  await checkProjectLink(page, 'GitLab', 'https://gitlab.com/org/sub/api/-/issues/1');
  await page.locator('.header-actions > .header-action-btn').click();
  await page.locator('.header-actions > .active').waitFor();
  await page.locator('.menu-container > button').click();
  await page.locator('.menu-dropdown .danger').nth(1).click();
  const card = page.locator('.card').filter({ hasText: 'Independent tracker' });
  await card.waitFor();
  assert.ok((await card.getAttribute('aria-label')).includes(path));
  assert.equal(await card.locator('.description').innerText(), description);
  assert.equal(await card.locator('.stats-inline, .org-name, img, strong').count(), 0);
  assert.ok(await card.evaluate(el => el.scrollWidth <= el.clientWidth));
  await card.press('Enter');
  await checkProjectLink(page, 'Launchpad', url);
  if (process.env.SCREENSHOT_DIR) {
    await page.screenshot({ path: `${process.env.SCREENSHOT_DIR}/launchpad-${page.viewportSize().width}.png` });
  }
  assert.ok((await page.locator('.modal .issue-link').getAttribute('aria-label')).includes(path));
  assert.equal(await page.locator('.modal .description').innerText(), description);
  assert.equal(await page.locator('.modal .stats-inline, .modal img, .modal strong').count(), 0);
  await page.locator('.menu-container > button').click();
  await page.locator('.menu-dropdown').waitFor();
  assert.equal(await page.locator('.header-actions > .active').count(), 0);
  assert.equal(await page.locator('.menu-dropdown .danger').count(), 1);
  assert.equal(await page.locator('.menu-dropdown .fa-heart').count(), 0);
  await page.keyboard.press('Escape');
}

async function checkSavedStatuses(page) {
  // Add two inactive saves to the same account as the real swipe.
  sql(`INSERT INTO saved_issues (user_id,issue_id)
       SELECT s.user_id,i.id FROM saved_issues s CROSS JOIN issues i
       WHERE s.issue_id=(SELECT id FROM issues WHERE github_id=1) AND i.github_id IN (6,7)`);
  await page.locator('nav [aria-label="Saved issues"]').click();
  await page.getByText('A friendly issue').first().waitFor();
  const list = page.locator('.saved-list');
  const select = list.locator('#sort-select');
  assert.equal(await select.inputValue(), 'date');
  for (const [repo, title, status] of [
    ['example/demo', 'A friendly issue', 'Open'],
    ['example/archive', 'Completed task', 'Closed'],
    ['example/removed', 'Missing project', 'Unavailable']
  ]) {
    const name = `github.com · ${repo} · ${title} · ${status}`;
    const button = list.getByRole('button', { name, exact: true });
    assert.equal(await button.locator('.status-badge').innerText(), status);
  }

  await select.selectOption('status');
  assert.deepEqual(await list.locator('.group-label, .item-title').allTextContents(), [
    'Open Issues', 'A friendly issue',
    'Closed Issues', 'Completed task',
    'Unavailable Issues', 'Missing project'
  ]);
  assert.deepEqual(await list.locator('.group-count').allTextContents(), ['1', '1', '1']);
}

async function checkSiteStats(page) {
  await page.locator('.site-stats-link').click();
  const stats = page.locator('.global-stats');
  const saved = stats.locator('tr').filter({ hasText: 'A friendly issue' });
  assert.equal(await saved.locator('.issue-link').getAttribute('href'), 'https://github.com/example/demo/issues/1');
  assert.equal(await saved.locator('.source').innerText(), 'github.com');
  const project = stats.locator('tr').filter({ hasText: 'org/sub/api' });
  assert.equal(await project.locator('.repo-link').getAttribute('href'), 'https://gitlab.com/org/sub/api');
  assert.match(await project.locator('.source').innerText(), /gitlab\.com/);
  // There is no namespace URL in this source's catalogue entry.
  const group = stats.locator('tr').filter({ has: page.getByText('org/sub', { exact: true }) });
  assert.match(await group.locator('.source').innerText(), /gitlab\.com/);
  assert.equal(await group.locator('a').count(), 0);
  await stats.getByRole('button', { name: 'Back to profile' }).click();
}

let api, server, browser;

async function startApi(database = db, sources) {
  // Reset the per-IP request budget between suites sharing one loopback address.
  if (api) {
    const stopped = once(api, 'exit');
    api.kill();
    await stopped;
  }
  const settings = sources ? { ISSUE_SOURCES: JSON.stringify(sources),
    SOURCEHUT_TOKEN: sources.some(s => s.platform === 'sourcehut') ? 'offline-fixture' : '' } : {};
  api = spawn(binary, ['-serve-only'], { env: { ...env, ...settings, DATABASE_PATH: database }, stdio: 'inherit' });
  for (let i = 0; i < 50; i++) {
    if (api.exitCode !== null) throw new Error('Test API stopped');
    if (await fetch('http://127.0.0.1:15010/api/health').then(r => r.ok).catch(() => false)) return;
    await wait(100);
  }
  throw new Error('Test API did not become healthy');
}

try {
  execFileSync('go', ['build', '-C', '../backend', '-o', binary, '.']);
  execFileSync(binary, ['-report'], { env });
  sql(`INSERT INTO users (id) VALUES ('${legacy}');
       INSERT INTO user_preferences (user_id,languages) VALUES ('${legacy}','["Go"]');
       INSERT INTO issues (github_id,title,repo,url,state,created_at) VALUES
       (6,'Completed task','example/archive','https://github.com/example/archive/issues/1','closed',CURRENT_TIMESTAMP),
       (7,'Missing project','example/removed','https://github.com/example/removed/issues/1','unavailable',CURRENT_TIMESTAMP);
       INSERT INTO issues (github_id,title,repo,language,description,repo_stars,tags,url,created_at)
       VALUES (1,'A friendly issue','example/demo','Go','Helpful **formatting** and ![image](https://example.org/image.png) [ok](https://example.org/docs) [no](http://example.org/)',20,'[]','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP);`);
  await startApi(db, [{ platform: 'github' }, { platform: 'gitlab', seeds: [{ id: '1' }] },
    { platform: 'launchpad', seeds: [{ id: 'demo' }] }]);
  server = await preview({ preview: { host: '127.0.0.1', port: 18088, strictPort: true,
    proxy: { '/api': { target: 'http://127.0.0.1:15010' } } } });
  browser = await chromium.launch();
  for (const mobile of [false, true]) {
    const context = await browser.newContext({ locale: 'en-GB', serviceWorkers: 'block',
      hasTouch: mobile, viewport: mobile ? { width: 390, height: 844 } : { width: 1280, height: 800 } });
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    page.on('response', r => {
      if (r.url().includes('/api/') && !r.ok()) errors.push(r.url() + ' ' + r.status());
    });
    await page.route('**/*', route => route.request().url().startsWith('http://127.0.0.1:18088/')
      ? route.continue() : route.abort());
    if (mobile) {
      await page.addInitScript(id => {
        if (!sessionStorage.getItem('seeded')) {
          localStorage.setItem('gitafix_device_id', id);
          localStorage.setItem('gitafix_onboarding_complete', 'true');
          sessionStorage.setItem('seeded', '1');
        }
      }, legacy);
    }
    try {
      await page.goto('http://127.0.0.1:18088/');
      if (!mobile) {
        await selectLanguage(page, 'Go');
        await page.locator('.btn-next').click();
      }
      await page.locator('.card strong').filter({ hasText: 'formatting' }).first().waitFor();
      await page.locator('.card').press('Space');
      await checkProjectLink(page, 'GitHub', 'https://github.com/example/demo/issues/1');
      for (const view of ['.card', '.modal']) {
        const body = page.locator(view + ' .description');
        assert.equal(await body.locator('strong').innerText(), 'formatting');
        assert.equal(await body.locator('img, iframe').count(), 0);
        assert.equal(await body.locator('a[href]').getAttribute('href'), 'https://example.org/docs');
      }
      await checkNativeDismissal(page, page.locator('.card'));
      await checkProjectLink(page, 'GitHub', 'https://github.com/example/demo/issues/1');
      await page.keyboard.press('Escape');
      await page.locator('.card:focus').waitFor();
      assert.equal(await page.evaluate(() => localStorage.getItem('gitafix_device_id')), null);
      const links = page.locator('.card .description a[href]');
      assert.deepEqual(await links.evaluateAll(anchors => anchors.map(a => a.getAttribute('href'))),
        ['https://example.org/docs']);
      const cookie = (await context.cookies()).find(c => c.name === '__Host-gitafix');
      assert.ok(cookie?.secure && cookie.httpOnly && cookie.sameSite === 'Strict');
      const saved = page.waitForResponse(r => r.url().endsWith('/api/swipe'));
      if (mobile) {
        const card = await page.locator('.card').first().boundingBox();
        const cdp = await context.newCDPSession(page);
        for (const [type, x] of [['touchStart', 0.3], ['touchMove', 0.6], ['touchMove', 0.9], ['touchEnd', 0]]) {
          await cdp.send('Input.dispatchTouchEvent', { type, touchPoints: x ?
            [{ x: card.x + card.width * x, y: card.y + card.height / 2 }] : [] });
        }
      } else {
        await page.keyboard.press('ArrowRight');
      }
      assert.equal((await saved).status(), 200);
      await page.locator('.toast-title').filter({ hasText: 'A friendly issue' }).waitFor();
      await page.locator('.toast-undo').waitFor();
      await page.reload();
      if (!mobile) {
        await page.locator('.card-stack .empty').waitFor();
        sql(`INSERT INTO issues (github_id,title,repo,language,description,repo_stars,tags,url,created_at) VALUES
          (2,'Dominant issue','busy/repo','Go','This issue should be blocked',20,'["good first issue"]','https://github.com/busy/repo/issues/1',CURRENT_TIMESTAMP),
          (3,'Replacement issue','other/project','Go','This issue should be shown after blocking',20,'[]','https://github.com/other/project/issues/1',CURRENT_TIMESTAMP);`);
        await page.getByRole('button', { name: 'Retry' }).click();
        for (const [title, index] of [['Dominant issue', 0], ['Replacement issue', 1]]) {
          await page.locator('.card').filter({hasText: title}).waitFor();
          await page.keyboard.press('ArrowUp');
          await page.locator('.menu-container > button').click();
          await page.locator('.menu-dropdown .danger').nth(index).click();
          await page.locator('.menu-dropdown').waitFor({state:'hidden'});
        }
        await page.locator('.card-stack .empty').waitFor();
        assert.equal(sql('SELECT COUNT(*) FROM user_blocks'), '2');
        assert.equal(sql('SELECT COUNT(*) FROM swipe_history'), '1');
        sql("UPDATE issues SET state='closed' WHERE github_id IN (2,3)");
        console.log('Block, refill and genuine exhaustion passed');
      }
      await checkSourceActions(page);
      await checkSavedStatuses(page);
      await page.locator('nav [aria-label="Profile"]').click();
      const allIssues = page.locator('.stat-clickable').filter({ hasText: 'Total in backend database' });
      await allIssues.press('Enter');
      const row = page.locator('.issues-table tr').filter({ hasText: 'Independent tracker' });
      assert.equal(await row.locator('.source-host').innerText(), 'launchpad.net');
      assert.equal(await row.locator('.issue-link').innerText(), 'View on Launchpad');
      assert.ok(await page.locator('.modal-container .modal-scroll').evaluate(el => el.scrollWidth <= el.clientWidth));
      await checkNativeDismissal(page, allIssues);
      await row.waitFor();
      await page.keyboard.press('Escape');
      await checkSiteStats(page);
      await page.locator('.tabs .tab').last().click();
      for (const name of ['org/sub/api', 'org/sub']) {
        const item = page.locator('.list-item').filter({ hasText: `gitlab.com · ${name}` });
        await item.locator('button').click();
        await item.waitFor({ state: 'detached' });
      }
      sql("DELETE FROM issues WHERE platform IN ('gitlab','launchpad')");
      await page.locator('.delete-btn').click();
      await page.locator('.confirm-delete-btn').click();
      await page.locator('.btn-next').waitFor();
      assert.equal(sql('SELECT COUNT(*) FROM saved_issues'), '0');
      assert.deepEqual(errors, []);
      console.log(mobile ? 'Mobile migration passed' : 'Desktop onboarding passed');
    } catch (error) {
      console.error(errors, await page.locator('body').innerText());
      throw error;
    } finally { await context.close(); }
  }
  await startApi();
  sql(`INSERT INTO issues (github_id,title,repo,language,description,repo_stars,tags,url,created_at) VALUES
    (4,'Python task','example/python','Python','Fix the Python command line tool',20,'[]','https://github.com/example/python/issues/1',CURRENT_TIMESTAMP),
    (5,'TypeScript task','example/web','TypeScript','Fix the TypeScript component',20,'["good first issue"]','https://github.com/example/web/issues/1',CURRENT_TIMESTAMP);`);
  for (const width of [390, 1280]) {
    const page = await browser.newPage({ locale: 'en-GB', serviceWorkers: 'block', viewport: { width, height: 800 } });
    page.setDefaultTimeout(8000);
    await page.route('**/*', route => route.request().url().startsWith('http://127.0.0.1:18088/')
      ? route.continue() : route.abort());
    let feeds = 0;
    page.on('request', request => {
      if (request.url().includes('/api/issues?')) feeds++;
    });
    await page.goto('http://127.0.0.1:18088/');
    await selectLanguage(page, 'Python');
    const failure = Promise.withResolvers();
    await page.route('**/api/preferences', async route => {
      await failure.promise;
      await route.fulfill({ status: 503 });
    }, { times: 1 });
    const [save] = await Promise.all([
      page.waitForRequest('**/api/preferences'),
      page.locator('.btn-next').click()
    ]);
    assert.deepEqual(save.postDataJSON().languages, ['python']);
    assert.equal(await page.locator('.btn-next').isDisabled(), true);
    assert.equal(feeds, 0);
    failure.resolve();
    await page.getByRole('alert').waitFor();
    assert.equal(await page.evaluate(() => localStorage.getItem('gitafix_onboarding_complete')), null);
    assert.equal(feeds, 0);

    async function expectPythonFeed(action) {
      const [feed] = await Promise.all([page.waitForResponse('**/api/issues?*'), action()]);
      assert.equal(feed.status(), 200);
      assert.deepEqual((await feed.json()).issues.map(i => i.language), ['Python']);
      await page.locator('.card').filter({ hasText: 'Python task' }).waitFor();
    }
    await expectPythonFeed(() => page.getByRole('button', { name: 'Retry' }).click());
    await expectPythonFeed(() => page.reload());
    await page.close();
    console.log(`Preference failure, retry and reload passed at ${width}px`);
  }
  await checkCodeberg();
  await checkMixedPlatforms(browser, join(dir, 'mixed.db'), startApi);
  await checkPlatforms(browser, join(dir, 'mixed.db'), startApi);
  await checkPreference(browser, join(dir, 'preference.db'), startApi);
} finally {
  await browser?.close();
  await server?.close();
  api?.kill();
  rmSync(dir, { recursive: true, force: true });
}
