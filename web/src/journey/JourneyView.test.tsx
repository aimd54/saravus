// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Transport } from '../api/useJourney';
import type { LayoutEngine } from '../graph/layout';
import { MotionProvider } from '../motion/Motion';
import { navigate, safeReturn, useLocation } from '../router';
import { clock } from '../time';
import { readersOf } from '../test/readers';
import { JourneyView } from './JourneyView';

const body = readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8');

class FakeSource {
  static last: FakeSource;
  onerror: (() => void) | null = null;
  private handlers = new Map<string, ((e: MessageEvent<string>) => void)[]>();
  constructor() { FakeSource.last = this; }
  addEventListener(type: string, h: (e: MessageEvent<string>) => void) {
    this.handlers.set(type, [...(this.handlers.get(type) ?? []), h]);
  }
  emit(type: string, data: string) {
    for (const h of this.handlers.get(type) ?? []) h(new MessageEvent(type, { data }));
  }
  close() {}
}

const transportOf = (text: string): Transport => ({
  fetch: (async () => new Response(text)) as typeof fetch,
  EventSource: FakeSource as unknown as typeof EventSource,
});
const transport = transportOf(body);

// A walk cut at depth 1: gold-revenue offers what lies upstream, and the
// dashboard's at-risk cause is outside the walk.
const cut = transportOf(readFileSync(join(__dirname, '../../../internal/demo/testdata/journey-depth1.json'), 'utf8'));

// The cards in a row. No test here depends on where a card is, and ELK on the
// test's own thread takes over a second on a busy machine.
const engine: LayoutEngine = async (nodes) =>
  ({ frame: Object.fromEntries(nodes.map((n, i) => [n.id, { x: i * 300, y: 0, width: n.width, height: n.height }])), routes: {} });

// Reads the URL as the app does, so a navigation re-renders the view.
function Routed({ over }: { over: Transport }) {
  const url = useLocation();
  return <JourneyView id="daily-revenue-dashboard" search={url.searchParams} engine={engine} transport={over} />;
}

const view = (over: Transport = transport) => render(<MotionProvider><Routed over={over} /></MotionProvider>);
const at = (search: string) => history.replaceState(null, '', `/journey/daily-revenue-dashboard?${search}`);

/** Runs the page's pending work until get finds something, and returns it. It
 *  counts turns of the event loop, not time, so a busy machine only makes it
 *  slower. */
const until = async <T,>(get: () => T | null | undefined | false): Promise<T> => {
  for (;;) {
    const found = get();
    if (found) return found;
    await act(() => new Promise<void>((next) => { setTimeout(next); }));
  }
};
const drawn = (container: HTMLElement) => until(() => container.querySelector('[data-hop]'));

beforeEach(() => history.replaceState(null, '', '/journey/daily-revenue-dashboard?direction=upstream&depth=5'));

it('shows the journey and drives the URL', async () => {
  const { container } = view();
  await drawn(container);
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  expect(screen.getByText('Daily revenue', { selector: 'b' })).toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: 'Both' }));
  expect(location.search).toContain('direction=both');
  await userEvent.click(screen.getByRole('button', { name: 'less depth' }));
  expect(location.search).toContain('depth=4');
});

it('unfolds into the URL and folds on Esc', async () => {
  const { container } = view();
  await drawn(container);
  fireEvent.click(container.querySelector('[data-hop="daily-revenue"] .sv-name')!);
  expect(new URL(location.href).searchParams.get('open')).toBe('daily-revenue');
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(new URL(location.href).searchParams.get('open')).toBeNull();
});

it('keeps the journey on screen while reconnecting', async () => {
  const { container } = view();
  await drawn(container);
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  act(() => FakeSource.last.onerror?.());
  expect(screen.getByText(/Connection lost\. Showing the journey as observed at/)).toBeInTheDocument();
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
});

it('a chip widens the walk by one', async () => {
  at('direction=upstream&depth=1');
  const { container } = view(cut);
  await drawn(container);
  // fireEvent: the pane's d3 handlers read a window jsdom's mousedown lacks.
  fireEvent.click(screen.getByRole('button', { name: /more upstream/ }));
  expect(new URL(location.href).searchParams.get('depth')).toBe('2');
});

it('a chip at the greatest depth counts and offers nothing', async () => {
  at('direction=upstream&depth=10');
  const { container } = view(cut);
  await drawn(container);
  expect(screen.getByRole('button', { name: /more upstream/ })).toBeDisabled();
});

const riskTab = async (container: HTMLElement, hop: string) => {
  await drawn(container);
  return container.querySelector<HTMLElement>(`[data-hop="${hop}"] .sv-risk-tab`)!;
};

it('an at-risk tab widens an upstream walk to look for its cause', async () => {
  at('direction=upstream&depth=1');
  const { container } = view(cut);
  fireEvent.click(await riskTab(container, 'gold-revenue'));
  expect(location.pathname).toBe('/journey/daily-revenue-dashboard');
  expect(new URL(location.href).searchParams.get('depth')).toBe('2');
});

it.each(['direction=downstream&depth=3', 'direction=both&depth=3', 'direction=upstream&depth=10'])(
  'an at-risk tab that no wider walk can help opens its own upstream journey, from %s', async (search) => {
    at(search);
    const { container } = view(cut);
    fireEvent.click(await riskTab(container, 'gold-revenue'));
    expect(location.pathname).toBe('/journey/gold-revenue');
    const q = new URL(location.href).searchParams;
    expect(q.get('direction')).toBe('upstream');
    expect(q.get('depth')).toBe('10');
  });

it('replaces the history entry on a change, and remembers the journey for the rail', async () => {
  sessionStorage.removeItem('saravus.lastJourney');
  const { container } = view();
  await drawn(container);
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  expect(sessionStorage.getItem('saravus.lastJourney')).toBe(location.pathname + location.search);
  const entries = history.length;
  await userEvent.click(screen.getByRole('button', { name: 'Both' }));
  expect(location.search).toContain('direction=both');
  expect(history.length).toBe(entries);
  await until(() => sessionStorage.getItem('saravus.lastJourney')?.includes('direction=both'));
});

it('keeps the journey on screen while the store cannot be reached', async () => {
  let n = 0;
  const t: Transport = {
    fetch: (async () => (n++ === 0 ? new Response(body) : new Response('{"error":"the store cannot be reached"}', { status: 503 }))) as typeof fetch,
    EventSource: FakeSource as unknown as typeof EventSource,
  };
  const { container } = view(t);
  await drawn(container);
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  // The stream's failed event, as the server sends when the store goes.
  act(() => FakeSource.last.emit('failed', '{"error":"the store cannot be reached","status":503}'));
  expect(await until(() => screen.queryByText(/The store cannot be reached\. Showing the journey as observed at/))).toBeInTheDocument();
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
});

it('says the store cannot be reached when there is no journey yet', async () => {
  const t: Transport = {
    fetch: (async () => new Response('{"error":"the store cannot be reached"}', { status: 503 })) as typeof fetch,
    EventSource: FakeSource as unknown as typeof EventSource,
  };
  view(t);
  expect(await until(() => screen.queryByText('The store cannot be reached; trying again.'))).toBeInTheDocument();
});

it('says when it is the identity provider that cannot be reached', async () => {
  const t: Transport = {
    fetch: (async () => new Response('{"error":"the identity provider cannot be reached"}', { status: 503 })) as typeof fetch,
    EventSource: FakeSource as unknown as typeof EventSource,
  };
  view(t);
  expect(await until(() => screen.queryByText('The identity provider cannot be reached; trying again.'))).toBeInTheDocument();
});

it('offers to log in again when the session ends, to come back to the cards as they are', async () => {
  at('direction=upstream&depth=5&open=daily-revenue');
  let n = 0;
  const { container } = view({
    fetch: (async () => (n++ === 0 ? new Response(body) : new Response('{"error":"log in first"}', { status: 401 }))) as typeof fetch,
    EventSource: FakeSource as unknown as typeof EventSource,
  });
  await drawn(container);
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  act(() => FakeSource.last.emit('failed', '{"error":"log in first","status":401}'));
  const link = await until(() => screen.queryByRole('link', { name: 'Log in again' }));
  expect(link.closest('.sv-banner')).toHaveTextContent(/^Your session has ended\. Showing the journey as observed at .+\. Log in again$/);
  expect(screen.queryByText(/Connection lost/)).toBeNull();
  expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  const back = () => new URL(link.getAttribute('href')!, location.origin).searchParams.get('return');
  expect(back()).toBe('/journey/daily-revenue-dashboard?direction=upstream&depth=5&open=daily-revenue');
  // Folded after the end: the way back follows the page.
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(back()).toBe('/journey/daily-revenue-dashboard?direction=upstream&depth=5');
});

// The demo's journey across other teams, with its box closed and opened, by
// what the address asks for.
const crossing = readFileSync(join(__dirname, '../../../internal/demo/testdata/journey-crossing.json'), 'utf8');
const opened = readFileSync(join(__dirname, '../../../internal/demo/testdata/journey-through.json'), 'utf8');
const across: Transport = {
  ...transport,
  fetch: (async (url: string) => new Response(url.includes('through=upstream%3Ateam-finance') ? opened : crossing)) as typeof fetch,
};
const boxButton = () => screen.getByRole('button', { name: "the next hops through team-finance's part" });

it('opens a box and closes it, and leaves the focus on its button', async () => {
  const { container } = view(across);
  await drawn(container);
  const button = boxButton();
  expect(button).toHaveAttribute('aria-expanded', 'false');
  button.focus();
  await userEvent.keyboard('{Enter}');
  expect(new URL(location.href).searchParams.getAll('through')).toEqual(['upstream:team-finance']);
  await drawn(container);
  expect(container.querySelector('[data-hop="logistics-parcel-scans"]')).not.toBeNull();
  expect(boxButton()).toHaveAttribute('aria-expanded', 'true');
  expect(boxButton()).toHaveFocus();
  expect(screen.queryByText(/hop you may see/)).toBeNull();
  await userEvent.keyboard(' ');
  expect(new URL(location.href).searchParams.getAll('through')).toEqual([]);
  await drawn(container);
  expect(container.querySelector('[data-hop="logistics-parcel-scans"]')).toBeNull();
  expect(boxButton()).toHaveFocus();
  // Another change of the journey takes the focus nowhere.
  await userEvent.click(screen.getByRole('button', { name: 'less depth' }));
  await drawn(container);
  expect(boxButton()).not.toHaveFocus();
});

it('says that an opened box shows nothing', async () => {
  at('direction=upstream&depth=5&through=upstream:unowned&through=upstream:nobody');
  const { container } = view(across);
  await drawn(container);
  expect(screen.getByText('No other hop you may see was found through a part no team owns.')).toHaveClass('sv-banner');
  expect(screen.getAllByText(/hop you may see/)).toHaveLength(1);
});

it('an at-risk tab past a box opens its own journey, since no depth goes on from there', async () => {
  const j = JSON.parse(opened) as { hops: { id: string; atRisk?: object }[] };
  j.hops.find((h) => h.id === 'logistics-parcel-scans')!.atRisk = { cause: '' };
  at('direction=upstream&depth=5&through=upstream:team-finance');
  const { container } = view(transportOf(JSON.stringify(j)));
  fireEvent.click(await riskTab(container, 'logistics-parcel-scans'));
  expect(location.pathname).toBe('/journey/logistics-parcel-scans');
  expect(new URL(location.href).searchParams.getAll('through')).toEqual([]);
});

describe('the link of a hop that an opened box shows', () => {
  const own = '/journey/logistics-parcel-scans?direction=upstream&depth=5';
  const link = () => screen.getByRole('link', { name: 'journey of logistics.parcel_scans' });
  const links = () => screen.queryAllByRole('link', { name: /^journey of/ });
  beforeEach(() => at('direction=upstream&depth=5&through=upstream:team-finance'));

  it('is on that hop alone, and gone once the box is closed', async () => {
    const { container } = view(across);
    await drawn(container);
    expect(links()).toEqual([link()]);
    expect(link().closest('[data-hop]')).toHaveAttribute('data-hop', 'logistics-parcel-scans');
    fireEvent.click(boxButton());
    await drawn(container);
    expect(container.querySelectorAll('[data-hop]')).toHaveLength(6);
    expect(links()).toEqual([]);
  });

  it.each(['upstream', 'both', 'downstream'])('keeps the direction %s and the depth, with no box or card open', async (direction) => {
    at(`direction=${direction}&depth=7&through=upstream:team-finance&open=delivery-report`);
    const { container } = view(across);
    await drawn(container);
    expect(link()).toHaveAttribute('href', `/journey/logistics-parcel-scans?direction=${direction}&depth=7`);
  });

  it('opens with Enter, on a history entry of its own', async () => {
    const { container } = view(across);
    await drawn(container);
    const entries = history.length;
    link().focus();
    await userEvent.keyboard('{Enter}');
    expect(location.pathname + location.search).toBe(own);
    expect(history.length).toBe(entries + 1);
  });

  it('moves to the links of the unfolded card', async () => {
    at('direction=upstream&depth=5&through=upstream:team-finance&open=logistics-parcel-scans');
    const { container } = view(across);
    await drawn(container);
    expect(links()).toEqual([link()]);
    expect(link().closest('.sv-links')).not.toBeNull();
    expect(link()).toHaveAttribute('href', own);
    fireEvent.click(link());
    expect(location.pathname + location.search).toBe(own);
  });

  it('opens from a frozen view', async () => {
    const { container } = view(across);
    await drawn(container);
    freeze();
    fireEvent.click(link());
    expect(location.pathname + location.search).toBe(own);
  });
});

// The same journey observed a minute later, with one job recovered and a
// count changed.
const later = () => {
  const j = JSON.parse(body) as { observedAt: string; hops: { id: string; state?: string; atRisk?: object; figure?: object; beyond?: object }[] };
  j.observedAt = new Date(Date.parse(j.observedAt) + 60_000).toISOString();
  const job = j.hops.find((h) => h.id === 'daily-revenue')!;
  job.state = 'ok';
  job.beyond = { upstream: 4, downstream: 0 };
  for (const h of j.hops) delete h.atRisk;
  return JSON.stringify(j);
};
const observed = (text: string) => clock(new Date((JSON.parse(text) as { observedAt: string }).observedAt));
const markup = (c: HTMLElement) => [c.querySelector('.react-flow__nodes')!.innerHTML, c.querySelector('.sv-toolbar')!.innerHTML];
const freeze = () => fireEvent.click(screen.getByRole('button', { name: 'freeze' }));
const resume = () => fireEvent.click(screen.getByRole('button', { name: 'resume' }));
const nine = async (c: HTMLElement) => {
  await drawn(c);
  expect(c.querySelectorAll('[data-hop]')).toHaveLength(9);
};

describe('a frozen view', () => {
  beforeEach(() => at('direction=upstream&depth=5&open=gold-revenue'));

  it('says so with its observation time, and draws no update until resumed', async () => {
    const { container } = view();
    await nine(container);
    act(() => FakeSource.last.emit('journey', body));
    freeze();
    const said = screen.getByText(`Frozen. Showing the journey as observed at ${observed(body)}. No change has arrived since.`);
    expect(said.closest('[role="status"]')).not.toBeNull();
    expect(container.querySelector('.sv-live')).toHaveTextContent(`frozen · observed ${observed(body)}`);
    const before = markup(container);
    const beat = container.querySelector('.sv-beat');
    act(() => FakeSource.last.emit('journey', later()));
    // Past a tick of the live indicator's clock.
    await act(() => new Promise((r) => setTimeout(r, 1200)));
    expect(markup(container)).toEqual(before);
    expect(container.querySelector('.sv-beat')).toBe(beat);
    expect(said).toHaveTextContent(`Frozen. Showing the journey as observed at ${observed(body)}. Newer data is available.`);

    resume();
    expect(container.querySelector('[data-hop="daily-revenue"]')).toHaveClass('sv-st-ok');
    expect(container.querySelector('.sv-risk-tab')).toBeNull();
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    expect(screen.getByText('Resumed. The view is current again.').closest('[role="status"]')).not.toBeNull();
    expect(container.querySelector('.sv-live')).toHaveTextContent('live');
    // Its words go by themselves; the test's own limit is the only one.
    while (screen.queryByText(/^Resumed\./)) await act(() => new Promise<void>((next) => { setTimeout(next, 50); }));
  }, 20_000);

  it('announces from a region that is there before the freeze', async () => {
    const { container } = view();
    await nine(container);
    const region = container.querySelector('.sv-banners > [role="status"]');
    expect(region).toBeEmptyDOMElement();
    freeze();
    expect(region).toHaveTextContent(/^Frozen\./);
  });

  it('keeps the warning of a dropped stream, and claims nothing current on resuming', async () => {
    const { container } = view();
    await nine(container);
    act(() => FakeSource.last.emit('journey', body));
    freeze();
    act(() => FakeSource.last.emit('journey', later()));
    act(() => FakeSource.last.onerror?.());
    expect(screen.getByText(`Connection lost. Showing the journey as observed at ${observed(body)}; reconnecting.`)).toBeInTheDocument();
    expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
    expect(container.querySelector('.sv-live')).toHaveTextContent(`reconnecting · observed ${observed(body)}`);
    resume();
    expect(screen.getByText(`Connection lost. Showing the journey as observed at ${observed(later())}; reconnecting.`)).toBeInTheDocument();
    expect(screen.queryByText(/current again/)).toBeNull();
  });

  it('keeps the way to log in when the session ends', async () => {
    let n = 0;
    const { container } = view({
      fetch: (async () => (n++ === 0 ? new Response(body) : new Response('{"error":"log in first"}', { status: 401 }))) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource,
    });
    await nine(container);
    freeze();
    act(() => FakeSource.last.emit('failed', '{"error":"log in first","status":401}'));
    expect(await until(() => screen.queryByRole('link', { name: 'Log in again' }))).toBeInTheDocument();
    expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
  });

  /** A server that answers the first request, then as given. */
  const thenAnswers = (next: () => Promise<Response>): Transport => {
    let n = 0;
    return { fetch: (() => (n++ === 0 ? Promise.resolve(new Response(body)) : next())) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource };
  };

  it.each([
    ['gone', 404, /^No hop is named “daily-revenue-dashboard”/],
    ['refused', 403, /^The journey could not be loaded: the server answered 403/],
  ])('ends when the journey is %s, and draws none of it', async (_, status, words) => {
    const { container } = view(thenAnswers(async () => new Response('{"error":"no"}', { status })));
    await nine(container);
    freeze();
    act(() => FakeSource.last.emit('failed', JSON.stringify({ error: 'no', status })));
    expect(await until(() => screen.queryByText('The freeze has ended: the journey could not be read again.'))).toBeInTheDocument();
    expect(screen.getByText(words)).toBeInTheDocument();
    expect(container.querySelector('[data-hop]')).toBeNull();
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
  });

  it('goes on when a request gets no answer', async () => {
    const { container } = view(thenAnswers(() => Promise.reject(new TypeError('no answer'))));
    await nine(container);
    freeze();
    act(() => FakeSource.last.emit('failed', '{"error":"the source failed","status":500}'));
    expect(await until(() => screen.queryByText('The journey could not be loaded: no answer'))).toBeInTheDocument();
    expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
    expect(container.querySelectorAll('[data-hop]')).toHaveLength(9);
  });

  it('ends when a hop on screen is missing from the latest journey, and says so until the next freeze', async () => {
    const { container } = view();
    await nine(container);
    freeze();
    const less = JSON.parse(body) as { hops: { id: string }[]; edges: { from: string; to: string }[] };
    less.hops = less.hops.filter((h) => h.id !== 'silver-customers');
    less.edges = less.edges.filter((e) => e.from !== 'silver-customers' && e.to !== 'silver-customers');
    act(() => FakeSource.last.emit('journey', JSON.stringify(less)));
    expect(container.querySelector('[data-hop="silver-customers"]')).toBeNull();
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    const why = screen.getByText('The freeze has ended: a hop it showed is no longer in the journey.');
    expect(why.closest('[role="status"]')).not.toBeNull();
    // It does not come back with the hop.
    act(() => FakeSource.last.emit('journey', body));
    await nine(container);
    expect(why).toBeInTheDocument();
    freeze();
    expect(screen.queryByText(/^The freeze has ended/)).toBeNull();
    expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
  });

  it('goes on saying that newer data is available when the data is again as it was', async () => {
    const { container } = view();
    await nine(container);
    freeze();
    // An observation time alone is no change.
    const same = JSON.parse(body) as { observedAt: string };
    same.observedAt = '2026-10-16T02:45:00Z';
    act(() => FakeSource.last.emit('journey', JSON.stringify(same)));
    expect(screen.getByText(/^Frozen\./)).toHaveTextContent('No change has arrived since.');
    act(() => FakeSource.last.emit('journey', later()));
    act(() => FakeSource.last.emit('journey', later().replace(/"beyond":\{[^}]*\}/, '"beyond":{"upstream":5,"downstream":0}')));
    act(() => FakeSource.last.emit('journey', body));
    expect(screen.getByText(/^Frozen\./)).toHaveTextContent('Newer data is available.');
  });

  it.each(['Both', 'less depth'])('ends with a change of the walk (%s), and does not come back with it', async (name) => {
    const { container } = view();
    await nine(container);
    freeze();
    const was = location.search;
    fireEvent.click(screen.getByRole('button', { name }));
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    expect(screen.queryByRole('button', { name: 'resume' })).toBeNull();
    act(() => navigate(`/journey/daily-revenue-dashboard${was}`));
    await nine(container);
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    expect(screen.getByRole('button', { name: 'freeze' })).toBeEnabled();
  });

  it('ends when a box is opened, and the focus stays on its button', async () => {
    at('direction=upstream&depth=5');
    const { container } = view(across);
    await drawn(container);
    freeze();
    expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
    boxButton().focus();
    await userEvent.keyboard('{Enter}');
    await drawn(container);
    expect(container.querySelector('[data-hop="logistics-parcel-scans"]')).not.toBeNull();
    expect(boxButton()).toHaveAttribute('aria-expanded', 'true');
    expect(boxButton()).toHaveFocus();
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    expect(screen.getByRole('button', { name: 'freeze' })).toBeEnabled();
  });

  it('keeps saying that an opened box shows nothing, and ends when the box is closed', async () => {
    at('direction=upstream&depth=5&through=upstream:unowned');
    const { container } = view(across);
    await drawn(container);
    freeze();
    expect([...container.querySelectorAll('.sv-banner')].map((b) => b.textContent)).toEqual([
      `Frozen. Showing the journey as observed at ${observed(crossing)}. No change has arrived since.`,
      'No other hop you may see was found through a part no team owns.',
    ]);
    fireEvent.click(screen.getByRole('button', { name: 'the next hops through a part no team owns' }));
    await drawn(container);
    expect(new URL(location.href).searchParams.getAll('through')).toEqual([]);
    expect(container.querySelector('.sv-banner')).toBeNull();
    expect(screen.getByRole('button', { name: 'freeze' })).toBeEnabled();
  });

  it('is not offered before there is a journey', () => {
    view();
    expect(screen.getByRole('button', { name: 'freeze' })).toBeDisabled();
  });
});

it('keeps the link of a hop past a box while its data is old, and the next journey says so of its own', async () => {
  at('direction=upstream&depth=5&through=upstream:team-finance');
  const { container } = view(across);
  await drawn(container);
  const seen = Date.parse((JSON.parse(opened) as { observedAt: string }).observedAt);
  const old = () => screen.queryByText(/^This may be out of date/);
  const alive = () => act(() => FakeSource.last.emit('alive', JSON.stringify({ at: new Date(seen + 301_000).toISOString(), everySeconds: 10 })));
  alive();
  expect(old()).toBeInTheDocument();
  const before = FakeSource.last;
  fireEvent.click(screen.getByRole('link', { name: 'journey of logistics.parcel_scans' }));
  expect(location.pathname).toBe('/journey/logistics-parcel-scans');
  await until(() => FakeSource.last !== before);
  await drawn(container);
  expect(old()).toBeNull();
  alive();
  expect(old()).toBeInTheDocument();
});

it('says that its data is old, frozen or not, until a level journey comes', async () => {
  const { container } = view();
  await drawn(container);
  const sent = JSON.parse(body) as { observedAt: string };
  const seen = Date.parse(sent.observedAt);
  const words = `This may be out of date: what was recorded after ${clock(new Date(seen))} may be missing.`;
  const alive = (s: number) => act(() => FakeSource.last.emit('alive', JSON.stringify({ at: new Date(seen + s * 1000).toISOString(), everySeconds: 10 })));
  const journey = (s: number) => act(() => FakeSource.last.emit('journey', JSON.stringify({ ...sent, observedAt: new Date(seen + s * 1000).toISOString() })));
  journey(0);
  alive(300);
  expect(screen.queryByText(words)).toBeNull();
  alive(301);
  expect(screen.getByText(words).closest('[role="status"]')).not.toBeNull();
  // The same journey again, at a refresh.
  journey(0);
  expect(screen.getByText(words)).toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: /freeze/i }));
  expect(screen.getByText(words)).toBeInTheDocument();
  expect(screen.getByText(/^Frozen\./)).toBeInTheDocument();
  journey(302);
  expect(screen.queryByText(words)).toBeNull();
});

describe('a group of hops', () => {
  // With reduced motion, a layout is on screen at once.
  beforeAll(() => { vi.stubGlobal('matchMedia', (query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} })); });
  afterAll(() => { vi.unstubAllGlobals(); });
  const wire = (n: number) => JSON.stringify(readersOf(n));
  const members = () => document.querySelectorAll('[data-member]');
  const group = () => new URLSearchParams(location.search).getAll('group');
  // By its label: a query by role reads the style of every card at each turn.
  const shown = (label: string) => until(() => screen.queryByLabelText(label, { selector: 'button' }));
  const unfolded = (hop: string) => until(() => document.querySelector(`.react-flow__node[data-id="${hop}"] [data-unfolded="true"]`));
  const show = async () => {
    fireEvent.click(await shown('show the 13 jobs'));
    await until(() => members().length === 13);
  };

  it('is opened by the address, which a press and Esc write in place of the entry', async () => {
    const entries = history.length;
    const { unmount } = view(transportOf(wire(13)));
    await show();
    expect(group()).toEqual([expect.stringMatching(/^[0-9a-f]{8}$/)]);
    unmount();
    // Loaded again from the same address.
    view(transportOf(wire(13)));
    await until(() => members().length === 13);
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(group()).toEqual([]);
    await until(() => members().length === 0);
    expect(history.length).toBe(entries);
  });

  it('is open again on the return from full history', async () => {
    view(transportOf(wire(13)));
    await show();
    const from = location.search;
    fireEvent.click(members()[0]!.querySelector('.sv-name')!);
    await unfolded('job-00');
    fireEvent.click(screen.getByRole('button', { name: 'Full history' }));
    const back = safeReturn(new URLSearchParams(location.search).get('from'), 'x');
    expect(back).toContain(from.slice(from.indexOf('group=')));
    expect(back).toContain('open=job-00');
  });

  it('that the address names wrongly is ignored', async () => {
    at('direction=both&group=ffffffff&group=%20');
    view(transportOf(wire(13)));
    expect(await shown('show the 13 jobs')).toBeInTheDocument();
    expect(members()).toHaveLength(0);
  });

  it('has a card of its own for a member that open names', async () => {
    at('direction=both&open=job-07');
    view(transportOf(wire(13)));
    await unfolded('job-07');
    expect(screen.getByRole('button', { name: 'show the 13 jobs' })).toBeInTheDocument();
  });

  it('opens, turns and closes on a frozen journey, which stays frozen', async () => {
    view(transportOf(wire(13)));
    await shown('show the 13 jobs');
    freeze();
    await show();
    fireEvent.click(screen.getByRole('button', { name: 'next' }));
    fireEvent.click(screen.getByRole('button', { name: 'close' }));
    await shown('show the 13 jobs');
    expect(screen.getByRole('button', { name: 'resume' })).toBeInTheDocument();
  });

  it('that loses a member ends the freeze, closed as it is, and one that gains one does not', async () => {
    view(transportOf(wire(14)));
    await shown('show the 14 jobs');
    freeze();
    act(() => FakeSource.last.emit('journey', wire(15)));
    expect(screen.getByText(/Newer data is available/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'show the 14 jobs' })).toBeInTheDocument();
    act(() => FakeSource.last.emit('journey', wire(13)));
    expect(screen.getByText('The freeze has ended: a hop it showed is no longer in the journey.')).toBeInTheDocument();
    expect(await shown('show the 13 jobs')).toBeInTheDocument();
  });
});
