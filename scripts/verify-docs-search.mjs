#!/usr/bin/env node
// Checks the reader's full-text search pane in a real browser (forgectl#584).
// CI has no browser harness, so run this by hand after any change to
// docs-search.js, sidenav-filter.js, the /api/search route or the shell's
// sidebar, and say so in the PR. Needs rg on PATH.
//
// Checks: "/" focuses the box but not while typing in it; a query lists hits;
// a click lands on the hit's heading; hostile text stays text; an image in a
// document cannot start a search; a live-reload swap starts none; a cleared
// box empties the pane; "/" opens the narrow drawer; nothing breaks the CSP.
//
// Usage: node scripts/verify-docs-search.mjs [path/to/forgectl-docs]
//   Without a path it builds one with `go build` into a scratch dir.
//   PLAYWRIGHT_MODULE overrides the Playwright import (default: the global
//   install). CHROMIUM_PATH sets the browser executable.
//   SCREENSHOT=path saves the results view.
// Exit 0 and "VERDICT: PASS" when every check holds; non-zero otherwise.

import { execFileSync, spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const scratch = mkdtempSync(join(tmpdir(), 'forgectl-search-'));
let server;
let browser;
let failed = 0;
function check(name, ok, detail = '') {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : ` ${detail}`}`);
  if (!ok) failed++;
}

try {
  let bin = process.argv[2];
  if (!bin) {
    bin = join(scratch, 'forgectl-docs');
    execFileSync('go', ['build', '-o', bin, './cmd/forgectl-docs'], { stdio: 'inherit' });
  }
  const spec = process.env.PLAYWRIGHT_MODULE
    || pathToFileURL(join(execFileSync('npm', ['root', '-g'], { encoding: 'utf8' }).trim(), 'playwright', 'index.mjs')).href;
  const { chromium } = await import(spec);

  const root = join(scratch, 'notes');
  mkdirSync(root);
  const filler = 'filler line\n\n'.repeat(80);
  writeFileSync(join(root, 'start.md'), '# Start\n\nhello\n\n![x](/api/search?q=needle)\n');
  writeFileSync(join(root, 'guide.md'), `# Guide\n\n${filler}## Deep Part\n\nthe needle is here\n\n${filler}`);
  writeFileSync(join(root, 'evil.md'), '# <img src=x onerror=alert(1)>\n\nneedle <img src=x onerror=alert(2)> <b>bold</b>\n');

  server = spawn(bin, ['serve', root], { stdio: ['ignore', 'pipe', 'inherit'] });
  const base = await new Promise((resolve, reject) => {
    let out = '';
    server.stdout.on('data', (d) => {
      out += d;
      const m = out.match(/http:\S+/);
      if (m && out.includes('live reload: on')) resolve(m[0]);
    });
    server.on('exit', (code) => reject(new Error(`server exited ${code}: ${out}`)));
  });

  browser = await chromium.launch(process.env.CHROMIUM_PATH ? { executablePath: process.env.CHROMIUM_PATH } : {});
  const page = await browser.newPage({ deviceScaleFactor: 2 });
  const errors = [];
  const searches = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
  page.on('response', (r) => {
    if (r.url().includes('/api/search')) searches.push({ type: r.request().resourceType(), status: r.status() });
  });

  const box = page.locator('[data-fc="doc-filter"]');
  const pane = page.locator('[data-fc="search-hits"]');
  const hits = pane.locator('a');

  await page.goto(`${base}doc/notes/start.md`, { waitUntil: 'load' });
  check('an image in a document cannot start a search',
    searches.length === 1 && searches[0].type === 'image' && searches[0].status === 403, JSON.stringify(searches));
  errors.length = 0; // the refused image is reported as a failed load
  searches.length = 0;

  await page.keyboard.press('/');
  check('"/" focuses the box', await box.evaluate((e) => e === document.activeElement) && await box.inputValue() === '');
  await page.keyboard.type('a/b');
  check('"/" types in the box', await box.inputValue() === 'a/b');
  await box.fill('');

  await page.keyboard.type('needle', { delay: 20 });
  await hits.first().waitFor({ timeout: 5000 });
  check('one search for one typed word', searches.length === 1, JSON.stringify(searches));
  check('hits are listed', await hits.count() === 3, `${await hits.count()} hits`);
  check('the count is announced', (await pane.locator('[role="status"]').textContent()) === '3 text matches');
  check('hostile text stays text', await pane.locator('img, b').count() === 0
    && (await pane.textContent()).includes('<b>bold</b>'));
  if (process.env.SCREENSHOT) await page.screenshot({ path: process.env.SCREENSHOT });

  // A swap re-applies the title filter through a synthetic input event.
  writeFileSync(join(root, 'start.md'), '# Start\n\nhello again\n');
  await page.getByText('hello again').waitFor({ timeout: 8000 });
  await page.waitForTimeout(600);
  check('live reload starts no search and keeps the hits', searches.length === 1 && await hits.count() === 3, JSON.stringify(searches));

  await pane.locator('a', { hasText: 'the needle is here' }).click();
  await page.waitForURL(/guide\.md#deep-part$/);
  const top = () => page.locator('#deep-part').evaluate((h) =>
    h.getBoundingClientRect().top - document.querySelector('[data-fc="doc-main"]').getBoundingClientRect().top);
  await page.waitForTimeout(200);
  check('a click lands on the heading', Math.abs(await top()) < 120, `top ${await top()}`);

  await box.click();
  await page.keyboard.type('needle');
  await hits.first().waitFor({ timeout: 5000 });
  await page.route('**/api/search*', async (r) => { await new Promise((f) => setTimeout(f, 800)); await r.continue(); });
  await box.press('Control+a');
  await page.keyboard.type('zzqx');
  check('old hits go when the query changes', await hits.count() === 0);
  await pane.getByText('No text matches').waitFor({ timeout: 5000 });
  check('no match says so', true);
  await page.unroute('**/api/search*');
  await page.route('**/api/search*', (r) => r.fulfill({ status: 401, contentType: 'text/plain', body: 'unauthorized' }));
  await page.keyboard.type('y');
  await pane.getByText('the server answered 401').waitFor({ timeout: 5000 });
  check('a plain-text refusal is reported', true);
  errors.length = 0; // the refused fetch is reported as a failed load
  await box.press('Control+a');
  await box.press('Delete');
  check('a cleared box empties the pane', await pane.isHidden());

  await page.setViewportSize({ width: 390, height: 800 });
  await page.locator('main').click({ position: { x: 5, y: 5 } });
  await page.keyboard.press('/');
  check('"/" opens the narrow drawer', await page.locator('[data-fc="shell"]').getAttribute('data-nav') === 'open'
    && await box.evaluate((e) => e === document.activeElement));

  check('no console or page errors', errors.length === 0, errors.join(' | '));
} catch (err) {
  check('run', false, err.stack);
} finally {
  if (browser) await browser.close().catch(() => {});
  if (server && server.exitCode === null) server.kill();
  rmSync(scratch, { recursive: true, force: true });
}
console.log(`VERDICT: ${failed ? 'FAIL' : 'PASS'}`);
process.exit(failed ? 1 : 0);
