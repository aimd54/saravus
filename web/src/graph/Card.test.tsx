// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { Hop, State } from '../api/types';
import { Card } from './Card';
import { CARD } from './geometry';

const now = new Date('2026-10-16T02:40:00Z');

const hop = (over: Partial<Hop> = {}): Hop => ({
  id: 'gold-revenue', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'gold.revenue', team: 'team-sales',
  state: 'ok', figure: { text: 'written', since: new Date(now.getTime() - 9000) }, evidence: [], ...over,
});

const card = (h: Hop, extra: Partial<Parameters<typeof Card>[0]> = {}) =>
  render(<Card hop={h} now={now} zoom={1} unfolded={false} width={CARD.width} height={CARD.height} {...extra} />);

describe('Card', () => {
  it.each(['ok', 'late', 'failed', 'unknown'] as State[])('shows %s by glyph, word and class', (state) => {
    const { container } = card(hop({ state }));
    expect(container.querySelector(`[data-glyph="${state}"]`)).not.toBeNull();
    expect(within(container.querySelector<HTMLElement>('.sv-compact')!).getByText(state, { selector: 'b' })).toBeInTheDocument();
    expect(container.firstElementChild).toHaveClass(`sv-st-${state}`);
  });

  it('measures the figure at the observation time', () => {
    card(hop());
    expect(screen.getByText('written 9 s ago')).toBeInTheDocument();
  });

  it('shows an unknown hop’s reason in place of its number', () => {
    card(hop({ state: 'unknown', figure: { text: 'no metrics' } }));
    expect(screen.getByText('no metrics')).toBeInTheDocument();
  });

  it('shows another team’s box as its team only', () => {
    const { container } = card({ id: 'team-ingest', role: 'collapsed', kind: 'team', kindLabel: 'OTHER TEAM', name: 'team-ingest', team: 'team-ingest', evidence: [], state: 'failed' });
    expect(screen.getByText('team-ingest')).toBeInTheDocument();
    expect(container.querySelector('[data-glyph]')).toBeNull();
    expect(container.querySelector('.sv-chip')).toBeNull();
    expect(container.firstElementChild).not.toHaveClass('sv-st-failed');
    expect(container.querySelector('.sv-hatch')).not.toBeNull();
  });

  it('badges a non-ok state below 60% zoom, at a constant size', () => {
    const { container } = card(hop({ state: 'failed' }), { zoom: 0.5 });
    const badge = container.querySelector<HTMLElement>('.sv-badge');
    expect(badge).not.toBeNull();
    expect(badge!.style.transform).toBe('scale(2)');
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
    rerender(<Card hop={h} now={now} zoom={1} unfolded width={420} height={352} />);
    expect(container.querySelector('.sv-full')).not.toHaveAttribute('inert');
    expect(screen.getByText('Written 8 min ago')).toBeInTheDocument();
    expect(container.firstElementChild).toHaveAttribute('aria-expanded', 'true');
  });
});
