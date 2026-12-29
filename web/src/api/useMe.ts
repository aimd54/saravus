// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useState } from 'react';
import { decodeMe } from './decode';
import { fetchJSON } from './fetchJSON';
import { browser, logIn, onLogOut } from './session';
import type { Me } from './types';

/** Who is logged in; undefined on a server without a login, and until it
 *  answers. */
export function useMe(fetcher: typeof fetch = fetch): Me | undefined {
  const [me, setMe] = useState<Me>();
  useEffect(() => {
    void fetchJSON('/api/v1/me', decodeMe, fetcher).then((r) => { if (r.status === 'ok') setMe(r.value); });
  }, [fetcher]);
  // A logout in another tab clears this one, whatever it shows.
  useEffect(() => onLogOut(logIn), []);
  // A page the browser kept for its Back button may be another person's.
  useEffect(() => {
    if (!me) return;
    const shown = (e: PageTransitionEvent) => { if (e.persisted) browser.reload(); };
    window.addEventListener('pageshow', shown);
    return () => window.removeEventListener('pageshow', shown);
  }, [me]);
  return me;
}
