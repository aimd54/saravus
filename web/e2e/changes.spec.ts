// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test, type Page } from '@playwright/test';

const READERS = '/journey/wr-orders?direction=both&depth=4';

interface Wire { observedAt: string; hops: { id: string; name: string; state?: string }[] }

const jobs = (page: Page) => page.locator('.react-flow__node').filter({ has: page.locator('.sv-many') }).filter({ hasText: / jobs/ });

const event = (name: string, data: unknown) => `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`;

// The first stream sends the journey, in which one job failed, and then the
// changes; any later one stays silent. A stream that ends is not opened again
// while a test runs. The object returned counts the plain requests.
async function served(page: Page, pick: (changes: unknown[]) => unknown[]): Promise<{ plain: number }> {
  const j = (await (await page.request.get('/api/v1/journeys/wr-orders?direction=both&depth=4')).json()) as Wire;
  const failed = j.hops.find((h) => h.id === 'wr-job-147')!;
  const passed = j.hops.find((h) => h.id === 'wr-job-010')!;
  expect([failed.state, passed.state]).toEqual(['failed', 'ok']);
  const as = (h: typeof failed, id: typeof failed) => ({ ...h, id: id.id, name: id.name });
  const changes = [
    { after: 0, observedAt: j.observedAt, hops: [as(failed, passed)], edges: [] },
    { after: 1, observedAt: j.observedAt, hops: [as(passed, failed), passed], edges: [] },
  ];
  const seen = { plain: 0 };
  let streams = 0;
  await page.route(/\/api\/v1\/journeys\/wr-orders(\/live)?\?/, (r) => {
    if (!r.request().url().includes('/live?')) {
      seen.plain++;
      return r.fulfill({ contentType: 'application/json', body: JSON.stringify(j) });
    }
    expect(r.request().url()).toContain('changes=1');
    const events = streams++ === 0 ? event('journey', j) + pick(changes).map((c) => event('change', c)).join('') : '';
    return r.fulfill({ contentType: 'text/event-stream', body: `retry: 600000\n\n${events}` });
  });
  return seen;
}

test('the page shows what each change makes of the journey', async ({ page }) => {
  const seen = await served(page, (c) => c.slice(0, 1));
  await page.goto(READERS);
  await expect(jobs(page)).toContainText('2 failed');
  expect(seen.plain).toBe(1);
});

test('changes add up', async ({ page }) => {
  const seen = await served(page, (c) => c);
  await page.goto(READERS);
  await expect(jobs(page)).toContainText('260 jobs');
  await expect(jobs(page)).not.toContainText('failed');
  expect(seen.plain).toBe(1);
});

test('a page that missed a change asks for the journey again', async ({ page }) => {
  const seen = await served(page, (c) => c.slice(1));
  await page.goto(READERS);
  await expect.poll(() => seen.plain).toBe(2);
  await expect(jobs(page)).toContainText('1 failed');
});
