// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

/** Why a request failed: no answer came, the server answered with an
 *  error, or the answer was not what the decoder accepts. */
export type FailureCause = 'network' | 'server' | 'decode';

export type Fetched<T> =
  | { status: 'ok'; value: T }
  | { status: 'missing' }
  | { status: 'failed'; message: string; cause: FailureCause };

const failed = (cause: FailureCause, e: unknown) =>
  ({ status: 'failed', cause, message: e instanceof Error ? e.message : String(e) }) as const;

export async function fetchJSON<T>(url: string, decode: (v: unknown) => T, f: typeof fetch = fetch): Promise<Fetched<T>> {
  let res: Response;
  try {
    res = await f(url, { headers: { Accept: 'application/json' } });
  } catch (e) {
    return failed('network', e);
  }
  if (res.status === 404) return { status: 'missing' };
  if (!res.ok) return { status: 'failed', cause: 'server', message: `the server answered ${res.status}` };
  try {
    return { status: 'ok', value: decode(await res.json()) };
  } catch (e) {
    return failed('decode', e);
  }
}
