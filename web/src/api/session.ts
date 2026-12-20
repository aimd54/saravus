// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

/** Where the browser goes, in one object so that tests can watch it. */
export const browser = { go: (url: string) => location.assign(url) };

/** Leaves to log in and come back to this page. */
export function logIn() {
  browser.go(`/auth/login?${new URLSearchParams({ return: location.pathname + location.search })}`);
}

/** Ends the session, then leaves for the page that ends the provider's. It
 *  reports whether the server ended it. */
export async function logOut(f: typeof fetch = fetch): Promise<boolean> {
  try {
    const res = await f('/auth/logout', { method: 'POST' });
    if (!res.ok) return false;
    const { next } = (await res.json()) as { next: string };
    browser.go(next);
    return true;
  } catch {
    return false;
  }
}
