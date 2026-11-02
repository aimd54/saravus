// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
