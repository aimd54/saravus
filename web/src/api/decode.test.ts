// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { DecodeError, decodeJourney } from './decode';

const base = () => ({
  root: 'a', direction: 'upstream', depth: 3, observedAt: '2026-10-16T02:40:00Z',
  hops: [{ id: 'a', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'x', team: 't', state: 'ok' }],
  edges: [] as unknown[],
});

describe('decodeJourney refuses', () => {
  it.each([
    ['an unknown field', (j: ReturnType<typeof base>) => Object.assign(j.hops[0]!, { colour: 'red' }), 'hops[0]: unexpected field colour'],
    ['an unknown state', (j: ReturnType<typeof base>) => Object.assign(j.hops[0]!, { state: 'green' }), 'hops[0].state'],
    ['a hop without a state', (j: ReturnType<typeof base>) => delete (j.hops[0] as { state?: string }).state, 'hops[0]: only a collapsed box has no state'],
    ['a bad date', (j: ReturnType<typeof base>) => Object.assign(j, { observedAt: 'yesterday' }), 'observedAt'],
    ['a missing field', (j: ReturnType<typeof base>) => delete (j as { depth?: number }).depth, 'journey: missing depth'],
  ])('%s', (_, edit, message) => {
    const j = base();
    edit(j);
    expect(() => decodeJourney(j)).toThrow(DecodeError);
    expect(() => decodeJourney(j)).toThrow(message);
  });

  it('and accepts the base', () => {
    expect(decodeJourney(base()).hops[0]!.evidence).toEqual([]);
  });
});
