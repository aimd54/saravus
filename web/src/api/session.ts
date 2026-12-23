// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

/** Where the browser goes, in one object so that tests can watch it.
 *  leaving is true from a logout on, unless it fails. */
export const browser = { go: (url: string) => location.assign(url), reload: () => location.reload(), leaving: false };

let wanted = false;

/** Where a person logs in and comes back to this page, its unfolded cards
 *  included. */
export const loginHref = () => `/auth/login?${new URLSearchParams({ return: location.pathname + location.search })}`;

/** Leaves to log in and come back to this page. During a logout it waits:
 *  it would replace the way to the provider's logout. */
export function logIn() {
  if (browser.leaving) {
    wanted = true;
    return;
  }
  browser.go(loginHref());
}

/** Ends the session, then leaves for the page that ends the provider's. It
 *  reports whether the server ended it. */
export async function logOut(f: typeof fetch = fetch): Promise<boolean> {
  browser.leaving = true;
  wanted = false;
  try {
    const res = await f('/auth/logout', { method: 'POST' });
    if (!res.ok) return stay();
    const { next } = (await res.json()) as { next: string };
    browser.go(next);
    return true;
  } catch {
    return stay();
  }
}

function stay(): false {
  browser.leaving = false;
  if (wanted) logIn();
  return false;
}
