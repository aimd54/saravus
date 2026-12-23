// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package saravus.openlineage;

import io.openlineage.client.OpenLineageClientException;
import io.openlineage.client.transports.TokenProvider;
import java.io.IOException;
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
   * Returns the Authorization header's value. The engines' emitters log an
   * OpenLineageClientException and carry on; no event leaves without a token.
   */
  @Override
  public String getToken() {
    if (tokenFile == null) {
      throw new OpenLineageClientException("auth.tokenFile is not set");
    }
    String token;
    try {
      token = new String(Files.readAllBytes(Paths.get(tokenFile))).trim();
    } catch (IOException e) {
      throw new OpenLineageClientException("reading the token file " + tokenFile, e);
    }
    if (token.isEmpty()) {
      throw new OpenLineageClientException("the token file " + tokenFile + " is empty");
    }
    return "Bearer " + token;
  }
}
