// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import type { Hop } from '../api/types';
import { edgeLabel, hopLabel, leadsOn, nothingPast, pastLabel, shownBy, throughOf } from './label';

const box = (team: string): Hop => ({ id: 'b-1', role: 'collapsed', kind: 'team', kindLabel: '', name: team, team, evidence: [] });
const placed = (team: string, side: 'upstream' | 'downstream', continues = false): Hop => ({ ...box(team), box: { side, continues } });
const table: Hop = { id: 'd-1', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'gold.revenue', team: 't', state: 'late', atRisk: { cause: 'x' }, evidence: [] };

it('names a box by its team, and never gives a state', () => {
  expect(hopLabel(box('team-finance'), false)).toBe("team-finance, another team's part");
  expect(hopLabel(box('unowned'), false)).toBe('a part no team owns');
});
it('says a card’s kind, name and state, and that it is unfolded', () => {
  expect(hopLabel(table, false)).toBe('iceberg table gold.revenue, late, at risk');
  expect(hopLabel(table, true)).toBe('iceberg table gold.revenue, late, at risk, unfolded');
});
it('names an edge by its ends, never their IDs', () => {
  expect(edgeLabel(box('team-finance'), table)).toBe("team-finance's part feeds gold.revenue");
  expect(edgeLabel(table, box('unowned'))).toBe('gold.revenue feeds a part no team owns');
});
it('calls a box by its side and team in the address, and no other hop', () => {
  expect(throughOf(placed('team-finance', 'downstream'))).toBe('downstream:team-finance');
  expect(throughOf(table)).toBe('');
});
it('tells a box that shows hops by the edges on its far side', () => {
  const edge = (from: string, to: string) => ({ id: `${from}>${to}`, from, to, flow: 'idle' as const });
  expect(leadsOn(placed('t', 'upstream'), [edge('b-1', 'd-1')])).toBe(false);
  expect(leadsOn(placed('t', 'upstream'), [edge('d-1', 'b-1')])).toBe(true);
  expect(leadsOn(placed('t', 'downstream'), [edge('d-1', 'b-1')])).toBe(false);
  expect(leadsOn(placed('t', 'downstream'), [edge('b-1', 'd-1')])).toBe(true);
});
it('finds the hops a box shows on its far side, never those it is next to', () => {
  const edges = [['d-far', 'b-1'], ['d-other', 'd-far'], ['b-1', 'd-near'], ['d-near', 'd-root']].map(([from, to]) =>
    ({ id: `${from}>${to}`, from: from!, to: to!, flow: 'idle' as const }));
  expect(shownBy(placed('t', 'upstream'), edges)).toEqual(['d-far']);
  expect(shownBy(placed('t', 'downstream'), edges)).toEqual(['d-near']);
});
it('says what a box leads to, and why it shows nothing', () => {
  expect(pastLabel(placed('team-finance', 'upstream'))).toBe("the next hops through team-finance's part");
  expect(nothingPast(placed('unowned', 'upstream'))).toBe('No other hop you may see was found through a part no team owns.');
  expect(nothingPast(placed('team-finance', 'upstream', true))).toBe("The search through team-finance's part stopped before it found a hop you may see.");
});
