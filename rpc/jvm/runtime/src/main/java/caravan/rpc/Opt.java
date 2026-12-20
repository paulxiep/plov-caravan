package caravan.rpc;

import java.util.NoSuchElementException;
import java.util.Objects;
import java.util.function.Supplier;

/**
 * An optional argument as a caller gives it: left out, so that the provider applies the
 * parameter's default, or given, as a value or as {@code null}. A generated {@code
 * <Method>Args} holds one for each parameter with a default; its {@code of(…)} leaves them out and
 * its {@code withX(…)} gives them. {@code null} is a value here, distinct from leaving the argument
 * out: a nullable parameter whose default is not {@code null} receives {@code null} only when it is
 * given.
 *
 * @param <T> the parameter's type, boxed
 */
public final class Opt<T> {
  private static final Opt<?> ABSENT = new Opt<>(false, null);

  private final boolean present;
  private final T value;

  private Opt(boolean present, T value) {
    this.present = present;
    this.value = value;
  }

  /** The argument left out. */
  @SuppressWarnings("unchecked")
  public static <T> Opt<T> absent() {
    return (Opt<T>) ABSENT;
  }

  /** The argument given: {@code value}, which may be {@code null}. */
  public static <T> Opt<T> of(T value) {
    return new Opt<>(true, value);
  }

  /** Whether the argument is given. */
  public boolean isPresent() {
    return present;
  }

  /** The value given, {@code null} included. */
  public T get() {
    if (!present) {
      throw new NoSuchElementException("the argument is left out");
    }
    return value;
  }

  /** The value given, {@code null} included; {@code fallback}'s value when the argument is left out. */
  public T orDefault(Supplier<? extends T> fallback) {
    return present ? value : fallback.get();
  }

  @Override
  public boolean equals(Object other) {
    if (!(other instanceof Opt)) {
      return false;
    }
    Opt<?> that = (Opt<?>) other;
    return present == that.present && Objects.deepEquals(value, that.value);
  }

  @Override
  public int hashCode() {
    if (!present) {
      return 0;
    }
    return value instanceof byte[] ? java.util.Arrays.hashCode((byte[]) value) + 1 : Objects.hashCode(value) + 1;
  }

  @Override
  public String toString() {
    if (!present) {
      return "Opt.absent";
    }
    return "Opt[" + (value instanceof byte[] ? java.util.Arrays.toString((byte[]) value) : String.valueOf(value)) + "]";
  }
}
