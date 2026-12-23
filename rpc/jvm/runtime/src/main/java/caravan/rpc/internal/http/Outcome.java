package caravan.rpc.internal.http;

import java.io.IOException;
import java.util.Objects;

/**
 * How one exchange ended: exactly one of seven cases, delivered once (see {@link Transport}).
 *
 * <p>The status and headers are kept apart from the body (Wire 2, section 5): a head that arrived
 * is reported even when its body did not, and partial body bytes are never handed on. Whether the
 * request may have reached the peer is {@link #stage()}{@code .requestMayHaveArrived()}: after a
 * failed write, a lost reply, the deadline or an abort past {@link Stage#WRITE}, the caller cannot
 * know whether the provider received the call. The transport never sends it again.
 */
public sealed interface Outcome {
  /**
   * The stage the exchange was in when it ended.
   *
   * @return the stage
   */
  Stage stage();

  /**
   * The whole reply: the final head and a body that arrived complete as framed ({@code
   * Content-Length}, chunked, or up to the end of the connection). The request body may not have
   * been written whole: a provider that refuses early answers before reading it.
   *
   * @param head the final response head
   * @param body the whole body, the listener's own array
   */
  record Reply(ResponseHead head, byte[] body) implements Outcome {
    /** Checks for nulls. */
    public Reply {
      Objects.requireNonNull(head, "head");
      Objects.requireNonNull(body, "body");
    }

    @Override
    public Stage stage() {
      return Stage.BODY;
    }

    @Override
    public String toString() {
      return "Reply[status=" + head.status() + ", " + head.fields().size() + " fields, " + body.length + " body bytes]";
    }
  }

  /**
   * The final head arrived and its body did not arrive whole before the deadline: the connection
   * ended or was reset early, the framing was broken, or the body was over the transport's limit.
   * No body byte is handed on, not even a prefix that looks complete.
   *
   * @param head the final response head
   * @param cause why the body is not whole
   */
  record ShortReply(ResponseHead head, IOException cause) implements Outcome {
    /** Checks for nulls. */
    public ShortReply {
      Objects.requireNonNull(head, "head");
      Objects.requireNonNull(cause, "cause");
    }

    @Override
    public Stage stage() {
      return Stage.BODY;
    }
  }

  /**
   * The exchange failed before any byte of the request was written: the name lookup, the
   * connection (refused, unreachable; or the attempt observer threw) or the TLS handshake
   * (validation of the peer's certificate or name included). Nothing reached the peer.
   *
   * @param stage {@link Stage#LOOKUP}, {@link Stage#CONNECT} or {@link Stage#TLS}
   * @param cause the failure
   */
  record NotSent(Stage stage, IOException cause) implements Outcome {
    /** Checks the stage and for nulls. */
    public NotSent {
      if (stage.requestMayHaveArrived()) {
        throw new IllegalArgumentException("not before the write: " + stage);
      }
      Objects.requireNonNull(cause, "cause");
    }
  }

  /**
   * The exchange was not taken: the threads that run callbacks cannot keep up, or no thread could be
   * had for it. Decided before {@link Transport#start} returned; no attempt was made.
   *
   * @param why what there is too much or too little of
   * @param cause the failure to start a thread, or null
   */
  record Refused(String why, Throwable cause) implements Outcome {
    /** Checks for nulls. */
    public Refused {
      Objects.requireNonNull(why, "why");
    }

    @Override
    public Stage stage() {
      return Stage.QUEUED;
    }
  }

  /**
   * The exchange failed after writing began and before a final head arrived: the write failed and
   * no reply could be read, the connection ended or was reset before or inside the head, or the
   * head was malformed or over the transport's bound. The request may have been delivered.
   *
   * @param stage {@link Stage#WRITE} or {@link Stage#HEAD}
   * @param cause the failure; a write failure that came first is attached to it as suppressed
   */
  record Failed(Stage stage, IOException cause) implements Outcome {
    /** Checks the stage and for nulls. */
    public Failed {
      if (!stage.requestMayHaveArrived() || stage == Stage.BODY) {
        throw new IllegalArgumentException("not between the write and the head: " + stage);
      }
      Objects.requireNonNull(cause, "cause");
    }
  }

  /**
   * The deadline came first. Decided at or after the deadline, never before.
   *
   * @param stage how far the exchange had got; {@link Stage#QUEUED} or {@link Stage#LOOKUP} mean
   *     no attempt was made
   * @param head the final head if it had arrived (the body had not), otherwise null
   */
  record Expired(Stage stage, ResponseHead head) implements Outcome {
    /** Checks for nulls. */
    public Expired {
      Objects.requireNonNull(stage, "stage");
    }
  }

  /**
   * {@link Exchange#abort()} came first.
   *
   * @param stage how far the exchange had got
   */
  record Aborted(Stage stage) implements Outcome {
    /** Checks for nulls. */
    public Aborted {
      Objects.requireNonNull(stage, "stage");
    }
  }
}
