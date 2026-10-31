// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { Mark } from './Mark';

it('draws the mark in the current colour', () => {
  render(<Mark size={16} />);
  const svg = screen.getByRole('img', { name: 'saravus' });
  expect(svg).toHaveAttribute('width', '16');
  const paths = svg.querySelectorAll('path');
  expect(paths).toHaveLength(3);
  expect(paths[2]).toHaveAttribute('d', 'M15 13.8 L27 12.9 A3.1 3.1 0 0 1 27 19.1 L15 18.2 Z');
  expect(paths[0]).toHaveAttribute('stroke', 'currentColor');
});
