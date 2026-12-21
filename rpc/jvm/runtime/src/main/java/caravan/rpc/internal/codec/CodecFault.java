package caravan.rpc.internal.codec;

/**
 * A value that does not fit its type: where it is and why. A caller turns it into its contract
 * error ({@code bad-argument}, status 0), a server into {@code 400 bad-argument} for arguments and
 * {@code 500 internal} for a result, and a caller reading a {@code 200} answer into a transport
 * error.
 */
public final class CodecFault extends RuntimeException {
  private static final long serialVersionUID = 1L;

  private final String path;
  private final String reason;

  CodecFault(Path at, String reason) {
    super(at == null ? reason : at.render() + ": " + reason, null, false, false);
    this.path = at == null ? "" : at.render();
    this.reason = reason;
  }

  /** Where the fault is, such as {@code record.payload} or {@code items[2]}; empty for the whole value. */
  public String path() {
    return path;
  }

  /** Why the value does not fit. */
  public String reason() {
    return reason;
  }

  /** Where in a value a fault is: a chain of names, indexes and keys, built only as deep as the value goes. */
  public static final class Path {
    private final Path parent;
    private final String segment;

    private Path(Path parent, String segment) {
      this.parent = parent;
      this.segment = segment;
    }

    /** The member {@code name} of {@code parent} (null for the top). */
    public static Path child(Path parent, String name) {
      return new Path(parent, parent == null ? name : "." + name);
    }

    static Path index(Path parent, int i) {
      return new Path(parent, "[" + i + "]");
    }

    static Path key(Path parent, String key) {
      return new Path(parent, "[" + caravan.rpc.internal.json.JsonStrings.quote(key) + "]");
    }

    String render() {
      StringBuilder out = new StringBuilder();
      for (Path p = this; p != null; p = p.parent) {
        out.insert(0, p.segment);
      }
      return out.toString();
    }
  }
}
