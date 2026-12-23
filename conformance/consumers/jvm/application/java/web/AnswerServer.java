package web;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.Executors;

/** The JDK's own HTTP server on {@code PORT}, answering JSON. */
public final class AnswerServer {
  /** Answers one request; the answer may come later, on any thread. A failure becomes a 500. */
  @FunctionalInterface
  public interface Application {
    CompletionStage<Answer> answer(Request request);
  }

  private AnswerServer() {}

  /** Listens on {@code PORT}, 8080 unless set; throws when the port cannot be opened. */
  public static HttpServer start(Application application) throws IOException {
    HttpServer server = HttpServer.create(new InetSocketAddress(Integer.parseInt(System.getenv().getOrDefault("PORT", "8080"))), 0);
    // A thread for each request: an application may wait in it for a call.
    server.setExecutor(Executors.newCachedThreadPool());
    server.createContext("/", exchange -> answer(application, exchange));
    server.start();
    return server;
  }

  private static void answer(Application application, HttpExchange exchange) throws IOException {
    Request request;
    try {
      request = Request.read(exchange);
    } catch (IllegalArgumentException malformed) {
      send(exchange, Answer.error(400, "the query is not percent-encoded"));
      return;
    }
    try {
      application.answer(request).whenComplete((answer, failure) -> send(exchange, failure == null ? answer : failed(failure)));
    } catch (RuntimeException failure) {
      send(exchange, failed(failure));
    }
  }

  private static Answer failed(Throwable failure) {
    failure.printStackTrace();
    return Answer.error(500, "internal error");
  }

  private static void send(HttpExchange exchange, Answer answer) {
    byte[] body = JsonText.of(answer.body()).getBytes(StandardCharsets.UTF_8);
    try {
      exchange.getResponseHeaders().set("Content-Type", "application/json");
      exchange.sendResponseHeaders(answer.status(), body.length);
      exchange.getResponseBody().write(body);
    } catch (IOException gone) {
      System.err.println("the caller left before its answer: " + gone);
    } finally {
      exchange.close();
    }
  }
}
