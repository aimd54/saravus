// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { View } from './pan';

/** The canvas's zoom and pan as a person left for full history, and where
 *  the root stood then. The canvas closes for that page, and a new one
 *  would fit the journey to the window again. */
export interface SavedView { view: View; root: { x: number; y: number } }

let kept: { key: string; saved: SavedView } | undefined;

export function rememberView(key: string, saved: SavedView) {
  kept = { key, saved };
}

export function recallView(key: string | undefined): SavedView | undefined {
  return kept?.key === key ? kept?.saved : undefined;
}

export function forgetView() {
  kept = undefined;
}

/** The saved view for a new layout. The frame on screen had been moved by
 *  the anchoring rule and a layout from scratch has not, so the view moves
 *  by the difference, which keeps every card at its place on screen. */
export function restoredView({ view, root }: SavedView, now: { x: number; y: number }): View {
  return { x: view.x + (root.x - now.x) * view.zoom, y: view.y + (root.y - now.y) * view.zoom, zoom: view.zoom };
}
