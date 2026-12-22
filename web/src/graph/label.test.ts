// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import type { Hop } from '../api/types';
import { edgeLabel, hopLabel } from './label';

const box = (team: string): Hop => ({ id: 'b-1', role: 'collapsed', kind: 'team', kindLabel: '', name: team, team, evidence: [] });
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
