package caravan.rpc.generated;

import java.lang.annotation.Documented;
import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/**
 * The marker on the one top-level type of a Java file that {@code caravan-rpc-generator generate
 * --caller} wrote: the same five strings as {@link Wagon}, for a caller of the interface ({@code
 * wire/wagons.md} §6.4, §6.9). The wagon list gives no row for it.
 */
@Documented
@Retention(RetentionPolicy.CLASS)
@Target(ElementType.TYPE)
public @interface Caller {
  /** The five strings: form, description path, name, version, digest. */
  String[] value();
}
