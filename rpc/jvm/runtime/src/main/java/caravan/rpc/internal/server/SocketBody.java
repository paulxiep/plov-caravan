package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.BodyReader;
import caravan.rpc.internal.http.BodyTooLargeException;
import java.io.IOException;

/**
 * A request body on the listener's own connection, read only when the dispatcher asks for it,
 * which is after step 5 has passed. Only then is {@code 100 Continue} sent, and only to a caller
 * that asked for it and has a body to send. The body is read under its total and its stall; a body
 * that is whole only after its total has passed is not given to the dispatcher, so no provider runs
 * for a connection that its deadline ends. The time the provider then takes is under no deadline of
 * the connection.
 */
final class SocketBody implements Dispatcher.Body {
  private final Connection connection;
  private final Requests.Request request;
  private final ListenerLimits limits;
  private boolean continueSent;
  private boolean failed;

  SocketBody(Connection connection, Requests.Request request, ListenerLimits limits) {
    this.connection = connection;
    this.request = request;
    this.limits = limits;
  }

  @Override
  public byte[] read(long limit) throws IOException {
    byte[] body;
    try {
      body = readUnderDeadlines(limit);
    } catch (IOException | RuntimeException e) {
      failed = true;
      // After a stall the refusal is still written; once the total has passed the connection is over.
      connection.doneInTime();
      throw e;
    }
    if (!connection.doneInTime()) {
      failed = true;
      throw new DeadlineInput.DeadlineException("body deadline");
    }
    return body;
  }

  /** The body, or null when it is over {@code limit}. */
  private byte[] readUnderDeadlines(long limit) throws IOException {
    if (request.expectsContinue() && request.hasBody()) {
      connection.arm("continue", limits.writeTotal());
      connection.write(Answers.CONTINUE);
      continueSent = true;
    }
    connection.arm("body", limits.bodyTotal(), limits.bodyStall());
    Dispatcher.Framing framing = request.framing();
    try {
      if (framing.kind() == Dispatcher.Framing.Kind.LENGTH) {
        return framing.length() > limit ? null : BodyReader.readFixed(connection.in, framing.length(), limit);
      }
      return BodyReader.readChunked(connection.in, limit);
    } catch (BodyTooLargeException tooLarge) {
      return null;
    }
  }

  @Override
  public long buffered() {
    return connection.in.buffered();
  }

  /** Whether {@code 100 Continue} was sent. */
  boolean continueSent() {
    return continueSent;
  }

  /** Whether reading the body failed: it ended early, its framing broke, or a deadline passed. */
  boolean failed() {
    return failed;
  }
}
