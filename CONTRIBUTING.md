# Contributing to saravus

## Commits

- Sign off every commit (`git commit -s`): the Developer Certificate of
  Origin, <https://developercertificate.org/>.
- Conventional Commits, scoped by area: `feat(web): ...`,
  `fix(server): ...`, `build: ...`, `ci: ...`, `docs(adr): ...`.
- Linear history: rebase, never merge.
- `make check` passes on every commit.

## Tests

- Assert the state that must be present, never only the absence of an
  error.
- See every new test fail once before trusting it.

## Source headers

Every file that can carry a comment starts with:

    Copyright The saravus Authors
    SPDX-License-Identifier: Apache-2.0

## Decisions

A decision that binds more than one component or a public interface, is
costly to reverse, or departs from an upstream default gets an ADR in
`docs/adr/`, with a line in its index.
