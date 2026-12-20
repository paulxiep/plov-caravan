package caravan.rpc.generator;

/** A description the generator will not write a file for, and why: the message names the type or member. */
final class Refusal extends RuntimeException {
  private static final long serialVersionUID = 1L;

  /** Why a description is refused, as a value a caller can test, apart from the message. */
  enum Reason {
    /** Two nested names differ only by case, which a file system that ignores case cannot hold as two class files. */
    NAMES_DIFFER_ONLY_BY_CASE,
    /** One Java file, a class file or the wagon list cannot hold what the description asks for. */
    LIMIT
  }

  private final Reason reason;

  Refusal(String message) {
    this(Reason.LIMIT, message);
  }

  Refusal(Reason reason, String message) {
    super(message);
    this.reason = reason;
  }

  /** Why the description is refused. */
  Reason reason() {
    return reason;
  }
}
