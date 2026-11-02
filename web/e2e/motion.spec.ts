// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from '@playwright/test';

test('the motion button stops and restarts movement', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
  const canvas = page.locator('.react-flow');
  const motion = page.getByRole('button', { name: 'motion' });
  await expect(motion).toHaveAttribute('aria-pressed', 'true');

  await motion.click();
  await expect(motion).toHaveAttribute('aria-pressed', 'false');
  const a = await canvas.screenshot();
  await page.waitForTimeout(1000);
  const b = await canvas.screenshot();
  expect(a.equals(b), 'paused, the canvas moved').toBe(true);

  await motion.click();
  const c = await canvas.screenshot();
  await page.waitForTimeout(1000);
  const d = await canvas.screenshot();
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
