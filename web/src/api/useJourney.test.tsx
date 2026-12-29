// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { decodeJourney } from './decode';
import { browser } from './session';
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
    expect(es.url).toBe('/api/v1/journeys/daily-revenue-dashboard/live?direction=upstream&depth=5&changes=1&marks=1');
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

  it('asks for the boxes to open, on the request and on the stream', async () => {
    const asked: string[] = [];
    const { t } = transport(200);
    const over: Transport = { ...t, fetch: ((url: string) => { asked.push(url); return t.fetch(url); }) as typeof fetch };
    const { result, rerender } = renderHook(({ through }) => useJourney('x', 'upstream', 5, over, through), { initialProps: { through: ['upstream:team-a', 'downstream:b&c'] } });
    await waitFor(() => expect(result.current.status).toBe('live'));
    const q = '?direction=upstream&depth=5&through=upstream%3Ateam-a&through=downstream%3Ab%26c';
    expect(asked).toEqual([`/api/v1/journeys/x${q}&marks=1`]);
    expect(FakeSource.last!.url).toBe(`/api/v1/journeys/x/live${q}&changes=1&marks=1`);
    // The same boxes in a new list ask nothing; another list asks again.
    rerender({ through: ['upstream:team-a', 'downstream:b&c'] });
    expect(asked).toHaveLength(1);
    rerender({ through: [] });
    expect(result.current.status).toBe('loading');
    await waitFor(() => expect(asked).toEqual([`/api/v1/journeys/x${q}&marks=1`, '/api/v1/journeys/x?direction=upstream&depth=5&marks=1']));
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

const aliveEvent = (every: number) => JSON.stringify({ at: '2026-11-05T02:40:00Z', everySeconds: every });

describe('useJourney, when the stream goes quiet', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());
  const flush = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

  // The first request answers; every later one hangs, as a stopped server
  // leaves a request unanswered.
  const thenHang = () => {
    const calls = { n: 0 };
    const t: Transport = {
      fetch: (() => {
        calls.n++;
        return calls.n === 1 ? Promise.resolve(new Response(body)) : new Promise<Response>(() => {});
      }) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource,
    };
    return { t, calls };
  };

  it('reads reconnecting after 25 s of silence before any alive event, and asks again', async () => {
    const { t, calls } = thenHang();
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    expect(result.current.status).toBe('live');
    const first = FakeSource.last!;
    await flush(24_999);
    expect(result.current.status).toBe('live');
    expect(first.closed).toBe(false);
    await flush(1);
    expect(result.current.status).toBe('reconnecting');
    expect(first.closed).toBe(true);
    expect(calls.n).toBe(2);
    expect(result.current.journey?.hops).toHaveLength(9);
  });

  it('stays live while alive events come, and uses their interval', async () => {
    const { t } = thenHang();
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    const es = FakeSource.last!;
    for (let i = 0; i < 20; i++) {
      act(() => es.emit('alive', aliveEvent(2)));
      await flush(2000);
      expect(result.current.status, `after ${(i + 1) * 2} s`).toBe('live');
    }
    // Silent from here: 2.5 intervals of 2 s.
    await flush(2999);
    expect(result.current.status).toBe('live');
    await flush(2001);
    expect(result.current.status).toBe('reconnecting');
    expect(es.closed).toBe(true);
  });

  it('a journey event counts as hearing from the stream', async () => {
    const { t } = thenHang();
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    const es = FakeSource.last!;
    await flush(20_000);
    act(() => es.emit('journey', body));
    await flush(20_000);
    expect(result.current.status).toBe('live');
  });

  // A stream that never delivers while plain requests answer, as behind a
  // proxy that holds streams back, is not live: the view stays
  // reconnecting until the stream itself sends a journey.
  it('stays reconnecting while plain requests answer and the stream says nothing', async () => {
    const { t, calls } = transport(200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    expect(result.current.status).toBe('live');
    await flush(25_000);
    for (let s = 25; s <= 120; s += 5) {
      expect(result.current.status, `at ${s} s`).toBe('reconnecting');
      await flush(5000);
    }
    expect(result.current.journey?.hops).toHaveLength(9);
    // Silences of 25 s, each followed by a wait that grows: requests at
    // 0, 25, 53, 84 and 121 s.
    expect(calls.n).toBe(5);
    act(() => FakeSource.last!.emit('journey', body));
    expect(result.current.status).toBe('live');
  });

  it('fails loudly on an alive event it cannot read', async () => {
    const { t } = thenHang();
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    act(() => FakeSource.last!.emit('alive', '{"at":"x"}'));
    expect(result.current.status).toBe('failed');
    expect(FakeSource.last!.closed).toBe(true);
  });
});

describe('useJourney, when the store cannot be reached', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());
  const flush = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const storeDown = '{"error":"the store cannot be reached","status":503}';

  // Answers in turn: 200 with the journey, 503 with the store's error.
  const answers = (...codes: (200 | 503)[]) => {
    const calls = { n: 0 };
    const t: Transport = {
      fetch: (async () => {
        const code = codes[Math.min(calls.n, codes.length - 1)]!;
        calls.n++;
        return code === 200 ? new Response(body) : new Response('{"error":"the store cannot be reached"}', { status: 503 });
      }) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource,
    };
    return { t, calls };
  };

  it('says so with no journey to keep', async () => {
    const { t } = answers(503);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    expect(result.current.status).toBe('unavailable');
    expect(result.current.journey).toBeUndefined();
    expect(result.current.message).toBe('the store cannot be reached');
  });

  it('keeps the journey, asks again on the refusal schedule, and recovers', async () => {
    const { t, calls } = answers(200, 503, 503, 200);
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, t));
    await flush();
    expect(result.current.status).toBe('live');
    act(() => FakeSource.last!.emit('failed', storeDown));
    await flush();
    // The fallback's request, and one more at once.
    expect(calls.n).toBe(3);
    expect(result.current.status).toBe('unavailable');
    expect(result.current.journey?.hops).toHaveLength(9);
    await flush(2999);
    expect(calls.n).toBe(3);
    await flush(1);
    expect(calls.n).toBe(4);
    expect(result.current.status).toBe('reconnecting');
    act(() => FakeSource.last!.emit('journey', body));
    expect(result.current.status).toBe('live');
  });
});

describe('useJourney, when the session ends', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    browser.leaving = false;
  });
  // The first request is answered with the journey, the later ones with a 401.
  const ending = (refusal: string): Transport => {
    let n = 0;
    return {
      fetch: (async () => (n++ === 0 ? new Response(body) : new Response(refusal, { status: 401 }))) as typeof fetch,
      EventSource: FakeSource as unknown as typeof EventSource,
    };
  };
  const ranOut = '{"error":"log in first"}';
  const open = async (t: Transport) => {
    const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
    const seen: string[] = [];
    const { result } = renderHook(() => {
      const live = useJourney('daily-revenue-dashboard', 'upstream', 5, t);
      seen.push(live.status);
      return live;
    });
    await waitFor(() => expect(result.current.status).toBe('live'));
    return { go, seen, result };
  };

  it('keeps the journey as expired, and never reads as a lost connection', async () => {
    const { go, seen, result } = await open(ending(ranOut));
    act(() => FakeSource.last!.emit('failed', '{"error":"log in first","status":401}'));
    await waitFor(() => expect(result.current.status).toBe('expired'));
    expect(result.current.journey?.hops).toHaveLength(9);
    expect(seen).not.toContain('reconnecting');
    expect(go).not.toHaveBeenCalled();
    expect(FakeSource.all).toHaveLength(1);
    expect(FakeSource.last!.closed).toBe(true);
  });

  it('asks nothing more once expired', async () => {
    const t = ending(ranOut);
    const f = vi.spyOn(t, 'fetch');
    const { result } = await open(t);
    vi.useFakeTimers();
    try {
      act(() => FakeSource.last!.emit('failed', '{"error":"log in first","status":401}'));
      await act(async () => { await vi.advanceTimersByTimeAsync(120_000); });
      expect(result.current.status).toBe('expired');
      expect(f).toHaveBeenCalledTimes(2);
      expect(FakeSource.all).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('reads expired when the server is back without the session', async () => {
    const { go, result } = await open(ending(ranOut));
    const es = FakeSource.last!;
    act(() => es.onerror?.());
    expect(result.current.status).toBe('reconnecting');
    es.readyState = 2;
    act(() => es.onerror?.());
    await waitFor(() => expect(result.current.status).toBe('expired'));
    expect(go).not.toHaveBeenCalled();
  });

  it('leaves to log in when no journey is on screen', async () => {
    const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
    const { result } = renderHook(() => useJourney('daily-revenue-dashboard', 'upstream', 5, transport(401).t));
    await waitFor(() => expect(go).toHaveBeenCalledOnce());
    expect(result.current.status).toBe('loading');
  });

  it('leaves after a logout in another tab', async () => {
    const { go, seen } = await open(ending('{"error":"log in first","loggedOut":true}'));
    act(() => FakeSource.last!.emit('failed', '{"error":"log in first","status":401}'));
    await waitFor(() => expect(go).toHaveBeenCalledOnce());
    expect(go.mock.calls[0]![0]).toMatch(/^\/auth\/login\?return=/);
    expect(seen).not.toContain('expired');
  });

  it('does not say expired while this tab logs out', async () => {
    const { go, seen } = await open(ending(ranOut));
    browser.leaving = true;
    act(() => FakeSource.last!.emit('failed', '{"error":"log in first","status":401}'));
    await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
    expect(seen).not.toContain('expired');
    expect(go).not.toHaveBeenCalled();
  });
});

describe('changes', () => {
  const doc = JSON.parse(readFileSync(join(__dirname, '../../../internal/journey/testdata/changes.json'), 'utf8')) as { from: unknown; changes: unknown[]; to: unknown };
  const open = async () => {
    const { t, calls } = transport(200);
    const hook = renderHook(() => useJourney('out', 'upstream', 3, t));
    await waitFor(() => expect(hook.result.current.status).toBe('live'));
    return { ...hook, calls, es: FakeSource.last! };
  };
  const send = (es: FakeSource, type: string, v: unknown) => act(() => es.emit(type, JSON.stringify(v)));

  it('shows the journey they make, and counts each as a refresh', async () => {
    const { result, es, calls } = await open();
    send(es, 'journey', doc.from);
    for (const c of doc.changes) send(es, 'change', c);
    expect(result.current.journey).toEqual(decodeJourney(doc.to));
    expect(result.current.refreshes).toBe(3);
    expect(calls.n).toBe(1);
  });

  it.each([
    ['one was missed', (es: FakeSource) => { send(es, 'journey', doc.from); send(es, 'change', doc.changes[1]); }],
    ['none can follow yet', (es: FakeSource) => { send(es, 'change', doc.changes[0]); }],
    ['the connection was another', (es: FakeSource) => { send(es, 'journey', doc.from); act(() => es.onerror?.()); send(es, 'change', doc.changes[0]); }],
  ])('asks for the journey again when %s', async (_, events) => {
    const { result, es, calls } = await open();
    events(es);
    expect(es.closed).toBe(true);
    await waitFor(() => expect(calls.n).toBe(2));
    await waitFor(() => expect(FakeSource.last).not.toBe(es));
    expect(result.current.journey?.root).toBe('daily-revenue-dashboard');
  });

  it('fails loudly on one it cannot read', async () => {
    const { result, es } = await open();
    send(es, 'journey', doc.from);
    send(es, 'change', { after: 0 });
    expect(result.current.status).toBe('failed');
  });
});
