# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Playwright's image, with the library its scripts import.
ARG PLAYWRIGHT_IMAGE
FROM ${PLAYWRIGHT_IMAGE}
ARG PLAYWRIGHT_VERSION
WORKDIR /opt/browser
RUN npm install --no-save "playwright@${PLAYWRIGHT_VERSION}"
ENV NODE_PATH=/opt/browser/node_modules
USER pwuser
