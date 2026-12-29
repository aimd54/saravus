// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { ReactFlowProvider } from '@xyflow/react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import ELK from 'elkjs/lib/elk.bundled.js';
import { describe, expect, it, vi } from 'vitest';
import { decodeJourney } from '../api/decode';
import type { Hop, Journey } from '../api/types';
import { Canvas } from './Canvas';
import { CARD, UNFOLDED } from './geometry';
import { BOX_GOES_ON, BOX_HELP, CARD_HELP } from './label';
import { elkEngine, type LayoutEngine } from './layout';
import { recallView, rememberView } from './viewMemory';

const TESTDATA = join(__dirname, '../../../internal/demo/testdata');

// Each journey the demo serves, through the decoder the interface uses, so
// a decoder rule that refuses valid data fails here as well as in the
// contract test.
const golden = (name: string): Journey => decodeJourney(JSON.parse(readFileSync(join(TESTDATA, `${name}.json`), 'utf8')));
const GOLDENS = ['journey', 'journey-both', 'journey-depth1', 'journey-downstream', 'journey-crossing', 'journey-through', 'journey-large', 'journey-release'];

const journey = golden('journey');
const elk = elkEngine(new ELK());

interface Props { j?: Journey; open?: string[]; toggled?: string; onToggle?: () => void; engine?: LayoutEngine }
const canvas = (p: Props) => (
  <ReactFlowProvider>
    <Canvas journey={p.j ?? journey} open={p.open ?? []} toggled={p.toggled} engine={p.engine ?? elk}
      onToggle={p.onToggle ?? vi.fn()} onExpand={vi.fn()} onHistory={vi.fn()} />
  </ReactFlowProvider>
);
const draw = (p: Props = {}) => render(canvas(p));

// jsdom runs ELK and the tween in real time, which on a busy machine
// outlasts waitFor's default second.
const SLOW = { timeout: 8000 };

// Laid out, the tween over, and React Flow drawing the final frame of the
// nodes named: it takes its nodes into its store in an effect, so they can
// trail the layout by a render. data-open names the cards that frame shows
// unfolded, and a card opening or folding has its full width only there.
const settled = (...ids: string[]) =>
  waitFor(() => {
    const c = screen.getByTestId('canvas');
    expect(c).toHaveAttribute('data-layout', 'done');
    expect(c).toHaveAttribute('data-tween', 'idle');
    const open = c.getAttribute('data-open')!.split(',');
    for (const id of ids) {
      const card = c.querySelector(`.react-flow__node[data-id="${id}"] [data-hop]`);
      expect(card, `node ${id}`).not.toBeNull();
      expect(card, `node ${id}`).toHaveStyle({ width: `${(open.includes(id) ? UNFOLDED : CARD).width}px` });
    }
  }, SLOW);

// A card's left middle point in the flow's coordinates, read from the node
// React Flow placed and the card's own size.
function leftMiddle(container: HTMLElement, id: string) {
  const node = container.querySelector<HTMLElement>(`.react-flow__node[data-id="${id}"]`);
  expect(node, `node ${id}`).not.toBeNull();
  const m = node!.style.transform.match(/translate\((-?[0-9.]+)px, ?(-?[0-9.]+)px\)/);
  expect(m, `${id}'s transform`).not.toBeNull();
  const height = parseFloat(node!.querySelector<HTMLElement>('[data-hop]')!.style.height);
  return { x: Number(m![1]), y: Number(m![2]) + height / 2, height };
}

const entry = (container: HTMLElement, id: string) =>
  container.querySelector<HTMLElement>(`.react-flow__node[data-id="${id}"] .react-flow__handle.target`)!;

describe('where an edge enters a job', () => {
  it('in the notch of a compact job', async () => {
    const { container } = draw();
    await settled('daily-revenue');
    expect(entry(container, 'daily-revenue').style.left).toBe('5px');
  });
  it('on the straight side of an unfolded job', async () => {
    const { container } = draw({ open: ['daily-revenue'] });
    await settled('daily-revenue');
    expect(entry(container, 'daily-revenue').style.left).toBe('0px');
  });
});

describe('the view kept for a return from full history', () => {
  it('is used once: the canvas drops it on opening', async () => {
    rememberView('/journey/x', { view: { x: 1, y: 2, zoom: 1 }, root: { x: 0, y: 0 } });
    render(
      <ReactFlowProvider>
        <Canvas journey={journey} open={[]} engine={elk} onToggle={vi.fn()} onExpand={vi.fn()} onHistory={vi.fn()} viewKey="/journey/x" />
      </ReactFlowProvider>,
    );
    await settled('daily-revenue');
    expect(recallView('/journey/x')).toBeUndefined();
  });
});

// The failed job's inputs share a layer, sales-events-raw above
// ingest-orders. A live update adds a source to the job, which ELK's model
// order puts between the two, so the update changes their offset and only
// the right anchor keeps the right card still.
const A = 'ingest-orders';
const B = 'sales-events-raw';
const withNewSource = (j: Journey): Journey => {
  const extra: Hop = { id: 'refunds', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'silver.refunds',
    team: 'team-sales', state: 'ok', evidence: [] };
  const at = j.hops.findIndex((h) => h.id === B) + 1;
  return {
    ...j, hops: [...j.hops.slice(0, at), extra, ...j.hops.slice(at)],
    edges: [...j.edges, { id: 'refunds>daily-revenue', from: 'refunds', to: 'daily-revenue', flow: 'idle' }],
  };
};

describe('Canvas', { timeout: 30_000 }, () => {
  it.each(GOLDENS)('draws every hop of %s once laid out', async (name) => {
    const j = golden(name);
    const { container } = draw({ j });
    await settled();
    await waitFor(() => expect(container.querySelectorAll('[data-hop]')).toHaveLength(j.hops.length), SLOW);
    const drawn = [...container.querySelectorAll('[data-hop]')].map((el) => el.getAttribute('data-hop')).sort();
    expect(drawn).toEqual(j.hops.map((h) => h.id).sort());
  });

  it('shows where two long names differ when both would shorten alike', async () => {
    const long = ['daily_revenue.append_data.lake_gold_revenue', 'daily_revenue.create_table.gold_revenue'];
    const jobs = journey.hops.filter((h) => h.role === 'job').slice(0, 2).map((h) => h.id);
    draw({ j: { ...journey, hops: journey.hops.map((h) => (jobs.includes(h.id) ? { ...h, name: long[jobs.indexOf(h.id)]! } : h)) } });
    await settled(...jobs);
    const shown = jobs.map((id) => screen.getByTestId('canvas').querySelector(`[data-hop="${id}"] .sv-compact .sv-name`)!.textContent);
    expect(shown[0]).toMatch(/^…append/);
    expect(shown[1]).toMatch(/^…create/);
  });

  it('names what the keyboard stops on, and says a box does not unfold', async () => {
    const { container } = draw({ j: golden('journey-crossing') });
    await settled('team-finance', 'unowned', 'delivery-report');
    const stop = (id: string) => container.querySelector<HTMLElement>(`.react-flow__node[data-id="${id}"]`)!;
    expect(stop('team-finance')).toHaveAccessibleName("team-finance, another team's part");
    expect(stop('team-finance')).toHaveAccessibleDescription(BOX_GOES_ON);
    expect(stop('unowned')).toHaveAccessibleDescription(BOX_HELP);
    expect(stop('delivery-report')).toHaveAccessibleName('spark · airflow delivery-report, ok');
    expect(stop('delivery-report')).toHaveAccessibleDescription(CARD_HELP);
    // One name for each card: none inside it says it again.
    expect(stop('team-finance').querySelector('[role="group"]')).toBeNull();
    const order = [...container.querySelectorAll('.react-flow__node')].map((n) => n.getAttribute('data-id'));
    expect(order.indexOf('team-finance')).toBe(order.indexOf('gold-delivery-costs') - 1);
  });

  it('keeps a collapsed box at its size when the URL names it as open', async () => {
    const { container } = draw({ open: ['team-ingest'] });
    await settled();
    await waitFor(() => expect(container.querySelector('[data-hop="team-ingest"]')).not.toBeNull(), SLOW);
    expect(screen.getByTestId('canvas')).toHaveAttribute('data-open', '');
    expect(container.querySelector('[data-hop="team-ingest"]')).toHaveStyle({ width: `${CARD.width}px`, height: `${CARD.height}px` });
    expect(container.querySelector('[data-hop="team-ingest"]')).not.toHaveClass('sv-unfolded');
  });

  it('says so when the layout fails, in place of a blank canvas', async () => {
    const engine: LayoutEngine = () => Promise.reject(new Error('the worker did not start'));
    draw({ engine });
    const alert = await screen.findByRole('alert', {}, SLOW);
    expect(alert).toHaveTextContent('The journey could not be laid out: the worker did not start');
    // Over the canvas, so that a later failure moves no card.
    expect(alert.closest('.sv-banners')).not.toBeNull();
    expect(screen.getByTestId('canvas')).toHaveAttribute('data-layout', 'done');
  });

  it('stacks its own message with the ones it is given, so none hides another', async () => {
    const engine: LayoutEngine = () => Promise.reject(new Error('no answer'));
    render(
      <ReactFlowProvider>
        <Canvas journey={journey} open={[]} engine={engine} onToggle={vi.fn()} onHistory={vi.fn()}
          banners={<p role="status">Connection lost.</p>} />
      </ReactFlowProvider>,
    );
    const alert = await screen.findByRole('alert', {}, SLOW);
    expect(screen.getByRole('status').parentElement).toBe(alert.parentElement);
  });

  it('draws every hop once laid out, and toggles cards', async () => {
    const onToggle = vi.fn();
    const { container } = draw({ onToggle });
    await waitFor(() => expect(screen.getByTestId('canvas')).toHaveAttribute('data-layout', 'done'), SLOW);
    await waitFor(() => expect(container.querySelectorAll('[data-hop]')).toHaveLength(9), SLOW);
    fireEvent.click(container.querySelector('[data-hop="daily-revenue"] .sv-name')!);
    expect(onToggle).toHaveBeenCalledWith('daily-revenue');
    fireEvent.click(container.querySelector('[data-hop="team-ingest"] .sv-name')!);
    expect(onToggle).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(container.querySelector('[data-hop="gold-revenue"]')!, { key: 'Enter' });
    expect(onToggle).toHaveBeenLastCalledWith('gold-revenue');
  });

  it('ignores clicks on links inside an unfolded card', async () => {
    const onToggle = vi.fn();
    const { container } = draw({ onToggle, open: ['daily-revenue'] });
    await waitFor(() => expect(container.querySelector('[data-hop="daily-revenue"] .sv-links a')).not.toBeNull(), SLOW);
    fireEvent.click(container.querySelector('[data-hop="daily-revenue"] .sv-links a')!);
    expect(onToggle).not.toHaveBeenCalled();
  });
});

describe('Canvas, when a live update meets a toggle', { timeout: 30_000 }, () => {
  it('keeps the open card still when a live update adds a hop after another card was folded', async () => {
    const { container, rerender } = draw({ open: [A, B], toggled: B });
    await settled(A, B);
    rerender(canvas({ open: [A], toggled: B }));
    await waitFor(() => expect(leftMiddle(container, B).height).toBe(CARD.height), SLOW);
    await settled(A);
    const before = leftMiddle(container, A);
    // toggled still names B, which a person folded before the update.
    rerender(canvas({ j: withNewSource(journey), open: [A], toggled: B }));
    await waitFor(() => expect(container.querySelector('[data-hop="refunds"]')).not.toBeNull(), SLOW);
    await settled(A);
    expect(leftMiddle(container, A)).toEqual(before);
  });

  it('keeps the card just unfolded where it was, though the update cancels its layout', async () => {
    // ELK, holding each layout until released, so the update arrives while
    // the unfold's layout is still running.
    const held: (() => void)[] = [];
    let hold = false;
    const slow: LayoutEngine = (nodes, edges) => {
      const f = elk(nodes, edges);
      return hold ? new Promise((done) => held.push(() => done(f))) : f;
    };
    const { container, rerender } = draw({ open: [A], engine: slow });
    await settled(B);
    const before = leftMiddle(container, B);
    hold = true;
    rerender(canvas({ open: [A, B], toggled: B, engine: slow }));
    rerender(canvas({ j: withNewSource(journey), open: [A, B], toggled: B, engine: slow }));
    await act(async () => { while (held.length) held.shift()!(); });
    await waitFor(() => expect(container.querySelector('[data-hop="refunds"]')).not.toBeNull(), SLOW);
    await settled(B);
    const after = leftMiddle(container, B);
    expect(after.height).toBe(UNFOLDED.height);
    expect({ x: after.x, y: after.y }).toEqual({ x: before.x, y: before.y });
  });
});

describe('Canvas, when a live update meets a selected cause', { timeout: 30_000 }, () => {
  // A second table the failed job writes, above the first, with the
  // dashboard reading only the first: the job moves against the dashboard.
  const withNewOutput = (j: Journey): Journey => {
    const extra: Hop = { ...j.hops.find((h) => h.id === 'gold-revenue')!, id: 'refunds', name: 'gold.refunds' };
    const at = j.hops.findIndex((h) => h.id === 'gold-revenue');
    return { ...j, hops: [...j.hops.slice(0, at), extra, ...j.hops.slice(at)],
      edges: [...j.edges, { id: 'daily-revenue>refunds', from: 'daily-revenue', to: 'refunds', flow: 'idle' }] };
  };
  const cause = 'daily-revenue';
  const root = 'daily-revenue-dashboard';
  const selectCause = (container: HTMLElement) => {
    fireEvent.click(container.querySelector(`[data-hop="${root}"] .sv-risk-tab`)!);
    expect(container.querySelector(`.react-flow__node[data-id="${cause}"]`)).toHaveClass('selected');
  };

  it('leaves the edges of the cause under the other cards', async () => {
    const { container } = draw();
    await settled(root, cause);
    const depths = () => [...container.querySelectorAll<SVGElement>('.react-flow__edges > svg')].map((e) => e.style.zIndex);
    const before = depths();
    expect(before.length).toBeGreaterThan(0);
    selectCause(container);
    expect(depths()).toEqual(before);
  });

  it('keeps the cause still, not the root', async () => {
    const { container, rerender } = draw();
    await settled(cause, root);
    selectCause(container);
    const before = { cause: leftMiddle(container, cause), root: leftMiddle(container, root) };
    rerender(canvas({ j: withNewOutput(journey) }));
    await settled(cause, root, 'refunds');
    expect(leftMiddle(container, cause)).toEqual(before.cause);
    expect(leftMiddle(container, root)).not.toEqual(before.root);
  });

  it('keeps the open card still once another card has been toggled since', async () => {
    const { container, rerender } = draw();
    await settled(cause, root);
    selectCause(container);
    fireEvent.click(container.querySelector(`[data-hop="${root}"] .sv-name`)!);
    rerender(canvas({ open: [root], toggled: root }));
    await waitFor(() => expect(leftMiddle(container, root).height).toBe(UNFOLDED.height), SLOW);
    await settled(cause, root);
    const before = { cause: leftMiddle(container, cause), root: leftMiddle(container, root) };
    rerender(canvas({ j: withNewOutput(journey), open: [root], toggled: root }));
    await settled(cause, root, 'refunds');
    expect(leftMiddle(container, root)).toEqual(before.root);
    expect(leftMiddle(container, cause)).not.toEqual(before.cause);
  });
});
