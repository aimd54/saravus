// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package io.github.aimd54.saravus.openlineage;

import io.openlineage.client.OpenLineageClientException;
import io.openlineage.client.transports.TokenProvider;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;

/**
 * Reads a bearer token from a file each time an event is sent. The client
 * sets tokenFile from the transport's auth.tokenFile. No Jackson annotation
 * appears here: each OpenLineage jar relocates Jackson under its own name.
 */
public final class FileTokenProvider implements TokenProvider {
  private String tokenFile;

  public void setTokenFile(String tokenFile) {
    this.tokenFile = tokenFile;
  }

  /**
   * Returns the Authorization header's value. Without a token it throws an
   * OpenLineageClientException, which the engines log before they carry on,
   * and the event is not sent.
   */
  @Override
  public String getToken() {
    if (tokenFile == null) {
      throw new OpenLineageClientException("auth.tokenFile is not set");
    }
    String token;
    try {
      // Every byte is a character here, so none fails to decode.
      token = new String(Files.readAllBytes(Paths.get(tokenFile)), StandardCharsets.ISO_8859_1).trim();
    } catch (IOException | RuntimeException e) {
      throw new OpenLineageClientException("reading the token file " + tokenFile, e);
    }
    if (token.isEmpty()) {
      throw new OpenLineageClientException("the token file " + tokenFile + " is empty");
    }
    if (!token.chars().allMatch(c -> c > ' ' && c <= '~')) {
      throw new OpenLineageClientException("the token file " + tokenFile + " holds more than a token");
    }
    return "Bearer " + token;
  }
}
