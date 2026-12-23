// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package io.github.aimd54.saravus.openlineage;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.openlineage.client.OpenLineageClientException;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class FileTokenProviderTest {
  @TempDir Path dir;
  private Path file;
  private final FileTokenProvider provider = new FileTokenProvider();

  @BeforeEach
  void nameTheFile() {
    file = dir.resolve("token");
    provider.setTokenFile(file.toString());
  }

  /** Asserts that the token is refused with a message holding text, and returns the message. */
  private String refused(String text) {
    String message = assertThrowsExactly(OpenLineageClientException.class, provider::getToken).getMessage();
    assertTrue(message.contains(text), message);
    return message;
  }

  @Test
  void givesTheHeadersValue() throws IOException {
    Files.writeString(file, "  a.b.c\r\n");
    assertEquals("Bearer a.b.c", provider.getToken());
  }

  @Test
  void readsTheFileAgainForEveryEvent() throws IOException {
    Files.writeString(file, "first");
    assertEquals("Bearer first", provider.getToken());
    Files.writeString(file, "second");
    assertEquals("Bearer second", provider.getToken());
  }

  @Test
  void followsALinkThatMoved() throws IOException {
    Files.writeString(Files.createDirectory(dir.resolve("v1")).resolve("token"), "first");
    Files.writeString(Files.createDirectory(dir.resolve("v2")).resolve("token"), "second");
    Path data = Files.createSymbolicLink(dir.resolve("data"), Path.of("v1"));
    Files.createSymbolicLink(file, Path.of("data/token"));
    assertEquals("Bearer first", provider.getToken());
    Path next = Files.createSymbolicLink(dir.resolve("next"), Path.of("v2"));
    Files.move(next, data, StandardCopyOption.ATOMIC_MOVE);
    assertEquals("Bearer second", provider.getToken());
  }

  @Test
  void refusesAMissingFileThenReadsItOnceItIsBack() throws IOException {
    refused("reading the token file " + file);
    Files.writeString(file, "back");
    assertEquals("Bearer back", provider.getToken());
  }

  @Test
  void refusesAnEmptyFile() throws IOException {
    Files.writeString(file, "");
    refused("the token file " + file + " is empty");
    Files.writeString(file, " \n");
    refused("the token file " + file + " is empty");
  }

  @Test
  void refusesADirectory() throws IOException {
    Files.createDirectory(file);
    refused("reading the token file " + file);
  }

  @Test
  void refusesAPathThatIsNone() {
    provider.setTokenFile("token\0");
    refused("reading the token file");
  }

  @Test
  void refusesToRunWithoutAPath() {
    provider.setTokenFile(null);
    refused("auth.tokenFile is not set");
  }

  @Test
  void refusesWhatCannotBeAHeaderWithoutRepeatingIt() throws IOException {
    for (String held : new String[] {"secret\nsecret", "secret secret", "secret\0secret", "secret\u00e9"}) {
      Files.writeString(file, held);
      assertFalse(refused("holds more than a token").contains("secret"));
    }
  }
}
