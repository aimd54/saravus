# ADR-0042: saravus is under the AGPL, what others load is not

- Status: accepted
- Date: 2026-12-29
- Deciders: aimd54

## Context

saravus was published under Apache-2.0, which lets anyone offer a modified
version as a service and keep the changes to themselves.

All of the code so far comes from one author, beside the updates of
dependencies by a bot, so the licence can change without asking others.

Parts of the repository run inside other people's software. Engines load the
token providers in `senders/`. People copy the Helm chart and the alert rules
into their own repositories and edit them.

The interface bundles elkjs, offered under `EPL-2.0 OR GPL-3.0-or-later`.
ADR-0002 uses it under the EPL-2.0, which alone does not combine with the AGPL.
The GPL-3.0 does, by section 13 of both licences.

## Decision

This supersedes the part of ADR-0002 about the licence of elkjs, and extends
ADR-0024.

- saravus is under AGPL-3.0-only from the merge of this change. What was
  published before stays available under Apache-2.0.
- `senders/`, `charts/` and `alerts/` stay under Apache-2.0, each with the text
  in a LICENSE of its own. The jar and the packaged chart hold it.
- The migrations that v0.2.0 released keep their Apache-2.0 header, because a
  released migration never changes.
- saravus uses elkjs under the GPL-3.0-or-later. The binary serves the GPL's
  text at `/licenses.md`. NOTICE names the source of elkjs, and that of the
  Eclipse Layout Kernel it is generated from.
- The image and the archives hold the texts of the Apache License and the GPL
  in `LICENSES/`, beside `LICENSE` and `NOTICE`.
- Offering saravus under other terms too stays possible, and is not done today.
  It takes the right to license all of the code, so code from others is
  accepted in `senders/`, `charts/` and `alerts/` alone, with the sign-off.
- The interface links to `/source`, which redirects to the commit the binary
  was built from, or to `sourceURL` when the configuration sets it. It needs no
  session, as the interface's own files need none. It therefore tells anyone
  who reaches `web` which commit runs, unless `sourceURL` is set.
- `make headers-check` fails on a file whose header is missing or is not that
  of its folder, and on a kind of file it does not know.

## Alternatives

- **Apache-2.0 throughout:** the easiest to adopt, and lets a modified version
  offered as a service stay closed.
- **AGPL for the senders, the chart and the rules too:** people would have to
  ask what the AGPL means for an engine that loads a token provider, or for a
  chart they edited.
- **AGPL-3.0-or-later:** lets a future version of the licence, not written yet,
  decide what others may do.
- **A contributor licence agreement:** would let others contribute to all of the
  code and keep other terms possible. It is a contract, which needs a review
  and somebody to sign with, and nobody has asked to contribute yet.
- **A source-available licence, such as the BUSL:** protects more against a
  competing service, and is not open source.
- **Another layout library:** ADR-0002 says what elkjs is there for, and the GPL
  option removes the conflict.
- **The source's address set when the binary is built:** whoever deploys a
  modified image could not correct it without building again.

## Consequences

- Some companies do not allow AGPL software. They cannot use saravus today.
- The AGPL does not stop anyone from offering an unmodified saravus as a
  service, or from continuing from the last Apache-2.0 version.
- Nobody else can contribute to most of the code until a later record says how.
- A build under other terms would have to use elkjs under the EPL-2.0. Every new
  dependency has to combine with the AGPL and allow other terms.
- Whoever runs a modified saravus has to set `sourceURL`, or the link leads to
  a commit that may not hold their changes.
