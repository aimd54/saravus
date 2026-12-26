// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, test, type Page } from '@playwright/test';

// The demo's release journey: 46 hops before the release, 50 during it.
const JOURNEY = '/journey/rl-dash?direction=upstream&depth=10';
const BEFORE = 46;
const DURING = 50;
const REMOVED = ['rl-legacy-codes', 'rl-legacy-export', 'rl-legacy-import', 'rl-legacy-stock'];
const ADDED = ['rl-build-calais', 'rl-daily-calais', 'rl-raw-calais', 'rl-raw-returns',
  'rl-stream-calais', 'rl-stream-returns', 'rl-topic-calais', 'rl-topic-returns'];
// How far a card held still may be from where it was, in screen pixels.
const STILL = 0.5;

const card = (page: Page, id: string) => page.locator(`[data-hop="${id}"]`);
const node = (page: Page, id: string) => page.locator(`.react-flow__node[data-id="${id}"]`);

// The final layout of a journey of this many hops is on screen, with these
// cards unfolded, and neither the cards nor the view are moving.
async function settled(page: Page, hops: number, open: string) {
  const canvas = page.getByTestId('canvas');
  await expect(page.locator('[data-hop]')).toHaveCount(hops);
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(canvas).toHaveAttribute('data-open', open);
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  const places = () => page.locator('[data-hop]').evaluateAll((all) => JSON.stringify(all.map((el) => el.getBoundingClientRect())));
  await expect.poll(async () => {
    const a = await places();
    await page.waitForTimeout(100);
    return a === await places();
  }).toBe(true);
}

async function leftMiddle(page: Page, id: string) {
  const b = (await card(page, id).boundingBox())!;
  return { x: b.x, y: b.y + b.height / 2 };
}

const distance = (a: { x: number; y: number }, b: { x: number; y: number }) => Math.hypot(a.x - b.x, a.y - b.y);

// Opens the journey as the demo held before the release answers it, and
// keeps its stream waiting. The function returned lets the stream through
// to the demo held during the release, whose first event is the update. The
// canvas lists the cards it shows unfolded in the journey's order.
async function openBefore(page: Page, open: string, shown = open): Promise<() => void> {
  let release = () => {};
  const released = new Promise<void>((resolve) => { release = resolve; });
  await page.route(/\/api\/v1\/journeys\/rl-dash\?/, (r) => r.continue({ url: r.request().url().replace(':8099', ':8095') }));
  await page.route(/\/api\/v1\/journeys\/rl-dash\/live\?/, async (r) => {
    await released;
    await r.continue();
  });
  await page.goto(`${JOURNEY}${open && `&open=${open}`}`);
  await settled(page, BEFORE, shown);
  for (const id of REMOVED) await expect(card(page, id)).toHaveCount(1);
  for (const id of ADDED) await expect(card(page, id)).toHaveCount(0);
  return release;
}

async function released(page: Page, open: string) {
  await settled(page, DURING, open);
  for (const id of REMOVED) await expect(card(page, id)).toHaveCount(0);
  for (const id of ADDED) await expect(card(page, id)).toBeVisible();
}

test('an update that adds and removes hops leaves the unfolded cards open, the first in place and focused', async ({ page }) => {
  const shown = 'rl-build-dresden,rl-gold-forecast';
  const update = await openBefore(page, 'rl-gold-forecast,rl-build-dresden', shown);
  await node(page, 'rl-gold-forecast').focus();
  const before = await leftMiddle(page, 'rl-gold-forecast');
  const other = await leftMiddle(page, 'rl-build-dresden');
  update();
  await released(page, shown);
  for (const id of shown.split(',')) {
    await expect(card(page, id)).toHaveAttribute('data-unfolded', 'true');
    await expect(card(page, id).getByRole('button', { name: 'Full history' })).toBeVisible();
  }
  await expect(node(page, 'rl-gold-forecast')).toBeFocused();
  expect(distance(await leftMiddle(page, 'rl-gold-forecast'), before)).toBeLessThan(STILL);
  // The layout did change around it.
  expect(distance(await leftMiddle(page, 'rl-build-dresden'), other)).toBeGreaterThan(10);
});

test('an update leaves the cause an at-risk tab selected in place and focused', async ({ page }) => {
  const update = await openBefore(page, '');
  await card(page, 'rl-dash').getByRole('button', { name: /at risk/ }).click();
  await expect(node(page, 'rl-build-esbjerg')).toBeFocused();
  await settled(page, BEFORE, '');
  const before = await leftMiddle(page, 'rl-build-esbjerg');
  const root = await leftMiddle(page, 'rl-dash');
  update();
  await released(page, '');
  await expect(node(page, 'rl-build-esbjerg')).toBeFocused();
  await expect(node(page, 'rl-build-esbjerg')).toHaveClass(/selected/);
  expect(distance(await leftMiddle(page, 'rl-build-esbjerg'), before)).toBeLessThan(STILL);
  expect(distance(await leftMiddle(page, 'rl-dash'), root)).toBeGreaterThan(10);
});

test('an update that removes the first unfolded card, focused, holds the next one still', async ({ page }) => {
  const update = await openBefore(page, 'rl-legacy-import,rl-build-dresden', 'rl-build-dresden,rl-legacy-import');
  await node(page, 'rl-legacy-import').focus();
  const before = await leftMiddle(page, 'rl-build-dresden');
  update();
  await released(page, 'rl-build-dresden');
  await expect(card(page, 'rl-build-dresden')).toHaveAttribute('data-unfolded', 'true');
  expect(distance(await leftMiddle(page, 'rl-build-dresden'), before)).toBeLessThan(STILL);
  // The focus went with the card; Tab goes on from there, to another card.
  await page.keyboard.press('Tab');
  await expect(page.locator('.react-flow__node:focus')).toHaveCount(1);
});

test('an update that removes the only unfolded card holds the root still', async ({ page }) => {
  const update = await openBefore(page, 'rl-legacy-import');
  const before = await leftMiddle(page, 'rl-dash');
  update();
  await released(page, '');
  expect(distance(await leftMiddle(page, 'rl-dash'), before)).toBeLessThan(STILL);
});

test('the unfolded card holds still in every frame while hops come and go', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto(`http://127.0.0.1:8098${JOURNEY}&open=rl-gold-forecast`);
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-open', 'rl-gold-forecast');
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  await expect(card(page, 'rl-gold-forecast')).toBeVisible();
  // Every frame until the journey has grown and shrunk again: how many hops
  // it draws, whether they are moving, and where the unfolded card is.
  const frames = await page.evaluate(({ before, during }) => new Promise<{ hops: number; moving: boolean; x: number; y: number; unfolded: boolean }[]>((resolve) => {
    const seen: { hops: number; moving: boolean; x: number; y: number; unfolded: boolean }[] = [];
    const step = () => {
      const el = document.querySelector('[data-hop="rl-gold-forecast"]')!;
      const b = el.getBoundingClientRect();
      const hops = document.querySelectorAll('[data-hop]').length;
      const moving = document.querySelector('[data-testid="canvas"]')!.getAttribute('data-tween') === 'running';
      seen.push({ hops, moving, x: b.x, y: b.y + b.height / 2, unfolded: el.getAttribute('data-unfolded') === 'true' });
      const grown = seen.findIndex((f, i) => f.hops === during && seen.slice(0, i).some((g) => g.hops === before));
      if (grown >= 0 && !moving && hops === before) resolve(seen);
      else requestAnimationFrame(step);
    };
    step();
  }), { before: BEFORE, during: DURING });
  // A hop removed goes at once and one added comes with the new layout, so
  // between the two only the hops common to both are drawn.
  const common = BEFORE - REMOVED.length;
  expect([...new Set(frames.map((f) => f.hops))].filter((n) => n !== common).sort()).toEqual([BEFORE, DURING]);
  expect(frames.filter((f) => f.moving).length).toBeGreaterThan(0);
  expect(frames.filter((f) => !f.unfolded)).toEqual([]);
  expect(Math.max(...frames.map((f) => distance(f, frames[0]!)))).toBeLessThan(STILL);
});

// The edges with a point more than half a pixel inside a card that is not one
// of their two, in the canvas's own pixels, and how many edges were looked at.
const passing = (page: Page) => page.evaluate(() => {
  const cards = [...document.querySelectorAll<HTMLElement>('.react-flow__node')].map((el) => {
    const at = new DOMMatrixReadOnly(getComputedStyle(el).transform);
    return { id: el.dataset.id!, left: at.e, top: at.f, right: at.e + el.offsetWidth, bottom: at.f + el.offsetHeight };
  });
  const edges = [...document.querySelectorAll('.react-flow__edge')];
  const found = edges.flatMap((edge) => {
    const id = edge.getAttribute('data-id')!;
    const others = cards.filter((c) => !id.split('>').includes(c.id));
    const line = edge.querySelector<SVGPathElement>('.sv-edge-line')!;
    const length = line.getTotalLength();
    const behind = new Set<string>();
    for (let at = 0; at <= length; at += 2) {
      const p = line.getPointAtLength(at);
      for (const c of others) if (p.x > c.left + 0.5 && p.x < c.right - 0.5 && p.y > c.top + 0.5 && p.y < c.bottom - 0.5) behind.add(`${id} behind ${c.id}`);
    }
    return [...behind];
  });
  return { edges: edges.length, cards: cards.length, found };
});

for (const open of ['', 'rl-build-dresden']) {
  test(`no edge passes behind a card that is not its own, with ${open || 'no card'} unfolded`, async ({ page }) => {
    await page.goto(`${JOURNEY}${open && `&open=${open}`}`);
    await settled(page, DURING, open);
    expect(await passing(page)).toEqual({ edges: 52, cards: DURING, found: [] });
  });
}
