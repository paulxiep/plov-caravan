package trace;

/** The one form of the lines a checker counts: what happened, and the trace of the request that caused it. */
public final class TraceLog {
  private TraceLog() {}

  /** The id of the trace {@code traceparent} belongs to, its second part; empty when there is none. */
  public static String id(String traceparent) {
    String[] parts = traceparent.split("-", -1);
    return parts.length > 1 ? parts[1] : "";
  }

  /** Prints {@code <what> trace=<id>}. */
  public static void print(String what, String traceparent) {
    System.out.println(what + " trace=" + id(traceparent));
  }
}
