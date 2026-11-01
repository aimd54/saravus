// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Silhouettes: one SVG path per role, so state
// outlines, the selection ring and the at-risk ring follow the shape.

import type { Role } from '../api/types';

export const CARD = { width: 148, height: 64 } as const;
export const UNFOLDED = { width: 420, height: 352 } as const;

export const rrect = (x: number, y: number, w: number, h: number, r: number) =>
  `M${x + r},${y} H${x + w - r} A${r},${r} 0 0 1 ${x + w},${y + r} V${y + h - r} ` +
  `A${r},${r} 0 0 1 ${x + w - r},${y + h} H${x + r} A${r},${r} 0 0 1 ${x},${y + h - r} ` +
  `V${y + r} A${r},${r} 0 0 1 ${x + r},${y} Z`;

/** The notch and the point span the middle 64 pixels, where edges attach,
 *  so a compact card is exactly a chevron and an unfolded one stays a
 *  straight card with a small point. */
export function chevron(x: number, y: number, w: number, h: number) {
  const c = y + h / 2;
  const s = Math.min(h / 2, 32);
  const a = c - s;
  const b = c + s;
  return `M${x},${y} H${x + w - 12} V${a} L${x + w},${c} L${x + w - 12},${b} V${y + h} H${x} V${b} L${x + 9},${c} L${x},${a} Z`;
}

/** A page with its top-right corner folded. */
export const dogear = (x: number, y: number, w: number, h: number) =>
  `M${x + 7},${y} H${x + w - 13} L${x + w},${y + 13} V${y + h - 7} A7,7 0 0 1 ${x + w - 7},${y + h} ` +
  `H${x + 7} A7,7 0 0 1 ${x},${y + h - 7} V${y + 7} A7,7 0 0 1 ${x + 7},${y} Z`;

export function silhouette(role: Role, x: number, y: number, w: number, h: number) {
  if (role === 'job') return chevron(x, y, w, h);
  if (role === 'dashboard') return dogear(x, y, w, h);
  return rrect(x, y, w, h, role === 'collapsed' ? 2 : 9);
}

/** The fold's crease on a dashboard. */
export const foldCorner = (w: number) => `M${w - 13},0 V13 H${w}`;

/** Text insets; a job's notch and point take room on both sides. */
export const padding = (role: Role) => (role === 'job' ? { left: 15, right: 14 } : { left: 10, right: 9 });
