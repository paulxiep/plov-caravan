package status

import billing.Billing
import caravan.rpc.{CallContext, Caravan, ClientOptions, RpcAuthError, RpcContractError, RpcTransportError}
import scala.concurrent.{Await, Future}
import scala.concurrent.ExecutionContext.Implicits.global
import scala.concurrent.duration.*
import scala.jdk.FutureConverters.*

/** What a Scala caller finds in a failed `Future` for each status a proxy answers; JavaCaller prints the same lines. */
object ScalaCaller:
  def main(args: Array[String]): Unit =
    for versionHeader <- List(false, true); status <- List(401, 404, 503) do
      val proxy = FakeProxy(status, versionHeader)
      try println(s"$status, ${if versionHeader then "" else "no "}version header: ${Await.result(call(proxy.url()), 30.seconds)}")
      finally proxy.close()

  private def call(url: String): Future[String] =
    Caravan.inProcess().client(Billing.WAGON, ClientOptions.defaults().withUrl(url))
      .charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).asScala
      .map(_ => "answered")
      .recover {
        case error: RpcAuthError      => s"auth status=${error.status} code=\"${error.code}\""
        case error: RpcContractError  => s"contract status=${error.status} code=\"${error.code}\""
        case error: RpcTransportError => s"transport status=${error.status} code=\"${error.code}\""
      }
