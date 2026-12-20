package caravan.rpc.generator;

import java.util.regex.Pattern;

/**
 * The one rule for the package a file is generated in, whether {@code --package} names it or the
 * output directory's name gives it, in {@code generate} and in {@code --check} alike: ASCII
 * identifiers that are not reserved words, joined by dots, whose first segment is not {@code java}.
 * The JVM refuses to define a class in {@code java} or below it ({@code SecurityException:
 * Prohibited package name}) outside its own modules, so such a file would compile and then fail
 * when first loaded. {@code javax}, {@code javafx} and {@code org.java.orders} are allowed.
 */
final class Packages {
  private Packages() {}

  private static final Pattern IDENTIFIER = Pattern.compile("[A-Za-z_$][A-Za-z0-9_$]*");

  /** Whether {@code name} is a package name of ASCII identifiers that are not reserved words. */
  static boolean grammatical(String name) {
    for (String segment : name.split("\\.", -1)) {
      if (!IDENTIFIER.matcher(segment).matches() || JavaNames.RESERVED_WORDS.contains(segment)) {
        return false;
      }
    }
    return true;
  }

  /** What is wrong with {@code name} as the package of a generated file, or {@code null} when nothing is. */
  static String problem(String name) {
    if (!grammatical(name)) {
      return "is not a Java package name of ASCII identifiers that are not reserved words";
    }
    if (name.equals("java") || name.startsWith("java.")) {
      return "is in the package java, where the JVM loads no class but its own (Prohibited package name): the file would compile and"
          + " then fail when first used";
    }
    return null;
  }
}
