package caravan.rpc.internal.codec;

import java.lang.invoke.MethodHandle;
import java.lang.reflect.Constructor;
import java.lang.reflect.InvocationTargetException;

/**
 * Calls into a generated file: a record's accessor and canonical constructor. Generated code
 * checks its arguments and does nothing else, so a failure here is the SDK's or the generated
 * file's, never the caller's: it is rethrown unchecked, as it is.
 */
final class Invoke {
  private Invoke() {}

  /** Makes a record from its component values, in order. */
  interface Maker {
    Object make(Object[] values);
  }

  /** {@code accessor}, typed {@code (Object)Object}, applied to {@code target}. */
  static Object get(MethodHandle accessor, Object target) {
    try {
      return accessor.invokeExact(target);
    } catch (RuntimeException | Error e) {
      throw e;
    } catch (Throwable e) {
      throw new IllegalStateException(e);
    }
  }

  /** A maker over {@code constructor}, typed {@code (Object[])Object}. */
  static Maker of(MethodHandle constructor) {
    return values -> {
      try {
        return constructor.invokeExact(values);
      } catch (RuntimeException | Error e) {
        throw e;
      } catch (Throwable e) {
        throw new IllegalStateException(e);
      }
    };
  }

  /** A maker over the reflected {@code constructor}, for a record a method handle cannot spread (see {@link WagonCodec}). */
  static Maker of(Constructor<?> constructor) {
    return values -> {
      try {
        return constructor.newInstance(values);
      } catch (InvocationTargetException e) {
        Throwable cause = e.getCause();
        if (cause instanceof RuntimeException) {
          throw (RuntimeException) cause;
        }
        if (cause instanceof Error) {
          throw (Error) cause;
        }
        throw new IllegalStateException(cause);
      } catch (ReflectiveOperationException e) {
        throw new IllegalStateException(e);
      }
    };
  }
}
