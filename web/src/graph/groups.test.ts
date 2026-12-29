// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { decodeJourney } from '../api/decode';
import type { Hop, Journey } from '../api/types';
import { dataset, edge, hop, journeyOf, readersOf } from '../test/readers';
import { countOf, drawing, groupId, groupsOf, states, useGroups, worstFirst } from './groups';

const range = (n: number) => Array.from({ length: n }, (_, i) => i);
const sizes = (j: Journey) => groupsOf(j).map((g) => `${g.side} ${countOf(g)}`);
const members = (j: Journey) => groupsOf(j).flatMap((g) => g.members.map((m) => m.id));

describe('what forms a group', () => {
  it('13 readers do, and 12 are cards', () => {
    expect(sizes(readersOf(12))).toEqual([]);
    expect(sizes(readersOf(13))).toEqual(['downstream 13 jobs']);
  });

  it('what the members of a group write is a group too, though each has its own job', () => {
    const j = readersOf(13);
    const marts = range(13).map((i) => dataset(`mart-${i}`));
    const all = journeyOf('orders', [...j.hops, ...marts], [...j.edges, ...marts.map((m, i) => edge(j.hops[i + 2]!.id, m.id))]);
    expect(sizes(all)).toEqual(['downstream 13 jobs', 'downstream 13 tables']);
  });

  it('the group a neighbour is in counts as that neighbour', () => {
    // Two tables, each read by 13 jobs that each write a table.
    const j = journeyOf('r', [hop('r'), dataset('a'), dataset('b')], [edge('r', 'a'), edge('r', 'b')]);
    for (const from of ['a', 'b']) for (const i of range(13)) {
      j.hops.push(hop(`${from}-job-${i}`), dataset(`${from}-mart-${i}`));
      j.edges.push(edge(from, `${from}-job-${i}`), edge(`${from}-job-${i}`, `${from}-mart-${i}`));
    }
    expect(sizes(j)).toEqual(['downstream 13 jobs', 'downstream 13 jobs', 'downstream 13 tables', 'downstream 13 tables']);
  });

  it('hops of one role and distance that share no neighbour do, when they are many', () => {
    const tables = range(6).map((i) => dataset(`t${i}`));
    const jobs = range(18).map((i) => hop(`j${i}`));
    const j = journeyOf('r', [dataset('r'), hop('w'), ...tables, ...jobs],
      [edge('r', 'w'), ...tables.map((t) => edge('w', t.id)), ...jobs.map((h, i) => edge(`t${i % 6}`, h.id))]);
    expect(sizes(j)).toEqual(['downstream 18 jobs']);
  });

  it('upstream as well as downstream', () => {
    const feeds = range(13).map((i) => dataset(`f${i}`));
    expect(sizes(journeyOf('r', [...feeds, hop('r')], feeds.map((f) => edge(f.id, 'r'))))).toEqual(['upstream 13 tables']);
  });

  it('kinds and teams do not split one, and roles do', () => {
    const j = readersOf(14);
    j.hops[2]!.team = 'team-b';
    j.hops[3]!.kind = 'stream';
    for (const i of range(13)) {
      j.hops.push(hop(`dash-${i}`, { role: 'dashboard', kind: 'dashboard' }));
      j.edges.push(edge('orders', `dash-${i}`));
    }
    expect(sizes(j)).toEqual(['downstream 14 jobs', 'downstream 13 dashboards']);
  });

  it.each([['journey', 9], ['journey-large', 26], ['journey-release', 50], ['journey-through', 7]] as const)('none in the demo’s %s', (name, n) => {
    const j = decodeJourney(JSON.parse(readFileSync(join(__dirname, `../../../internal/demo/testdata/${name}.json`), 'utf8')));
    expect(j.hops.length).toBeGreaterThanOrEqual(n);
    expect(groupsOf(j)).toEqual([]);
  });
});

describe('what is never in one', () => {
  it('another team’s box, and its presence changes no number of the group beside it', () => {
    const j = readersOf(13);
    const without = groupsOf(j);
    j.hops.push(hop('box', { role: 'collapsed', kind: 'team', kindLabel: 'team', name: 'team-x', state: undefined, box: { side: 'downstream', continues: true } }));
    j.edges.push(edge('orders', 'box'));
    expect(groupsOf(j)).toEqual(without);
    expect(drawing(j, groupsOf(j), new Set()).hops.map((h) => h.id)).toContain('box');
  });

  it('boxes, however many', () => {
    const boxes = range(20).map((i): Hop => hop(`box${i}`, { role: 'collapsed', kind: 'team', state: undefined, box: { side: 'downstream', continues: false } }));
    expect(sizes(journeyOf('r', [dataset('r'), ...boxes], boxes.map((b) => edge('r', b.id))))).toEqual([]);
  });

  it('the hops that an opened box shows', () => {
    const shown = range(20).map((i) => hop(`s${i}`));
    const box = hop('box', { role: 'collapsed', kind: 'team', state: undefined, box: { side: 'downstream', continues: false } });
    expect(sizes(journeyOf('r', [dataset('r'), ...shown, box], [edge('r', 'box'), ...shown.map((s) => edge('box', s.id))]))).toEqual([]);
  });

  it('the root, and a hop that a loop puts on both sides of it', () => {
    const j = readersOf(14);
    // job-00 also feeds the job that writes orders.
    j.edges.push(edge('job-00', 'ingest'));
    expect(members(j)).toEqual(range(13).map((i) => `job-${String(i + 1).padStart(2, '0')}`));
  });
});

describe('a group’s name', () => {
  it('holds while readers come and go, and says neither what nor how many', () => {
    const [a] = groupsOf(readersOf(13));
    const [b] = groupsOf(readersOf(40));
    expect(a!.name).toBe(b!.name);
    expect(a!.name).toMatch(/^[0-9a-f]{8}$/);
  });
  it('differs between two groups of one journey', () => {
    const j = readersOf(13);
    for (const i of range(13)) {
      j.hops.push(hop(`dash-${i}`, { role: 'dashboard' }));
      j.edges.push(edge('orders', `dash-${i}`));
    }
    expect(new Set(groupsOf(j).map((g) => g.name)).size).toBe(2);
  });
});

describe('while the page is open', () => {
  const run = (...counts: number[]) => {
    const { result, rerender } = renderHook((p: { j: Journey }) => useGroups(p.j), { initialProps: { j: readersOf(counts[0]!) } });
    return counts.map((n) => {
      rerender({ j: readersOf(n) });
      return result.current.length === 1;
    });
  };
  it('cards become a group only past 20', () => {
    expect(run(12, 13, 20, 21)).toEqual([false, false, false, true]);
  });
  it('a group becomes cards only below 9', () => {
    expect(run(13, 12, 9, 8)).toEqual([true, true, true, false]);
  });
  it('and does not go back and forth around either number', () => {
    expect(run(13, 9, 8, 9, 13, 20)).toEqual([true, true, false, false, false, false]);
  });
});

describe('the drawing', () => {
  const j = readersOf(14, ['ok', 'failed']);
  const marts = range(14).map((i) => dataset(`mart-${i}`));
  j.hops.push(...marts, hop('pack'));
  j.edges.push(...marts.map((m, i) => edge(j.hops[i + 2]!.id, m.id, i === 1 ? 'missing' : i === 2 ? 'flowing' : 'idle')), edge('mart-3', 'pack'));
  const groups = groupsOf(j);
  const [jobs, tables] = groups.map((g) => groupId(g.name)) as [string, string];
  const line = (d: ReturnType<typeof drawing>, from: string, to: string) => d.edges.find((e) => e.from === from && e.to === to);

  it('has one card and one line for each group, and the hops it leads to', () => {
    const d = drawing(j, groups, new Set());
    expect(d.hops.map((h) => h.id)).toEqual(['ingest', 'orders', jobs, tables, 'pack']);
    expect(d.edges.map((e) => e.id)).toEqual(['ingest>orders', `orders>${jobs}`, `${jobs}>${tables}`, `${tables}>pack`]);
  });

  it('a line says how many writes are missing, and flows when one edge does', () => {
    expect(line(drawing(j, groups, new Set()), jobs, tables)).toMatchObject({ flow: 'flowing', count: 14, missing: 1 });
  });

  it('a line lacks its write only when all its edges do', () => {
    const all = { ...j, edges: j.edges.map((e) => (e.to.startsWith('mart') ? { ...e, flow: 'missing' as const } : e)) };
    expect(line(drawing(all, groups, new Set()), jobs, tables)).toMatchObject({ flow: 'missing', count: 14, missing: 14 });
  });

  it('a member shown by itself has its own edges, and stays in the group', () => {
    const d = drawing(j, groups, new Set(['job-01']));
    expect(d.hops.map((h) => h.id)).toEqual(['ingest', 'orders', jobs, 'job-01', tables, 'pack']);
    expect(line(d, 'orders', 'job-01')).toMatchObject({ flow: 'idle' });
    expect(line(d, 'job-01', tables)).toMatchObject({ flow: 'missing' });
    expect(line(d, jobs, tables)).toMatchObject({ count: 13, missing: 0 });
    expect(d.hops.find((h) => h.id === jobs)!.group!.members).toHaveLength(14);
  });

  it('a group with every member shown by itself still has its lines', () => {
    const d = drawing(j, groups, new Set(range(14).map((i) => `job-${String(i).padStart(2, '0')}`)));
    expect(line(d, 'orders', jobs)).toMatchObject({ count: 14 });
  });
});

it('counts the states, the worst first', () => {
  const [g] = groupsOf(readersOf(13, ['ok', 'unknown', 'failed', 'late', 'late']));
  expect(states(g!)).toEqual([{ state: 'failed', count: 1 }, { state: 'late', count: 2 }, { state: 'unknown', count: 1 }, { state: 'ok', count: 9 }]);
});

it('orders the worst first, then those at risk, then as in the journey', () => {
  const j = readersOf(13, ['ok', 'ok', 'late', 'failed']);
  j.hops[2 + 5]!.atRisk = { cause: 'orders' };
  expect(worstFirst(groupsOf(j)[0]!.members).slice(0, 5).map((h) => h.id)).toEqual(['job-03', 'job-02', 'job-05', 'job-00', 'job-01']);
});
