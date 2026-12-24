# ADR-0024: One small image, and releases that can be checked

- Status: accepted
- Date: 2026-12-24
- Deciders: aimd54

## Context

ADR-0001 makes saravus one static binary, run in its roles from one image,
and does not say what the image is. An operator also has to know what a
version number promises, and to be able to check where a file came from.

The binary needs little from an image: certificate authorities, to reach a
provider, a catalog or a metrics API over https. Zone data, for a named
`health.timeZone`, is embedded in the binary.

## Decision

The image:

- It is built from `gcr.io/distroless/static-debian13:nonroot`, which
  brings certificate authorities and has no shell.
- It runs as user 65532 and needs neither a writable root nor a
  capability.
- Its entry point is the binary, with no default role.
- It is built for linux/amd64 and linux/arm64. The binary is
  cross-compiled, so only running arm64 on another machine is emulated.
- It holds `LICENSE` and `NOTICE`. The interface's licences are in the
  binary (ADR-0001). Labels name its source, version and revision.
- The token providers of ADR-0019 are not in it: engines load them in their
  own images.
- Every base image is pinned by tag and digest.
- CI builds and checks the image for both platforms, and does not publish
  it. The check hides the base image's zone data, because with it a binary
  that lacks its own would pass.

Releases, which no workflow publishes yet:

- Versions are semantic, from `v0.1.0`; candidates are `v0.1.0-rc.1`. A
  patch release never has a database migration.
- A tag builds the binaries for both platforms, the image, a Helm chart
  with the same version, the token providers, checksums and a software
  bill of materials each for the image and the interface.
- The image, the chart and the checksums are signed with cosign, without a
  long-lived key, and carry attestations of how they were built.
- A tag is placed only on a commit of `main` where every CI job ran and
  passed. `CI gate` does not show that, since it accepts a job that was
  skipped, so CI is started by hand on the commit, which runs every job.
- A release stays a draft until every file is attached. Once published, its
  tag and files do not change.

## Alternatives

- **`scratch`:** about 2 MB smaller, but the certificate authorities would
  have to be copied in and kept up to date here.
- **Alpine or Debian:** a shell and a package manager that saravus does not
  use, with their vulnerabilities to follow.
- **An image per role:** two artifacts holding the same binary.
- **A default role:** a container started without arguments would run one of
  two roles that need different settings and exposure.
- **Trusting the base image's zone data:** a change of base could then break
  a named time zone.

## Consequences

- There is no shell to open in a container; debugging needs an ephemeral
  container beside it.
- The commands listen on loopback by default, so a container is given
  `--addr`.
- A new base image arrives as a change to the Dockerfile, which CI checks.
- Each release needs a full CI run on its commit first.
