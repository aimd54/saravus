// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';

const INCIDENT = '/journey/daily-revenue-dashboard?direction=upstream&depth=5';
// Longer than a click in a card's text waits before it folds the card.
const FOLD_WAIT = 400;

// The layout for the open cards is on screen and still. After a toggle
// the old frame stays drawn, idle, while the new layout runs, so the open
// cards it shows are waited for too.
async function settled(page: Page, open = '') {
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(canvas).toHaveAttribute('data-open', open);
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  await expect(page.locator('[data-hop]')).toHaveCount(9);
  await page.evaluate(() => document.fonts.ready);
}

async function whollyInView(page: Page, ...ids: string[]) {
  const view = (await page.getByTestId('canvas').boundingBox())!;
  for (const id of ids) {
    await expect.poll(async () => {
      const b = (await page.locator(`[data-hop="${id}"]`).boundingBox())!;
      return b.x >= view.x && b.x + b.width <= view.x + view.width && b.y >= view.y && b.y + b.height <= view.y + view.height;
    }, { message: `${id} wholly in view` }).toBe(true);
  }
}

for (const theme of ['dark', 'light'] as const) {
  test(`the incident in the ${theme} theme`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.addInitScript((t) => localStorage.setItem('saravus.theme', t), theme);
    await page.goto(INCIDENT);
    await settled(page);
    const mask = [page.locator('.sv-live')];
    await expect(page).toHaveScreenshot(`incident-${theme}.png`, { mask });
    await page.locator('[data-hop="daily-revenue"] .sv-name').click();
    await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'true');
    await settled(page, 'daily-revenue');
    // Unfolding moves the cards past the job right; the view pans so that
    // the journey's root, the dashboard, stays wholly in view with the job.
    await whollyInView(page, 'daily-revenue', 'daily-revenue-dashboard');
    // The unfolded job fits its card: its middle does not scroll, so it
    // leaves the wheel to the canvas and stays out of the Tab order, and
    // its links lie inside the card. jsdom lays nothing out, so this is
    // the layout's only check.
    const fit = await page.locator('[data-hop="daily-revenue"]').evaluate((card) => {
      const main = card.querySelector<HTMLElement>('.sv-full-main')!;
      const box = card.getBoundingClientRect();
      const links = card.querySelector<HTMLElement>('.sv-links')!.getBoundingClientRect();
      return {
        scroll: main.scrollHeight, client: main.clientHeight, top: box.top, bottom: box.bottom,
        linksTop: links.top, linksBottom: links.bottom, wheel: main.classList.contains('nowheel'), tab: main.getAttribute('tabindex'),
      };
    });
    expect(fit.scroll).toBeLessThanOrEqual(fit.client);
    expect(fit.linksTop).toBeGreaterThanOrEqual(fit.top);
    expect(fit.linksBottom).toBeLessThanOrEqual(fit.bottom);
    expect(fit).toMatchObject({ wheel: false, tab: null });
    await expect(page).toHaveScreenshot(`incident-unfolded-${theme}.png`, { mask });
  });
}

test('a click unfold keeps the root in view with motion on', async ({ page }) => {
  await page.goto(INCIDENT);
  await expect(page.locator('html')).toHaveAttribute('data-motion', 'on');
  await settled(page);
  await page.locator('[data-hop="daily-revenue"] .sv-name').click();
  await settled(page, 'daily-revenue');
  await whollyInView(page, 'daily-revenue', 'daily-revenue-dashboard');
});

test('an edge enters a job in its notch, on its straight side when unfolded', async ({ page }) => {
  await page.goto(INCIDENT);
  await settled(page);
  // How far inside the job's left side the edge ends, in the flow's pixels.
  // The handle is one pixel wide, centred on the entry, and React Flow ends
  // the edge at the handle's left: half a pixel short of the entry.
  const inset = async () => {
    const node = await page.locator('.react-flow__node[data-id="daily-revenue"]').evaluate((el) => new DOMMatrixReadOnly(getComputedStyle(el).transform).e);
    const d = await page.locator('.react-flow__edge[data-id="sales-events-raw>daily-revenue"] .sv-edge-line').getAttribute('d');
    return Math.round((Number(/H(-?[\d.]+)$/.exec(d!)![1]) - node) * 10) / 10;
  };
  await expect.poll(inset).toBe(4.5);
  await page.locator('[data-hop="daily-revenue"] .sv-name').click();
  await settled(page, 'daily-revenue');
  await expect.poll(inset).toBe(-0.5);
  await page.keyboard.press('Escape');
  await settled(page);
  await expect.poll(inset).toBe(4.5);
});

test("a job's arrow, outline and upstream count keep clear of each other where three edges meet", async ({ page }) => {
  const journey = JSON.parse(readFileSync('../internal/demo/testdata/journey.json', 'utf8')) as { hops: { id: string; beyond?: object }[] };
  journey.hops.find((h) => h.id === 'daily-revenue')!.beyond = { upstream: 12, downstream: 0 };
  const body = JSON.stringify(journey);
  await page.route(/\/api\/v1\/journeys\/[^?]+\?/, (r) => (r.request().url().includes('/live?')
    ? r.fulfill({ contentType: 'text/event-stream', body: `event: journey\ndata: ${body}\n\n` })
    : r.fulfill({ contentType: 'application/json', body })));
  await page.goto(INCIDENT);
  await settled(page);
  await expect(page.locator('.react-flow__edge[data-id$=">daily-revenue"]')).toHaveCount(3);
  const at = await page.locator('[data-hop="daily-revenue"]').evaluate((card) => {
    const box = card.getBoundingClientRect();
    const scale = box.width / 148;
    const chip = card.querySelector('.sv-chip-up')!.getBoundingClientRect();
    const words = card.querySelector('.sv-line')!.getBoundingClientRect();
    const stroke = parseFloat(getComputedStyle(card.querySelector('.sv-body')!).strokeWidth);
    const line = document.querySelector<SVGPathElement>('.react-flow__edge[data-id="ingest-orders>daily-revenue"] .sv-edge-line')!;
    const end = new DOMPoint(line.getPointAtLength(line.getTotalLength()).x, 0).matrixTransform(line.getScreenCTM()!).x;
    return {
      // The arrowhead's tip lies a line's width past the end of its edge.
      tip: (end - box.left) / scale + parseFloat(getComputedStyle(line).strokeWidth),
      outline: 9 - stroke / 2,
      // From the middle of the side, where edges enter, to the count.
      chip: (chip.top - (box.top + box.height / 2)) / scale,
      words: (chip.top - words.bottom) / scale,
    };
  });
  expect(at.tip).toBeGreaterThan(0);
  expect(at.tip).toBeLessThan(at.outline - 1);
  expect(at.chip).toBeGreaterThan(5);
  expect(at.words).toBeGreaterThanOrEqual(0);
});

test('unfold and fold with the keyboard', async ({ page }) => {
  await page.goto(INCIDENT);
  await settled(page);
  await page.locator('.react-flow__node[data-id="gold-revenue"]').focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'true');
  await expect(page).toHaveURL(/open=gold-revenue/);
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'false');
});

const bodyStroke = (page: Page, id: string) =>
  page.locator(`.react-flow__node[data-id="${id}"] .sv-body`).evaluate((el) => {
    const probe = document.body.appendChild(document.createElement('i'));
    probe.style.color = 'var(--sv-accent)';
    const accent = getComputedStyle(probe).color;
    probe.remove();
    return { stroke: getComputedStyle(el).stroke, width: getComputedStyle(el).strokeWidth, accent };
  });

test('a card reached by the keyboard is marked, and so is a cause once selected', async ({ page }) => {
  await page.goto(INCIDENT);
  await settled(page);
  const before = await bodyStroke(page, 'gold-revenue');
  expect(before.stroke).not.toBe(before.accent);
  await page.locator('.react-flow__node[data-id="daily-revenue"]').focus();
  let reached = false;
  for (let i = 0; i < 40 && !reached; i++) {
    await page.keyboard.press('Tab');
    reached = await page.evaluate(() => document.activeElement?.getAttribute('data-id')) === 'gold-revenue';
  }
  expect(reached, 'Tab reached gold-revenue').toBe(true);
  // The outline fades between colours, so each check waits out the fade.
  await expect.poll(async () => { const b = await bodyStroke(page, 'gold-revenue'); return b.stroke === b.accent && b.width === '2px'; }).toBe(true);
  await page.locator('[data-hop="daily-revenue-dashboard"]').getByRole('button', { name: /at risk/ }).click();
  await page.evaluate(() => (document.activeElement as HTMLElement).blur());
  await expect.poll(async () => { const b = await bodyStroke(page, 'daily-revenue'); return b.stroke === b.accent; }).toBe(true);
});

test('Esc keeps the card last in the open list where it was', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=gold-revenue,daily-revenue`);
  await settled(page, 'daily-revenue,gold-revenue');
  const card = page.locator('[data-hop="daily-revenue"]');
  const leftMiddle = async () => {
    const b = (await card.boundingBox())!;
    return { x: b.x, y: b.y + b.height / 2 };
  };
  const before = await leftMiddle();
  await page.keyboard.press('Escape');
  await settled(page);
  const after = await leftMiddle();
  expect(after.x).toBeCloseTo(before.x, 0);
  expect(after.y).toBeCloseTo(before.y, 0);
});

for (const key of ['Enter', 'Space']) {
  test(`${key} presses a card's buttons`, async ({ page }) => {
    await page.goto(`${INCIDENT}&open=daily-revenue`);
    await settled(page, 'daily-revenue');
    await page.locator('[data-hop="gold-revenue"]').getByRole('button', { name: /at risk/ }).focus();
    await page.keyboard.press(key);
    await expect(page.locator('.react-flow__node[data-id="daily-revenue"]')).toBeFocused();
    await page.locator('[data-hop="daily-revenue"]').getByRole('button', { name: 'Full history' }).focus();
    await page.keyboard.press(key);
    await expect(page.getByRole('heading', { name: 'daily-revenue' })).toBeVisible();
  });
}

test("Enter on a card's link opens it, and leaves the card unfolded", async ({ page, context }) => {
  // The demo's links name addresses that do not resolve; answer this one, so
  // the new tab holds the link's address and not the browser's error page.
  await context.route('https://grafana.internal/**', (r) => r.fulfill({ contentType: 'text/plain', body: 'ok' }));
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await page.locator('[data-hop="daily-revenue"]').getByRole('link', { name: 'Grafana' }).focus();
  const opened = context.waitForEvent('page');
  await page.keyboard.press('Enter');
  expect((await opened).url()).toContain('grafana');
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'true');
});

test('the at-risk tab moves to the cause', async ({ page }) => {
  await page.goto(INCIDENT);
  await settled(page);
  await page.locator('[data-hop="daily-revenue-dashboard"]').getByRole('button', { name: /at risk/ }).click();
  await expect(page.locator('.react-flow__node[data-id="daily-revenue"]')).toBeFocused();
});

test('every chip on a walk shows more when pressed', async ({ page }) => {
  await page.goto('/journey/lg-dash-1?direction=upstream&depth=2');
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(page.locator('[data-hop]')).toHaveCount(5);
  // lg-gold-1 feeds lg-dash-2 too, which no depth of this walk reaches.
  await expect(page.locator('.sv-chip-up')).not.toHaveCount(0);
  await expect(page.getByRole('button', { name: /more downstream/ })).toHaveCount(0);
  await page.locator('[data-hop="lg-gold-job-1"]').getByRole('button', { name: /more upstream/ }).click();
  await expect.poll(() => new URL(page.url()).searchParams.get('depth')).toBe('3');
  await expect.poll(() => page.locator('[data-hop]').count()).toBeGreaterThan(5);
});

test('an at-risk tab with its cause outside the walk leads to the cause', async ({ page }) => {
  await page.goto('/journey/daily-revenue-dashboard?direction=downstream&depth=3');
  await expect(page.locator('[data-hop]')).toHaveCount(1);
  await page.getByRole('button', { name: /at risk/ }).click();
  await expect.poll(() => new URL(page.url()).searchParams.get('direction')).toBe('upstream');
  const view = (await page.getByTestId('canvas').boundingBox())!;
  await expect.poll(async () => {
    const b = await page.locator('[data-hop="daily-revenue"]').boundingBox();
    return !!b && b.x >= view.x && b.x + b.width <= view.x + view.width && b.y >= view.y && b.y + b.height <= view.y + view.height;
  }).toBe(true);
  await page.goBack();
  await expect.poll(() => new URL(page.url()).searchParams.get('direction')).toBe('downstream');
  await expect(page.locator('[data-hop]')).toHaveCount(1);
});

test('the at-risk tab reaches a cause off screen', async ({ page }) => {
  await page.goto('/journey/lg-dash-1?depth=10');
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(page.locator('[data-hop="lg-dash-1"]')).toBeVisible();
  const view = (await canvas.boundingBox())!;
  await page.mouse.move(view.x + view.width - 60, view.y + view.height / 2);
  const zoom = () => page.locator('.react-flow__viewport').getAttribute('style');
  await expect.poll(async () => {
    await page.mouse.wheel(0, -400);
    return zoom();
  }).toContain('scale(1.5)');
  const inView = async (id: string) => {
    const b = await page.locator(`[data-hop="${id}"]`).boundingBox();
    return !!b && b.x >= view.x && b.x + b.width <= view.x + view.width;
  };
  await page.mouse.move(view.x + view.width - 5, view.y + 8);
  await page.mouse.down();
  await page.mouse.move(view.x + view.width - 650, view.y + 8, { steps: 12 });
  await page.mouse.up();
  await expect.poll(() => inView('lg-batch-5')).toBe(false);
  await expect(page.locator('.react-flow__node')).toHaveCount(26);
  await page.locator('[data-hop="lg-dash-1"]').getByRole('button', { name: /at risk/ }).focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('.react-flow__node[data-id="lg-batch-5"]')).toBeFocused();
  await expect.poll(() => inView('lg-batch-5')).toBe(true);
});

test('Tab reaches a card off screen, and the view follows what has the focus', async ({ page }) => {
  await page.goto('/journey/lg-dash-1?depth=10');
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  await expect(page.locator('[data-hop="lg-dash-1"]')).toBeVisible();
  const view = (await canvas.boundingBox())!;
  await page.mouse.move(view.x + view.width - 60, view.y + view.height / 2);
  await expect.poll(async () => {
    await page.mouse.wheel(0, -400);
    return page.locator('.react-flow__viewport').getAttribute('style');
  }).toContain('scale(1.5)');
  await page.mouse.move(view.x + view.width - 5, view.y + 8);
  await page.mouse.down();
  await page.mouse.move(view.x + view.width - 650, view.y + 8, { steps: 12 });
  await page.mouse.up();
  const start = (await page.locator('[data-hop="lg-dash-1"]').boundingBox())!;
  expect(start.x + start.width).toBeLessThanOrEqual(view.x + view.width);
  await page.locator('.react-flow__node[data-id="lg-dash-1"]').focus();
  // Backwards, since going forwards a node takes the focus before its buttons.
  const focusedInView = () => page.evaluate((v) => {
    const b = document.activeElement!.getBoundingClientRect();
    return b.left >= v.x && b.right <= v.x + v.width && b.top >= v.y && b.bottom <= v.y + v.height;
  }, view);
  let reached = false;
  for (let i = 0; i < 120 && !reached; i++) {
    await page.keyboard.press('Shift+Tab');
    await expect.poll(focusedInView, { message: `stop ${i} in view` }).toBe(true);
    reached = await page.evaluate(() => document.activeElement?.getAttribute('data-id')) === 'lg-batch-5';
  }
  expect(reached, 'Shift+Tab reached lg-batch-5').toBe(true);
});

test('text in an unfolded card can be selected and copied', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  const card = page.locator('[data-hop="daily-revenue"]');
  const reason = card.locator('.sv-reason');
  const b = (await reason.boundingBox())!;
  const viewport = () => page.locator('.react-flow__viewport').getAttribute('style');
  const before = await viewport();
  await page.mouse.move(b.x + 2, b.y + 4);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width - 2, b.y + b.height - 4, { steps: 8 });
  await page.mouse.up();
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toContain('ExecutorLost');
  // A fold waits out a possible double click, so check after that wait.
  await page.waitForTimeout(FOLD_WAIT);
  await expect(card).toHaveAttribute('data-unfolded', 'true');
  expect(await viewport()).toBe(before);
  // A click on the selection only clears it; the next folds the card as ever.
  await reason.click();
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toBe('');
  await page.waitForTimeout(FOLD_WAIT);
  await expect(card).toHaveAttribute('data-unfolded', 'true');
  await reason.click();
  await expect(card).toHaveAttribute('data-unfolded', 'false');
});

async function selectReason(page: Page) {
  const b = (await page.locator('[data-hop="daily-revenue"] .sv-reason').boundingBox())!;
  await page.mouse.move(b.x + 2, b.y + 4);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width - 2, b.y + b.height - 4, { steps: 8 });
  await page.mouse.up();
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toContain('ExecutorLost');
}

test('a selection in one card leaves the others free to unfold', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await selectReason(page);
  await page.locator('[data-hop="gold-revenue"] .sv-compact .sv-name').click();
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'true');
});

test('a click with no press, as assistive technology sends, works beside a selection', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await selectReason(page);
  await page.locator('[data-hop="gold-revenue"] .sv-compact .sv-name').evaluate((el: HTMLElement) => el.click());
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'true');
});

test('a selection folded away with its card leaves every card free', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await selectReason(page);
  await page.keyboard.press('Escape');
  await settled(page);
  await page.locator('[data-hop="gold-revenue"] .sv-compact .sv-name').click();
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'true');
});

test('a double click selects a word in an unfolded card, which stays open and still', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  const viewport = () => page.locator('.react-flow__viewport').getAttribute('style');
  const before = await viewport();
  await page.locator('[data-hop="daily-revenue"] .sv-reason').dblclick({ position: { x: 30, y: 12 } });
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toContain('ExecutorLost');
  await page.waitForTimeout(FOLD_WAIT);
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'true');
  expect(await viewport()).toBe(before);
});

test('a selection dragged past the end of the text keeps the card open', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  const card = page.locator('[data-hop="daily-revenue"]');
  const b = (await page.locator('[data-hop="daily-revenue"] .sv-reason').boundingBox())!;
  const c = (await card.boundingBox())!;
  await page.mouse.move(b.x + 2, b.y + 4);
  await page.mouse.down();
  await page.mouse.move(c.x + c.width - 4, b.y + b.height - 4, { steps: 8 });
  await page.mouse.up();
  await expect.poll(() => page.evaluate(() => getSelection()?.toString())).toContain('ExecutorLost');
  await page.waitForTimeout(FOLD_WAIT);
  await expect(card).toHaveAttribute('data-unfolded', 'true');
  expect(await page.evaluate(() => getSelection()?.toString())).toContain('ExecutorLost');
});

test('a card folded by Esc during the wait stays folded', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await page.locator('[data-hop="daily-revenue"] .sv-reason').click();
  await page.keyboard.press('Escape');
  await page.waitForTimeout(FOLD_WAIT);
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'false');
  expect(new URL(page.url()).searchParams.get('open')).toBeNull();
});

test('clicks in the text of two cards fold both', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue,gold-revenue`);
  await settled(page, 'daily-revenue,gold-revenue');
  await page.locator('[data-hop="daily-revenue"] .sv-full-name').click();
  await page.locator('[data-hop="gold-revenue"] .sv-full-name').click();
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'false');
  await expect(page.locator('[data-hop="gold-revenue"]')).toHaveAttribute('data-unfolded', 'false');
});

test('a chip at the greatest depth counts, cannot be pressed, and looks it', async ({ page }) => {
  // No demo journey reaches depth 10 with more beyond, so ask for a shorter walk.
  await page.route(/\/api\/v1\/journeys\/daily-revenue-dashboard.*depth=10/, (r) => r.continue({ url: r.request().url().replace('depth=10', 'depth=1') }));
  await page.goto('/journey/daily-revenue-dashboard?direction=upstream&depth=10');
  const chip = page.getByRole('button', { name: /more upstream/ }).first();
  await expect(chip).toBeDisabled();
  expect(await chip.evaluate((el) => getComputedStyle(el).borderStyle)).toBe('dashed');
});

test('on a short window the view follows a focused button inside a tall card', async ({ page }) => {
  await page.setViewportSize({ width: 1100, height: 500 });
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-open', 'daily-revenue');
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  const view = (await canvas.boundingBox())!;
  await page.mouse.move(view.x + 8, view.y + 8);
  await expect.poll(async () => {
    await page.mouse.wheel(0, -400);
    return page.locator('.react-flow__viewport').getAttribute('style');
  }).toContain('scale(1.5)');
  await page.locator('.react-flow__node[data-id="daily-revenue"]').focus();
  const history = page.locator('[data-hop="daily-revenue"]').getByRole('button', { name: 'Full history' });
  let reached = false;
  for (let i = 0; i < 20 && !reached; i++) {
    await page.keyboard.press('Tab');
    reached = await history.evaluate((el) => el === document.activeElement);
  }
  expect(reached, 'Tab reached Full history').toBe(true);
  await expect.poll(async () => {
    const b = (await history.boundingBox())!;
    return b.y >= view.y && b.y + b.height <= view.y + view.height && b.x >= view.x && b.x + b.width <= view.x + view.width;
  }).toBe(true);
});

test('Esc ignores a collapsed box named in the URL when choosing what holds still', async ({ page }) => {
  // A card upstream of the box, so holding the box still would move the card.
  await page.goto(`${INCIDENT}&open=sales-events,team-ingest`);
  await settled(page, 'sales-events');
  const card = page.locator('[data-hop="sales-events"]');
  const b = (await card.boundingBox())!;
  await page.keyboard.press('Escape');
  await settled(page);
  const a = (await card.boundingBox())!;
  expect(a.x).toBeCloseTo(b.x, 0);
  expect(a.y + a.height / 2).toBeCloseTo(b.y + b.height / 2, 0);
});

test('full history returns to the journey as it was', async ({ page }) => {
  await page.goto(`${INCIDENT}&open=daily-revenue`);
  await settled(page, 'daily-revenue');
  await page.locator('[data-hop="daily-revenue"]').getByRole('button', { name: 'Full history' }).click();
  await expect(page.getByRole('heading', { name: 'daily-revenue' })).toBeVisible();
  await expect(page.getByRole('row')).toHaveCount(91);
  // Each run's glyph sits on its word's line. Tailwind's preflight makes
  // every svg a block, which puts the glyph above the word.
  const state = page.getByRole('row').nth(1).getByRole('cell').nth(1);
  const glyph = (await state.locator('[data-glyph]').boundingBox())!;
  const word = (await state.locator('.sv-word').boundingBox())!;
  expect(glyph.x + glyph.width).toBeLessThanOrEqual(word.x);
  expect(glyph.y).toBeLessThan(word.y + word.height);
  expect(glyph.y + glyph.height).toBeGreaterThan(word.y);
  await page.getByRole('link', { name: 'Back to the journey' }).click();
  // The whole address: direction and depth come back with the open card.
  await expect.poll(() => { const u = new URL(page.url()); return u.pathname + u.search; }).toBe(`${INCIDENT}&open=daily-revenue`);
  await expect(page.locator('[data-hop="daily-revenue"]')).toHaveAttribute('data-unfolded', 'true');
});

test('full history returns to the same zoom and place, by the link and by Back', async ({ page }) => {
  await page.goto('/journey/lg-dash-1?depth=10');
  const canvas = page.getByTestId('canvas');
  await expect(canvas).toHaveAttribute('data-layout', 'done');
  const zoom = () => page.locator('.react-flow__viewport').evaluate((el) => new DOMMatrixReadOnly(getComputedStyle(el).transform).a);
  const card = page.locator('[data-hop="lg-batch-5"]');
  const still = () => expect.poll(async () => {
    const a = JSON.stringify(await card.boundingBox());
    await page.waitForTimeout(150);
    return a === JSON.stringify(await card.boundingBox());
  }).toBe(true);
  // Clicking moves the frame by the anchoring rule, which a layout from
  // scratch on return does not repeat.
  await card.locator('.sv-name').click();
  await expect(canvas).toHaveAttribute('data-open', 'lg-batch-5');
  await expect(canvas).toHaveAttribute('data-tween', 'idle');
  await still();
  const fitted = await zoom();
  await page.mouse.move(720, 860);
  await page.mouse.wheel(0, -200);
  await page.mouse.down();
  await page.mouse.move(690, 830, { steps: 4 });
  await page.mouse.up();
  await still();
  const left = { zoom: await zoom(), box: (await card.boundingBox())! };
  expect(left.zoom).not.toBe(fitted);
  const same = async () => {
    await expect(canvas).toHaveAttribute('data-layout', 'done');
    await expect(card).toBeVisible();
    await still();
    expect(await zoom()).toBe(left.zoom);
    const box = (await card.boundingBox())!;
    expect(box.x).toBeCloseTo(left.box.x, 0);
    expect(box.y).toBeCloseTo(left.box.y, 0);
  };
  await card.getByRole('button', { name: 'Full history' }).click();
  await page.getByRole('link', { name: 'Back to the journey' }).click();
  await same();
  await card.getByRole('button', { name: 'Full history' }).click();
  await expect(page.getByRole('link', { name: 'Back to the journey' })).toBeVisible();
  await page.goBack();
  await same();
});

test('search in the rail focuses the box when the list is already open', async ({ page }) => {
  await page.goto('/');
  const box = page.getByRole('searchbox', { name: 'Search journeys' });
  await expect(box).toBeVisible();
  const search = page.getByRole('navigation', { name: 'saravus' }).getByRole('button', { name: 'Search' });
  await search.click();
  await expect(box).toBeFocused();
  await search.click();
  await expect(box).toBeFocused();
});

test('search in the rail opens the list with the box focused', async ({ page }) => {
  await page.goto(INCIDENT);
  await settled(page);
  await page.getByRole('navigation', { name: 'saravus' }).getByRole('button', { name: 'Search' }).click();
  await expect.poll(() => { const u = new URL(page.url()); return u.pathname + u.search; }).toBe('/?search=1');
  await expect(page.getByRole('searchbox', { name: 'Search journeys' })).toBeFocused();
});
