// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { afterEach, expect, it, vi } from 'vitest';
import { fetchJSON } from './fetchJSON';
import { browser, logOut, onLogOut } from './session';

afterEach(() => {
  vi.restoreAllMocks();
  browser.leaving = false;
  history.replaceState(null, '', '/');
});

it('leaves to log in on a 401, to come back to the same page, and settles nothing', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  history.replaceState(null, '', '/journey/a?depth=5&open=b,c');
  const settled = vi.fn();
  void fetchJSON('/x', (v) => v, (async () => new Response('{"error":"log in first"}', { status: 401 })) as typeof fetch).then(settled);
  await vi.waitFor(() => expect(go).toHaveBeenCalledOnce());
  const to = new URL(go.mock.calls[0]![0], 'https://saravus.internal');
  expect(to.pathname).toBe('/auth/login');
  expect(to.searchParams.get('return')).toBe('/journey/a?depth=5&open=b,c');
  await new Promise((r) => setTimeout(r, 10));
  expect(settled).not.toHaveBeenCalled();
});

it('logs out with a POST and goes where the server says', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  const f = vi.fn(async () => new Response('{"next":"https://sso.internal/logout"}'));
  expect(await logOut(f as typeof fetch)).toBe(true);
  expect(f).toHaveBeenCalledWith('/auth/logout', { method: 'POST' });
  expect(go).toHaveBeenCalledWith('https://sso.internal/logout');
});

it('stays when the logout is refused or lost', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  expect(await logOut((async () => new Response('', { status: 403 })) as typeof fetch)).toBe(false);
  expect(await logOut((async () => { throw new TypeError('Failed to fetch'); }) as typeof fetch)).toBe(false);
  expect(go).not.toHaveBeenCalled();
});

const refused = (async () => new Response('{"error":"log in first"}', { status: 401 })) as typeof fetch;

it('does not go to log in while it logs out', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  await logOut((async () => {
    void fetchJSON('/x', (v) => v, refused);
    await new Promise((r) => setTimeout(r, 10));
    return new Response('{"next":"https://sso.internal/logout"}');
  }) as typeof fetch);
  void fetchJSON('/x', (v) => v, refused);
  await new Promise((r) => setTimeout(r, 10));
  expect(go.mock.calls).toEqual([['https://sso.internal/logout']]);
});

it('goes to log in after a logout that failed, when a request asked for it meanwhile', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  await logOut((async () => {
    void fetchJSON('/x', (v) => v, refused);
    await new Promise((r) => setTimeout(r, 10));
    return new Response('', { status: 502 });
  }) as typeof fetch);
  expect(go.mock.calls).toEqual([['/auth/login?return=%2F']]);
});

it('tells the other tabs of a logout that succeeded, and of no other', async () => {
  vi.spyOn(browser, 'go').mockImplementation(() => {});
  const told = vi.fn();
  const stop = onLogOut(told);
  await logOut((async () => new Response('', { status: 403 })) as typeof fetch);
  await new Promise((r) => setTimeout(r, 20));
  expect(told).not.toHaveBeenCalled();
  await logOut((async () => new Response('{"next":"/auth/logged-out"}')) as typeof fetch);
  await vi.waitFor(() => expect(told).toHaveBeenCalledOnce());
  stop();
});
