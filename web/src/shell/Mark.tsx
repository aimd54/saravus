// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// A river that winds as an S from its source to its destination. The river
// takes the current text colour, the destination the accent.
export function Mark({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" role="img" aria-label="saravus">
      <path d="M9 25H19.5A4.5 4.5 0 0 0 19.5 16H12.5A4.5 4.5 0 0 1 12.5 7H23" fill="none" stroke="currentColor" strokeWidth="3.2" />
      <rect x="3" y="21.5" width="7" height="7" rx="2" fill="currentColor" />
      <rect x="22" y="3.5" width="7" height="7" rx="2" fill="var(--sv-accent)" />
    </svg>
  );
}
