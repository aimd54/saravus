# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
#
# Superset with Trino's Python client, which its image leaves out.
ARG SUPERSET_IMAGE
FROM ${SUPERSET_IMAGE}
ARG SUPERSET_TRINO_CLIENT
USER root
RUN uv pip install --no-cache --python /app/.venv/bin/python "trino[sqlalchemy]==${SUPERSET_TRINO_CLIENT}"
USER superset
