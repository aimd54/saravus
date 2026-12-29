// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { render, screen, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { isGlyph } from '../test/shapes';
import { HistoryView } from './HistoryView';

const body = readFileSync(join(__dirname, '../../../internal/demo/testdata/history.json'), 'utf8');

it('lists every run and returns to its journey', async () => {
  const from = '/journey/daily-revenue-dashboard?direction=upstream&depth=5&open=daily-revenue';
  render(<HistoryView id="daily-revenue" from={from} fetcher={(async () => new Response(body)) as typeof fetch} />);
  expect(await screen.findByRole('heading', { name: 'daily-revenue' })).toBeInTheDocument();
  const rows = screen.getAllByRole('row');
  expect(rows).toHaveLength(91);
  expect(screen.getByRole('link', { name: 'Back to the journey' })).toHaveAttribute('href', from);

  // The first run failed after six minutes, its reason in machine text.
  const run = rows[1]!;
  const cells = within(run).getAllByRole('cell');
  expect(isGlyph(cells[1]!.querySelector('[data-glyph]'), 'failed', 11)).toBe(true);
  expect(within(cells[1]!).getByText('failed')).toHaveClass('sv-word');
  expect(cells[2]).toHaveTextContent(/^6 min 0 s$/);
  expect(cells[4]).toHaveClass('sv-mono');
  expect(cells[4]).toHaveTextContent('ExecutorLostFailure: executor 4 exited, OOMKilled (exit code 137)');
});

it('lists two runs of one ID, one of each job that wrote the table', async () => {
  const errors = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    const history = JSON.parse(body);
    const [run] = history.runs;
    const runs = [{ ...run, reason: 'the first job failed' }, { ...run, reason: 'the second job failed' }];
    render(<HistoryView id="daily-revenue" from={null} fetcher={(async () => new Response(JSON.stringify({ ...history, runs }))) as typeof fetch} />);
    expect(await screen.findByText('the first job failed')).toBeInTheDocument();
    expect(screen.getByText('the second job failed')).toBeInTheDocument();
    expect(errors).not.toHaveBeenCalled();
  } finally {
    errors.mockRestore();
  }
});

it('says when a hop has no runs', async () => {
  const empty = JSON.stringify({ ...JSON.parse(body), runs: [] });
  render(<HistoryView id="gold-revenue" from={null} fetcher={(async () => new Response(empty)) as typeof fetch} />);
  expect(await screen.findByText('No runs are recorded for this hop.')).toBeInTheDocument();
  expect(screen.getByRole('link', { name: 'Back to the journey' })).toHaveAttribute('href', '/journey/gold-revenue');
});

it('says when the store cannot be reached', async () => {
  render(<HistoryView id="daily-revenue" from={null} fetcher={(async () => new Response('{"error":"the store cannot be reached"}', { status: 503 })) as typeof fetch} />);
  expect(await screen.findByText('The history could not be loaded: the store cannot be reached')).toBeInTheDocument();
});
