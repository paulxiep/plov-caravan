package caravan.rpc.generator;

/**
 * What one generated file may hold. A valid description has no such limits; a class file and the
 * wagon list do. The generator bounds what it writes where it can (a long text is split; each
 * default has a method of its own) and refuses, before writing anything and naming the type, what
 * it cannot bound. Every count keeps a margin below the limit javac or the JVM enforces; the counts
 * are ceilings, and a description within them can still be refused by a computed limit (the last
 * row), never written as a file that does not compile.
 *
 * <table>
 *   <caption>The limits</caption>
 *   <tr><th>Limit</th><th>Why</th></tr>
 *   <tr><td>{@link #RECORD_SLOTS} parameter slots in a record</td><td>a method takes at most 255 slots, {@code this} included; {@code long} and {@code double} take two</td></tr>
 *   <tr><td>{@link #ENUM_UNITS} values in an enum</td><td>every constant is made in one static initializer, under 64 KiB of code</td></tr>
 *   <tr><td>{@link #METHODS} methods</td><td>the interface's and its caller view's constant pools, under 65,535 entries</td></tr>
 *   <tr><td>{@link #TYPES} declared errors and named types</td><td>the interface's constant pool</td></tr>
 *   <tr><td>{@link #DEFAULT_NODES} values in one default, {@link #METHOD_DEFAULT_NODES} in one method's defaults</td><td>a default is built by one method, under 64 KiB of code, in the input record's constant pool</td></tr>
 *   <tr><td>{@link #NAME_BYTES} bytes in a member's name and in a record's component names together</td><td>a constant holds at most 65,535 bytes</td></tr>
 *   <tr><td>{@link #CLASS_FILE_NAME_BYTES} bytes in a nested type's class file name</td><td>{@code Outer$Nested.class} is one file name</td></tr>
 *   <tr><td>65,535 bytes in the descriptor and in the generic signature of every method and constructor, and in every class name with its package</td><td>each is one constant; the generator computes them from the types it writes (package and nested names included) and refuses the declaration by name</td></tr>
 *   <tr><td>{@link #INTERFACE_NAME_LENGTH} characters in the interface's name, {@link #FILE_BYTES} bytes in the file</td><td>the wagon list's own limits</td></tr>
 * </table>
 */
final class Limits {
  private Limits() {}

  static final int RECORD_SLOTS = 254;
  static final int ENUM_UNITS = 2_000;
  static final int METHODS = 1_000;
  static final int TYPES = 2_000;
  static final int DEFAULT_NODES = 1_000;
  static final int METHOD_DEFAULT_NODES = 5_000;
  static final int NAME_BYTES = 60_000;
  static final int CLASS_FILE_NAME_BYTES = 255;
  /** The wagon list's limit on an interface name (internal/wagons/source MaxNameLength), in code points. */
  static final int INTERFACE_NAME_LENGTH = 128;
  /** The wagon list's limit on a source file or description (internal/wagons MaxFileSize). */
  static final int FILE_BYTES = 4_194_304;
}
