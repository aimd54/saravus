// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

export type Fetched<T> = { status: 'ok'; value: T } | { status: 'missing' } | { status: 'failed'; message: string };

export async function fetchJSON<T>(url: string, decode: (v: unknown) => T, f: typeof fetch = fetch): Promise<Fetched<T>> {
  try {
    const res = await f(url, { headers: { Accept: 'application/json' } });
    if (res.status === 404) return { status: 'missing' };
    if (!res.ok) return { status: 'failed', message: `the server answered ${res.status}` };
    return { status: 'ok', value: decode(await res.json()) };
  } catch (e) {
    return { status: 'failed', message: e instanceof Error ? e.message : String(e) };
  }
}
