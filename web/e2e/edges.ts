// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import type { Page } from '@playwright/test';

// The edges with a point more than half a pixel inside a card that is not one
// of their two, in the canvas's own pixels, and how many edges were looked at.
export const passing = (page: Page) => page.evaluate(() => {
  const cards = [...document.querySelectorAll<HTMLElement>('.react-flow__node')].map((el) => {
    const at = new DOMMatrixReadOnly(getComputedStyle(el).transform);
    return { id: el.dataset.id!, left: at.e, top: at.f, right: at.e + el.offsetWidth, bottom: at.f + el.offsetHeight };
  });
  const edges = [...document.querySelectorAll('.react-flow__edge')];
  const found = edges.flatMap((edge) => {
    const id = edge.getAttribute('data-id')!;
    const others = cards.filter((c) => !id.split('>').includes(c.id));
    const line = edge.querySelector<SVGPathElement>('.sv-edge-line')!;
    const length = line.getTotalLength();
    const behind = new Set<string>();
    for (let at = 0; at <= length; at += 2) {
      const p = line.getPointAtLength(at);
      for (const c of others) if (p.x > c.left + 0.5 && p.x < c.right - 0.5 && p.y > c.top + 0.5 && p.y < c.bottom - 0.5) behind.add(`${id} behind ${c.id}`);
    }
    return [...behind];
  });
  return { edges: edges.length, cards: cards.length, found };
});
