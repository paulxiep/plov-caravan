package orders

import caravan.rpc.{CallContext, Caravan}

/** The same provider called from Scala through the blocking caller view. */
object ScalaCaller:
  def charge(rpc: Caravan): String =
    val blocking: Billing.Blocking = rpc.blocking(Billing.WAGON)
    val receipt = blocking.charge(CallContext.background(), Billing.ChargeArgs.of("c2", 900).withCurrency("GBP"))
    s"${receipt.id()} ${receipt.amountCents()} ${receipt.note()}"
