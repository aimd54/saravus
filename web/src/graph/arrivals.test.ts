// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { renderHook } from '@testing-library/react';
import { expect, it } from 'vitest';
import type { Hop, Journey, State } from '../api/types';
import { arrivals, useArrivals, useFresh } from './arrivals';

const j = (states: Record<string, State | undefined>): Journey => ({
  root: 'a', direction: 'upstream', depth: 3, observedAt: new Date(0), edges: [],
  hops: Object.entries(states).map(([id, state]): Hop => ({
    id, role: state ? 'dataset' : 'collapsed', kind: state ? 'table' : 'team', kindLabel: '', name: id, team: 't', state, evidence: [],
  })),
});

it('names the hops whose state changed', () => {
  expect(arrivals(j({ a: 'ok', b: 'ok', c: undefined }), j({ a: 'failed', b: 'ok', c: undefined, d: 'late' }))).toEqual(['a']);
});

it('never names a hop that became another team’s box', () => {
  expect(arrivals(j({ a: 'ok', c: 'failed' }), j({ a: 'ok', c: undefined }))).toEqual([]);
});

it('gives each arrival a new key, so the ripple plays again', () => {
  const { result, rerender } = renderHook(({ journey }) => useArrivals(journey), { initialProps: { journey: j({ a: 'ok' }) } });
  expect(result.current.a).toBeUndefined();
  rerender({ journey: j({ a: 'failed' }) });
  expect(result.current.a).toEqual({ key: 1, state: 'failed' });
  rerender({ journey: j({ a: 'ok' }) });
  expect(result.current.a).toEqual({ key: 2, state: 'ok' });
});

it('a group ripples each time a member turns failed or late, and only then', () => {
  const groupOf = new Map([['a', 'g'], ['b', 'g']]);
  const { result, rerender } = renderHook(({ journey }) => useArrivals(journey, groupOf), { initialProps: { journey: j({ a: 'ok', b: 'ok' }) } });
  expect(result.current.g).toBeUndefined();
  rerender({ journey: j({ a: 'failed', b: 'ok' }) });
  expect(result.current.g).toEqual({ key: 1, state: 'failed' });
  rerender({ journey: j({ a: 'failed', b: 'late' }) });
  expect(result.current.g).toEqual({ key: 2, state: 'late' });
  rerender({ journey: j({ a: 'ok', b: 'late' }) });
  expect(result.current.g).toEqual({ key: 2, state: 'late' });
  rerender({ journey: j({ a: 'late', b: 'failed' }) });
  expect(result.current.g).toEqual({ key: 3, state: 'failed' });
});

it('a card first drawn after an arrival does not play it', () => {
  const { result, rerender } = renderHook(({ key }: { key?: number }) => useFresh(key === undefined ? undefined : { key, state: 'late' }), { initialProps: { key: 4 } });
  expect(result.current).toBeUndefined();
  rerender({ key: 5 });
  expect(result.current).toEqual({ key: 5, state: 'late' });
});
