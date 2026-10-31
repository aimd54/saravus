// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import './styles/app.css';
import { Mark } from './shell/Mark';

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <main className="flex h-full items-center justify-center text-accent">
      <Mark size={64} />
    </main>
  </StrictMode>,
);
