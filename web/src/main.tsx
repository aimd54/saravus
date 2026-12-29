// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import { browserEngine } from './graph/elk';
import { applyTheme, initialTheme } from './shell/theme';
import './styles/app.css';

applyTheme(initialTheme());
const engine = browserEngine();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App engine={engine} />
  </StrictMode>,
);
