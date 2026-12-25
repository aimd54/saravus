# Security

Report a vulnerability privately through GitHub's private vulnerability
reporting on this repository ("Security" > "Report a vulnerability").
Please do not open a public issue.

There is no release yet, so only the default branch is supported.

## Checking a release

This will apply from the first release on. Its image, its chart and its
`checksums.txt` will be signed by the release workflow, with cosign and
without a long-lived key, and GitHub will hold attestations of how each was
built. The commands need cosign 3 and the GitHub CLI. Replace `0.1.0` with
the version.

```sh
version=0.1.0
identity="https://github.com/aimd54/saravus/.github/workflows/release.yml@refs/tags/v$version"
issuer=https://token.actions.githubusercontent.com
```

The image and the chart:

```sh
cosign verify --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" "ghcr.io/aimd54/saravus:$version"
cosign verify --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" "ghcr.io/aimd54/charts/saravus:$version"
```

Each prints the digest it checked. A tag can move, so install by that digest,
which the chart takes in `image.digest`.

The files, in the directory they were downloaded to:

```sh
cosign verify-blob --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" \
  --bundle checksums.txt.sigstore.json checksums.txt
sha256sum --check --ignore-missing checksums.txt
```

Which commit and workflow built one of them:

```sh
for artifact in "saravus_${version}_linux_amd64.tar.gz" "oci://ghcr.io/aimd54/saravus:$version"; do
  gh attestation verify "$artifact" --repo aimd54/saravus \
    --signer-workflow aimd54/saravus/.github/workflows/release.yml --source-ref "refs/tags/v$version"
done
```

Without the last two options an attestation made by any workflow of this
repository, on any branch, would do.

A signature shows that the file came from this repository's release workflow
on that tag. It does not show that the code is free of defects, or that the
commit passed its checks: the workflow is the one of the tagged commit, so
that rests on who may create a tag.
