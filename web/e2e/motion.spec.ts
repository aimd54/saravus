// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test } from '@playwright/test';

test('the motion button stops and restarts movement', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
  const canvas = page.locator('.react-flow');
  const html = page.locator('html');
  const motion = page.getByRole('button', { name: 'motion' });
  await expect(motion).toHaveAttribute('aria-pressed', 'true');
  await expect(html).toHaveAttribute('data-motion', 'on');
  // The droplets' own animation, read from the first flowing edge.
  const drip = () => page.locator('.sv-drops').first().evaluate((el) => {
    const a = el.getAnimations()[0];
    return { state: a?.playState, time: Number(a?.currentTime ?? NaN) };
  });
  // The widest flowing edge, clipped inside its ends so that no card or
  // arrowhead is in the shot: those redraw a little after a click.
  await expect(page.locator('.react-flow__edge .sv-drops').first()).toBeAttached();
  // 26 pixels apart at 36 pixels a second.
  const pace = await page.locator('.sv-drops').first().evaluate((el) => ({
    duration: el.getAnimations()[0]?.effect?.getTiming().duration,
    dashes: getComputedStyle(el).strokeDasharray,
  }));
  expect(pace.dashes).toBe('0px, 26px');
  expect(Number(pace.duration)).toBeCloseTo((26 / 36) * 1000, 1);
  const line = await page.evaluate(() => {
    let best: { x: number; y: number; width: number; height: number } | undefined;
    for (const e of document.querySelectorAll('.react-flow__edge')) {
      if (!e.querySelector('.sv-drops')) continue;
      const b = e.querySelector('.sv-edge-line')!.getBoundingClientRect();
      if (!best || b.width > best.width) best = { x: b.x, y: b.y, width: b.width, height: b.height };
    }
    return best!;
  });
  const drops = () => page.screenshot({ clip: { x: line.x + 12, y: line.y - 4, width: line.width - 24, height: line.height + 8 } });

  await motion.click();
  await expect(motion).toHaveAttribute('aria-pressed', 'false');
  await expect(html).toHaveAttribute('data-motion', 'paused');
  const a = await canvas.screenshot();
  const p1 = await drip();
  await page.waitForTimeout(1000);
  const b = await canvas.screenshot();
  const p2 = await drip();
  expect(a.equals(b), 'paused, the canvas moved').toBe(true);
  expect(p1.state).toBe('paused');
  expect(p2.time).toBe(p1.time);

  await motion.click();
  await expect(motion).toHaveAttribute('aria-pressed', 'true');
  await expect(html).toHaveAttribute('data-motion', 'on');
  // The droplets move 36 pixels a second, 26 apart: a second shifts them
  // by 10.
  const c = await drops();
  const r1 = await drip();
  await page.waitForTimeout(1000);
  const d = await drops();
  const r2 = await drip();
  expect(r1.state).toBe('running');
  expect(r2.time, 'resumed, the droplets stood still').toBeGreaterThan(r1.time);
  expect(c.equals(d), 'resumed, the droplets did not move').toBe(false);
});

test('paused motion does not freeze the data', async ({ page }) => {
  await page.goto('http://127.0.0.1:8098/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  const motion = page.getByRole('button', { name: 'motion' });
  await motion.click();
  // Paused first, so the data is seen to change while nothing moves.
  await expect(motion).toHaveAttribute('aria-pressed', 'false');
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'paused');
  const word = page.locator('[data-hop="daily-revenue"] .sv-compact .sv-word');
  const first = await word.textContent();
  await expect.poll(() => word.textContent(), { timeout: 12_000 }).not.toBe(first);
});

test('a state arriving ripples, and not while motion is paused', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto('http://127.0.0.1:8098/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  const ripple = page.locator('.sv-ripple').first();
  await expect(ripple).toBeAttached({ timeout: 12_000 });
  const look = () => ripple.evaluate((el) => {
    const s = getComputedStyle(el);
    return { display: s.display, name: s.animationName, duration: s.animationDuration, stroke: s.stroke };
  });
  const moving = await look();
  expect(moving.display).not.toBe('none');
  expect(moving.name).toBe('sv-ripple');
  expect(moving.duration).toBe('0.6s');
  expect(moving.stroke).not.toBe('none');
  await page.getByRole('button', { name: 'motion' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'paused');
  expect((await look()).display).toBe('none');
});

test('the live dot has a beat to play, and none while paused', async ({ page }) => {
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  const beat = page.locator('.sv-beat');
  await expect(beat).toBeAttached();
  await expect.poll(() => beat.evaluate((el) => getComputedStyle(el).animationName)).toBe('sv-beat');
  await page.getByRole('button', { name: 'motion' }).click();
  await expect.poll(() => beat.evaluate((el) => getComputedStyle(el).animationName)).toBe('none');
});

test('a frozen view holds still while the data changes, and resumes on the latest', async ({ page }) => {
  // Reduced motion: the droplets stand still, so any change is the data's.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('http://127.0.0.1:8098/journey/daily-revenue-dashboard?direction=upstream&depth=5&open=daily-revenue');
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-open', 'daily-revenue');
  await page.evaluate(() => document.fonts.ready);
  const freeze = page.getByRole('button', { name: 'freeze' });
  await freeze.focus();
  await page.keyboard.press('Enter');
  const said = page.getByRole('status').getByText(/^Frozen\. Showing the journey as observed at \d\d:\d\d:\d\d\. (No change has arrived since|Newer data is available)\.$/);
  await expect(said).toBeVisible();
  const resume = page.getByRole('button', { name: 'resume' });
  await expect(resume).toBeFocused();
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'paused');
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  // A transition begun by the last update drawn ends within this.
  await page.waitForTimeout(500);
  // The banner says when newer data comes, and is the only thing that moves.
  const time = (await said.textContent())!.match(/\d\d:\d\d:\d\d/)![0];
  const still = () => page.screenshot({ mask: [said] });
  const before = await still();
  // The same journey in a second page, not frozen, moves on meanwhile.
  const other = await page.context().newPage();
  await other.goto(page.url());
  const states = () => other.locator('.sv-compact').allTextContents();
  await expect(other.locator('[data-hop]')).toHaveCount(9);
  const first = await states();
  await expect.poll(states, { timeout: 12_000 }).not.toEqual(first);
  await other.close();
  await page.bringToFront();
  await expect(said).toContainText(`observed at ${time}. Newer data is available.`);
  expect((await still()).equals(before), 'frozen, the page changed').toBe(true);

  await expect(resume).toBeFocused();
  await page.keyboard.press('Space');
  await expect(page.getByRole('status').getByText('Resumed. The view is current again.')).toBeVisible();
  await expect(said).toBeHidden();
  await expect(page.locator('.sv-live')).toContainText('live');
  await page.keyboard.press('Space');
  await expect(said).toBeVisible();
  await expect(said).not.toContainText(time);
});

test('a connection lost while frozen is said beside the freeze', async ({ page }) => {
  let up = true;
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => {
    if (!up) return r.fulfill({ status: 502, body: 'bad gateway' });
    // A stream that ends at once, which the browser opens again 3 s later.
    if (r.request().url().includes('/live?')) return r.fulfill({ contentType: 'text/event-stream', body: 'retry: 3000\n\n' });
    return r.continue();
  });
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  await page.getByRole('button', { name: 'freeze' }).click();
  up = false;
  const frozen = page.getByText('Frozen. Showing the journey as observed at 02:40:00. No change has arrived since.');
  const lost = page.getByText('Connection lost. Showing the journey as observed at 02:40:00; reconnecting.');
  await expect(lost).toBeVisible({ timeout: 10_000 });
  await expect(frozen).toBeVisible();
  // One above the other, neither covered.
  const a = (await frozen.boundingBox())!;
  const b = (await lost.boundingBox())!;
  expect(b.y).toBeGreaterThanOrEqual(a.y + a.height);
  await page.getByRole('button', { name: 'less depth' }).click();
  await expect(frozen).toBeHidden();
});
