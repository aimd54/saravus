// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { passing } from './edges';

// The demo's table that 260 jobs and 40 dashboards read.
const READERS = '/journey/wr-orders?direction=both&depth=4';
const FAILED = 'wr-job-147';
// How far a card held still may be from where it was, in screen pixels.
const STILL = 0.5;

interface Wire {
  hops: { id: string; role: string; state?: string }[];
  edges: { id: string; from: string; to: string }[];
}

const cards = (page: Page) => page.locator('.react-flow__node');
const jobs = (page: Page) => page.locator('.react-flow__node').filter({ has: page.locator('.sv-many') }).filter({ hasText: / jobs/ });
const members = (page: Page) => page.locator('[data-member]');
const focused = (page: Page) => page.evaluate(() => {
  const el = document.activeElement!;
  return el.getAttribute('data-member') ?? el.getAttribute('aria-label') ?? el.tagName;
});

async function still(page: Page) {
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  await page.evaluate(() => document.fonts.ready);
  const all = () => cards(page).evaluateAll((els) => JSON.stringify(els.map((el) => el.getBoundingClientRect())));
  await expect.poll(async () => {
    const a = await all();
    await page.waitForTimeout(100);
    return a === await all();
  }).toBe(true);
}

const places = (page: Page) => cards(page).evaluateAll((els) => Object.fromEntries(els.map((el) => [el.getAttribute('data-id'), JSON.stringify(el.getBoundingClientRect())])));

async function leftMiddle(page: Page) {
  const b = (await jobs(page).boundingBox())!;
  return { x: b.x, y: b.y + b.height / 2 };
}
const distance = (a: { x: number; y: number }, b: { x: number; y: number }) => Math.hypot(a.x - b.x, a.y - b.y);

// The journey as a demo held at another step gives it.
const journeyAt = async (request: APIRequestContext, port: number) =>
  (await (await request.get(`http://127.0.0.1:${port}/api/v1/journeys/wr-orders?direction=both&depth=4`)).json()) as Wire;

/** The journey with only the first n of the reading jobs, and what they write. */
const only = (j: Wire, n: number): Wire => {
  const gone = (id: string) => Number(/^wr-(?:job|mart)-(\d+)$/.exec(id)?.[1] ?? -1) >= n;
  return { ...j, hops: j.hops.filter((h) => !gone(h.id)), edges: j.edges.filter((e) => !gone(e.from) && !gone(e.to)) };
};

/** Serves first, then what the function returned is given. Each stream sends
 *  one journey and ends, and the browser opens the next half a second later. */
async function served(page: Page, first: Wire): Promise<(next: Wire) => void> {
  let body = JSON.stringify(first);
  await page.route(/\/api\/v1\/journeys\/wr-orders(\/live)?\?/, (r) => (r.request().url().includes('/live?')
    ? r.fulfill({ contentType: 'text/event-stream', body: `retry: 500\n\nevent: journey\ndata: ${body}\n\n` })
    : r.fulfill({ contentType: 'application/json', body })));
  return (next) => { body = JSON.stringify(next); };
}

for (const theme of ['dark', 'light'] as const) {
  test(`a table with 300 readers in the ${theme} theme, closed and open`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript((t) => localStorage.setItem('saravus.theme', t), theme);
    await page.goto(READERS);
    await still(page);
    expect(await cards(page).count()).toBe(8);
    await expect(jobs(page)).toContainText('260 jobs');
    await expect(jobs(page)).toContainText('1 failed');
    await expect(jobs(page)).toContainText('failed: pricing_app-daily');
    const mask = [page.locator('.sv-live')];
    await expect(page).toHaveScreenshot(`group-closed-${theme}.png`, { mask });
    await jobs(page).locator('.sv-face-name').click();
    await expect(members(page)).toHaveCount(20);
    await still(page);
    await page.evaluate(() => (document.activeElement as HTMLElement).blur());
    await expect(page).toHaveScreenshot(`group-open-${theme}.png`, { mask });
  });
}

test('a failure that arrives changes the counts, moves no card and ripples', async ({ page, request }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  const update = await served(page, await journeyAt(request, 8095));
  await page.goto(READERS);
  await still(page);
  await expect(jobs(page)).not.toContainText('failed');
  await expect(page.locator('.sv-ripple')).toHaveCount(0);
  const before = await places(page);
  update(await journeyAt(request, 8099));
  await expect(jobs(page)).toContainText('1 failed');
  await expect(jobs(page)).toContainText('254 ok');
  await expect(jobs(page).locator('.sv-ripple-failed')).toBeAttached();
  await still(page);
  expect(await places(page)).toEqual(before);
});

test('a failure in an open group changes its card in place, and no card moves', async ({ page, request }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const update = await served(page, only(await journeyAt(request, 8095), 200));
  await page.goto(READERS);
  await jobs(page).click();
  await still(page);
  // The failing job is on the last page of 200 but for the unknown ones.
  for (let i = 0; i < 7; i++) await page.getByRole('button', { name: 'next' }).click();
  const card = page.locator(`[data-member="${FAILED}"]`);
  await expect(card.locator('.sv-st-ok')).toBeVisible();
  const [before, order] = [await places(page), await members(page).evaluateAll((els) => els.map((el) => el.getAttribute('data-member')))];
  update(only(await journeyAt(request, 8099), 200));
  await expect(card.locator('.sv-st-failed')).toBeVisible();
  await expect(jobs(page)).toContainText('1 failed');
  await expect(card.locator('.sv-ripple')).toBeHidden();
  expect(await members(page).evaluateAll((els) => els.map((el) => el.getAttribute('data-member')))).toEqual(order);
  expect(await places(page)).toEqual(before);
});

test('a hop that joins or leaves keeps the left middle of the group still', async ({ page, request }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const all = await journeyAt(request, 8099);
  const update = await served(page, only(all, 16));
  await page.goto(READERS);
  await still(page);
  const closed = await places(page);
  update(only(all, 17));
  await expect(jobs(page)).toContainText('17 jobs');
  await still(page);
  expect(await places(page)).toEqual(closed);

  await jobs(page).click();
  await expect(members(page)).toHaveCount(17);
  await still(page);
  const height = async () => (await jobs(page).boundingBox())!.height;
  const [before, tall] = [await leftMiddle(page), await height()];
  update(only(all, 16));
  await expect(members(page)).toHaveCount(16);
  await still(page);
  expect(await height()).toBeLessThan(tall);
  expect(distance(await leftMiddle(page), before)).toBeLessThan(STILL);
  update(only(all, 18));
  await expect(members(page)).toHaveCount(18);
  await still(page);
  expect(await height()).toBeCloseTo(tall, 0);
  expect(distance(await leftMiddle(page), before)).toBeLessThan(STILL);
});

test('a page loaded with 12 readers has their cards, which one more reader leaves as they are', async ({ page, request }) => {
  const all = await journeyAt(request, 8099);
  const update = await served(page, only(all, 12));
  await page.goto(READERS);
  await still(page);
  await expect(page.locator('.react-flow__node[data-id^="wr-job-"]')).toHaveCount(12);
  update(only(all, 14));
  await expect(page.locator('.react-flow__node[data-id^="wr-job-"]')).toHaveCount(14);
  await page.reload();
  await expect(jobs(page)).toContainText('14 jobs');
  await expect(page.locator('.react-flow__node[data-id^="wr-job-"]')).toHaveCount(0);
});

test('opening and closing move everything but the left middle of the group', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto(READERS);
  await still(page);
  // Each frame from the press until the tween is over, by the group's own
  // place on the canvas, which a pan of the view does not change.
  const watch = () => page.evaluate(() => {
    const w = window as unknown as { seen: { x: number; y: number; width: number }[] };
    w.seen = [];
    const until = performance.now() + 700;
    const step = () => {
      const el = [...document.querySelectorAll<HTMLElement>('.sv-many')].find((m) => m.textContent!.includes(' jobs'))!;
      const at = new DOMMatrixReadOnly(getComputedStyle(el.closest('.react-flow__node')!).transform);
      const [width, height] = [parseFloat(el.style.width), parseFloat(el.style.height)];
      w.seen.push({ x: at.e, y: at.f + height / 2, width });
      if (performance.now() < until) requestAnimationFrame(step);
    };
    step();
  });
  const seen = async () => {
    await page.waitForTimeout(800);
    return page.evaluate(() => (window as unknown as { seen: { x: number; y: number; width: number }[] }).seen);
  };
  for (const [name, from, to] of [['show the 260 jobs', 212, 666], ['close', 666, 212]] as const) {
    await watch();
    await page.getByRole('button', { name }).click();
    const frames = await seen();
    expect(frames[0]!.width).toBe(from);
    expect(frames.at(-1)!.width).toBe(to);
    expect(frames.filter((f) => f.width > 212 && f.width < 666).length, 'frames on the way').toBeGreaterThan(2);
    // React Flow places a card a frame after it has its size.
    expect(distance(frames.at(-1)!, frames[0]!)).toBeLessThan(STILL);
  }
});

test('with motion reduced a group opens at once', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto(READERS);
  await still(page);
  await page.evaluate(() => {
    const w = window as unknown as { widths: Set<string>; tweens: Set<string> };
    w.widths = new Set();
    w.tweens = new Set();
    new MutationObserver(() => {
      w.widths.add([...document.querySelectorAll<HTMLElement>('.sv-many')].find((m) => m.textContent!.includes(' jobs'))!.style.width);
      w.tweens.add(document.querySelector<HTMLElement>('.sv-canvas')!.dataset.tween!);
    }).observe(document.querySelector('.sv-canvas')!, { subtree: true, childList: true, attributes: true });
  });
  await page.getByRole('button', { name: 'show the 260 jobs' }).click();
  await expect(members(page)).toHaveCount(20);
  expect(await page.evaluate(() => {
    const w = window as unknown as { widths: Set<string>; tweens: Set<string> };
    return { widths: [...w.widths].filter((x) => x !== '212px'), tweens: [...w.tweens] };
  })).toEqual({ widths: ['666px'], tweens: ['idle'] });
});

test('the keyboard opens a group, reads its members, and comes back to its button', async ({ page }) => {
  await page.goto(READERS);
  await still(page);
  await jobs(page).focus();
  await page.keyboard.press('Enter');
  await expect.poll(() => focused(page)).toBe(FAILED);
  await still(page);
  await page.keyboard.press('Tab');
  await expect.poll(() => focused(page)).toBe('wr-job-031');
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.press('Shift+Tab');
  expect(await page.evaluate(() => document.activeElement!.textContent)).toBe('next');
  await page.keyboard.press('Space');
  await expect(page.getByText('21 to 40 of 260')).toBeVisible();
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.press('Enter');
  await expect(page.getByText('1 to 20 of 260')).toBeVisible();
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await expect.poll(() => focused(page)).toBe(FAILED);
  await page.keyboard.press('Enter');
  await expect(page.locator(`.react-flow__node[data-id="${FAILED}"] [data-unfolded="true"]`)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(members(page)).toHaveCount(0);
  await expect(page.locator(`.react-flow__node[data-id="${FAILED}"]`)).toHaveCount(0);
  await expect.poll(() => focused(page)).toBe('show the 260 jobs');
  await expect(page).not.toHaveURL(/group=|open=/);
});

test('a group stays open over a reload and Back, and a link shows a member', async ({ page }) => {
  await page.goto(READERS);
  await jobs(page).click();
  await expect(page).toHaveURL(/&group=[0-9a-f]{8}$/);
  await expect(members(page)).toHaveCount(20);
  await page.reload();
  await expect(members(page)).toHaveCount(20);
  await members(page).first().click();
  await expect(page.locator(`.react-flow__node[data-id="${FAILED}"] [data-unfolded="true"]`)).toBeVisible();
  const url = page.url();
  await page.getByRole('button', { name: 'Full history' }).click();
  await expect(page.getByRole('heading', { name: 'pricing_app-daily' })).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(url);
  await expect(members(page)).toHaveCount(20);

  await page.goto(`${READERS}&open=${FAILED}&group=nothing`);
  await expect(page.locator(`.react-flow__node[data-id="${FAILED}"] [data-unfolded="true"]`)).toBeVisible();
  await expect(jobs(page).filter({ hasText: '260 jobs' })).toBeVisible();
  await expect(members(page)).toHaveCount(0);
});

test('an at-risk tab whose cause is in a group shows the cause', async ({ page }) => {
  await page.goto(READERS);
  await still(page);
  await page.locator('.react-flow__node[data-id="wr-board"]').getByRole('button', { name: /at risk/ }).click();
  const cause = page.locator(`.react-flow__node[data-id="${FAILED}"]`);
  await expect(cause.locator('[data-unfolded="true"]')).toBeVisible();
  await expect(cause).toBeFocused();
  await still(page);
  const [b, v] = [(await cause.boundingBox())!, (await page.getByTestId('canvas').boundingBox())!];
  expect(distance({ x: b.x + b.width / 2, y: b.y + b.height / 2 }, { x: v.x + v.width / 2, y: v.y + v.height / 2 })).toBeLessThan(2);
});

test('a member unfolded beside its open group is brought into view, and no edge passes behind a card', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto(READERS);
  await jobs(page).click();
  await members(page).first().click();
  const own = page.locator(`.react-flow__node[data-id="${FAILED}"]`);
  await expect(own.locator('[data-unfolded="true"]')).toBeVisible();
  const view = (await page.getByTestId('canvas').boundingBox())!;
  await expect.poll(async () => {
    const b = (await own.boundingBox())!;
    return b.x >= view.x && b.y >= view.y && b.x + b.width <= view.x + view.width && b.y + b.height <= view.y + view.height;
  }).toBe(true);
  await still(page);
  expect(await passing(page)).toEqual({ edges: 9, cards: 9, found: [] });
});

test('a hop is found by typing its name, spaces included, wherever it is', async ({ page }) => {
  await page.goto(READERS);
  await still(page);
  await page.getByRole('button', { name: 'show the 40 dashboards' }).click();
  await expect(members(page)).toHaveCount(20);
  await still(page);
  const frame = page.locator('.sv-frame');
  const [before, width] = [await places(page), (await frame.boundingBox())!.width];
  const last = 'Orders: fraud, west';
  await expect(members(page).filter({ hasText: last })).toHaveCount(0);
  const search = page.getByRole('textbox', { name: 'find by name' });
  await search.click();
  await page.keyboard.type('fraud, w', { delay: 20 });
  await expect(search).toHaveValue('fraud, w');
  await expect(members(page)).toHaveCount(1);
  await expect(members(page)).toHaveAccessibleName(`dashboard ${last}, ok`);
  await expect(page.getByText('1 to 1 of 1')).toBeVisible();
  // Neither the frame nor any other card moved.
  expect(await places(page)).toEqual(before);
  expect((await frame.boundingBox())!.width).toBe(width);
  // From the search, Tab leads to the hop, which Enter unfolds.
  let reached = false;
  for (let i = 0; i < 8 && !reached; i++) {
    await page.keyboard.press('Tab');
    reached = (await focused(page)) === 'wr-dash-39';
  }
  expect(reached, 'Tab reached the hop found').toBe(true);
  await page.keyboard.press('Enter');
  await expect(page.locator('.react-flow__node[data-id="wr-dash-39"] [data-unfolded="true"]')).toBeVisible();
});

test('a count shows only its hops, and all again', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto(READERS);
  await jobs(page).click();
  await expect(members(page)).toHaveCount(20);
  await still(page);
  const before = await places(page);
  await page.getByRole('button', { name: '1 failed' }).click();
  await expect(members(page)).toHaveCount(1);
  await expect(members(page)).toHaveAttribute('data-member', FAILED);
  await expect(page.getByText('1 to 1 of 1')).toBeVisible();
  expect(await places(page)).toEqual(before);
  await page.getByRole('button', { name: '1 failed' }).click();
  await expect(members(page)).toHaveCount(20);
});
