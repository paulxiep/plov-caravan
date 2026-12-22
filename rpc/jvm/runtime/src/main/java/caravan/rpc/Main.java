package caravan.rpc;

/**
 * An application's {@code main}, as {@link Caravan#run(Main)} runs it.
 *
 * @param <T> what {@code main} returns; {@code run} returns it when the process serves nothing
 */
@FunctionalInterface
public interface Main<T> {
  /**
   * Runs the application.
   *
   * @param context under {@code main+serve:}, how {@code main} asks the process to wait for it once a
   *     stop signal has arrived
   * @return what {@code run} returns when the process serves nothing
   * @throws Exception what {@code run} throws when the process serves nothing; under {@code
   *     main+serve:} the process drains and exits {@code 1}, unless a stop signal came first ({@link
   *     MainContext})
   */
  T main(MainContext context) throws Exception;
}
