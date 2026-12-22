package application

import billing.Billing
import caravan.rpc.{Caravan, MainContext, StartupRefusal}
import java.util.concurrent.CountDownLatch
import ledger.LedgerBilling
import orders.{BillingClients, Orders}
import scala.concurrent.ExecutionContext.Implicits.global
import web.AnswerServer

/** The Orders application in Scala and the Billing service it uses, in one program.
  *
  * With no settings, one process does everything. The same program started twice is two services: one with
  * CARAVAN_RPC_ROLE=serve:Billing, one with CARAVAN_RPC_PEER_BILLING set to the address of the first, both with the same
  * CARAVAN_RPC_SHARED_SECRET. Here LedgerBilling is the one written in Java.
  */
object Main:
  def main(args: Array[String]): Unit =
    val rpc = Caravan.create()
    rpc.provide(Billing.WAGON, LedgerBilling())
    try rpc.run(serveOrders(BillingClients(rpc), _))
    catch
      // A process that serves is refused by the SDK itself, in this same form.
      case refusal: StartupRefusal =>
        System.err.println(refusal.line)
        sys.exit(2)

  private def serveOrders(clients: BillingClients, context: MainContext): Unit =
    // The process ends only after main has, so that the requests in progress are answered.
    context.waitForMain()
    // Settings the SDK refuses stop the program here, not at the first request.
    clients.forRequest("")
    val server = AnswerServer.start(Orders(clients))
    try CountDownLatch(1).await()
    catch case _: InterruptedException => () // a stop signal under main+serve: interrupts this thread
    finally server.stop(1) // at most a second for the requests in progress
