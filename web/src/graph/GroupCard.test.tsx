// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { ReactFlowProvider } from '@xyflow/react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import type { Journey } from '../api/types';
import { MotionProvider } from '../motion/Motion';
import { edge, hop, readersOf } from '../test/readers';
import { Canvas } from './Canvas';
import { frameSize, GROUP } from './geometry';
import type { LayoutEngine } from './layout';

// The cards in a row: nothing here depends on where a card is.
const engine: LayoutEngine = async (nodes) =>
  ({ frame: Object.fromEntries(nodes.map((n, i) => [n.id, { x: i * 800, y: 0, width: n.width, height: n.height }])), routes: {} });

// With reduced motion, a layout is on screen at once.
beforeAll(() => { vi.stubGlobal('matchMedia', (query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {} })); });
afterAll(() => { vi.unstubAllGlobals(); });

const onCauseBeyond = vi.fn();
// Keeps what the address keeps.
function Page({ journey }: { journey: Journey }) {
  const [open, setOpen] = useState<string[]>([]);
  const [groups, setGroups] = useState<string[]>([]);
  const [toggled, setToggled] = useState<string>();
  const flip = (l: string[], id: string) => (l.includes(id) ? l.filter((x) => x !== id) : [...l, id]);
  return (
    <MotionProvider><ReactFlowProvider>
      <Canvas journey={journey} open={open} groups={groups} toggled={toggled} engine={engine} onHistory={vi.fn()} onCauseBeyond={onCauseBeyond}
        onToggle={(id) => { setToggled(id); setOpen(flip(open, id)); }} onGroup={(g) => { setToggled(`group ${g}`); setGroups(flip(groups, g)); }} />
    </ReactFlowProvider></MotionProvider>
  );
}

const card = () => document.querySelector<HTMLElement>('.sv-many')!;
const shown = () => [...document.querySelectorAll('[data-member]')].map((m) => m.getAttribute('data-member')!);
const own = (id: string) => document.querySelector(`.react-flow__node[data-id="${id}"]`);
const draw = async (journey: Journey) => {
  const r = render(<Page journey={journey} />);
  await waitFor(() => expect(card()).not.toBeNull());
  return { ...r, update: (j: Journey) => r.rerender(<Page journey={j} />) };
};
const opened = async (journey: Journey) => {
  const r = await draw(journey);
  fireEvent.click(screen.getByRole('button', { name: /^show the/ }));
  await waitFor(() => expect(shown().length).toBeGreaterThan(0));
  return r;
};
const button = (name: string) => screen.getByRole('button', { name });

describe('a closed group', () => {
  it('says how many, each state with its glyph and word, and names the worst', async () => {
    await draw(readersOf(40, ['ok', 'late', 'failed', 'unknown', 'late']));
    expect(card()).toHaveTextContent('40 jobs');
    expect([...card().querySelectorAll('.sv-count')].map((c) => `${c.querySelector('[data-glyph]')!.getAttribute('data-glyph')}: ${c.textContent}`))
      .toEqual(['failed: 1 failed', 'late: 2 late', 'unknown: 1 unknown', 'ok: 36 ok']);
    expect(card()).toHaveTextContent('failed: job-02');
    expect(card()).toHaveClass('sv-st-failed');
  });

  it('is named by its counts for a screen reader, which hears what Enter does', async () => {
    await draw(readersOf(40, ['failed']));
    const node = card().closest('.react-flow__node')!;
    expect(node).toHaveAccessibleName('group of 40 jobs: 1 failed, 39 ok');
    expect(node).toHaveAccessibleDescription('Press Enter to show them.');
    expect(node).toHaveAttribute('tabindex', '0');
  });

  it('says how many kinds and teams there are, or which one', async () => {
    const j = readersOf(13);
    const { update } = await draw(j);
    expect(card()).toHaveTextContent('SPARK');
    expect(card()).toHaveTextContent('team-a');
    update({ ...j, hops: j.hops.map((h, i) => (i === 5 ? { ...h, team: 'team-b', kindLabel: 'FLINK' } : h)) });
    await waitFor(() => expect(card()).toHaveTextContent('2 kinds'));
    expect(card()).toHaveTextContent('2 teams');
  });

  it('gives no number of what lies beyond, since two members can count the same hop', async () => {
    const j = readersOf(13);
    for (const h of j.hops.slice(2)) h.beyond = { upstream: 0, downstream: 7 };
    await draw(j);
    expect(card()).toHaveTextContent('more downstream');
    expect(card().textContent).not.toMatch(/7|91/);
  });

  it('counts what the journey holds and no box beside it', async () => {
    const j = readersOf(13);
    j.hops.push(hop('box', { role: 'collapsed', kind: 'team', kindLabel: 'team', name: 'team-x', team: 'team-x', state: undefined, box: { side: 'downstream', continues: true } }));
    j.edges.push(edge('orders', 'box'));
    await draw(j);
    expect(card()).toHaveTextContent('13 jobs');
    expect(card()).not.toHaveTextContent(/team-x|teams/);
    expect(own('box')).not.toBeNull();
  });
});

describe('risk', () => {
  const risky = (n: number, cause: string) => {
    const j = readersOf(13);
    for (const h of j.hops.slice(2, 2 + n)) h.atRisk = { cause };
    return j;
  };
  it('of some members is a number, with no tab', async () => {
    await draw(risky(3, 'ingest'));
    expect(card()).toHaveTextContent('3 at risk');
    expect(card().querySelector('.sv-ring')).toBeNull();
    expect(screen.queryByRole('button', { name: /^at risk/ })).toBeNull();
  });
  it('of all of them is a ring and a tab that leads to the cause', async () => {
    await draw(risky(13, 'ingest'));
    expect(card().querySelector('.sv-ring')).not.toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /^at risk/ }));
    await waitFor(() => expect(own('ingest')).toHaveFocus());
  });
  it('from a cause outside the walk is told of a member, whose journey can be opened', async () => {
    await draw(risky(13, ''));
    fireEvent.click(screen.getByRole('button', { name: /^at risk/ }));
    expect(onCauseBeyond).toHaveBeenCalledWith('job-00');
  });
  it('whose cause is inside a group opens the cause and moves to it', async () => {
    const j = readersOf(13, ['ok', 'ok', 'failed']);
    j.hops.push(hop('pack', { atRisk: { cause: 'job-02' } }));
    j.edges.push(edge('job-02', 'pack'));
    await draw(j);
    expect(own('job-02')).toBeNull();
    fireEvent.click(within(own('pack') as HTMLElement).getByRole('button', { name: /^at risk/ }));
    await waitFor(() => expect(own('job-02')).toHaveFocus());
    expect(own('job-02')!.querySelector('[data-unfolded="true"]')).not.toBeNull();
    expect(card()).toHaveAttribute('data-group-open', 'false');
  });
});

describe('an open group', () => {
  it('shows the worst first, 20 at a time, and its pages list each member once', async () => {
    await opened(readersOf(47, ['ok', 'late', 'ok', 'failed']));
    const pages = [shown()];
    expect(pages[0]!.slice(0, 4)).toEqual(['job-03', 'job-01', 'job-00', 'job-02']);
    expect(screen.getByRole('status')).toHaveTextContent(/^1 to 20 of 47$/);
    fireEvent.click(button('next'));
    pages.push(shown());
    expect(screen.getByRole('status')).toHaveTextContent(/^21 to 40 of 47$/);
    fireEvent.click(button('next'));
    pages.push(shown());
    expect(screen.getByRole('status')).toHaveTextContent(/^41 to 47 of 47$/);
    expect(pages.map((p) => p.length)).toEqual([20, 20, 7]);
    expect(new Set(pages.flat()).size).toBe(47);
    // At the end the button does nothing, and can still hold the focus.
    button('next').focus();
    expect(button('next')).toHaveFocus();
    fireEvent.click(button('next'));
    expect(shown()).toEqual(pages[2]);
  });

  it('has a size that depends on the number of its members alone', async () => {
    await opened(readersOf(47));
    const size = () => ({ width: parseFloat(card().style.width), height: parseFloat(card().style.height) });
    await waitFor(() => expect(size()).toEqual(frameSize(47)));
    fireEvent.click(button('next'));
    fireEvent.click(button('next'));
    expect(size()).toEqual(frameSize(47));
    expect(frameSize(47)).toEqual({ width: 666, height: 458 });
    expect(frameSize(13).height).toBeLessThan(458);
  });

  it('opens with the focus on its first member, and closes with it on the button', async () => {
    await opened(readersOf(13, ['ok', 'failed']));
    await waitFor(() => expect(document.querySelector('[data-member="job-01"]')).toHaveFocus());
    expect(card().closest('.react-flow__node')).not.toHaveAttribute('tabindex');
    fireEvent.click(button('close'));
    await waitFor(() => expect(button('show the 13 jobs')).toHaveFocus());
    expect(parseFloat(card().style.width)).toBe(GROUP.width);
  });

  it('opens and folds a member’s own card, whose place stays in the group', async () => {
    await opened(readersOf(13));
    const place = () => document.querySelector<HTMLElement>('[data-member="job-04"]')!;
    place().focus();
    await userEvent.keyboard('{Enter}');
    await waitFor(() => expect(own('job-04')).not.toBeNull());
    expect(place()).toHaveAccessibleName('spark job-04, ok, unfolded');
    expect(place()).toHaveClass('sv-member-out');
    expect(card()).toHaveTextContent('13 jobs');
    // Folded from its own card, which goes away, the focus is on its place.
    (own('job-04') as HTMLElement).focus();
    await userEvent.keyboard('{Enter}');
    await waitFor(() => expect(own('job-04')).toBeNull());
    await waitFor(() => expect(place()).toHaveFocus());
    expect(place()).toHaveAccessibleName('spark job-04, ok');
  });

  it('is not closed by a press between its members', async () => {
    await opened(readersOf(13));
    fireEvent.click(document.querySelector('.sv-members-head')!);
    expect(shown()).toHaveLength(13);
  });
});

describe('an update of an open group', () => {
  it('that makes a member fail changes its card where it is, and the counts', async () => {
    const { update } = await opened(readersOf(47));
    const before = shown();
    update(readersOf(47, ['ok', 'ok', 'ok', 'ok', 'ok', 'failed']));
    await waitFor(() => expect(card()).toHaveTextContent('1 failed'));
    expect(shown()).toEqual(before);
    expect(document.querySelector('[data-member="job-05"] .sv-st-failed')).not.toBeNull();
    // Turning the page and back puts it first.
    fireEvent.click(button('next'));
    fireEvent.click(button('previous'));
    expect(shown()[0]).toBe('job-05');
  });

  it('that adds one puts it last, and one that takes one out moves the next up', async () => {
    const { update } = await opened(readersOf(13));
    update(readersOf(14));
    await waitFor(() => expect(shown().at(-1)).toBe('job-13'));
    const j = readersOf(14);
    const less = { ...j, hops: j.hops.filter((h) => h.id !== 'job-03'), edges: j.edges.filter((e) => e.to !== 'job-03') };
    update(less);
    await waitFor(() => expect(shown()).toHaveLength(13));
    expect(shown().slice(2, 5)).toEqual(['job-02', 'job-04', 'job-05']);
  });

  it('that empties the last page shows the one before', async () => {
    const { update } = await opened(readersOf(21));
    fireEvent.click(button('next'));
    expect(shown()).toEqual(['job-20']);
    update(readersOf(20));
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(/^1 to 20 of 20$/));
  });

  it('that takes it below 9 gives each member a card', async () => {
    const { update } = await opened(readersOf(13));
    update(readersOf(9));
    await waitFor(() => expect(shown()).toHaveLength(9));
    update(readersOf(8));
    await waitFor(() => expect(own('job-07')).not.toBeNull());
    expect(card()).toBeNull();
  });
});

describe('finding a hop in an open group', () => {
  const search = () => screen.getByRole<HTMLInputElement>('textbox', { name: 'find by name' });
  const range = () => screen.getByRole('status');

  it('by a part of its name, whatever its case, on any page', async () => {
    const j = readersOf(47);
    j.hops[2 + 44]!.name = 'Orders by Region';
    await opened(j);
    expect(shown()).not.toContain('job-44');
    fireEvent.change(search(), { target: { value: 'by reg' } });
    expect(shown()).toEqual(['job-44']);
    expect(range()).toHaveTextContent(/^1 to 1 of 1$/);
    expect(card()).toHaveTextContent('47 jobs');
    fireEvent.change(search(), { target: { value: '' } });
    expect(shown()).toHaveLength(20);
  });

  it('says when none has it, and starts from the first page', async () => {
    await opened(readersOf(47));
    fireEvent.click(button('next'));
    fireEvent.change(search(), { target: { value: 'job-0' } });
    expect(range()).toHaveTextContent(/^1 to 10 of 10$/);
    fireEvent.change(search(), { target: { value: 'nothing like it' } });
    expect(range()).toHaveTextContent(/^none found$/);
    expect(shown()).toEqual([]);
  });

  it('by its state, with a count that shows only those hops and then all again', async () => {
    await opened(readersOf(47, ['ok', 'failed', 'late', 'late']));
    const failed = button('1 failed');
    expect(failed).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(failed);
    expect(failed).toHaveAttribute('aria-pressed', 'true');
    expect(shown()).toEqual(['job-01']);
    fireEvent.click(button('2 late'));
    expect(shown()).toEqual(['job-02', 'job-03']);
    fireEvent.change(search(), { target: { value: '03' } });
    expect(shown()).toEqual(['job-03']);
    fireEvent.click(button('2 late'));
    expect(shown()).toEqual(['job-03']);
    fireEvent.change(search(), { target: { value: '' } });
    expect(shown()).toHaveLength(20);
  });

  it('by its risk, when some are at risk', async () => {
    const j = readersOf(47);
    j.hops[2 + 30]!.atRisk = { cause: 'ingest' };
    await opened(j);
    fireEvent.click(button('1 at risk'));
    expect(shown()).toEqual(['job-30']);
  });

  it('orders the worst first at each search, and not at an update', async () => {
    const { update } = await opened(readersOf(47));
    fireEvent.change(search(), { target: { value: 'job-1' } });
    const before = shown();
    update(readersOf(47, Array.from({ length: 13 }, (_, i) => (i === 12 ? 'failed' : 'ok'))));
    await waitFor(() => expect(card()).toHaveTextContent('1 failed'));
    expect(shown()).toEqual(before);
    fireEvent.change(search(), { target: { value: 'job-' } });
    expect(shown()[0]).toBe('job-12');
  });

  it('by state follows an update, and shows all once no hop is in that state', async () => {
    const { update } = await opened(readersOf(47, ['failed']));
    fireEvent.click(button('1 failed'));
    update(readersOf(47, ['ok', 'failed']));
    // The hops shown are those in that state now: the count and the page agree.
    await waitFor(() => expect(shown()).toEqual(['job-01']));
    update(readersOf(47));
    await waitFor(() => expect(range()).toHaveTextContent(/^1 to 20 of 47$/));
    expect(screen.queryByRole('button', { name: /failed/ })).toBeNull();
  });

  it('keeps the size of the frame', async () => {
    await opened(readersOf(47, ['failed']));
    await waitFor(() => expect(parseFloat(card().style.height)).toBe(frameSize(47).height));
    fireEvent.click(button('1 failed'));
    expect(parseFloat(card().style.height)).toBe(frameSize(47).height);
    fireEvent.change(search(), { target: { value: 'nothing' } });
    expect(parseFloat(card().style.height)).toBe(frameSize(47).height);
  });

  it('leaves Space and Enter to the search', async () => {
    await opened(readersOf(47));
    for (const key of [' ', 'Enter']) expect(fireEvent.keyDown(search(), { key }), `${key} prevented`).toBe(true);
    expect(shown()).toHaveLength(20);
  });
});
