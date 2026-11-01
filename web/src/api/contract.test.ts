// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { decodeHistory, decodeJourney, decodeSummaries } from './decode';

// The Go side's golden files: the contract between the two halves.
const dir = join(__dirname, '../../../internal/demo/testdata');
const golden = (name: string): unknown => JSON.parse(readFileSync(join(dir, name), 'utf8'));

describe('the golden files decode', () => {
  it('journey', () => {
    const j = decodeJourney(golden('journey.json'));
    expect(j.root).toBe('daily-revenue-dashboard');
    expect(j.hops).toHaveLength(9);
    const daily = j.hops.find((h) => h.id === 'daily-revenue')!;
    expect(daily.state).toBe('failed');
    expect(daily.detail?.runs).toHaveLength(14);
    expect(daily.detail?.numbers.find((n) => n.label === 'run id')?.machine).toBe(true);
    expect(j.hops.find((h) => h.id === 'team-ingest')?.state).toBeUndefined();
    expect(j.edges.find((e) => e.id === 'daily-revenue>gold-revenue')?.flow).toBe('missing');
    expect(j.hops.find((h) => h.id === 'sales-events-raw')?.figure?.since).toBeInstanceOf(Date);
  });
  it('summaries', () => {
    const s = decodeSummaries(golden('summaries.json'));
    expect(s.journeys.length).toBeGreaterThan(4);
    expect(s.journeys[0]!.state).toBe('failed');
  });
  it('history', () => {
    const h = decodeHistory(golden('history.json'));
    expect(h.runs).toHaveLength(90);
    expect(h.runs[0]!.start).toBeInstanceOf(Date);
  });

  it('every file in the directory', () => {
    const files = readdirSync(dir);
    let decoded = 0;
    for (const name of files) {
      if (name === 'journey.json' || /^journey-.+\.json$/.test(name)) decodeJourney(golden(name));
      else if (name === 'summaries.json') decodeSummaries(golden(name));
      else if (name === 'history.json') decodeHistory(golden(name));
      else expect.fail(`${name}: no decoder is chosen for this golden file`);
      decoded++;
    }
    expect(decoded).toBe(files.length);
    expect(decoded).toBeGreaterThanOrEqual(6);
  });

  it('the wire values only the other journeys carry', () => {
    const both = decodeJourney(golden('journey-both.json'));
    expect(both.direction).toBe('both');
    expect(both.root).toBe('gold-revenue');
    expect(both.hops.some((h) => typeof h.beyond?.upstream === 'number' && typeof h.beyond.downstream === 'number')).toBe(true);

    expect(decodeJourney(golden('journey-downstream.json')).direction).toBe('downstream');

    const one = decodeJourney(golden('journey-depth1.json'));
    expect(one.depth).toBe(1);
    expect(one.hops.some((h) => h.beyond !== undefined)).toBe(true);
    expect(one.hops.some((h) => h.atRisk !== undefined && h.atRisk.cause === '')).toBe(true);

    const s = decodeSummaries(golden('summaries.json'));
    expect(s.journeys.some((x) => x.atRisk !== undefined && x.atRisk.cause !== '')).toBe(true);
  });
});
