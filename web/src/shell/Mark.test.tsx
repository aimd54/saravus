// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { Mark } from './Mark';

it('draws the river in the current colour and its destination in the accent', () => {
  render(<Mark size={16} />);
  const svg = screen.getByRole('img', { name: 'saravus' });
  expect(svg).toHaveAttribute('width', '16');
  expect(svg.querySelector('path')).toHaveAttribute('stroke', 'currentColor');
  const [source, destination] = svg.querySelectorAll('rect');
  expect(source).toHaveAttribute('fill', 'currentColor');
  expect(destination).toHaveAttribute('fill', 'var(--sv-accent)');
});

it.each(['public/favicon.svg', '../docs/assets/mark-dark.svg', '../docs/assets/mark-light.svg'])('has the same shape in %s', (file) => {
  render(<Mark />);
  const shape = (root: ParentNode) => [...root.querySelectorAll('path, rect')].map((e) =>
    ['d', 'x', 'y', 'width', 'height', 'rx'].map((a) => e.getAttribute(a)).join(' '));
  const drawn = shape(screen.getByRole('img', { name: 'saravus' }));
  expect(drawn).toHaveLength(3);
  expect(shape(new DOMParser().parseFromString(readFileSync(file, 'utf8'), 'image/svg+xml'))).toEqual(drawn);
});
