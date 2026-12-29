// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Edge, Flow, Hop, Journey, State } from '../api/types';

export const hop = (id: string, over: Partial<Hop> = {}): Hop => ({
  id, role: 'job', kind: 'batch', kindLabel: 'SPARK', name: id, team: 'team-a', state: 'ok', evidence: [], ...over,
});
export const dataset = (id: string, over: Partial<Hop> = {}) => hop(id, { role: 'dataset', kind: 'table', kindLabel: 'ICEBERG TABLE', ...over });
export const edge = (from: string, to: string, flow: Flow = 'idle'): Edge => ({ id: `${from}>${to}`, from, to, flow });
export const journeyOf = (root: string, hops: Hop[], edges: Edge[]): Journey =>
  ({ root, direction: 'both', depth: 5, observedAt: new Date('2026-01-01T00:00:00Z'), hops, edges });

/** The table "orders", fed by the job "ingest" and read by n jobs, job-00
 *  onwards, in the states given for the first of them. */
export function readersOf(n: number, states: State[] = []): Journey {
  const jobs = Array.from({ length: n }, (_, i) => hop(`job-${String(i).padStart(2, '0')}`, { state: states[i] ?? 'ok' }));
  return journeyOf('orders', [hop('ingest'), dataset('orders'), ...jobs], [edge('ingest', 'orders'), ...jobs.map((h) => edge('orders', h.id))]);
}
