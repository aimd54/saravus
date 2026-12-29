// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { browser } from './session';
import { useMe } from './useMe';

afterEach(() => vi.restoreAllMocks());

const shown = (persisted: boolean) => window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted }));

it('reloads a page the browser kept, beside a login', async () => {
  const reload = vi.spyOn(browser, 'reload').mockImplementation(() => {});
  const f = (async () => new Response('{"name":"alice","teams":[],"admin":true}')) as typeof fetch;
  const { result } = renderHook(() => useMe(f));
  await waitFor(() => expect(result.current?.name).toBe('alice'));
  shown(false);
  expect(reload).not.toHaveBeenCalled();
  shown(true);
  expect(reload).toHaveBeenCalledOnce();
});

it('leaves it as it is without a login', async () => {
  const reload = vi.spyOn(browser, 'reload').mockImplementation(() => {});
  const f = vi.fn(async () => new Response('', { status: 404 }));
  renderHook(() => useMe(f as typeof fetch));
  await waitFor(() => expect(f).toHaveBeenCalled());
  shown(true);
  expect(reload).not.toHaveBeenCalled();
});

it('leaves when another tab of this browser logs out, whatever the page shows', async () => {
  const go = vi.spyOn(browser, 'go').mockImplementation(() => {});
  const { unmount } = renderHook(() => useMe((async () => new Response('', { status: 503 })) as typeof fetch));
  const other = new BroadcastChannel('saravus.logout');
  other.postMessage(null);
  await vi.waitFor(() => expect(go).toHaveBeenCalledWith('/auth/login?return=%2F'));
  unmount();
  other.close();
  go.mockRestore();
});
