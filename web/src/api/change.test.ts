// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, it } from 'vitest';
import { applyChange } from './change';
import { decodeChange, decodeJourney } from './decode';

// What the Go side sent of one journey, and the journey it then had.
const doc = JSON.parse(readFileSync(join(__dirname, '../../../internal/journey/testdata/changes.json'), 'utf8')) as { from: unknown; changes: unknown[]; to: unknown };

it('builds the journey that the server has', () => {
  const from = decodeJourney(doc.from);
  const changes = doc.changes.map(decodeChange);
  expect(changes.map((c) => c.after)).toEqual([0, 1]);
  const built = changes.reduce((j, c) => applyChange(j, c)!, from);
  expect(built).toEqual(decodeJourney(doc.to));
  expect(built).not.toEqual(from);
});

it('keeps what did not change, and the journey it started from', () => {
  const from = decodeJourney(doc.from);
  const before = structuredClone(from);
  const next = applyChange(from, decodeChange(doc.changes[0]))!;
  expect(next.hops[0]).toBe(from.hops[0]);
  expect(from).toEqual(before);
});

it('refuses a hop or an edge it does not have', () => {
  const from = decodeJourney(doc.from);
  const c = decodeChange(doc.changes[0]);
  expect(applyChange(from, { ...c, hops: [{ ...c.hops[0]!, id: 'other' }] })).toBeUndefined();
  expect(applyChange(from, { ...c, edges: [{ ...c.edges[0]!, id: 'other' }] })).toBeUndefined();
});
