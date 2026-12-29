// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Hop, Role, State } from '../api/types';
import { isGlyph } from '../test/shapes';
import { Card } from './Card';
import { CARD, flatness, foldCorner, silhouette, UNFOLDED } from './geometry';

const now = new Date('2026-10-16T02:40:00Z');

const hop = (over: Partial<Hop> = {}): Hop => ({
  id: 'gold-revenue', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'gold.revenue', team: 'team-sales',
  state: 'ok', figure: { text: 'written', since: new Date(now.getTime() - 9000) }, evidence: [], ...over,
});

const unfolded = { unfolded: true, width: UNFOLDED.width, height: UNFOLDED.height } as const;

const card = (h: Hop, extra: Partial<Parameters<typeof Card>[0]> = {}) =>
  render(<Card hop={h} now={now} zoom={1} unfolded={false} width={CARD.width} height={CARD.height} {...extra} />);

describe('Card', () => {
  afterEach(() => vi.restoreAllMocks());

  it.each(['ok', 'late', 'failed', 'unknown'] as State[])('shows %s by glyph, word and class', (state) => {
    const { container } = card(hop({ state }));
    const compact = container.querySelector<HTMLElement>('.sv-compact')!;
    expect(isGlyph(compact.querySelector('[data-glyph]'), state, 11)).toBe(true);
    expect(within(compact).getByText(state, { selector: 'b' })).toBeInTheDocument();
    expect(container.firstElementChild).toHaveClass(`sv-st-${state}`);
  });

  it('writes what a kind is called as text, whole in its tooltip', () => {
    const { container } = card(hop({ kind: 'topic', kindLabel: '<b>RABBITMQ QUEUE</b>' }));
    const label = container.querySelector('.sv-compact .sv-kind-label');
    expect(label).toHaveTextContent('<b>RABBITMQ QUEUE</b>');
    expect(label).toHaveAttribute('title', '<b>RABBITMQ QUEUE</b>');
    expect(label?.querySelector('b')).toBeNull();
  });

  it('measures the figure at the observation time', () => {
    card(hop());
    expect(screen.getByText('written 9 s ago')).toBeInTheDocument();
  });

  it('shows an unknown hop’s reason in place of its number', () => {
    card(hop({ state: 'unknown', figure: { text: 'no metrics' } }));
    expect(screen.getByText('no metrics')).toBeInTheDocument();
  });

  it.each([
    ['dataset', 'table'], ['job', 'batch'], ['dashboard', 'dashboard'], ['collapsed', 'team'],
  ] as const)('draws a %s in its silhouette', (role: Role, kind) => {
    const { container } = card(hop({ role, kind, ...(role === 'collapsed' ? { name: 't', team: 't', state: undefined } : {}) }));
    expect(container.querySelector('.sv-body')).toHaveAttribute('d', silhouette(role, 0, 0, CARD.width, CARD.height));
    if (role === 'dashboard') expect(container.querySelector('.sv-deco')).toHaveAttribute('d', foldCorner(CARD.width));
    else expect(container.querySelector('.sv-deco')).toBeNull();
  });

  it('draws an unfolded job with straight sides, its at-risk ring too', () => {
    const { container } = card(hop({ role: 'job', kind: 'batch', atRisk: { cause: 'x' } }), unfolded);
    const { width: w, height: h } = UNFOLDED;
    expect(container.querySelector('.sv-body')).toHaveAttribute('d', `M0,0 H${w} V192 L${w},224 L${w},256 V${h} H0 V256 L0,224 L0,192 Z`);
    expect(container.querySelector('.sv-ring')).toHaveAttribute('d', `M-4,-4 H${w + 4} V192 L${w + 4},224 L${w + 4},256 V${h + 4} H-4 V256 L-4,224 L-4,192 Z`);
  });

  it('shows another team’s box as its team only', () => {
    const { container } = card({ id: 'team-ingest', role: 'collapsed', kind: 'team', kindLabel: 'OTHER TEAM', name: 'team-ingest', team: 'team-ingest', evidence: [], state: 'failed' });
    expect(screen.getByText('team-ingest')).toBeInTheDocument();
    expect(screen.getByText('owns this part')).toBeInTheDocument();
    expect(container.querySelector('.sv-kind svg')).toHaveClass('lucide-lock');
    expect(container.querySelector('[data-glyph]')).toBeNull();
    expect(container.querySelector('.sv-chip')).toBeNull();
    expect(container.firstElementChild).not.toHaveClass('sv-st-failed');
    expect(container.querySelector('.sv-hatch')).not.toBeNull();
  });

  it('says no team owns the box of unowned datasets', () => {
    card({ id: 'b-1', role: 'collapsed', kind: 'team', kindLabel: 'NO OWNER', name: 'unowned', team: 'unowned', evidence: [] });
    expect(screen.getByText('no team owns this part')).toBeInTheDocument();
    expect(screen.queryByText('owns this part')).toBeNull();
  });

  const box = (continues: boolean, side: 'upstream' | 'downstream' = 'upstream'): Hop =>
    ({ id: 'b-1', role: 'collapsed', kind: 'team', kindLabel: 'OTHER TEAM', name: 'team-ingest', team: 'team-ingest', evidence: [], box: { side, continues } });
  const past = (over = {}) => ({ opened: false, shows: false, focus: false, onToggle: vi.fn(), ...over });

  it.each(['upstream', 'downstream'] as const)('opens a box %s by a button on that side, with the mouse and the keyboard', async (side) => {
    const p = past();
    card(box(true, side), { past: p });
    const button = screen.getByRole('button', { name: "the next hops through team-ingest's part", expanded: false });
    expect(button).toHaveClass(side === 'upstream' ? 'sv-chip-up' : 'sv-chip-down');
    expect(button).not.toHaveFocus();
    await userEvent.click(button);
    await userEvent.keyboard('{Enter}');
    await userEvent.keyboard(' ');
    expect(p.onToggle).toHaveBeenCalledTimes(3);
  });

  it('gives no button to a box with nothing past it', () => {
    card(box(false), { past: past() });
    expect(screen.queryByRole('button')).toBeNull();
    expect(screen.getByText('owns this part')).toBeInTheDocument();
  });

  it.each([
    ['all it leads to', false, true, 'owns this part'],
    ['a part of it', true, true, 'more not shown'],
    ['nothing', false, false, 'nothing to show'],
    ['nothing after a search that stopped', true, false, 'nothing to show'],
  ])('says that an opened box shows %s, and can close it', (_, continues, shows, line) => {
    card(box(continues), { past: past({ opened: true, shows, focus: true }) });
    expect(screen.getByText(line)).toBeInTheDocument();
    const button = screen.getByRole('button', { expanded: true });
    expect(button).toHaveFocus();
  });

  it('badges a non-ok state below 60% zoom, at a constant size', () => {
    const { container } = card(hop({ state: 'failed' }), { zoom: 0.5 });
    const badge = container.querySelector<HTMLElement>('.sv-badge');
    expect(badge).not.toBeNull();
    expect(badge!.style.transform).toBe('scale(2)');
    expect(isGlyph(badge!.querySelector('[data-glyph]'), 'failed', 14)).toBe(true);
  });

  it.each([
    ['ok at 50%', 'ok', 0.5],
    ['failed at 100%', 'failed', 1],
    ['late at 60%', 'late', 0.6],
  ] as const)('shows no badge for %s', (_, state, zoom) => {
    const { container } = card(hop({ state }), { zoom });
    expect(container.querySelector('.sv-badge')).toBeNull();
  });

  it('selects the cause from the at-risk tab', async () => {
    const onSelectCause = vi.fn();
    const { container } = card(hop({ atRisk: { cause: 'daily-revenue' } }), { onSelectCause });
    expect(container.querySelector('.sv-ring')).not.toBeNull();
    expect(screen.getByRole('button', { name: /at risk/ })).toHaveTextContent('at risk');
    await userEvent.click(screen.getByRole('button', { name: /at risk/ }));
    expect(onSelectCause).toHaveBeenCalledWith('daily-revenue');
  });

  it('offers the hops beyond the depth', async () => {
    const onExpand = vi.fn();
    card(hop({ beyond: { upstream: 2, downstream: 0 } }), { onExpand });
    await userEvent.click(screen.getByRole('button', { name: '2 more upstream' }));
    expect(onExpand).toHaveBeenCalledWith('upstream');
    expect(screen.queryByRole('button', { name: /more downstream/ })).toBeNull();
  });

  it('still counts the hops beyond the depth when nothing can show them', async () => {
    card(hop({ beyond: { upstream: 2, downstream: 1 } }));
    expect(screen.getByRole('button', { name: '2 more upstream' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '1 more downstream' })).toBeDisabled();
  });

  it.each([
    ['folded', {}, CARD],
    ['unfolded', unfolded, UNFOLDED],
  ] as const)('ripples on the outline of the %s card, again for each new key', (_, extra, size) => {
    const job = hop({ role: 'job', kind: 'batch', kindLabel: 'BATCH' });
    const view = (key: number) => <Card hop={job} now={now} zoom={1} unfolded={false} width={CARD.width} height={CARD.height} {...extra} ripple={{ key, state: 'failed' }} />;
    const { container, rerender } = render(view(1));
    const first = container.querySelector('.sv-ripple')!;
    expect(first).toHaveClass('sv-ripple-failed');
    expect(first.getAttribute('d')).toBe(silhouette('job', 0, 0, size.width, size.height, flatness(size.height)));
    rerender(view(2));
    expect(container.querySelector('.sv-ripple')).not.toBe(first);
  });

  it('shortens a long name in the middle and keeps it whole in its title', () => {
    const name = 'silver.customer_profiles_with_sessions';
    card(hop({ name }));
    const el = screen.getByTitle(name);
    expect(el.textContent).toContain('…');
    expect(el.textContent!.startsWith('silver.')).toBe(true);
  });

  it('keeps the unfolded content inert until unfolded', () => {
    const h = hop({ detail: { status: 'Written 8 min ago', runs: [], numbers: [], inputs: ['daily-revenue'], outputs: [], links: [] } });
    const { container, rerender } = card(h);
    expect(container.querySelector('.sv-full')).toHaveAttribute('inert');
    rerender(<Card hop={h} now={now} zoom={1} unfolded width={UNFOLDED.width} height={UNFOLDED.height} />);
    expect(container.querySelector('.sv-full')).not.toHaveAttribute('inert');
    expect(screen.getByText('Written 8 min ago')).toBeInTheDocument();
    expect(container.firstElementChild).toHaveAttribute('data-unfolded', 'true');
  });

  it.each(['ok', 'late', 'failed', 'unknown'] as State[])('shows %s unfolded by glyph and word', (state) => {
    const { container } = card(hop({ state }), unfolded);
    const status = container.querySelector<HTMLElement>('.sv-full-status')!;
    expect(isGlyph(status.querySelector('[data-glyph]'), state, 12)).toBe(true);
    expect(within(status).getByText(state, { selector: 'b' })).toBeInTheDocument();
  });

  // The status line says the state once: a status that opens with the
  // state's word lends it that word; any other keeps the word before it.
  const statusLine = (state: State, status: string) => {
    const { container } = card(hop({ state, detail: { status, runs: [], numbers: [], inputs: [], outputs: [], links: [] } }), unfolded);
    const line = container.querySelector<HTMLElement>('.sv-full-status')!;
    expect(isGlyph(line.querySelector('[data-glyph]'), state, 12)).toBe(true);
    return { text: line.textContent, words: [...line.querySelectorAll('.sv-word')].map((w) => w.textContent) };
  };

  it.each([
    ['failed', 'Failed at 02:14 · attempt 3 of 3', 'Failed'],
    ['late', 'Late: expected by 02:30, last written yesterday at 02:10', 'Late'],
    ['unknown', 'Unknown: the catalog did not answer', 'Unknown'],
  ] as [State, string, string][])('lends %s its word from a status that opens with it', (state, status, word) => {
    expect(statusLine(state, status)).toEqual({ text: status, words: [word] });
  });

  it.each([
    ['ok', 'Succeeded at 02:09'],
    ['failed', 'A chart query failed 12 min ago'],
    ['late', 'Lately written by the stream'],
  ] as [State, string][])('keeps the word %s before a status that does not open with it', (state, status) => {
    expect(statusLine(state, status)).toEqual({ text: `${state}${status}`, words: [state] });
  });

  it('marks each run that was not ok with its glyph, not its colour alone', () => {
    const runs = (['ok', 'late', 'failed', 'unknown'] as State[]).map((state) => ({ state, durationSeconds: 240 }));
    const { container } = card(hop({ detail: { status: 's', runs, numbers: [], inputs: [], outputs: [], links: [] } }), unfolded);
    const shown = [...container.querySelectorAll('.sv-run')];
    expect(shown).toHaveLength(4);
    shown.forEach((run, i) => {
      const state = runs[i]!.state;
      expect(run.querySelector('.sv-bar')).toHaveClass(`sv-bar-${state}`);
      const glyph = run.querySelector('[data-glyph]');
      if (state === 'ok') expect(glyph).toBeNull();
      else expect(isGlyph(glyph, state, 8), state).toBe(true);
    });
  });

  // jsdom lays nothing out, so the middle's two heights are given here.
  const sized = (scroll: number, client: number) => {
    vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(function (this: Element) {
      return this.classList.contains('sv-full-main') ? scroll : 0;
    });
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockImplementation(function (this: Element) {
      return this.classList.contains('sv-full-main') ? client : 0;
    });
  };
  const middle = (h: Hop, over: Partial<Parameters<typeof Card>[0]> = unfolded) =>
    card(h, over).container.querySelector<HTMLElement>('.sv-full-main')!;

  it('takes the wheel and a named Tab stop while the middle scrolls', () => {
    sized(500, 384);
    const main = middle(hop());
    expect(main).toHaveClass('nowheel');
    expect(main).toHaveAttribute('tabindex', '0');
    expect(main).toHaveAttribute('role', 'group');
    expect(main).toHaveAccessibleName('gold.revenue, details');
  });

  it.each([
    ['fits', 384, 384, unfolded],
    ['is folded', 500, 384, {}],
  ] as const)('leaves the wheel to the canvas and the middle out of the Tab order when it %s', (_, scroll, client, over) => {
    sized(scroll, client);
    const main = middle(hop(), over);
    expect(main).toHaveClass('sv-full-main');
    expect(main).not.toHaveClass('nowheel');
    expect(main).not.toHaveAttribute('tabindex');
    expect(main).not.toHaveAttribute('role');
    expect(main).not.toHaveAttribute('aria-label');
  });

  it('gives the wheel back and leaves the Tab order once a scrolling card folds', () => {
    sized(500, 384);
    const h = hop();
    const { container, rerender } = card(h, unfolded);
    const main = () => container.querySelector<HTMLElement>('.sv-full-main')!;
    expect(main()).toHaveClass('nowheel');
    rerender(<Card hop={h} now={now} zoom={1} unfolded={false} width={CARD.width} height={CARD.height} />);
    expect(main()).not.toHaveClass('nowheel');
    expect(main()).not.toHaveAttribute('tabindex');
  });

  const io = (role: Role, inputs: number, outputs: number) => {
    const detail = {
      status: 's', runs: [], numbers: [], links: [],
      inputs: Array.from({ length: inputs }, (_, i) => `in-${i}`),
      outputs: Array.from({ length: outputs }, (_, i) => `out-${i}`),
    };
    const kind = role === 'job' ? 'batch' : 'table';
    const line = card(hop({ role, kind, detail }), unfolded).container.querySelector<HTMLElement>('.sv-io')!;
    return {
      text: line.textContent!.replace(/\s+/g, ' ').trim(),
      sides: [...line.querySelectorAll('.sv-io-side')].map((s) => s.textContent!.replace(/\s+/g, ' ').trim()),
    };
  };

  it('counts the names past the third on each side of the reads and writes line', () => {
    const { text, sides } = io('job', 12, 5);
    expect(sides).toEqual(['reads in-0, in-1, in-2 +9 more', 'writes out-0, out-1, out-2 +2 more']);
    expect(text).toBe('reads in-0, in-1, in-2 +9 more · writes out-0, out-1, out-2 +2 more');
  });

  it('names exactly three whole, with nothing counted', () => {
    const { text, sides } = io('dataset', 3, 3);
    expect(sides).toEqual(['written by in-0, in-1, in-2', 'read by out-0, out-1, out-2']);
    expect(text).toBe('written by in-0, in-1, in-2 · read by out-0, out-1, out-2');
  });

  it('puts no separator beside a side that is alone', () => {
    expect(io('job', 2, 0)).toEqual({ text: 'reads in-0, in-1', sides: ['reads in-0, in-1'] });
    expect(io('job', 0, 1)).toEqual({ text: 'writes out-0', sides: ['writes out-0'] });
  });

  // jsdom applies no stylesheet, so the rule itself is checked here; Task
  // 12's screenshots check what it does.
  it('lets a long unbroken name on the reads and writes line wrap', () => {
    const css = readFileSync(join(__dirname, '..', 'styles', 'graph.css'), 'utf8');
    const rule = css.match(/^\.sv-io \{([^}]*)\}/m);
    expect(rule, '.sv-io in graph.css').not.toBeNull();
    expect(rule![1]).toMatch(/(^|;)\s*overflow-wrap:\s*anywhere\s*(;|$)/);
  });

  it('keeps the links in sight below the part that scrolls', () => {
    const inputs = Array.from({ length: 12 }, (_, i) => `in-${i}`);
    const detail = { status: 's', runs: [], numbers: [], inputs, outputs: [], links: [{ label: 'Logs', url: 'https://logs.internal/x' }] };
    const { container } = card(hop({ detail }), unfolded);
    const full = container.querySelector('.sv-full')!;
    const main = full.querySelector('.sv-full-main')!;
    expect(main.parentElement).toBe(full);
    expect(main).toContainElement(full.querySelector<HTMLElement>('.sv-io'));
    const links = full.querySelector<HTMLElement>('.sv-links')!;
    expect(links.parentElement).toBe(full);
    expect(full.lastElementChild).toBe(links);
    expect(within(links).getByRole('link', { name: 'Logs' })).toHaveAttribute('href', 'https://logs.internal/x');
    expect(within(links).getByRole('button', { name: 'Full history' })).toBeInTheDocument();
  });

  it('shows only the links that open a tool over https', () => {
    const links = ['https://a.internal/x', 'javascript:alert(1)', 'http://b.internal/', 'https://a.internal/x'].map((url, i) => ({ label: `L${i}`, url }));
    const { container } = card(hop({ detail: { status: 's', runs: [], numbers: [], inputs: [], outputs: [], links } }), unfolded);
    const shown = [...container.querySelectorAll('.sv-links a')];
    expect(shown.map((a) => [a.textContent, a.getAttribute('href'), a.getAttribute('rel')])).toEqual([
      ['L0', 'https://a.internal/x', 'noreferrer'], ['L3', 'https://a.internal/x', 'noreferrer'],
    ]);
  });
});
