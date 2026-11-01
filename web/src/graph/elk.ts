// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import ELK from 'elkjs/lib/elk-api.js';
import workerUrl from 'elkjs/lib/elk-worker.min.js?url';
import { elkEngine, type LayoutEngine } from './layout';

/** ELK in a web worker, so a layout never blocks the page. */
export function browserEngine(): LayoutEngine {
  return elkEngine(new ELK({ workerFactory: () => new Worker(workerUrl) }));
}
