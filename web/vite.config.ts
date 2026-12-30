// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import type { Plugin } from 'vite';
import { defineConfig } from 'vitest/config';

const files = (pkg: string) => fileURLToPath(new URL(`./node_modules/${pkg}/files`, import.meta.url));

const licences = 'licenses.md';

// Vite's licence file covers the packages scripts import; this adds
// tailwindcss, whose base styles are in the stylesheet, and the package of
// every font the build emits, and fails without the licence of one. It adds
// the GPL, the licence of the two elkjs offers that saravus uses.
const moreLicences = (): Plugin => ({
  name: 'saravus:more-licences',
  apply: 'build',
  generateBundle: {
    order: 'post',
    handler(_, bundle) {
      const packages = new Set(['tailwindcss']);
      for (const file of Object.values(bundle)) {
        if (file.type !== 'asset' || !/\.(woff2?|ttf|otf)$/.test(file.fileName)) continue;
        const pkg = file.originalFileNames.map((n) => /node_modules\/((?:@[^/]+\/)?[^/]+)\//.exec(n)?.[1]).find(Boolean);
        if (!pkg) this.error(`${file.fileName}: no package to take the font's licence from`);
        packages.add(pkg);
      }
      const notice = bundle[licences];
      if (notice?.type !== 'asset') this.error(`${licences} is not in the build`);
      let text = notice.source.toString();
      for (const pkg of [...packages].sort()) {
        const read = (name: string) => readFileSync(new URL(`./node_modules/${pkg}/${name}`, import.meta.url), 'utf8');
        const { version, license } = JSON.parse(read('package.json')) as { version: string; license: string };
        text += `\n## ${pkg} - ${version} (${license})\n\n${read('LICENSE').trim()}\n`;
      }
      if (!text.includes('\n## elkjs - ')) this.error(`${licences} does not name elkjs`);
      text += `\n## elkjs, under the GPL\n\nsaravus uses elkjs, unmodified, under the GNU General Public License 3.0 or later. Its source is at https://github.com/kieler/elkjs, under the tag of the version above, and is generated from https://github.com/eclipse-elk/elk.\n\n${readFileSync(new URL('../LICENSES/GPL-3.0.txt', import.meta.url), 'utf8').trim()}\n`;
      notice.source = text;
    },
  },
});

export default defineConfig({
  plugins: [react(), tailwindcss(), moreLicences()],
  resolve: {
    alias: {
      // The fonts' latin files only, referenced from tokens.css.
      '@fonts-next': files('@fontsource-variable/atkinson-hyperlegible-next'),
      '@fonts-mono': files('@fontsource-variable/atkinson-hyperlegible-mono'),
    },
  },
  build: {
    outDir: 'dist/app',
    emptyOutDir: true,
    assetsInlineLimit: 0,
    license: { fileName: licences },
  },
  server: { proxy: { '/api': 'http://127.0.0.1:8080', '/auth': 'http://127.0.0.1:8080', '/source': 'http://127.0.0.1:8080' } },
  test: {
    environment: 'jsdom',
    setupFiles: ['src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    css: false,
  },
});
