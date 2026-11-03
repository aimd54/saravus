// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useJourney, type Transport } from './useJourney';

const body = readFileSync(join(__dirname, '../../../internal/demo/testdata/journey.json'), 'utf8');
const failedEvent = '{"error":"no such hop","status":404}';

class FakeSource {
  static all: FakeSource[] = [];
  static get last(): FakeSource | undefined {
    return FakeSource.all.at(-1);
  }
  closed = false;
  readyState = 0;
  onerror: (() => void) | null = null;
  private handlers = new Map<string, ((e: MessageEvent<string>) => void)[]>();
  constructor(public url: string) {
    FakeSource.all.push(this);
  }
  addEventListener(type: string, h: (e: MessageEvent<string>) => void) {
    this.handlers.set(type, [...(this.handlers.get(type) ?? []), h]);
  }
  emit(type: string, data: string) {
    for (const h of this.handlers.get(type) ?? []) h(new MessageEvent(type, { data }));
  }
  close() {
    this.closed = true;
  }
}

// The fetch answers each call with the next status; the last one repeats.
const transport = (...statuses: number[]) => {
  const calls = { n: 0 };
  const t: Transport = {
    fetch: (async () => {
      const status = statuses[Math.min(calls.n, statuses.length - 1)] ?? 200;
      calls.n++;
      return new Response(status === 200 ? body : '{"error":"no such hop"}', { status });
    }) as typeof fetch,
    EventSource: FakeSource as unknown as typeof EventSource,
  };
  return { t, calls };
};

beforeEach(() => {
  FakeSource.all = [];
});

describe('useJourney', () => {
  it('loads, follows the stream, survives a drop', async () => {
    const { result, unmount } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, transport(200).t));
    expect(result.current.status).toBe('loading');
    await waitFor(() => expect(result.current.status).toBe('live'));
    expect(result.current.journey?.hops).toHaveLength(9);
    const es = FakeSource.last!;
    expect(es.url).toBe('/api/v1/journeys/daily-revenue-dashboard/live?direction=upstream&depth=5');
    act(() => es.emit('journey', body));
    expect(result.current.refreshes).toBe(1);
    act(() => es.onerror?.());
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.journey?.hops).toHaveLength(9);
    act(() => es.emit('journey', body));
    expect(result.current.status).toBe('live');
    expect(result.current.refreshes).toBe(2);
    unmount();
    expect(es.closed).toBe(true);
  });

  it('reports a missing hop', async () => {
    const { result } = renderHook(() => useJourney('nowhere', 'upstream', 3, transport(404).t));
    await waitFor(() => expect(result.current.status).toBe('missing'));
  });

  it('fails loudly on an invalid event', async () => {
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, transport(200).t));
    await waitFor(() => expect(result.current.status).toBe('live'));
    act(() => FakeSource.last!.emit('journey', '{"root":"x"}'));
    expect(result.current.status).toBe('failed');
    expect(result.current.message).toContain('missing direction');
  });

  it('falls back to a plain request on a failed event', async () => {
    const { t, calls } = transport(200, 404);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await waitFor(() => expect(result.current.status).toBe('live'));
    const es = FakeSource.last!;
    act(() => es.emit('failed', failedEvent));
    expect(es.closed).toBe(true);
    await waitFor(() => expect(result.current.status).toBe('missing'));
    expect(calls.n).toBe(2);
  });

  it('falls back when the server refuses the stream, keeping the journey when that fails too', async () => {
    const { t, calls } = transport(200, 500);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await waitFor(() => expect(result.current.status).toBe('live'));
    const es = FakeSource.last!;
    es.readyState = 2;
    act(() => es.onerror?.());
    await waitFor(() => expect(calls.n).toBe(2));
    await waitFor(() => expect(result.current.status).toBe('reconnecting'));
    expect(result.current.journey?.hops).toHaveLength(9);
    expect(result.current.message).toBeUndefined();
    expect(es.closed).toBe(true);
  });

  it('reports a hop gone missing while the stream was refused', async () => {
    const { t } = transport(200, 404);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await waitFor(() => expect(result.current.status).toBe('live'));
    const es = FakeSource.last!;
    es.readyState = 2;
    act(() => es.onerror?.());
    await waitFor(() => expect(result.current.status).toBe('missing'));
  });

  it('starts again when the fallback finds the journey', async () => {
    const { t } = transport(200, 200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await waitFor(() => expect(result.current.status).toBe('live'));
    const first = FakeSource.last!;
    act(() => first.emit('failed', failedEvent));
    await waitFor(() => expect(FakeSource.all).toHaveLength(2));
    expect(first.closed).toBe(true);
    expect(FakeSource.all[1]!.closed).toBe(false);
    expect(result.current.status).toBe('live');
  });
});

describe('useJourney, when every connect is refused', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());
  const flush = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const refuse = async () => {
    const es = FakeSource.last!;
    es.readyState = 2;
    act(() => es.onerror?.());
    await flush();
  };

  it('asks again at once, then backs off', async () => {
    const { t, calls } = transport(200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    expect([calls.n, FakeSource.all.length]).toEqual([1, 1]);
    await refuse();
    expect([calls.n, FakeSource.all.length]).toEqual([2, 2]);
    await refuse();
    expect(calls.n).toBe(2);
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.journey?.hops).toHaveLength(9);
    await flush(2999);
    expect(calls.n).toBe(2);
    await flush(1);
    expect([calls.n, FakeSource.all.length]).toEqual([3, 3]);
    expect(result.current.status).toBe('reconnecting');
    await refuse();
    await flush(5999);
    expect(calls.n).toBe(3);
    await flush(1);
    expect(calls.n).toBe(4);
    // Doubling on to 24 s, then held at 30 s.
    for (const [wait, n] of [[12000, 5], [24000, 6], [30000, 7], [30000, 8]] as const) {
      await refuse();
      await flush(wait - 1);
      expect(calls.n, `before ${wait} ms`).toBe(n - 1);
      await flush(1);
      expect(calls.n, `after ${wait} ms`).toBe(n);
    }
  });

  it('keeps backing off while the plain request fails as well', async () => {
    // A proxy in front of a restarting server: the stream is refused and
    // the plain request answers 502, then the server is back.
    const { t, calls } = transport(200, 502, 502, 502, 200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    expect(calls.n).toBe(2);
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.journey?.hops).toHaveLength(9);
    for (const [wait, n] of [[3000, 3], [6000, 4]] as const) {
      await flush(wait - 1);
      expect(calls.n, `before ${wait} ms`).toBe(n - 1);
      await flush(1);
      expect(calls.n, `after ${wait} ms`).toBe(n);
      expect(result.current.status).toBe('reconnecting');
      expect(result.current.journey?.hops).toHaveLength(9);
    }
    await flush(12000);
    expect(calls.n).toBe(5);
    expect(FakeSource.all).toHaveLength(2);
    expect(FakeSource.last!.closed).toBe(false);
    act(() => FakeSource.last!.emit('journey', body));
    expect(result.current.status).toBe('live');
  });

  // The fetch answers each call with the next reply; the last one repeats.
  // A reply is a status, a 200 with that body, a thrown error, a 200 whose
  // body is cut off, or never.
  type Reply = number | { body: string } | 'down' | 'cut' | 'never';
  const replies = (...rs: Reply[]) => {
    const calls = { n: 0 };
    const t: Transport = {
      fetch: (async () => {
        const r = rs[Math.min(calls.n, rs.length - 1)]!;
        calls.n++;
        if (r === 'down') throw new TypeError('Failed to fetch');
        if (r === 'never') return new Promise<Response>(() => {});
        if (r === 'cut') return new Response(new ReadableStream({ start: (c) => c.error(new TypeError('network error')) }), { status: 200 });
        if (typeof r === 'number') return new Response(r === 200 ? body : '{"error":"boom"}', { status: r });
        return new Response(r.body, { status: 200 });
      }) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource,
    };
    return { t, calls };
  };

  it('reads reconnecting while the first plain request is out', async () => {
    const { t, calls } = replies(200, 'never');
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    await flush(60000);
    expect(calls.n).toBe(2);
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.journey?.hops).toHaveLength(9);
  });

  it('backs off when the plain request gets no answer or a cut one, and reports one it cannot read', async () => {
    const { t, calls } = replies(200, 'down', 'cut', { body: '{"root":"x"}' });
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    expect(calls.n).toBe(2);
    expect(result.current.status).toBe('reconnecting');
    await flush(3000);
    expect(calls.n).toBe(3);
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.journey?.hops).toHaveLength(9);
    await flush(6000);
    expect(calls.n).toBe(4);
    expect(result.current.status).toBe('failed');
    expect(result.current.message).toContain('missing direction');
    await flush(120000);
    expect(calls.n).toBe(4);
  });

  it('reports the answer after a failed event, even once the stream was refused', async () => {
    const { t, calls } = replies(200, 200, 500);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    expect([calls.n, FakeSource.all.length]).toEqual([2, 2]);
    // As the server does: the journey on connect, then the failed event.
    act(() => FakeSource.last!.emit('journey', body));
    act(() => FakeSource.last!.emit('failed', failedEvent));
    await flush();
    expect(calls.n).toBe(3);
    expect(result.current.status).toBe('failed');
    expect(result.current.message).toBe('the server answered 500');
    await flush(120000);
    expect(calls.n).toBe(3);
  });

  it('counts again from the first event', async () => {
    const { t, calls } = transport(200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    await refuse();
    await flush(3000);
    expect(calls.n).toBe(3);
    act(() => FakeSource.last!.emit('journey', body));
    expect(result.current.status).toBe('live');
    await refuse();
    expect(calls.n).toBe(4);
  });

  it('stops waiting when the view goes', async () => {
    const { t, calls } = transport(200);
    const { unmount } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    await refuse();
    await refuse();
    unmount();
    await flush(30000);
    expect(calls.n).toBe(2);
  });
});
