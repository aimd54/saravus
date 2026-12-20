// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';
import { decodeMe } from './decode';
import { fetchJSON } from './fetchJSON';
import type { Me } from './types';

/** Who is logged in; undefined on a server without a login, and until it
 *  answers. */
export function useMe(fetcher: typeof fetch = fetch): Me | undefined {
  const [me, setMe] = useState<Me>();
  useEffect(() => {
    void fetchJSON('/api/v1/me', decodeMe, fetcher).then((r) => { if (r.status === 'ok') setMe(r.value); });
  }, [fetcher]);
  return me;
}
