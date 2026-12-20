package caravan.rpc.description;

import java.util.Objects;

/**
 * A description read from a file: its content, and its digest, {@code sha256:} and the 64
 * lowercase hexadecimal digits of the SHA-256 of the file's bytes ({@code wire/interface.md} §11).
 */
public record ReadDescription(Description description, String digest) {
  public ReadDescription {
    Objects.requireNonNull(description, "description");
    Objects.requireNonNull(digest, "digest");
  }

  /** The description's identity, {@code <name>@<version>}. */
  public String identity() {
    return description.identity();
  }
}
