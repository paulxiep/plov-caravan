package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.HeadReader;
import java.io.EOFException;
import java.io.IOException;
import java.net.ProtocolException;
import java.util.concurrent.CompletableFuture;

/**
 * Serves one connection on its own thread, request after request, until it ends: each head under the
 * head deadline, then the wait for a worker, which is the request's admission; or, when the listener
 * drains, its refusal, which takes none ({@link Listener#admit}). Either way the request is
 * dispatched here and its answer written under the write total. An answer that leaves a body unread
 * ends the connection: {@code Connection: close}, the answer flushed, then what the caller still
 * sends dropped for at most the discard's time and bytes ({@code conformance/wire/server.go}, {@code
 * answerEarlyError}), unless the caller asked for {@code 100 Continue} and was never told to send.
 * Every way out closes the connection.
 */
final class ConnectionLoop implements Runnable {
  private final Listener listener;
  private final Connection connection;
  private final ListenerLimits limits;

  ConnectionLoop(Listener listener, Connection connection) {
    this.listener = listener;
    this.connection = connection;
    this.limits = listener.limits();
  }

  @Override
  public void run() {
    try {
      boolean first = true;
      while (true) {
        if (!first) {
          if (!listener.enterIdle(connection)) {
            return;
          }
          connection.arm("idle", limits.head());
        }
        first = false;
        if (!connection.in.awaitByte() || !listener.enterHead(connection)) {
          return;
        }
        if (!exchange()) {
          return;
        }
      }
    } catch (IOException gone) {
      // The caller went away or broke the protocol, or a deadline passed: nothing to report.
    } catch (RuntimeException | Error fault) {
      listener.report(fault);
    } finally {
      listener.end(connection);
    }
  }

  /** One request and its answer; true when the connection may carry another. */
  private boolean exchange() throws IOException {
    HeadReader.Head head;
    try {
      head = HeadReader.read(connection.in, limits.maxHeadBytes());
    } catch (EOFException ended) {
      return false;
    } catch (ProtocolException malformed) {
      refuse(400, "malformed request head: " + malformed.getMessage());
      return false;
    }
    Requests.Parsed parsed = Requests.parse(head);
    if (parsed instanceof Requests.Refused) {
      Requests.Refused refused = (Requests.Refused) parsed;
      refuse(refused.status(), refused.message());
      return false;
    }
    Requests.Request request = (Requests.Request) parsed;
    // Waiting for a worker is still under the head deadline, which what is decided here retires.
    Admission admission = listener.admit(connection);
    if (admission == Admission.ENDED) {
      return false;
    }
    boolean admitted = admission == Admission.SERVE;
    boolean unread;
    boolean untold;
    boolean keepAlive;
    SocketBody body;
    try {
      body = new SocketBody(connection, request, limits);
      // A refusal takes the same steps, by a dispatcher that is never ready: it ends before the body is asked for.
      CompletableFuture<Dispatcher.Response> answer = listener.dispatcher(admitted).dispatch(request.head(), body);
      // A provider's time is under no deadline; a connection closed meanwhile stops the wait.
      CompletableFuture.anyOf(answer, connection.ended).join();
      if (!answer.isDone()) {
        return false;
      }
      Dispatcher.Response response = answer.join();
      unread = request.hasBody() && (response.bodyLeftUnread() || body.failed());
      untold = request.hasBody() && request.expectsContinue() && !body.continueSent();
      keepAlive = admitted && request.keepAlive() && !unread && !listener.draining();
      connection.arm("write", limits.writeTotal());
      connection.write(Answers.bytes(response, !keepAlive, request.headOnly()));
      listener.answered(connection, keepAlive);
    } finally {
      listener.releaseWorker(connection);
    }
    if (!keepAlive && unread && !untold && !body.failed()) {
      discard();
    }
    return keepAlive;
  }

  /** The HTTP layer's own refusal of a head it cannot pass on; the connection ends after it. */
  private void refuse(int status, String message) throws IOException {
    if (!listener.refuse(connection)) {
      return;
    }
    connection.arm("write", limits.writeTotal());
    connection.write(Answers.bytes(Answers.refusal(status, message), true, false));
    discard();
  }

  /** Drops what the caller still sends, for at most the discard's time and bytes, so it reads the answer rather than a reset. */
  private void discard() throws IOException {
    connection.arm("discard", limits.discard());
    long total = connection.in.dropBuffered();
    byte[] sink = new byte[16 * 1024];
    try {
      connection.socket.shutdownOutput();
      while (total < limits.discardBytes()) {
        int n = connection.in.read(sink, 0, (int) Math.min(sink.length, limits.discardBytes() - total));
        if (n < 0) {
          break;
        }
        total += n;
      }
    } catch (IOException ended) {
      // The discard ends with the connection, its deadline or the caller's reset.
    }
  }
}
