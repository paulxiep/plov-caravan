package caravan.rpc;

import java.util.Objects;
import java.util.Optional;

/** Arguments in code for {@link Caravan#run(Main, RunOptions)}. Immutable: each {@code with} gives new options. */
public final class RunOptions {
  private static final RunOptions DEFAULTS = new RunOptions(null);

  private final BeforeReady beforeReady;

  private RunOptions(BeforeReady beforeReady) {
    this.beforeReady = beforeReady;
  }

  /** No arguments. */
  public static RunOptions defaults() {
    return DEFAULTS;
  }

  /** These options with {@code hook} run after the role's listener binds and before it is ready. */
  public RunOptions withBeforeReady(BeforeReady hook) {
    return new RunOptions(Objects.requireNonNull(hook, "hook"));
  }

  /** The before-ready hook, if given. */
  public Optional<BeforeReady> beforeReady() {
    return Optional.ofNullable(beforeReady);
  }
}
