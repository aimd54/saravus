// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Silhouettes: one SVG path per role, so state
// outlines, the selection ring and the at-risk ring follow the shape.

import type { Role } from '../api/types';

export const CARD = { width: 148, height: 64 } as const;
export const UNFOLDED = { width: 420, height: 448 } as const;

export interface Size { width: number; height: number }
/** The sizes of a card that does not open as a hop's does. */
export interface Sizes { closed: Size; open: Size }

/** A closed group. */
export const GROUP = { width: 212, height: 104 } as const;
/** An open one shows its members a page at a time, in rows. */
export const PAGE = 20;
export const COLUMNS = 4;
export const FRAME = { gap: 14, side: 16, head: 66, foot: 16 } as const;

/** The size of an open group. It depends on the number of its members alone, so
 *  turning a page moves nothing. */
export function frameSize(members: number): Size {
  const along = (n: number, card: number) => n * card + (n - 1) * FRAME.gap;
  const rows = Math.ceil(Math.min(PAGE, members) / COLUMNS);
  return { width: along(COLUMNS, CARD.width) + 2 * FRAME.side, height: FRAME.head + along(rows, CARD.height) + FRAME.foot };
}

export const rrect = (x: number, y: number, w: number, h: number, r: number) =>
  `M${x + r},${y} H${x + w - r} A${r},${r} 0 0 1 ${x + w},${y + r} V${y + h - r} ` +
  `A${r},${r} 0 0 1 ${x + w - r},${y + h} H${x + r} A${r},${r} 0 0 1 ${x},${y + h - r} ` +
  `V${y + r} A${r},${r} 0 0 1 ${x + r},${y} Z`;

const NOTCH = 9;
const POINT = 12;

/** How far a card of this height has unfolded: 0 compact, 1 unfolded. It
 *  flattens a job's notch and point through the tween. */
export const flatness = (height: number) =>
  Math.min(1, Math.max(0, (height - CARD.height) / (UNFOLDED.height - CARD.height)));

/** The notch and the point span the middle 64 pixels, where edges attach,
 *  so a compact card is exactly a chevron. They shrink as the card unfolds
 *  and an unfolded card has straight sides: on a tall side they would read
 *  as a dent and a bump. */
export function chevron(x: number, y: number, w: number, h: number, flat = 0) {
  const c = y + h / 2;
  const s = Math.min(h / 2, 32);
  const a = c - s;
  const b = c + s;
  const shoulder = x + w - POINT * (1 - flat);
  return `M${x},${y} H${shoulder} V${a} L${x + w},${c} L${shoulder},${b} V${y + h} H${x} V${b} L${x + NOTCH * (1 - flat)},${c} L${x},${a} Z`;
}

/** Between the end of an edge and the deepest point of a job's notch: room
 *  for the arrowhead's tip and the widest outline. */
const NOTCH_GAP = 4;

/** Between the end of an edge and the side of a collapsed box: room for the
 *  arrowhead's tip and the outline. */
const BOX_GAP = 3;

/** How far inside the card's left side an edge ends: in a job's notch,
 *  short of its outline, before a collapsed box, else on the side. */
export function entryInset(role: Role, flat: number) {
  if (role === 'job') return (NOTCH - NOTCH_GAP) * (1 - flat);
  return role === 'collapsed' ? -BOX_GAP : 0;
}

/** How far inside the left side of a card of this height an edge ends. An open
 *  group has straight sides; a closed one has its role's, at their full depth. */
export function entryOf({ role, sizes }: { role: Role; sizes?: Sizes }, height: number) {
  if (!sizes) return entryInset(role, flatness(height));
  return height > sizes.closed.height ? 0 : entryInset(role, 0);
}

/** The straight run that ends every edge into a job: the edges meet outside
 *  the notch and enter it as one line, longer than the arrowhead. */
export const NOTCH_RUN = 12;

/** A page with its top-right corner folded. */
export const dogear = (x: number, y: number, w: number, h: number) =>
  `M${x + 7},${y} H${x + w - 13} L${x + w},${y + 13} V${y + h - 7} A7,7 0 0 1 ${x + w - 7},${y + h} ` +
  `H${x + 7} A7,7 0 0 1 ${x},${y + h - 7} V${y + 7} A7,7 0 0 1 ${x + 7},${y} Z`;

export function silhouette(role: Role, x: number, y: number, w: number, h: number, flat = 0) {
  if (role === 'job') return chevron(x, y, w, h, flat);
  if (role === 'dashboard') return dogear(x, y, w, h);
  return rrect(x, y, w, h, role === 'collapsed' ? 2 : 9);
}

/** The fold's crease on a dashboard. */
export const foldCorner = (w: number) => `M${w - 13},0 V13 H${w}`;

/** Text insets; a job's notch and point take room on both sides. */
export const padding = (role: Role) => (role === 'job' ? { left: 15, right: 14 } : { left: 10, right: 9 });
