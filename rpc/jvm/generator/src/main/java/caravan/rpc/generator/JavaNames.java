package caravan.rpc.generator;

import caravan.rpc.description.Names;
import java.util.Set;

/**
 * Names in generated Java. The wire keeps a description's names as written; the Java name of each
 * is found here, by one total rule per scope, so the generator never has two answers.
 *
 * <ul>
 *   <li><b>Methods</b>: the camelCase form ({@code wire/interface.md} §7), with one trailing {@code
 *       _} when it is a reserved word of Java: a keyword of JLS 3.9, {@code true}, {@code false} or
 *       {@code null}; and for the names of {@link #SCALA_SOURCE}. Every generated method takes a
 *       context and one argument object, so a method named like a method of {@code Object}
 *       overloads it, and the other contextual words ({@code var}, {@code yield}, {@code record},
 *       …) are legal method names.
 *   <li><b>Parameters and struct fields</b>: the same, and a trailing {@code _} also for a name a
 *       record component may not have (JLS 8.10.1), for {@code of} (the generated factory), and
 *       for {@code java} and {@code caravan}, the first segment of every package generated code
 *       writes in full: a field of that name would obscure the package (JLS 6.4.2) in the record's
 *       own body.
 *   <li><b>Enum constants</b>: {@code a}–{@code z} become {@code A}–{@code Z}; digits and {@code _}
 *       are kept; every other code point becomes {@code _x} and six lowercase hexadecimal digits;
 *       an {@code x} is put first when the result is empty, starts with a digit or is exactly
 *       {@code _}.
 * </ul>
 *
 * The camelCase form never ends in {@code _}, so an escaped name cannot be another member's.
 * Generated plumbing begins with {@code $}, which no camelCase form holds. Nested type names are
 * {@link NestedNames}'.
 */
final class JavaNames {
  private JavaNames() {}

  /** The keywords of JLS 3.9 (the reserved ones; {@code _} included) and the literals {@code true}, {@code false}, {@code null}. */
  static final Set<String> RESERVED_WORDS = Set.of(
      "abstract", "assert", "boolean", "break", "byte", "case", "catch", "char", "class", "const", "continue", "default", "do",
      "double", "else", "enum", "extends", "final", "finally", "float", "for", "goto", "if", "implements", "import", "instanceof",
      "int", "interface", "long", "native", "new", "package", "private", "protected", "public", "return", "short", "static",
      "strictfp", "super", "switch", "synchronized", "this", "throw", "throws", "transient", "try", "void", "volatile", "while",
      "_", "true", "false", "null");

  /** The names a record component may not have (JLS 8.10.1). */
  static final Set<String> RECORD_FORBIDDEN = Set.of(
      "clone", "finalize", "getClass", "hashCode", "notify", "notifyAll", "toString", "wait");

  /**
   * Names a parameter or field may not have beyond those: the generated factory {@code of}; the
   * first segments of the packages generated code names in full ({@code java.…}, {@code
   * caravan.rpc.…}); and {@code sealed} and {@code permits}, which a Scala compiler reading the
   * file as source does not accept as a member's name ({@link #SCALA_SOURCE}).
   */
  static final Set<String> MEMBER_TAKEN = Set.of("of", "java", "caravan", "sealed", "permits");

  /**
   * Names Java accepts but a Scala 3 compiler reading the generated file as source (sbt's mixed
   * compilation of {@code src/main/java}) does not, found by compiling every contextual keyword of
   * JLS 3.9, every Scala keyword and the package-like names {@code java}, {@code javax}, {@code
   * caravan} and {@code scala} as methods, parameters and fields with Scala 3.10.1: {@code sealed}
   * and {@code permits}, which it reads as the sealed-class modifier and clause, as the name of a
   * method or of a parameter or field; and {@code java} and {@code caravan} as the name of a
   * method, since Scala looks members and packages up in one namespace and the method then hides
   * the package every type in the file is written from (a cyclic reference). Parameters and fields
   * of these names already take {@code _} by {@link #MEMBER_TAKEN}.
   */
  static final Set<String> SCALA_SOURCE = Set.of("sealed", "permits", "java", "caravan");

  /** The Java name of a method. */
  static String method(String wire) {
    String camel = Names.camelCase(wire);
    return RESERVED_WORDS.contains(camel) || SCALA_SOURCE.contains(camel) ? camel + "_" : camel;
  }

  /** The Java name of a parameter or a struct field. */
  static String member(String wire) {
    String camel = Names.camelCase(wire);
    boolean taken = RESERVED_WORDS.contains(camel) || RECORD_FORBIDDEN.contains(camel) || MEMBER_TAKEN.contains(camel);
    return taken ? camel + "_" : camel;
  }

  /** The camelCase form with its first letter upper-cased: a method's part of its helper names, {@code get_class} giving {@code GetClass}. */
  static String pascal(String wire) {
    String camel = Names.camelCase(wire);
    return Character.toUpperCase(camel.charAt(0)) + camel.substring(1);
  }

  /** The name of the enum constant for the wire value {@code wire}. */
  static String enumConstant(String wire) {
    StringBuilder out = new StringBuilder();
    for (int i = 0; i < wire.length(); ) {
      int c = wire.codePointAt(i);
      i += Character.charCount(c);
      if (c >= 'a' && c <= 'z') {
        out.append((char) (c - 'a' + 'A'));
      } else if ((c >= '0' && c <= '9') || c == '_') {
        out.append((char) c);
      } else {
        String hex = Integer.toHexString(c);
        out.append("_x").append("0".repeat(6 - hex.length())).append(hex);
      }
    }
    String name = out.toString();
    if (name.isEmpty() || (name.charAt(0) >= '0' && name.charAt(0) <= '9') || name.equals("_")) {
      return "x" + name;
    }
    return name;
  }
}
