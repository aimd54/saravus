// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// The confluence: two headstreams joining into one stream that widens to a
// round mouth. It takes the current text colour.
export function Mark({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" role="img" aria-label="saravus">
      <path d="M4 8.5 C10.5 8.5 11.5 16 17.5 16" fill="none" stroke="currentColor" strokeWidth="2.8" strokeLinecap="round" />
      <path d="M4 23.5 C10.5 23.5 11.5 16 17.5 16" fill="none" stroke="currentColor" strokeWidth="2.8" strokeLinecap="round" />
      <path d="M15 13.8 L27 12.9 A3.1 3.1 0 0 1 27 19.1 L15 18.2 Z" fill="currentColor" />
    </svg>
  );
}
