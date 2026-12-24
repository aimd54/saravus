// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
