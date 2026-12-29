// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { FOLD_MS, UNFOLD_MS } from '../graph/useLayout';

// The palette.
const VALUES: Record<string, [dark: string, light: string]> = {
  canvas: ['#0a0f15', '#f3f6fb'], rail: ['#060a11', '#eaedf2'], surface: ['#171a1d', '#ffffff'],
  raised: ['#1f2226', '#ffffff'], grid: ['#252a32', '#ced1d6'], border: ['#30363e', '#d3d6da'],
  edge: ['#6f757e', '#787a7e'], text: ['#e9edf2', '#1e1f21'], muted: ['#abb2bb', '#585b5f'],
  accent: ['#a29dfc', '#5e48c8'], 'on-accent': ['#0a0f15', '#ffffff'], ok: ['#61cb7c', '#117034'],
  late: ['#fec348', '#9f5e0a'], failed: ['#f75d59', '#99000d'], unknown: ['#a0a5ac', '#5e646c'],
  'ok-tint': ['#222f2a', '#eff5f0'], 'late-tint': ['#322f27', '#f9f3ef'],
  'failed-tint': ['#332526', '#faefed'], 'unknown-tint': ['#282b2e', '#f3f3f4'],
};

const SRC = join(__dirname, '..');
const tokens = readFileSync(join(SRC, 'styles', 'tokens.css'), 'utf8');

function block(selector: string): Record<string, string> {
  const start = tokens.indexOf(selector);
  expect(start, `${selector} in tokens.css`).toBeGreaterThanOrEqual(0);
  const body = tokens.slice(tokens.indexOf('{', start) + 1, tokens.indexOf('}', start));
  return Object.fromEntries([...body.matchAll(/--sv-([a-z-]+):\s*(#[0-9a-f]{6})/g)].map((m) => [m[1]!, m[2]!]));
}

function files(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    return statSync(p).isDirectory() ? files(p) : [p];
  });
}

// The motion durations, and the two
// easing curves every transition uses.
const MOTION: Record<string, string> = {
  'dur-fast': '150ms', 'dur-unfold': '220ms', 'dur-fold': '180ms', 'dur-ring': '300ms', 'dur-ripple': '600ms',
  'ease-out': 'cubic-bezier(0.2, 0, 0, 1)', 'ease-in': 'cubic-bezier(0.4, 0, 1, 1)',
};

describe('motion', () => {
  const root = tokens.slice(tokens.indexOf(':root {'), tokens.indexOf('}', tokens.indexOf(':root {')));
  const got = Object.fromEntries([...root.matchAll(/--sv-((?:dur|ease)-[a-z-]+):\s*([^;]+);/g)].map((m) => [m[1]!, m[2]!.trim()]));

  it('the tokens hold their values', () => {
    expect(got).toEqual(MOTION);
  });

  it('the layout tween lasts as long as the unfold and fold tokens', () => {
    expect(`${UNFOLD_MS}ms`).toBe(got['dur-unfold']);
    expect(`${FOLD_MS}ms`).toBe(got['dur-fold']);
  });
});

describe('palette', () => {
  it.each([['dark', 0], ['light', 1]] as const)('the %s theme holds its values', (theme, i) => {
    const got = block(`:root[data-theme='${theme}']`);
    expect(Object.keys(got).sort()).toEqual(Object.keys(VALUES).sort());
    for (const [name, values] of Object.entries(VALUES)) expect(got[name], name).toBe(values[i]);
  });

  it('no other file holds a colour literal', () => {
    const offenders = files(SRC)
      .filter((p) => /\.(tsx?|css)$/.test(p) && !p.endsWith('tokens.css') && !p.endsWith('palette.test.ts'))
      .filter((p) => /#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(|oklch\(/.test(readFileSync(p, 'utf8')));
    expect(offenders).toEqual([]);
  });
});

// WCAG's contrast ratio of two colours.
function contrast(a: string, b: string) {
  const luminance = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
    .reduce((sum, c, i) => sum + c * [0.2126, 0.7152, 0.0722][i]!, 0);
  const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (light! + 0.05) / (dark! + 0.05);
}

// A group's card says the count of each state on the tint of the worst one, and
// an open one says them on the canvas. Hops at risk are counted in late's colour.
describe('the small text of a group', () => {
  const TEXT = ['text', 'muted', 'ok', 'unknown', 'late', 'failed'];
  const ON: Record<string, string[]> = { surface: TEXT.slice(0, 5), 'late-tint': TEXT.slice(0, 5), 'failed-tint': TEXT, canvas: TEXT };
  it.each([['dark', 0], ['light', 1]] as const)('stands out by 4.5 to 1 in the %s theme', (_, i) => {
    for (const [behind, texts] of Object.entries(ON)) for (const text of texts) {
      expect(contrast(VALUES[text]![i], VALUES[behind]![i]), `${text} on ${behind}`).toBeGreaterThanOrEqual(4.5);
    }
  });
  it('uses no other colour', () => {
    const css = readFileSync(join(SRC, 'styles', 'graph.css'), 'utf8');
    const rules = [...css.matchAll(/^\.sv-(?:face|count|members)[^{]*\{([^}]*)\}/gm)].map((m) => m[1]!);
    expect(rules.length).toBeGreaterThan(10);
    const used = new Set(rules.flatMap((r) => [...r.matchAll(/(?<![a-z-])color: var\(--sv-([a-z-]+)\)/g)].map((m) => m[1]!)));
    expect([...used].filter((c) => !TEXT.includes(c) && c !== 'accent')).toEqual([]);
  });
});
