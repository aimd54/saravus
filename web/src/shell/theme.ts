// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

export type Theme = 'dark' | 'light';

const KEY = 'saravus.theme';

function storage(): Storage | undefined {
  try { return localStorage; } catch { return undefined; }
}

/** Dark is the default; light only when the person chose it. */
export function initialTheme(s: Storage | undefined = storage()): Theme {
  try { return s?.getItem(KEY) === 'light' ? 'light' : 'dark'; } catch { return 'dark'; }
}

export function applyTheme(t: Theme) {
  document.documentElement.dataset.theme = t;
  try { storage()?.setItem(KEY, t); } catch { /* storage unavailable */ }
}
