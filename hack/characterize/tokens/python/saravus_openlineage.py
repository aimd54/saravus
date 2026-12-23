# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""A token provider for OpenLineage's Python client that reads a bearer
token from a file each time an event is sent."""

from pathlib import Path

from openlineage.client.transport.http import TokenProvider


class FileTokenProvider(TokenProvider):
    """Reads the file that the transport's auth.tokenFile names. It raises
    if the file is missing or empty, so no event leaves without a token."""

    def __init__(self, config: dict[str, str]) -> None:
        super().__init__(config)
        self.token_file = Path(config["tokenFile"])

    def get_bearer(self) -> str:
        token = self.token_file.read_text().strip()
        if not token:
            raise ValueError(f"the token file {self.token_file} is empty")
        return f"Bearer {token}"
