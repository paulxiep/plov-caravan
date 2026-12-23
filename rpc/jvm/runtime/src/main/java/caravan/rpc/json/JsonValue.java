package caravan.rpc.json;

import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.internal.json.NumberText;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;

/**
 * An immutable JSON value: {@code null}, a boolean, a number, a string, an array or an object. A
 * description's default is one ({@link caravan.rpc.description.Param#defaultValue()}: absent when
 * the parameter has no default, {@link NullValue#NULL} when the default is JSON {@code null}). An
 * object keeps its members in the order given, each name once; lists and maps are copied, so no
 * value changes after it is made.
 */
public sealed interface JsonValue {
  /** {@code null}. */
  enum NullValue implements JsonValue {
    NULL
  }

  /** {@code true} or {@code false}. */
  record BooleanValue(boolean value) implements JsonValue {
    public static final BooleanValue TRUE = new BooleanValue(true);
    public static final BooleanValue FALSE = new BooleanValue(false);

    /** The value for {@code value}. */
    public static BooleanValue of(boolean value) {
      return value ? TRUE : FALSE;
    }
  }

  /**
   * A finite number: {@link #text()} is a JSON number token, and {@link #value()} is the double
   * nearest to what that token denotes, always derived from the token, so the two never disagree.
   * A number is made only by its factories, which refuse what has no JSON spelling: {@link
   * #of(double)} and {@link #of(long)} spell a value, {@link #parse(String)} keeps a token as
   * written ({@code 1.0} stays {@code 1.0}, which equals no other spelling). Two numbers are equal
   * when their tokens are.
   *
   * <p>Signed zero: JSON writes {@code -0.0} as {@code 0} (as ECMAScript does), so {@code
   * of(-0.0)} is the number {@code 0}, whose value is {@code 0.0}; the token {@code -0} keeps its
   * spelling and the value {@code -0.0}.
   */
  final class NumberValue implements JsonValue {
    // A JSON number token, RFC 8259 §6.
    private static final java.util.regex.Pattern TOKEN = java.util.regex.Pattern.compile("-?(0|[1-9][0-9]*)(\\.[0-9]+)?([eE][+-]?[0-9]+)?");

    private final String text;
    private final double value;

    private NumberValue(String text) {
      this.text = text;
      this.value = NumberText.parse(text);
    }

    /**
     * The number {@code value}, spelled as ECMAScript spells a double (shortest digits, the same
     * on every JDK).
     *
     * @throws IllegalArgumentException when {@code value} is not finite
     */
    public static NumberValue of(double value) {
      if (Double.isNaN(value) || Double.isInfinite(value)) {
        throw new IllegalArgumentException("a number that is not finite has no JSON spelling: " + value);
      }
      return new NumberValue(NumberText.spell(value));
    }

    /** The integer {@code value}, spelled in decimal digits; its {@link #value()} is the nearest double. */
    public static NumberValue of(long value) {
      return new NumberValue(Long.toString(value));
    }

    /**
     * The number a JSON number token states, the token kept as written.
     *
     * @throws IllegalArgumentException when {@code token} is not a JSON number token, or denotes a
     *     number beyond the range of a double
     */
    public static NumberValue parse(String token) {
      Objects.requireNonNull(token, "token");
      if (!TOKEN.matcher(token).matches()) {
        throw new IllegalArgumentException("not a JSON number token: " + token);
      }
      NumberValue number = new NumberValue(token);
      if (Double.isInfinite(number.value)) {
        throw new IllegalArgumentException("a number beyond the range of a double has no finite value: " + token);
      }
      return number;
    }

    /** The JSON number token. */
    public String text() {
      return text;
    }

    /** The double nearest to the number the token denotes. */
    public double value() {
      return value;
    }

    @Override
    public boolean equals(Object other) {
      return other instanceof NumberValue && ((NumberValue) other).text.equals(text);
    }

    @Override
    public int hashCode() {
      return text.hashCode();
    }

    @Override
    public String toString() {
      return "NumberValue[text=" + text + ", value=" + value + "]";
    }
  }

  /** A string. */
  record StringValue(String value) implements JsonValue {
    public StringValue {
      Objects.requireNonNull(value, "value");
    }
  }

  /** An array. */
  record ArrayValue(List<JsonValue> items) implements JsonValue {
    public ArrayValue {
      items = List.copyOf(items);
    }
  }

  /** An object: its members in the order given, each name once. */
  record ObjectValue(Map<String, JsonValue> members) implements JsonValue {
    /**
     * Copies {@code members}, in their order.
     *
     * @throws IllegalArgumentException when two keys spell one name, which a map that does not
     *     compare keys by their text (an {@code IdentityHashMap}, say) can hold
     */
    public ObjectValue {
      Map<String, JsonValue> copy = new LinkedHashMap<>();
      for (Map.Entry<String, JsonValue> member : members.entrySet()) {
        Objects.requireNonNull(member.getKey(), "member name");
        Objects.requireNonNull(member.getValue(), "member value");
        if (copy.put(member.getKey(), member.getValue()) != null) {
          throw new IllegalArgumentException("the name " + JsonStrings.quote(member.getKey()) + " is given twice");
        }
      }
      members = Collections.unmodifiableMap(copy);
    }

    /** The member names sorted by UTF-16 code units. */
    public List<String> sortedNames() {
      List<String> names = new ArrayList<>(members.keySet());
      names.sort(JsonStrings::compare);
      return names;
    }
  }
}
