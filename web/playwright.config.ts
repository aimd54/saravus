// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { defineConfig, devices } from '@playwright/test';

// Three demos: one held at the failed step (screenshots, keyboard, history),
// one held at the step before it (an update a test releases), one moving
// every two seconds (live updates). All run the built binary.
const demo = (port: number, flags: string) => ({
  command: `../bin/saravus demo --addr 127.0.0.1:${port} ${flags}`,
  url: `http://127.0.0.1:${port}/healthz`,
  reuseExistingServer: false,
  timeout: 20_000,
});

export default defineConfig({
  testDir: 'e2e',
  snapshotPathTemplate: '{testDir}/__screenshots__/{testFilePath}/{arg}{ext}',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    baseURL: 'http://127.0.0.1:8099',
    viewport: { width: 1440, height: 900 },
    locale: 'en-GB',
    timezoneId: 'UTC',
    trace: 'retain-on-failure',
    // Chromium redraws only the damaged part of a tile, and an edge cut by
    // that part's bounds rounds differently, so a page's pixels depend on how
    // its updates fell into frames. Whole tiles draw the same every time.
    launchOptions: { args: ['--disable-partial-raster'] },
  },
  // threshold 0: Playwright's default lets each pixel drift by 0.2 in YIQ,
  // which hides a state's tint and the grid.
  expect: { toHaveScreenshot: { maxDiffPixels: 0, threshold: 0 } },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } }],
  webServer: [
    demo(8099, '--step 1 --advance=false --refresh 1h'),
    demo(8095, '--step 0 --advance=false --refresh 1h'),
    demo(8098, '--step 0 --refresh 1s --advance-every 2'),
  ],
});
