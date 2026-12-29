// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

interface Wire {
  observedAt: string;
  hops: { id: string; state?: string; detail?: { inputs?: string[]; outputs?: string[] } }[];
  edges: { from: string; to: string }[];
}
// On one line, as an event carries it.
const JOURNEY = JSON.stringify(JSON.parse(readFileSync('../internal/demo/testdata/journey.json', 'utf8')));
const without = (hop: string, name: string) => {
  const j = JSON.parse(JOURNEY) as Wire;
  j.hops = j.hops.filter((h) => h.id !== hop);
  j.edges = j.edges.filter((e) => e.from !== hop && e.to !== hop);
  for (const { detail } of j.hops) {
    if (detail?.inputs) detail.inputs = detail.inputs.filter((n) => n !== name);
    if (detail?.outputs) detail.outputs = detail.outputs.filter((n) => n !== name);
  }
  return JSON.stringify(j);
};
const changed = (f: (j: Wire) => void) => {
  const j = JSON.parse(JOURNEY) as Wire;
  f(j);
  return JSON.stringify(j);
};

/** Serves the journey, then what `now` is given: a journey,
 *  or nothing for one that is no longer there. Each stream sends one journey
 *  and ends, and the browser opens the next half a second later. */
async function served(page: Page) {
  let body: string | undefined = JOURNEY;
  let streams = 0;
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => {
    if (body === undefined) return r.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"no such hop"}' });
    if (!r.request().url().includes('/live?')) return r.fulfill({ contentType: 'application/json', body });
    streams++;
    return r.fulfill({ contentType: 'text/event-stream', body: `retry: 500\n\nevent: journey\ndata: ${body}\n\n` });
  });
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=5&open=silver-customers');
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-open', 'silver-customers');
  await expect(page.getByTestId('canvas')).toHaveAttribute('data-tween', 'idle');
  return {
    now: (next: string | undefined) => { body = next; },
    /** Waits until two more streams have sent their journey. */
    twice: async () => {
      const from = streams;
      await expect.poll(() => streams, { timeout: 10_000 }).toBeGreaterThan(from + 2);
    },
  };
}

test('a hop missing from the latest journey does not stay on a frozen screen', async ({ page }) => {
  const server = await served(page);
  await page.getByRole('button', { name: 'freeze' }).click();
  await expect(page.getByRole('button', { name: 'resume' })).toBeVisible();
  await expect(page.locator('.sv-main')).toContainText('silver.customers');
  server.now(without('silver-customers', 'silver.customers'));
  await expect(page.locator('[data-hop]')).toHaveCount(8);
  await expect(page.locator('.sv-main')).not.toContainText('silver.customers');
  await expect(page.getByRole('status').getByText('The freeze has ended: a hop it showed is no longer in the journey.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'freeze' })).toBeEnabled();
});

test('a journey that is no longer there does not stay on a frozen screen', async ({ page }) => {
  const server = await served(page);
  await page.getByRole('button', { name: 'freeze' }).click();
  await expect(page.getByRole('button', { name: 'resume' })).toBeVisible();
  server.now(undefined);
  await expect(page.locator('[data-hop]')).toHaveCount(0);
  await expect(page.getByText('The freeze has ended: the journey could not be read again.')).toBeVisible();
  await expect(page.getByText(/^No hop is named “daily-revenue-dashboard”/)).toBeVisible();
});

test('a frozen view says whether a change has arrived, once', async ({ page }) => {
  const server = await served(page);
  await page.getByRole('button', { name: 'freeze' }).click();
  const region = page.locator('.sv-banners > div[role="status"]');
  const unchanged = 'Frozen. Showing the journey as observed at 02:40:00. No change has arrived since.';
  await expect(region).toHaveText(unchanged);
  // Each change of the region is an announcement.
  await region.evaluate((el) => {
    const w = window as unknown as { said: string[] };
    w.said = [];
    new MutationObserver(() => w.said.push(el.textContent)).observe(el, { subtree: true, childList: true, characterData: true });
  });
  const said = () => page.evaluate(() => (window as unknown as { said: string[] }).said);
  server.now(changed((j) => { j.observedAt = '2026-10-16T02:41:00Z'; }));
  await server.twice();
  expect(await said()).toEqual([]);
  await expect(region).toHaveText(unchanged);

  server.now(changed((j) => { j.hops.find((h) => h.id === 'daily-revenue')!.state = 'late'; }));
  const newer = 'Frozen. Showing the journey as observed at 02:40:00. Newer data is available.';
  await expect(region).toHaveText(newer);
  await server.twice();
  expect(await said()).toEqual([newer]);
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveClass(/sv-st-failed/);
  await page.getByRole('button', { name: 'resume' }).click();
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveClass(/sv-st-late/);
});
