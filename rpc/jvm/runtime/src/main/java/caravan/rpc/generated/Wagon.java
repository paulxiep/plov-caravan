package caravan.rpc.generated;

import java.lang.annotation.Documented;
import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/**
 * The marker on the one top-level type of a Java file that {@code caravan-rpc-generator} wrote for
 * a provider: the output form ({@code "java"}), the description's path from the file, and the
 * interface's name, version and digest, as five literal strings ({@code wire/wagons.md} §6.9).
 * The wagon list reads it from the source; it is kept in the class file and not at run time.
 */
@Documented
@Retention(RetentionPolicy.CLASS)
@Target(ElementType.TYPE)
public @interface Wagon {
  /** The five strings: form, description path, name, version, digest. */
  String[] value();
}
