package caravan.rpc.internal.http;

import java.net.ProtocolException;

/**
 * A body over the bound it was read under: {@link BodyReader} throws it, and nothing else, when a
 * body holds more bytes than it may. A server answers it with {@code 413}; any other {@link
 * ProtocolException} from {@link BodyReader} is broken framing.
 */
public final class BodyTooLargeException extends ProtocolException {
  private static final long serialVersionUID = 1L;

  /**
   * A body over its bound.
   *
   * @param message what was over which bound
   */
  public BodyTooLargeException(String message) {
    super(message);
  }
}
