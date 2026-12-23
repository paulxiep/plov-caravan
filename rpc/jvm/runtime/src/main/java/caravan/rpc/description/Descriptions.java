package caravan.rpc.description;

import caravan.rpc.internal.json.JsonNode;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;

/**
 * The reader, the formatter, the writer and the digest of interface descriptions ({@code
 * wire/interface.md} §1, §10 to §13). None of them touches a file or a socket: each takes or gives
 * a file's bytes.
 */
public final class Descriptions {
  private Descriptions() {}

  /**
   * The description {@code bytes} state, with the digest of {@code bytes}. Checks in the binding
   * order, and refuses with the diagnostic of the first fault: the bytes as a JSON text, the byte
   * form, the structure, the meaning.
   *
   * @throws DescriptionException when the file is refused
   */
  public static ReadDescription read(byte[] bytes) {
    JsonNode root = TextStep.read(bytes, false);
    FormStep.check(bytes, root);
    StructureStep.Located located = StructureStep.build(bytes, root);
    MeaningStep.check(located);
    return new ReadDescription(located.description(), digest(bytes));
  }

  /**
   * The accepted bytes of a file whose only faults are in its byte form: a byte-order mark is
   * removed; whitespace, line endings, escapes, number spellings, key and list order, the pairs
   * and empty members are rewritten. An accepted file is returned unchanged.
   *
   * @throws DescriptionException with the diagnostic {@link #read} gives, when the file has a
   *     fault the formatter does not repair
   */
  public static byte[] format(byte[] bytes) {
    JsonNode root = FormStep.normalize(TextStep.read(bytes, true), Role.ROOT);
    StructureStep.Located located = StructureStep.build(bytes, root);
    MeaningStep.check(located);
    return DescriptionWriter.write(located.description());
  }

  /**
   * The exact bytes of {@code description}: the one byte form, ending in one LF. Written for a
   * description that is valid; one built in code is not checked here, and reading the bytes back
   * with {@link #read} checks it.
   *
   * @throws IllegalArgumentException when a name or string holds half of a surrogate pair, or a
   *     default holds a number that is not finite
   */
  public static byte[] write(Description description) {
    return DescriptionWriter.write(description);
  }

  /** {@code sha256:} and the 64 lowercase hexadecimal digits of the SHA-256 of {@code bytes}, as they are. */
  public static String digest(byte[] bytes) {
    try {
      return "sha256:" + HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(bytes));
    } catch (NoSuchAlgorithmException e) {
      // Every Java platform provides SHA-256 (MessageDigest's required algorithms).
      throw new IllegalStateException("SHA-256 is not available", e);
    }
  }
}
