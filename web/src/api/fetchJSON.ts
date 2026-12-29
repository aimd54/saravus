// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { logIn } from './session';

/** Why a request failed: no answer came, or it was cut off; the server
 *  answered with an error; or the answer was not what the decoder
 *  accepts. */
export type FailureCause = 'network' | 'server' | 'decode';

/** at is the server's time when it answered. */
export type Fetched<T> =
  | { status: 'ok'; value: T; at?: Date }
  | { status: 'missing' }
  | { status: 'unavailable'; message: string }
  | { status: 'failed'; message: string; cause: FailureCause };

const failed = (cause: FailureCause, e: unknown) =>
  ({ status: 'failed', cause, message: e instanceof Error ? e.message : String(e) }) as const;

const left = () => new Promise<never>(() => {});

/** Asks for url and decodes the answer; expired means there is no session.
 *  In a browser that logged out, the page leaves instead and the promise
 *  never settles: nothing of that person's may stay on screen. */
export async function ask<T>(url: string, decode: (v: unknown) => T, f: typeof fetch = fetch): Promise<Fetched<T> | { status: 'expired' }> {
  let text: string;
  let at: Date | undefined;
  try {
    const res = await f(url, { headers: { Accept: 'application/json' } });
    if (res.status === 401) {
      const said = (await res.json().catch(() => null)) as { loggedOut?: unknown } | null;
      if (said?.loggedOut !== true) return { status: 'expired' };
      logIn();
      return await left();
    }
    if (res.status === 404) return { status: 'missing' };
    if (res.status === 503) {
      // The server says with a JSON error that the store or the identity
      // provider cannot be reached; a proxy's 503 has none and stays a failed request.
      const text = await res.text();
      try {
        const b = JSON.parse(text) as { error?: unknown };
        if (typeof b.error === 'string') return { status: 'unavailable', message: b.error };
      } catch { /* not the server's answer */ }
      return { status: 'failed', cause: 'server', message: 'the server answered 503' };
    }
    if (!res.ok) return { status: 'failed', cause: 'server', message: `the server answered ${res.status}` };
    // Read whole before it is parsed: a body cut off on the way is a
    // lost answer, not a wrong one.
    text = await res.text();
    const date = res.headers.get('Date');
    if (date) at = new Date(date);
  } catch (e) {
    return failed('network', e);
  }
  try {
    return { status: 'ok', value: decode(JSON.parse(text)), at };
  } catch (e) {
    return failed('decode', e);
  }
}

/** Asks as ask does. Without a session the browser leaves to log in, and
 *  the promise never settles: the page stays as it is until then. */
export async function fetchJSON<T>(url: string, decode: (v: unknown) => T, f: typeof fetch = fetch): Promise<Fetched<T>> {
  const r = await ask(url, decode, f);
  if (r.status !== 'expired') return r;
  logIn();
  return left();
}
