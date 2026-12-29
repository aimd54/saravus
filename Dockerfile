# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# The saravus image: one static binary with the interface embedded. The
# interface and the binary are built on the machine's own platform and the
# binary is cross-compiled, so building for another platform needs no
# emulation. "make image" passes the build arguments.
FROM --platform=$BUILDPLATFORM node:26.15.1-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web ./
COPY LICENSES /src/LICENSES
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web/*.go ./web/
COPY --from=web /src/web/dist ./web/dist
ARG TARGETOS TARGETARCH LDFLAGS
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
      go build -trimpath -ldflags "$LDFLAGS" -o /out/saravus ./cmd/saravus

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY LICENSE NOTICE /
COPY LICENSES /LICENSES
COPY --from=build /out/saravus /usr/local/bin/saravus
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/saravus"]
ARG VERSION REVISION DATE
LABEL org.opencontainers.image.title="saravus" \
      org.opencontainers.image.description="The journey of data through a lakehouse, live" \
      org.opencontainers.image.source="https://github.com/aimd54/saravus" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION" \
      org.opencontainers.image.created="$DATE"
