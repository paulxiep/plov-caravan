package caravan.rpc;

import caravan.rpc.description.DescriptionException;
import caravan.rpc.description.Descriptions;
import caravan.rpc.description.ReadDescription;
import caravan.rpc.generated.Handles;
import caravan.rpc.generated.Invoker;
import caravan.rpc.generated.Plumbing;
import caravan.rpc.internal.codec.WagonCodec;
import java.lang.invoke.MethodHandles;
import java.nio.charset.StandardCharsets;
import java.util.Objects;
import java.util.function.Function;
import java.util.function.Supplier;

/**
 * The typed handle of a described interface that code can call: what the {@code WAGON} field of a
 * file generated with {@code --caller} holds. {@code C} is the generated caller view and {@code B}
 * its blocking view. A provider binding's handle is a {@link Wagon}, which can also be provided.
 *
 * <p>A handle checks, when its generated file's class is first used, that the description the file
 * embeds is valid and is the one its marker names, by name, version and digest.
 *
 * @param <C> the caller view, the generated interface itself
 * @param <B> the generated blocking view, {@code <Interface>.Blocking}
 */
public sealed class Caller<C, B> permits Wagon {
  private final String path;
  private final String name;
  private final String version;
  private final String digest;
  private final ReadDescription description;
  final WagonCodec codec;
  final Function<Invoker, C> callerView;
  final Function<C, B> blockingView;

  Caller(String[] marker, Supplier<String> descriptionText, Function<Invoker, C> callerView, Function<C, B> blockingView, MethodHandles.Lookup lookup,
      Class<?>[] classes) {
    Objects.requireNonNull(marker, "marker");
    if (marker.length != 5 || !"java".equals(marker[0])) {
      throw new IllegalStateException("caravan-rpc: a generated file's marker holds five strings, the first \"java\"; generate the file again");
    }
    this.path = Objects.requireNonNull(marker[1], "path");
    this.name = Objects.requireNonNull(marker[2], "name");
    this.version = Objects.requireNonNull(marker[3], "version");
    this.digest = Objects.requireNonNull(marker[4], "digest");
    this.callerView = Objects.requireNonNull(callerView, "callerView");
    this.blockingView = Objects.requireNonNull(blockingView, "blockingView");
    byte[] bytes = descriptionText.get().getBytes(StandardCharsets.UTF_8);
    ReadDescription read;
    try {
      read = Descriptions.read(bytes);
    } catch (DescriptionException e) {
      throw new IllegalStateException(
          "caravan-rpc: the description embedded in the generated file of " + name + " is not valid ("
              + e.diagnostic().spell(path) + "); generate the file again",
          e);
    }
    if (!read.description().name().equals(name) || !read.description().version().equals(version) || !read.digest().equals(digest)) {
      throw new IllegalStateException(
          "caravan-rpc: the generated file's marker states " + name + "@" + version + " " + digest + ", but the description it embeds is "
              + read.identity() + " " + read.digest() + "; generate the file again");
    }
    this.description = read;
    this.codec = new WagonCodec(read, Objects.requireNonNull(lookup, "lookup"), Objects.requireNonNull(classes, "classes"));
  }

  /** The interface's name. */
  public final String name() {
    return name;
  }

  /** The version of the description the file was generated from. */
  public final String version() {
    return version;
  }

  /** The digest of the description the file was generated from: {@code sha256:} and 64 hexadecimal digits. */
  public final String digest() {
    return digest;
  }

  /** {@code <name>@<version>}, what a caller sends as {@code X-Caravan-Rpc-Interface}. */
  public final String identity() {
    return name + "@" + version;
  }

  /** The description's path from the generated file, as its marker states it. */
  public final String descriptionPath() {
    return path;
  }

  /** The description the generated file embeds. */
  public final ReadDescription description() {
    return description;
  }

  @Override
  public String toString() {
    return (this instanceof Wagon ? "Wagon[" : "Caller[") + identity() + "]";
  }

  /**
   * The factory of handles, for {@link Plumbing} only: any other caller is refused. Generated code
   * makes its handle through {@code Plumbing}; nothing else makes one.
   *
   * @throws IllegalCallerException when called from anywhere but {@code Plumbing}
   */
  public static Handles handles() {
    Class<?> asker = StackWalker.getInstance(StackWalker.Option.RETAIN_CLASS_REFERENCE).getCallerClass();
    if (asker != Plumbing.class) {
      throw new IllegalCallerException("caravan-rpc: handles are made by generated code only");
    }
    return HandleFactory.INSTANCE;
  }
}
