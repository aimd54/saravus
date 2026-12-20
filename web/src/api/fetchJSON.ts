// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { logIn } from './session';

/** Why a request failed: no answer came, or it was cut off; the server
 *  answered with an error; or the answer was not what the decoder
 *  accepts. */
export type FailureCause = 'network' | 'server' | 'decode';

export type Fetched<T> =
  | { status: 'ok'; value: T }
  | { status: 'missing' }
  | { status: 'unavailable'; message: string }
  | { status: 'failed'; message: string; cause: FailureCause };

const failed = (cause: FailureCause, e: unknown) =>
  ({ status: 'failed', cause, message: e instanceof Error ? e.message : String(e) }) as const;

/** Asks for url and decodes the answer. On a 401 the browser leaves to log
 *  in, and the promise never settles: the page stays as it is until then. */
export async function fetchJSON<T>(url: string, decode: (v: unknown) => T, f: typeof fetch = fetch): Promise<Fetched<T>> {
  let text: string;
  try {
    const res = await f(url, { headers: { Accept: 'application/json' } });
    if (res.status === 401) {
      logIn();
      return await new Promise<never>(() => {});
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
  } catch (e) {
    return failed('network', e);
  }
  try {
    return { status: 'ok', value: decode(JSON.parse(text)) };
  } catch (e) {
    return failed('decode', e);
  }
}
