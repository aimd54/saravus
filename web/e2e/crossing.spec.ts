// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';

const CROSSING = '/journey/delivery-performance?direction=upstream&depth=7';

async function drawn(page: Page) {
  await page.goto(CROSSING);
  await expect(page.locator('[data-hop]')).toHaveCount(9);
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

test('Tab goes along the path, through the boxes', async ({ page }) => {
  await drawn(page);
  await page.locator('.react-flow__node[data-id="logistics-scans"]').focus();
  const stops = ['logistics-scans'];
  for (let i = 0; i < 8; i++) {
    await page.keyboard.press('Tab');
    stops.push((await page.evaluate(() => document.activeElement?.getAttribute('data-id'))) ?? '');
  }
  expect(stops).toEqual(['logistics-scans', 'scans-ingest', 'logistics-parcel-scans', 'b-unowned', 'b-finance',
    'gold-delivery-costs', 'delivery-report', 'logistics-delivery-report', 'delivery-performance']);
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
  await expect(page.getByRole('img', { name: "logistics.parcel_scans feeds team-finance's part" })).toBeAttached();
  await expect(page.getByRole('img', { name: "team-finance's part feeds gold.delivery_costs" })).toBeAttached();
  await expect(page.getByRole('group', { name: 'a part no team owns' })).toBeAttached();
});
