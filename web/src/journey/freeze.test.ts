// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { decodeJourney } from '../api/decode';
import type { Hop, Journey } from '../api/types';
import { missingFrom, sameContent } from './freeze';

const read = (name: string) => decodeJourney(JSON.parse(readFileSync(join(__dirname, `../../../internal/demo/testdata/${name}.json`), 'utf8')));
const incident = () => read('journey');
const crossing = () => read('journey-crossing');

const change = (j: Journey, id: string, f: (h: Hop) => void) => {
  f(j.hops.find((h) => h.id === id)!);
  return j;
};
/** The journey after a restart of the server, which names its boxes anew. */
const restarted = (j: Journey) => {
  const id = (was: string) => (j.hops.some((h) => h.id === was && h.box) ? `b-${was}` : was);
  return { ...j, hops: j.hops.map((h) => ({ ...h, id: id(h.id) })),
    edges: j.edges.map((e) => ({ ...e, id: `${id(e.from)}>${id(e.to)}`, from: id(e.from), to: id(e.to) })) };
};

describe('missingFrom', () => {
  it('finds nothing in the same journey, or after a restart', () => {
    expect(missingFrom(incident(), incident())).toBeUndefined();
    expect(missingFrom(crossing(), restarted(crossing()))).toBeUndefined();
  });

  it('finds a hop, even one that a box replaced', () => {
    const j = incident();
    j.hops = j.hops.filter((h) => h.id !== 'silver-customers');
    expect(missingFrom(incident(), j)).toBe('hop');
    const hop = crossing().hops.find((h) => h.box)!;
    expect(missingFrom(incident(), { ...j, hops: [...j.hops, { ...hop, id: 'silver-customers' }] })).toBe('hop');
  });

  it('finds a box and an edge', () => {
    const j = crossing();
    j.hops = j.hops.filter((h) => h.id !== 'team-finance');
    expect(missingFrom(crossing(), j)).toBe('part');
    const k = incident();
    k.edges.pop();
    expect(missingFrom(incident(), k)).toBe('part');
  });

  it.each<[string, string, (h: Hop) => void]>([
    ['its name', 'daily-revenue', (h) => { h.name = 'other'; }],
    ['its team', 'daily-revenue', (h) => { h.team = 'other'; }],
    ['its figure', 'silver-customers', (h) => { delete h.figure; }],
    ['its evidence', 'daily-revenue', (h) => { h.evidence = []; }],
    ['its detail', 'daily-revenue', (h) => { delete h.detail; }],
    ['its runs', 'daily-revenue', (h) => { h.detail!.runs = []; }],
    ['its cadence', 'daily-revenue', (h) => { delete h.detail!.cadence; }],
    ['its numbers', 'daily-revenue', (h) => { h.detail!.numbers = []; }],
    ['its links', 'daily-revenue', (h) => { h.detail!.links = []; }],
    ['its reason, with its state as it was', 'daily-revenue', (h) => { delete h.detail!.reason; }],
    ['the name of one input', 'daily-revenue', (h) => { h.detail!.inputs[0] = 'a job of team-a'; }],
    ['the name of one output', 'gold-revenue', (h) => { h.detail!.outputs = []; }],
  ])('finds that a hop lost %s', (_, id, f) => {
    expect(missingFrom(incident(), change(incident(), id, f))).toBe('part');
  });

  it('finds that a hop lost a detail that is only a status', () => {
    const bare = (detail?: Hop['detail']) => change(incident(), 'silver-customers', (h) => { h.detail = detail; });
    const status = { status: 'Written', runs: [], numbers: [], inputs: [], outputs: [], links: [] };
    expect(missingFrom(bare(status), bare(status))).toBeUndefined();
    expect(missingFrom(bare(status), bare())).toBe('part');
  });

  it('finds a lower count of the hops beyond, and that a box leads nowhere any more', () => {
    const counted = (upstream: number, downstream = 2) => change(incident(), 'daily-revenue', (h) => { h.beyond = { upstream, downstream }; });
    expect(missingFrom(counted(4), counted(3))).toBe('part');
    expect(missingFrom(counted(4), incident())).toBe('part');
    expect(missingFrom(counted(4), counted(4, 1))).toBe('part');
    expect(missingFrom(counted(4), counted(5, 3))).toBeUndefined();
    expect(missingFrom(crossing(), change(crossing(), 'team-finance', (h) => { h.box!.continues = false; }))).toBe('part');
  });

  it('finds that a number was refused among those of its label', () => {
    const numbers = (...refused: boolean[]) => change(incident(), 'daily-revenue', (h) => {
      h.detail!.numbers = refused.map((r) => ({ label: 'restarts', value: r ? 'unavailable' : '0', machine: false, refused: r }));
    });
    expect(missingFrom(numbers(false, true), numbers(true, true))).toBe('refused');
    expect(missingFrom(numbers(false, true), numbers(false, true))).toBeUndefined();
    expect(missingFrom(numbers(true, true), numbers(false, false))).toBeUndefined();
  });

  it('finds that another read of the hop is refused than the one that had no answer', () => {
    const lost = (from: string, refused = true) => change(incident(), 'daily-revenue', (h) => { h.detail!.noAnswer = [{ from, refused }]; });
    expect(missingFrom(lost('alerts'), lost('checkpoints'))).toBe('refused');
    expect(missingFrom(lost('alerts', false), lost('alerts'))).toBeUndefined();
  });

  it('lets a job recover, its values change and hops arrive', () => {
    const j = change(incident(), 'daily-revenue', (h) => {
      h.state = 'ok';
      h.figure = { text: 'done' };
      delete h.detail!.reason;
      h.detail!.status = 'Completed';
      h.detail!.numbers = [{ label: 'last run', value: 'r-2', machine: true, refused: false }];
      h.detail!.inputs.push('silver.returns');
    });
    for (const h of j.hops) delete h.atRisk;
    j.hops.push({ ...j.hops[0]!, id: 'silver-returns', name: 'silver.returns' });
    expect(missingFrom(incident(), j)).toBeUndefined();
  });
});

describe('sameContent', () => {
  it('passes over the observation time and the IDs of boxes', () => {
    expect(sameContent(incident(), { ...incident(), observedAt: new Date(0) })).toBe(true);
    expect(sameContent(crossing(), restarted(crossing()))).toBe(true);
  });

  it('tells a value, a flow and a new hop apart', () => {
    expect(sameContent(incident(), change(incident(), 'daily-revenue', (h) => { h.detail!.status = 'other'; }))).toBe(false);
    const j = incident();
    j.edges[0]!.flow = j.edges[0]!.flow === 'idle' ? 'flowing' : 'idle';
    expect(sameContent(incident(), j)).toBe(false);
    const k = incident();
    k.hops.push({ ...k.hops[0]!, id: 'other' });
    expect(sameContent(incident(), k)).toBe(false);
  });
});
