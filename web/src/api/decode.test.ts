// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { DecodeError, decodeAlive, decodeHistory, decodeJourney, decodeMe, decodeSummaries } from './decode';

const base = () => ({
  root: 'a', direction: 'upstream', depth: 3, observedAt: '2026-10-16T02:40:00Z',
  hops: [{ id: 'a', role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', name: 'x', team: 't', state: 'ok' }],
  edges: [] as unknown[],
});

type J = ReturnType<typeof base>;
const team = { id: 'b', role: 'collapsed', kind: 'team', kindLabel: 'OTHER TEAM', name: 't', team: 't', box: { side: 'upstream', continues: false } };
const withTeam = (j: J, extra: object) => j.hops.push({ ...team, ...extra } as unknown as J['hops'][0]);
const withNumber = (j: J, machine: unknown) =>
  Object.assign(j.hops[0]!, { detail: { status: 's', numbers: [{ label: 'l', value: 'v', machine }] } });

describe('decodeJourney refuses', () => {
  it.each([
    ['an unknown field', (j: ReturnType<typeof base>) => Object.assign(j.hops[0]!, { colour: 'red' }), 'hops[0]: unexpected field colour'],
    ['an unknown state', (j: ReturnType<typeof base>) => Object.assign(j.hops[0]!, { state: 'green' }), 'hops[0].state'],
    ['a hop without a state', (j: ReturnType<typeof base>) => delete (j.hops[0] as { state?: string }).state, 'hops[0]: only a collapsed box has no state'],
    ['a bad date', (j: ReturnType<typeof base>) => Object.assign(j, { observedAt: 'yesterday' }), 'observedAt'],
    ['a missing field', (j: ReturnType<typeof base>) => delete (j as { depth?: number }).depth, 'journey: missing depth'],
    ['a collapsed box with a state', (j: J) => withTeam(j, { state: 'failed' }), 'hops[1]: a collapsed box carries only its team and side, not state'],
    ['a collapsed box with evidence', (j: J) => withTeam(j, { evidence: [] }), 'hops[1]: a collapsed box carries only its team and side, not evidence'],
    ['a collapsed box with a count', (j: J) => withTeam(j, { beyond: { upstream: 3, downstream: 0 } }), 'hops[1]: a collapsed box carries only its team and side, not beyond'],
    ['a collapsed box naming a hop', (j: J) => withTeam(j, { name: 'ingest-job' }), 'hops[1]: a collapsed box names only its team'],
    ['a collapsed box without a side', (j: J) => withTeam(j, { box: undefined }), 'hops[1]: a collapsed box without a side'],
    ['a box on both sides', (j: J) => withTeam(j, { box: { side: 'both', continues: true } }), 'hops[1].box.side'],
    ['a box that continues by a number', (j: J) => withTeam(j, { box: { side: 'upstream', continues: 3 } }), 'hops[1].box.continues: not a boolean'],
    ['a card with a side', (j: J) => Object.assign(j.hops[0]!, { box: { side: 'upstream', continues: true } }), 'hops[0]: only a collapsed box has a side'],
    ['a kind its role does not allow', (j: J) => Object.assign(j.hops[0]!, { kind: 'batch' }), 'hops[0]: kind batch does not fit role dataset'],
    ['a hop without a team', (j: J) => Object.assign(j.hops[0]!, { team: '' }), 'hops[0]: no team'],
    ['a hop without a name', (j: J) => Object.assign(j.hops[0]!, { name: '' }), 'hops[0]: no name'],
    ['machine as a string', (j: J) => withNumber(j, 'yes'), 'numbers[0].machine: expected true or nothing'],
    ['machine false, which Go omits', (j: J) => withNumber(j, false), 'numbers[0].machine: expected true or nothing'],
    ['a fractional depth', (j: J) => Object.assign(j, { depth: 2.5 }), 'depth: expected a whole number'],
    ['null edges', (j: J) => Object.assign(j, { edges: null }), 'edges: expected a list'],
    ['a depth of 0', (j: J) => Object.assign(j, { depth: 0 }), 'depth: 0 is below 1'],
    ['a hop without an id', (j: J) => Object.assign(j.hops[0]!, { id: '' }), 'hops[0]: no id'],
    ['a hop at risk from itself', (j: J) => Object.assign(j.hops[0]!, { atRisk: { cause: 'a' } }), 'hops[0]: at risk from itself'],
    ['an unknown flow', (j: J) => j.edges.push({ id: 'e', from: 'a', to: 'a', flow: 'blocked' }), 'edges[0].flow'],
    ['a run in an unknown state', (j: J) => Object.assign(j.hops[0]!, { detail: { status: 's', runs: [{ state: 'blocked', durationSeconds: 1 }] } }), 'runs[0].state'],
    ['a fractional count upstream', (j: J) => Object.assign(j.hops[0]!, { beyond: { upstream: 1.5, downstream: 0 } }), 'beyond.upstream: expected a whole number'],
    ['a fractional count downstream', (j: J) => Object.assign(j.hops[0]!, { beyond: { upstream: 0, downstream: 1.5 } }), 'beyond.downstream: expected a whole number'],
  ])('%s', (_, edit, message) => {
    const j = base();
    edit(j);
    expect(() => decodeJourney(j)).toThrow(DecodeError);
    expect(() => decodeJourney(j)).toThrow(message);
  });

  it('and accepts the base', () => {
    expect(decodeJourney(base()).hops[0]!.evidence).toEqual([]);
  });

  it('and accepts a collapsed box naming its team', () => {
    const j = base();
    withTeam(j, {});
    expect(decodeJourney(j).hops[1]).toMatchObject({ state: undefined, box: { side: 'upstream', continues: false } });
  });
});

describe('decodeHistory refuses', () => {
  it('a run in an unknown state', () => {
    const history = {
      hop: base().hops[0], observedAt: '2026-10-16T02:40:00Z',
      runs: [{ id: 'r', start: '2026-10-16T02:00:00Z', end: '2026-10-16T02:10:00Z', state: 'blocked' }],
    };
    expect(() => decodeHistory(history)).toThrow('runs[0].state');
  });
});

describe('decodeSummaries refuses', () => {
  const summaries = (over: object) => ({
    observedAt: '2026-10-16T02:40:00Z',
    journeys: [{ id: 'a', role: 'dashboard', kind: 'dashboard', kindLabel: 'DASHBOARD', name: 'x', team: 't', state: 'ok', ...over }],
  });
  it.each([
    ['a collapsed box', { role: 'collapsed', kind: 'team', name: 't' }, 'journeys[0].role'],
    ['a job', { role: 'job', kind: 'batch' }, 'journeys[0].role'],
    ['a kind its role does not allow', { kind: 'table' }, 'journeys[0]: kind table does not fit role dashboard'],
    ['a summary without an id', { id: '' }, 'journeys[0]: no id'],
    ['a summary at risk from itself', { atRisk: { cause: 'a' } }, 'journeys[0]: at risk from itself'],
  ])('%s', (_, over, message) => {
    expect(() => decodeSummaries(summaries(over))).toThrow(message);
  });

  it('and accepts a dashboard', () => {
    expect(decodeSummaries(summaries({})).journeys[0]!.role).toBe('dashboard');
  });
});

describe('decodeAlive', () => {
  it('reads the time and the interval', () => {
    const a = decodeAlive({ at: '2026-11-05T02:40:00Z', everySeconds: 10 });
    expect(a.at.getTime()).toBe(Date.parse('2026-11-05T02:40:00Z'));
    expect(a.everySeconds).toBe(10);
  });
  it('refuses what the Go side does not send', () => {
    expect(() => decodeAlive({ at: '2026-11-05T02:40:00Z', everySeconds: 10, extra: 1 })).toThrow(/unexpected field extra/);
    expect(() => decodeAlive({ at: '2026-11-05T02:40:00Z' })).toThrow(/missing everySeconds/);
  });
});

it('reads who is logged in, as internal/server writes it', () => {
  expect(decodeMe(JSON.parse('{"name":"alice","teams":["team-sales"],"admin":false}'))).toEqual({ name: 'alice', teams: ['team-sales'], admin: false });
  expect(() => decodeMe({ name: 'alice', teams: [], admin: false, token: 'x' })).toThrow();
  expect(() => decodeMe({ name: 'alice', teams: null, admin: 'no' })).toThrow();
});
