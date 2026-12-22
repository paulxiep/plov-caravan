package catalog

import caravan.rpc.{Caravan, RpcRemoteError}
import checks.{Checks, ClassPath, Loopback, Seen}
import java.util.concurrent.TimeUnit.SECONDS
import java.util.concurrent.atomic.AtomicInteger
import scala.concurrent.duration.*
import scala.concurrent.{Await, ExecutionContext, Future}
import scala.util.control.NonFatal

/**
 * The same Scala caller and Scala provider, first in one process and then over HTTP on loopback: one list of checks
 * for both, whose only difference is what an ordinary exception becomes.
 */
object Main:
  private given ExecutionContext = ExecutionContext.global
  private val checks = Checks("futures")

  private val dune = Title("b1", "Dune", None, Seq[Byte](0, -1, 127, -128))
  private val emma = Title("b2", "Emma", Some("A Novel"), Seq.empty)

  def main(args: Array[String]): Unit =
    try
      classPath()
      inProcess()
      overHttp()
    catch
      case NonFatal(why) =>
        checks.failed(why)
        sys.exit(1)

  private def classPath(): Unit =
    def none(classPath: String): Unit =
      checks.proved("no effect library is on the class path")(Seen("effect libraries on the class path", ClassPath.effectLibraries(classPath), Nil))
    none(ClassPath.own)
    checks.refuted("the class path check refuses one that holds an effect library")("effect libraries on the class path: saw List(cats-effect_3-3.7.1)") {
      none(ClassPath.own + java.io.File.pathSeparator + "/cache/cats-effect_3-3.7.1.jar")
    }

  private def inProcess(): Unit =
    val rpc = Caravan.inProcess()
    rpc.provide(Catalog.WAGON, FutureCatalog())
    exercise("in process", ScalaCatalog(rpc.client(Catalog.WAGON)))("the exception itself") {
      case refused: IllegalArgumentException => refused.getMessage
    }

  private def overHttp(): Unit =
    val server = Loopback.serve(Catalog.WAGON, FutureCatalog())
    val attempts = AtomicInteger()
    val options = Loopback.client(server.port()).withAttemptObserver(_ => attempts.incrementAndGet())
    try
      exercise("over HTTP", ScalaCatalog(Caravan.inProcess().client(Catalog.WAGON, options)))("a remote error named by its class") {
        case refused: RpcRemoteError if refused.code() == "IllegalArgumentException" => refused.getMessage
      }
      checks.proved("over HTTP: each of the 7 calls made one attempt")(Seen("attempts", attempts.get, 7))
      server.drain().get(10, SECONDS)
    finally server.close() // an open server would keep the process running

  /** The checks of one arrangement; `ordinary` recognizes what the provider's ordinary exception is there. */
  private def exercise(where: String, catalog: ScalaCatalog)(becomes: String)(ordinary: PartialFunction[Throwable, String]): Unit =
    def line(text: String)(seen: Seen*): Unit = checks.proved(s"$where: $text")(seen*)

    line("a void method answers a Future of Unit")(
      Seen("add", await(catalog.add(dune)), ()),
      Seen("add", await(catalog.add(emma)), ())
    )
    line("a list goes and comes in order, each record taken apart by a pattern, a nullable field as an Option, bytes unchanged")(
      Seen("find", await(catalog.find(List("b2", "missing", "b1"))), List(emma, dune))
    )
    line("a map goes and comes")(
      Seen("restock", await(catalog.restock(Map("b1" -> 3L, "b2" -> 4L))), Map("b1" -> 3L, "b2" -> 4L)),
      Seen("restock again", await(catalog.restock(Map("b1" -> 2L))), Map("b1" -> 5L))
    )
    val declared = catalog.add(dune).map(_ => "listed twice").recover {
      case listed: Catalog.AlreadyListed => s"${listed.getMessage}: ${listed.details().title()}"
    }
    line("a declared error is matched by its type inside the failed Future, details typed")(Seen("the declared error", await(declared), "b1 is listed: Dune"))
    val exception = catalog.restock(Map("b1" -> -1L)).map(_ => "restocked").recover(ordinary)
    line(s"an ordinary exception fails the Future as $becomes")(Seen("the ordinary exception", await(exception), "-1 copies"))

  private def await[A](future: Future[A]): A = Await.result(future, 20.seconds)
