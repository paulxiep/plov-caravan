package caravan.rpc.generated;

import caravan.rpc.Opt;
import caravan.rpc.RpcError;
import caravan.rpc.RpcInterruptedError;
import caravan.rpc.internal.client.RemoteCall;
import java.util.ArrayList;
import java.util.Base64;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.CancellationException;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.ExecutionException;
import java.util.function.Function;
import java.util.function.Supplier;

/**
 * What generated code calls, and nothing else should: the handle's construction, the blocking
 * view's wait, and the pieces a default value or a long text is built from. Its shape may change
 * with every version of the generator, which always writes the calls it needs.
 */
public final class Plumbing {
  private Plumbing() {}

  private static final Handles HANDLES = caravan.rpc.Caller.handles();

  /**
   * The handle of a provider binding: {@code marker} is the annotation's five strings, {@code
   * lookup} the generated interface's own, and {@code classes} each method's arguments, then each
   * named type, then each declared error, in the description's order.
   */
  public static <C, P, B> caravan.rpc.Wagon<C, P, B> wagon(
      String[] marker, Class<P> provider, Supplier<String> description, Function<Invoker, C> caller, Function<C, B> blocking,
      java.lang.invoke.MethodHandles.Lookup lookup, Class<?>[] classes) {
    return HANDLES.wagon(marker, provider, description, caller, blocking, lookup, classes);
  }

  /** The handle of a caller binding, from the same parts as {@link #wagon}'s. */
  public static <C, B> caravan.rpc.Caller<C, B> caller(
      String[] marker, Supplier<String> description, Function<Invoker, C> caller, Function<C, B> blocking, java.lang.invoke.MethodHandles.Lookup lookup,
      Class<?>[] classes) {
    return HANDLES.caller(marker, description, caller, blocking, lookup, classes);
  }

  /**
   * Waits for {@code call} and gives its result, as a generated blocking view does: the call's own
   * error is thrown as it is, without the layer {@code get()} adds; a checked exception a provider
   * completed its stage with is thrown inside a {@link CompletionException}; a cancelled call
   * throws {@link CancellationException}. An interrupt cancels the call, sets the interrupt status
   * again and throws {@link RpcInterruptedError}, which says whether the request may have reached
   * the provider.
   */
  public static <T> T await(CompletableFuture<T> call) {
    try {
      return call.get();
    } catch (InterruptedException e) {
      call.cancel(true);
      boolean written = RemoteCall.requestWritten(call);
      Thread.currentThread().interrupt();
      throw new RpcInterruptedError(
          "caravan-rpc: interrupted while waiting for a call; " + (written ? "the request may have reached the provider" : "nothing was sent"), e, written);
    } catch (ExecutionException e) {
      Throwable failure = RpcError.unwrap(e);
      if (failure instanceof RuntimeException) {
        throw (RuntimeException) failure;
      }
      if (failure instanceof Error) {
        throw (Error) failure;
      }
      throw new CompletionException(failure);
    }
  }

  /**
   * The text {@code pieces} spell when joined. A generated file splits a long text so that no
   * piece exceeds the class file's limit for one constant; joining at run time keeps the compiler
   * from folding the pieces back into one.
   */
  public static String text(String... pieces) {
    StringBuilder out = new StringBuilder();
    for (String piece : pieces) {
      out.append(piece);
    }
    return out.toString();
  }

  /** An unmodifiable list of {@code items}, which may hold {@code null}. */
  @SafeVarargs
  public static <T> List<T> list(T... items) {
    List<T> out = new ArrayList<>(items.length);
    for (T item : items) {
      out.add(item);
    }
    return Collections.unmodifiableList(out);
  }

  /** An unmodifiable map from {@code keys} to {@code values}, in their order; the two lists have one length. */
  public static <T> Map<String, T> map(List<String> keys, List<T> values) {
    if (keys.size() != values.size()) {
      throw new IllegalArgumentException("keys and values differ in number");
    }
    Map<String, T> out = new LinkedHashMap<>();
    for (int i = 0; i < keys.size(); i++) {
      out.put(Objects.requireNonNull(keys.get(i), "key"), values.get(i));
    }
    return Collections.unmodifiableMap(out);
  }

  /**
   * {@code argument}, checked as a generated {@code <Method>Args} checks a parameter with a default:
   * it is an {@link Opt}, never {@code null} itself, and when {@code nullable} is false a value
   * given is not {@code null}.
   *
   * @throws NullPointerException naming the parameter by its wire name
   */
  public static <T> Opt<T> optional(Opt<T> argument, String name, boolean nullable) {
    Objects.requireNonNull(argument, name);
    if (!nullable && argument.isPresent() && argument.get() == null) {
      throw new NullPointerException(name + " is not nullable; leave it out with Opt.absent() instead of giving null");
    }
    return argument;
  }

  /** The bytes {@code base64} encodes: padded standard base64, as a description writes a bytes default. */
  public static byte[] bytes(String base64) {
    return Base64.getDecoder().decode(base64);
  }
}
