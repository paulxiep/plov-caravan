package caravan.rpc.description;

/**
 * Names in code. The wire keeps a description's names as written; code uses their camelCase
 * forms, and every part of the SDK takes them from here, so no two parts can disagree.
 */
public final class Names {
  private Names() {}

  /**
   * The camelCase form of a method, parameter or field name ({@code wire/interface.md} §7): split
   * at every {@code _}, drop empty parts, keep the first part as it is, upper-case the first
   * character of each following part, and join. So {@code user_id} and {@code user__id} both give
   * {@code userId}, {@code item_2} gives {@code item2}, and {@code name_} gives {@code name}. The
   * form never ends in {@code _}. Language keywords are not this function's concern.
   */
  public static String camelCase(String name) {
    StringBuilder out = new StringBuilder(name.length());
    boolean first = true;
    for (String part : name.split("_", -1)) {
      if (part.isEmpty()) {
        continue;
      }
      if (first) {
        out.append(part);
        first = false;
      } else {
        // Names are ASCII (^[a-z][a-z0-9_]*$), so the first character is one code unit.
        out.append(Character.toUpperCase(part.charAt(0))).append(part, 1, part.length());
      }
    }
    return out.toString();
  }
}
