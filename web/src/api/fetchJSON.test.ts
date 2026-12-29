// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';
import { fetchJSON } from './fetchJSON';

const answer = (body: string, status: number) => (async () => new Response(body, { status })) as typeof fetch;
const decode = (v: unknown) => {
  if (typeof v !== 'object' || v === null || !('root' in v)) throw new Error('no root');
  return v;
};

describe('fetchJSON', () => {
  it('decodes an answer', async () => {
    expect(await fetchJSON('/x', decode, answer('{"root":"a"}', 200))).toEqual({ status: 'ok', value: { root: 'a' } });
  });

  it('reports a 404 as missing', async () => {
    expect(await fetchJSON('/x', decode, answer('{}', 404))).toEqual({ status: 'missing' });
  });

  it('says why a request failed', async () => {
    const down = (async () => { throw new TypeError('Failed to fetch'); }) as typeof fetch;
    expect(await fetchJSON('/x', decode, down)).toEqual({ status: 'failed', cause: 'network', message: 'Failed to fetch' });
    const cut = (async () => new Response(new ReadableStream({ start: (c) => c.error(new TypeError('network error')) }), { status: 200 })) as typeof fetch;
    expect(await fetchJSON('/x', decode, cut)).toEqual({ status: 'failed', cause: 'network', message: 'network error' });
    expect(await fetchJSON('/x', decode, answer('{}', 502))).toEqual({ status: 'failed', cause: 'server', message: 'the server answered 502' });
    expect(await fetchJSON('/x', decode, answer('{"other":1}', 200))).toEqual({ status: 'failed', cause: 'decode', message: 'no root' });
    expect(await fetchJSON('/x', decode, answer('<html>', 200))).toMatchObject({ status: 'failed', cause: 'decode' });
  });

  it('reads a 503 with an error as the store being unavailable', async () => {
    const f = (async () => new Response('{"error":"the store cannot be reached"}', { status: 503 })) as typeof fetch;
    expect(await fetchJSON('/x', (v) => v, f)).toEqual({ status: 'unavailable', message: 'the store cannot be reached' });
  });

  it('reads any other 503 as a failed request', async () => {
    const f = (async () => new Response('Service Unavailable', { status: 503 })) as typeof fetch;
    expect(await fetchJSON('/x', (v) => v, f)).toMatchObject({ status: 'failed', cause: 'server' });
  });
});
