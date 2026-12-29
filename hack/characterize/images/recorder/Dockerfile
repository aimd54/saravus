# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The recorder, built from this repository; its context is the
# repository's root, narrowed by Dockerfile.dockerignore.
ARG GO_IMAGE
FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod ./
COPY hack/characterize/recorder ./hack/characterize/recorder
RUN CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o /recorder ./hack/characterize/recorder

FROM scratch
COPY --from=build /recorder /recorder
ENTRYPOINT ["/recorder"]
