# Copyright The saravus Authors
# SPDX-License-Identifier: Apache-2.0
"""A token provider for OpenLineage's Python client that reads a bearer
token from a file each time an event is sent."""

from pathlib import Path

from openlineage.client.transport.http import TokenProvider


class FileTokenProvider(TokenProvider):
    """Reads the file that the transport's auth.tokenFile names. It raises
    without a token, so no event leaves without one."""

    def __init__(self, config: dict[str, str]) -> None:
        super().__init__(config)
        if not config.get("tokenFile"):
            raise ValueError("auth.tokenFile is not set")
        self.token_file = Path(config["tokenFile"])

    def get_bearer(self) -> str:
        # Every byte is a character here, so none fails to decode.
        token = self.token_file.read_text("latin-1").strip()
        if not token:
            raise ValueError(f"the token file {self.token_file} is empty")
        if not all("!" <= c <= "~" for c in token):
            raise ValueError(f"the token file {self.token_file} holds more than a token")
        return f"Bearer {token}"
