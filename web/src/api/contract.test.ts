// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { decodeChange, decodeHistory, decodeJourney, decodeSummaries, FIELDS } from './decode';
import { DIRECTIONS, FLOWS, KINDS, KINDS_BY_ROLE, ROLES, SIDES, STATES, SUMMARY_ROLES } from './types';

// The Go side's golden files: the contract between the two halves.
const dir = join(__dirname, '../../../internal/demo/testdata');
const golden = (name: string): unknown => JSON.parse(readFileSync(join(dir, name), 'utf8'));

// What the Go side's types and validation say, written by internal/journey.
interface Wire {
  enums: Record<'direction' | 'role' | 'kind' | 'state' | 'flow' | 'side', string[]>;
  kindsByRole: Record<string, string[]>;
  summaryRoles: string[];
  fields: Record<string, { required: Record<string, string>; optional: Record<string, string> }>;
}
const wire = JSON.parse(readFileSync(join(__dirname, '../../../internal/journey/testdata/wire.json'), 'utf8')) as Wire;
const sorted = (xs: readonly string[]) => [...xs].sort();

// The decoded value holds every field of the raw document unchanged: a date
// as the same instant, nothing dropped. A field the raw document lacks may
// only hold the decoder's stand-in for an omitted one.
const RFC3339 = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$/;

function kept(raw: unknown, got: unknown, at: string) {
  // A time on the wire is a Date once decoded, never a string.
  if (typeof raw === 'string' && RFC3339.test(raw)) expect(got, `${at} is a Date`).toBeInstanceOf(Date);
  if (got instanceof Date) {
    expect(typeof raw, at).toBe('string');
    expect(got.getTime(), at).toBe(Date.parse(raw as string));
    return;
  }
  if (Array.isArray(raw)) {
    expect(Array.isArray(got), at).toBe(true);
    expect((got as unknown[]).length, at).toBe(raw.length);
    raw.forEach((r, i) => kept(r, (got as unknown[])[i], `${at}[${i}]`));
    return;
  }
  if (typeof raw === 'object' && raw !== null) {
    expect(typeof got, at).toBe('object');
    const g = got as Record<string, unknown>;
    for (const [k, v] of Object.entries(raw)) kept(v, g[k], `${at}.${k}`);
    for (const [k, v] of Object.entries(g)) {
      if (k in raw) continue;
      const omitted = v === undefined || v === false || (Array.isArray(v) && v.length === 0);
      expect(omitted, `${at}.${k}: ${JSON.stringify(v)} is not in the document`).toBe(true);
    }
    return;
  }
  expect(got, at).toBe(raw);
}

describe('the decoder agrees with the Go side', () => {
  it.each([
    ['direction', DIRECTIONS], ['role', ROLES], ['kind', KINDS], ['state', STATES], ['flow', FLOWS], ['side', SIDES],
  ] as const)('every %s', (name, values) => {
    expect(sorted(values)).toEqual(sorted(wire.enums[name]));
  });

  it('the kinds of each role and the roles of the home view', () => {
    expect(sorted(Object.keys(KINDS_BY_ROLE))).toEqual(sorted(Object.keys(wire.kindsByRole)));
    for (const [role, kinds] of Object.entries(wire.kindsByRole)) expect(sorted(KINDS_BY_ROLE[role as keyof typeof KINDS_BY_ROLE]), role).toEqual(sorted(kinds));
    expect(sorted(SUMMARY_ROLES)).toEqual(sorted(wire.summaryRoles));
  });

  it('the fields of each document and their kinds', () => {
    expect(sorted(Object.keys(FIELDS))).toEqual(sorted(Object.keys(wire.fields)));
    for (const [type, f] of Object.entries(FIELDS)) {
      expect(f.required, `${type} required`).toEqual(wire.fields[type]!.required);
      expect(f.optional, `${type} optional`).toEqual(wire.fields[type]!.optional);
    }
  });
});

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
      const raw = golden(name);
      if (name === 'journey.json' || /^journey-.+\.json$/.test(name)) kept(raw, decodeJourney(raw), name);
      else if (name === 'summaries.json') kept(raw, decodeSummaries(raw), name);
      else if (name === 'history.json') kept(raw, decodeHistory(raw), name);
      else expect.fail(`${name}: no decoder is chosen for this golden file`);
      decoded++;
    }
    expect(decoded).toBe(files.length);
    expect(decoded).toBeGreaterThanOrEqual(6);
  });

  it('every file the store source pins', () => {
    const storeDir = join(__dirname, '../../../internal/storesrc/testdata');
    const files = readdirSync(storeDir);
    for (const name of files) {
      const raw: unknown = JSON.parse(readFileSync(join(storeDir, name), 'utf8'));
      if (/^journey-.+\.json$/.test(name)) kept(raw, decodeJourney(raw), name);
      else if (name === 'summaries.json') kept(raw, decodeSummaries(raw), name);
      else if (/^history-.+\.json$/.test(name)) kept(raw, decodeHistory(raw), name);
      else if (name === 'live-unanswered.json') {
        for (const [what, { journey, changes }] of Object.entries(raw as Record<string, { journey: unknown; changes: Record<string, unknown> }>)) {
          kept(journey, decodeJourney(journey), `${name} ${what}`);
          for (const [how, c] of Object.entries(changes)) kept(c, decodeChange(c), `${name} ${what} ${how}`);
        }
      } else expect.fail(`${name}: no decoder is chosen for this golden file`);
    }
    expect(files.length).toBe(5);
  });

  it('the wire values only the other journeys carry', () => {
    const both = decodeJourney(golden('journey-both.json'));
    expect(both.direction).toBe('both');
    expect(both.root).toBe('gold-revenue');
    expect(both.hops.some((h) => typeof h.beyond?.upstream === 'number' && typeof h.beyond.downstream === 'number')).toBe(true);

    expect(decodeJourney(golden('journey-downstream.json')).direction).toBe('downstream');

    const across = decodeJourney(golden('journey-crossing.json'));
    expect(across.hops.filter((h) => h.role === 'collapsed').map((h) => [h.kindLabel, h.box])).toEqual([
      ['OTHER TEAM', { side: 'upstream', continues: true }], ['NO OWNER', { side: 'upstream', continues: false }]]);

    const one = decodeJourney(golden('journey-depth1.json'));
    expect(one.depth).toBe(1);
    expect(one.hops.some((h) => h.beyond !== undefined)).toBe(true);
    expect(one.hops.some((h) => h.atRisk !== undefined && h.atRisk.cause === '')).toBe(true);

    const s = decodeSummaries(golden('summaries.json'));
    expect(s.journeys.some((x) => x.atRisk !== undefined && x.atRisk.cause !== '')).toBe(true);
  });
});
