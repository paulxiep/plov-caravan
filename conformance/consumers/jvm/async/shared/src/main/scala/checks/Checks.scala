package checks

/** What a program saw is not what it was to see. */
final class Mismatch(message: String) extends RuntimeException(message)

/** One comparison: what was looked at, what was seen, and what was to be seen. */
final case class Seen(what: String, seen: Any, expected: Any)

/**
 * The lines of one program. A line is printed only once everything it states has been compared; the first comparison
 * that does not hold is a [[Mismatch]], which the program ends on, non-zero.
 */
final class Checks(program: String):
  def proved(line: String)(comparisons: Seen*): Unit =
    comparisons.find(c => c.seen != c.expected).foreach { c =>
      throw Mismatch(s"${c.what}: saw ${c.seen}, not ${c.expected}")
    }
    println(s"$program: $line")

  /** A control: `check` must fail, and its message must begin with `reason`, or it is no evidence for anything. */
  def refuted(line: String)(reason: String)(check: => Unit): Unit =
    val found = try { check; None } catch case mismatch: Mismatch => Some(mismatch.getMessage)
    proved(s"control: $line")(Seen("a control's failure", found.map(_.take(reason.length)), Some(reason)))

  /** A figure of this run, for a reader: it differs from run to run, so it is marked apart from the lines above. */
  def measured(line: String): Unit = println(s"$program (measured): $line")

  /** Says why the program ends, on standard error. */
  def failed(why: Throwable): Unit = why match
    case mismatch: Mismatch => Console.err.println(s"FAIL: $program: ${mismatch.getMessage}")
    case other =>
      Console.err.println(s"FAIL: $program: $other")
      other.printStackTrace()
