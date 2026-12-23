package checks

import caravan.rpc.{Caravan, ClientOptions, ServeOptions, ServingHandle, Wagon}

/** A provider served on the loopback address, and the options of a client that calls it over HTTP in the same JVM. */
object Loopback:
  private val token = "loopback-only"

  /** Serves `provider`. The program keeps its stop signals: it ends the server itself. */
  def serve[C, P, B](wagon: Wagon[C, P, B], provider: P): ServingHandle =
    val rpc = Caravan.create(java.util.Map.of("CARAVAN_RPC_SHARED_SECRET", token))
    rpc.provide(wagon, provider)
    rpc.serve(ServeOptions.defaults().withWagons(wagon).withHost("127.0.0.1").withPort(0).withHostManagedSignals())

  /**
   * For a client of a runtime that serves nothing. A client of the serving runtime would call the provider in the
   * process: a process does not call itself over the wire.
   */
  def client(port: Int): ClientOptions = ClientOptions.defaults().withUrl(s"http://127.0.0.1:$port").withToken(token)
