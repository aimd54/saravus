// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

const CROSSING = '/journey/delivery-performance?direction=upstream&depth=7';

async function drawn(page: Page, url = CROSSING, hops = 6) {
  await page.goto(url);
  await laidOut(page, hops);
}

async function laidOut(page: Page, hops: number) {
  await expect(page.locator('[data-hop]')).toHaveCount(hops);
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
  await page.evaluate(() => document.fonts.ready);
}

for (const theme of ['dark', 'light'] as const) {
  test(`a path across other teams' parts in the ${theme} theme`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript((t) => localStorage.setItem('saravus.theme', t), theme);
    await drawn(page);
    await expect(page).toHaveScreenshot(`crossing-${theme}.png`, { mask: [page.locator('.sv-live')] });
  });
}

for (const theme of ['dark', 'light'] as const) {
  test(`a box opened in the ${theme} theme`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript((t) => localStorage.setItem('saravus.theme', t), theme);
    await drawn(page, `${CROSSING}&through=upstream:team-finance`, 7);
    await expect(page).toHaveScreenshot(`crossing-opened-${theme}.png`, { mask: [page.locator('.sv-live')] });
  });
}

test('Tab goes along the path, from the boxes on', async ({ page }) => {
  await drawn(page);
  await page.locator('.react-flow__node[data-id="team-finance"]').focus();
  const stops = ['team-finance'];
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press('Tab');
    stops.push(await page.evaluate(() => document.activeElement?.getAttribute('data-id') ?? document.activeElement?.getAttribute('aria-label') ?? ''));
  }
  expect(stops).toEqual(['team-finance', "the next hops through team-finance's part", 'gold-delivery-costs', 'delivery-report', 'unowned',
    'logistics-delivery-report', 'delivery-performance']);
});

test('a box says whose part it is, that the path goes on, and does not unfold', async ({ page }) => {
  await drawn(page);
  const box = page.getByRole('group', { name: "team-finance, another team's part" });
  await box.focus();
  await expect(box).toBeFocused();
  await expect(box).toHaveAccessibleDescription(/The path goes on through this part/);
  const before = await box.boundingBox();
  for (const key of ['Enter', ' ']) await page.keyboard.press(key);
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-open', '');
  expect(await box.boundingBox()).toEqual(before);
  await expect(page).toHaveURL(new RegExp('depth=7$'));
  await expect(page.getByRole('img', { name: "team-finance's part feeds gold.delivery_costs" })).toBeAttached();
  await expect(page.getByRole('group', { name: 'a part no team owns' })).not.toHaveAccessibleDescription(/The path goes on/);
});

test('the keyboard opens a box and closes it, the focus staying on its button', async ({ page }) => {
  await drawn(page);
  const button = page.getByRole('button', { name: "the next hops through team-finance's part" });
  await page.locator('.react-flow__node[data-id="team-finance"]').focus();
  await page.keyboard.press('Tab');
  await expect(button).toBeFocused();
  await page.keyboard.press('Enter');
  await laidOut(page, 7);
  await expect(page).toHaveURL(/through=upstream%3Ateam-finance/);
  await expect(page.getByRole('img', { name: "logistics.parcel_scans feeds team-finance's part" })).toBeAttached();
  await expect(button).toBeFocused();
  await expect(button).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Space');
  await laidOut(page, 6);
  await expect(button).toBeFocused();
  await expect(page).toHaveURL(new RegExp('depth=7$'));
});

test('a box opened on nothing says so', async ({ page }) => {
  await drawn(page, `${CROSSING}&through=upstream:unowned&through=downstream:team-gone`);
  await expect(page.locator('.sv-banner')).toHaveText(['No other hop you may see was found through a part no team owns.']);
  await expect(page.locator('[data-hop="unowned"]')).toContainText('nothing to show');
});

test('opening a box or closing it ends a freeze, and a frozen view keeps the banner of a box opened on nothing', async ({ page }) => {
  await drawn(page, `${CROSSING}&through=upstream:unowned`);
  const freeze = page.getByRole('button', { name: 'freeze' });
  const frozen = page.getByText(/^Frozen\. Showing the journey as observed at/);
  const nothing = page.getByText('No other hop you may see was found through a part no team owns.');
  await freeze.click();
  await expect(frozen).toBeVisible();
  await expect(nothing).toBeVisible();
  // One above the other, neither covered.
  const a = (await frozen.boundingBox())!;
  const b = (await nothing.boundingBox())!;
  expect(b.y).toBeGreaterThanOrEqual(a.y + a.height);

  await page.getByRole('button', { name: "the next hops through team-finance's part" }).press('Enter');
  await laidOut(page, 7);
  await expect(frozen).toBeHidden();
  await expect(nothing).toBeVisible();

  await freeze.click();
  await expect(frozen).toBeVisible();
  await page.getByRole('button', { name: 'the next hops through a part no team owns' }).press('Space');
  await expect(nothing).toBeHidden();
  await expect(frozen).toBeHidden();
  await laidOut(page, 7);
  await expect(freeze).toBeEnabled();
});

// The demo's boxes lie upstream. Turned round, the same journey has them
// downstream.
interface Wire { direction: string; hops: { box?: { side: string } }[]; edges: { id: string; from: string; to: string }[] }
async function serve(page: Page, side: 'upstream' | 'downstream', opened: boolean) {
  const j = JSON.parse(readFileSync(`../internal/demo/testdata/journey-${opened ? 'through' : 'crossing'}.json`, 'utf8')) as Wire;
  if (side === 'downstream') {
    j.direction = side;
    for (const h of j.hops) if (h.box) h.box.side = side;
    j.edges = j.edges.map((e) => ({ ...e, id: `${e.to}>${e.from}`, from: e.to, to: e.from }));
  }
  const body = JSON.stringify(j);
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => (r.request().url().includes('/live?')
    ? r.fulfill({ contentType: 'text/event-stream', body: `event: journey\ndata: ${body}\n\n` })
    : r.fulfill({ contentType: 'application/json', body })));
  await drawn(page, `/journey/delivery-performance?direction=${side}&depth=7${opened ? `&through=${side}:team-finance` : ''}`, opened ? 7 : 6);
}

for (const side of ['upstream', 'downstream'] as const) {
  for (const opened of [false, true]) {
    test(`the button of a box ${side}, ${opened ? 'opened' : 'closed'}, keeps clear of its outline and its edges`, async ({ page }) => {
      await serve(page, side, opened);
      const button = page.getByRole('button', { name: "the next hops through team-finance's part", expanded: opened });
      await button.focus();
      const at = await button.evaluate((el) => {
        const card = el.closest('[data-hop]')!.getBoundingClientRect();
        const scale = card.width / 148;
        const b = el.getBoundingClientRect();
        const middle = document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2);
        // Between the button and the nearest point of any edge, arrowheads
        // being wider than the line by their half height.
        let edges = Infinity;
        const tips: number[] = [];
        for (const g of document.querySelectorAll('.react-flow__edge')) {
          const line = g.querySelector<SVGPathElement>('.sv-edge-line')!;
          const m = line.getScreenCTM()!;
          const length = line.getTotalLength();
          for (let d = 0; d <= length; d += 0.5) {
            const p = line.getPointAtLength(d).matrixTransform(m);
            const dx = Math.max(b.left - p.x, 0, p.x - b.right);
            const dy = Math.max(b.top - p.y, 0, p.y - b.bottom);
            edges = Math.min(edges, Math.hypot(dx, dy) / scale);
          }
          if (g.getAttribute('data-id')!.endsWith('>team-finance')) {
            // The arrowhead's tip lies a line's width past the end of its edge.
            tips.push((card.left - line.getPointAtLength(length).matrixTransform(m).x) / scale - parseFloat(getComputedStyle(line).strokeWidth));
          }
        }
        return {
          edges, tips, below: (b.top - card.bottom) / scale, width: b.width / scale, height: b.height / scale,
          hit: middle === el,
        };
      });
      expect.soft(at.edges).toBeGreaterThan(5);
      expect.soft(at.below).toBeGreaterThan(2);
      expect.soft(at.tips).toHaveLength(side === 'downstream' || opened ? 1 : 0);
      for (const tip of at.tips) expect.soft(tip).toBeGreaterThan(1);
      expect.soft(at.width).toBeGreaterThanOrEqual(16);
      expect.soft(at.height).toBeGreaterThanOrEqual(16);
      expect.soft(at.hit).toBe(true);
      await expect(button).toBeFocused();
    });
  }
}
