// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { LayoutEngine } from '../graph/layout';
import { MotionProvider } from '../motion/Motion';
import { JourneyView } from './JourneyView';

interface Wire { root: string; hops: { id: string; name: string; kind: string }[] }
interface Changed { after: number; observedAt: string; hops: { name: string }[] }
/** What the server sends: a journey whose live reads were all answered, then
 *  a change for each way that some were not. */
const { own, late, neighbour, mixed } = JSON.parse(readFileSync(join(__dirname, '../../../internal/storesrc/testdata/live-unanswered.json'), 'utf8')) as
  Record<'own' | 'late' | 'neighbour' | 'mixed', { journey: Wire; changes: Record<string, Changed> }>;

let handlers: Map<string, (e: MessageEvent<string>) => void>;
class Source {
  onerror = null;
  constructor() { handlers = new Map(); }
  addEventListener(type: string, h: (e: MessageEvent<string>) => void) { handlers.set(type, h); }
  close() {}
}
const send = (type: 'journey' | 'change', data: object) => act(() => handlers.get(type)!(new MessageEvent(type, { data: JSON.stringify(data) })));

const engine: LayoutEngine = async (nodes) =>
  ({ frame: Object.fromEntries(nodes.map((n, i) => [n.id, { x: i * 300, y: 0, width: n.width, height: n.height }])), routes: {} });

/** Shows the journey, with the card of one hop unfolded. */
async function shown(j: Wire, kind: string, name: string) {
  const { id } = j.hops.find((h) => h.kind === kind && h.name === name)!;
  const { container } = render(
    <MotionProvider>
      <JourneyView id={j.root} search={new URLSearchParams({ direction: 'upstream', depth: '5', open: id })} engine={engine}
        transport={{ fetch: (async () => new Response(JSON.stringify(j))) as typeof fetch, EventSource: Source as unknown as typeof EventSource }} />
    </MotionProvider>,
  );
  while (!container.querySelector('[data-hop]')) await act(() => new Promise<void>((next) => { setTimeout(next); }));
  send('journey', j);
  return () => container.querySelector(`[data-hop="${id}"]`)!.textContent;
}
const freeze = () => fireEvent.click(screen.getByRole('button', { name: 'freeze' }));
const ENDED = 'The freeze has ended: reading a value it showed is now refused.';
const stillFrozen = () => {
  expect(screen.getByText(/^Frozen\./)).toHaveTextContent('Newer data is available.');
  expect(screen.queryByText(/^The freeze has ended/)).toBeNull();
};

describe('a frozen view, when a live read has no answer', () => {
  it.each([
    ['metrics refused', own, 'stream', 'ingest-orders', 'Checkpointed at'],
    ['metrics refused', own, 'topic', 'ingest.orders', 'lag 0'],
    ['catalog refused', own, 'table', 'ingest.orders', '1 row added'],
    ['number refused', own, 'stream', 'ingest-orders', 'restarts0'],
    ['catalog refused', neighbour, 'table', 'b.shared', '1 row added'],
  ])('ends when it was refused: %s', async (name, { journey, changes }, kind, hop, value) => {
    const card = await shown(journey, kind, hop);
    freeze();
    expect(card()).toContain(value);
    const change = changes[name]!;
    // The neighbour's table alone, without the viewer's own.
    send('change', journey === neighbour.journey ? { ...change, hops: change.hops.filter((h) => h.name === hop) } : change);
    expect(screen.getByText(ENDED).closest('[role="status"]')).not.toBeNull();
    expect(screen.queryByText(/^Frozen\./)).toBeNull();
    expect(card()).not.toContain(value);
    expect(card()).toContain('refused the request');
  });

  // The words of the card do not say it.
  it.each([
    ['alerts refused', late, 'stream', 'ingest-orders', 'Late: last checkpoint'],
    ['checkpoints down, alerts refused', own, 'stream', 'ingest-orders', 'Checkpointed at'],
    ['alerts refused', mixed, 'stream', 'flow', 'flow-reason'],
    ['table refused', mixed, 'table', 'a.hourly', '1 row added'],
    ['a lag refused, another down', mixed, 'topic', 'a.topic', 'lag 0'],
  ])('ends when it was refused beside another reason: %s', async (name, { journey, changes }, kind, hop, value) => {
    const card = await shown(journey, kind, hop);
    freeze();
    expect(card()).toContain(value);
    send('change', changes[name]!);
    expect(screen.getByText(ENDED)).toBeInTheDocument();
    expect(card()).not.toContain('refused');
  });

  it('ends for a table of a team that the person has left, while the catalog is down', async () => {
    const card = await shown(mixed.journey, 'table', 'b.fed');
    freeze();
    expect(card()).toContain('1 row added');
    const change = mixed.changes['team left, catalog down']!;
    // That table alone, without those the person still owns.
    send('change', { ...change, hops: change.hops.filter((h) => h.name === 'b.fed') });
    expect(screen.getByText('The freeze has ended: part of what it showed is no longer in the journey.')).toBeInTheDocument();
    expect(card()).not.toContain('1 row added');
  });

  it('goes on when a number that had failed is refused', async () => {
    const card = await shown(own.journey, 'stream', 'ingest-orders');
    send('change', own.changes['number down']!);
    freeze();
    expect(card()).toContain('restartsunavailable');
    send('change', { ...own.changes['number refused']!, after: 1 });
    stillFrozen();
  });

  it.each([
    ['metrics down', 'metrics refused', own],
    ['catalog down', 'catalog refused', own],
    ['catalog down', 'catalog refused', neighbour],
  ])('goes on when what had failed is refused: %s, then %s', async (was, is, { journey, changes }) => {
    await shown(journey, 'table', journey === own.journey ? 'ingest.orders' : 'b.shared');
    send('change', changes[was]!);
    freeze();
    send('change', { ...changes[is]!, after: 1 });
    stillFrozen();
  });

  it.each([
    ['metrics down', own, 'stream', 'ingest-orders', 'Checkpointed at'],
    ['metrics down', own, 'topic', 'ingest.orders', 'lag 0'],
    ['catalog down', own, 'table', 'ingest.orders', '1 row added'],
    ['catalog down', neighbour, 'table', 'b.shared', '1 row added'],
  ])('goes on when it failed: %s', async (name, { journey, changes }, kind, hop, value) => {
    const card = await shown(journey, kind, hop);
    freeze();
    send('change', changes[name]!);
    stillFrozen();
    expect(card()).toContain(value);
  });

  it('ends when it was refused after it failed', async () => {
    await shown(own.journey, 'stream', 'ingest-orders');
    freeze();
    send('change', own.changes['metrics down']!);
    stillFrozen();
    send('change', { ...own.changes['metrics refused']!, after: 1 });
    expect(screen.getByText(ENDED)).toBeInTheDocument();
  });

  it.each([
    ['metrics refused', own], ['catalog refused', own], ['number refused', own], ['checkpoints down, alerts refused', own],
    ['alerts refused', late], ['alerts refused', mixed], ['table refused', mixed], ['a lag refused, another down', mixed],
  ])('goes on when it was refused before the freeze: %s', async (name, { journey, changes }) => {
    await shown(journey, 'stream', journey === mixed.journey ? 'flow' : 'ingest-orders');
    const change = changes[name]!;
    send('change', change);
    freeze();
    send('change', { ...change, after: 1, observedAt: '2026-11-06T00:01:00Z' });
    expect(screen.getByText(/^Frozen\./)).toHaveTextContent('No change has arrived since.');
    // The answers come back, and other values with them.
    send('journey', journey);
    stillFrozen();
  });
});
