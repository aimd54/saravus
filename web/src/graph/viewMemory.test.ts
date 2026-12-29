// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { beforeEach, describe, expect, it } from 'vitest';
import { forgetView, recallView, rememberView, restoredView } from './viewMemory';

const saved = { view: { x: 10, y: 20, zoom: 2 }, root: { x: 100, y: 200 } };

describe('the view kept across a visit to full history', () => {
  beforeEach(forgetView);

  it('comes back for the journey it was kept for', () => {
    rememberView('/journey/a?depth=3', saved);
    expect(recallView('/journey/a?depth=3')).toEqual(saved);
  });
  it('does not come back for another journey or view of it', () => {
    rememberView('/journey/a?depth=3', saved);
    expect(recallView('/journey/a?depth=4')).toBeUndefined();
    expect(recallView('/journey/b?depth=3')).toBeUndefined();
  });
  it('is gone once forgotten', () => {
    rememberView('/journey/a?depth=3', saved);
    forgetView();
    expect(recallView('/journey/a?depth=3')).toBeUndefined();
  });
  it('keeps the root at the same place on screen when the layout starts elsewhere', () => {
    // The root laid out 30 left and 5 below where it was; at zoom 2 the view
    // moves by twice that the other way.
    expect(restoredView(saved, { x: 70, y: 205 })).toEqual({ x: 70, y: 10, zoom: 2 });
  });
  it('is unchanged when the root is where it was', () => {
    expect(restoredView(saved, saved.root)).toEqual(saved.view);
  });
});
