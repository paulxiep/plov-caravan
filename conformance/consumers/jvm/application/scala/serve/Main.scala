package serve

import billing.Billing
import caravan.rpc.{Caravan, ServeOptions}
import ledger.LedgerBilling

/** The Billing service in a program of its own, on PORT. Serving is stated in code, so no role is set. */
object Main:
  def main(args: Array[String]): Unit =
    val rpc = Caravan.create()
    rpc.provide(Billing.WAGON, LedgerBilling())
    rpc.serve(ServeOptions.defaults().withWagons(Billing.WAGON))
