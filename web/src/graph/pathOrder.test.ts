// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import { pathOrder } from './pathOrder';

const hops = (...ids: string[]) => ids.map((id) => ({ id }));
const edge = (from: string, to: string) => ({ from, to });

it('puts a box listed last where the path has it', () => {
  expect(pathOrder(hops('a', 'c', 'd', 'box'), [edge('a', 'box'), edge('box', 'c'), edge('c', 'd')])).toEqual(['a', 'box', 'c', 'd']);
});
it('keeps the order given where the path says nothing', () => {
  expect(pathOrder(hops('b', 'a', 'z'), [edge('b', 'z'), edge('a', 'z')])).toEqual(['b', 'a', 'z']);
});
it('lists every hop of a cycle once', () => {
  expect(pathOrder(hops('a', 'b', 'box'), [edge('a', 'b'), edge('b', 'box'), edge('box', 'a')])).toEqual(['a', 'b', 'box']);
});
it('passes over an edge to a hop that is not there', () => {
  expect(pathOrder(hops('a', 'b'), [edge('gone', 'a'), edge('a', 'b')])).toEqual(['a', 'b']);
});
