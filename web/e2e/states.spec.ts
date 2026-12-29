// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { spawn, type ChildProcess } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

// A demo of the lost-connection test's own, which it stops and starts
// again. Chromium's offline mode refuses new requests but leaves an open
// EventSource streaming, so only a server that goes away drops the stream.
const LOST = 'http://127.0.0.1:8097';

async function startDemo(...more: string[]): Promise<ChildProcess> {
  // No refreshes, which would move the observed time the test reads.
  const p = spawn('../bin/saravus', ['demo', '--addr', '127.0.0.1:8097', '--step', '1', '--advance=false', '--refresh', '1h', ...more], { stdio: 'ignore' });
  await expect.poll(() => fetch(`${LOST}/healthz`).then((r) => r.status, () => 0), { timeout: 20_000 }).toBe(200);
  return p;
}

async function stopDemo(p: ChildProcess) {
  if (p.exitCode !== null || p.signalCode !== null) return;
  const gone = new Promise((resolve) => p.once('exit', resolve));
  p.kill('SIGTERM');
  await gone;
}

test('missing evidence is grey with its reason, a known failure keeps its date', async ({ page }) => {
  await page.goto('/journey/weekly-churn?depth=5');
  await expect(page.locator('[data-hop]')).toHaveCount(4);
  const topic = page.locator('[data-hop="support-ticket-events"]');
  await expect(topic).toHaveClass(/sv-st-unknown/);
  // The folded card's face: the unfolded face is drawn too, hidden.
  const face = topic.locator('.sv-compact');
  await expect(face.locator('[data-glyph="unknown"]')).toBeVisible();
  // The glyph is a ring, so its colour is all there is of it to see.
  const ring = await face.locator('.sv-g-ring').evaluate((el) => {
    const probe = document.body.appendChild(document.createElement('i'));
    probe.style.color = 'var(--sv-unknown)';
    const unknown = getComputedStyle(probe).color;
    probe.remove();
    return { stroke: getComputedStyle(el).stroke, unknown };
  });
  expect(ring.stroke).toBe(ring.unknown);
  await expect(face).toContainText('no metrics');
  await expect(page.locator('[data-hop="churn-weekly"] .sv-compact')).toContainText('failed Mon 03:12');
});

test('a table with no lineage says so', async ({ page }) => {
  await page.goto('/journey/finance-margin-adjustments');
  await expect(page.getByRole('status').filter({ hasText: 'No lineage has been reported' })).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(1);
});

test('an unknown hop says so', async ({ page }) => {
  await page.goto('/journey/nowhere');
  await expect(page.getByText('No hop is named “nowhere”.')).toBeVisible();
});

test('a layout worker that does not load says so', async ({ page }) => {
  await page.route('**/*elk-worker*', (r) => r.abort());
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  await expect(page.getByRole('alert')).toContainText('The journey could not be laid out');
  await expect(page.getByRole('alert')).toContainText('reload the page');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
});

test('a stream the decoder refuses says so over the journey, moving no card', async ({ page }) => {
  await page.route(/\/api\/v1\/journeys\/[^/?]+\/live\?/, (r) => r.fulfill({ contentType: 'text/event-stream', body: 'event: journey\ndata: {}\n\n' }));
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  await expect(page.locator('.sv-banners').getByText('The journey could not be loaded')).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(9);
});

test('what a card calls its kind stays inside the card', async ({ page }) => {
  const LONGEST = 'W'.repeat(24);
  const labels: Record<string, string> = { 'sales-events': 'RABBITMQ QUEUE', 'daily-revenue': LONGEST };
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, async (r) => {
    const url = r.request().url();
    const live = url.includes('/live?');
    const journey = await (await r.fetch({ url: url.replace('/live?', '?'), headers: { accept: 'application/json' } })).json() as { hops: { id: string; kindLabel: string }[] };
    for (const h of journey.hops) h.kindLabel = labels[h.id] ?? h.kindLabel;
    const body = JSON.stringify(journey);
    return live ? r.fulfill({ contentType: 'text/event-stream', body: `event: journey\ndata: ${body}\n\n` }) : r.fulfill({ contentType: 'application/json', body });
  });
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  await page.evaluate(() => document.fonts.ready);
  const cut = (id: string) => page.locator(`[data-hop="${id}"] .sv-compact .sv-kind-label`).evaluate((el) => {
    const card = el.closest('.sv-compact')!.getBoundingClientRect();
    const { overflowX, textOverflow } = getComputedStyle(el);
    return { text: el.textContent, cut: el.scrollWidth > el.clientWidth, inside: el.getBoundingClientRect().right <= card.right, by: `${overflowX} ${textOverflow}` };
  });
  expect(await cut('sales-events')).toEqual({ text: 'RABBITMQ QUEUE', cut: false, inside: true, by: 'hidden ellipsis' });
  expect(await cut('daily-revenue')).toEqual({ text: LONGEST, cut: true, inside: true, by: 'hidden ellipsis' });
});

test('a lost connection keeps the journey and says when it was observed', async ({ page }) => {
  let demo = await startDemo();
  try {
    await page.goto(`${LOST}/journey/daily-revenue-dashboard?depth=5`);
    await expect(page.locator('[data-hop]')).toHaveCount(9);
    await expect(page.locator('.sv-live')).toContainText('live');
    await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
    const card = page.locator('[data-hop="daily-revenue"]');
    const placed = await card.boundingBox();
    expect(placed).not.toBeNull();
    await stopDemo(demo);
    const banner = page.getByText(/Connection lost\. Showing the journey as observed at 02:40:00; reconnecting\./);
    await expect(banner).toBeVisible({ timeout: 15_000 });
    await expect(page.locator('[data-hop]')).toHaveCount(9);
    expect(await card.boundingBox()).toEqual(placed);
    demo = await startDemo();
    await expect(page.locator('.sv-live')).toContainText('live', { timeout: 15_000 });
    await expect(banner).toBeHidden();
    expect(await card.boundingBox()).toEqual(placed);
  } finally {
    await stopDemo(demo);
  }
});

test('a refused stream backs off and keeps the journey', async ({ page }) => {
  // A proxy in front of a restarting server: it refuses the stream, which
  // the browser does not retry, and answers the plain request with 502.
  let down = true;
  let plain = 0;
  await page.route(/\/api\/v1\/journeys\/[^/?]+\/live\?/, (r) => (down ? r.fulfill({ status: 503, body: 'unavailable' }) : r.continue()));
  await page.route(/\/api\/v1\/journeys\/[^/?]+\?/, (r) => {
    plain++;
    return down && plain > 1 ? r.fulfill({ status: 502, body: 'bad gateway' }) : r.continue();
  });
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  const banner = page.getByText(/Connection lost\. Showing the journey as observed at 02:40:00; reconnecting\./);
  await expect(banner).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  // The view asks again at once after the refusal, then 3 seconds later;
  // both answers are 502, and the journey stays.
  await expect.poll(() => plain, { timeout: 10_000 }).toBe(3);
  await expect(banner).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  down = false;
  await expect(page.locator('.sv-live')).toContainText('live', { timeout: 15_000 });
  await expect(banner).toBeHidden();
});

test('the large journey is laid out whole, with badges zoomed out', async ({ page }) => {
  await page.goto('/journey/lg-dash-1?depth=10');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  // All 26 hops fit the view: the canvas draws only the nodes in view.
  await expect(page.locator('[data-hop]')).toHaveCount(26);
  const zoom = () => page.locator('.react-flow__viewport').evaluate((el) => new DOMMatrixReadOnly(getComputedStyle(el).transform).a);
  await expect(page.locator('.sv-badge')).toHaveCount(0);
  await page.mouse.move(720, 450);
  for (let i = 0; i < 10 && (await zoom()) >= 0.6; i++) await page.mouse.wheel(0, 300);
  expect(await zoom()).toBeLessThan(0.6);
  await expect(page.locator('.sv-badge').first()).toBeVisible();
});

test('a stream that falls silent reads as reconnecting, and recovers', async ({ page }) => {
  // A demo of this test's own, sending alive events every second, which
  // the test stops without closing its connections.
  const p = spawn('../bin/saravus', ['demo', '--addr', '127.0.0.1:8096', '--step', '1', '--advance=false', '--refresh', '1h', '--alive-every', '1s'], { stdio: 'ignore' });
  try {
    await expect.poll(() => fetch('http://127.0.0.1:8096/healthz').then((r) => r.status, () => 0), { timeout: 20_000 }).toBe(200);
    await page.goto('http://127.0.0.1:8096/journey/daily-revenue-dashboard?depth=5');
    await expect(page.locator('[data-hop]')).toHaveCount(9);
    await expect(page.locator('.sv-live')).toContainText('live');
    // Past 2.5 intervals of 1 s, alive events keep the view live.
    await page.waitForTimeout(4000);
    await expect(page.locator('.sv-live')).toContainText('live');
    p.kill('SIGSTOP');
    await expect(page.getByText(/Connection lost\. Showing the journey as observed at 02:40:00; reconnecting\./)).toBeVisible({ timeout: 10_000 });
    await expect(page.locator('[data-hop]')).toHaveCount(9);
    p.kill('SIGCONT');
    await expect(page.locator('.sv-live')).toContainText('live', { timeout: 15_000 });
  } finally {
    p.kill('SIGCONT');
    await stopDemo(p);
  }
});

test('a store that cannot be reached keeps the journey and says so', async ({ page }) => {
  // The first plain request goes through; then the store is gone for the
  // stream and every request, until the test brings it back.
  let plain = 0;
  let up = false;
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, async (r) => {
    const live = r.request().url().includes('/live?');
    if (up || (!live && plain++ === 0)) return r.continue();
    if (live) return r.fulfill({ contentType: 'text/event-stream', body: 'event: failed\ndata: {"error":"the store cannot be reached","status":503}\n\n' });
    return r.fulfill({ status: 503, contentType: 'application/json', body: '{"error":"the store cannot be reached"}' });
  });
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  const banner = page.getByText(/The store cannot be reached\. Showing the journey as observed at 02:40:00; trying again\./);
  await expect(banner).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  await expect(page.locator('.sv-live')).toContainText('unavailable · observed');
  up = true;
  await expect(page.locator('.sv-live')).toContainText('live', { timeout: 15_000 });
  await expect(banner).toBeHidden();
});

test('an ended session keeps the journey, and logging in comes back to it', async ({ page }) => {
  // One journey is answered, then the session is over until the login page
  // has been visited.
  let plain = 0;
  let loggedIn = false;
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, async (r) => {
    const live = r.request().url().includes('/live?');
    if (loggedIn || (!live && plain++ === 0)) return r.continue();
    if (live) return r.fulfill({ contentType: 'text/event-stream', body: 'event: failed\ndata: {"error":"log in first","status":401}\n\n' });
    return r.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"log in first"}' });
  });
  await page.route(/\/auth\/login\?/, (r) => {
    loggedIn = true;
    const back = new URL(r.request().url()).searchParams.get('return')!;
    return r.fulfill({ contentType: 'text/html', body: `<meta http-equiv="refresh" content="0;url=${back.replaceAll('&', '&amp;')}">` });
  });
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5&open=daily-revenue');
  const banner = page.getByText(/Your session has ended\. Showing the journey as observed at 02:40:00\./);
  await expect(banner).toBeVisible();
  await expect(page.locator('.sv-live')).toContainText('session ended · observed 02:40:00');
  await expect(page.getByText(/Connection lost/)).toHaveCount(0);
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  // Unfolded after the end, so only the page's own URL knows of it.
  await page.locator('[data-hop="gold-revenue"] .sv-name').first().click();
  await expect(page).toHaveURL(/open=daily-revenue%2Cgold-revenue/);
  await page.getByRole('link', { name: 'Log in again' }).click();
  await expect(page.locator('.sv-live')).toContainText('live', { timeout: 15_000 });
  await expect(banner).toBeHidden();
  await expect(page.locator('[data-unfolded="true"]')).toHaveCount(2);
  await expect(page).toHaveURL(/\/journey\/daily-revenue-dashboard\?direction=upstream&depth=5&open=daily-revenue%2Cgold-revenue$/);
});

test('a logout in one tab clears the others, an ended session included', async ({ page, context }) => {
  let plain = 0;
  await context.route('**/api/v1/me', (r) => r.fulfill({ contentType: 'application/json', body: '{"name":"alice","teams":["team-sales"],"admin":false}' }));
  await context.route('**/auth/logout', (r) => r.fulfill({ contentType: 'application/json', body: '{"next":"/auth/logged-out"}' }));
  await context.route(/\/auth\/(login\?|logged-out)/, (r) => r.fulfill({ contentType: 'text/html', body: 'You are logged out' }));
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => {
    if (r.request().url().includes('/live?')) return r.fulfill({ contentType: 'text/event-stream', body: 'event: failed\ndata: {"error":"log in first","status":401}\n\n' });
    return plain++ === 0 ? r.continue() : r.fulfill({ status: 401, contentType: 'application/json', body: '{"error":"log in first"}' });
  });
  await page.goto('/journey/daily-revenue-dashboard?depth=5');
  await expect(page.getByText(/Your session has ended/)).toBeVisible();
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  const list = await context.newPage();
  await list.goto('/');
  await expect(list.getByRole('listitem').first()).toBeVisible();
  const third = await context.newPage();
  await third.goto('/');
  await third.getByRole('button', { name: /^Log out/ }).click();
  await expect(third).toHaveURL(/\/auth\/logged-out$/);
  for (const p of [page, list]) {
    await expect(p.getByText('You are logged out')).toBeVisible();
    await expect(p).toHaveURL(/\/auth\/login\?return=/);
    await expect(p.locator('[data-hop], li')).toHaveCount(0);
  }
});

// Journeys the Go tests record from the health rules, so the words drawn
// here are the ones the rules write.
for (const file of ['replay/testdata/journey-recorded.json', 'storesrc/testdata/journey-dashboard.json', 'storesrc/testdata/journey-live.json']) {
  test(`the words of a judged journey fit their cards: ${file}`, async ({ page }) => {
    const body = readFileSync(`../internal/${file}`, 'utf8');
    const journey = JSON.parse(body) as { root: string; hops: { id: string; detail?: { reason?: string } }[] };
    await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => (r.request().url().includes('/live?')
      ? r.fulfill({ contentType: 'text/event-stream', body: `event: journey\ndata: ${JSON.stringify(journey)}\n\n` })
      : r.fulfill({ contentType: 'application/json', body })));
    const cut = async (selector: string) => {
      await expect(page.locator('[data-hop]')).toHaveCount(journey.hops.length);
      await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
      await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
      await page.evaluate(() => document.fonts.ready);
      return page.locator(selector).evaluateAll((els) => els
        .filter((el) => el.scrollWidth > el.clientWidth)
        .map((el) => `${el.textContent} (${el.scrollWidth} in ${el.clientWidth})`));
    };
    // Folded: an open card is wide enough for any figure.
    await page.goto(`/journey/${journey.root}?depth=10`);
    expect.soft(await cut('.sv-compact .sv-num')).toEqual([]);
    const open = journey.hops.filter((h) => h.detail?.reason).map((h) => h.id);
    await page.goto(`/journey/${journey.root}?depth=10&open=${open.join(',')}`);
    await expect(page.locator('.sv-unfolded .sv-reason')).toHaveCount(open.length);
    expect.soft(await cut('.sv-unfolded .sv-reason')).toEqual([]);
  });
}

// Moves the alive events of a stream on, as a server says the time whose store
// has been away.
const away = (page: Page) => page.addInitScript(() => {
  const listen = EventSource.prototype.addEventListener;
  EventSource.prototype.addEventListener = function (this: EventSource, type: string, heard: unknown) {
    listen.call(this, type, (e: Event) => {
      const alive = JSON.parse((e as MessageEvent<string>).data) as { at: string };
      if (type === 'alive') alive.at = new Date(Date.parse(alive.at) + 301_000).toISOString();
      (heard as (e: Event) => void)(new MessageEvent(type, { data: JSON.stringify(alive) }));
    });
  };
});

for (const theme of ['dark', 'light'] as const) {
  test(`old data says since when it may miss something, in the ${theme} theme`, async ({ page }) => {
    const p = await startDemo('--alive-every', '1s');
    try {
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.addInitScript((t) => localStorage.setItem('saravus.theme', t), theme);
      await away(page);
      await page.goto(`${LOST}/journey/daily-revenue-dashboard?depth=5`);
      await expect(page.getByRole('status').filter({ hasText: 'This may be out of date: what was recorded after 02:40:00 may be missing.' })).toBeVisible();
      await expect(page.locator('[data-hop]')).toHaveCount(9);
      await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
      await expect(page).toHaveScreenshot(`old-${theme}.png`, { mask: [page.locator('.sv-live')] });
    } finally {
      await stopDemo(p);
    }
  });
}

test('the link of a hop past a box is followed under the banner of old data, which the next journey has too', async ({ page }) => {
  const p = await startDemo('--alive-every', '1s');
  try {
    await away(page);
    await page.goto(`${LOST}/journey/delivery-performance?direction=upstream&depth=7&through=upstream:team-finance`);
    const old = page.getByRole('status').filter({ hasText: /^This may be out of date/ });
    await expect(old).toBeVisible();
    await page.getByRole('link', { name: 'journey of logistics.parcel_scans' }).click();
    await expect(page).toHaveURL(/\/journey\/logistics-parcel-scans\?direction=upstream&depth=7$/);
    await expect(page.locator('[data-hop="logistics-parcel-scans"]')).toBeVisible();
    await expect(old).toBeVisible();
  } finally {
    await stopDemo(p);
  }
});

test('a demo does not say that its data is old', async ({ page }) => {
  const p = await startDemo('--alive-every', '1s');
  try {
    await page.goto(LOST);
    await expect(page.getByRole('listitem').first()).toBeVisible();
    await expect(page.getByText(/may be out of date/)).toHaveCount(0);
    const alive = page.waitForResponse(/live/);
    await page.goto(`${LOST}/journey/daily-revenue-dashboard?depth=5`);
    await alive;
    await page.waitForTimeout(2500);
    await expect(page.locator('.sv-live')).toContainText('live');
    await expect(page.getByText(/may be out of date/)).toHaveCount(0);
  } finally {
    await stopDemo(p);
  }
});
