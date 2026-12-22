package orders

import cats.effect.{IO, Resource}
import java.io.IOException
import java.net.{InetAddress, ServerSocket, Socket}
import java.util.concurrent.{CompletableFuture, CopyOnWriteArrayList}

/** One connection a caller opened, as the relay sees it. */
final class Relayed:
  private[orders] val left = CompletableFuture[Long]()

  /** Whether the caller's side of the connection has ended. */
  def hasLeft: IO[Boolean] = IO(left.isDone)

  /** When it ended, on `System.nanoTime`. */
  def leftAt: IO[Long] = IO.fromCompletableFuture(IO(left.copy()))

/**
 * The peer a caller connects to: it passes bytes both ways between the caller and the server, and knows from its own
 * socket how many connections were opened and when a caller's connection closed. Nothing here is the SDK's word for it.
 */
final class Relay private (listener: ServerSocket, upstream: Int):
  private val relayed = CopyOnWriteArrayList[Relayed]()

  def port: Int = listener.getLocalPort
  def connections: IO[Int] = IO(relayed.size)
  def last: IO[Relayed] = IO(relayed.get(relayed.size - 1))

  private def accept(): Unit =
    try
      while true do
        val caller = listener.accept()
        val connection = Relayed()
        relayed.add(connection)
        val server = Socket(InetAddress.getLoopbackAddress, upstream)
        Relay.thread(() => Relay.pass(caller, server)(connection.left.complete(System.nanoTime())))
        Relay.thread(() => Relay.pass(server, caller)(()))
    catch case closed: IOException => ()

object Relay:
  def to(upstream: Int): Resource[IO, Relay] =
    Resource.make(IO.blocking(ServerSocket(0, 50, InetAddress.getLoopbackAddress)))(listener => IO.blocking(listener.close()))
      .map(listener => Relay(listener, upstream))
      .evalTap(relay => IO(thread(() => relay.accept())))

  private def thread(body: Runnable): Unit =
    val started = Thread(body, "relay")
    started.setDaemon(true)
    started.start()

  /** Passes bytes on until `from` ends or either side breaks; then `ended`, and the other side is closed too. */
  private def pass(from: Socket, to: Socket)(ended: => Unit): Unit =
    val buffer = new Array[Byte](16 * 1024)
    try
      Iterator.continually(from.getInputStream.read(buffer)).takeWhile(_ >= 0).foreach(n => to.getOutputStream.write(buffer, 0, n))
    catch case broken: IOException => ()
    finally
      ended
      from.close()
      to.close()
