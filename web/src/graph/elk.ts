// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import ELK from 'elkjs/lib/elk-api.js';
import workerUrl from 'elkjs/lib/elk-worker.min.js?url';
import { elkEngine, type LayoutEngine } from './layout';

/** ELK in a web worker, so a layout never blocks the page. ELK listens only
 *  for the worker's messages, so one that fails to load would leave every
 *  layout waiting: its error fails them instead, this one and any after it,
 *  until the page is loaded again. */
export function browserEngine(): LayoutEngine {
  let fail: (e: Error) => void = () => {};
  const failed = new Promise<never>((_, reject) => { fail = reject; });
  failed.catch(() => {});
  const engine = elkEngine(new ELK({
    workerFactory: () => {
      const w = new Worker(workerUrl);
      w.addEventListener('error', (e) => fail(new Error(`${e.message || 'the layout worker did not load'}; reload the page to try again`)));
      return w;
    },
  }));
  return (nodes, edges) => Promise.race([engine(nodes, edges), failed]);
}
